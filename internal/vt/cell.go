// Package vt implements an in-memory terminal screen. It interprets the escape
// sequences programs emit and keeps the resulting grid of cells, so a pane can
// be drawn anywhere on a shared physical terminal.
package vt

import (
	"fmt"
	"strings"
)

// Color is a terminal colour. The zero value is the terminal's default.
type Color uint32

const (
	colorIndexed Color = 1 << 24
	colorRGB     Color = 2 << 24
	colorKind    Color = 0xff << 24
)

// Text attributes, as a bit set.
const (
	AttrBold uint16 = 1 << iota
	AttrFaint
	AttrItalic
	AttrBlink
	AttrReverse
	AttrConceal
	AttrStrike
	AttrOverline
)

// Style is the set of rendition attributes applied to a cell.
type Style struct {
	Fg, Bg, Ul Color
	Attr       uint16
	Underline  uint8  // 0 none, 1 single, 2 double, 3 curly, 4 dotted, 5 dashed
	Link       string // OSC 8 "params;uri", empty for none
}

// SGR returns the escape sequence that selects this style from any prior state.
func (s Style) SGR() string {
	var b strings.Builder
	b.WriteString("\033[0")
	for i, code := range []string{"1", "2", "3", "5", "7", "8", "9", "53"} {
		if s.Attr&(1<<i) != 0 {
			b.WriteString(";" + code)
		}
	}
	switch {
	case s.Underline == 1:
		b.WriteString(";4")
	case s.Underline > 1:
		fmt.Fprintf(&b, ";4:%d", s.Underline)
	}
	writeColor(&b, s.Fg, 30, 90, 38)
	writeColor(&b, s.Bg, 40, 100, 48)
	writeColor(&b, s.Ul, -1, -1, 58)
	b.WriteByte('m')
	return b.String()
}

func writeColor(b *strings.Builder, c Color, base, bright, extended int) {
	switch c & colorKind {
	case colorIndexed:
		n := int(c & 0xff)
		switch {
		case base >= 0 && n < 8:
			fmt.Fprintf(b, ";%d", base+n)
		case base >= 0 && n < 16:
			fmt.Fprintf(b, ";%d", bright+n-8)
		default:
			fmt.Fprintf(b, ";%d;5;%d", extended, n)
		}
	case colorRGB:
		fmt.Fprintf(b, ";%d;2;%d;%d;%d", extended, c>>16&0xff, c>>8&0xff, c&0xff)
	}
}

// Cell is one character position. A wide character occupies a cell with
// Width 2 followed by a continuation cell with Width 0.
type Cell struct {
	Rune  rune
	Comb  string // combining marks attached to Rune
	Width uint8
	Style Style
}

func blank(st Style) Cell {
	return Cell{Rune: ' ', Width: 1, Style: Style{Bg: st.Bg}}
}

// Blank returns an empty cell with default colours.
func Blank() Cell { return blank(Style{}) }
