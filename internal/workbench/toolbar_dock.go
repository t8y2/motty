package workbench

import (
	"fmt"
	"slices"

	"github.com/vivaui/viva/gfx"
)

type toolbarDockZone string

const (
	toolbarDockTop         toolbarDockZone = "top"
	toolbarDockTopLeft     toolbarDockZone = "top-left"
	toolbarDockSideTop     toolbarDockZone = "side-top"
	toolbarDockSideBottom  toolbarDockZone = "side-bottom"
	toolbarDockBottom      toolbarDockZone = "bottom"
	toolbarDockLeftTop     toolbarDockZone = "left-top"
	toolbarDockLeftBottom  toolbarDockZone = "left-bottom"
	toolbarDockBottomRight toolbarDockZone = "bottom-right"
)

var toolbarDockZones = [...]toolbarDockZone{toolbarDockTop, toolbarDockSideTop, toolbarDockSideBottom, toolbarDockBottom, toolbarDockLeftTop, toolbarDockLeftBottom, toolbarDockBottomRight, toolbarDockTopLeft}

func toolbarDockAtBottom(zone toolbarDockZone) bool {
	return zone == toolbarDockBottom || zone == toolbarDockBottomRight
}

func toolbarDockVertical(zone toolbarDockZone) bool {
	return zone != toolbarDockTop && zone != toolbarDockTopLeft && !toolbarDockAtBottom(zone)
}

func toolbarDockLeft(zone toolbarDockZone) bool {
	return zone == toolbarDockLeftTop || zone == toolbarDockLeftBottom
}

// defaultToolbarDockZone is the rail or bar a context's tools sit in until the
// user moves them: the window's in the top bar, the session's in the side rail
// the terminal toolbar position names.
func (state *State) defaultToolbarDockZone(group toolbarGroup) toolbarDockZone {
	if group == toolbarTerminal && state.terminalToolbarPosition == terminalToolbarLeft {
		return toolbarDockLeftTop
	}
	return defaultToolbarDockZone(group)
}

// defaultToolbarDockZoneFor is where one tool sits until the user moves it. The
// tools of the files panel stand in the top bar, with the window's other ways
// in: the panel they open stays at its default side (see panel_side.go).
func (state *State) defaultToolbarDockZoneFor(group toolbarGroup, key string) toolbarDockZone {
	if group == toolbarTerminal && filesSideTool(key) {
		return toolbarDockTop
	}
	return state.defaultToolbarDockZone(group)
}

// railToolbarDockZoneFor is the rail a tool takes when the terminal toolbar
// position puts the session's tools in one. The tools of the files panel take
// the rail opposite the session's other tools, since the panel they open docks
// at the other side.
func (state *State) railToolbarDockZoneFor(group toolbarGroup, key string) toolbarDockZone {
	zone := state.defaultToolbarDockZone(group)
	if group == toolbarTerminal && filesSideTool(key) {
		return mirrorToolbarDockZone(zone)
	}
	return zone
}

// filesSideTool reports whether a session tool belongs with the files panel.
func filesSideTool(key string) bool { return key == "files" || key == "file-transfer" }

// mirrorToolbarDockZone is the same place in the other side rail.
func mirrorToolbarDockZone(zone toolbarDockZone) toolbarDockZone {
	switch zone {
	case toolbarDockSideTop:
		return toolbarDockLeftTop
	case toolbarDockSideBottom:
		return toolbarDockLeftBottom
	case toolbarDockLeftTop:
		return toolbarDockSideTop
	case toolbarDockLeftBottom:
		return toolbarDockSideBottom
	}
	return zone
}

func (state *State) ensureToolbarDock() {
	if state.toolbars.dock != nil {
		return
	}
	// Materialize the same layout toolbarDockTools shows before the first move.
	// restoreDock migrates saved layouts and can reorder tools across groups.
	state.toolbars.dock = make([]toolbarDockEntry, 0, len(toolbarCatalog[toolbarWindow])+len(toolbarCatalog[toolbarTerminal]))
	state.eachDefaultDockEntry(func(entry toolbarDockEntry) { state.toolbars.dock = append(state.toolbars.dock, entry) })
}

