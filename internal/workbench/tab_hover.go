package workbench

import (
	"slices"
	"strconv"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

var settingsTabHoverDelayChoices = [...]int{0, 200, 400, 600, 800, 1000}

type windowTabHover struct {
	tabHoverTarget
	due time.Duration
}

type tabHoverTarget struct {
	hit       gfx.ID
	workspace layoutcore.WorkspaceID
	revision  uint64
}

func normalizeTabHoverDelay(ms int) int {
	if slices.Contains(settingsTabHoverDelayChoices[:], ms) {
		return ms
	}
	return 0
}

func (state *State) settingsTabHoverDelayLabel(ms int) string {
	if ms == 0 {
		return state.messages.SettingsTabHoverOff
	}
	return strconv.Itoa(ms) + "ms"
}

func windowTabFromHit(id gfx.ID) windowTab {
	switch id.Scope() {
	case hitTabList:
		return windowTab{kind: windowTabWorkspace, id: uint32(item(id))}
	case docTabList:
		return windowTab{kind: windowTabDocument, id: uint32(item(id))}
	}
	if id == hitSettingsTab {
		return windowTab{kind: windowTabSettings}
	}
	return windowTab{}
}

func (state *State) tabHoverAllowed() bool {
	if state.tabHoverDelayMS == 0 || state.windowInactive || state.WindowMinimized() || state.appAccessBlocked() || state.dialogOrMenuOpen() ||
		state.noteExit != nil || state.tabInlineActive() || state.tabDrag.pressed || state.focusTabs.drag.pane != 0 || state.foreign.active {
		return false
	}
	if w := state.activeSFTPWindow(); w != nil {
		return !w.fileProperties.open && !state.sftpFileDialogOpen()
	}
	if doc := state.activeDocumentTabWindow(); doc != nil {
		return doc.confirm == ""
	}
	if state.remoteToolPanelOverlayOpenActive() {
		return false
	}
	return !state.terminalPage() || !state.sftpFileDialogOpen()
}

// trackTabHover follows the pointer across the tabs. The spacer after a tab's
// content stays part of the tab for clicks, drags and the tooltip, so a long,
// elided name stays readable there. A quiet strip immediately before the close
// button still suppresses the tooltip, keeping the approach to Close calm. It
// reports whether the hover state changed, so a caller repaints.
func (state *State) trackTabHover(event gfx.PointerEvent) bool {
	bar := &state.chrome.bar
	previous := bar.tooltipQuietTab
	switch {
	case event.Kind == gfx.PointerExit:
		bar.tooltipQuietTab = gfx.ID{}
	case event.Kind == gfx.PointerMove && event.Device == gfx.PointerMouse && state.windowTabOrientation() == tabsHorizontal:
		bar.tooltipQuietTab = gfx.ID{}
		for i := range bar.tabs {
			tab := &bar.tabs[i]
			if tab.id == event.Target && tab.inTooltipQuiet(event.X) {
				bar.tooltipQuietTab = event.Target
				break
			}
		}
	}
	return state.trackTabSwitch(event) || previous != bar.tooltipQuietTab
}

// inTooltipQuiet reports whether x is in the part of the laid-out spacer
// reserved for approaching Close. A collapsed spacer leaves the tab's
// content available for hover.
func (tab *barTab) inTooltipQuiet(x float32) bool {
	if !tab.spacer.Valid() {
		return false
	}
	spacer := tab.spacer.Rect()
	right := spacer.X + spacer.Width
	return x >= max(spacer.X, right-tabCloseQuiet) && x < right
}

// tabHintAllowed reports whether the tab's tooltip and accessibility hint are
// declared. Keyboard focus keeps the hint even while the pointer is in the
// quiet strip before Close.
func (state *State) tabHintAllowed(id gfx.ID) bool {
	return state.chrome.bar.tooltipQuietTab != id || ui.Canvas().FocusVisible() == id
}

// Resolve the target both on entry and at the deadline. Workspace tab hits
// can outlive a layout change that puts a different pane under the pointer.
func (state *State) tabSwitchTarget(hit gfx.ID) tabHoverTarget {
	if hit.Scope() != hitWorkspacePaneTabs && hit.Scope() != hitWorkspaceFocusTab {
		tab := windowTabFromHit(hit)
		if active, _ := state.activeWindowTab(); tab.kind == windowTabNone || tab == active {
			return tabHoverTarget{}
		}
		return tabHoverTarget{hit: hit}
	}
	if !state.terminalPage() || state.workspaceHeaderMenu != workspaceHeaderMenuNone {
		return tabHoverTarget{}
	}
	id := state.deck.ActiveWorkspace()
	state.refreshWorkspaceViews()
	if state.deck.PaneMaximized(id) {
		pane := layoutcore.PaneID(item(hit))
		if hit.Scope() != hitWorkspaceFocusTab || pane == state.deck.ActivePane(id) {
			return tabHoverTarget{}
		}
		if _, ok := state.deck.Pane(id, pane); !ok {
			return tabHoverTarget{}
		}
	} else {
		pos, ok := hit.In(hitWorkspacePaneTabs)
		if !ok || !state.workspaceViewTabbed || pos >= len(state.workspacePaneTabIndices) ||
			state.workspacePaneTabIndices[pos] == state.workspacePaneTabActive {
			return tabHoverTarget{}
		}
	}
	return tabHoverTarget{hit: hit, workspace: id, revision: state.workspaceViewRevision}
}

// trackTabSwitch starts the delay on entry, so movement within a label keeps
// the same deadline. A press or leaving the label cancels it.
func (state *State) trackTabSwitch(event gfx.PointerEvent) bool {
	if state.tabHoverDelayMS == 0 || event.Kind != gfx.PointerMove || event.Device != gfx.PointerMouse || event.Captured {
		state.tabHover = windowTabHover{}
		return false
	}
	target := state.tabSwitchTarget(event.Target)
	if target.hit.IsZero() || !state.tabHoverAllowed() {
		state.tabHover = windowTabHover{}
		return false
	}
	if target == state.tabHover.tabHoverTarget {
		return false
	}
	state.tabHover = windowTabHover{
		tabHoverTarget: target,
		due:            state.now() + time.Duration(state.tabHoverDelayMS)*time.Millisecond,
	}
	return true
}

func (state *State) requestTabHoverFrame(canvas *gfx.Canvas) {
	hover := state.tabHover
	if hover.hit.IsZero() {
		return
	}
	// Layout can move a label away from a stationary pointer.
	if canvas.Hovered() != hover.hit || !canvas.Pressed().IsZero() || !canvas.WindowActive() || !state.tabHoverAllowed() {
		state.tabHover = windowTabHover{}
		return
	}
	if _, ok := canvas.HitBounds(hover.hit); !ok {
		state.tabHover = windowTabHover{}
		return
	}
	canvas.RequestFrameIn(max(time.Millisecond, hover.due-state.now()))
}

func (state *State) advanceTabHover() {
	hover := state.tabHover
	if hover.hit.IsZero() || state.now() < hover.due {
		return
	}
	state.tabHover = windowTabHover{}
	if !state.tabHoverAllowed() || state.tabSwitchTarget(hover.hit) != hover.tabHoverTarget {
		return
	}
	switch hover.hit.Scope() {
	case hitWorkspacePaneTabs:
		state.selectWorkspacePaneTab(state.workspacePaneTabIndices[item(hover.hit)])
	case hitWorkspaceFocusTab:
		state.selectWorkspaceFocusTab(layoutcore.PaneID(item(hover.hit)), true)
	default:
		tab := windowTabFromHit(hover.hit)
		if state.windowTabIndex(tab) < 0 || !state.activateWindowTab(tab) {
			return
		}
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}
