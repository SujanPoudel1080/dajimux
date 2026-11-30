package client

import (
	"errors"
	"fmt"
	"strings"

	"github.com/SujanPoudel1080/dajimux/internal/protocol"
)

// ErrClientExit signals that the client session has terminated.
var ErrClientExit = errors.New("client exit requested")

// ActionContext defines the client operations and state accessible to ActionDispatcher.
type ActionContext interface {
	SendAction(action string, params map[string]string)
	SendInput(paneID string, data []byte)
	EnterScrollback()
	ExitScrollback()
	Scrollback() *ScrollbackViewer
	RenderScrollback()
	YankScrollback()
	OpenPalette(totalWorkspaces int)
	ClosePalette()
	Palette() *Palette
	RenderPalette()
	ToggleHelp()
	Detach()
	KillSession()
	StopServer()
	GetActivePaneID() string
	GetLastState() protocol.LayoutStatePayload
	GetRows() int
}

// ActionParams encapsulates arguments needed across various action types.
type ActionParams struct {
	TargetMode   protocol.Mode
	WorkspaceNum int
	ResizeDelta  float64
	RawData      []byte
	CustomName   string
}

// ActionDispatcher coordinates execution of user and palette actions.
type ActionDispatcher struct{}

// NewActionDispatcher allocates an initialized ActionDispatcher instance.
func NewActionDispatcher() *ActionDispatcher {
	return &ActionDispatcher{}
}

// DispatchInput translates an InputResult from keystroke processing and executes it.
func (d *ActionDispatcher) DispatchInput(ctx ActionContext, res InputResult) error {
	params := ActionParams{
		TargetMode:   res.TargetMode,
		WorkspaceNum: res.WorkspaceNum,
		ResizeDelta:  res.ResizeDelta,
		RawData:      res.RawForward,
	}
	return d.Execute(ctx, res.Action, params)
}

// DispatchPaletteItem translates a selected PaletteItem and executes it.
func (d *ActionDispatcher) DispatchPaletteItem(ctx ActionContext, item PaletteItem, query string) error {
	params := ActionParams{
		WorkspaceNum: item.Workspace,
		CustomName:   query,
	}
	return d.Execute(ctx, item.Action, params)
}

