package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The Side drawer settings live in Settings > Terminal as one titled card: the
// master switch, dock edge, tab order/visibility dialog, remote/local auto-open
// toggles and default tab. Its tab customization dialog matches the Toolbar and
// Sidebar editors in width, card rows and footer so the settings page reads as
// one surface.

var sideDrawerSettingsHits = tree.Feature("side-drawer-settings")

var (
	hitSettingsSideDrawerEnabled       = tree.ID(settingsHits, "side-drawer-enabled")
	hitSettingsSideDrawerAutoOpen      = tree.ID(settingsHits, "side-drawer-auto-open")
	hitSettingsSideDrawerLocalAutoOpen = tree.ID(settingsHits, "side-drawer-local-auto-open")
	hitSideDrawerSettingsOpen          = tree.ID(settingsHits, "side-drawer-customize")
	hitSideDrawerSettingsClose         = tree.ID(sideDrawerSettingsHits, "close")
	hitSideDrawerSettingsDismiss       = tree.ID(sideDrawerSettingsHits, "dismiss")
	hitSideDrawerSettingsReset         = tree.ID(sideDrawerSettingsHits, "reset")
	hitSideDrawerToggles               = tree.Sub(sideDrawerSettingsHits, tree.Name("toggle"))
	hitSideDrawerHandles               = tree.Sub(sideDrawerSettingsHits, tree.Name("handle"))
)

const (
	sideDrawerEntryCardHeight = toolbarEntryCardHeight
	sideDrawerEntryGap        = toolbarEntryGap
	sideDrawerEntryHeight     = toolbarEntryHeight
)

type sideDrawerSettingsUI struct {
	entries       []sideDrawerTabPref
	rows          ui.ListState
	body, footer  func()
	current       ui.C
	rowDecl       func(ui.ListRow)
	bodyHeight    float32
	list          ui.Box
	summary       string
	summaryShown  int
	summaryTotal  int
	summaryFormat string
}

// sideDrawerTabCounts returns how many drawer tabs are currently enabled out of
// the total catalog.
func (state *State) sideDrawerTabCounts() (enabled, total int) {
	entries := state.sideDrawerEntries()
	total = len(entries)
	for _, entry := range entries {
		if entry.Enabled {
			enabled++
		}
	}
	return enabled, total
}

// paintSideDrawerSettings declares the Terminal page's Side drawer group.
func (state *State) paintSideDrawerSettings(page *settingsPage) {
	if state.terminalOnly {
		return
	}
	m, editor := state.messages.SideDrawer, &state.sideDrawerEditor
	enabled, total := state.sideDrawerTabCounts()
	if editor.summary == "" || editor.summaryShown != enabled || editor.summaryTotal != total || editor.summaryFormat != m.TabsSummaryFmt {
		editor.summary = fmt.Sprintf(m.TabsSummaryFmt, enabled, total)
		editor.summaryShown, editor.summaryTotal, editor.summaryFormat = enabled, total, m.TabsSummaryFmt
	}
	page.group(m.Group, func() {
		page.toggleRow(m.Enable, m.EnableDesc, state.sideDrawer.enabled, hitSettingsSideDrawerEnabled)
		state.sideDrawer.edgeChoice = state.panelEdge(sidePanelDrawer)
		settingsChoiceRow(page, m.DockPosition, m.DockPositionDesc, &state.sideDrawer.edgeChoice, sideDrawerEdgeChoices[:], state.sideDrawerEdgeLabel,
			func() { state.setPanelEdge(sidePanelDrawer, state.sideDrawer.edgeChoice) }, nil)
		page.actionRow(m.TabsRow, editor.summary, false,
			components.ButtonAction{ID: hitSideDrawerSettingsOpen, Label: state.messages.Toolbars.Customize, Variant: components.ButtonOutline})
		page.toggleRow(m.AutoOpenRemote, m.AutoOpenRemoteDesc, state.sideDrawer.autoOpenRemote, hitSettingsSideDrawerAutoOpen)
		page.toggleRow(m.AutoOpenLocal, m.AutoOpenLocalDesc, state.sideDrawer.autoOpenLocal, hitSettingsSideDrawerLocalAutoOpen)
		state.sideDrawer.defaultTabChoice = state.sideDrawer.defaultTab
		settingsSelectRow(page, m.DefaultTab, m.DefaultTabDesc, &state.sideDrawer.defaultTabChoice, sideDrawerTabChoices[:], state.sideDrawerTabLabel, nil,
			func() {
				state.sideDrawer.defaultTab = state.sideDrawer.defaultTabChoice
				state.save()
			})
	})
}

func (state *State) openSideDrawerSettings() {
	editor := &state.sideDrawerEditor
	entries := state.sideDrawerEntries()
	copied := make([]sideDrawerTabPref, len(entries))
	copy(copied, entries)
	*editor = sideDrawerSettingsUI{entries: copied}
	editor.body = func() { state.declareSideDrawerSettingsBody(editor.current) }
	editor.footer = func() { state.declareSideDrawerSettingsFooter(editor.current) }
	editor.rowDecl = state.declareSideDrawerEntry
	editor.rows.Key = func(i int) int {
		tab, _ := sideDrawerTabFromKey(editor.entries[i].Key)
		return int(tab)
	}
	editor.rows.Label = func(i int) string {
		tab, _ := sideDrawerTabFromKey(editor.entries[i].Key)
		return state.sideDrawerTabLabel(tab)
	}
	editor.rows.NoTypeahead = true
	editor.rows.Reorder = func(rows []int, to int) { state.moveSideDrawerEntry(rows[0], to) }
	editor.rows.Handle = hitSideDrawerHandles
	state.modal = modalSideDrawerSettings
}

