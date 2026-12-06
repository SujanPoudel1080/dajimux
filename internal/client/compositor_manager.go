package client

import (
	"sync"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

// CompositorManager owns per-pane ANSICompositor instances and translates layout
// geometry into viewport offsets for incoming PTY frames.
type CompositorManager struct {
	mu    sync.Mutex
	panes map[string]*ANSICompositor
}

// NewCompositorManager creates an initialized CompositorManager.
func NewCompositorManager() *CompositorManager {
	return &CompositorManager{
		panes: make(map[string]*ANSICompositor),
	}
}

// Rewrite translates raw PTY bytes from paneID so cursor positioning and erasures
// remain bounded inside the pane's current screen viewport.
func (m *CompositorManager) Rewrite(state protocol.LayoutStatePayload, cols, rows int, paneID string, ansi []byte) []byte {
	target := locateTargetPane(state, paneID)

	// In monocle mode, suppress frames emitted by hidden background panes
	if state.IsMonocle && target != nil && !target.IsActive {
		return nil
	}

	offX, offY, w, h := paneViewportBounds(state, target, cols, rows)
	targetKey := "default"
	if target != nil {
		targetKey = target.ID
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	comp, ok := m.panes[targetKey]
	if !ok || comp == nil {
		comp = NewANSICompositor(offX, offY, w, h)
		m.panes[targetKey] = comp
	} else {
		comp.UpdateBounds(offX, offY, w, h)
	}

	return comp.Rewrite(ansi)
}

// Snapshot returns a shallow copy of the pane compositor map for thread-safe reading.
func (m *CompositorManager) Snapshot() map[string]*ANSICompositor {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := make(map[string]*ANSICompositor, len(m.panes))
	for k, v := range m.panes {
		snap[k] = v
	}
	return snap
}

func locateTargetPane(state protocol.LayoutStatePayload, paneID string) *protocol.PaneInfo {
	for i := range state.Panes {
		if state.Panes[i].ID == paneID {
			return &state.Panes[i]
		}
	}
	for i := range state.Panes {
		if state.Panes[i].IsActive {
			return &state.Panes[i]
		}
	}
	return nil
}

func paneViewportBounds(state protocol.LayoutStatePayload, target *protocol.PaneInfo, cols, rows int) (offX, offY, w, h int) {
	offX, offY, w, h = 1, 2, cols, rows-2
	hasBorders := len(state.Panes) > 1 && !state.IsMonocle

	if target != nil {
		if hasBorders {
			offX = target.X + 2
			offY = target.Y + 2
			w = target.W - 2
			h = target.H - 2
		} else {
			offX = target.X + 1
			offY = target.Y + 1
			w = target.W
			h = target.H
		}
	}

	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	return offX, offY, w, h
}
