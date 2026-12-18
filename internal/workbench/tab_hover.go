package workbench

import (
	"slices"
	"strconv"
	"time"

	"github.com/vivaui/viva/gfx"
)

var settingsTabHoverDelayChoices = [...]int{0, 200, 400, 600, 800, 1000}

type windowTabHover struct {
	hit gfx.ID
	tab windowTab
	due time.Duration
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
		state.noteExit != nil || state.tabInlineActive() || state.tabDrag.pressed || state.foreign.active {
		return false
	}
	if w := state.activeSFTPWindow(); w != nil {
		return !w.fileProperties.open && !state.sftpFileDialogOpen()
	}
	if doc := state.activeDocumentTabWindow(); doc != nil {
		return doc.confirm == ""
	}
	return !state.terminalPage() || !state.sftpFileDialogOpen()
}

// The spacer after the status light still belongs to the tab for clicks and
// drags. Crossing it changes the tooltip even though the hit ID stays the same.
func (state *State) trackTabHover(event gfx.PointerEvent) bool {
	bar := &state.chrome.bar
	previous := bar.tooltipGapTab
	bar.tooltipGapTab = gfx.ID{}
	if event.Kind == gfx.PointerMove && event.Device == gfx.PointerMouse && event.Target.Scope() == hitTabList && state.tabOrientation == tabsHorizontal {
		for i := range bar.tabs {
			tab := &bar.tabs[i]
			if tab.id == event.Target && tab.light.Valid() {
				light := tab.light.Rect()
				if event.X >= light.X+light.Width {
					bar.tooltipGapTab = tab.id
				}
				break
			}
		}
	}
	return state.trackTabSwitch(event) || previous != bar.tooltipGapTab
}

// trackTabSwitch starts the delay on entry, so movement within a label keeps
// the same deadline. A press or leaving the label cancels it.
func (state *State) trackTabSwitch(event gfx.PointerEvent) bool {
	if state.tabHoverDelayMS == 0 || event.Kind != gfx.PointerMove || event.Device != gfx.PointerMouse || event.Captured {
		state.tabHover = windowTabHover{}
		return false
	}
	tab := windowTabFromHit(event.Target)
	active, _ := state.activeWindowTab()
	if tab.kind == windowTabNone || tab == active || !state.tabHoverAllowed() {
		state.tabHover = windowTabHover{}
		return false
	}
	if event.Target == state.tabHover.hit {
		return false
	}
	state.tabHover = windowTabHover{
		hit: event.Target, tab: tab,
		due: state.now() + time.Duration(state.tabHoverDelayMS)*time.Millisecond,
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
	if !state.tabHoverAllowed() || state.windowTabIndex(hover.tab) < 0 {
		return
	}
	if active, _ := state.activeWindowTab(); active != hover.tab && state.activateWindowTab(hover.tab) && state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}
