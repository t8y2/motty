package workbench

import (
	"fmt"
	"slices"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var toolbarSettingsHits = tree.Feature("toolbar-settings")
var (
	hitToolbarSettingsOpen = [3]gfx.ID{tree.ID(toolbarSettingsHits, "window"), tree.ID(toolbarSettingsHits, "terminal"), tree.ID(toolbarSettingsHits, "sftp")}
	hitToolbarEnableAll    = tree.ID(toolbarSettingsHits, "enable-all")
	hitToolbarDisableAll   = tree.ID(toolbarSettingsHits, "disable-all")
	hitToolbarReset        = tree.ID(toolbarSettingsHits, "reset")
	hitToolbarToggles      = tree.Sub(toolbarSettingsHits, tree.Name("toggle"))
	hitToolbarHandles      = tree.Sub(toolbarSettingsHits, tree.Name("handle"))
)

const (
	toolbarEntryCardHeight = float32(44)
	toolbarEntryGap        = float32(4)
	toolbarEntryHeight     = toolbarEntryCardHeight + toolbarEntryGap
)

type toolbarSettingsUI struct {
	group toolbarGroup
	// rows is the entries' list: its rows are dragged, or moved with Alt and the
	// arrows, to reorder them.
	rows ui.ListState
	// body declares the sheet's controls and list. It is made once, when the
	// sheet opens, so a paint does not allocate it again.
	body    func()
	rowDecl func(ui.ListRow)
	// zones holds each entry's dock zone for its Select to write, and zoneLabel
	// names a zone. A Select keeps its open list by the address of its value, so
	// every entry has a value of its own that outlives a paint, and the label
	// func is made once so a row's paint does not allocate one.
	zones          []toolbarDockZone
	zoneLabel      func(toolbarDockZone) string
	bodyWidth      float32
	controlsHeight float32
	list           ui.Box
}

func (state *State) toolbarGroupName(group toolbarGroup) string {
	m := state.messages.Toolbars
	return [3]string{m.Window, m.Terminal, m.SFTP}[group]
}

func toolbarEntryIndex(group toolbarGroup, key string) int {
	offset := 0
	for _, catalog := range toolbarCatalog[:group] {
		offset += len(catalog)
	}
	for i, spec := range toolbarCatalog[group] {
		if spec.key == key {
			return offset + i
		}
	}
	return -1
}

// reorderHandle draws the six-dot grip a reorder row starts with: a 28px
// button at the row's left, as the painted ReorderList's handle was.
func reorderHandle(id gfx.ID, label string, disabled bool, height float32) ui.Box {
	color := ui.PageTheme().MutedForeground
	if disabled {
		color.Alpha *= .5
	}
	// The grip is drawn from elements rather than a Draw callback: a callback
	// made for each row in each paint allocates.
	handle := ui.Slot().Size(28, max(height-8, 0)).Shrink(0).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Cursor: gfx.PointerCursorHand, Disabled: disabled}).
		Focus(ui.Look{}.Ring(1, ui.PageTheme().Ring))
	handle.Children(func() {
		ui.Column().Fill().Gap(2).Items(ui.Center).Justify(ui.Center).Children(func() {
			for range 3 {
				ui.Row().Gap(2).Children(func() {
					ui.Slot().Size(2, 2).Radius(1).Background(color)
					ui.Slot().Size(2, 2).Radius(1).Background(color)
				})
			}
		})
	})
	return handle
}

// toolbarSettingsHiddenRow finds the saved folder row that is temporarily
// covered by the upload dropdown.
func (state *State) toolbarSettingsHiddenRow(group toolbarGroup) int {
	if state.toolbarEntryAvailable(group, hitSFTPUploadDirectory) {
		return -1
	}
	return slices.IndexFunc(state.toolbars.entries(group), func(entry toolbarEntry) bool {
		return entry.Key == "upload-folder"
	})
}

func toolbarSettingsLayoutIndex(row, hiddenRow int) int {
	if hiddenRow >= 0 && row >= hiddenRow {
		return row + 1
	}
	return row
}

func (state *State) toolbarSettingsEntry(group toolbarGroup, row int) toolbarEntry {
	index := toolbarSettingsLayoutIndex(row, state.toolbarSettingsHiddenRow(group))
	return state.toolbars.entries(group)[index]
}

