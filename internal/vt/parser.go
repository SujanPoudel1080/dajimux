package vt

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

type parseState uint8

const (
	stGround parseState = iota
	stEscape
	stEscapeInter // ESC followed by an intermediate byte such as '('
	stCSI
	stString    // OSC, DCS, APC, PM or SOS body
	stStringEsc // ESC seen inside a string
)

// maxString bounds OSC/APC bodies so a broken program cannot exhaust memory.
const maxString = 4 << 20

// parser keeps its state between writes, because the kernel may split a
// sequence or a UTF-8 character across two reads.
type parser struct {
	state parseState
	kind  byte // string introducer, or the ESC intermediate
	buf   []byte
	utf   []byte
}

// pending returns the bytes of a sequence or character that is still incomplete.
func (p *parser) pending() []byte {
	if len(p.utf) > 0 {
		return p.utf
	}
	switch p.state {
	case stEscape:
		return []byte{0x1b}
	case stEscapeInter:
		return []byte{0x1b, p.kind}
	case stCSI:
		return append([]byte("\033["), p.buf...)
	case stString:
		return append([]byte{0x1b, p.kind}, p.buf...)
	case stStringEsc:
		return append(append([]byte{0x1b, p.kind}, p.buf...), 0x1b)
	}
	return nil
}

// Write interprets program output. It never fails.
func (s *Screen) Write(data []byte) (int, error) {
	for _, b := range data {
		s.step(b)
	}
	return len(data), nil
}

func (s *Screen) step(b byte) {
	p := &s.parser

	if len(p.utf) > 0 {
		if b&0xC0 == 0x80 {
			p.utf = append(p.utf, b)
			if utf8.FullRune(p.utf) {
				r, _ := utf8.DecodeRune(p.utf)
				p.utf = p.utf[:0]
				s.put(r)
			}
			return
		}
		p.utf = p.utf[:0]
		s.put(utf8.RuneError)
	}

	switch p.state {
	case stString:
		switch {
		case b == 0x1b:
			p.state = stStringEsc
		case b == 0x07 && p.kind == ']':
			s.finishString()
		case b == 0x18 || b == 0x1a:
			p.state = stGround
		case len(p.buf) < maxString:
			p.buf = append(p.buf, b)
		}
		return
	case stStringEsc:
		if b == '\\' {
			s.finishString()
			return
		}
		p.state = stEscape // string aborted by a new sequence
	}

	if b < 0x20 || b == 0x7f {
		s.control(b)
		return
	}

	switch p.state {
	case stGround:
		switch {
		case b < 0x80:
			s.put(rune(b))
		case b >= 0xC2 && b <= 0xF4:
			p.utf = append(p.utf[:0], b)
		default:
			s.put(utf8.RuneError)
		}
	case stEscape:
		s.escape(b)
	case stEscapeInter:
		if b < 0x30 {
			return
		}
		p.state = stGround
		switch {
		case p.kind == '(':
			s.cur.charset[0] = b
		case p.kind == ')':
			s.cur.charset[1] = b
		case p.kind == '#' && b == '8': // DECALN test pattern
			for y := 0; y < s.h; y++ {
				for x := range s.Row(y) {
					s.Row(y)[x] = Cell{Rune: 'E', Width: 1}
				}
			}
		}
	case stCSI:
		if b < 0x40 {
			if len(p.buf) < 256 {
				p.buf = append(p.buf, b)
			}
			return
		}
		p.state = stGround
		s.csi(string(p.buf), b)
	}
}

func (s *Screen) control(b byte) {
	switch b {
	case 0x07:
		s.pass([]byte{b})
	case 0x08:
		s.moveTo(s.cur.x-1, s.cur.y)
	case 0x09:
		s.tab(1)
	case 0x0a, 0x0b, 0x0c:
		s.lineFeed()
		if s.newline {
			s.cur.x = 0
		}
	case 0x0d:
		s.moveTo(0, s.cur.y)
	case 0x0e:
		s.cur.shift = 1
	case 0x0f:
		s.cur.shift = 0
	case 0x18, 0x1a:
		s.parser.state = stGround
	case 0x1b:
		s.parser.state = stEscape
	}
}

