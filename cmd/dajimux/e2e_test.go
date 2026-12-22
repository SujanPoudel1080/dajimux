package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/vt"
	"github.com/creack/pty"
)

// terminal runs the real dajimux binary and shows what a user would see.
type terminal struct {
	t    *testing.T
	bin  string
	dir  string
	env  []string
	ptmx *os.File
	mu   sync.Mutex
	scr  *vt.Screen
}

func startTerminal(t *testing.T, cols, rows int) *terminal {
	t.Helper()
	if testing.Short() {
		t.Skip("end-to-end test")
	}
	// Unix socket paths are limited to about 100 bytes, too short for t.TempDir.
	dir, err := os.MkdirTemp("/tmp", "djx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	bin := filepath.Join(dir, "dajimux")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, rc := range []string{".bash_profile", ".profile"} {
		if err := os.WriteFile(filepath.Join(dir, rc), []byte("PS1='$ '\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(),
		"HOME="+dir, "XDG_RUNTIME_DIR="+dir+"/run", "XDG_DATA_HOME="+dir+"/data", "XDG_CONFIG_HOME="+dir+"/config",
		"SHELL=/bin/bash", "BASH_SILENCE_DEPRECATION_WARNING=1", "TERM=xterm-256color", "LC_ALL=", "LANG=C.UTF-8")
	t.Cleanup(func() {
		stop := exec.Command(bin, "kill-server")
		stop.Env = env
		_ = stop.Run()
	})
	tt := &terminal{t: t, bin: bin, dir: dir, env: env}
	tt.attach(cols, rows)
	return tt
}

// attach runs the client in a new terminal of the given size.
func (tt *terminal) attach(cols, rows int) {
	tt.t.Helper()
	cmd := exec.Command(tt.bin)
	cmd.Env, cmd.Dir = tt.env, tt.dir
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		tt.t.Fatal(err)
	}
	tt.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		ptmx.Close()
	})

	scr := vt.New(cols, rows)
	tt.mu.Lock()
	tt.ptmx, tt.scr = ptmx, scr
	tt.mu.Unlock()
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := ptmx.Read(buf)
			tt.mu.Lock()
			_, _ = scr.Write(buf[:n])
			tt.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
}

func (tt *terminal) resize(cols, rows int) {
	tt.t.Helper()
	tt.mu.Lock()
	tt.scr.Resize(cols, rows)
	tt.mu.Unlock()
	if err := pty.Setsize(tt.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
		tt.t.Fatal(err)
	}
}

func (tt *terminal) send(s string) {
	tt.t.Helper()
	if _, err := tt.ptmx.Write([]byte(s)); err != nil {
		tt.t.Fatal(err)
	}
}

func (tt *terminal) rows() []string {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	_, h := tt.scr.Size()
	out := make([]string, h)
	for y := range out {
		out[y] = tt.scr.Text(y)
	}
	return out
}

