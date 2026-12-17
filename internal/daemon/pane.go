package daemon

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/bsp"
	"github.com/SujanPoudel1080/dajimux/internal/vt"
	"github.com/creack/pty"
)

// Pane represents a single virtual terminal window running a shell or program.
type Pane struct {
	mu          sync.RWMutex
	ID          string
	Title       string
	Cwd         string
	PTY         *os.File
	Cmd         *exec.Cmd
	Bounds      bsp.Rect
	AgentState  string
	AgentBadge  string
	rawBuffer   []byte
	maxRawBytes int
	scrollback  []string
	maxLines    int
	isClosed      bool
	screen        *vt.Screen // what the program has drawn, for attaching clients
	newTitle      string     // title set by the output being processed
	written       int64      // total bytes ever output; rawBuffer holds the tail
	watchers      map[chan<- struct{}]struct{}
	input         *inputQueue
	readDone      chan struct{}
	onExit        func(paneID string)
	onTitleChange func(paneID, newTitle string)
}

// NewPane allocates a pane instance with default 2000 lines scrollback buffer.
func NewPane(id, title string) *Pane {
	return NewPaneWithConfig(id, title, 2000)
}

// NewPaneWithConfig allocates a pane instance with custom scrollback history limit.
func NewPaneWithConfig(id, title string, maxLines int) *Pane {
	if maxLines <= 0 {
		maxLines = 2000
	}
	p := &Pane{
		ID:          id,
		Title:       title,
		maxRawBytes: 256 * 1024, // recent output, for clients that fall slightly behind
		rawBuffer:   make([]byte, 0, 8192),
		maxLines:    maxLines,
		scrollback:  make([]string, 0, 500),
		watchers:    make(map[chan<- struct{}]struct{}),
		screen:      vt.New(80, 24),
		input:       newInputQueue(),
		readDone:    make(chan struct{}),
	}
	// Queries are answered here rather than by clients, so a program gets
	// exactly one reply however many clients are attached.
	p.screen.Reply = func(b []byte) { _ = p.input.push(b) }
	p.screen.Pass = func(b []byte) {
		if t := extractOSCTitle(b); t != "" {
			p.newTitle = t
		}
	}
	return p
}

// SetOnExit sets a callback to execute when the child process terminates.
func (p *Pane) SetOnExit(fn func(paneID string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onExit = fn
}

// SetOnTitleChange sets a callback to execute when the child terminal dynamically changes title via OSC sequences.
func (p *Pane) SetOnTitleChange(fn func(paneID, newTitle string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onTitleChange = fn
}

// Start spawns an interactive login shell inside a new pseudoterminal.
func (p *Pane) Start(shellPath string, cols, rows int, env []string) error {
	return p.StartWithCwd(shellPath, cols, rows, env, "")
}

// StartWithCwd spawns an interactive login shell inside a pseudoterminal with working directory cwd.
func (p *Pane) StartWithCwd(shellPath string, cols, rows int, env []string, cwd string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	shellPath = resolveDefaultShell(shellPath)

	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}

	p.Bounds = bsp.Rect{W: cols, H: rows}

	if cwd != "" {
		p.Cwd = cwd
	} else if p.Cwd == "" {
		wd, err := os.Getwd()
		if err == nil {
			p.Cwd = wd
		}
	}

	// Launch as interactive login shell
	cmd := exec.Command(shellPath, "-l")
	if p.Cwd != "" {
		cmd.Dir = p.Cwd
	}
	cmd.Env = append(os.Environ(), env...)
	cmd.Env = append(cmd.Env,
		fmt.Sprintf("DAJIMUX_PANE_ID=%s", p.ID),
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
	)

	// Ensure PATH contains standard executable locations on Linux & BSD/macOS
	hasPath := false
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "PATH=") {
			hasPath = true
			break
		}
	}
	if !hasPath {
		home := os.Getenv("HOME")
		defaultPath := "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin"
		if home != "" {
			defaultPath = fmt.Sprintf("%s:%s/.local/bin:%s/bin", defaultPath, home, home)
		}
		cmd.Env = append(cmd.Env, "PATH="+defaultPath)
	}

	// Start with PTY sizing and controlling terminal setup via creack/pty
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{
		Cols: uint16(cols),
		Rows: uint16(rows),
	})
	if err != nil {
		return fmt.Errorf("pty.StartWithSize: %w", err)
	}

	p.PTY = ptmx
	p.Cmd = cmd
	p.screen.Resize(cols, rows)

	go p.readLoop()
	go p.input.drainTo(ptmx)

	// Supervise process exit
	go func() {
		_ = cmd.Wait()
		// Output written just before exit may still be in the PTY. Background
		// jobs can hold it open, so do not wait for end of file forever.
		select {
		case <-p.readDone:
		case <-time.After(250 * time.Millisecond):
		}
		p.Close()
		p.mu.RLock()
		exitCb := p.onExit
		p.mu.RUnlock()
		if exitCb != nil {
			exitCb(p.ID)
		}
	}()

	return nil
}

