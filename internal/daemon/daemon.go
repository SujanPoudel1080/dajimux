package daemon

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/config"
	"github.com/SujanPoudel1080/dajimux/internal/protocol"
	"github.com/SujanPoudel1080/dajimux/internal/state"
)

// Daemon coordinates sessions, clients, and IPC sockets.
type Daemon struct {
	mu               sync.RWMutex
	SocketPath       string
	listener         net.Listener
	socketFile       os.FileInfo // identifies the socket this daemon created
	Sessions         map[string]*Session
	DefaultSession   string
	Config           *config.Config
	clients          map[net.Conn]*clientEntry
	isClosing        bool
	actionDispatcher *ActionDispatcher
	envelopeRouter   *EnvelopeRouter
}

type clientEntry struct {
	session *Session
	writer  *protocol.EnvelopeWriter
	cols    int
	rows    int
}

// DefaultSocketPath returns the standard socket location for the current user.
func DefaultSocketPath() string {
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" && ownedByUser(xdg) {
		dir := filepath.Join(xdg, "dajimux")
		if err := os.MkdirAll(dir, 0700); err == nil {
			return filepath.Join(dir, "daemon.sock")
		}
	}
	uid := os.Getuid()
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("dajimux-%d", uid))
	_ = os.MkdirAll(dir, 0700)
	return filepath.Join(dir, "daemon.sock")
}