func (state *State) moveSideDrawerEntry(from, to int) {
	editor := &state.sideDrawerEditor
	entries := editor.entries
	if from < 0 || from >= len(entries) || to < 0 || to > len(entries) {
		return
	}
	entry := entries[from]
	if from < to {
		to--
		copy(entries[from:to], entries[from+1:to+1])
	} else {
		copy(entries[to+1:from+1], entries[to:from])
	}
	entries[to] = entry
	state.sideDrawer.tabs = normalizeSideDrawerTabs(entries)
	state.save()
}

func (state *State) clickSideDrawerSettings(id gfx.ID) {
	editor := &state.sideDrawerEditor
	switch {
	case id == hitSideDrawerSettingsClose || id == hitSideDrawerSettingsDismiss:
		state.closeModal()
		return
	case id == hitSideDrawerSettingsReset:
		state.sideDrawer.tabs = nil
		editor.entries = defaultSideDrawerTabs()
		state.save()
		return
	case id.Scope() == hitSideDrawerToggles:
		target := sideDrawerTab(item(id))
		if target >= drawerTabCount {
			return
		}
		enabledCount := 0
		for _, entry := range editor.entries {
			if entry.Enabled {
				enabledCount++
			}
		}
		key := target.key()
		for i := range editor.entries {
			if editor.entries[i].Key != key {
				continue
			}
			if editor.entries[i].Enabled && enabledCount <= 1 {
				return
			}
			editor.entries[i].Enabled = !editor.entries[i].Enabled
			break
		}
		state.sideDrawer.tabs = normalizeSideDrawerTabs(editor.entries)
		state.save()
	}
}

func (state *State) sideDrawerSettingsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalSideDrawerSettings {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (state *State) sideDrawerSettingsScroll(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.sideDrawerEditor.list.Rect()) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

func (state *State) declareSideDrawerSettings(c ui.C) {
	if state.modal != modalSideDrawerSettings {
		return
	}
	editor, m := &state.sideDrawerEditor, state.messages.SideDrawer
	listHeight := float32(len(editor.entries)) * sideDrawerEntryHeight
	viewport := dialogViewport(c)
	editor.bodyHeight = min(listHeight, max(viewport.Height-250, 96))
	editor.current = c
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.TabsRow, Description: m.TabsHint,
		Width: 560, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitSideDrawerSettingsDismiss, CloseID: hitSideDrawerSettingsClose,
	})
	dialog.Body(editor.body)
	dialog.Footer(editor.footer)
}

func (state *State) declareSideDrawerSettingsBody(c ui.C) {
	editor := &state.sideDrawerEditor
	ui.Column(c).FillWidth().Height(editor.bodyHeight).Shrink(0).Children(func() {
		editor.list = ui.List(c, &editor.rows, len(editor.entries), editor.rowDecl).Grow(1).MinHeight(0).FillWidth().
			PadSides(0, 14, 0, 0).AlwaysScrollbars().ScrollbarSize(14).
			Label(state.messages.SideDrawer.TabsRow)
	})
}

func (state *State) declareSideDrawerSettingsFooter(c ui.C) {
	m := state.messages
	state.dialogActionFooter(c,
		components.ButtonAction{ID: hitSideDrawerSettingsReset, Label: m.SideDrawer.TabsReset, Variant: components.ButtonOutline},
		components.ButtonAction{ID: hitSideDrawerSettingsClose, Label: m.Toolbars.Close, Variant: components.ButtonSecondary},
	)
}

func (state *State) declareSideDrawerEntry(row ui.ListRow) {
	c, editor, theme := row.C, &state.sideDrawerEditor, state.Theme()
	entry := editor.entries[row.Index]
	tab, _ := sideDrawerTabFromKey(entry.Key)
	label := state.sideDrawerTabLabel(tab)
	enabledCount := 0
	for _, item := range editor.entries {
		if item.Enabled {
			enabledCount++
		}
	}
	checked := entry.Enabled
	lastEnabled := checked && enabledCount <= 1
	color := theme.Foreground
	if !checked {
		color = theme.MutedForeground
	}
	row.Element.Height(sideDrawerEntryHeight).Children(func() {
		ui.Row(c).FillWidth().Height(sideDrawerEntryCardHeight).MarginBottom(sideDrawerEntryGap).PadSides(0, 7, 0, 3).Gap(8).Items(ui.Center).
			Radius(theme.Metrics.RadiusControl).Border(1, theme.Border).Background(theme.Background).Children(func() {
			reorderHandle(c, hitSideDrawerHandles.At(row.Index), label, false, sideDrawerEntryCardHeight)
			ui.Row(c).Grow(1).Gap(10).Items(ui.Center).Children(func() {
				ui.Icon(c, lucideIcons[tab.icon()]).Size(18, 18).Color(color).Shrink(0)
				ui.Text(c, label).FontSize(theme.Metrics.FontSizeM).Color(color).Ellipsis().Grow(1)
				ui.Switch(c, state.pageFlag(checked), "").Hit(hitSideDrawerToggles.At(int(tab)), label).
					Disabled(lastEnabled).Shrink(0)
			})
		})
	})
}
