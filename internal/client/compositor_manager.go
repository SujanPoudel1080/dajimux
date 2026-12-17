package client

import (
	"bytes"
	"fmt"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
	"github.com/SujanPoudel1080/dajimux/internal/vt"
)

// maxHiddenViews limits how many off-screen panes are remembered.
const maxHiddenViews = 32

// CompositorManager keeps a screen model for every pane and draws the visible
// ones into their place in the layout. It is not safe for concurrent use:
// callers must also serialise writing its output, or updates would reach the
// terminal out of order.
type CompositorManager struct {
	views   map[string]*paneView
	visible map[string]bool
	outer   vt.Modes // modes currently set on the physical terminal
}

// NewCompositorManager creates an initialized CompositorManager.
func NewCompositorManager() *CompositorManager {
	return &CompositorManager{
		views:   make(map[string]*paneView),
		visible: make(map[string]bool),
	}
}

// Invalidate makes the next Paint redraw everything, for use after something
// else has been drawn over the panes.
func (m *CompositorManager) Invalidate() {
	for _, v := range m.views {
		v.invalidate()
	}
}

// Feed applies pane output and returns what to write to the terminal. While an
// overlay covers the panes, output is recorded but not drawn.
func (m *CompositorManager) Feed(state protocol.LayoutStatePayload, cols, rows int, frame protocol.FrameUpdatePayload, overlay bool) []byte {
	m.layout(state, cols, rows)

	// Output can arrive before the layout that places its pane. It is kept in
	// the model and drawn once the layout is known.
	view := m.views[frame.PaneID]
	if view == nil {
		view = newPaneView(cols, rows-2)
		m.views[frame.PaneID] = view
	}
	if frame.Cols > 0 && frame.Rows > 0 {
		view.screen.Resize(frame.Cols, frame.Rows)
	}

	var b bytes.Buffer
	draw := m.visible[frame.PaneID] && !overlay
	if !frame.Reset {
		view.screen.Pass = func(seq []byte) {
			if !bytes.HasPrefix(seq, []byte("\033_")) {
				b.Write(seq)
				return
			}
			// Graphics appear at the cursor, so it has to be in place first.
			if draw {
				view.draw(&b)
				b.WriteString(view.at(view.screen.Cursor()))
				b.Write(seq)
			}
		}
	}
	_, _ = view.screen.Write(frame.ANSI)
	view.screen.Pass = nil

	if draw {
		view.draw(&b)
		m.syncTerminal(&b, state)
	}
	return b.Bytes()
}

// Paint returns the output that brings every visible pane up to date and puts
// the cursor in the active one.
func (m *CompositorManager) Paint(state protocol.LayoutStatePayload, cols, rows int) []byte {
	m.layout(state, cols, rows)
	var b bytes.Buffer
	for _, p := range state.Panes {
		if m.visible[p.ID] {
			m.views[p.ID].draw(&b)
		}
	}
	m.syncTerminal(&b, state)
	return b.Bytes()
}

// HideCursor returns the output that hides the cursor while an overlay is open.
func (m *CompositorManager) HideCursor() []byte {
	m.outer.CursorHidden = true
	return []byte("\033[?25l")
}

// WantsPasteMarkers reports whether the program in a pane asked for pasted text
// to be marked. The physical terminal always marks it, for the client's own use.
func (m *CompositorManager) WantsPasteMarkers(paneID string) bool {
	v := m.views[paneID]
	return v != nil && v.screen.Modes().BracketedPaste
}

// layout places each visible pane. Panes that moved or were not visible before
// are marked for a full redraw.
func (m *CompositorManager) layout(state protocol.LayoutStatePayload, cols, rows int) {
	visible := make(map[string]bool, len(state.Panes))
	for i := range state.Panes {
		p := &state.Panes[i]
		if state.IsMonocle && !p.IsActive {
			continue
		}
		visible[p.ID] = true
		offX, offY, w, h := paneViewportBounds(state, p, cols, rows)
		v := m.views[p.ID]
		if v == nil {
			v = newPaneView(w, h)
			m.views[p.ID] = v
		}
		v.place(offX, offY, w, h)
		if !m.visible[p.ID] {
			v.invalidate()
		}
	}
	m.visible = visible

	if len(m.views) > len(visible)+maxHiddenViews {
		for id := range m.views {
			if !visible[id] {
				delete(m.views, id)
			}
		}
	}
}

// syncTerminal gives the physical terminal the active pane's cursor and input
// modes, whichever pane was drawn last.
func (m *CompositorManager) syncTerminal(b *bytes.Buffer, state protocol.LayoutStatePayload) {
	var active *paneView
	for _, p := range state.Panes {
		if p.IsActive && m.visible[p.ID] {
			active = m.views[p.ID]
		}
	}
	if active == nil {
		return
	}

	want := active.screen.Modes()
	set := func(old, new bool, on, off string) {
		if old == new {
			return
		}
		if new {
			b.WriteString(on)
		} else {
			b.WriteString(off)
		}
	}
	set(m.outer.AppCursor, want.AppCursor, "\033[?1h", "\033[?1l")
	set(m.outer.AppKeypad, want.AppKeypad, "\033=", "\033>")
	if m.outer.CursorShape != want.CursorShape {
		fmt.Fprintf(b, "\033[%d q", want.CursorShape)
	}
	b.WriteString(active.at(active.screen.Cursor()))
	set(m.outer.CursorHidden, want.CursorHidden, "\033[?25l", "\033[?25h")
	m.outer = want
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
