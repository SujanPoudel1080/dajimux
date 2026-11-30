package client

import (
	"errors"
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

type mockActionContext struct {
	sentActions    map[string]map[string]string
	sentInputs     map[string][]byte
	enteredScroll  bool
	exitedScroll   bool
	scrollbackView *ScrollbackViewer
	renderedScroll bool
	yanked         bool
	paletteOpen    bool
	paletteClosed  bool
	paletteObj     *Palette
	renderedPal    bool
	toggledHelp    bool
	detached       bool
	sessionKilled  bool
	serverStopped  bool
	activePaneID   string
	lastState      protocol.LayoutStatePayload
	rows           int
}

func newMockActionContext() *mockActionContext {
	return &mockActionContext{
		sentActions:    make(map[string]map[string]string),
		sentInputs:     make(map[string][]byte),
		scrollbackView: NewScrollbackViewer(),
		activePaneID:   "pane-1",
		rows:           24,
		lastState: protocol.LayoutStatePayload{
			ActiveWorkspace: 1,
			TotalWorkspaces: 3,
		},
	}
}

func (m *mockActionContext) SendAction(action string, params map[string]string) {
	m.sentActions[action] = params
}

func (m *mockActionContext) SendInput(paneID string, data []byte) {
	m.sentInputs[paneID] = append([]byte(nil), data...)
}

func (m *mockActionContext) EnterScrollback() {
	m.enteredScroll = true
}

func (m *mockActionContext) ExitScrollback() {
	m.exitedScroll = true
}

func (m *mockActionContext) Scrollback() *ScrollbackViewer {
	return m.scrollbackView
}

func (m *mockActionContext) RenderScrollback() {
	m.renderedScroll = true
}

func (m *mockActionContext) YankScrollback() {
	m.yanked = true
}

func (m *mockActionContext) OpenPalette(totalWorkspaces int) {
	m.paletteOpen = true
	m.paletteObj = NewPaletteWithWorkspaces(totalWorkspaces)
}

func (m *mockActionContext) ClosePalette() {
	m.paletteClosed = true
}

func (m *mockActionContext) Palette() *Palette {
	return m.paletteObj
}

func (m *mockActionContext) RenderPalette() {
	m.renderedPal = true
}

func (m *mockActionContext) ToggleHelp() {
	m.toggledHelp = true
}

func (m *mockActionContext) Detach() {
	m.detached = true
}

func (m *mockActionContext) KillSession() {
	m.sessionKilled = true
}

func (m *mockActionContext) StopServer() {
	m.serverStopped = true
}

func (m *mockActionContext) GetActivePaneID() string {
	return m.activePaneID
}

func (m *mockActionContext) GetLastState() protocol.LayoutStatePayload {
	return m.lastState
}

func (m *mockActionContext) GetRows() int {
	return m.rows
}

func TestActionDispatcherNavigationAndSplits(t *testing.T) {
	dispatcher := NewActionDispatcher()
	ctx := newMockActionContext()

	// Split Horizontal
	if err := dispatcher.Execute(ctx, ActionSplitHorizontal, ActionParams{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := ctx.sentActions[protocol.ActionSplitH]; !ok {
		t.Error("expected ActionSplitH to be sent")
	}

	// Split Vertical
	if err := dispatcher.Execute(ctx, ActionSplitVertical, ActionParams{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := ctx.sentActions[protocol.ActionSplitV]; !ok {
		t.Error("expected ActionSplitV to be sent")
	}

	// Navigate left
	if err := dispatcher.Execute(ctx, ActionNavLeft, ActionParams{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := ctx.sentActions[protocol.ActionNavLeft]; !ok {
		t.Error("expected ActionNavLeft to be sent")
	}

	// Cycle Layout
	if err := dispatcher.Execute(ctx, ActionCycleLayout, ActionParams{}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := ctx.sentActions[protocol.ActionCycleLayout]; !ok {
		t.Error("expected ActionCycleLayout to be sent")
	}
}

func TestActionDispatcherWorkspaceAndLayouts(t *testing.T) {
	dispatcher := NewActionDispatcher()
	ctx := newMockActionContext()

	// Switch workspace
	if err := dispatcher.Execute(ctx, ActionSwitchWorkspace, ActionParams{WorkspaceNum: 3}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p, ok := ctx.sentActions[protocol.ActionSwitchWorkspace]; !ok || p["workspace"] != "3" {
		t.Errorf("expected ActionSwitchWorkspace with ws 3, got %+v", p)
	}

	// Move pane to workspace
	if err := dispatcher.Execute(ctx, ActionMoveToWorkspace, ActionParams{WorkspaceNum: 2}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p, ok := ctx.sentActions[protocol.ActionMovePaneWS]; !ok || p["workspace"] != "2" {
		t.Errorf("expected ActionMovePaneWS with ws 2, got %+v", p)
	}

	// Preset layouts
	_ = dispatcher.Execute(ctx, ActionSetLayoutBSP, ActionParams{})
	if p := ctx.sentActions[protocol.ActionSetLayout]; p["type"] != "bsp" {
		t.Errorf("expected layout bsp, got %+v", p)
	}

	_ = dispatcher.Execute(ctx, ActionSetLayoutMaster, ActionParams{})
	if p := ctx.sentActions[protocol.ActionSetLayout]; p["type"] != "master_stack" {
		t.Errorf("expected layout master_stack, got %+v", p)
	}

	_ = dispatcher.Execute(ctx, ActionSetLayoutGrid, ActionParams{})
	if p := ctx.sentActions[protocol.ActionSetLayout]; p["type"] != "grid" {
		t.Errorf("expected layout grid, got %+v", p)
	}
}

func TestActionDispatcherPaletteExecution(t *testing.T) {
	dispatcher := NewActionDispatcher()
	ctx := newMockActionContext()

	// Open palette
	_ = dispatcher.Execute(ctx, ActionOpenPalette, ActionParams{})
	if !ctx.paletteOpen || ctx.paletteObj == nil {
		t.Fatal("expected palette to be opened")
	}

	// Type char into palette
	_ = dispatcher.Execute(ctx, ActionPaletteType, ActionParams{RawData: []byte("s")})
	if ctx.paletteObj.Query != "s" {
		t.Errorf("expected palette query 's', got %q", ctx.paletteObj.Query)
	}

	// Palette execution of KillSession
	killItem := PaletteItem{
		Action: ActionKillSession,
	}
	err := dispatcher.DispatchPaletteItem(ctx, killItem, "")
	if !errors.Is(err, ErrClientExit) {
		t.Errorf("expected ErrClientExit on KillSession, got %v", err)
	}
	if !ctx.sessionKilled {
		t.Error("expected KillSession to be invoked")
	}

	// Palette execution of KillServer
	stopItem := PaletteItem{
		Action: ActionKillServer,
	}
	err = dispatcher.DispatchPaletteItem(ctx, stopItem, "")
	if !errors.Is(err, ErrClientExit) {
		t.Errorf("expected ErrClientExit on KillServer, got %v", err)
	}
	if !ctx.serverStopped {
		t.Error("expected StopServer to be invoked")
	}
}

func TestParseWorkspaceRename(t *testing.T) {
	tests := []struct {
		query    string
		activeWS int
		expected string
	}{
		{"rename server", 1, "server"},
		{"rename my cool workspace", 1, "my cool workspace"},
		{"analytics", 2, "analytics"},
		{"", 3, "work-3"},
		{"   ", 4, "work-4"},
	}

	for _, tt := range tests {
		got := ParseWorkspaceRename(tt.query, tt.activeWS)
		if got != tt.expected {
			t.Errorf("ParseWorkspaceRename(%q, %d): got %q, want %q", tt.query, tt.activeWS, got, tt.expected)
		}
	}
}