// Put session actions before the navigation and settings buttons when both
// groups share the top bar. Use the same order when the first drag saves it.
func (state *State) eachDefaultDockEntry(visit func(toolbarDockEntry)) {
	terminal := state.toolbars.entries(toolbarTerminal)
	for _, entry := range state.toolbars.entries(toolbarWindow) {
		if entry.Key == "app-navigation" || entry.Key == "settings" {
			for _, action := range terminal {
				visit(toolbarDockEntry{toolbarTerminal, action.Key, state.defaultToolbarDockZoneFor(toolbarTerminal, action.Key)})
			}
			terminal = nil
		}
		visit(toolbarDockEntry{toolbarWindow, entry.Key, state.defaultToolbarDockZoneFor(toolbarWindow, entry.Key)})
	}
}

// Group identifies the action's context; Zone only controls its placement.
// Entry order is shared by zones so actions from different contexts can mix.
type toolbarDockEntry struct {
	Group toolbarGroup    `json:"group"`
	Key   string          `json:"key"`
	Zone  toolbarDockZone `json:"zone"`
}

func defaultToolbarDockZone(group toolbarGroup) toolbarDockZone {
	if group == toolbarWindow {
		return toolbarDockTop
	}
	return toolbarDockSideTop
}

func (prefs *toolbarPreferences) restoreDock(saved []toolbarDockEntry) {
	if saved == nil {
		return
	}
	prefs.dock = make([]toolbarDockEntry, 0, len(toolbarCatalog[0])+len(toolbarCatalog[1]))
	for _, entry := range saved {
		if entry.Group > toolbarTerminal {
			continue
		}
		if entry.Group == toolbarTerminal && entry.Key == "remote-tools" {
			zone := entry.Zone
			if !slices.Contains(toolbarDockZones[:], zone) {
				zone = defaultToolbarDockZone(entry.Group)
			}
			for _, migratedKey := range [2]string{"containers", "processes"} {
				if !slices.ContainsFunc(prefs.dock, func(other toolbarDockEntry) bool { return other.Group == entry.Group && other.Key == migratedKey }) {
					prefs.dock = append(prefs.dock, toolbarDockEntry{Group: entry.Group, Key: migratedKey, Zone: zone})
				}
			}
			continue
		}
		if _, ok := toolbarSpecFor(entry.Group, entry.Key); !ok {
			continue
		}
		if slices.ContainsFunc(prefs.dock, func(other toolbarDockEntry) bool { return other.Group == entry.Group && other.Key == entry.Key }) {
			continue
		}
		if !slices.Contains(toolbarDockZones[:], entry.Zone) {
			entry.Zone = defaultToolbarDockZone(entry.Group)
		}
		prefs.dock = append(prefs.dock, entry)
	}
	// A terminal tool added by an upgrade follows the side the user's existing
	// terminal tools use; the group setting is not consulted here because it is
	// restored after the layout.
	missingZone := func(group toolbarGroup) toolbarDockZone {
		if group == toolbarTerminal {
			for _, placed := range prefs.dock {
				if placed.Group != toolbarTerminal {
					continue
				}
				switch {
				case toolbarDockLeft(placed.Zone):
					return toolbarDockLeftTop
				case toolbarDockVertical(placed.Zone):
					return toolbarDockSideTop
				}
			}
		}
		return defaultToolbarDockZone(group)
	}
	for group := toolbarWindow; group <= toolbarTerminal; group++ {
		entries := prefs.entries(group)
		for index, entry := range entries {
			if slices.ContainsFunc(prefs.dock, func(other toolbarDockEntry) bool { return other.Group == group && other.Key == entry.Key }) {
				continue
			}
			placed := toolbarDockEntry{group, entry.Key, missingZone(group)}
			if group == toolbarWindow && entry.Key == "app-navigation" {
				if found := slices.IndexFunc(prefs.dock, func(other toolbarDockEntry) bool { return other.Group == toolbarWindow && other.Key == "settings" }); found >= 0 {
					placed.Zone = prefs.dock[found].Zone
					prefs.dock = slices.Insert(prefs.dock, found, placed)
					continue
				}
			}
			// The latency readout used to sit at the top of the rail; keep it
			// ahead of the actions it was pinned above.
			if group == toolbarTerminal && entry.Key == "latency" {
				prefs.dock = slices.Insert(prefs.dock, 0, placed)
				continue
			}
			// A tool added by an upgrade joins the entry it follows in the
			// layout, in that entry's zone, rather than the end of the dock.
			if index > 0 {
				previous := entries[index-1].Key
				if found := slices.IndexFunc(prefs.dock, func(other toolbarDockEntry) bool { return other.Group == group && other.Key == previous }); found >= 0 {
					placed.Zone = prefs.dock[found].Zone
					prefs.dock = slices.Insert(prefs.dock, found+1, placed)
					continue
				}
			}
			prefs.dock = append(prefs.dock, placed)
		}
	}
}

