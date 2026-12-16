package daemon

import (
	"encoding/json"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

// watchedPane is a pane being streamed and how far the client has read.
type watchedPane struct {
	pane *Pane
	pos  int64
}

// paneStreamer sends output from the visible panes of a session to one client.
// It pulls from each pane's buffer at the client's own pace. A client that
// falls too far behind gets a redraw of the screen instead of missing output.
type paneStreamer struct {
	writer   *protocol.EnvelopeWriter
	session  *Session
	attached func() bool
	wake     chan struct{}
	panes    map[string]*watchedPane
}

func newPaneStreamer(writer *protocol.EnvelopeWriter, s *Session, attached func() bool) *paneStreamer {
	return &paneStreamer{
		writer:   writer,
		session:  s,
		attached: attached,
		wake:     make(chan struct{}, 1),
		panes:    make(map[string]*watchedPane),
	}
}

func (ps *paneStreamer) run() {
	defer ps.cleanup()

	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()

	for {
		// Pick up panes shown by navigation, splits, closes, zoom and
		// workspace switches.
		ps.syncVisiblePanes()
		if !ps.sendOutput() {
			return
		}
		select {
		case <-ps.wake:
		case <-ticker.C:
			if !ps.attached() {
				return
			}
		}
	}
}

func (ps *paneStreamer) syncVisiblePanes() {
	visible := make(map[string]bool)
	for _, p := range ps.session.VisiblePanes() {
		visible[p.ID] = true
		if _, ok := ps.panes[p.ID]; !ok {
			ps.panes[p.ID] = &watchedPane{pane: p, pos: -1}
			p.Watch(ps.wake)
		}
	}
	for id, w := range ps.panes {
		if !visible[id] {
			w.pane.Unwatch(ps.wake)
			delete(ps.panes, id)
		}
	}
}

// sendOutput forwards everything new and reports whether the client is alive.
func (ps *paneStreamer) sendOutput() bool {
	for id, w := range ps.panes {
		out := w.pane.ReadFrom(w.pos)
		w.pos = out.next
		if len(out.data) == 0 {
			continue
		}
		payload, _ := json.Marshal(protocol.FrameUpdatePayload{
			PaneID: id,
			ANSI:   out.data,
			Reset:  out.reset,
			Cols:   out.cols,
			Rows:   out.rows,
		})
		if err := ps.writer.Write(protocol.Envelope{
			Type:    protocol.MsgFrameUpdate,
			PaneID:  id,
			Payload: payload,
		}); err != nil {
			return false
		}
	}
	return true
}

func (ps *paneStreamer) cleanup() {
	for _, w := range ps.panes {
		w.pane.Unwatch(ps.wake)
	}
}
