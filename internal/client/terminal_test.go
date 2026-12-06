package client

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestTerminalDriverSequencesAndConcurrentRestore(t *testing.T) {
	var out syncBuffer
	td := NewTerminalDriverWithIO(-1, &out, true)

	td.EnterAltScreen()
	gotAlt := out.String()
	if !strings.Contains(gotAlt, "\033[?1049h") || !strings.Contains(gotAlt, "\033[?1006h") {
		t.Errorf("expected alt-screen and SGR mouse enable sequences, got %q", gotAlt)
	}

	td.ClearScreen()
	if !strings.Contains(out.String(), "\033[H\033[2J\033[r") {
		t.Errorf("expected full screen clear sequence, got %q", out.String())
	}

	// Concurrent Restore calls must remain race-free
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			td.Restore()
		}()
	}
	wg.Wait()

	restored := out.String()
	if !strings.Contains(restored, "\033[?1049l") || !strings.Contains(restored, "\033>") {
		t.Errorf("expected alt-screen exit and keypad reset sequences, got %q", restored)
	}
}
