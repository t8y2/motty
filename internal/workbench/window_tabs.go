package workbench

import (
	"github.com/vivaui/viva/components"

	layoutcore "motty/internal/workspace"
)

// The window bar shows three kinds of tabs in one strip: the workspace tabs,
// the file managers hosted in the window, and the settings page. The settings
// page is the only one that can stand anywhere among them, so it keeps the tab
// it follows rather than a number that would shift when another tab moves.
type windowTabKind uint8

const (
	// windowTabNone is an unset anchor: the settings tab stands last, where it
	// opened.
	windowTabNone windowTabKind = iota
	// windowTabStart is an anchor before the first tab.
	windowTabStart
	windowTabWorkspace
	windowTabDocument
	windowTabSettings
)

// windowTab names one tab of the window bar.
type windowTab struct {
	kind windowTabKind
	id   uint32
}

// baseTabCount is how many tabs the bar has before the settings page is put
// where it belongs: the workspace tabs, then the file managers.
func (state *State) baseTabCount() int {
	count := len(state.workspaceTabs)
	for _, doc := range state.documentTabs {
		if doc != nil && !doc.closed && doc.inMainTab {
			count++
		}
	}
	return count
}

func (state *State) baseTabAt(index int) (windowTab, bool) {
	if index < 0 {
		return windowTab{}, false
	}
	if index < len(state.workspaceTabs) {
		return windowTab{kind: windowTabWorkspace, id: uint32(state.workspaceTabs[index].ID)}, true
	}
	index -= len(state.workspaceTabs)
	for _, doc := range state.documentTabs {
		if doc == nil || doc.closed || !doc.inMainTab {
			continue
		}
		if index == 0 {
			return windowTab{kind: windowTabDocument, id: doc.tabID}, true
		}
		index--
	}
	return windowTab{}, false
}

func (state *State) baseTabIndex(tab windowTab) int {
	switch tab.kind {
	case windowTabWorkspace:
		for index, candidate := range state.workspaceTabs {
			if uint32(candidate.ID) == tab.id {
				return index
			}
		}
	case windowTabDocument:
		index := len(state.workspaceTabs)
		for _, candidate := range state.documentTabs {
			if candidate == nil || candidate.closed || !candidate.inMainTab {
				continue
			}
			if candidate.tabID == tab.id {
				return index
			}
			index++
		}
	}
	return -1
}

// settingsTabPlace is the gap among the base tabs the settings tab fills: zero
// puts it first, baseTabCount puts it last. A settings tab whose anchor is gone
// comes back at the end.
func (state *State) settingsTabPlace() int {
	if !state.settingsTabShown() {
		return -1
	}
	place := state.baseTabCount()
	switch state.settingsTabAnchor.kind {
	case windowTabStart:
		place = 0
	case windowTabNone:
		place = state.baseTabCount()
	default:
		if index := state.baseTabIndex(state.settingsTabAnchor); index >= 0 {
			place = index + 1
		}
	}
	if state.tabOrientation == tabsHorizontal && place > 0 && place < len(state.workspaceTabs) {
		left := state.workspaceTabs[place-1].GroupID
		if left != 0 && left == state.workspaceTabs[place].GroupID {
			for place < len(state.workspaceTabs) && state.workspaceTabs[place].GroupID == left {
				place++
			}
		}
	}
	return place
}

// windowTabCount is how many tabs the bar shows in the current orientation.
func (state *State) windowTabCount() int {
	count := state.baseTabCount()
	if state.settingsTabShown() {
		count++
	}
	return count
}

// windowTabAt names the tab at index in the order the bar shows them.
func (state *State) windowTabAt(index int) (windowTab, bool) {
	place := state.settingsTabPlace()
	if index < 0 || index >= state.windowTabCount() {
		return windowTab{}, false
	}
	if place >= 0 {
		if index == place {
			return windowTab{kind: windowTabSettings}, true
		}
		if index > place {
			index--
		}
	}
	return state.baseTabAt(index)
}

// windowTabIndex is where tab stands in the bar, or -1 when it is not shown.
func (state *State) windowTabIndex(tab windowTab) int {
	if tab.kind == windowTabSettings {
		return state.settingsTabPlace()
	}
	index := state.baseTabIndex(tab)
	if index < 0 {
		return -1
	}
	if place := state.settingsTabPlace(); place >= 0 && index >= place {
		index++
	}
	return index
}

// activeWindowTab names the tab in front, if the bar reaches it.
func (state *State) activeWindowTab() (windowTab, bool) {
	switch state.activeSection {
	case sectionTerminal:
		if id := state.deck.ActiveWorkspace(); id != 0 {
			return windowTab{kind: windowTabWorkspace, id: uint32(id)}, true
		}
	case sectionDocument:
		if state.documentTabIndex(state.activeDocumentTab) >= 0 {
			return windowTab{kind: windowTabDocument, id: state.activeDocumentTab}, true
		}
	case sectionSettings:
		if state.settingsTabShown() {
			return windowTab{kind: windowTabSettings}, true
		}
	}
	return windowTab{}, false
}

// activateWindowTab brings a tab of the bar to the front.
func (state *State) activateWindowTab(tab windowTab) bool {
	// Another route changed the tab; a hover timer from the old tab is stale.
	state.tabHover = windowTabHover{}
	switch tab.kind {
	case windowTabWorkspace:
		if !state.activateWorkspace(layoutcore.WorkspaceID(tab.id)) {
			return false
		}
		state.save()
		return true
	case windowTabDocument:
		return state.activateDocumentTab(tab.id)
	case windowTabSettings:
		return state.activateSettingsTab()
	}
	return false
}

