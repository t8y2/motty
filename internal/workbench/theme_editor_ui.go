package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func (state *State) declareThemeEditor() {
	e := &state.themeEditor
	width := min(float32(1120), ui.PageBounds().Width-32)
	height := min(float32(760), ui.PageBounds().Height-40)
	if e.maximized {
		width, height = ui.PageBounds().Width-32, ui.PageBounds().Height-32
	}
	title := state.messages.Themes.ThemeEditor
	if e.deleting {
		title = state.messages.Themes.DeleteTheme
		width, height = min(width, 520), 230
	}
	dialog := ui.Dialog(ui.DialogSpec{Title: title, Width: width, Height: height,
		Layer: dialogLayer, Scope: dialogScope, CloseID: hitThemeClose, NoClose: !e.deleting, InitialFocusID: hitThemeName})
	if !e.deleting {
		dialog.Header(func() {
			// 标题栏按钮以外框为基准，不继承表单内容的内边距。
			padding := ui.PageTheme().Metrics.PadSurface + ui.PageTheme().Metrics.GapItem
			ui.Row().Absolute().Top(4 - padding).Right(4 - padding).Height(36).Children(func() {
				label := state.messages.Themes.Maximize
				if e.maximized {
					label = state.messages.Themes.Restore
				}
				mark := themeMaximizeIcon
				if e.maximized {
					mark = themeRestoreIcon
				}
				ui.Button(label).Icon(mark).IconOnly().Ghost().Size(36, 36).Hit(hitThemeMaximize, label)
				closeLabel := state.messages.Themes.Close
				ui.Button(closeLabel).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(36, 36).Hit(hitThemeClose, closeLabel)
			})
		})
	}
	dialog.Body(func() {
		if e.deleting {
			ui.Paragraph(state.messages.Themes.DeleteDescription, 3).Color(state.pal.text)
			ui.Text(e.draft.name).Color(state.pal.muted).MarginSides(12, 0, 0, 0)
			if e.error != "" {
				state.problemWrapC(e.error)
			}
			return
		}
		ui.Column().Fill().Gap(12).Children(func() {
			narrow := width < 820
			if narrow && !e.expanded {
				ui.Row().Gap(8).Children(func() {
					if ui.Button(state.messages.Themes.Edit).Outline().Clicked() {
						e.previewOnly = false
					}
					if ui.Button(state.messages.Themes.Preview).Outline().Clicked() {
						e.previewOnly = true
					}
				})
			}
			ui.Row().Grow(1).Basis(0).Gap(20).Children(func() {
				if !e.expanded && (!narrow || !e.previewOnly) {
					ui.Scroll().Grow(1).Basis(0).Scrollbars().Children(func() {
						ui.Column().FillWidth().Gap(14).PadRight(10).Children(func() { state.declareThemeEditorForm() })
					})
				}
				if e.expanded || !narrow || e.previewOnly {
					ui.Scroll().Grow(1).Basis(0).Scrollbars().Children(func() { state.declareThemePreview() })
				}
			})
		})
	})
	dialog.Footer(func() {
		actions := []components.ButtonAction{{ID: hitThemeClose, Label: state.messages.Cancel, Variant: components.ButtonSecondary}}
		if !e.deleting {
			actions = append(actions, components.ButtonAction{ID: hitThemeSave, Label: state.messages.Themes.Save, Variant: components.ButtonOutline})
		}
		label := state.messages.Themes.SaveApply
		variant := components.ButtonDefault
		if e.deleting {
			label = state.messages.Themes.Delete
			variant = components.ButtonDestructive
		}
		actions = append(actions, components.ButtonAction{ID: hitThemeApply, Label: label, Variant: variant})
		state.dialogActionFooter(actions...)
	})
}

func (state *State) declareThemeEditorForm() {
	e := &state.themeEditor
	label := state.messages.Themes.ThemeName
	ui.Text(label).Color(state.pal.text).FontSize(13)
	ui.TextField(&e.name, label, label, ui.WithID(hitThemeName)).FillWidth()
	if e.draft.id == "" {
		ui.Row().Gap(8).Children(func() {
			for _, look := range []appearance{appearanceDark, appearanceLight} {
				label := state.messages.Themes.DarkTemplate
				if look == appearanceLight {
					label = state.messages.Themes.LightTemplate
				}
				if ui.Button(label).Outline().Clicked() {
					e.useTemplate(look)
				}
			}
		})
	}
	state.declareThemeColors()
	ui.Row().Gap(8).Children(func() {
		reset := state.messages.Themes.ResetChanges
		ui.Button(reset).Outline().Hit(hitThemeReset, reset)
		preview := state.messages.Themes.ExpandPreview
		ui.Button(preview).Outline().Hit(hitThemePreview, preview)
	})
	if e.error != "" {
		ui.Paragraph(e.error, 3).FontSize(12).Color(state.pal.danger).LineHeight(18)
	}
}

var themeMaximizeIcon = gfx.Icon{ViewBox: 24, Stroke: 1.5, Commands: []gfx.PathCommand{
	gfx.MoveTo(5, 5), gfx.LineTo(19, 5), gfx.LineTo(19, 19), gfx.LineTo(5, 19), gfx.LineTo(5, 5),
}}
var themeRestoreIcon = gfx.Icon{ViewBox: 24, Stroke: 1.5, Commands: []gfx.PathCommand{
	gfx.MoveTo(8, 5), gfx.LineTo(19, 5), gfx.LineTo(19, 16),
	gfx.MoveTo(5, 8), gfx.LineTo(16, 8), gfx.LineTo(16, 19), gfx.LineTo(5, 19), gfx.LineTo(5, 8),
}}
