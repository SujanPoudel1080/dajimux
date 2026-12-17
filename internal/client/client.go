package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/SujanPoudel1080/dajimux/internal/config"
	"github.com/SujanPoudel1080/dajimux/internal/protocol"
	"github.com/SujanPoudel1080/dajimux/internal/sysstats"
)

// DragPoint tracks coordinate origin during mouse split dragging.
type DragPoint struct {
	X int
	Y int
}

// Client manages the terminal UI, raw input mode, and IPC connection to the daemon.
type Client struct {
	mu sync.Mutex
	// renderMu is held while composing and writing terminal output, so updates
	// from different goroutines appear whole and in order. Lock it before mu.
	renderMu          sync.Mutex
	SocketPath        string
	SessionName       string
	Config            *config.Config
	conn              net.Conn
	term              *TerminalDriver
	inputHandler      *InputHandler
	mouseHandler      *MouseHandler
	dispatcher        *ActionDispatcher
	palette           *Palette
	paletteView       *PaletteOverlay
	helpModal         *HelpModal
	scrollback        *ScrollbackViewer
	scrollbackWanted  bool
	chrome            *ChromeRenderer
	lastState         protocol.LayoutStatePayload
	cols              int
	rows              int
	isRunning         bool
	compositorMgr     *CompositorManager
	sysStatsCollector *sysstats.Collector
	disconnectMsg     string
}

// NewClient initializes a client for the target session.
func NewClient(socketPath, sessionName string) *Client {
	return NewClientWithConfig(socketPath, sessionName, config.DefaultConfig())
}

// NewClientWithConfig initializes a client with the provided user configuration.
func NewClientWithConfig(socketPath, sessionName string, cfg *config.Config) *Client {
	if sessionName == "" {
		sessionName = "main"
	}
	if cfg == nil {
		cfg = config.DefaultConfig()
	}

	handler := NewInputHandler()
	if cfg.Input.ModalDoubleTapMs > 0 {
		handler.SetDoubleTapThreshold(time.Duration(cfg.Input.ModalDoubleTapMs) * time.Millisecond)
	}
	handler.SetPrefixMode(cfg.Input.PrefixMode, cfg.Input.CustomLeader)

	paletteView := NewPaletteOverlay()
	paletteView.SetTheme(cfg.Theme.PaletteBg, cfg.Theme.PaletteSelectedBg)

	var statsCol *sysstats.Collector
	if cfg.General.ShowSystemStats {
		statsCol = sysstats.NewCollector(2 * time.Second)
	}

	mouseEnable := cfg.General.MouseSupport

	return &Client{
		SocketPath:        socketPath,
		SessionName:       sessionName,
		Config:            cfg,
		term:              NewTerminalDriver(mouseEnable),
		inputHandler:      handler,
		mouseHandler:      NewMouseHandler(),
		dispatcher:        NewActionDispatcher(),
		paletteView:       paletteView,
		helpModal:         NewHelpModal(),
		scrollback:        NewScrollbackViewer(),
		chrome:            NewChromeRenderer(cfg, statsCol),
		compositorMgr:     NewCompositorManager(),
		sysStatsCollector: statsCol,
	}
}

// Run attaches to the daemon and enters the interactive raw terminal loop.
func (c *Client) Run() error {
	conn, err := net.Dial("unix", c.SocketPath)
	if err != nil {
		return fmt.Errorf("connect to daemon at %s: %w", c.SocketPath, err)
	}
	return c.RunWithConn(conn)
}