func toolbarDockIdentity(id gfx.ID) (toolbarDockEntry, bool) {
	for group := toolbarWindow; group <= toolbarTerminal; group++ {
		for _, spec := range toolbarCatalog[group] {
			if spec.id == id {
				return toolbarDockEntry{group, spec.key, defaultToolbarDockZone(group)}, true
			}
		}
	}
	return toolbarDockEntry{}, false
}

// windowDockToolAvailable reports whether a window-group tool belongs on the
// page being laid out. The session manager only docks beside workspace panes.
func windowDockToolAvailable(id gfx.ID, sessionPage bool) bool {
	return id != hitHostsPanel || sessionPage
}

func (state *State) windowDockTool(spec toolbarSpec) barTool {
	tool := barTool{id: spec.id, icon: spec.icon, hint: state.toolbarLabel(spec.id)}
	switch spec.id {
	case hitAppNavigation:
		if state.appNavigation.menu || !state.appNavigationUsesMenu() && !state.appNavigationPagesHidden() {
			tool.hint, tool.style = state.messages.HideAppNavigation, iconButtonActive
		}
	case hitTheme:
		if state.appearanceMode == appearanceCustom {
			switch state.applicationTheme.customMode() {
			case customModeDark:
				tool.icon, tool.hint = iconSun, state.messages.Themes.SwitchToCustomLight
			case customModeLight:
				tool.icon, tool.hint = iconDesktop, state.messages.Themes.SwitchToCustomSystem
			default:
				tool.icon, tool.hint = iconMoon, state.messages.Themes.SwitchToCustomDark
			}
			break
		}
		switch state.appearanceMode {
		case appearancePinnedDark:
			tool.icon, tool.hint = iconSun, state.messages.LabelThemeToLight
		case appearancePinnedLight:
			tool.icon, tool.hint = iconDesktop, state.messages.LabelThemeToSystem
		default:
			tool.icon, tool.hint = iconMoon, state.messages.LabelThemeToDark
		}
	case hitTransferCenter:
		if state.transfers.buttonLabel != "" {
			tool.hint = state.transfers.buttonLabel
		}
		if state.transfers.open {
			tool.style = iconButtonActive
		}
	case hitHostsPanel:
		if state.hostsPanelVisible() {
			tool.style = iconButtonActive
		}
		if !state.hostsPanelRevealable() {
			tool.disabled = true
		}
	case hitAIToggle:
		if state.aiPanelVisible() {
			tool.style = iconButtonActive
		}
	case hitTerminalOnlyToggle:
		// The same button leads back: lit while the window is local-terminal only.
		if state.terminalOnly {
			tool.style, tool.hint = iconButtonActive, state.messages.SettingsInterfaceTerminalOnlyOff
		} else {
			tool.hint = state.messages.SettingsInterfaceTerminalOnlyOn
		}
	}
	return tool
}

