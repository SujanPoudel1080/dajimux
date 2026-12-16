package daemon

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/vt"
)

func startShell(t *testing.T) *Pane {
	t.Helper()
	p := NewPane("p", "shell")
	if err := p.Start("/bin/sh", 80, 24, []string{"PS1=$ "}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func screenText(p *Pane) string {
	out := p.ReadFrom(-1)
	s := vt.New(out.cols, out.rows)
	_, _ = s.Write(out.data)
	var b strings.Builder
	for y := 0; y < out.rows; y++ {
		b.WriteString(s.Text(y) + "\n")
	}
	return b.String()
}

// A paste larger than the kernel's PTY buffer used to deadlock the pane.
func TestLargePasteDoesNotBlock(t *testing.T) {
	p := startShell(t)
	_, _ = p.Write([]byte("stty -echo; echo RE''ADY; wc -c\n"))
	waitFor(t, "shell", func() bool { return strings.Contains(screenText(p), "READY") })

	line := strings.Repeat("x", 99) + "\n"
	done := make(chan struct{})
	go func() {
		_, _ = p.Write([]byte(strings.Repeat(line, 2000)))
		_, _ = p.Write([]byte{0x04})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Write blocked")
	}
	waitFor(t, "byte count", func() bool { return strings.Contains(screenText(p), "200000") })
}

func TestProgramCanQueryCursorWithoutClient(t *testing.T) {
	p := startShell(t)
	_, _ = p.Write([]byte("stty raw -echo; printf '\\033[2J\\033[5;7H\\033[6n'; dd bs=1 count=6 2>/dev/null | tr '\\033' E\n"))
	waitFor(t, "cursor report", func() bool { return strings.Contains(screenText(p), "E[5;7R") })
}

func TestReadFromFallsBackToRedraw(t *testing.T) {
	p := startShell(t)
	start := p.ReadFrom(-1)
	if !start.reset {
		t.Error("first read must be a redraw")
	}
	_, _ = p.Write([]byte("echo O''NE\n"))
	var got []byte
	pos := start.next
	waitFor(t, "incremental output", func() bool {
		out := p.ReadFrom(pos)
		if out.reset {
			t.Fatal("unexpected redraw")
		}
		got, pos = append(got, out.data...), out.next
		return bytes.Contains(got, []byte("ONE"))
	})

	// More than the retained 256 KB
	_, _ = p.Write([]byte("seq 1 100000; echo D''ONE\n"))
	waitFor(t, "seq", func() bool { return strings.Contains(screenText(p), "DONE") })
	if out := p.ReadFrom(pos); !out.reset {
		t.Error("a reader that fell behind must get a redraw")
	}
}
