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
	hitApplicationThemeColors      = tree.ID(applicationThemeHits, "colors")
	hitApplicationThemeReset       = tree.ID(applicationThemeHits, "reset")
)

type applicationThemeControls struct {
	mode         appearanceMode
	customMode   customAppearanceMode
	pickers      [len(applicationColors)]ui.ColorPickerState
	values       [len(applicationColors)]gfx.Color
	opacity      ui.SliderState
	colorsOpen   bool
	colorsLook   appearance
	codeField    ui.Field
	importing    bool
	fetchSerial  uint64
	importStatus string
	importError  string
	proxyFailed  bool
}

var settingsColorsLookChoices = [...]appearance{appearanceDark, appearanceLight}

func (state *State) settingsCustomAppearanceLabel(mode customAppearanceMode) string {
	switch mode {
	case customModeDark:
		return state.messages.SettingsAppearanceDark
	case customModeLight:
		return state.messages.SettingsAppearanceLight
	}
	return state.messages.SettingsAppearanceSystem
}

func (state *State) settingsColorsLookLabel(look appearance) string {
	if look == appearanceLight {
		return state.messages.SettingsAppearanceLight
	}
	return state.messages.SettingsAppearanceDark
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
				if ui.Button(importLabel).Small().Variant(components.ButtonDefault).Hit(hitApplicationThemeImport, importLabel).Disabled(ctl.importing).Shrink(0).Clicked() {
					code := ctl.codeField.Text()
					ui.After(func() { state.importThemeByCode(code, false) })
				}
				if ui.Button(m.ThemeCodeBrowse).Small().Variant(components.ButtonDefault).Hit(hitApplicationThemeBrowse, m.ThemeCodeBrowse).Shrink(0).Clicked() {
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
					if ui.Button(m.ThemeCodeDirectRetry).Small().Variant(components.ButtonDefault).Hit(hitApplicationThemeDirectRetry, m.ThemeCodeDirectRetry).Shrink(0).Clicked() {
						code := ctl.codeField.Text()
						ui.After(func() { state.importThemeByCode(code, true) })
					}
				}
			})
		}

		state.paintApplicationColorsRow(page)
		if ctl.colorsOpen {
			state.paintApplicationColorGrid(page)
		}
	})
}

// paintApplicationColorsRow is the colors' summary: the primary colors in use
// as swatches while folded, and the toggle that unfolds the editor on the
// palette in use.
func (state *State) paintApplicationColorsRow(page *settingsPage) {
	m, pal := state.messages.Themes, state.pal
	ctl := &state.applicationThemeUI
	toggle, glyph := m.ExpandColors, iconChevronDown
	if ctl.colorsOpen {
		toggle, glyph = m.CollapseColors, iconChevronUp
	}
	page.lineWith(m.InterfaceColors, m.InterfaceColorsDescription, 260, func() {
		ui.Row().Gap(4).Items(ui.Center).Children(func() {
			if !ctl.colorsOpen {
				for index := range applicationPrimaryColors {
					ui.Column().Size(16, 16).Shrink(0).Radius(4).Background(*applicationColors[index].color(pal)).Border(1, withAlpha(pal.line, 0.9))
				}
			}
			if ui.Button(toggle).Small().Variant(components.ButtonDefault).Icon(lucideIcons[glyph]).
				Hit(hitApplicationThemeColors, toggle).MarginSides(0, 0, 0, 8).Shrink(0).Clicked() {
				ctl.colorsOpen = !ctl.colorsOpen
				ctl.colorsLook = state.resolveCustomAppearance()
			}
		})
	})
}

// paintApplicationColorGrid is the unfolded editor: a dark and light switch
// for the palette it edits, apart from the mode in use, then every color of
// that palette as compact tiles, two to a line where the card has room, with
// the reset under them.
func (state *State) paintApplicationColorGrid(page *settingsPage) {
	m, pal := state.messages.Themes, state.pal
	ctl := &state.applicationThemeUI
	for index := range applicationColors {
		if ctl.pickers[index].Applied() {
			state.setApplicationColorFor(ctl.colorsLook, applicationColors[index].key, ctl.values[index])
		}
	}
	heading := func(title string) {
		ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(16).MarginSides(2, 2, 0, 2)
	}
	tiles := func(from, to int, colors *palette) {
		for index := from; index < to; index += 2 {
			first, second := index, index+1
			page.pair(func() { state.paintApplicationColor(page, first, colors) }, func() {
				if second < to {
					state.paintApplicationColor(page, second, colors)
				}
			})
		}
	}
	page.tileBox(func() {
		ui.Choice(&ctl.colorsLook, settingsColorsLookChoices[:], state.settingsColorsLookLabel).FillWidth()
		look := ctl.colorsLook
		colors := state.applicationEditPalette(look)
		heading(m.PrimaryColors)
		tiles(0, applicationPrimaryColors, colors)
		heading(m.AdvancedColors)
		tiles(applicationPrimaryColors, len(applicationColors), colors)
		ui.Row().FillWidth().Justify(ui.End).MarginSides(2, 0, 0, 0).Children(func() {
			if ui.Button(m.Reset).Small().Variant(components.ButtonDefault).Hit(hitApplicationThemeReset, m.Reset).Shrink(0).Clicked() {
				ui.After(func() { state.resetApplicationColorsFor(look) })
			}
		})
	})
}

// paintApplicationColor is one color's tile in colors, the palette being
// edited: its picker, name and value. The name and value open the picker too.
func (state *State) paintApplicationColor(page *settingsPage, index int, colors *palette) {
	token := applicationColors[index]
	label, m, pal := token.label(state.messages.Themes), state.messages, state.pal
	id := tree.ID(applicationThemeHits, token.key)
	picker, target := &state.applicationThemeUI.pickers[index], &state.applicationThemeUI.values[index]
	if !picker.Open() {
		*target = *token.color(colors)
	}
	shown := *target
	if draft, ok := picker.Draft(); ok {
		shown = draft
	}
	hex := applicationColorHex(shown)
	ui.Row().FillWidth().Height(48).PadSides(0, 12, 0, 9).Gap(10).Items(ui.Center).Background(pal.surfaceSoft).Radius(radius.item).Children(func() {
		ui.ColorPicker(picker, target, label, ui.WithID(id)).
			PanelLabels(components.ColorPickerLabels{
				Color: label, Saturation: m.ColorPickerSV, Hue: m.ColorPickerHue, Hex: m.FieldColorCustom,
				Clear: m.FindSettings.Reset, Cancel: m.Cancel, Apply: m.ColorPickerApply,
			}).Size(30, 30).Shrink(0)
		words := ui.Column().Grow(1).Shrink(1).Gap(1).Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeM).Color(pal.text).LineHeight(18).Ellipsis()
			ui.Text(hex).Mono().FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15)
		})
		page.labels(id, words, label, false)
	})
}

func applicationColorHex(color gfx.Color) string {
	return string(components.ColorPickerValue{}.WithColor(color).AppendHex(nil, false))
}