func (state *State) toolbarDockTools(zone toolbarDockZone, dst *[maxBarTools]barTool) []barTool {
	terminal := &state.toolbarDock.terminalBuffer
	var terminalTools []barTool
	if session, active := state.toolbarRailSession(); session != nil {
		terminalTools = state.activeTerminalTools(session, terminal)
		if !active {
			// Focus rests on a pane with no terminal of its own. Keep the live
			// pane's tools in their places, disabled: the rail belongs to the
			// workspace and its actions cannot address the restored pane. The
			// latency readout describes the live terminal, so it stays out.
			terminalTools = slices.DeleteFunc(terminalTools, func(tool barTool) bool {
				return tool.id == hitToolbarLatency
			})
			// Notes and switching act on the pane with the keyboard, not on
			// the live one, so they stay enabled; an empty pane has nothing
			// to switch.
			for index := range terminalTools {
				if id := terminalTools[index].id; id == hitNotesPanel || id == hitSwitchConnection && state.activeSessionID != 0 {
					continue
				}
				terminalTools[index].disabled = true
			}
		}
	} else if state.noteSidebarVisible() && !state.desktopOwnsNotesToggle(state.desktopInfoBarSession()) {
		// Restored/disconnected sessions still need the action that closes the browser.
		terminalTools = append(terminal[:0], barTool{id: hitNotesPanel, icon: iconNotebook, hint: state.noteText("Notes", "笔记"), style: iconButtonActive})
	}
	tools := dst[:0]
	// Connection progress is a transient navigation action, not a customizable
	// tool; preserve its existing place ahead of the session actions.
	if zone == state.defaultToolbarDockZone(toolbarTerminal) {
		for _, tool := range terminalTools {
			if tool.id == hitConnProgress {
				tools = append(tools, tool)
			}
		}
	}
	// An available update stays in the bar until it is installed or skipped, and
	// is absent otherwise. Like connection progress it is not a customizable
	// tool: it comes and goes with state, so it has no catalog entry to hide.
	if zone == state.defaultToolbarDockZone(toolbarWindow) && state.updateIndicatorVisible() {
		tools = append(tools, barTool{
			id: hitUpdateToolbar, icon: iconDownload, style: iconButtonUpdate,
			hint: fmt.Sprintf(state.messages.Tools.UpdateAvailableFmt, state.update.release.Version),
		})
	}
	appendEntry := func(group toolbarGroup, key string) {
		spec, ok := toolbarSpecFor(group, key)
		if !ok || !state.toolbarVisible(group, spec.id) {
			return
		}
		if group == toolbarWindow {
			if !windowDockToolAvailable(spec.id, state.terminalPage()) {
				return
			}
			tools = append(tools, state.windowDockTool(spec))
			return
		}
		for _, tool := range terminalTools {
			if tool.id == spec.id {
				tools = append(tools, tool)
				return
			}
		}
	}
	if state.toolbars.dock != nil {
		for _, entry := range state.toolbars.dock {
			if entry.Zone == zone {
				appendEntry(entry.Group, entry.Key)
			}
		}
	} else {
		state.eachDefaultDockEntry(func(entry toolbarDockEntry) {
			if entry.Zone == zone {
				appendEntry(entry.Group, entry.Key)
			}
		})
	}
	// The compact pane-tools menu and the single-pane broadcast pause are
	// synthesized after catalog ordering and have no customizable entry of
	// their own. Keep them with the terminal's default rail.
	if zone == state.defaultToolbarDockZone(toolbarTerminal) {
		for _, tool := range terminalTools {
			if tool.id == hitWorkspacePaneTools || tool.id == hitBroadcastPause {
				tools = append(tools, tool)
			}
		}
	}
	if zone == state.defaultToolbarDockZone(toolbarTerminal) && !state.toolbarVisible(toolbarTerminal, hitLocalProxyOpen) {
		if session, ok := state.terminalSideRailSession(); ok {
			if snapshot := state.localProxySnapshot(session); snapshot.Phase == localProxyConnecting || snapshot.Phase == localProxyConnected || snapshot.Phase == localProxyFailed {
				tool := barTool{id: hitLocalProxyOpen, icon: iconLocalProxy, hint: state.messages.LocalProxy.Title, style: iconButtonActive}
				if snapshot.Phase == localProxyConnected && snapshot.RemotePort != 0 {
					tool.hint = fmt.Sprintf(state.messages.LocalProxy.ConnectedFmt, snapshot.RemotePort)
				}
				tools = append(tools, tool)
			}
		}
	}
	return tools
}

// toolbarEntryRank is where a tool sits in the customize list, or -1 when the
// list does not hold it.
func (state *State) toolbarEntryRank(group toolbarGroup, key string) int {
	entries := state.toolbars.entries(group)
	return slices.IndexFunc(entries, func(entry toolbarEntry) bool { return entry.Key == key })
}

