package client

import (
	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

// MouseContext defines the capabilities required from the client by MouseHandler.
type MouseContext interface {
	State() protocol.LayoutStatePayload
	Dimensions() (cols, rows int)
	FocusPane(paneID string)
	SwitchWorkspace(wsNum int)
	CycleLayout()
	ResizeDelta(delta float64)
	EnterScrollback()
	ExitScrollback()
	Scrollback() *ScrollbackViewer
	RenderScrollback()
	FindWorkspaceFromHeaderClick(clickX int) int
}

// MouseHandler encapsulates mouse event parsing, spatial hit-testing, and drag-resizing.
type MouseHandler struct {
	dragStart *DragPoint
}

// NewMouseHandler allocates an initialized MouseHandler instance.
func NewMouseHandler() *MouseHandler {
	return &MouseHandler{}
}

// DragStart returns the current drag origin coordinates, or nil if no drag is in progress.
func (h *MouseHandler) DragStart() *DragPoint {
	return h.dragStart
}

// SetDragStart sets or resets the drag origin coordinates.
func (h *MouseHandler) SetDragStart(dp *DragPoint) {
	h.dragStart = dp
}

// Handle processes an SGR 1006 mouse event.
func (h *MouseHandler) Handle(ctx MouseContext, evt *MouseEvent) {
	if evt == nil {
		return
	}

	state := ctx.State()
	cols, rows := ctx.Dimensions()

	// 1. Mouse Wheel Scrolling
	if evt.Button == MouseWheelUp {
		if state.Mode != protocol.ModeScrollback {
			ctx.EnterScrollback()
		}
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollUp(3, rows)
			ctx.RenderScrollback()
		}
		return
	}

	if evt.Button == MouseWheelDown {
		if state.Mode == protocol.ModeScrollback {
			sb := ctx.Scrollback()
			if sb != nil {
				sb.ScrollDown(3)
				if sb.Offset() == 0 {
					ctx.ExitScrollback()
				} else {
					ctx.RenderScrollback()
				}
			}
		}
		return
	}

	// 2. Mouse Drag (Dynamic Resize for both vertical and horizontal splits)
	if evt.IsDrag {
		if h.dragStart != nil && cols > 0 && rows > 0 {
			dx := evt.X - h.dragStart.X
			dy := evt.Y - h.dragStart.Y
			absDx := dx
			if absDx < 0 {
				absDx = -absDx
			}
			absDy := dy
			if absDy < 0 {
				absDy = -absDy
			}

			if absDx >= absDy && absDx > 2 {
				delta := float64(dx) / float64(cols)
				ctx.ResizeDelta(delta)
				h.dragStart.X = evt.X
			} else if absDy > absDx && absDy > 1 {
				delta := float64(dy) / float64(rows)
				ctx.ResizeDelta(delta)
				h.dragStart.Y = evt.Y
			}
		}
		return
	}

	// Release button terminates active drag
	if !evt.IsDown {
		h.dragStart = nil
		return
	}

	// 3. Mouse Click (Left Button)
	if evt.Button == MouseBtnLeft && evt.IsDown {
		// Row 1: Top header / workspaces & layout badge
		if evt.Y == 1 {
			wsNum := ctx.FindWorkspaceFromHeaderClick(evt.X)
			if wsNum > 0 {
				ctx.SwitchWorkspace(wsNum)
				return
			}
			// Clicking layout badge on the far right cycles the layout preset
			if evt.X >= cols-12 {
				ctx.CycleLayout()
				return
			}
			return
		}

		// Rows 2..rows-1: Terminal Panes
		for _, p := range state.Panes {
			if evt.X >= p.X+1 && evt.X <= p.X+p.W && evt.Y >= p.Y+1 && evt.Y <= p.Y+p.H {
				if !p.IsActive {
					ctx.FocusPane(p.ID)
				}
				h.dragStart = &DragPoint{X: evt.X, Y: evt.Y}
				break
			}
		}
	}
}
