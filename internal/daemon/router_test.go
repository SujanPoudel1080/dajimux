package daemon

import (
	"encoding/json"
	"net"
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

func TestEnvelopeRouterDefaultsAndLifecycle(t *testing.T) {
	router := NewEnvelopeRouter()
	d := NewDaemon("")

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	ctx := &connContext{
		conn:   serverConn,
		writer: protocol.NewEnvelopeWriter(serverConn),
	}

	// Unknown message type should be ignored without closing the connection
	if !router.Dispatch(d, ctx, &protocol.Envelope{Type: "unknown_type"}) {
		t.Error("expected unknown message type to keep connection open")
	}

	// Nil envelope should be ignored gracefully
	if !router.Dispatch(d, ctx, nil) {
		t.Error("expected nil envelope to keep connection open")
	}

	// MsgDetach should signal the connection loop to terminate
	if router.Dispatch(d, ctx, &protocol.Envelope{Type: protocol.MsgDetach}) {
		t.Error("expected MsgDetach to return false and terminate loop")
	}
}

func TestEnvelopeRouterCustomRegistrationAndDispatch(t *testing.T) {
	router := NewEnvelopeRouter()
	d := NewDaemon("")

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	ctx := &connContext{
		conn:   serverConn,
		writer: protocol.NewEnvelopeWriter(serverConn),
	}

	called := false
	const customMsg protocol.MessageType = "custom_ping"
	router.Register(customMsg, func(daemon *Daemon, c *connContext, env *protocol.Envelope) bool {
		called = true
		writeJSONEnvelope(c.writer, customMsg, map[string]string{"status": "pong"})
		return true
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := protocol.NewEnvelopeReader(clientConn)
		env, err := reader.Read()
		if err != nil {
			t.Errorf("client read failed: %v", err)
			return
		}
		if env.Type != customMsg {
			t.Errorf("expected type %q, got %q", customMsg, env.Type)
		}
		var body map[string]string
		if err := json.Unmarshal(env.Payload, &body); err != nil || body["status"] != "pong" {
			t.Errorf("unexpected payload %s: %v", string(env.Payload), err)
		}
	}()

	if !router.Dispatch(d, ctx, &protocol.Envelope{Type: customMsg}) {
		t.Error("expected custom handler to keep connection open")
	}
	if !called {
		t.Error("expected custom handler to be called")
	}
	<-done
}

func TestEnvelopeRouterActionDispatch(t *testing.T) {
	router := NewEnvelopeRouter()
	d := NewDaemon("")

	sess, err := NewSession("router-action-test", 80, 24, nil)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	defer sess.Close()

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	ctx := &connContext{
		conn:    serverConn,
		writer:  protocol.NewEnvelopeWriter(serverConn),
		session: sess,
	}

	payload, _ := json.Marshal(protocol.ActionPayload{
		Action: protocol.ActionModeChange,
		Params: map[string]string{"target": string(protocol.ModeNormal)},
	})

	if !router.Dispatch(d, ctx, &protocol.Envelope{
		Type:    protocol.MsgAction,
		Payload: payload,
	}) {
		t.Error("expected MsgAction to keep connection open")
	}

	state := sess.GetLayoutState()
	if state.Mode != protocol.ModeNormal {
		t.Errorf("expected session mode to transition to NORMAL, got %s", state.Mode)
	}
}
