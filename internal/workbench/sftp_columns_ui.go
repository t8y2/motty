package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var sftpColumnSettingsHits = tree.Feature("sftp-column-settings")

var (
	hitSFTPColumnSettingsClose    = tree.ID(sftpColumnSettingsHits, "close")
	hitSFTPColumnSettingsDismiss  = tree.ID(sftpColumnSettingsHits, "dismiss")
	hitSFTPColumnSettingsReset    = tree.ID(sftpColumnSettingsHits, "reset")
	hitSFTPColumnSettingsToggles  = tree.Sub(sftpColumnSettingsHits, tree.Name("toggle"))
	hitSFTPColumnSettingsHandles  = tree.Sub(sftpColumnSettingsHits, tree.Name("handle"))
	hitSFTPDisplaySettings        = tree.ID(sftpHits, "sftp-display-settings")
	hitSFTPDisplaySettingsPopup   = tree.ID(sftpColumnSettingsHits, "display-popover")
	hitSFTPDisplaySettingsDismiss = tree.ID(sftpColumnSettingsHits, "display-dismiss")
	hitSFTPDisplaySettingsReset   = tree.ID(sftpColumnSettingsHits, "display-reset")
	hitSFTPDisplaySettingsChecks  = tree.Sub(sftpColumnSettingsHits, tree.Name("display-check"))
)

const (
	sftpColumnCardHeight = float32(48)
	sftpColumnGap        = float32(4)
	sftpColumnRowHeight  = sftpColumnCardHeight + sftpColumnGap
)

type sftpColumnSettingsUI struct {
	rows ui.ListState
	list ui.Box
}

func (state *State) sftpColumnLabel(key sftpColumnKey) string {
	m := state.messages.Tools
	switch key {
	case sftpColumnName:
		return m.FilesColumnName
	case sftpColumnSize:
		return m.FilesColumnSize
	case sftpColumnModified:
		return m.FilesColumnModified
	case sftpColumnOwner:
		return state.messages.SFTPWindow.PropertiesOwner
	case sftpColumnGroup:
		return state.messages.SFTPWindow.PropertiesGroup
	case sftpColumnPermissions:
		return state.messages.SFTPWindow.PropertiesPermissions
	}
	return ""
}

// The file list calls its first column "Name"; the settings dialog may be more descriptive.
func (state *State) sftpColumnHeaderLabel(key sftpColumnKey) string {
	if key == sftpColumnName {
		return state.messages.SFTPWindow.Name
	}
	return state.sftpColumnLabel(key)
}

func (state *State) openSFTPColumnSettings() {
	state.sftpColumnEditor = sftpColumnSettingsUI{}
	state.modal = modalSFTPColumns
}

func (state *State) clickSFTPColumnSettings(id gfx.ID) {
	switch {
	case id == hitSFTPColumnSettingsClose || id == hitSFTPColumnSettingsDismiss:
		state.closeModal()
		return
	case id == hitSFTPColumnSettingsReset:
		state.sftpColumns.reset()
	case id.Scope() == hitSFTPColumnSettingsToggles:
		key := sftpColumnKey(item(id))
		prefs := state.sftpColumns.withDetails()
		if key <= sftpColumnName || key >= sftpColumnCount ||
			!prefs.setEnabled(key, !prefs.enabled(key)) {
			return
		}
		state.sftpColumns = prefs
	default:
		return
	}
	state.afterSFTPColumnsChanged()
}

func (state *State) afterSFTPColumnsChanged() {
	state.sftpColumnNameMinWidth = 0
	state.save()
	state.invalidateWindow()
	state.invalidateSFTPWindows()
	state.invalidateDetachedPanels()
}

var sftpDisplaySettingsOrder = [sftpColumnCount]sftpColumnKey{
	sftpColumnName,
	sftpColumnPermissions,
	sftpColumnOwner,
	sftpColumnGroup,
	sftpColumnSize,
	sftpColumnModified,
}

func (prefs *sftpColumnPreferences) entryByKey(key sftpColumnKey) *sftpColumnEntry {
	for i := range prefs.entries {
		if prefs.entries[i].Key == key {
			return &prefs.entries[i]
		}
	}
	return nil
}

// declareSFTPDisplaySettingsPopover declares the lightweight column visibility
// popover anchored to a file panel's top-bar display settings button. Remote
// panels show the automatic detail columns as enabled; changing any switch
// records the effective order as the user's own choice.
func (state *State) declareSFTPDisplaySettingsPopover(anchor ui.Box, open *bool, local bool) {
	if open == nil || !*open {
		return
	}
	if !anchor.Valid() {
		*open = false
		return
	}
	theme, m := state.Theme(), state.messages.Tools
	ui.Popover(anchor, open, ui.PopoverSpec{
		Scope:               hitSFTPDisplaySettingsPopup,
		DismissID:           hitSFTPDisplaySettingsDismiss,
		Side:                components.PopoverBottom,
		Align:               ui.End,
		Offset:              6,
		Width:               220,
		Title:               m.FilesDisplaySettings,
		ConsumeOutsidePress: true,
	}, func() {
		prefs := state.sftpColumns
		if !local {
			prefs = prefs.withDetails()
		}
		ui.Column().FillWidth().Gap(4).Children(func() {
			for _, key := range sftpDisplaySettingsOrder {
				entry := prefs.entryByKey(key)
				if entry == nil {
					continue
				}
				label := state.sftpColumnLabel(entry.Key)
				fixed := entry.Key == sftpColumnName
				id := hitSFTPDisplaySettingsChecks.At(int(entry.Key))
				ui.Row().FillWidth().Height(26).Items(ui.Center).Shrink(0).Children(func() {
					if fixed {
						ui.Checkbox(state.pageFlag(true), label).Hit(id, label).Color(theme.MutedForeground).Disabled(true).Grow(1)
						return
					}
					if ui.Checkbox(&entry.Enabled, label).Hit(id, label).Color(theme.PopoverForeground).Grow(1).Changed() {
						prefs.customized = true
						state.sftpColumns = prefs
						state.afterSFTPColumnsChanged()
					}
				})
			}
			ui.Divider().Background(theme.Border).MarginSides(4, 0, 4, 0)
			if ui.Button(m.FilesColumnsReset).Outline().Small().Hit(hitSFTPDisplaySettingsReset, m.FilesColumnsReset).FillWidth().Shrink(0).Clicked() {
				state.sftpColumns.reset()
				state.afterSFTPColumnsChanged()
			}
		})
	})
}

