package vt

import (
	"bytes"
	"fmt"
)

// AppendCells writes cells to b as styled text, starting where the physical
// cursor is. at(i) must return the sequence that moves the cursor to cell i; it
// is used after characters whose width terminals disagree on.
func AppendCells(b *bytes.Buffer, cells []Cell, style *Style, at func(i int) string) {
	for i := 0; i < len(cells); i++ {
		c := cells[i]
		if c.Width == 0 {
			continue
		}
		if c.Style != *style {
			if c.Style.Link != style.Link {
				link := c.Style.Link
				if link == "" {
					link = ";"
				}
				b.WriteString("\033]8;" + link + "\033\\")
			}
			b.WriteString(c.Style.SGR())
			*style = c.Style
		}
		if n := blankRun(cells[i:]); n > 8 {
			fmt.Fprintf(b, "\033[%dX", n)
			i += n - 1
			if i+1 < len(cells) {
				b.WriteString(at(i + 1))
			}
			continue
		}
		b.WriteRune(c.Rune)
		b.WriteString(c.Comb)
		next := i + int(c.Width)
		if next < len(cells) && (c.Width == 2 || c.Comb != "" || c.Rune >= 0x2600) {
			b.WriteString(at(next))
		}
	}
}

// blankRun counts leading empty cells with default colours.
func blankRun(cells []Cell) int {
	n := 0
	for n < len(cells) && cells[n] == Blank() {
		n++
	}
	return n
}

// ResetStyle writes the sequences that return to default rendition.
func ResetStyle(b *bytes.Buffer, style *Style) {
	if style.Link != "" {
		b.WriteString("\033]8;;\033\\")
	}
	if *style != (Style{}) {
		b.WriteString("\033[0m")
	}
	*style = Style{}
}

const resetPen = "\033[0m\017\033(B\033)B"

// Dump returns a sequence that recreates this screen on another one of the
// same size, including the hidden primary screen while a full-screen program
// is running.
func (s *Screen) Dump() []byte {
	var b bytes.Buffer
	b.WriteString("\033c")

	dumpGrid(&b, &s.primary)
	dumpCursor(&b, s.primary.saved)
	if s.useAlt {
		b.WriteString("\033[?1049h" + resetPen)
		dumpGrid(&b, &s.alternate)
		dumpCursor(&b, s.alternate.saved)
	}
	b.WriteString("\0337" + resetPen)

	if s.top != 0 || s.bot != s.h-1 {
		fmt.Fprintf(&b, "\033[%d;%dr", s.top+1, s.bot+1)
	}
	for x, set := range s.tabs[:s.w] {
		if set == (x%8 == 0) {
			continue
		}
		fmt.Fprintf(&b, "\033[1;%dH", x+1)
		if set {
			b.WriteString("\033H")
		} else {
			b.WriteString("\033[g")
		}
	}

	for _, m := range []struct {
		on  bool
		seq string
	}{
		{!s.autowrap, "\033[?7l"},
		{s.insert, "\033[4h"},
		{s.newline, "\033[20h"},
		{s.modes.CursorHidden, "\033[?25l"},
		{s.modes.AppCursor, "\033[?1h"},
		{s.modes.AppKeypad, "\033="},
		{s.modes.BracketedPaste, "\033[?2004h"},
		{s.modes.CursorShape != 0, fmt.Sprintf("\033[%d q", s.modes.CursorShape)},
		{s.cur.origin, "\033[?6h"},
		{s.cur.style.Link != "", "\033]8;" + s.cur.style.Link + "\033\\"},
	} {
		if m.on {
			b.WriteString(m.seq)
		}
	}

	cur := s.cur
	if cur.origin {
		cur.y = max(cur.y-s.top, 0)
	}
	dumpCursor(&b, cur)
	b.Write(s.parser.pending())
	return b.Bytes()
}

func dumpGrid(b *bytes.Buffer, g *grid) {
	var st Style
	for y, row := range g.rows {
		end := len(row)
		for end > 0 && row[end-1] == Blank() {
			end--
		}
		if end == 0 {
			continue
		}
		fmt.Fprintf(b, "\033[%d;1H", y+1)
		AppendCells(b, row[:end], &st, func(i int) string {
			return fmt.Sprintf("\033[%d;%dH", y+1, i+1)
		})
	}
	ResetStyle(b, &st)
}

func dumpCursor(b *bytes.Buffer, c cursor) {
	fmt.Fprintf(b, "\033[%d;%dH%s", c.y+1, c.x+1, c.style.SGR())
	for i, set := range c.charset {
		if set != 0 {
			b.Write([]byte{0x1b, "()"[i], set})
		}
	}
	if c.shift == 1 {
		b.WriteByte(0x0e)
	}
}