func (s *Screen) escape(b byte) {
	p := &s.parser
	p.state = stGround
	switch b {
	case '[':
		p.state, p.buf = stCSI, p.buf[:0]
	case ']', 'P', '_', '^', 'X':
		p.state, p.kind, p.buf = stString, b, p.buf[:0]
	case '7':
		s.saveCursor()
	case '8':
		s.restoreCursor()
	case 'D':
		s.lineFeed()
	case 'E':
		s.lineFeed()
		s.cur.x = 0
	case 'M':
		s.reverseLineFeed()
	case 'H':
		s.tabs[s.cur.x] = true
	case 'c':
		s.reset()
	case '=':
		s.modes.AppKeypad = true
	case '>':
		s.modes.AppKeypad = false
	default:
		if b < 0x30 {
			p.state, p.kind = stEscapeInter, b
		}
	}
}

func (s *Screen) pass(seq []byte) {
	if s.Pass != nil {
		s.Pass(seq)
	}
}

func (s *Screen) reply(format string, args ...any) {
	if s.Reply != nil {
		s.Reply([]byte(fmt.Sprintf(format, args...)))
	}
}

func (s *Screen) finishString() {
	p := &s.parser
	p.state = stGround
	switch p.kind {
	case ']':
		if body, ok := bytes.CutPrefix(p.buf, []byte("8;")); ok {
			s.cur.style.Link = ""
			if !bytes.HasSuffix(body, []byte(";")) {
				s.cur.style.Link = string(body)
			}
			return
		}
		s.pass([]byte("\033]" + string(p.buf) + "\033\\"))
	case '_':
		s.pass([]byte("\033_" + string(p.buf) + "\033\\"))
	}
}

// params splits a CSI parameter string. Missing values are -1; sub-parameters
// separated by colons stay attached to their parameter.
func params(str string) [][]int {
	var out [][]int
	for _, field := range strings.Split(str, ";") {
		var sub []int
		for _, v := range strings.Split(field, ":") {
			n, err := strconv.Atoi(v)
			if err != nil {
				n = -1
			}
			sub = append(sub, min(n, 1<<16))
		}
		out = append(out, sub)
	}
	return out
}

func (s *Screen) csi(body string, final byte) {
	prefix, inter := byte(0), byte(0)
	if body != "" && body[0] >= 0x3c && body[0] <= 0x3f {
		prefix, body = body[0], body[1:]
	}
	if i := strings.IndexFunc(body, func(r rune) bool { return r < 0x30 }); i >= 0 {
		inter, body = body[i], body[:i]
	}
	ps := params(body)
	arg := func(i, def int) int {
		if i < len(ps) && ps[i][0] >= 0 {
			return ps[i][0]
		}
		return def
	}
	if prefix != 0 || inter != 0 {
		s.csiPrivate(prefix, inter, final, ps, arg)
		return
	}

	n := max(arg(0, 1), 1)
	inRegion := s.cur.y >= s.top && s.cur.y <= s.bot

	switch final {
	case 'A', 'k':
		s.moveVert(-n)
	case 'B', 'e':
		s.moveVert(n)
	case 'C', 'a':
		s.moveTo(s.cur.x+n, s.cur.y)
	case 'D', 'j':
		s.moveTo(s.cur.x-n, s.cur.y)
	case 'E':
		s.moveVert(n)
		s.cur.x = 0
	case 'F':
		s.moveVert(-n)
		s.cur.x = 0
	case 'G', '`':
		s.moveTo(n-1, s.cur.y)
	case 'H', 'f':
		s.moveAbs(max(arg(1, 1), 1)-1, n-1)
	case 'd':
		s.moveAbs(s.cur.x, n-1)
	case 'I':
		s.tab(n)
	case 'Z':
		s.tab(-n)
	case 'J':
		s.eraseDisplay(arg(0, 0))
	case 'K':
		s.eraseLine(arg(0, 0))
	case 'X':
		s.erase(s.cur.y, s.cur.x, s.cur.x+n)
	case '@':
		s.insertCells(n)
	case 'P':
		s.deleteCells(n)
	case 'L':
		if inRegion {
			s.scrollDown(s.cur.y, s.bot, n)
			s.moveTo(0, s.cur.y)
		}
	case 'M':
		if inRegion {
			s.scrollUp(s.cur.y, s.bot, n)
			s.moveTo(0, s.cur.y)
		}
	case 'S':
		s.scrollUp(s.top, s.bot, n)
	case 'T':
		s.scrollDown(s.top, s.bot, n)
	case 'b': // repeat the last character; ncurses on Linux uses this
		if s.last != 0 {
			for i := 0; i < min(n, s.w*s.h); i++ {
				s.put(s.last)
			}
		}
	case 'g':
		switch arg(0, 0) {
		case 0:
			s.tabs[s.cur.x] = false
		case 3:
			clear(s.tabs)
		}
	case 'r':
		top, bot := n-1, arg(1, s.h)-1
		if bot < 0 || bot >= s.h {
			bot = s.h - 1
		}
		if top < bot {
			s.top, s.bot = top, bot
			s.moveAbs(0, 0)
		}
	case 's':
		s.saveCursor()
	case 'u':
		s.restoreCursor()
	case 'm':
		s.sgr(ps)
	case 'h', 'l':
		for i := range ps {
			switch ps[i][0] {
			case 4:
				s.insert = final == 'h'
			case 20:
				s.newline = final == 'h'
			}
		}
	case 'n':
		switch arg(0, 0) {
		case 5:
			s.reply("\033[0n")
		case 6:
			y := s.cur.y
			if s.cur.origin {
				y -= s.top
			}
			s.reply("\033[%d;%dR", y+1, s.cur.x+1)
		}
	case 'c':
		if arg(0, 0) == 0 {
			s.reply("\033[?62;22c")
		}
	case 't':
		if arg(0, 0) == 18 {
			s.reply("\033[8;%d;%dt", s.h, s.w)
		}
	}
}

