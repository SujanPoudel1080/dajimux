package client

import (
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"unsafe"
)

// TerminalDriver owns raw terminal mode, alternate screen setup, and safe restoration.
type TerminalDriver struct {
	mu          sync.Mutex
	inFD        int
	out         io.Writer
	mouseEnable bool
	origTerm    *syscall.Termios
}

// NewTerminalDriver creates a TerminalDriver attached to stdin/stdout.
func NewTerminalDriver(mouseEnable bool) *TerminalDriver {
	return NewTerminalDriverWithIO(int(os.Stdin.Fd()), os.Stdout, mouseEnable)
}

// NewTerminalDriverWithIO creates a TerminalDriver targeting explicit input FD and output writer.
func NewTerminalDriverWithIO(inFD int, out io.Writer, mouseEnable bool) *TerminalDriver {
	return &TerminalDriver{
		inFD:        inFD,
		out:         out,
		mouseEnable: mouseEnable,
	}
}

// Size queries the current terminal dimensions, falling back to 80x24 if unavailable.
func (t *TerminalDriver) Size() (int, int) {
	cols, rows, err := getTermSize()
	if err != nil {
		return 80, 24
	}
	return cols, rows
}

// EnterRawMode switches the controlling terminal into non-canonical raw mode.
func (t *TerminalDriver) EnterRawMode() error {
	oldState, err := enableRawMode(t.inFD)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.origTerm = oldState
	t.mu.Unlock()
	return nil
}

// EnterAltScreen enters the alternate screen buffer, resets scroll margins, and enables mouse tracking if configured.
func (t *TerminalDriver) EnterAltScreen() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out == nil {
		return
	}
	// Everything is positioned explicitly, so autowrap could only do harm: text
	// reaching the last column of the status bar would scroll the whole screen.
	fmt.Fprint(t.out, "\033[?1049h\033[H\033[2J\033[r\033[?7l")
	// Have pastes marked, so they are never mistaken for typed commands.
	fmt.Fprint(t.out, "\033[?2004h")
	if t.mouseEnable {
		fmt.Fprint(t.out, "\033[?1000h\033[?1002h\033[?1006h")
	}
}

// ClearScreen clears the terminal display and resets scroll margins.
func (t *TerminalDriver) ClearScreen() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.out == nil {
		return
	}
	fmt.Fprint(t.out, "\033[H\033[2J\033[r")
}

// Restore safely and idempotently restores terminal raw mode and exits the alternate screen.
func (t *TerminalDriver) Restore() {
	t.mu.Lock()
	orig := t.origTerm
	t.origTerm = nil
	out := t.out
	t.mu.Unlock()

	if orig != nil {
		_ = disableRawMode(t.inFD, orig)
	}
	if out != nil {
		t.mu.Lock()
		// Disable mouse tracking and bracketed paste, reset cursor keys, keypad, cursor
		// shape, autowrap and scroll margins, exit alt screen
		fmt.Fprint(out, "\033[?1006l\033[?1002l\033[?1000l\033[?2004l\033[?1l\033>\033[0 q\033[?7h\033[0m\033[r\033[?1049l\033[?25h")
		t.mu.Unlock()
	}
}

func getTermSize() (int, int, error) {
	var ws struct {
		Rows    uint16
		Cols    uint16
		Xpixels uint16
		Ypixels uint16
	}
	// Try standard descriptors in order (stdout, stdin, stderr)
	for _, f := range []*os.File{os.Stdout, os.Stdin, os.Stderr} {
		_, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			f.Fd(),
			syscall.TIOCGWINSZ,
			uintptr(unsafe.Pointer(&ws)),
		)
		if errno == 0 && ws.Cols > 0 && ws.Rows > 0 {
			return int(ws.Cols), int(ws.Rows), nil
		}
	}

	// Fallback to directly querying /dev/tty on Unix/Linux
	if tty, err := os.Open("/dev/tty"); err == nil {
		defer tty.Close()
		_, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			tty.Fd(),
			syscall.TIOCGWINSZ,
			uintptr(unsafe.Pointer(&ws)),
		)
		if errno == 0 && ws.Cols > 0 && ws.Rows > 0 {
			return int(ws.Cols), int(ws.Rows), nil
		}
	}

	return 80, 24, nil
}

func enableRawMode(fd int) (*syscall.Termios, error) {
	var oldState syscall.Termios
	if err := getTermios(fd, &oldState); err != nil {
		return nil, err
	}

	raw := oldState
	// Input modes: no break, no CR to NL, no parity check, no strip char, no start/stop output control
	raw.Iflag &^= syscall.BRKINT | syscall.ICRNL | syscall.INPCK | syscall.ISTRIP | syscall.IXON
	// Output modes: disable post-processing
	raw.Oflag &^= syscall.OPOST
	// Control modes: set 8 bit chars
	raw.Cflag |= syscall.CS8
	// Local modes: echo off, canonical off, no extended input processing, no signal chars (^Z,^C)
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN | syscall.ISIG
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0

	if err := setTermios(fd, &raw); err != nil {
		return nil, err
	}
	return &oldState, nil
}

func disableRawMode(fd int, oldState *syscall.Termios) error {
	return setTermios(fd, oldState)
}