// RunWithConn attaches to the daemon using an established network connection.
func (c *Client) RunWithConn(conn net.Conn) error {
	c.conn = conn
	defer conn.Close()

	cols, rows := c.term.Size()
	c.mu.Lock()
	c.cols = cols
	c.rows = rows
	c.mu.Unlock()

	if err := c.term.EnterRawMode(); err != nil {
		return fmt.Errorf("enable raw mode: %w", err)
	}
	defer c.term.Restore()

	c.setRunning(true)
	c.term.EnterAltScreen()

	// Send Attach Envelope
	attachData, _ := json.Marshal(protocol.AttachPayload{
		SessionName: c.SessionName,
		Cols:        cols,
		Rows:        rows,
		Term:        os.Getenv("TERM"),
	})
	if err := protocol.WriteEnvelope(conn, protocol.Envelope{
		Type:    protocol.MsgAttach,
		Payload: attachData,
	}); err != nil {
		return fmt.Errorf("attach: %w", err)
	}

	c.watchSignals(conn)

	// Daemon -> Client read loop
	go c.readDaemonLoop()

	// Periodic system telemetry ticker (CPU/RAM)
	if c.sysStatsCollector != nil {
		c.sysStatsCollector.Start(func(st sysstats.Stats) {
			c.renderTopStats()
		})
		defer c.sysStatsCollector.Stop()
	}

	// Stdin -> Client write loop
	return c.readStdinLoop()
}

func (c *Client) setRunning(v bool) {
	c.mu.Lock()
	c.isRunning = v
	c.mu.Unlock()
}

func (c *Client) isClientRunning() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isRunning
}

func (c *Client) watchSignals(conn net.Conn) {
	// Handle termination signals to cleanly restore terminal raw mode
	termSigCh := make(chan os.Signal, 1)
	signal.Notify(termSigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-termSigCh
		c.term.Restore()
		os.Exit(0)
	}()

	// Handle SIGWINCH (terminal resize)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGWINCH)
	go func() {
		for range sigCh {
			nc, nr := c.term.Size()
			c.renderMu.Lock()
			c.mu.Lock()
			c.cols = nc
			c.rows = nr
			c.mu.Unlock()

			c.term.ClearScreen()
			c.compositorMgr.Invalidate()
			c.renderMu.Unlock()

			rp, _ := json.Marshal(protocol.ResizePayload{Cols: nc, Rows: nr})
			_ = protocol.WriteEnvelope(conn, protocol.Envelope{
				Type:    protocol.MsgResize,
				Payload: rp,
			})
		}
	}()
}

func (c *Client) readDaemonLoop() {
	reader := protocol.NewEnvelopeReader(c.conn)
	for {
		env, err := reader.Read()
		if err != nil {
			if c.isClientRunning() {
				c.renderMu.Lock() // held until exit: nothing may draw after Restore
				c.term.Restore()
				c.mu.Lock()
				msg := c.disconnectMsg
				c.mu.Unlock()
				if msg != "" {
					fmt.Printf("\n[dajimux: %s]\n", msg)
				} else {
					fmt.Println("\nDisconnected from dajimux daemon.")
				}
				os.Exit(0)
			}
			return
		}

		switch env.Type {
		case protocol.MsgError:
			var errMsg string
			if err := json.Unmarshal(env.Payload, &errMsg); err == nil && errMsg != "" {
				c.mu.Lock()
				c.disconnectMsg = errMsg
				c.mu.Unlock()
			}
		case protocol.MsgFrameUpdate:
			var frame protocol.FrameUpdatePayload
			if err := json.Unmarshal(env.Payload, &frame); err == nil {
				if env.PaneID != "" {
					frame.PaneID = env.PaneID
				}
				c.renderFrame(frame)
			}
		case protocol.MsgLayoutState:
			var state protocol.LayoutStatePayload
			if err := json.Unmarshal(env.Payload, &state); err == nil {
				c.mu.Lock()
				c.lastState = state
				c.inputHandler.CurrentMode = state.Mode
				c.mu.Unlock()
				c.renderChrome(state)
			}
		case protocol.MsgPaneCaptureRes:
			var res protocol.PaneCaptureResponse
			if err := json.Unmarshal(env.Payload, &res); err == nil {
				c.mu.Lock()
				if c.scrollbackWanted {
					c.scrollback.SetLines(res.Lines)
				}
				c.mu.Unlock()
				c.renderScrollback()
			}
		case protocol.MsgBell:
			os.Stdout.Write([]byte("\a"))
		}
	}
}

// renderFrame applies output from a pane and draws the result.
func (c *Client) renderFrame(frame protocol.FrameUpdatePayload) {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()

	c.mu.Lock()
	state, cols, rows, overlay := c.lastState, c.cols, c.rows, c.overlayOpen()
	c.mu.Unlock()

	if out := c.compositorMgr.Feed(state, cols, rows, frame, overlay); len(out) > 0 {
		os.Stdout.Write(out)
	}
}