// Execute routes and runs the specified action against the ActionContext.
func (d *ActionDispatcher) Execute(ctx ActionContext, action ActionType, params ActionParams) error {
	switch action {
	case ActionPassThrough:
		if len(params.RawData) > 0 {
			ctx.SendInput(ctx.GetActivePaneID(), params.RawData)
		}

	case ActionModeChange:
		ctx.SendAction(protocol.ActionModeChange, map[string]string{
			"target": string(params.TargetMode),
		})

	case ActionNavLeft:
		ctx.SendAction(protocol.ActionNavLeft, nil)
	case ActionNavDown:
		ctx.SendAction(protocol.ActionNavDown, nil)
	case ActionNavUp:
		ctx.SendAction(protocol.ActionNavUp, nil)
	case ActionNavRight:
		ctx.SendAction(protocol.ActionNavRight, nil)

	case ActionSwapNext:
		ctx.SendAction(protocol.ActionSwapNext, nil)
	case ActionSwapLeft:
		ctx.SendAction(protocol.ActionSwapLeft, nil)
	case ActionSwapDown:
		ctx.SendAction(protocol.ActionSwapDown, nil)
	case ActionSwapUp:
		ctx.SendAction(protocol.ActionSwapUp, nil)
	case ActionSwapRight:
		ctx.SendAction(protocol.ActionSwapRight, nil)

	case ActionMoveToWorkspace:
		ctx.SendAction(protocol.ActionMovePaneWS, map[string]string{
			"workspace": fmt.Sprintf("%d", params.WorkspaceNum),
		})

	case ActionSwitchWorkspace:
		ctx.SendAction(protocol.ActionSwitchWorkspace, map[string]string{
			"workspace": fmt.Sprintf("%d", params.WorkspaceNum),
		})

	case ActionSplitHorizontal:
		ctx.SendAction(protocol.ActionSplitH, nil)
	case ActionSplitVertical:
		ctx.SendAction(protocol.ActionSplitV, nil)
	case ActionSplitAuto:
		ctx.SendAction(protocol.ActionSplitAuto, nil)
	case ActionCycleLayout:
		ctx.SendAction(protocol.ActionCycleLayout, nil)

	case ActionSetLayoutBSP:
		ctx.SendAction(protocol.ActionSetLayout, map[string]string{"type": "bsp"})
	case ActionSetLayoutMaster:
		ctx.SendAction(protocol.ActionSetLayout, map[string]string{"type": "master_stack"})
	case ActionSetLayoutGrid:
		ctx.SendAction(protocol.ActionSetLayout, map[string]string{"type": "grid"})

	case ActionRenameWorkspace:
		name := ParseWorkspaceRename(params.CustomName, ctx.GetLastState().ActiveWorkspace)
		ctx.SendAction(protocol.ActionRenameWorkspace, map[string]string{
			"name": name,
		})

	case ActionClosePane:
		ctx.SendAction(protocol.ActionClosePane, nil)
	case ActionToggleMonocle:
		ctx.SendAction(protocol.ActionToggleMonocle, nil)
	case ActionToggleHelp:
		ctx.ToggleHelp()

	case ActionResizeDelta:
		ctx.SendAction(protocol.ActionResizeDelta, map[string]string{
			"delta": fmt.Sprintf("%.2f", params.ResizeDelta),
		})

	case ActionOpenPalette:
		ctx.OpenPalette(ctx.GetLastState().TotalWorkspaces)

	case ActionClosePalette:
		ctx.ClosePalette()

	case ActionPaletteType:
		p := ctx.Palette()
		if p != nil && len(params.RawData) > 0 {
			p.TypeChar(rune(params.RawData[0]))
			ctx.RenderPalette()
		}

	case ActionPaletteBackspace:
		p := ctx.Palette()
		if p != nil {
			p.Backspace()
			ctx.RenderPalette()
		}

	case ActionPaletteDown:
		p := ctx.Palette()
		if p != nil {
			items := p.Filter()
			p.MoveDown(len(items))
			ctx.RenderPalette()
		}

	case ActionPaletteUp:
		p := ctx.Palette()
		if p != nil {
			items := p.Filter()
			p.MoveUp(len(items))
			ctx.RenderPalette()
		}

	case ActionExecutePalette:
		p := ctx.Palette()
		if p != nil {
			items := p.Filter()
			if len(items) > 0 && p.SelectedIndex < len(items) {
				selected := items[p.SelectedIndex]
				query := p.Query
				ctx.ClosePalette()
				return d.DispatchPaletteItem(ctx, selected, query)
			}
			ctx.ClosePalette()
		}

	case ActionEnterScrollback:
		ctx.EnterScrollback()

	case ActionExitScrollback:
		ctx.ExitScrollback()

	case ActionScrollUp:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollUp(1, ctx.GetRows())
			ctx.RenderScrollback()
		}

	case ActionScrollDown:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollDown(1)
			ctx.RenderScrollback()
		}

	case ActionScrollPageUp:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollUp(15, ctx.GetRows())
			ctx.RenderScrollback()
		}

	case ActionScrollPageDown:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollDown(15)
			ctx.RenderScrollback()
		}

	case ActionScrollTop:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollTop(ctx.GetRows())
			ctx.RenderScrollback()
		}

	case ActionScrollBottom:
		sb := ctx.Scrollback()
		if sb != nil {
			sb.ScrollBottom()
			ctx.RenderScrollback()
		}

	case ActionYank:
		ctx.YankScrollback()

	case ActionDetach:
		ctx.Detach()
		return ErrClientExit

	case ActionKillSession:
		ctx.KillSession()
		return ErrClientExit

	case ActionKillServer:
		ctx.StopServer()
		return ErrClientExit
	}

	return nil
}

// ParseWorkspaceRename extracts a target workspace name from a search query or defaults to work-<N>.
func ParseWorkspaceRename(query string, activeWS int) string {
	parts := strings.Fields(strings.TrimSpace(query))
	name := ""
	if len(parts) >= 2 && strings.EqualFold(parts[0], "rename") {
		name = strings.Join(parts[1:], " ")
	} else if len(parts) == 1 && !strings.EqualFold(parts[0], "rename") {
		name = parts[0]
	}
	if name == "" {
		name = fmt.Sprintf("work-%d", activeWS)
	}
	return name
}
