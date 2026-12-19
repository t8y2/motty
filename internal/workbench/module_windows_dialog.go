package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var moduleWindowsDialogHits = tree.Feature("module-windows-settings")

var (
	hitModuleWindowsSettingsOpen    = tree.ID(settingsHits, "module-windows-customize")
	hitModuleWindowsSettingsClose   = tree.ID(moduleWindowsDialogHits, "close")
	hitModuleWindowsSettingsDismiss = tree.ID(moduleWindowsDialogHits, "dismiss")
	hitModuleWindowsResetAll        = tree.ID(moduleWindowsDialogHits, "reset-all")
)

const (
	moduleWindowCardHeight = float32(62)
	moduleWindowCardGap    = float32(8)
	moduleWindowRowHeight  = moduleWindowCardHeight + moduleWindowCardGap
)

type moduleWindowsDialogUI struct {
	rows        ui.ListState
	body        func()
	footer      func()
	rowDecl     func(ui.ListRow)
	bodyHeight  float32
	list        ui.Box
	summary     string
	summaryDet  int
	summaryFmt  string
	summaryMain string
}

func (state *State) detachedModuleDefaultsCount() int {
	count := 0
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		if state.moduleWindowMode(m) == moduleModeWindow {
			count++
		}
	}
	return count
}

// paintModuleWindowsSettingsRow declares one compact row in General Settings
// (mirroring the Toolbar and Sidebar customization rows) that opens a modal
// dialog for configuring all detachable modules without cluttering Settings.
func (state *State) paintModuleWindowsSettingsRow(page *settingsPage) {
	if state.terminalOnly || state.options.OpenContentWindow == nil {
		return
	}
	mw := state.messages.ModuleWindows
	editor := &state.moduleWindows.dialog
	detached := state.detachedModuleDefaultsCount()
	if editor.summary == "" || editor.summaryDet != detached ||
		editor.summaryFmt != mw.SummaryDetachedFmt || editor.summaryMain != mw.SummaryAllMain {
		if detached == 0 {
			editor.summary = mw.SummaryAllMain
		} else {
			editor.summary = fmt.Sprintf(mw.SummaryDetachedFmt, detached, int(detachableModuleCount))
		}
		editor.summaryDet = detached
		editor.summaryFmt = mw.SummaryDetachedFmt
		editor.summaryMain = mw.SummaryAllMain
	}
	page.editing("module_windows")
	page.actionRow(mw.Group, editor.summary, false,
		components.ButtonAction{ID: hitModuleWindowsSettingsOpen, Label: state.messages.Toolbars.Customize, Variant: components.ButtonDefault})
}

func (state *State) openModuleWindowsSettings() {
	editor := &state.moduleWindows.dialog
	*editor = moduleWindowsDialogUI{
		summary:     editor.summary,
		summaryDet:  editor.summaryDet,
		summaryFmt:  editor.summaryFmt,
		summaryMain: editor.summaryMain,
	}
	editor.body = func() { state.declareModuleWindowsDialogBody() }
	editor.footer = func() { state.declareModuleWindowsDialogFooter() }
	editor.rowDecl = state.declareModuleWindowsDialogEntry
	editor.rows.Key = func(i int) int { return i }
	editor.rows.Label = func(i int) string { return state.moduleLabel(detachableModule(i)) }
	editor.rows.NoTypeahead = true
	state.modal = modalModuleWindows
}

func (state *State) closeModuleWindowsDialog() {
	editor := &state.moduleWindows.dialog
	editor.body = nil
	editor.footer = nil
	editor.rowDecl = nil
	editor.list = ui.Box{}
}

func (state *State) clickModuleWindowsDialog(id gfx.ID) {
	switch id {
	case hitModuleWindowsSettingsClose, hitModuleWindowsSettingsDismiss:
		state.closeModal()
	case hitModuleWindowsResetAll:
		changed := false
		for m := detachableModule(0); m < detachableModuleCount; m++ {
			want := m.defaultMode()
			if state.moduleWindows.modes[m] != want {
				state.moduleWindows.modes[m] = want
				changed = true
			}
		}
		if changed {
			state.save()
		}
	}
}

func (state *State) moduleWindowsDialogKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalModuleWindows {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (state *State) moduleWindowsDialogScroll(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.moduleWindows.dialog.list.Rect()) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

func (state *State) declareModuleWindowsDialog() {
	if state.modal != modalModuleWindows {
		return
	}
	editor := &state.moduleWindows.dialog
	mw := state.messages.ModuleWindows
	listHeight := float32(detachableModuleCount) * moduleWindowRowHeight
	viewport := dialogViewport()
	editor.bodyHeight = min(listHeight, max(viewport.Height-250, 120))

	dialog := ui.Dialog(ui.DialogSpec{
		Title: mw.Group, Description: mw.GroupDescription,
		Width: 660, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitModuleWindowsSettingsDismiss, CloseID: hitModuleWindowsSettingsClose,
	})
	dialog.Body(editor.body)
	dialog.Footer(editor.footer)
}

func (state *State) declareModuleWindowsDialogBody() {
	editor := &state.moduleWindows.dialog
	ui.Column().FillWidth().Height(editor.bodyHeight).Shrink(0).Children(func() {
		editor.list = ui.List(&editor.rows, int(detachableModuleCount), editor.rowDecl).
			Grow(1).MinHeight(0).FillWidth().
			PadSides(0, 14, 0, 0).AlwaysScrollbars().ScrollbarSize(14).
			Label(state.messages.ModuleWindows.Group)
	})
}

func (state *State) declareModuleWindowsDialogFooter() {
	mw := state.messages.ModuleWindows
	state.dialogActionFooter(
		components.ButtonAction{ID: hitModuleWindowsResetAll, Label: mw.ResetDefaults, Variant: components.ButtonDefault},
		components.ButtonAction{ID: hitModuleWindowsSettingsClose, Label: state.messages.Toolbars.Close, Variant: components.ButtonSecondary},
	)
}

func (state *State) declareModuleWindowsDialogEntry(row ui.ListRow) {
	theme := state.Theme()
	mod := detachableModule(row.Index)
	label := state.moduleLabel(mod)
	desc := state.moduleDescription(mod)
	mode := state.moduleWindowMode(mod)
	row.Element.Height(moduleWindowRowHeight).Children(func() {
		ui.Row().FillWidth().Height(moduleWindowCardHeight).MarginBottom(moduleWindowCardGap).
			PadSides(0, 10, 0, 12).Gap(10).Items(ui.Center).
			Radius(theme.Metrics.RadiusControl).Border(1, theme.Border).Background(theme.Background).Children(func() {
			ui.Icon(lucideIcons[mod.icon()]).Size(18, 18).Color(state.pal.accent).Shrink(0)
			ui.Column().Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(label).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).Ellipsis()
				if desc != "" {
					ui.Text(desc).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis()
				}
			})
			choice := ui.Choice(&mode, moduleWindowModeChoices[:], state.moduleWindowModeLabel).Shrink(0)
			if choice.Changed() {
				chosen := mode
				ui.After(func() { state.setModuleWindowMode(mod, chosen) })
			}
		})
	})
}