// moveToolbarDockTool puts a tool in a dock zone. A drag onto the rail
// (syncLayout) also reorders the customize list, since the reader placed the
// tool there by hand. A plain placement keeps the list order the reader set:
// changing where a tool lives must not move it in the list, or the reader loses
// the tool they just moved (#1854).
func (state *State) moveToolbarDockTool(id gfx.ID, zone toolbarDockZone, before gfx.ID, syncLayout bool) {
	entry, ok := toolbarDockIdentity(id)
	if !ok || id == before || !slices.Contains(toolbarDockZones[:], zone) {
		return
	}
	state.ensureToolbarDock()
	entries := state.toolbars.dock
	index := slices.IndexFunc(entries, func(other toolbarDockEntry) bool { return other.Group == entry.Group && other.Key == entry.Key })
	if index < 0 {
		return
	}
	entries = slices.Delete(entries, index, index+1)
	entry.Zone = zone
	index = len(entries)
	if target, ok := toolbarDockIdentity(before); ok {
		if at := slices.IndexFunc(entries, func(other toolbarDockEntry) bool { return other.Group == target.Group && other.Key == target.Key }); at >= 0 {
			index = at
		}
	} else if !syncLayout {
		// Place the tool beside the neighbours already sharing its zone, in the
		// order the customize list shows, so the rail keeps that order too. Only
		// rows from the tool's own group take part: a zone can hold rows from
		// several groups, and a row's place in another group's list says nothing
		// about where it sits in this one.
		rank := state.toolbarEntryRank(entry.Group, entry.Key)
		for at, other := range entries {
			if other.Zone == zone && other.Group == entry.Group && state.toolbarEntryRank(entry.Group, other.Key) > rank {
				index = at
				break
			}
		}
	}
	state.toolbars.dock = slices.Insert(entries, index, entry)
	if syncLayout {
		// Keep the settings editor's order consistent with direct manipulation,
		// but move only the dragged entry: its new place is the one it was
		// dropped before. Rebuilding the list from the whole dock order would
		// also carry every other tool to wherever an earlier placement left it,
		// which is the jump the reader sees as their list reordering itself
		// (#1854).
		state.moveToolbarEntryToList(entry, index)
	}
	state.toolbarDockChanged()
}

// moveToolbarEntryToList moves one tool in its customize list to match where it
// was dropped on its rail, leaving every other tool where the reader put it.
// index is where the tool sits in the dock list. Only the rows of the same
// group on the same rail say where that is: the tool goes just before the next
// of them, else just after the previous one, and a tool alone on its rail keeps
// its place. A row on another rail, or from another group, says nothing about
// this rail's order, and anchoring on one would make the rail and the list
// disagree.
func (state *State) moveToolbarEntryToList(entry toolbarDockEntry, index int) {
	ordered := state.toolbars.customize(entry.Group)
	moved := slices.IndexFunc(ordered, func(preference toolbarEntry) bool { return preference.Key == entry.Key })
	if moved < 0 {
		return
	}
	neighbour := func(placed toolbarDockEntry) int {
		if placed.Zone != entry.Zone || placed.Group != entry.Group {
			return -1
		}
		return slices.IndexFunc(ordered, func(other toolbarEntry) bool { return other.Key == placed.Key })
	}
	at := -1
	for _, placed := range state.toolbars.dock[index+1:] {
		if next := neighbour(placed); next >= 0 {
			at = next
			break
		}
	}
	if at < 0 {
		for i := index - 1; i >= 0; i-- {
			if previous := neighbour(state.toolbars.dock[i]); previous >= 0 {
				at = previous + 1
				break
			}
		}
	}
	if at < 0 {
		return
	}
	preference := ordered[moved]
	if moved < at {
		at--
	}
	ordered = slices.Delete(ordered, moved, moved+1)
	state.toolbars.layouts[entry.Group] = slices.Insert(ordered, at, preference)
}

func (state *State) toolbarDockChanged() {
	// The layout entry is only a mirror of the Show latency preference; keep it
	// equal so the customize list and the saved layout never disagree.
	state.syncLatencyToolbarEntry()
	state.refitToolbarDock()
	state.save()
}