// overlayOpen reports whether something is drawn over the panes. c.mu must be held.
func (c *Client) overlayOpen() bool {
	return c.palette != nil || c.helpModal.IsVisible() || c.scrollback.Active()
}

func (c *Client) readStdinLoop() error {
	buf := make([]byte, 4096)
	var pending []byte
	var paste *pasteTarget // set between paste markers
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		pending = append(pending, buf[:n]...)
		for len(pending) > 0 {
			if paste != nil {
				end := bytes.Index(pending, pasteEnd)
				if end < 0 {
					keep := len(pending) - partialSuffix(pending, pasteEnd)
					c.sendPaste(paste, pending[:keep])
					pending = pending[keep:]
					break
				}
				c.sendPaste(paste, pending[:end])
				if paste.markers {
					c.sendPaste(paste, pasteEnd)
				}
				paste, pending = nil, pending[end+len(pasteEnd):]
				continue
			}

			c.mu.Lock()
			insert := c.inputHandler.CurrentMode == protocol.ModeInsert
			c.mu.Unlock()
			// Two spaces can arrive together but still count as a double tap.
			bulk := insert && string(pending) != "  "

			token, rest := nextInput(pending, bulk)
			if len(token) == 0 {
				break
			}
			pending = rest
			if bytes.Equal(token, pasteStart) {
				paste = c.startPaste(insert)
				continue
			}
			if !insert {
				token = normalizeArrow(token)
			}
			if err := c.handleInput(token); errors.Is(err, ErrClientExit) {
				return nil
			}
		}
	}
}

// pasteTarget says where pasted text goes. An empty paneID discards it.
type pasteTarget struct {
	paneID  string
	markers bool // the program asked for pastes to be marked
}

// startPaste begins a paste. Pasted text only ever goes to a pane: treating it
// as key presses in another mode would run every letter as a command.
func (c *Client) startPaste(insert bool) *pasteTarget {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !insert || c.overlayOpen() {
		return &pasteTarget{}
	}
	id := c.lastState.ActivePaneID
	t := &pasteTarget{paneID: id, markers: c.compositorMgr.WantsPasteMarkers(id)}
	if t.markers {
		c.sendPaste(t, pasteStart)
	}
	return t
}

func (c *Client) sendPaste(t *pasteTarget, data []byte) {
	if t.paneID != "" && len(data) > 0 {
		c.SendInput(t.paneID, data)
	}
}

// handleInput processes one mouse report, key press or run of typed text.
func (c *Client) handleInput(data []byte) error {
	if bytes.HasPrefix(data, mousePrefix) {
		if evt, ok := ParseSGREvent(data); ok {
			c.handleMouseEvent(evt)
		}
		return nil
	}

	// Dismiss help modal on any keypress
	c.mu.Lock()
	helpOpen := c.helpModal.IsVisible()
	c.mu.Unlock()
	if helpOpen {
		c.closeHelpModal()
		return nil
	}

	c.mu.Lock()
	res := c.inputHandler.HandleKey(data)
	c.mu.Unlock()

	activePaneID := c.GetActivePaneID()

	// Send undo bytes if required (e.g. backspace after double-tap space)
	if len(res.UndoBytes) > 0 {
		c.SendInput(activePaneID, res.UndoBytes)
	}

	// Forward raw bytes if present on non-passthrough action (e.g. double-tap leader in prefix mode)
	if len(res.RawForward) > 0 && res.Action == ActionModeChange {
		c.SendInput(activePaneID, res.RawForward)
	}

	// Notify daemon of mode return (e.g. returning to INSERT after a prefix action)
	if res.TargetMode != "" && res.Action != ActionModeChange {
		c.sendAction(protocol.ActionModeChange, map[string]string{
			"target": string(res.TargetMode),
		})
	}

	return c.dispatcher.DispatchInput(c, res)
}

func (c *Client) exitWithEnvelope(env protocol.Envelope, notice string) {
	_ = protocol.WriteEnvelope(c.conn, env)
	c.setRunning(false)
	c.renderMu.Lock() // held until exit: nothing may draw after Restore
	c.term.Restore()
	fmt.Printf("\n[dajimux: %s]\n", notice)
	os.Exit(0)
}

