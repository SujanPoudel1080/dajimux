package vt

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func lines(s *Screen) []string {
	_, h := s.Size()
	out := make([]string, h)
	for y := range out {
		out[y] = s.Text(y)
	}
	return out
}

func TestScreenRendering(t *testing.T) {
	tests := []struct {
		name  string
		w, h  int
		input string
		want  []string
	}{
		{"scrolls at the bottom", 5, 3, "1\r\n2\r\n3\r\n4\r\n5", []string{"3", "4", "5"}},
		{"wraps long lines", 4, 3, "abcdefg", []string{"abcd", "efg", ""}},
		{"wrap is deferred until the next character", 4, 2, "abcd\r\nx", []string{"abcd", "x"}},
		{"no wrap when autowrap is off", 4, 2, "\033[?7labcdefg", []string{"abcg", ""}},
		{"scroll region leaves other rows alone", 5, 4, "top\033[4;1Hbot\033[2;3r\033[2;1Ha\r\nb\r\nc", []string{"top", "b", "c", "bot"}},
		{"reverse index scrolls down", 5, 3, "a\r\nb\r\nc\033[H\033M", []string{"", "a", "b"}},
		{"insert line", 5, 3, "a\r\nb\r\nc\033[2;1H\033[L", []string{"a", "", "b"}},
		{"delete line", 5, 3, "a\r\nb\r\nc\033[1;1H\033[M", []string{"b", "c", ""}},
		{"insert characters", 6, 1, "abcd\033[2G\033[2@", []string{"a  bcd"}},
		{"delete characters", 6, 1, "abcdef\033[2G\033[2P", []string{"adef"}},
		{"repeat character", 8, 1, "-\033[4b|", []string{"-----|"}},
		{"DEC line drawing", 5, 1, "\033(0lqk\033(Bq", []string{"┌─┐q"}},
		{"shift out selects G1", 5, 1, "\033)0\016x\017x", []string{"│x"}},
		{"save and restore cursor", 8, 2, "ab\0337\033[2;5Hz\0338c", []string{"abc", "    z"}},
		{"alternate screen restores the shell", 8, 2, "$ vim\033[?1049h\033[HFILE\033[?1049l!", []string{"$ vim!", ""}},
		{"wide characters use two columns", 5, 2, "日本語", []string{"日本", "語"}},
		{"overwriting half a wide character clears it", 4, 1, "日\033[2Gx", []string{" x"}},
		{"combining marks join the previous character", 4, 1, "e\u0301x", []string{"e\u0301x"}},
		{"tab stops", 20, 1, "a\tb", []string{"a       b"}},
		{"erase to end of line", 6, 1, "abcdef\033[3G\033[K", []string{"ab"}},
		{"unknown strings are swallowed", 6, 1, "a\033P+q544e\033\\b\033]11;?\033\\c", []string{"abc"}},
		{"cursor up stops at region top", 4, 3, "\033[2;3r\033[3;1H\033[9Ax", []string{"", "x", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			whole := New(tt.w, tt.h)
			whole.Write([]byte(tt.input))
			if got := lines(whole); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			// A read can end anywhere, so byte-at-a-time input must match.
			split := New(tt.w, tt.h)
			for i := range []byte(tt.input) {
				split.Write([]byte{tt.input[i]})
			}
			if got := lines(split); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("byte at a time: got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScreenReplies(t *testing.T) {
	s := New(10, 5)
	var got string
	s.Reply = func(b []byte) { got += string(b) }
	s.Write([]byte("ab\r\ncd\033[6n\033[5n\033[?25$p"))
	if want := "\033[2;3R\033[0n\033[?25;1$y"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestScreenPassthrough(t *testing.T) {
	s := New(10, 2)
	var got string
	s.Pass = func(b []byte) { got += string(b) }
	s.Write([]byte("\033]52;c;aGk=\a\a\033]8;;http://x\033\\L\033]8;;\033\\"))
	if want := "\033]52;c;aGk=\033\\\a"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if link := s.Row(0)[0].Style.Link; link != ";http://x" {
		t.Errorf("link = %q", link)
	}
}

func TestStyles(t *testing.T) {
	for _, seq := range []string{"1;31", "38;5;200;4", "38;2;1;2;3;48;5;17", "38:2::9:8:7", "4:3;58:5:9", "97;104;7"} {
		s := New(2, 1)
		s.Write([]byte("\033[" + seq + "mx"))
		want := s.Row(0)[0].Style
		if want == (Style{}) {
			t.Fatalf("%s: style not applied", seq)
		}
		again := New(2, 1)
		again.Write([]byte(want.SGR() + "x"))
		if got := again.Row(0)[0].Style; got != want {
			t.Errorf("%s: SGR round trip got %+v, want %+v", seq, got, want)
		}
	}
}

func TestResizeKeepsCursorVisible(t *testing.T) {
	s := New(10, 5)
	s.Write([]byte("1\r\n2\r\n3\r\n4\r\n$ "))
	s.Resize(8, 3)
	if got, want := lines(s), []string{"3", "4", "$"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if x, y := s.Cursor(); x != 2 || y != 2 {
		t.Errorf("cursor = %d,%d", x, y)
	}
}

func TestDumpRecreatesScreen(t *testing.T) {
	inputs := map[string]string{
		"shell":       "\033[?2004h\033[1;32muser\033[0m:~$ ls\r\n\033[34mdir\033[0m  日本 e\u0301",
		"full screen": "shell\r\n$ vim\033[?1049h\033[?1h\033=\033[2;4r\033[44mbar\033[K\033[3;2Hbody\033[?25l\033[2 q",
		"charsets":    "\033(0\033[3gabc\033[5G\033H",
		"origin":      "\033[2;4r\033[?6hx\033[2;3H",
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			a := New(20, 5)
			a.Write([]byte(in))
			b := New(20, 5)
			b.Write([]byte("\033[?1049hjunk\033[3;4r")) // stale state must not survive
			b.Write(a.Dump())

			// Compare now and after more output, which exposes hidden state.
			for _, more := range []string{"", "z\tq", "\r\nmore\r\nlines\r\n", "\033[?1049lback"} {
				a.Write([]byte(more))
				b.Write([]byte(more))
				if !reflect.DeepEqual(a.grid().rows, b.grid().rows) {
					t.Fatalf("after %q:\n got %q\nwant %q", more, lines(b), lines(a))
				}
				if a.Modes() != b.Modes() {
					t.Fatalf("after %q: modes %+v, want %+v", more, b.Modes(), a.Modes())
				}
				ax, ay := a.Cursor()
				if bx, by := b.Cursor(); ax != bx || ay != by {
					t.Fatalf("after %q: cursor %d,%d want %d,%d", more, bx, by, ax, ay)
				}
			}
		})
	}
}

func TestTruncate(t *testing.T) {
	for _, tt := range []struct {
		in   string
		n    int
		want string
	}{{"héllo", 2, "hé"}, {"日本", 3, "日"}, {"ab", 5, "ab"}} {
		if got := Truncate(tt.in, tt.n); got != tt.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}

func FuzzScreen(f *testing.F) {
	f.Add("\033[2;3r\033[5L日\033[9P\033[3@\033M", uint8(5), uint8(3))
	f.Add("\033[999;999H\033[1J\tx\033[65535b", uint8(1), uint8(1))
	f.Fuzz(func(t *testing.T, in string, w, h uint8) {
		s := New(int(w%40), int(h%20))
		s.Reply = func([]byte) {}
		s.Write([]byte(in))
		s.Resize(int(h%30), int(w%15))
		s.Write([]byte(in))
		cols, rows := s.Size()
		for y := 0; y < rows; y++ {
			width := 0
			for _, c := range s.Row(y) {
				width += int(c.Width)
			}
			if width != cols {
				t.Fatalf("row %d is %d columns wide, want %d: %s", y, width, cols, strings.TrimSpace(fmt.Sprint(s.Row(y))))
			}
		}
		New(cols, rows).Write(s.Dump())
	})
}