// Shared restores need the same geometry update without saving recursively.
func (state *State) refitToolbarDock() {
	if !state.appNavigationButtonShown() {
		state.appNavigation = appNavigationState{hide: state.appNavigation.hide}
	}
	state.chrome.geometry.valid = false
	state.toolbarDock.sideScroll = [4]float32{}
	state.toolbarDock.bottomScroll = [2]float32{}
	state.resetTerminalToolRails()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

// Keep a useful tab area; excess top actions remain available in the menu.
func (state *State) toolbarTopLimit(canvas *gfx.Canvas) int {
	leading, trailing := state.windowTitlebarInsets()
	padLeft, padRight := state.windowBarLeftPad(), state.windowBarRightPad()
	insets := max(padLeft, leading) + max(padRight, trailing)
	return max(2, int((state.viewport.Width-insets-state.toolbarTopReserve(canvas))/(barButtonSize+2)))
}

const toolbarDockTopOuterMargin = float32(10)

func (state *State) toolbarTopReserve(canvas *gfx.Canvas) float32 {
	reserve := float32(240)
	if !state.terminalOnly && state.pinnedSFTPTabVisible() && canvas != nil {
		reserve += state.pinnedSFTPWidth(canvas, state.pinnedSFTPCount()) + pinnedSFTPTabMarginLeft + pinnedSFTPTabMarginRight
		if state.tabOrientation != tabsVertical {
			reserve += pinnedSFTPTabDividerWidth + pinnedSFTPTabDividerLeft + pinnedSFTPTabDividerRight
		}
	}
	if len(state.toolbarDock.topLeft.tools) > 0 {
		reserve += toolbarDockTopOuterMargin
	}
	return reserve
}

func (state *State) toolbarDockZoneFor(group toolbarGroup, key string) toolbarDockZone {
	for _, entry := range state.toolbars.dock {
		if entry.Group == group && entry.Key == key {
			return entry.Zone
		}
	}
	return state.defaultToolbarDockZoneFor(group, key)
}

func (state *State) toolbarDockZoneLabel(zone toolbarDockZone) string {
	m := state.messages.Toolbars
	switch zone {
	case toolbarDockTop:
		return m.Top
	case toolbarDockTopLeft:
		return m.TopLeft
	case toolbarDockSideTop:
		return m.SideTop
	case toolbarDockSideBottom:
		return m.SideBottom
	case toolbarDockLeftTop:
		return m.LeftTop
	case toolbarDockLeftBottom:
		return m.LeftBottom
	case toolbarDockBottomRight:
		return m.BottomRight
	default:
		return m.Bottom
	}
}

func (state *State) resetToolbarDockGroup(group toolbarGroup) {
	if group > toolbarTerminal || state.toolbars.dock == nil {
		return
	}
	state.toolbars.dock = slices.DeleteFunc(state.toolbars.dock, func(entry toolbarDockEntry) bool { return entry.Group == group })
	for _, entry := range toolbarDefaults[group] {
		state.toolbars.dock = append(state.toolbars.dock, toolbarDockEntry{group, entry.Key, state.defaultToolbarDockZoneFor(group, entry.Key)})
	}
	defaults := true
	for _, entry := range state.toolbars.dock {
		defaults = defaults && entry.Zone == state.defaultToolbarDockZoneFor(entry.Group, entry.Key)
	}
	if defaults {
		// A default position alone is insufficient: a different context may still
		// have a custom order. Compare that order before dropping the snapshot.
		for other := toolbarWindow; other <= toolbarTerminal; other++ {
			index := 0
			for _, entry := range state.toolbars.dock {
				if entry.Group != other {
					continue
				}
				defaults = defaults && state.toolbars.entries(other)[index].Key == entry.Key
				index++
			}
		}
		if defaults {
			state.toolbars.dock = nil
		}
	}
}

func (state *State) reorderToolbarDockGroup(group toolbarGroup) {
	if group > toolbarTerminal || state.toolbars.dock == nil {
		return
	}
	entries := state.toolbars.entries(group)
	rank := func(key string) int {
		return slices.IndexFunc(entries, func(entry toolbarEntry) bool { return entry.Key == key })
	}
	// Reorder this context within each zone, keeping other contexts in their slots.
	for i := range state.toolbars.dock {
		first := &state.toolbars.dock[i]
		if first.Group != group {
			continue
		}
		for j := i + 1; j < len(state.toolbars.dock); j++ {
			other := &state.toolbars.dock[j]
			if other.Group == group && other.Zone == first.Zone && rank(other.Key) < rank(first.Key) {
				*first, *other = *other, *first
			}
		}
	}
}
