package client

import (
	"bytes"
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

func TestCompositorManagerMultiPaneAndMonocle(t *testing.T) {
	mgr := NewCompositorManager()

	state := protocol.LayoutStatePayload{
		IsMonocle: false,
		Panes: []protocol.PaneInfo{
			{ID: "pane-1", X: 0, Y: 1, W: 40, H: 22, IsActive: true},
			{ID: "pane-2", X: 40, Y: 1, W: 40, H: 22, IsActive: false},
		},
	}

	// With borders (len(Panes) > 1 && !IsMonocle), pane-2 offset is X+2=42, Y+2=3
	got := mgr.Rewrite(state, 80, 24, "pane-2", []byte("\033[1;1Hhello"))
	want := []byte("\033[3;42Hhello")
	if !bytes.Equal(got, want) {
		t.Errorf("multi-pane Rewrite:\n  got  %q\n  want %q", got, want)
	}

	// Monocle mode hides background panes
	state.IsMonocle = true
	if hidden := mgr.Rewrite(state, 80, 24, "pane-2", []byte("should drop")); hidden != nil {
		t.Errorf("expected nil output for hidden pane in monocle mode, got %q", hidden)
	}

	// Active pane in monocle mode has no border inset (X+1=1, Y+1=2)
	activeGot := mgr.Rewrite(state, 80, 24, "pane-1", []byte("\033[1;1Hzoomed"))
	activeWant := []byte("\033[2;1Hzoomed")
	if !bytes.Equal(activeGot, activeWant) {
		t.Errorf("monocle active Rewrite:\n  got  %q\n  want %q", activeGot, activeWant)
	}

	snap := mgr.Snapshot()
	if len(snap) != 2 {
		t.Errorf("expected 2 entries in compositor snapshot, got %d", len(snap))
	}
}