func (tt *terminal) waitFor(what string, ok func(rows []string) bool) {
	tt.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok(tt.rows()) {
		if time.Now().After(deadline) {
			tt.t.Fatalf("timed out waiting for %s; screen:\n%s", what, strings.Join(tt.rows(), "\n"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (tt *terminal) waitForText(text string) {
	tt.t.Helper()
	tt.waitFor(fmt.Sprintf("%q", text), func(rows []string) bool {
		return strings.Contains(strings.Join(rows, "\n"), text)
	})
}

// has reports whether a program is installed. In CI a missing one is an error,
// so the checks that need it cannot be skipped unnoticed.
func has(t *testing.T, name string) bool {
	t.Helper()
	path, err := exec.LookPath(name)
	if err == nil {
		t.Logf("testing with %s", path)
	} else if os.Getenv("CI") != "" {
		t.Errorf("%s is not installed", name)
	}
	return err == nil
}

func TestEndToEnd(t *testing.T) {
	tt := startTerminal(t, 80, 24)
	tt.waitFor("prompt", func(r []string) bool { return r[1] == "$" })
	if strings.Contains(strings.Join(tt.rows(), "\n"), "Command Palette") {
		t.Error("command palette opened by itself")
	}

	// Output longer than the screen scrolls.
	tt.send("seq 1 60\r")
	tt.waitFor("seq to scroll", func(r []string) bool {
		return r[2] == "40" && r[21] == "59" && r[22] == "60" || r[21] == "60" && r[22] == "$"
	})
	if r := tt.rows(); !strings.Contains(r[0], "dajimux:main") || !strings.Contains(r[23], "INSERT") {
		t.Errorf("bars were overwritten:\n%s", strings.Join(r, "\n"))
	}

	// Heavy output loses nothing that should be on screen at the end.
	tt.send("clear; seq 1 200000; echo E''ND\r")
	tt.waitFor("heavy output", func(r []string) bool { return r[20] == "200000" && r[21] == "END" && r[22] == "$" })

	// A split shows two working shells with intact borders.
	tt.send("clear\r")
	tt.waitFor("clear", func(r []string) bool { return r[1] == "$" && r[2] == "" })
	tt.send("  ")
	tt.waitForText("[NORMAL]")
	tt.send("vi")
	tt.waitFor("two prompts", func(r []string) bool {
		return strings.Contains(r[23], "[INSERT]") && strings.Count(r[2], "│$") == 2
	})
	tt.send("seq 1 50\r")
	tt.waitFor("right pane to scroll", func(r []string) bool {
		return strings.Contains(r[20], "│ │50 ") && strings.Contains(r[21], "│ │$")
	})
	for y, row := range tt.rows()[2:22] {
		if strings.Count(row, "│") != 4 {
			t.Errorf("row %d: broken borders: %q", y+3, row)
		}
	}
}

// Full-screen programs use scroll regions, insert/delete line and the
// alternate screen, and the sequences differ between Linux and macOS.
func TestEndToEndFullScreenPrograms(t *testing.T) {
	tt := startTerminal(t, 80, 24)
	tt.waitFor("prompt", func(r []string) bool { return r[1] == "$" })
	tt.send("seq 1 100 > nums; echo before\r")
	tt.waitFor("file", func(r []string) bool { return r[2] == "before" })

	if has(t, "less") {
		tt.send("less nums\r")
		tt.waitFor("less", func(r []string) bool { return r[1] == "1" && r[21] == "21" })
		tt.send("jjj")
		tt.waitFor("less to scroll down", func(r []string) bool { return r[1] == "4" && r[21] == "24" })
		tt.send("k")
		tt.waitFor("less to scroll up", func(r []string) bool { return r[1] == "3" && r[21] == "23" })
		tt.send("q")
		tt.waitFor("shell to return", func(r []string) bool { return r[2] == "before" && r[4] == "$" })
	}
	if has(t, "vim") {
		tt.send("clear; vim -u NONE nums\r")
		tt.waitFor("vim", func(r []string) bool { return r[1] == "1" && r[21] == "21" })
		tt.send("dd")
		tt.waitFor("vim to delete a line", func(r []string) bool { return r[1] == "2" && r[21] == "22" })
		tt.send("3\x05")
		tt.waitFor("vim to scroll", func(r []string) bool { return r[1] == "5" && r[21] == "25" })
		tt.send("5Goabc\x1b")
		tt.waitFor("vim to insert a line", func(r []string) bool { return r[1] == "5" && r[2] == "6" && r[3] == "abc" && r[4] == "7" })
		tt.send(":q!\r")
		tt.waitFor("shell to return", func(r []string) bool { return r[1] == "$" && r[2] == "" })
	}
}

func TestEndToEndCommandPalette(t *testing.T) {
	tt := startTerminal(t, 80, 24)
	tt.waitFor("prompt", func(r []string) bool { return r[1] == "$" })
	tt.send("echo hello\r")
	tt.waitFor("echo", func(r []string) bool { return r[2] == "hello" && r[3] == "$" })
	tt.send("  ")
	tt.waitForText("[NORMAL]")
	tt.send(":")
	tt.waitForText("Command Palette")
	tt.send("zoom")
	tt.waitForText("> zoom_")
	tt.send("\x1b")
	tt.waitFor("palette to close", func(r []string) bool {
		return !strings.Contains(strings.Join(r, "\n"), "Palette") && r[1] == "$ echo hello" && r[2] == "hello"
	})
	if r := tt.rows(); r[3] != "$" {
		t.Errorf("palette input reached the shell: %q", r[3])
	}
}

func TestEndToEndResizeAndReattach(t *testing.T) {
	tt := startTerminal(t, 80, 24)
	if !has(t, "less") {
		t.Skip("less is not installed")
	}
	tt.waitFor("prompt", func(r []string) bool { return r[1] == "$" })
	tt.send("seq 1 100 > nums; less nums\r")
	tt.waitFor("less", func(r []string) bool { return r[1] == "1" && r[21] == "21" })

	framed := func(r []string, last string) bool {
		n := len(r)
		return strings.Contains(r[0], "dajimux:main") && r[1] == "1" && r[n-3] == last && strings.Contains(r[n-1], "INSERT")
	}
	tt.resize(120, 40)
	tt.waitFor("less to grow", func(r []string) bool { return framed(r, "37") })
	tt.resize(60, 15)
	tt.waitFor("less to shrink", func(r []string) bool { return framed(r, "12") })
	for i := 0; i < 10; i++ { // dragging a window edge sends a burst of resizes
		tt.resize(70+i, 20+i)
	}
	tt.waitFor("less to settle", func(r []string) bool { return framed(r, "26") })

	// Detach and come back in a terminal of another size. The first space of the
	// double tap reaches less, which pages down.
	tt.send("  ")
	tt.waitForText("[NORMAL]")
	tt.send("d")
	tt.waitForText("detached from session")
	tt.attach(100, 30)
	tt.waitFor("less after reattaching", func(r []string) bool { return strings.Contains(r[0], "dajimux:main") && r[1] == "27" && r[27] == "53" })
	tt.send("iq")
	tt.waitFor("shell to return", func(r []string) bool { return r[1] == "$ seq 1 100 > nums; less nums" && r[2] == "$" })
	tt.send("echo still here\r")
	tt.waitFor("shell", func(r []string) bool { return r[3] == "still here" && r[4] == "$" })
}

// paste sends text the way a terminal does when the user pastes it.
func (tt *terminal) paste(text string) {
	tt.t.Helper()
	tt.mu.Lock()
	bracketed := tt.scr.Modes().BracketedPaste
	tt.mu.Unlock()
	if bracketed {
		text = "\x1b[200~" + text + "\x1b[201~"
	}
	tt.send(text)
}

func TestEndToEndPaste(t *testing.T) {
	tt := startTerminal(t, 80, 24)
	tt.waitFor("prompt", func(r []string) bool { return r[1] == "$" })

	// Two spaces in a paste are text, not the NORMAL mode shortcut.
	tt.send("echo [")
	tt.paste("  ")
	tt.send("]\r")
	tt.waitFor("pasted spaces", func(r []string) bool { return r[1] == "$ echo [  ]" && strings.Contains(r[23], "[INSERT]") })

	// A program that did not ask for paste markers must not receive them.
	tt.send("clear; cat\r")
	tt.waitFor("cat", func(r []string) bool { return r[1] == "" || r[1] == "$ clear; cat" && r[2] == "" })
	tt.paste("one\ntwo\n")
	tt.waitForText("two")
	if s := strings.Join(tt.rows(), "\n"); strings.Contains(s, "200~") {
		t.Errorf("paste markers reached cat:\n%s", s)
	}
	tt.send("\x04")
	tt.waitFor("prompt after cat", func(r []string) bool { return strings.Contains(strings.Join(r, "\n"), "two\n$\n") })

	// Pasted text must not run as commands: q ends the session, s splits.
	tt.send("  ")
	tt.waitForText("[NORMAL]")
	tt.paste("sssq")
	time.Sleep(500 * time.Millisecond)
	if r := tt.rows(); !strings.Contains(r[23], "[NORMAL]") || strings.Contains(strings.Join(r, "\n"), "┌") {
		t.Errorf("paste ran as commands:\n%s", strings.Join(r, "\n"))
	}
}
