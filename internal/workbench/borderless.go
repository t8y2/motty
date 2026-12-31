package workbench

import (
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

var (
	hitSettingsBorderless = tree.ID(settingsHits, "borderless-mode")
	hitBorderlessToggle   = tree.ID(shellHits, "borderless-toggle")
	hitBorderlessPin      = tree.ID(shellHits, "borderless-pin")
	hitBorderlessBar      = tree.ID(shellHits, "borderless-bar")
	hitShowBorderlessBar  = tree.ID(shellHits, "show-borderless-bar")
	hitHideBorderlessBar  = tree.ID(shellHits, "hide-borderless-bar")
)

const borderlessRevealDelay = 200 * time.Millisecond

type borderlessState struct {
	enabled bool
	// Everything below is local to the window, not part of the preference.
	workspace                    layoutcore.WorkspaceID
	over, pinned, keyboard, menu bool
	due                          time.Duration
	panels                       [sidePanelCount]bool
	workspacePanels              map[layoutcore.WorkspaceID][sidePanelCount]bool
	commands, composer           bool
}

func (state *State) canSetBorderless() bool {
	return !state.elevated && !browserPlatform()
}

// Background terminals are sized for their return, not for the settings or
// file page that happens to cover them now.
func (state *State) borderlessWorkspace(id layoutcore.WorkspaceID) bool {
	if !state.borderless.enabled || id == 0 || !state.canSetBorderless() {
		return false
	}
	var scratch [layoutcore.MaxPanes]layoutcore.Pane
	panes := state.deck.Panes(id, scratch[:0])
	for _, pane := range panes {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok || !state.paintsTerminalPane(session) || session.host.isDesktop() {
			return false
		}
	}
	return len(panes) != 0
}

func (state *State) borderlessSession(sessionID uint32) bool {
	if !state.borderless.enabled {
		return false
	}
	id, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	return ok && state.borderlessWorkspace(id)
}

func (state *State) borderlessActive() bool {
	return state.borderless.enabled && state.terminalPage() && !state.appLocked() && state.borderlessWorkspace(state.deck.ActiveWorkspace())
}

func (state *State) borderlessTabPage() bool {
	return state.borderless.enabled && state.canSetBorderless() &&
		(state.borderlessWorkspace(state.deck.ActiveWorkspace()) || state.activeSection == sectionSettings && state.settingsTab && state.borderlessWorkspace(state.deck.ActiveWorkspace()))
}

func (state *State) windowBarReserve() float32 {
	if state.borderlessActive() {
		return 0
	}
	return windowBarHeight
}

func (state *State) windowTabOrientation() tabOrientation {
	if state.tabOrientation == tabsVertical && state.borderlessTabPage() {
		return tabsHorizontal
	}
	return state.tabOrientation
}

func (state *State) setBorderless(enabled bool) bool {
	if state.borderless.enabled == enabled {
		return false
	}
	state.borderless = borderlessState{enabled: enabled}
	for i := range state.sessions {
		session := &state.sessions[i]
		if session.forwards != nil {
			session.forwards.borderless = false
		}
		if session.remoteLogs != nil {
			session.remoteLogs.borderless = false
		}
	}
	for _, w := range state.remoteWindows {
		w.borderless = false
	}
	state.applyTabOrientation()
	return true
}

func (state *State) borderlessBarVisible() bool {
	b := &state.borderless
	// Never hide the warning that input is going to multiple sessions.
	return b.pinned || b.over || b.keyboard || state.tabInlineActive() || state.broadcastOn() ||
		b.menu || state.popupMenuOpen() || state.toolbarDock.menu && state.toolbarDock.overflow
}

// Only floating controls and dock headers move below the bar, never the PTY.
func (state *State) borderlessBarOverlap(top float32) float32 {
	if state.borderless.enabled && top < windowBarHeight && state.borderlessBarVisible() && state.borderlessActive() {
		return windowBarHeight - top
	}
	return 0
}

func (state *State) windowChrome() app.WindowChrome {
	if !state.borderlessActive() {
		return app.WindowChrome{}
	}
	return app.WindowChrome{HideControls: !state.borderlessBarVisible(), HideBorder: true}
}

func (state *State) syncBorderless(canvas *gfx.Canvas) {
	b := &state.borderless
	if !b.enabled {
		return
	}
	var id layoutcore.WorkspaceID
	if state.borderlessActive() {
		id = state.deck.ActiveWorkspace()
		if state.pendingFocus.Scope() == hitComposeInput && !state.composerShown() {
			state.returnKeyboardToTerminal()
		}
	}
	if b.workspace != id {
		if id == 0 {
			b.over, b.pinned, b.keyboard, b.menu, b.due = false, false, false, false, 0
		} else {
			b.over, b.keyboard, b.menu, b.due = false, false, false, 0
		}
		if id == 0 || b.workspace == 0 {
			state.tabHover = windowTabHover{}
			state.cancelTabDrag()
			state.toolbarDock.drag = toolbarDockDrag{}
			state.focusTabs.drag = workspaceFocusDrag{}
			state.resetTabStrip()
		}
		b.workspace = id
		if state.terminalPage() && !state.appLocked() {
			state.fitWorkspaceTerminals(state.deck.ActiveWorkspace())
		}
	}
	b.menu = b.menu && state.popupMenuOpen() || b.menu && state.toolbarDock.menu && state.toolbarDock.overflow
	if b.due != 0 {
		if !canvas.Pressed().IsZero() || !canvas.WindowActive() || state.dialogOrMenuOpen() {
			b.due = 0
		} else {
			canvas.RequestFrameIn(max(time.Millisecond, b.due-state.now()))
		}
	}
}

func (state *State) trackBorderlessBar(event gfx.PointerEvent) bool {
	b := &state.borderless
	if b.workspace == 0 {
		return false
	}
	wasOver, due := b.over, b.due
	over := event.Kind != gfx.PointerExit && event.Y >= 0 && event.Y < windowBarHeight+fullscreenBarRevealSlack
	b.due = 0
	switch {
	case state.dialogOrMenuOpen() || state.toolbarDock.menu || state.tabInlineActive():
		// A menu keeps its anchor, but dismissal uses the current pointer position.
		b.over = state.borderlessBarVisible() && over
	case event.Kind != gfx.PointerUp && (state.tabDrag.pressed || state.toolbarDock.drag.pressed || state.windowBarScroll.dragging || event.Captured):
		// A gesture owns the pointer until it releases.
	case state.borderlessBarVisible():
		if event.Kind != gfx.PointerUp || !event.Captured {
			b.over = over
		}
	case event.Kind == gfx.PointerMove && event.Device == gfx.PointerMouse && !state.pointerHeld:
		// Leave the native resize grip and the corners to the window manager.
		if event.Y >= 6 && event.Y < 16 && event.X >= state.viewport.Width/3 && event.X < state.viewport.Width*2/3 {
			b.due = due
			if due == 0 {
				b.due = state.now() + borderlessRevealDelay
			}
		}
	}
	return wasOver != b.over || due != b.due
}

func (state *State) advanceBorderlessBar() {
	b := &state.borderless
	if b.due != 0 && state.now() >= b.due {
		b.due = 0
		b.over = state.borderlessActive() && !state.pointerHeld && !state.windowInactive && !state.dialogOrMenuOpen()
	}
}

func (state *State) declareBorderlessBar() {
	chrome := &state.chrome
	bounds := gfx.Rect{Width: state.viewport.Width, Height: windowBarHeight}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerPaneChrome, Bounds: bounds}).Children(func() {
		ui.Column().Fill().Background(state.pal.shell).Children(func() {
			state.declareWindowBar(&chrome.bar, false, false, chrome.shellGeometry, chrome.shellScroll)
		})
	})
}