func (c *Client) detach() {
	c.exitWithEnvelope(protocol.Envelope{Type: protocol.MsgDetach}, fmt.Sprintf("detached from session '%s'", c.SessionName))
}

func (c *Client) killSession() {
	payload, _ := json.Marshal(protocol.KillSessionRequest{
		SessionName: c.SessionName,
	})
	c.exitWithEnvelope(protocol.Envelope{
		Type:    protocol.MsgKillSession,
		Payload: payload,
	}, fmt.Sprintf("session '%s' terminated", c.SessionName))
}

func (c *Client) stopServer() {
	c.exitWithEnvelope(protocol.Envelope{Type: protocol.MsgStopServer}, "daemon stopped")
}

func (c *Client) enterScrollback() {
	c.mu.Lock()
	opening := c.scrollbackWanted
	c.scrollbackWanted = true
	c.mu.Unlock()
	if opening {
		return // a wheel spin sends many events before the first one is answered
	}

	c.sendAction(protocol.ActionModeChange, map[string]string{"target": string(protocol.ModeScrollback)})
	c.mu.Lock()
	activeID := c.lastState.ActivePaneID
	c.mu.Unlock()
	req := protocol.PaneCaptureRequest{
		TargetPaneID: activeID,
		Lines:        1000,
	}
	reqData, _ := json.Marshal(req)
	_ = protocol.WriteEnvelope(c.conn, protocol.Envelope{
		Type:    protocol.MsgPaneCapture,
		Payload: reqData,
	})
}

func (c *Client) exitScrollback() {
	c.mu.Lock()
	c.scrollback.Clear()
	c.scrollbackWanted = false
	c.mu.Unlock()
	c.sendAction(protocol.ActionModeChange, map[string]string{"target": string(protocol.ModeNormal)})
	c.redraw()
}

// findWorkspaceFromHeaderClick calculates which workspace tab was clicked in row 1.
func (c *Client) findWorkspaceFromHeaderClick(clickX int) int {
	c.mu.Lock()
	state := c.lastState
	inPrefix := c.inputHandler != nil && c.inputHandler.InPrefix()
	c.mu.Unlock()

	return c.chrome.WorkspaceFromHeaderClick(clickX, state, inPrefix)
}

func (c *Client) handleMouseEvent(evt *MouseEvent) {
	c.mouseHandler.Handle(c, evt)
}

func (c *Client) executePaletteItem(item PaletteItem) {
	query := ""
	c.mu.Lock()
	if c.palette != nil {
		query = c.palette.Query
	}
	c.mu.Unlock()
	_ = c.dispatcher.DispatchPaletteItem(c, item, query)
}

// SendAction writes an ActionPayload envelope to the daemon socket.
func (c *Client) SendAction(action string, params map[string]string) {
	ap, _ := json.Marshal(protocol.ActionPayload{
		Action: action,
		Params: params,
	})
	_ = protocol.WriteEnvelope(c.conn, protocol.Envelope{
		Type:    protocol.MsgAction,
		Payload: ap,
	})
}

func (c *Client) sendAction(action string, params map[string]string) {
	c.SendAction(action, params)
}

// SendInput writes raw input bytes to a target pane process in the daemon.
func (c *Client) SendInput(paneID string, data []byte) {
	ip, _ := json.Marshal(protocol.InputPayload{Data: data})
	_ = protocol.WriteEnvelope(c.conn, protocol.Envelope{
		Type:    protocol.MsgInput,
		PaneID:  paneID,
		Payload: ip,
	})
}

// EnterScrollback initiates scrollback history capture and enters vi motion mode.
func (c *Client) EnterScrollback() {
	c.enterScrollback()
}

// ExitScrollback exits scrollback history mode and returns to normal terminal display.
func (c *Client) ExitScrollback() {
	c.exitScrollback()
}

// Scrollback returns the active scrollback buffer viewer.
func (c *Client) Scrollback() *ScrollbackViewer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scrollback
}

// RenderScrollback renders the visible scrollback slice to standard output.
func (c *Client) RenderScrollback() {
	c.renderScrollback()
}