func (s *Screen) eraseDisplay(mode int) {
	switch mode {
	case 0:
		s.eraseLine(0)
		for y := s.cur.y + 1; y < s.h; y++ {
			s.erase(y, 0, s.w)
		}
	case 1:
		for y := 0; y < s.cur.y; y++ {
			s.erase(y, 0, s.w)
		}
		s.eraseLine(1)
	case 2:
		for y := 0; y < s.h; y++ {
			s.erase(y, 0, s.w)
		}
	}
}

func (s *Screen) eraseLine(mode int) {
	switch mode {
	case 0:
		s.erase(s.cur.y, s.cur.x, s.w)
	case 1:
		s.erase(s.cur.y, 0, s.cur.x+1)
	case 2:
		s.erase(s.cur.y, 0, s.w)
	}
}

func (s *Screen) csiPrivate(prefix, inter, final byte, ps [][]int, arg func(i, def int) int) {
	switch {
	case prefix == '?' && inter == 0 && (final == 'h' || final == 'l'):
		for i := range ps {
			s.setPrivateMode(ps[i][0], final == 'h')
		}
	case prefix == '?' && inter == 0 && final == 'J':
		s.eraseDisplay(arg(0, 0))
	case prefix == '?' && inter == 0 && final == 'K':
		s.eraseLine(arg(0, 0))
	case prefix == '?' && inter == '$' && final == 'p':
		s.reply("\033[?%d;%d$y", arg(0, 0), s.modeStatus(arg(0, 0)))
	case prefix == '>' && inter == 0 && final == 'c':
		s.reply("\033[>0;10;1c")
	case prefix == 0 && inter == '!' && final == 'p':
		s.softReset()
	case prefix == 0 && inter == ' ' && final == 'q':
		s.modes.CursorShape = min(max(arg(0, 0), 0), 6)
	}
}

func (s *Screen) setPrivateMode(mode int, on bool) {
	switch mode {
	case 1:
		s.modes.AppCursor = on
	case 6:
		s.cur.origin = on
		s.moveAbs(0, 0)
	case 7:
		s.autowrap = on
		s.cur.wrap = s.cur.wrap && on
	case 25:
		s.modes.CursorHidden = !on
	case 47, 1047:
		s.setAlt(on, false)
	case 1048:
		if on {
			s.saveCursor()
		} else {
			s.restoreCursor()
		}
	case 1049:
		s.setAlt(on, true)
	case 2004:
		s.modes.BracketedPaste = on
	}
}

