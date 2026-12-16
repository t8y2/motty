package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var applicationThemeHits = tree.Feature("application-theme")

var (
	hitApplicationOpacity          = tree.ID(applicationThemeHits, "opacity")
	hitApplicationThemeCode        = tree.ID(applicationThemeHits, "code")
	hitApplicationThemeImport      = tree.ID(applicationThemeHits, "import")
	hitApplicationThemeBrowse      = tree.ID(applicationThemeHits, "browse")
	hitApplicationThemeDirectRetry = tree.ID(applicationThemeHits, "direct-retry")
)

type applicationThemeControls struct {
	mode         appearanceMode
	customMode   customAppearanceMode
	pickers      [len(applicationColors)]ui.ColorPickerState
	values       [len(applicationColors)]gfx.Color
	opacity      ui.SliderState
	advanced     bool
	codeField    ui.Field
	importing    bool
	fetchSerial  uint64
	importStatus string
	importError  string
	proxyFailed  bool
}

func (state *State) settingsCustomAppearanceLabel(mode customAppearanceMode) string {
	switch mode {
	case customModeDark:
		return state.messages.SettingsAppearanceDark
	case customModeLight:
		return state.messages.SettingsAppearanceLight
	}
	return state.messages.SettingsAppearanceSystem
}

func (state *State) paintApplicationThemeSettings(page *settingsPage) {
	if state.appearanceMode != appearanceCustom {
		return
	}
	m := state.messages.Themes
	ctl := &state.applicationThemeUI

	page.group(m.CustomThemeSection, func() {
		ctl.customMode = state.applicationTheme.customMode()
		settingsChoiceRow(page, m.CustomMode, m.CustomModeDescription, &ctl.customMode, settingsCustomAppearanceChoices[:], state.settingsCustomAppearanceLabel,
			func() {
				state.chooseCustomAppearanceMode(ctl.customMode)
				state.save()
			}, nil)

		codeDesc := m.ThemeCodeDescription
		if state.applicationTheme.TemplateID != "" {
			codeDesc = fmt.Sprintf(m.ThemeCodeCurrentFmt, state.applicationTheme.TemplateID)
		}
		controlWidth := min(float32(360), max(page.width-200, 220))
		page.lineWith(m.ThemeCode, codeDesc, controlWidth, func() {
			ui.Row().Gap(8).Items(ui.Center).Grow(1).Children(func() {
				input := ui.TextField(&ctl.codeField, m.ThemeCode, m.ThemeCodePlaceholder, ui.WithID(hitApplicationThemeCode)).
					Grow(1).Shrink(1).Disabled(ctl.importing)
				if input.Submitted() && !ctl.importing {
					code := ctl.codeField.Text()
					ui.After(func() { state.importThemeByCode(code, false) })
				}
				importLabel := m.ThemeCodeImport
				if ctl.importing {
					importLabel = m.ThemeCodeImporting
				}
				if ui.Button(importLabel).Hit(hitApplicationThemeImport, importLabel).Disabled(ctl.importing).Shrink(0).Clicked() {
					code := ctl.codeField.Text()
					ui.After(func() { state.importThemeByCode(code, false) })
				}
				if ui.Button(m.ThemeCodeBrowse).Secondary().Hit(hitApplicationThemeBrowse, m.ThemeCodeBrowse).Shrink(0).Clicked() {
					ui.After(func() { state.openExternal(state.themeGalleryURL()) })
				}
			})
		})

		if ctl.importError != "" || ctl.importStatus != "" {
			page.separator()
			ui.Row().PadSides(10, 18, 12, 18).Gap(10).Items(ui.Center).Children(func() {
				message := ctl.importStatus
				color := state.pal.muted
				if ctl.importError != "" {
					message = ctl.importError
					color = state.pal.danger
				} else if !ctl.importing {
					color = state.pal.success
				}
				ui.Text(message).FontSize(metrics.FontSizeS).Color(color).LineHeight(18).Grow(1)
				if ctl.proxyFailed && !ctl.importing {
					if ui.Button(m.ThemeCodeDirectRetry).Secondary().Hit(hitApplicationThemeDirectRetry, m.ThemeCodeDirectRetry).Shrink(0).Clicked() {
						code := ctl.codeField.Text()
						ui.After(func() { state.importThemeByCode(code, true) })
					}
				}
			})
		}
	})

	colorsTitle := m.InterfaceColorsDark
	if state.resolveCustomAppearance() == appearanceLight {
		colorsTitle = m.InterfaceColorsLight
	}
	page.group(colorsTitle, func() {
		for index := range applicationPrimaryColors {
			state.paintApplicationColor(page, index)
		}
		page.lineWith(m.ThemeActions, "", 260, func() {
			ui.Row().Gap(8).Children(func() {
				advanced := m.AdvancedColors
				if ctl.advanced {
					advanced = m.HideAdvancedColors
				}
				if ui.Button(advanced).Secondary().Shrink(0).Clicked() {
					ctl.advanced = !ctl.advanced
				}
				if ui.Button(m.Reset).Secondary().Shrink(0).Clicked() {
					ui.After(state.resetApplicationColors)
				}
			})
		})
		if ctl.advanced {
			for index := applicationPrimaryColors; index < len(applicationColors); index++ {
				state.paintApplicationColor(page, index)
			}
		}
	})
}

func (state *State) paintApplicationColor(page *settingsPage, index int) {
	token := applicationColors[index]
	label, m := token.label(state.messages.Themes), state.messages
	id := tree.ID(applicationThemeHits, token.key)
	picker, target := &state.applicationThemeUI.pickers[index], &state.applicationThemeUI.values[index]
	if picker.Applied() {
		state.setApplicationColor(token.key, *target)
	}
	if !picker.Open() {
		*target = *token.color(state.pal)
	}
	shown := *target
	if draft, ok := picker.Draft(); ok {
		shown = draft
	}
	hex := applicationColorHex(shown)
	page.lineFor(id, label, "", 132, func() {
		ui.Row().Gap(8).Items(ui.Center).Children(func() {
			ui.Text(hex).Mono().FontSize(metrics.FontSizeS).Color(state.pal.muted).Grow(1)
			ui.ColorPicker(picker, target, label, ui.WithID(id)).
				PanelLabels(components.ColorPickerLabels{
					Color: label, Saturation: m.ColorPickerSV, Hue: m.ColorPickerHue, Hex: m.FieldColorCustom,
					Clear: m.FindSettings.Reset, Cancel: m.Cancel, Apply: m.ColorPickerApply,
				}).Size(34, 34).Shrink(0)
		})
	})
}

func applicationColorHex(color gfx.Color) string {
	return string(components.ColorPickerValue{}.WithColor(color).AppendHex(nil, false))
}
