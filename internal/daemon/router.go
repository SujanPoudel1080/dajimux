package daemon

import (
	"encoding/json"
	"net"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

// connContext holds connection-scoped state for an active IPC client or tool connection.
type connContext struct {
	conn    net.Conn
	writer  *protocol.EnvelopeWriter
	session *Session
}

// EnvelopeHandler processes a single incoming protocol envelope on a daemon connection.
// Returning false instructs the connection loop to terminate.
type EnvelopeHandler func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool

// EnvelopeRouter dispatches incoming protocol envelopes to registered handlers.
type EnvelopeRouter struct {
	handlers map[protocol.MessageType]EnvelopeHandler
}

// NewEnvelopeRouter builds a router pre-populated with all standard daemon IPC handlers.
func NewEnvelopeRouter() *EnvelopeRouter {
	r := &EnvelopeRouter{
		handlers: make(map[protocol.MessageType]EnvelopeHandler),
	}
	r.registerDefaults()
	return r
}

// Register binds a message type to an envelope handler.
func (r *EnvelopeRouter) Register(msgType protocol.MessageType, handler EnvelopeHandler) {
	if handler != nil {
		r.handlers[msgType] = handler
	}
}

// Dispatch routes env to the handler matching its Type.
// Unrecognized message types are ignored without terminating the connection.
func (r *EnvelopeRouter) Dispatch(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
	if env == nil {
		return true
	}
	handler, ok := r.handlers[env.Type]
	if !ok {
		return true
	}
	return handler(d, ctx, env)
}

func (r *EnvelopeRouter) registerDefaults() {
	r.Register(protocol.MsgAttach, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		session, err := d.handleAttachMsg(ctx.conn, ctx.writer, env)
		if err == nil {
			ctx.session = session
		}
		return true
	})

	r.Register(protocol.MsgInput, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleInputMsg(ctx.session, env)
		return true
	})

	r.Register(protocol.MsgResize, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleResizeMsg(ctx.conn, ctx.session, env)
		return true
	})

	r.Register(protocol.MsgAction, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		if ctx.session != nil {
			var p protocol.ActionPayload
			if err := json.Unmarshal(env.Payload, &p); err == nil {
				_ = d.actionDispatcher.Dispatch(ctx.session, p)
			}
		}
		return true
	})

	r.Register(protocol.MsgAgentStatus, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleAgentStatusMsg(ctx.session, env)
		return true
	})

	r.Register(protocol.MsgAgentSend, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleAgentSendMsg(ctx.session, ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgPaneCapture, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handlePaneCaptureMsg(ctx.session, ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgListSessions, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleListSessionsMsg(ctx.writer)
		return true
	})

	r.Register(protocol.MsgListPanes, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleListPanesMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgSpawnPane, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleSpawnPaneMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgClosePane, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleClosePaneMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgKillSession, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleKillSessionMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgRenameSession, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleRenameSessionMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgRenameWorkspace, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleRenameWorkspaceMsg(ctx.writer, env)
		return true
	})

	r.Register(protocol.MsgStopServer, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		d.handleStopServerMsg(ctx.writer)
		return false
	})

	r.Register(protocol.MsgDetach, func(d *Daemon, ctx *connContext, env *protocol.Envelope) bool {
		return false
	})
}
