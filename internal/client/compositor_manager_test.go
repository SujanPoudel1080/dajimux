package client

import (
	"strings"
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
	"github.com/SujanPoudel1080/dajimux/internal/vt"
)

// display is a physical terminal that shows what a CompositorManager draws.
type display struct {
	*vt.Screen
	mgr     *CompositorManager
	state   protocol.LayoutStatePayload
	overlay bool
}

func newDisplay(state protocol.LayoutStatePayload) *display {
	return &display{Screen: vt.New(80, 24), mgr: NewCompositorManager(), state: state}
}

func (d *display) feed(pane, ansi string) {
	frame := protocol.FrameUpdatePayload{PaneID: pane, ANSI: []byte(ansi)}
	d.Write(d.mgr.Feed(d.state, 80, 24, frame, d.overlay))
}

func (d *display) paint() { d.Write(d.mgr.Paint(d.state, 80, 24)) }

// at returns n columns of text starting at a 1-based terminal position.
func (d *display) at(row, col, n int) string {
	var b strings.Builder
	for _, c := range d.Row(row - 1)[col-1 : col-1+n] {
		if c.Width > 0 {
			b.WriteRune(c.Rune)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func (d *display) wantAt(t *testing.T, row, col int, want string) {
	t.Helper()
	if got := d.at(row, col, max(len(want)+2, 10)); got != want {
		t.Errorf("at %d;%d: got %q, want %q", row, col, got, want)
	}
}

func onePane() protocol.LayoutStatePayload {
	return protocol.LayoutStatePayload{Panes: []protocol.PaneInfo{
		{ID: "p1", X: 0, Y: 1, W: 80, H: 22, IsActive: true},
	}}
}

// twoPanes puts p1 at columns 2-39 and p2 at 42-79, both on rows 3-22.
func twoPanes() protocol.LayoutStatePayload {
	return protocol.LayoutStatePayload{Panes: []protocol.PaneInfo{
		{ID: "p1", X: 0, Y: 1, W: 40, H: 22, IsActive: true},
		{ID: "p2", X: 40, Y: 1, W: 40, H: 22},
	}}
}

func TestCompositorScrolls(t *testing.T) {
	d := newDisplay(onePane())
	d.feed("p1", "first")
	for i := 0; i < 30; i++ {
		d.feed("p1", "\r\nnext")
	}
	d.feed("p1", "\r\nlast")
	d.wantAt(t, 22, 1, "next")
	d.wantAt(t, 23, 1, "last")
	d.wantAt(t, 24, 1, "") // the status bar row is never touched
}

func TestCompositorKeepsPanesApart(t *testing.T) {
	d := newDisplay(twoPanes())
	d.feed("p1", "left")
	long := strings.Repeat("x", 38)
	d.feed("p2", "right\r\n"+long+"wrapped\r\n\033[2;1H\033[L\033[999;1Hbottom\033[2J\033[Hright")
	d.wantAt(t, 3, 2, "left")
	d.wantAt(t, 3, 42, "right")
	d.wantAt(t, 22, 42, "")
	for row := 1; row <= 24; row++ {
		for _, col := range []int{1, 40, 41, 80} { // border columns
			if got := d.at(row, col, 1); got != "" {
				t.Errorf("border at %d;%d overwritten with %q", row, col, got)
			}
		}
	}
}

func TestCompositorCursorFollowsActivePane(t *testing.T) {
	d := newDisplay(twoPanes())
	d.feed("p1", "\033[?2004h$ ab")
	d.feed("p2", "\033[?1h\033[?25lbackground")
	if x, y := d.Cursor(); x != 5 || y != 2 {
		t.Errorf("cursor at %d,%d, want 5,2", x, y)
	}
	if got, want := d.Modes(), (vt.Modes{}); got != want {
		t.Errorf("modes = %+v, want %+v", got, want)
	}
	if !d.mgr.WantsPasteMarkers("p1") || d.mgr.WantsPasteMarkers("p2") {
		t.Error("paste markers must follow each pane's own setting")
	}

	d.state.Panes[0].IsActive, d.state.Panes[1].IsActive = false, true
	d.paint()
	if got, want := d.Modes(), (vt.Modes{AppCursor: true, CursorHidden: true}); got != want {
		t.Errorf("after focus change: modes = %+v, want %+v", got, want)
	}
}

func TestCompositorZoomKeepsHiddenPaneUpToDate(t *testing.T) {
	d := newDisplay(twoPanes())
	d.feed("p2", "before")
	d.state.IsMonocle = true
	d.state.Panes[0].W = 80
	d.feed("p1", "zoomed")
	d.feed("p2", "\r\nwhile hidden")
	d.wantAt(t, 2, 1, "zoomed")
	if got := d.at(4, 42, 20); got != "" {
		t.Errorf("hidden pane was drawn: %q", got)
	}

	d.state = twoPanes()
	d.paint()
	d.wantAt(t, 3, 42, "before")
	d.wantAt(t, 4, 42, "while hidden")
}

func TestCompositorOverlay(t *testing.T) {
	d := newDisplay(onePane())
	d.feed("p1", "shell")
	d.overlay = true
	d.Write([]byte("\033[2;1HOVERLAY"))
	d.feed("p1", "\r\nunder it")
	d.wantAt(t, 2, 1, "OVERLAY")
	d.wantAt(t, 3, 1, "")

	d.overlay = false
	d.mgr.Invalidate()
	d.paint()
	d.wantAt(t, 2, 1, "shell")
	d.wantAt(t, 3, 1, "under it")
}

func TestCompositorOutputBeforeLayout(t *testing.T) {
	d := newDisplay(onePane())
	d.feed("p1", "one")
	d.feed("p2", "two") // p2 was just created and is not in the layout yet
	d.wantAt(t, 2, 1, "one")
	d.state = twoPanes()
	d.paint()
	d.wantAt(t, 3, 2, "one")
	d.wantAt(t, 3, 42, "two")
}

func TestCompositorReset(t *testing.T) {
	d := newDisplay(onePane())
	d.feed("p1", "old\r\nold")
	src := vt.New(80, 22)
	src.Write([]byte("new"))
	d.Write(d.mgr.Feed(d.state, 80, 24, protocol.FrameUpdatePayload{
		PaneID: "p1", ANSI: src.Dump(), Reset: true, Cols: 80, Rows: 22,
	}, false))
	d.wantAt(t, 2, 1, "new")
	d.wantAt(t, 3, 1, "")
}

func TestCompositorMatchesFullRedraw(t *testing.T) {
	// Incremental drawing must leave the same screen as painting from scratch.
	d := newDisplay(onePane())
	for _, s := range []string{
		"\033[31mred\033[0m 日本語 text", "\r\033[4C\033[Kab", "\r日", "\r x", "\033[5;10H\033[44m   \033[K",
		"\033[0m\r\n\033]8;;http://x\033\\link\033]8;;\033\\", "é🎉!", "\033[3S", "\033[2;5H\033[3P",
	} {
		d.feed("p1", s)
		full := newDisplay(d.state)
		full.mgr.views["p1"] = newPaneView(80, 22)
		full.mgr.views["p1"].screen = d.mgr.views["p1"].screen
		full.paint()
		for y := 0; y < 24; y++ {
			for x, c := range full.Row(y) {
				if d.Row(y)[x] != c {
					t.Fatalf("after %q: cell %d,%d is %+v, want %+v", s, x, y, d.Row(y)[x], c)
				}
			}
		}
	}
}