func (state *State) toolbarSettingsCounts(group toolbarGroup) (enabled, available int) {
	entries := state.toolbars.entries(group)
	available = len(entries)
	hiddenRow := state.toolbarSettingsHiddenRow(group)
	if hiddenRow >= 0 {
		available--
	}
	for i, entry := range entries {
		spec, ok := toolbarSpecFor(group, entry.Key)
		if i != hiddenRow && ok && state.toolbarVisible(group, spec.id) {
			enabled++
		}
	}
	return enabled, available
}

func (state *State) paintToolbarSettingsRows(page *settingsPage) {
	m := state.messages.Toolbars
	if state.toolbars.summaryFormat != m.EnabledFmt {
		state.toolbars.summary = [3]string{}
		state.toolbars.summaryFormat = m.EnabledFmt
	}
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		enabled, available := state.toolbarSettingsCounts(group)
		if state.toolbars.summary[group] == "" || state.toolbars.summaryCounts[group] != enabled || state.toolbars.summarySizes[group] != available {
			state.toolbars.summary[group] = fmt.Sprintf(m.EnabledFmt, enabled, available)
			state.toolbars.summaryCounts[group], state.toolbars.summarySizes[group] = enabled, available
		}
		page.actionRow(state.toolbarGroupName(group), state.toolbars.summary[group], false,
			components.ButtonAction{ID: hitToolbarSettingsOpen[group], Label: m.Customize, Variant: components.ButtonDefault})
	}
}

func (state *State) openToolbarSettings(group toolbarGroup) {
	editor := &state.toolbarEditor
	*editor = toolbarSettingsUI{group: group}
	editor.body = func() { state.declareToolbarSettingsBody() }
	editor.rowDecl = state.declareToolbarEntry
	editor.zoneLabel = state.toolbarDockZoneLabel
	editor.zones = make([]toolbarDockZone, len(toolbarCatalog[toolbarWindow])+len(toolbarCatalog[toolbarTerminal]))
	editor.rows.Key = func(i int) int { return toolbarEntryIndex(group, state.toolbarSettingsEntry(group, i).Key) }
	editor.rows.Label = func(i int) string {
		spec, _ := toolbarSpecFor(group, state.toolbarSettingsEntry(group, i).Key)
		return state.toolbarLabel(spec.id)
	}
	editor.rows.NoTypeahead = true
	editor.rows.Reorder = func(rows []int, to int) { state.moveToolbarEntry(rows[0], to) }
	editor.rows.Handle = hitToolbarHandles
	// The terminal's size switch and the window's floating hosts sit over the list.
	switch group {
	case toolbarTerminal:
		editor.controlsHeight = 48
	case toolbarWindow:
		editor.controlsHeight = 68
	}
	editor.bodyWidth = settingsColumnMax
	if state.terminalOnly || state.elevated {
		return // this window shows no toolbars to edit, or keeps no settings
	}
	// The editor is a sheet of the General page, where the toolbars' rows are:
	// from a toolbar's own menu it opens there first.
	if state.activeSection != sectionSettings || state.settingsCategory != settingsGeneral {
		state.openSettingsCategory(settingsGeneral)
	}
	if state.activeSection != sectionSettings {
		return
	}
	state.openSettingsSheet(settingsSheetToolbar, hitToolbarSettingsOpen[group])
}

func (state *State) clickToolbarSettings(id gfx.ID) {
	editor := &state.toolbarEditor
	switch {
	case id == hitToolbarReset:
		state.toolbars.layouts[editor.group] = nil
		state.resetToolbarDockGroup(editor.group)
		if editor.group == toolbarTerminal {
			state.terminalToolbarSize = terminalToolbarSmall
		}
		if editor.group == toolbarWindow {
			state.enableNavigationForHiddenSidebar()
			state.rdpFloatingHosts = false
		}
	case id == hitSettingsRDPFloatingHosts && editor.group == toolbarWindow:
		state.rdpFloatingHosts = !state.rdpFloatingHosts
		state.panelDockChanged()
		return
	case id == hitToolbarEnableAll || id == hitToolbarDisableAll:
		entries := state.toolbars.customize(editor.group)
		for i := range entries {
			entries[i].Enabled = id == hitToolbarEnableAll
		}
		// The latency row's switch is the Show latency preference itself.
		if editor.group == toolbarTerminal {
			state.terminalShowLatency = id == hitToolbarEnableAll
		}
	case id.Scope() == hitToolbarToggles:
		index := item(id)
		first := toolbarEntryIndex(editor.group, toolbarCatalog[editor.group][0].key)
		if index < first || index >= first+len(toolbarCatalog[editor.group]) {
			return
		}
		spec := toolbarCatalog[editor.group][index-first]
		if !state.toolbarEntryAvailable(editor.group, spec.id) {
			return
		}
		key := spec.key
		entries := state.toolbars.customize(editor.group)
		if editor.group == toolbarTerminal && key == "latency" {
			// The switch shows the Show latency preference, so it toggles that
			// preference rather than a possibly stale mirror in the layout.
			state.terminalShowLatency = !state.terminalShowLatency
			for i := range entries {
				if entries[i].Key == key {
					entries[i].Enabled = state.terminalShowLatency
					break
				}
			}
			break
		}
		for i := range entries {
			if entries[i].Key == key {
				entries[i].Enabled = !entries[i].Enabled
				break
			}
		}
	default:
		return
	}
	state.toolbarDockChanged()
}

