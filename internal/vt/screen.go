package vt

import "strings"

// Modes holds terminal modes that affect how the outer terminal must behave
// while a pane is focused.
type Modes struct {
	CursorHidden   bool
	AppCursor      bool // DECCKM
	AppKeypad      bool // DECKPAM
	BracketedPaste bool
	CursorShape    int // DECSCUSR parameter
}

type cursor struct {
	x, y    int
	wrap    bool // next printable character wraps first
	style   Style
	charset [2]byte
	shift   int
	origin  bool
}

type grid struct {
	rows  [][]Cell
	saved cursor
}

// Screen is a terminal emulator with a fixed-size grid. It is not safe for
// concurrent use.
type Screen struct {
	// Reply, if set, receives answers to queries such as "report cursor position".
	Reply func([]byte)
	// Pass, if set, receives sequences that only the physical terminal can act
	// on: the bell, window titles, clipboard writes and Kitty graphics.
	Pass func([]byte)

	w, h      int
	primary   grid
	alternate grid
	useAlt    bool
	cur       cursor
	top, bot  int // scroll region, 0-based inclusive
	autowrap  bool
	insert    bool
	newline   bool
	tabs      []bool
	modes     Modes
	last      rune
	parser    parser
}

// New creates a blank screen of w columns and h rows.
func New(w, h int) *Screen {
	s := &Screen{w: max(w, 1), h: max(h, 1)}
	s.reset()
	return s
}

func (s *Screen) reset() {
	s.primary = grid{rows: newRows(s.w, s.h)}
	s.alternate = grid{rows: newRows(s.w, s.h)}
	s.useAlt = false
	s.softReset()
	s.modes = Modes{}
	s.cur = cursor{}
	s.newline = false
	s.tabs = nil
	s.growTabs()
}

func (s *Screen) softReset() {
	s.top, s.bot = 0, s.h-1
	s.autowrap = true
	s.insert = false
	s.cur.origin = false
	s.cur.style = Style{}
	s.cur.charset = [2]byte{}
	s.cur.shift = 0
	s.modes.CursorHidden = false
	s.modes.AppCursor = false
	s.modes.AppKeypad = false
}

func newRows(w, h int) [][]Cell {
	rows := make([][]Cell, h)
	for i := range rows {
		rows[i] = newRow(w, Style{})
	}
	return rows
}

func newRow(w int, st Style) []Cell {
	row := make([]Cell, w)
	b := blank(st)
	for i := range row {
		row[i] = b
	}
	return row
}

func (s *Screen) growTabs() {
	for len(s.tabs) < s.w {
		s.tabs = append(s.tabs, len(s.tabs)%8 == 0)
	}
}

func (s *Screen) grid() *grid {
	if s.useAlt {
		return &s.alternate
	}
	return &s.primary
}

// Size returns the number of columns and rows.
func (s *Screen) Size() (w, h int) { return s.w, s.h }

// Cursor returns the 0-based cursor column and row.
func (s *Screen) Cursor() (x, y int) { return s.cur.x, s.cur.y }

// Modes returns the modes the running program has selected.
func (s *Screen) Modes() Modes { return s.modes }

// Row returns row y. The caller must not modify or retain it.
func (s *Screen) Row(y int) []Cell { return s.grid().rows[y] }