// readLoop reads raw stdout from master PTY and wakes watching clients.
func (p *Pane) readLoop() {
	defer close(p.readDone)
	buf := make([]byte, 32*1024)
	lineBuf := strings.Builder{}

	for {
		p.mu.RLock()
		closed := p.isClosed
		ptmx := p.PTY
		p.mu.RUnlock()
		if closed || ptmx == nil {
			break
		}

		n, err := ptmx.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			p.mu.Lock()
			p.newTitle = ""
			_, _ = p.screen.Write(chunk)
			newTitle := p.newTitle
			p.rawBuffer = append(p.rawBuffer, chunk...)
			if len(p.rawBuffer) > p.maxRawBytes {
				p.rawBuffer = p.rawBuffer[len(p.rawBuffer)-p.maxRawBytes:]
			}
			p.written += int64(n)
			for ch := range p.watchers {
				select {
				case ch <- struct{}{}:
				default: // a wake-up is already pending
				}
			}
			p.mu.Unlock()

			// Check for dynamic title change via OSC sequence (OSC 0 / OSC 2)
			if newTitle != "" {
				p.mu.Lock()
				var cb func(string, string)
				if p.Title != newTitle {
					p.Title = newTitle
					cb = p.onTitleChange
				}
				p.mu.Unlock()
				if cb != nil {
					cb(p.ID, newTitle)
				}
			}

			// Parse clean lines for agent capture / scrollback
			for _, b := range chunk {
				if b == '\n' {
					p.appendScrollback(lineBuf.String())
					lineBuf.Reset()
				} else if b != '\r' {
					lineBuf.WriteByte(b)
				}
			}
		}

		if err != nil {
			if err != io.EOF {
				// Master closed or child exited
			}
			break
		}
	}
}

// Watch arranges for ch to be signalled after new output. Sends never block, so
// ch should have a buffer of one.
func (p *Pane) Watch(ch chan<- struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watchers[ch] = struct{}{}
}

// Unwatch stops signalling ch.
func (p *Pane) Unwatch(ch chan<- struct{}) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.watchers, ch)
}

// paneOutput is a piece of a pane's output stream.
type paneOutput struct {
	data       []byte
	reset      bool  // data redraws the whole screen and replaces earlier output
	next       int64 // position to continue reading from
	cols, rows int   // pane size the data was drawn for
}

// ReadFrom returns the output after position pos. When pos is negative, or so
// old that the output is no longer kept, it returns a redraw of the screen.
func (p *Pane) ReadFrom(pos int64) paneOutput {
	p.mu.RLock()
	defer p.mu.RUnlock()

	out := paneOutput{next: p.written}
	out.cols, out.rows = p.screen.Size()
	behind := p.written - pos
	if pos < 0 || behind > int64(len(p.rawBuffer)) {
		out.reset = true
		out.data = p.screen.Dump()
		return out
	}
	out.data = append([]byte(nil), p.rawBuffer[int64(len(p.rawBuffer))-behind:]...)
	return out
}

func (p *Pane) appendScrollback(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.scrollback) >= p.maxLines {
		p.scrollback = p.scrollback[1:]
	}
	p.scrollback = append(p.scrollback, line)
}

// CaptureLastLines returns the last n lines for agent inspection.
func (p *Pane) CaptureLastLines(n int) []string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	total := len(p.scrollback)
	if total == 0 {
		return nil
	}
	if n > total || n <= 0 {
		n = total
	}
	res := make([]string, n)
	copy(res, p.scrollback[total-n:])
	return res
}