// modeStatus answers DECRQM: 1 set, 2 reset, 0 not recognised.
func (s *Screen) modeStatus(mode int) int {
	var on bool
	switch mode {
	case 1:
		on = s.modes.AppCursor
	case 6:
		on = s.cur.origin
	case 7:
		on = s.autowrap
	case 25:
		on = !s.modes.CursorHidden
	case 47, 1047, 1049:
		on = s.useAlt
	case 2004:
		on = s.modes.BracketedPaste
	default:
		return 0
	}
	if on {
		return 1
	}
	return 2
}

func (s *Screen) sgr(ps [][]int) {
	st := &s.cur.style
	for i := 0; i < len(ps); i++ {
		p := ps[i]
		switch c := max(p[0], 0); {
		case c == 0:
			*st = Style{Link: st.Link}
		case c == 1:
			st.Attr |= AttrBold
		case c == 2:
			st.Attr |= AttrFaint
		case c == 3:
			st.Attr |= AttrItalic
		case c == 4:
			st.Underline = 1
			if len(p) > 1 && p[1] >= 0 && p[1] <= 5 {
				st.Underline = uint8(p[1])
			}
		case c == 5 || c == 6:
			st.Attr |= AttrBlink
		case c == 7:
			st.Attr |= AttrReverse
		case c == 8:
			st.Attr |= AttrConceal
		case c == 9:
			st.Attr |= AttrStrike
		case c == 21:
			st.Underline = 2
		case c == 22:
			st.Attr &^= AttrBold | AttrFaint
		case c == 23:
			st.Attr &^= AttrItalic
		case c == 24:
			st.Underline = 0
		case c == 25:
			st.Attr &^= AttrBlink
		case c == 27:
			st.Attr &^= AttrReverse
		case c == 28:
			st.Attr &^= AttrConceal
		case c == 29:
			st.Attr &^= AttrStrike
		case c == 53:
			st.Attr |= AttrOverline
		case c == 55:
			st.Attr &^= AttrOverline
		case c >= 30 && c <= 37:
			st.Fg = colorIndexed | Color(c-30)
		case c >= 40 && c <= 47:
			st.Bg = colorIndexed | Color(c-40)
		case c >= 90 && c <= 97:
			st.Fg = colorIndexed | Color(c-90+8)
		case c >= 100 && c <= 107:
			st.Bg = colorIndexed | Color(c-100+8)
		case c == 39:
			st.Fg = 0
		case c == 49:
			st.Bg = 0
		case c == 59:
			st.Ul = 0
		case c == 38 || c == 48 || c == 58:
			col, used, ok := extendedColor(ps[i:])
			i += used
			if !ok {
				continue
			}
			switch c {
			case 38:
				st.Fg = col
			case 48:
				st.Bg = col
			case 58:
				st.Ul = col
			}
		}
	}
}

// extendedColor parses 38;5;n, 38;2;r;g;b and their colon forms. It returns
// how many following parameters were consumed.
func extendedColor(ps [][]int) (c Color, used int, ok bool) {
	var v []int
	if len(ps[0]) > 1 {
		v = ps[0][1:]
		if v[0] == 2 && len(v) >= 5 { // 38:2:<colourspace>:r:g:b
			v = append([]int{2}, v[2:]...)
		}
	} else {
		for _, p := range ps[1:min(len(ps), 5)] {
			v = append(v, p[0])
		}
		if len(v) > 0 && v[0] == 5 {
			used = min(2, len(v))
		} else if len(v) > 0 && v[0] == 2 {
			used = len(v)
		}
	}
	channel := func(i int) Color { return Color(min(max(v[i], 0), 255)) }
	switch {
	case len(v) >= 2 && v[0] == 5:
		return colorIndexed | channel(1), used, true
	case len(v) >= 4 && v[0] == 2:
		return colorRGB | channel(1)<<16 | channel(2)<<8 | channel(3), used, true
	}
	return 0, used, false
}