// YankScrollback copies the currently visible scrollback screen lines to the clipboard.
func (c *Client) YankScrollback() {
	c.yankScrollback()
}

// OpenPalette initializes and displays the fuzzy command palette.
func (c *Client) OpenPalette(totalWorkspaces int) {
	c.mu.Lock()
	c.palette = NewPaletteWithWorkspaces(totalWorkspaces)
	c.mu.Unlock()
	c.renderPalette()
}

// ClosePalette clears and dismisses the fuzzy command palette overlay.
func (c *Client) ClosePalette() {
	c.closePalette()
}

// Palette returns the active fuzzy command palette instance.
func (c *Client) Palette() *Palette {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.palette
}

// RenderPalette paints the fuzzy command palette overlay to standard output.
func (c *Client) RenderPalette() {
	c.renderPalette()
}

// ToggleHelp toggles the interactive keybinding reference modal.
func (c *Client) ToggleHelp() {
	c.toggleHelpModal()
}

// Detach disconnects the client UI while keeping sessions running in the daemon.
func (c *Client) Detach() {
	c.detach()
}

// KillSession terminates the current session and all its pane processes.
func (c *Client) KillSession() {
	c.killSession()
}

// StopServer stops the background daemon process and all active sessions.
func (c *Client) StopServer() {
	c.stopServer()
}

// GetActivePaneID returns the identifier of the currently focused pane.
func (c *Client) GetActivePaneID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastState.ActivePaneID
}

// GetLastState returns the most recent layout state snapshot.
func (c *Client) GetLastState() protocol.LayoutStatePayload {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastState
}

// GetRows returns the current terminal row count.
func (c *Client) GetRows() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rows
}

// State returns the current layout state for MouseContext.
func (c *Client) State() protocol.LayoutStatePayload {
	return c.GetLastState()
}

// Dimensions returns terminal columns and rows under lock.
func (c *Client) Dimensions() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cols, c.rows
}

// FocusPane shifts focus to a target pane and notifies the daemon.
func (c *Client) FocusPane(paneID string) {
	c.mu.Lock()
	c.lastState.ActivePaneID = paneID
	for i := range c.lastState.Panes {
		c.lastState.Panes[i].IsActive = (c.lastState.Panes[i].ID == paneID)
	}
	newState := c.lastState
	c.mu.Unlock()
	c.renderChrome(newState)
	c.SendAction(protocol.ActionFocusPane, map[string]string{
		"pane_id": paneID,
	})
}

// SwitchWorkspace requests switching to a target workspace number.
func (c *Client) SwitchWorkspace(wsNum int) {
	c.SendAction(protocol.ActionSwitchWorkspace, map[string]string{
		"workspace": fmt.Sprintf("%d", wsNum),
	})
}

// CycleLayout requests cycling to the next tiling preset in the active workspace.
func (c *Client) CycleLayout() {
	c.SendAction(protocol.ActionCycleLayout, nil)
}

// ResizeDelta requests adjusting pane split ratios by delta.
func (c *Client) ResizeDelta(delta float64) {
	c.SendAction(protocol.ActionResizeDelta, map[string]string{
		"delta": fmt.Sprintf("%.2f", delta),
	})
}

// FindWorkspaceFromHeaderClick calculates which workspace tab was clicked in row 1.
func (c *Client) FindWorkspaceFromHeaderClick(clickX int) int {
	return c.findWorkspaceFromHeaderClick(clickX)
}

// renderChrome draws the tab bar, borders and status bar, then whatever belongs
// between them: the panes, or the overlay covering them.
func (c *Client) renderChrome(state protocol.LayoutStatePayload) {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()
	c.renderChromeLocked(state)
}

// redraw repaints everything after an overlay closes.
func (c *Client) redraw() {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()
	c.compositorMgr.Invalidate()
	c.renderChromeLocked(c.GetLastState())
}

func (c *Client) renderChromeLocked(state protocol.LayoutStatePayload) {
	c.mu.Lock()
	defer c.mu.Unlock()

	inPrefix := c.inputHandler != nil && c.inputHandler.InPrefix()
	out, sizeChanged := c.chrome.Render(state, c.cols, c.rows, inPrefix, c.getLeaderHint())
	if sizeChanged {
		c.compositorMgr.Invalidate() // the chrome cleared the screen
	}
	if c.overlayOpen() {
		out += c.renderOverlay()
	} else {
		out += string(c.compositorMgr.Paint(state, c.cols, c.rows))
	}
	os.Stdout.WriteString(out)
}

