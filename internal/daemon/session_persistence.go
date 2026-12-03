package daemon

import (
	"fmt"

	"github.com/SujanPoudel1080/dajimux/internal/config"
	"github.com/SujanPoudel1080/dajimux/internal/protocol"
	"github.com/SujanPoudel1080/dajimux/internal/state"
)

// ToSerialized captures a snapshot of the session state suitable for disk persistence.
func (s *Session) ToSerialized() *state.SerializedSession {
	// Snapshot object maps under session lock, then release before querying child locks
	// to avoid nested mutex acquisition across Session, Pane, and Workspace.
	s.mu.RLock()
	ss := &state.SerializedSession{
		Name:       s.Name,
		ActiveWS:   s.ActiveWS,
		Workspaces: make(map[int]*state.SerializedWorkspace, len(s.Workspaces)),
		Panes:      make(map[string]*state.SerializedPane, len(s.Panes)),
	}
	panes := make(map[string]*Pane, len(s.Panes))
	for id, p := range s.Panes {
		panes[id] = p
	}
	workspaces := make(map[int]*Workspace, len(s.Workspaces))
	for id, ws := range s.Workspaces {
		workspaces[id] = ws
	}
	s.mu.RUnlock()

	for id, p := range panes {
		pTitle, pState, pBadge, pCwd := p.Snapshot()
		ss.Panes[id] = &state.SerializedPane{
			ID:         p.ID,
			Title:      pTitle,
			Cwd:        pCwd,
			AgentState: pState,
			AgentBadge: pBadge,
		}
	}

	for id, ws := range workspaces {
		ss.Workspaces[id] = ws.ToSerialized()
	}

	return ss
}

// RestoreSessionFromSerialized reconstructs a live session from saved state and restarts shells.
func RestoreSessionFromSerialized(ss *state.SerializedSession, cols, rows int, onStateChange func(protocol.LayoutStatePayload)) (*Session, error) {
	return RestoreSessionFromSerializedWithConfig(ss, cols, rows, nil, onStateChange)
}

// RestoreSessionFromSerializedWithConfig reconstructs a session from saved state and configuration.
func RestoreSessionFromSerializedWithConfig(ss *state.SerializedSession, cols, rows int, cfg *config.Config, onStateChange func(protocol.LayoutStatePayload)) (*Session, error) {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	if cfg == nil {
		cfg = config.DefaultConfig()
	}

	s := &Session{
		Name:          ss.Name,
		Workspaces:    make(map[int]*Workspace),
		ActiveWS:      ss.ActiveWS,
		Panes:         make(map[string]*Pane),
		Mode:          protocol.ModeInsert,
		Cols:          cols,
		Rows:          rows,
		Config:        cfg,
		paneCounter:   1,
		OnStateChange: onStateChange,
	}

	s.initBroker()

	// Recreate panes and launch processes in their respective CWDs
	for id, sp := range ss.Panes {
		pane := s.createPane(id, sp.Title)
		pane.Cwd = sp.Cwd
		pane.AgentState = sp.AgentState
		pane.AgentBadge = sp.AgentBadge
		s.Panes[id] = pane

		env := []string{
			fmt.Sprintf("DAJIMUX_SESSION=%s", s.Name),
		}
		_ = pane.StartWithCwd(s.defaultShell(), cols, rows-2, env, sp.Cwd)
	}

	// Recreate workspaces and BSP trees via Workspace factory
	for id, sws := range ss.Workspaces {
		ws := NewWorkspaceFromSerialized(sws)
		ws.Layout(cols, rows)
		s.Workspaces[id] = ws
		s.syncPaneSizes(ws)
	}

	if s.ActiveWS == 0 || s.Workspaces[s.ActiveWS] == nil {
		s.ActiveWS = 1
	}

	// Ensure there is at least one workspace
	if len(s.Workspaces) == 0 {
		initialPaneID := s.nextPaneID()
		initialPane := s.createPane(initialPaneID, "shell")
		s.Panes[initialPaneID] = initialPane
		ws := NewWorkspace(1, "main", initialPaneID)
		ws.Layout(cols, rows)
		s.Workspaces[1] = ws
		_ = initialPane.Start(s.defaultShell(), ws.Bounds.W, ws.Bounds.H, nil)
	}

	s.paneCounter = len(s.Panes) + 1
	return s, nil
}