// Text returns row y as plain text without trailing spaces.
func (s *Screen) Text(y int) string {
	var b strings.Builder
	for _, c := range s.Row(y) {
		if c.Width > 0 {
			b.WriteRune(c.Rune)
			b.WriteString(c.Comb)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// Resize changes the grid size. Text is not reflowed; when the screen gets
// shorter, rows scroll off the top so the cursor stays visible.
func (s *Screen) Resize(w, h int) {
	w, h = max(w, 1), max(h, 1)
	if w == s.w && h == s.h {
		return
	}
	resize := func(g *grid, cy int) int {
		drop := max(cy-h+1, 0)
		rows := g.rows[drop:]
		out := newRows(w, h)
		for i := range out {
			if i < len(rows) {
				copy(out[i], rows[i])
				if last := out[i][w-1]; last.Width == 2 {
					out[i][w-1] = blank(last.Style)
				}
			}
		}
		g.rows = out
		g.saved.x = min(g.saved.x, w-1)
		g.saved.y = min(max(g.saved.y-drop, 0), h-1)
		return drop
	}
	if s.useAlt {
		resize(&s.primary, s.primary.saved.y)
		s.cur.y -= resize(&s.alternate, s.cur.y)
	} else {
		s.cur.y -= resize(&s.primary, s.cur.y)
		resize(&s.alternate, 0)
	}
	s.w, s.h = w, h
	s.cur.x = min(s.cur.x, w-1)
	s.cur.wrap = false
	s.top, s.bot = 0, h-1
	s.growTabs()
}

func (s *Screen) moveTo(x, y int) {
	s.cur.x = min(max(x, 0), s.w-1)
	s.cur.y = min(max(y, 0), s.h-1)
	s.cur.wrap = false
}

// moveAbs moves to a row and column given by the program, honouring origin mode.
func (s *Screen) moveAbs(x, y int) {
	if s.cur.origin {
		y = min(max(y+s.top, s.top), s.bot)
	}
	s.moveTo(x, y)
}

func (s *Screen) moveVert(n int) {
	y := s.cur.y + n
	if n < 0 && s.cur.y >= s.top {
		y = max(y, s.top)
	}
	if n > 0 && s.cur.y <= s.bot {
		y = min(y, s.bot)
	}
	s.moveTo(s.cur.x, y)
}

func (s *Screen) scrollUp(top, bot, n int) {
	rows := s.grid().rows
	n = min(n, bot-top+1)
	copy(rows[top:bot+1], rows[top+n:bot+1])
	for y := bot - n + 1; y <= bot; y++ {
		rows[y] = newRow(s.w, s.cur.style)
	}
}

func (s *Screen) scrollDown(top, bot, n int) {
	rows := s.grid().rows
	n = min(n, bot-top+1)
	copy(rows[top+n:bot+1], rows[top:bot+1-n])
	for y := top; y < top+n; y++ {
		rows[y] = newRow(s.w, s.cur.style)
	}
}

func (s *Screen) lineFeed() {
	s.cur.wrap = false
	if s.cur.y == s.bot {
		s.scrollUp(s.top, s.bot, 1)
	} else if s.cur.y < s.h-1 {
		s.cur.y++
	}
}

func (s *Screen) reverseLineFeed() {
	s.cur.wrap = false
	if s.cur.y == s.top {
		s.scrollDown(s.top, s.bot, 1)
	} else if s.cur.y > 0 {
		s.cur.y--
	}
}

// splitWide blanks both halves of a wide character that column x cuts in two.
func (s *Screen) splitWide(row []Cell, x int) {
	if x > 0 && x < s.w && row[x].Width == 0 {
		row[x-1] = blank(row[x-1].Style)
		row[x] = blank(row[x].Style)
	}
}

// erase blanks columns from (inclusive) to to (exclusive) of row y.
func (s *Screen) erase(y, from, to int) {
	from, to = max(from, 0), min(to, s.w)
	if from >= to {
		return
	}
	row := s.Row(y)
	s.splitWide(row, from)
	s.splitWide(row, to)
	b := blank(s.cur.style)
	for x := from; x < to; x++ {
		row[x] = b
	}
}

func (s *Screen) insertCells(n int) {
	row := s.Row(s.cur.y)
	n = min(n, s.w-s.cur.x)
	s.splitWide(row, s.cur.x)
	copy(row[s.cur.x+n:], row[s.cur.x:s.w-n])
	b := blank(s.cur.style)
	for x := s.cur.x; x < s.cur.x+n; x++ {
		row[x] = b
	}
	if last := row[s.w-1]; last.Width == 2 {
		row[s.w-1] = blank(last.Style)
	}
}

func (s *Screen) deleteCells(n int) {
	row := s.Row(s.cur.y)
	n = min(n, s.w-s.cur.x)
	s.splitWide(row, s.cur.x)
	s.splitWide(row, s.cur.x+n)
	copy(row[s.cur.x:], row[s.cur.x+n:])
	b := blank(s.cur.style)
	for x := s.w - n; x < s.w; x++ {
		row[x] = b
	}
}

// lineDrawing maps 0x5f..0x7e in the DEC special graphics set, which ncurses
// programs use for borders.
var lineDrawing = []rune(" ◆▒␉␌␍␊°±␤␋┘┐┌└┼⎺⎻─⎼⎽├┤┴┬│≤≥π≠£·")

func (s *Screen) put(r rune) {
	if s.cur.charset[s.cur.shift] == '0' && r >= 0x5f && r <= 0x7e {
		r = lineDrawing[r-0x5f]
	}
	width := RuneWidth(r)
	row := s.Row(s.cur.y)
	if width == 0 {
		x := s.cur.x
		if !s.cur.wrap {
			x--
		}
		if x > 0 && row[x].Width == 0 {
			x--
		}
		if x >= 0 && len(row[x].Comb) < 32 {
			row[x].Comb += string(r)
		}
		return
	}
	if width > s.w {
		return
	}
	if s.cur.wrap || s.cur.x+width > s.w {
		if s.autowrap {
			s.lineFeed()
			s.cur.x = 0
			row = s.Row(s.cur.y)
		} else {
			s.cur.x = s.w - width
		}
		s.cur.wrap = false
	}
	if s.insert {
		s.insertCells(width)
	}
	x := s.cur.x
	s.splitWide(row, x)
	s.splitWide(row, x+width)
	row[x] = Cell{Rune: r, Width: uint8(width), Style: s.cur.style}
	if width == 2 {
		row[x+1] = Cell{Style: s.cur.style}
	}
	s.last = r
	if x+width >= s.w {
		s.cur.x = s.w - 1
		s.cur.wrap = s.autowrap
	} else {
		s.cur.x = x + width
	}
}

// tab moves n tab stops forward, or backward when n is negative.
func (s *Screen) tab(n int) {
	x := s.cur.x
	for ; n > 0 && x < s.w-1; n-- {
		x++
		for x < s.w-1 && !s.tabs[x] {
			x++
		}
	}
	for ; n < 0 && x > 0; n++ {
		x--
		for x > 0 && !s.tabs[x] {
			x--
		}
	}
	s.moveTo(x, s.cur.y)
}

func (s *Screen) saveCursor() { s.grid().saved = s.cur }

func (s *Screen) restoreCursor() {
	s.cur = s.grid().saved
	s.cur.x = min(s.cur.x, s.w-1)
	s.cur.y = min(s.cur.y, s.h-1)
}

func (s *Screen) setAlt(on, saveCursor bool) {
	if on == s.useAlt {
		return
	}
	if on {
		if saveCursor {
			s.saveCursor()
		}
		s.useAlt = true
		s.alternate.rows = newRows(s.w, s.h)
		return
	}
	s.useAlt = false
	if saveCursor {
		s.restoreCursor()
	}
}