// moveToolbarEntry puts the entry at row from before row to (the number of entries for
// the end), as ListState.Reorder says.
func (state *State) moveToolbarEntry(from, to int) {
	editor := &state.toolbarEditor
	entries := state.toolbars.customize(editor.group)
	hiddenRow := state.toolbarSettingsHiddenRow(editor.group)
	count := len(entries)
	if hiddenRow >= 0 {
		count--
	}
	if from < 0 || from >= count || to < 0 || to > count {
		return
	}
	// Shift only editor rows, keeping the suppressed folder row at its saved slot.
	entry := entries[toolbarSettingsLayoutIndex(from, hiddenRow)]
	if from < to {
		to--
		for i := from; i < to; i++ {
			entries[toolbarSettingsLayoutIndex(i, hiddenRow)] = entries[toolbarSettingsLayoutIndex(i+1, hiddenRow)]
		}
	} else {
		for i := from; i > to; i-- {
			entries[toolbarSettingsLayoutIndex(i, hiddenRow)] = entries[toolbarSettingsLayoutIndex(i-1, hiddenRow)]
		}
	}
	entries[toolbarSettingsLayoutIndex(to, hiddenRow)] = entry
	state.reorderToolbarDockGroup(editor.group)
	state.toolbarDockChanged()
}

// toolbarSettingsScroll gives the wheel over the entries to the page's list and keeps
// it from reaching what lies behind the dialog.
func (state *State) toolbarSettingsScroll(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.toolbarEditor.list.Rect()) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

// toolbarSizeChoices are the three sizes the switch offers.
var toolbarSizeChoices = [...]terminalToolbarSize{terminalToolbarSmall, terminalToolbarMedium, terminalToolbarLarge}

func (state *State) toolbarSizeLabel(size terminalToolbarSize) string {
	switch size {
	case terminalToolbarMedium:
		return state.messages.SettingsToolbarSizeMedium
	case terminalToolbarLarge:
		return state.messages.SettingsToolbarSizeLarge
	}
	return state.messages.SettingsToolbarSizeSmall
}

// declareToolbarSize declares the terminal toolbar's size switch in the dialog
// body. It is a page Choice, so its arrows move between the options.
func (state *State) declareToolbarSize(bodyWidth float32) {
	theme := ui.PageTheme()
	labelWidth := min(200, bodyWidth/2)
	ui.Text(state.messages.SettingsToolbarSize).Width(labelWidth).FontSize(theme.Metrics.FontSizeM).Color(theme.MutedForeground).Ellipsis()
	if ui.Choice(&state.terminalToolbarSize, toolbarSizeChoices[:], state.toolbarSizeLabel).Grow(1).Height(32).Changed() {
		state.applyTerminalToolbarSize()
	}
}

// declareToolbarSettingsBody declares the dialog's body: the terminal size
// switch over the room the reorder list is painted into.
func (state *State) declareToolbarSettingsBody() {
	editor := &state.toolbarEditor
	ui.Column().Fill().Children(func() {
		if editor.group == toolbarTerminal {
			ui.Row().Height(editor.controlsHeight).Shrink(0).Gap(12).Items(ui.Center).Children(func() {
				state.declareToolbarSize(editor.bodyWidth)
			})
		} else if editor.group == toolbarWindow {
			state.declareFloatingHostsSetting(editor.controlsHeight)
		}
		count := len(state.toolbars.entries(editor.group))
		if state.toolbarSettingsHiddenRow(editor.group) >= 0 {
			count--
		}
		editor.list = ui.List(&editor.rows, count, editor.rowDecl).Grow(1).MinHeight(0).FillWidth().
			PadSides(0, 14, 0, 0).AlwaysScrollbars().ScrollbarSize(14).
			Label(state.toolbarGroupName(editor.group))
	})
}