// ownedByUser reports whether dir exists and belongs to the current user. After
// su or sudo, XDG_RUNTIME_DIR can still name the previous user's directory.
func ownedByUser(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// NewDaemon initializes a daemon server with default configuration.
func NewDaemon(socketPath string) *Daemon {
	return NewDaemonWithConfig(socketPath, nil)
}

// NewDaemonWithConfig initializes a daemon server with user configuration.
func NewDaemonWithConfig(socketPath string, cfg *config.Config) *Daemon {
	if socketPath == "" {
		socketPath = DefaultSocketPath()
	}
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	return &Daemon{
		SocketPath:       socketPath,
		Sessions:         make(map[string]*Session),
		DefaultSession:   "main",
		Config:           cfg,
		clients:          make(map[net.Conn]*clientEntry),
		actionDispatcher: NewActionDispatcher(),
		envelopeRouter:   NewEnvelopeRouter(),
	}
}

// Start opens the Unix domain socket and listens for client connections.
func (d *Daemon) Start() error {
	// Clean up stale socket file if it exists
	if _, err := os.Stat(d.SocketPath); err == nil {
		// Test if active daemon is listening
		conn, err := net.Dial("unix", d.SocketPath)
		if err == nil {
			conn.Close()
			return fmt.Errorf("daemon is already running on %s", d.SocketPath)
		}
		_ = os.Remove(d.SocketPath)
	}

	if err := d.listen(); err != nil {
		return fmt.Errorf("listen on unix socket %s: %w", d.SocketPath, err)
	}

	// Ensure default session exists
	if _, err := d.GetOrCreateSession(d.DefaultSession, 80, 24); err != nil {
		return fmt.Errorf("create initial session: %w", err)
	}

	return nil
}

// listen creates the socket and makes it the one AcceptLoop serves.
func (d *Daemon) listen() error {
	listener, err := net.Listen("unix", d.SocketPath)
	if err != nil {
		return err
	}
	// Closing must not delete by path: the file there may be a newer socket.
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = os.Chmod(d.SocketPath, 0600)
	info, err := os.Stat(d.SocketPath)
	if err != nil {
		_ = listener.Close()
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.isClosing {
		_ = listener.Close()
		_ = os.Remove(d.SocketPath)
		return net.ErrClosed
	}
	if d.listener != nil {
		_ = d.listener.Close()
	}
	d.listener, d.socketFile = listener, info
	return nil
}

// socketCheckInterval is how often the daemon checks that its socket exists.
const socketCheckInterval = 500 * time.Millisecond

// keepSocket recreates the socket if it disappears. On Linux, systemd deletes
// /run/user/<uid> when the user's last login session ends. The daemon outlives
// that, and without its socket the sessions could never be attached again.
func (d *Daemon) keepSocket(stop <-chan struct{}) {
	ticker := time.NewTicker(socketCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		if _, err := os.Lstat(d.SocketPath); !os.IsNotExist(err) {
			continue
		}
		// Fails until the user logs in again and the directory is back.
		if err := os.MkdirAll(filepath.Dir(d.SocketPath), 0700); err == nil {
			_ = d.listen()
		}
	}
}

// AcceptLoop continuously accepts and handles incoming client connections.
func (d *Daemon) AcceptLoop() error {
	stop := make(chan struct{})
	defer close(stop)
	go d.keepSocket(stop)

	for {
		d.mu.RLock()
		listener := d.listener
		d.mu.RUnlock()

		conn, err := listener.Accept()
		if err != nil {
			d.mu.RLock()
			closing, replaced := d.isClosing, d.listener != listener
			d.mu.RUnlock()
			if closing {
				return nil
			}
			if replaced {
				continue
			}
			return err
		}

		go d.handleConnection(conn)
	}
}

func (d *Daemon) registerSession(name string, s *Session) {
	s.OnTerminate = func(sessionName string) {
		go func() {
			_ = d.KillSession(sessionName)
		}()
	}
	d.Sessions[name] = s
}

// GetOrCreateSession retrieves an existing session or initializes a new one.
func (d *Daemon) GetOrCreateSession(name string, cols, rows int) (*Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if s, exists := d.Sessions[name]; exists {
		return s, nil
	}

	// Try restoring from persisted session state
	if st, err := state.LoadStateFromFile(""); err == nil && st != nil {
		if ss, ok := st.Sessions[name]; ok {
			s, err := RestoreSessionFromSerializedWithConfig(ss, cols, rows, d.Config, func(state protocol.LayoutStatePayload) {
				d.broadcastLayoutState(name, state)
			})
			if err == nil {
				d.registerSession(name, s)
				return s, nil
			}
		}
	}

	s, err := NewSessionWithConfig(name, cols, rows, d.Config, func(state protocol.LayoutStatePayload) {
		d.broadcastLayoutState(name, state)
	})
	if err != nil {
		return nil, err
	}

	d.registerSession(name, s)
	return s, nil
}

func (d *Daemon) handleConnection(conn net.Conn) {
	defer conn.Close()

	ctx := &connContext{
		conn:   conn,
		writer: protocol.NewEnvelopeWriter(conn),
	}
	reader := protocol.NewEnvelopeReader(conn)

	for {
		env, err := reader.Read()
		if err != nil {
			break
		}
		if !d.envelopeRouter.Dispatch(d, ctx, env) {
			break
		}
	}

	d.mu.Lock()
	delete(d.clients, conn)
	d.mu.Unlock()

	if ctx.session != nil {
		d.updateSessionDimensions(ctx.session)
	}
}

func (d *Daemon) getSessionForRequest(sessionID string) *Session {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if sessionID != "" {
		if s, ok := d.Sessions[sessionID]; ok {
			return s
		}
	}
	return d.Sessions[d.DefaultSession]
}

func (d *Daemon) handleAction(s *Session, action protocol.ActionPayload) {
	_ = d.actionDispatcher.Dispatch(s, action)
}

func (d *Daemon) updateSessionDimensions(s *Session) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	minCols := 0
	minRows := 0
	count := 0

	for _, entry := range d.clients {
		if entry.session == s && entry.cols > 0 && entry.rows > 0 {
			if count == 0 || entry.cols < minCols {
				minCols = entry.cols
			}
			if count == 0 || entry.rows < minRows {
				minRows = entry.rows
			}
			count++
		}
	}

	if count > 0 && minCols > 0 && minRows > 0 {
		s.ResizeTerminal(minCols, minRows)
	}
}

func (d *Daemon) broadcastLayoutState(sessionName string, state protocol.LayoutStatePayload) {
	data, err := json.Marshal(state)
	if err != nil {
		return
	}

	env := protocol.Envelope{
		Type:    protocol.MsgLayoutState,
		Payload: data,
	}

	d.mu.RLock()
	var targets []*protocol.EnvelopeWriter
	for _, entry := range d.clients {
		if entry.session != nil && entry.session.Name == sessionName {
			targets = append(targets, entry.writer)
		}
	}
	d.mu.RUnlock()

	for _, w := range targets {
		_ = w.Write(env)
	}
}

// SaveState serializes all active sessions to disk.
func (d *Daemon) SaveState(path string) error {
	d.mu.RLock()
	st := &state.SerializedState{
		Version:  1,
		SavedAt:  time.Now(),
		Sessions: make(map[string]*state.SerializedSession, len(d.Sessions)),
	}

	for name, sess := range d.Sessions {
		st.Sessions[name] = sess.ToSerialized()
	}
	d.mu.RUnlock()

	return state.SaveStateToFile(path, st)
}

// ClosePaneByID finds the session containing paneID and terminates the pane.
func (d *Daemon) ClosePaneByID(paneID string) error {
	d.mu.RLock()
	var targetSession *Session
	for _, sess := range d.Sessions {
		if sess.GetPane(paneID) != nil {
			targetSession = sess
			break
		}
	}
	d.mu.RUnlock()

	if targetSession == nil {
		return fmt.Errorf("pane %q not found", paneID)
	}

	return targetSession.ClosePaneByID(paneID)
}

// KillSession terminates all panes in a session, disconnects attached clients, and removes it.
func (d *Daemon) KillSession(name string) error {
	d.mu.Lock()
	sess, ok := d.Sessions[name]
	if !ok {
		d.mu.Unlock()
		return fmt.Errorf("session %q not found", name)
	}

	// Detach connected clients
	for conn, entry := range d.clients {
		if entry.session != nil && entry.session.Name == name {
			_ = entry.writer.Write(protocol.Envelope{
				Type: protocol.MsgBell,
			})
			_ = entry.writer.Write(protocol.Envelope{
				Type:    protocol.MsgError,
				Payload: []byte(fmt.Sprintf("%q", fmt.Sprintf("session %s was terminated", name))),
			})
			delete(d.clients, conn)
			_ = conn.Close()
		}
	}

	delete(d.Sessions, name)
	d.mu.Unlock()

	// Terminate all panes in the session
	sess.Close()

	_ = d.SaveState("")
	return nil
}

// RenameSession updates the identifier of an active session and preserves connected clients.
func (d *Daemon) RenameSession(oldName, newName string) error {
	d.mu.Lock()

	newName = strings.TrimSpace(newName)
	if newName == "" {
		d.mu.Unlock()
		return fmt.Errorf("new session name cannot be empty")
	}
	if oldName == newName {
		d.mu.Unlock()
		return nil
	}

	sess, ok := d.Sessions[oldName]
	if !ok {
		d.mu.Unlock()
		return fmt.Errorf("session %q not found", oldName)
	}

	if _, exists := d.Sessions[newName]; exists {
		d.mu.Unlock()
		return fmt.Errorf("session %q already exists", newName)
	}

	delete(d.Sessions, oldName)
	d.Sessions[newName] = sess

	if d.DefaultSession == oldName {
		d.DefaultSession = newName
	}

	d.mu.Unlock()

	sess.Rename(newName)

	// Notify attached clients of updated session name
	go sess.NotifyState()

	_ = d.SaveState("")
	return nil
}

// RenameWorkspace assigns a new display name to a workspace within a session.
func (d *Daemon) RenameWorkspace(sessionName string, wsID int, newName string) error {
	d.mu.RLock()
	if sessionName == "" {
		sessionName = d.DefaultSession
	}
	sess, ok := d.Sessions[sessionName]
	d.mu.RUnlock()

	if !ok {
		return fmt.Errorf("session %q not found", sessionName)
	}

	if wsID <= 0 {
		wsID = sess.ActiveWorkspaceID()
	}

	sess.RenameWorkspace(wsID, newName)
	return nil
}

// RestoreSessions reads the persisted session snapshot and restores sessions into memory.
func (d *Daemon) RestoreSessions(path string) error {
	st, err := state.LoadStateFromFile(path)
	if err != nil {
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	for name, ss := range st.Sessions {
		if _, exists := d.Sessions[name]; !exists {
			sess, err := RestoreSessionFromSerializedWithConfig(ss, 80, 24, d.Config, func(lsp protocol.LayoutStatePayload) {
				d.broadcastLayoutState(name, lsp)
			})
			if err == nil {
				d.registerSession(name, sess)
			}
		}
	}

	return nil
}

// Stop cleanly closes sockets and terminates child processes, persisting state first.
func (d *Daemon) Stop() {
	d.mu.Lock()
	d.isClosing = true

	// Detach all connected clients before closing listener
	for conn, entry := range d.clients {
		_ = entry.writer.Write(protocol.Envelope{
			Type:    protocol.MsgError,
			Payload: []byte(`"dajimux daemon stopped"`),
		})
		_ = conn.Close()
	}
	d.clients = make(map[net.Conn]*clientEntry)
	d.mu.Unlock()

	// Automatically persist state on stop
	_ = d.SaveState("")

	d.mu.Lock()
	if d.listener != nil {
		_ = d.listener.Close()
	}
	// Leave the path alone if another daemon has since put its socket there.
	if info, err := os.Stat(d.SocketPath); err == nil && d.socketFile != nil && os.SameFile(info, d.socketFile) {
		_ = os.Remove(d.SocketPath)
	}
	sessions := make([]*Session, 0, len(d.Sessions))
	for _, sess := range d.Sessions {
		sessions = append(sessions, sess)
	}
	d.Sessions = make(map[string]*Session)
	d.mu.Unlock()

	for _, sess := range sessions {
		sess.Close()
	}
}