// renderOverlay returns the open overlay's output. c.mu must be held.
func (c *Client) renderOverlay() string {
	out := string(c.compositorMgr.HideCursor())
	switch {
	case c.scrollback.Active():
		return out + c.scrollback.Render(c.cols, c.rows)
	case c.helpModal.IsVisible():
		return out + c.helpModal.Render(c.cols, c.rows)
	case c.palette != nil:
		return out + c.paletteView.Render(c.palette, c.cols, c.rows)
	}
	return ""
}

// drawOverlay draws the open overlay, if any.
func (c *Client) drawOverlay() {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	os.Stdout.WriteString(c.renderOverlay())
}

func (c *Client) getLeaderHint() string {
	if c.inputHandler == nil || c.inputHandler.PrefixMode != "prefix" {
		return "Space+Space: Normal Mode"
	}
	switch c.inputHandler.LeaderKey {
	case 0x02:
		return "^B: Prefix"
	case 0x01:
		return "^A: Prefix"
	case 0x00:
		return "^Space: Prefix"
	default:
		return fmt.Sprintf("%c: Prefix", c.inputHandler.LeaderKey)
	}
}

// renderTopStats writes an in-place telemetry update on Row 1 without disturbing cursor position or pane buffers.
func (c *Client) renderTopStats() {
	c.renderMu.Lock()
	defer c.renderMu.Unlock()
	c.mu.Lock()
	if !c.isRunning || c.overlayOpen() {
		c.mu.Unlock()
		return
	}
	cols := c.cols
	state := c.lastState
	inPrefix := c.inputHandler != nil && c.inputHandler.InPrefix()
	c.mu.Unlock()

	if out := c.chrome.RenderTopStats(state, cols, inPrefix); out != "" {
		os.Stdout.WriteString(out)
	}
}

// renderScrollback renders the scrollback buffer lines and navigation footer.
func (c *Client) renderScrollback() {
	c.mu.Lock()
	active := c.scrollback.Active()
	c.mu.Unlock()
	if active {
		c.drawOverlay()
	}
}

// yankScrollback copies visible scrollback lines to the clipboard using OSC 52 and system utilities.
func (c *Client) yankScrollback() {
	c.mu.Lock()
	rows := c.rows
	text, numLines := c.scrollback.VisibleText(rows)
	c.mu.Unlock()

	if text != "" {
		copyToClipboard(text)
	}

	c.mu.Lock()
	c.scrollback.SetToast(fmt.Sprintf("✓ Copied %d lines to clipboard", numLines))
	c.mu.Unlock()
	c.renderScrollback()

	go func() {
		time.Sleep(2 * time.Second)
		c.mu.Lock()
		c.scrollback.ClearToast()
		c.mu.Unlock()
		c.renderScrollback()
	}()
}

// renderPalette draws an interactive floating overlay box centered on the terminal screen.
func (c *Client) renderPalette() {
	c.drawOverlay()
}

// closePalette clears the palette frame, restores Normal mode, and requests daemon redraw.
func (c *Client) closePalette() {
	c.mu.Lock()
	c.palette = nil
	if c.inputHandler != nil {
		c.inputHandler.CurrentMode = protocol.ModeNormal
	}
	c.mu.Unlock()
	c.paletteView.Reset()

	c.sendAction(protocol.ActionModeChange, map[string]string{"target": string(protocol.ModeNormal)})
	c.redraw()
}

func (c *Client) toggleHelpModal() {
	c.mu.Lock()
	visible := c.helpModal.Toggle()
	c.mu.Unlock()

	if visible {
		c.renderHelpModal()
	} else {
		c.closeHelpModal()
	}
}

func (c *Client) closeHelpModal() {
	c.mu.Lock()
	c.helpModal.Hide()
	c.mu.Unlock()
	c.redraw()
}

func (c *Client) renderHelpModal() {
	c.drawOverlay()
}