// moveSFTPColumn puts the column at row from before row to, as ListState.Reorder says;
// the name column stays first.
func (state *State) moveSFTPColumn(from, to int) {
	if to > from {
		to--
	}
	prefs := state.sftpColumns.withDetails()
	if !prefs.moveOptional(from, to) {
		return
	}
	state.sftpColumns = prefs
	state.afterSFTPColumnsChanged()
}

func (state *State) sftpColumnSettingsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalSFTPColumns {
		return gfx.EventResult{}
	}
	// The columns are a page List: it routes the arrows and reorders with Alt and
	// the arrows. It has no plain-key reorder or handle-only drag yet.
	if event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// sftpColumnSettingsScroll gives the wheel over the columns list to the page's
// list and keeps it from reaching what lies behind the dialog.
func (state *State) sftpColumnSettingsScroll(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.sftpColumnEditor.list.Rect()) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

// declareSFTPColumnSettings declares the columns editor as a dialog of the page: the
// columns are a List whose rows are dragged, or moved with Alt and the arrows, and each
// has a switch; the name column is fixed in front.
func (state *State) declareSFTPColumnSettings() {
	editor, m := &state.sftpColumnEditor, state.messages.Tools
	editor.rows.Key = func(i int) int { return int(state.sftpColumns.entries[i].Key) }
	editor.rows.Label = func(i int) string { return state.sftpColumnLabel(state.sftpColumns.entries[i].Key) }
	editor.rows.NoTypeahead = true
	editor.rows.Reorder = func(rows []int, to int) {
		if rows[0] > 0 {
			state.moveSFTPColumn(rows[0], to)
		}
	}
	editor.rows.Handle = hitSFTPColumnSettingsHandles
	listHeight := float32(len(state.sftpColumns.entries)) * sftpColumnRowHeight
	viewport := dialogViewport()
	bodyHeight := min(listHeight, max(viewport.Height-250, 96))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: m.FilesColumnsTitle, Description: m.FilesColumnsHint, Width: 560, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitSFTPColumnSettingsDismiss, CloseID: hitSFTPColumnSettingsClose,
	})
	dialog.Body(func() {
		list := ui.List(&editor.rows, len(state.sftpColumns.entries), state.declareSFTPColumn).
			FillWidth().Height(bodyHeight).Shrink(0).
			AlwaysScrollbars().ScrollbarSize(14).Label(m.FilesColumnsTitle)
		if bodyHeight < listHeight {
			list.PadSides(0, 14, 0, 0)
		}
		editor.list = list
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSFTPColumnSettingsReset, Label: m.FilesColumnsReset, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitSFTPColumnSettingsClose, Label: m.FilesColumnsClose, Variant: components.ButtonSecondary},
		)
	})
}

// declareSFTPColumn declares one column's row: its name and its switch.
func (state *State) declareSFTPColumn(row ui.ListRow) {
	theme := state.Theme()
	entry := state.sftpColumns.withDetails().entries[row.Index]
	index := int(entry.Key)
	label := state.sftpColumnLabel(entry.Key)
	fixed := entry.Key == sftpColumnName
	enabled := entry.Enabled || fixed
	color := theme.Foreground
	if !enabled {
		color = theme.MutedForeground
	}
	// The List measures the element it declares. Give it the card and the gap as
	// one row so scrolling reaches the card's whole height at the end.
	row.Element.Height(sftpColumnRowHeight).Children(func() {
		ui.Row().FillWidth().Height(sftpColumnCardHeight).MarginBottom(sftpColumnGap).PadSides(0, 7, 0, 3).Gap(8).Items(ui.Center).
			Radius(theme.Metrics.RadiusControl).Border(1, theme.Border).Background(theme.Background).Children(func() {
			// The handle is named by its row, which is what the list's Handle scope
			// maps back to; the switch and position keep the column's key.
			reorderHandle(hitSFTPColumnSettingsHandles.At(row.Index), label, fixed, sftpColumnCardHeight)
			ui.Row().Grow(1).Gap(10).Items(ui.Center).Children(func() {
				ui.Text(label).FontSize(theme.Metrics.FontSizeM).Color(color).Ellipsis().Grow(1)
				toggle := state.switchBox(hitSFTPColumnSettingsToggles.At(index), state.pageFlag(enabled), label)
				if fixed {
					toggle.Disabled(true)
				}
			})
		})
	})
}