// activateTabAfterClose brings forward the tab that fills the place closed held
// in the window bar. Like closing a browser tab, the tab to its right takes
// over, or the one to its left when it was last. place is the closed tab's
// index in windowTab order before it left, and the tab must already be gone.
// The pinned File transfer tab still takes over in main-window hosting when no
// regular tab is left, but a close never opens or pops out its window (#3510).
// It reports whether a tab took over.
func (state *State) activateTabAfterClose(place int) bool {
	if count := state.windowTabCount(); count > 0 {
		if place < 0 {
			place = 0
		}
		if place >= count {
			place = count - 1
		}
		if tab, ok := state.windowTabAt(place); ok {
			return state.activateWindowTab(tab)
		}
	}
	if state.pinnedSFTPTabVisible() {
		if shouldOpenFileTransferWindow(state.sftpPinnedTab, state.windowTabCount(), state.sftpWorkspaceDetached(), fileTransferAfterTabClose) {
			state.openPinnedSFTPTab()
			return state.activeSection == sectionSFTP
		}
		// A close never opens the window. With the workspace hosted in the main
		// window the pinned tab still takes the front; one already popped out is
		// left alone rather than raised over the page behind the closed tab.
		if state.sftpWorkspaceDetached() || state.moduleDefaultDetached(moduleSFTPWorkspace) {
			return false
		}
		state.openPinnedSFTPTabInMain()
		return state.activeSection == sectionSFTP
	}
	return false
}

// workspaceInsertIndex is the deck index a drop at slot would take: how many
// workspace tabs stand before the gap, without counting the tab being dragged.
func (state *State) workspaceInsertIndex(slot int, source layoutcore.WorkspaceID) int {
	index := 0
	for at := 0; at < slot; at++ {
		tab, ok := state.windowTabAt(at)
		if !ok {
			break
		}
		if tab.kind == windowTabWorkspace && layoutcore.WorkspaceID(tab.id) != source {
			index++
		}
	}
	return index
}

// settingsPlaceAfterWorkspaceDrop returns the settings tab's display index
// after a workspace drop on the horizontal bar moves source (or inserts a new
// workspace tab when source is zero) to drop.slot.
func (state *State) settingsPlaceAfterWorkspaceDrop(drop tabDrop, source layoutcore.WorkspaceID) (int, bool) {
	if drop.kind != dropReorder || !drop.hasSlot {
		return -1, false
	}
	place := state.settingsTabPlace()
	if place < 0 {
		return -1, false
	}
	if source == 0 {
		if drop.slot <= place {
			place++
		}
		return place, true
	}
	sourceSlot := state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(source)})
	if sourceSlot < 0 {
		return -1, false
	}
	switch {
	case sourceSlot < place && drop.slot > place:
		place--
	case sourceSlot > place && drop.slot <= place:
		place++
	}
	return place, true
}

// placeSettingsTab anchors the settings tab so it sits at gap place among
// the current base tabs.
func (state *State) placeSettingsTab(place int) bool {
	if place <= 0 {
		state.settingsTabAnchor = windowTab{kind: windowTabStart}
		return true
	}
	// Preserve an unanchored settings tab when it stays at the very end.
	if state.settingsTabAnchor.kind == windowTabNone && place == state.baseTabCount() {
		return true
	}
	anchor, ok := state.baseTabAt(place - 1)
	if !ok {
		return false
	}
	state.settingsTabAnchor = anchor
	return true
}

// moveSettingsTab puts the settings tab at gap slot in the bar.
func (state *State) moveSettingsTab(slot int) bool {
	place := state.settingsTabPlace()
	if place < 0 || slot < 0 || slot > state.windowTabCount() || slot == place || slot == place+1 {
		return false
	}
	at := slot
	if at > place {
		at--
	}
	return state.placeSettingsTab(at)
}

// windowTabOptions lists the bar's tabs in display order, for the arrow keys
// that move between them. The slice is reused between key events.
func (state *State) windowTabOptionsOrdered() []components.TabOption {
	options := state.windowTabOptions[:0]
	if state.tabOrientation == tabsHorizontal {
		for _, it := range state.horizontalBarItems() {
			switch it.kind {
			case barItemGroupPill:
				options = append(options, components.TabOption{ID: hitTabGroupList.At(int(it.group.ID)), Label: state.tabGroupDisplayName(it.group)})
			case barItemWorkspace:
				id := hitTabList.At(int(it.workspace.ID))
				for _, option := range state.tabOptions {
					if option.ID == id {
						options = append(options, option)
						break
					}
				}
			case barItemDocument:
				if it.doc != nil {
					id := documentTabID(it.doc.tabID)
					for _, option := range state.fileTabOptions {
						if option.ID == id {
							options = append(options, option)
							break
						}
					}
				}
			case barItemSettings:
				options = append(options, components.TabOption{ID: hitSettingsTab, Label: state.messages.NavSettings})
			}
		}
		state.windowTabOptions = options
		return options
	}
	for index := 0; index < state.windowTabCount(); index++ {
		tab, ok := state.windowTabAt(index)
		if !ok {
			continue
		}
		switch tab.kind {
		case windowTabWorkspace:
			id := hitTabList.At(int(tab.id))
			for _, option := range state.tabOptions {
				if option.ID == id {
					options = append(options, option)
					break
				}
			}
		case windowTabDocument:
			id := documentTabID(tab.id)
			for _, option := range state.fileTabOptions {
				if option.ID == id {
					options = append(options, option)
					break
				}
			}
		case windowTabSettings:
			options = append(options, components.TabOption{ID: hitSettingsTab, Label: state.messages.NavSettings})
		}
	}
	state.windowTabOptions = options
	return options
}
