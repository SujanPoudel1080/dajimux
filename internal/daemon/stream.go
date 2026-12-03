package daemon

import (
	"encoding/json"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

type paneUpdate struct {
	paneID string
	data   []byte
}

type paneSub struct {
	ch   chan []byte
	stop chan struct{}
}

// paneStreamer multiplexes live ANSI output from visible panes in a session to a single client writer.
type paneStreamer struct {
	writer     *protocol.EnvelopeWriter
	session    *Session
	updateCh   chan paneUpdate
	subscribed map[string]*paneSub
}

func newPaneStreamer(writer *protocol.EnvelopeWriter, s *Session) *paneStreamer {
	return &paneStreamer{
		writer:     writer,
		session:    s,
		updateCh:   make(chan paneUpdate, 128),
		subscribed: make(map[string]*paneSub),
	}
}

func (ps *paneStreamer) run() {
	ps.syncVisiblePanes()
	defer ps.cleanup()

	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case update, ok := <-ps.updateCh:
			if !ok {
				return
			}
			f := protocol.FrameUpdatePayload{
				PaneID: update.paneID,
				ANSI:   update.data,
			}
			payload, _ := json.Marshal(f)
			if err := ps.writer.Write(protocol.Envelope{
				Type:    protocol.MsgFrameUpdate,
				PaneID:  update.paneID,
				Payload: payload,
			}); err != nil {
				return
			}

		case <-ticker.C:
			// Track visible pane changes from navigation, splits, closes, monocle, and workspace switches
			ps.syncVisiblePanes()
		}
	}
}

func (ps *paneStreamer) syncVisiblePanes() {
	currentVisible := ps.session.VisiblePanes()
	visibleMap := make(map[string]*Pane, len(currentVisible))
	for _, p := range currentVisible {
		visibleMap[p.ID] = p
		if _, ok := ps.subscribed[p.ID]; !ok {
			ps.subscribe(p)
		}
	}
	for pid := range ps.subscribed {
		if _, ok := visibleMap[pid]; !ok {
			ps.unsubscribe(pid)
		}
	}
}

func (ps *paneStreamer) subscribe(p *Pane) {
	if p == nil {
		return
	}
	if _, exists := ps.subscribed[p.ID]; exists {
		return
	}
	subCh := make(chan []byte, 64)
	stopCh := make(chan struct{})
	ps.subscribed[p.ID] = &paneSub{ch: subCh, stop: stopCh}
	p.AddListener(subCh)

	go ps.forwardLoop(p.ID, subCh, stopCh)

	// Flush recent ANSI replay buffer so client immediately renders existing shell state
	if history := p.GetRawBuffer(); len(history) > 0 {
		f := protocol.FrameUpdatePayload{
			PaneID: p.ID,
			ANSI:   history,
		}
		payload, _ := json.Marshal(f)
		_ = ps.writer.Write(protocol.Envelope{
			Type:    protocol.MsgFrameUpdate,
			PaneID:  p.ID,
			Payload: payload,
		})
	}
}

func (ps *paneStreamer) forwardLoop(paneID string, ch <-chan []byte, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			select {
			case ps.updateCh <- paneUpdate{paneID: paneID, data: chunk}:
			case <-stop:
				return
			}
		}
	}
}

func (ps *paneStreamer) unsubscribe(paneID string) {
	sub, ok := ps.subscribed[paneID]
	if !ok {
		return
	}
	delete(ps.subscribed, paneID)
	if p := ps.session.GetPane(paneID); p != nil {
		p.RemoveListener(sub.ch)
	}
	close(sub.stop)
}

func (ps *paneStreamer) cleanup() {
	for pid, sub := range ps.subscribed {
		if p := ps.session.GetPane(pid); p != nil {
			p.RemoveListener(sub.ch)
		}
		close(sub.stop)
	}
}

func (d *Daemon) streamPaneOutput(writer *protocol.EnvelopeWriter, s *Session) {
	newPaneStreamer(writer, s).run()
}
