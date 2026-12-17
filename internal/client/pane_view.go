package client

import (
	"bytes"
	"fmt"

	"github.com/SujanPoudel1080/dajimux/internal/vt"
)

// paneView draws one pane's screen into a rectangle of the physical terminal.
// It remembers what it last drew and only sends the cells that changed.
type paneView struct {
	screen     *vt.Screen
	offX, offY int // top-left corner in terminal coordinates (1-based)
	w, h       int
	drawn      [][]vt.Cell // rows as last drawn; a nil row must be redrawn
}

func newPaneView(w, h int) *paneView {
	v := &paneView{screen: vt.New(w, h), offX: 1, offY: 1, w: max(w, 1), h: max(h, 1)}
	v.invalidate()
	return v
}

// invalidate forces the next draw to repaint every cell.
func (v *paneView) invalidate() {
	v.drawn = make([][]vt.Cell, v.h)
}

// place moves the view to a rectangle of the terminal.
func (v *paneView) place(offX, offY, w, h int) {
	offX, offY, w, h = max(offX, 1), max(offY, 1), max(w, 1), max(h, 1)
	if offX == v.offX && offY == v.offY && w == v.w && h == v.h {
		return
	}
	v.offX, v.offY, v.w, v.h = offX, offY, w, h
	v.screen.Resize(w, h)
	v.invalidate()
}

// at returns the sequence that moves the physical cursor to a pane cell (0-based).
func (v *paneView) at(x, y int) string {
	x, y = min(x, v.w-1), min(y, v.h-1)
	return fmt.Sprintf("\033[%d;%dH", v.offY+y, v.offX+x)
}

// row returns the cells visible in row y of the rectangle, padded or clipped
// when the program's screen is not the same size.
func (v *paneView) row(y int) []vt.Cell {
	w, h := v.screen.Size()
	if y < h && w == v.w {
		return v.screen.Row(y)
	}
	row := make([]vt.Cell, v.w)
	for i := range row {
		row[i] = vt.Blank()
	}
	if y < h {
		copy(row, v.screen.Row(y))
		if row[v.w-1].Width == 2 {
			row[v.w-1] = vt.Blank()
		}
	}
	return row
}

// draw appends the cells that changed since the last draw.
func (v *paneView) draw(b *bytes.Buffer) {
	var style vt.Style
	started := false
	for y := 0; y < v.h; y++ {
		row, old := v.row(y), v.drawn[y]
		first, last := 0, v.w-1
		if old != nil {
			for first < v.w && row[first] == old[first] {
				first++
			}
			if first == v.w {
				continue
			}
			for row[last] == old[last] {
				last--
			}
			if row[first].Width == 0 && first > 0 {
				first--
			}
			if row[last].Width == 2 {
				last++
			}
		}
		if !started {
			b.WriteString("\033[0m")
			started = true
		}
		b.WriteString(v.at(first, y))
		vt.AppendCells(b, row[first:last+1], &style, func(i int) string { return v.at(first+i, y) })
		v.drawn[y] = append(old[:0], row...)
	}
	vt.ResetStyle(b, &style)
}