// Write queues input for the program. It does not wait for the program to read
// it: the kernel's PTY buffer is only a few kilobytes, and blocking here while a
// program is busy would freeze the client and deadlock against readLoop.
func (p *Pane) Write(data []byte) (int, error) {
	p.mu.RLock()
	closed := p.isClosed || p.PTY == nil
	p.mu.RUnlock()
	if closed {
		return 0, fmt.Errorf("pane %s is closed", p.ID)
	}
	if err := p.input.push(data); err != nil {
		return 0, fmt.Errorf("pane %s: %w", p.ID, err)
	}
	return len(data), nil
}

// Resize updates the terminal dimensions and sends SIGWINCH to the child process.
func (p *Pane) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cols < 2 {
		cols = 2
	}
	if rows < 2 {
		rows = 2
	}

	p.Bounds.W = cols
	p.Bounds.H = rows

	if w, h := p.screen.Size(); w == cols && h == rows {
		return nil
	}
	p.screen.Resize(cols, rows)

	if p.isClosed || p.PTY == nil {
		return nil
	}
	return pty.Setsize(p.PTY, &pty.Winsize{
		Cols: uint16(cols),
		Rows: uint16(rows),
	})
}

// Close terminates the pane process and releases PTY fds.
func (p *Pane) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.isClosed {
		return nil
	}
	p.isClosed = true
	p.input.close()

	if p.Cmd != nil && p.Cmd.Process != nil && p.Cmd.Process.Pid > 0 {
		pid := p.Cmd.Process.Pid
		// Terminate process group if available (especially on Linux)
		_ = syscall.Kill(-pid, syscall.SIGHUP)
		_ = p.Cmd.Process.Signal(syscall.SIGHUP)
	}
	if p.PTY != nil {
		_ = p.PTY.Close()
	}
	return nil
}

// SetAgentStatus updates the agent telemetry state and badge thread-safely.
func (p *Pane) SetAgentStatus(state, badge string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.AgentState = state
	p.AgentBadge = badge
}

// Snapshot returns the current display metadata for the pane thread-safely.
func (p *Pane) Snapshot() (title, agentState, agentBadge, cwd string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Title, p.AgentState, p.AgentBadge, p.Cwd
}

// SetTitle updates the pane title thread-safely.
func (p *Pane) SetTitle(title string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Title = title
}

// SetCwd updates the pane current working directory thread-safely.
func (p *Pane) SetCwd(cwd string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Cwd = cwd
}

// resolveDefaultShell determines the best available shell across Linux, macOS, and BSD systems.
func resolveDefaultShell(requested string) string {
	if requested != "" {
		if path, err := exec.LookPath(requested); err == nil {
			return path
		}
		if _, err := os.Stat(requested); err == nil {
			return requested
		}
	}

	if env := os.Getenv("SHELL"); env != "" {
		if path, err := exec.LookPath(env); err == nil {
			return path
		}
		if _, err := os.Stat(env); err == nil {
			return env
		}
	}

	// Try standard login shells in order of preference
	for _, name := range []string{"bash", "zsh", "sh"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}

	systemPaths := []string{
		"/bin/bash",
		"/usr/bin/bash",
		"/bin/sh",
		"/usr/bin/sh",
		"/bin/zsh",
		"/usr/bin/zsh",
	}
	for _, path := range systemPaths {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}

	return "/bin/sh"
}

// extractOSCTitle scans an incoming terminal chunk for OSC 0 or OSC 2 window title escape sequences:
//   \033]0;<title>\a or \033]2;<title>\a
//   \033]0;<title>\033\\ or \033]2;<title>\033\\
func extractOSCTitle(chunk []byte) string {
	for i := 0; i < len(chunk)-4; i++ {
		if chunk[i] == 0x1b && chunk[i+1] == ']' && (chunk[i+2] == '0' || chunk[i+2] == '2') && chunk[i+3] == ';' {
			start := i + 4
			end := -1
			for j := start; j < len(chunk); j++ {
				if chunk[j] == 0x07 { // BEL
					end = j
					break
				}
				if chunk[j] == 0x1b && j+1 < len(chunk) && chunk[j+1] == '\\' { // ST
					end = j
					break
				}
			}
			if end > start {
				raw := string(chunk[start:end])
				var b strings.Builder
				for _, r := range raw {
					if r >= 32 && r != 127 {
						b.WriteRune(r)
					}
				}
				cleaned := strings.TrimSpace(b.String())
				cleaned = vt.Truncate(cleaned, 64)
				if cleaned != "" {
					return cleaned
				}
			}
		}
	}
	return ""
}