// Revealing a workspace dock must not unmask the same dock in another tab.
func (state *State) revealBorderlessPanel(panel sidePanel, workspace layoutcore.WorkspaceID) {
	if !state.borderlessWorkspace(workspace) {
		return
	}
	b := &state.borderless
	if b.workspacePanels == nil {
		b.workspacePanels = make(map[layoutcore.WorkspaceID][sidePanelCount]bool)
	}
	panels := b.workspacePanels[workspace]
	panels[panel] = true
	b.workspacePanels[workspace] = panels
}

// Mask existing dock preferences rather than closing tools or their sessions.
func (state *State) panelHidden(panel sidePanel) bool {
	return state.terminalPage() && !state.appLocked() && state.panelHiddenFor(panel, state.deck.ActiveWorkspace())
}

func (state *State) panelHiddenFor(panel sidePanel, workspace layoutcore.WorkspaceID) bool {
	if !state.borderlessWorkspace(workspace) || state.sidePanelDetachedForWorkspace(panel, workspace) {
		return false
	}
	switch panel {
	case sidePanelHosts, sidePanelMux, sidePanelHistory:
		return !state.borderless.panels[panel]
	case sidePanelProcesses, sidePanelContainers:
		w := state.dockedRemoteToolForWorkspace(workspace, remoteModeForPanel(panel))
		return w == nil || !w.borderless
	default:
		return !state.borderless.workspacePanels[workspace][panel]
	}
}