func (state *State) declareFloatingHostsSetting(height float32) {
	m, theme := state.messages.HostsPanel, ui.PageTheme()
	ui.Row().FillWidth().Height(height).Shrink(0).PadSides(0, 12, 6, 8).Gap(12).Items(ui.Center).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Text(m.FloatRDP).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).Ellipsis()
			ui.Paragraph(m.FloatRDPDescription, 2).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).LineHeight(16)
		})
		state.switchBox(hitSettingsRDPFloatingHosts, state.pageFlag(state.rdpFloatingHosts), m.FloatRDP)
	})
}

// declareToolbarEntry declares one entry of the editor's list: its icon, name, dock
// position and switch, in a row that is dragged to move it.
func (state *State) declareToolbarEntry(row ui.ListRow) {
	editor, theme := &state.toolbarEditor, state.Theme()
	entry := state.toolbarSettingsEntry(editor.group, row.Index)
	spec, _ := toolbarSpecFor(editor.group, entry.Key)
	label := state.toolbarLabel(spec.id)
	index := toolbarEntryIndex(editor.group, entry.Key)
	color := theme.Foreground
	if !entry.Enabled {
		color = theme.MutedForeground
	}
	// The List measures the element it declares. Give it the card and the gap as
	// one row so scrolling reaches the card's whole height at the end.
	row.Element.Height(toolbarEntryHeight).Children(func() {
		ui.Row().FillWidth().Height(toolbarEntryCardHeight).MarginBottom(toolbarEntryGap).PadSides(0, 7, 0, 3).Gap(8).Items(ui.Center).
			Radius(theme.Metrics.RadiusControl).Border(1, theme.Border).Background(theme.Background).Children(func() {
			// The handle is named by its row: the list starts a drag from the handle
			// the row's index names (ListState.Handle).
			reorderHandle(hitToolbarHandles.At(row.Index), label, false, toolbarEntryCardHeight)
			ui.Row().Grow(1).Gap(10).Items(ui.Center).Children(func() {
				ui.Icon(lucideIcons[spec.icon]).Size(18, 18).Color(color).Shrink(0)
				ui.Text(label).FontSize(theme.Metrics.FontSizeM).Color(color).Ellipsis().Grow(1).MinWidth(40)
				// A sheet too narrow for the zone's list beside the name leaves it
				// out: the tool is placed from the toolbar's own menu then.
				if editor.group <= toolbarTerminal && state.settings.sheetWidth >= toolbarZoneSheetMin {
					state.declareToolbarEntryZone(spec, label, index)
				}
				checked := entry.Enabled
				if editor.group == toolbarTerminal && entry.Key == "latency" {
					// This switch is the same preference as Settings > Show latency.
					checked = state.terminalShowLatency
				}
				state.switchBox(hitToolbarToggles.At(index), state.pageFlag(checked), label)
			})
		})
	})
}

// toolbarZoneSheetMin is the narrowest sheet whose rows hold the zone's list
// beside the handle, the name and the switch.
const toolbarZoneSheetMin = float32(420)

// toolbarZoneChoices are the zones an entry's dropdown offers, grouped by the
// edge they lie along.
var toolbarZoneChoices = [...]toolbarDockZone{
	toolbarDockTopLeft, toolbarDockTop,
	toolbarDockLeftTop, toolbarDockLeftBottom,
	toolbarDockSideTop, toolbarDockSideBottom,
	toolbarDockBottom, toolbarDockBottomRight,
}

// declareToolbarEntryZone declares the dropdown that places one entry. The
// entry keeps its row in the list, so what the reader just moved stays where
// they are looking (#1854).
func (state *State) declareToolbarEntryZone(spec toolbarSpec, label string, index int) {
	editor := &state.toolbarEditor
	// index counts the entries of the groups before this one, so it is unique.
	zone := &editor.zones[index]
	*zone = state.toolbarDockZoneFor(editor.group, spec.key)
	if ui.Select(zone, toolbarZoneChoices[:], editor.zoneLabel).Small().Width(150).Shrink(0).Label(label).Changed() {
		target := *zone
		ui.After(func() { state.moveToolbarDockTool(spec.id, target, gfx.ID{}, false) })
	}
}
