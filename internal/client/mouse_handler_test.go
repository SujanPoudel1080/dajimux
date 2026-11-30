package client

import (
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

type mockMouseContext struct {
	state          protocol.LayoutStatePayload
	cols           int
	rows           int
	focusedPaneID  string
	switchedWS     int
	layoutCycled   bool
	resizeDelta    float64
	enteredScroll  bool
	exitedScroll   bool
	scrollbackView *ScrollbackViewer
	renderedScroll bool
}

func (m *mockMouseContext) State() protocol.LayoutStatePayload {
	return m.state
}

func (m *mockMouseContext) Dimensions() (int, int) {
	return m.cols, m.rows
}

func (m *mockMouseContext) FocusPane(paneID string) {
	m.focusedPaneID = paneID
}

func (m *mockMouseContext) SwitchWorkspace(wsNum int) {
	m.switchedWS = wsNum
}

func (m *mockMouseContext) CycleLayout() {
	m.layoutCycled = true
}

func (m *mockMouseContext) ResizeDelta(delta float64) {
	m.resizeDelta = delta
}

func (m *mockMouseContext) EnterScrollback() {
	m.enteredScroll = true
}

func (m *mockMouseContext) ExitScrollback() {
	m.exitedScroll = true
}

func (m *mockMouseContext) Scrollback() *ScrollbackViewer {
	return m.scrollbackView
}

func (m *mockMouseContext) RenderScrollback() {
	m.renderedScroll = true
}

func (m *mockMouseContext) FindWorkspaceFromHeaderClick(clickX int) int {
	if clickX >= 25 && clickX <= 28 {
		return 1
	}
	if clickX >= 29 && clickX <= 32 {
		return 2
	}
	return 0
}

func TestMouseHandlerPaneFocusAndDrag(t *testing.T) {
	handler := NewMouseHandler()

	ctx := &mockMouseContext{
		cols: 80,
		rows: 24,
		state: protocol.LayoutStatePayload{
			Panes: []protocol.PaneInfo{
				{ID: "pane-1", X: 0, Y: 1, W: 39, H: 22, IsActive: true},
				{ID: "pane-2", X: 40, Y: 1, W: 39, H: 22, IsActive: false},
			},
		},
	}

	// Click inside pane-2 (inactive) to focus
	clickEvt := &MouseEvent{
		Button: MouseBtnLeft,
		X:      45,
		Y:      5,
		IsDown: true,
	}
	handler.Handle(ctx, clickEvt)

	if ctx.focusedPaneID != "pane-2" {
		t.Errorf("expected focusedPaneID 'pane-2', got %q", ctx.focusedPaneID)
	}
	if handler.DragStart() == nil || handler.DragStart().X != 45 || handler.DragStart().Y != 5 {
		t.Errorf("expected dragStart to be set to (45, 5), got %+v", handler.DragStart())
	}

	// Drag horizontally by 10 columns
	dragEvt := &MouseEvent{
		Button: MouseBtnLeft,
		X:      55,
		Y:      5,
		IsDown: true,
		IsDrag: true,
	}
	handler.Handle(ctx, dragEvt)

	expectedDelta := 10.0 / 80.0
	if ctx.resizeDelta != expectedDelta {
		t.Errorf("expected resizeDelta %.4f, got %.4f", expectedDelta, ctx.resizeDelta)
	}

	// Mouse button release terminates drag
	releaseEvt := &MouseEvent{
		Button: MouseBtnLeft,
		X:      55,
		Y:      5,
		IsDown: false,
	}
	handler.Handle(ctx, releaseEvt)

	if handler.DragStart() != nil {
		t.Errorf("expected dragStart to be nil after release, got %+v", handler.DragStart())
	}
}

func TestMouseHandlerHeaderClicks(t *testing.T) {
	handler := NewMouseHandler()

	ctx := &mockMouseContext{
		cols: 80,
		rows: 24,
	}

	// Click workspace 2 tab in row 1
	handler.Handle(ctx, &MouseEvent{
		Button: MouseBtnLeft,
		X:      30,
		Y:      1,
		IsDown: true,
	})
	if ctx.switchedWS != 2 {
		t.Errorf("expected switchedWS 2, got %d", ctx.switchedWS)
	}

	// Click layout badge on the far right (x >= cols - 12)
	handler.Handle(ctx, &MouseEvent{
		Button: MouseBtnLeft,
		X:      72,
		Y:      1,
		IsDown: true,
	})
	if !ctx.layoutCycled {
		t.Error("expected layoutCycled to be true after clicking layout badge")
	}
}

func TestMouseHandlerWheelScroll(t *testing.T) {
	handler := NewMouseHandler()

	sb := NewScrollbackViewer()
	sb.SetLines([]string{"line 1", "line 2", "line 3", "line 4", "line 5"})

	ctx := &mockMouseContext{
		cols:           80,
		rows:           24,
		state:          protocol.LayoutStatePayload{Mode: protocol.ModeInsert},
		scrollbackView: sb,
	}

	// Wheel Up triggers scrollback mode and scrolls
	handler.Handle(ctx, &MouseEvent{
		Button: MouseWheelUp,
		X:      10,
		Y:      10,
	})

	if !ctx.enteredScroll {
		t.Error("expected enteredScroll to be true after MouseWheelUp")
	}
	if !ctx.renderedScroll {
		t.Error("expected renderedScroll to be true after MouseWheelUp")
	}
}
