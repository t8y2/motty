package workbench

import (
	"maps"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

type customAppearanceMode uint8

const (
	customModeDark customAppearanceMode = iota
	customModeLight
	customModeSystem
)

var settingsCustomAppearanceChoices = [...]customAppearanceMode{
	customModeDark,
	customModeLight,
	customModeSystem,
}

func (m customAppearanceMode) String() string {
	switch m {
	case customModeLight:
		return "light"
	case customModeSystem:
		return "system"
	}
	return "dark"
}

func (m customAppearanceMode) saved() string {
	switch m {
	case customModeLight:
		return "light"
	case customModeSystem:
		return "system"
	}
	return ""
}

func (m customAppearanceMode) next() customAppearanceMode {
	switch m {
	case customModeDark:
		return customModeLight
	case customModeLight:
		return customModeSystem
	}
	return customModeDark
}

func customAppearanceModeFromString(value string) customAppearanceMode {
	switch value {
	case "light":
		return customModeLight
	case "system":
		return customModeSystem
	}
	return customModeDark
}

type applicationThemeVariant struct {
	BaseColors map[string]string `json:"baseColors,omitempty"`
	Colors     map[string]string `json:"colors,omitempty"`
	Opacity    *int              `json:"opacity,omitempty"`
}

func (variant *applicationThemeVariant) clone() *applicationThemeVariant {
	if variant == nil {
		return nil
	}
	if len(variant.BaseColors) == 0 && len(variant.Colors) == 0 && variant.Opacity == nil {
		return nil
	}
	copyVariant := applicationThemeVariant{
		BaseColors: maps.Clone(variant.BaseColors),
		Colors:     maps.Clone(variant.Colors),
	}
	if variant.Opacity != nil {
		opacity := *variant.Opacity
		copyVariant.Opacity = &opacity
	}
	return &copyVariant
}

func (variant *applicationThemeVariant) hasColors() bool {
	return variant != nil && (len(variant.BaseColors) > 0 || len(variant.Colors) > 0)
}

func (variant *applicationThemeVariant) setColor(key string, color gfx.Color) {
	if color.Alpha == 0 {
		delete(variant.Colors, key)
		return
	}
	if variant.Colors == nil {
		variant.Colors = make(map[string]string)
	}
	variant.Colors[key] = applicationColorHex(color)
}

type applicationTheme struct {
	Mode       string                   `json:"mode,omitempty"`
	TemplateID string                   `json:"templateId,omitempty"`
	Dark       *applicationThemeVariant `json:"dark,omitempty"`
	Light      *applicationThemeVariant `json:"light,omitempty"`

	// 仅用于读取旧版单套自定义设置与早期 PR 的旧设置，恢复时迁移并清除。
	BaseColors   map[string]string `json:"baseColors,omitempty"`
	Base         string            `json:"base,omitempty"`
	FollowBase   string            `json:"followBase,omitempty"`
	FollowScheme string            `json:"followScheme,omitempty"`
	Colors       map[string]string `json:"colors,omitempty"`
	Opacity      *int              `json:"opacity,omitempty"`
}

func (theme *applicationTheme) normalize() {
	if theme == nil {
		return
	}
	theme.Mode = customAppearanceModeFromString(theme.Mode).saved()
	hasLegacy := theme.Base != "" || len(theme.BaseColors) > 0 || len(theme.Colors) > 0 || theme.Opacity != nil
	if hasLegacy && theme.Dark == nil && theme.Light == nil {
		look := theme.legacyColorAppearance()
		variant := &applicationThemeVariant{
			BaseColors: maps.Clone(theme.BaseColors),
			Colors:     maps.Clone(theme.Colors),
		}
		if theme.Opacity != nil {
			opacity := *theme.Opacity
			variant.Opacity = &opacity
		}
		if look == appearanceLight {
			theme.Light = variant.clone()
			if theme.Mode == "" {
				theme.Mode = customModeLight.saved()
			}
		} else {
			theme.Dark = variant.clone()
		}
	}
	theme.Base = ""
	theme.BaseColors = nil
	theme.Colors = nil
	theme.Opacity = nil
	if theme.Dark != nil {
		theme.Dark = theme.Dark.clone()
	}
	if theme.Light != nil {
		theme.Light = theme.Light.clone()
	}
}

func (theme applicationTheme) legacyBaseAppearance() appearance {
	if theme.Base == "light" {
		return appearanceLight
	}
	return appearanceDark
}

func (theme applicationTheme) legacyColorAppearance() appearance {
	if color, ok := components.ParseColorHex(theme.Colors["workspace"], false); ok {
		return applicationColorAppearance(rgb8(color))
	}
	if color, ok := components.ParseColorHex(theme.BaseColors["workspace"], false); ok {
		return applicationColorAppearance(rgb8(color))
	}
	return theme.legacyBaseAppearance()
}

func (theme applicationTheme) clone() applicationTheme {
	copyTheme := theme
	copyTheme.Dark = theme.Dark.clone()
	copyTheme.Light = theme.Light.clone()
	copyTheme.Colors = maps.Clone(theme.Colors)
	copyTheme.BaseColors = maps.Clone(theme.BaseColors)
	if theme.Opacity != nil {
		opacity := *theme.Opacity
		copyTheme.Opacity = &opacity
	}
	return copyTheme
}

func (theme applicationTheme) snapshot() *applicationTheme {
	copyTheme := theme.clone()
	if copyTheme.Mode == "" && copyTheme.TemplateID == "" && copyTheme.Dark == nil && copyTheme.Light == nil &&
		copyTheme.Base == "" && copyTheme.FollowBase == "" && copyTheme.FollowScheme == "" &&
		len(copyTheme.Colors) == 0 && len(copyTheme.BaseColors) == 0 && copyTheme.Opacity == nil {
		return nil
	}
	return &copyTheme
}

func (theme applicationTheme) customMode() customAppearanceMode {
	return customAppearanceModeFromString(theme.Mode)
}

func (theme *applicationTheme) setCustomMode(mode customAppearanceMode) {
	theme.Mode = mode.saved()
}

func (theme applicationTheme) variant(look appearance) *applicationThemeVariant {
	if look == appearanceLight {
		return theme.Light
	}
	return theme.Dark
}

func (theme *applicationTheme) ensureVariant(look appearance) *applicationThemeVariant {
	if look == appearanceLight {
		if theme.Light == nil {
			theme.Light = &applicationThemeVariant{}
		}
		return theme.Light
	}
	if theme.Dark == nil {
		theme.Dark = &applicationThemeVariant{}
	}
	return theme.Dark
}

func (theme applicationTheme) hasVariantColors(look appearance) bool {
	return theme.variant(look).hasColors()
}

func applicationColorAppearance(rgb [3]uint8) appearance {
	if luminance(rgb) >= 0.5 {
		return appearanceLight
	}
	return appearanceDark
}

func (theme applicationTheme) colorAppearanceFor(look appearance) appearance {
	if variant := theme.variant(look); variant != nil {
		if color, ok := components.ParseColorHex(variant.Colors["workspace"], false); ok {
			return applicationColorAppearance(rgb8(color))
		}
		if color, ok := components.ParseColorHex(variant.BaseColors["workspace"], false); ok {
			return applicationColorAppearance(rgb8(color))
		}
	}
	return look
}

func (state *State) resolveCustomAppearance() appearance {
	switch state.applicationTheme.customMode() {
	case customModeLight:
		return appearanceLight
	case customModeDark:
		return appearanceDark
	}
	if state.options.SystemAppearance() == app.AppearanceLight {
		return appearanceLight
	}
	return appearanceDark
}

func (state *State) followsSystemAppearance() bool {
	return state.appearanceMode == appearanceFollowSystem ||
		(state.appearanceMode == appearanceCustom && state.applicationTheme.customMode() == customModeSystem)
}

func (state *State) terminalSchemeAppearance() appearance {
	if state.appearanceMode == appearanceCustom {
		return state.resolveCustomAppearance()
	}
	return state.appearance
}

func (state *State) refreshApplicationTheme() {
	state.syncNativeAppearance()
	state.applicationThemeUI.opacity.Value = float32(state.applicationOpacity())
	state.setAppearance(state.resolveAppearance())
	if invalidate := state.options.Invalidate; invalidate != nil {
		invalidate()
	}
}

func (state *State) chooseCustomAppearanceMode(mode customAppearanceMode) {
	state.applicationTheme.setCustomMode(mode)
	state.syncNativeAppearance()
	state.ensureActiveCustomVariantSeeded()
	state.applicationThemeUI.opacity.Value = float32(state.applicationOpacity())
	state.setAppearance(state.resolveAppearance())
	if invalidate := state.options.Invalidate; invalidate != nil {
		invalidate()
	}
}

func (state *State) cycleThemeButton() {
	if state.appearanceMode == appearanceCustom {
		state.chooseCustomAppearanceMode(state.applicationTheme.customMode().next())
		state.save()
		return
	}
	var next appearanceMode
	switch state.appearanceMode {
	case appearancePinnedDark:
		next = appearancePinnedLight
	case appearancePinnedLight:
		next = appearanceFollowSystem
	default:
		next = appearancePinnedDark
	}
	state.chooseAppearanceMode(next)
	state.save()
}

func (state *State) setApplicationColor(key string, color gfx.Color) {
	state.setApplicationColorFor(state.resolveCustomAppearance(), key, color)
}

// setApplicationColorFor sets one color of the look's palette, which need not
// be the one in use. A palette that was never used is seeded first, so the
// edit starts from the colors the editor showed for it.
func (state *State) setApplicationColorFor(look appearance, key string, color gfx.Color) {
	if !state.applicationTheme.hasVariantColors(look) {
		state.seedApplicationThemeVariant(look)
	}
	state.applicationTheme.ensureVariant(look).setColor(key, color)
	state.refreshApplicationTheme()
	state.save()
}

func (state *State) resetApplicationColors() {
	state.resetApplicationColorsFor(state.resolveCustomAppearance())
}

// resetApplicationColorsFor drops the look's own edits, back to its template
// or seed. The opacity slider follows when the look is the one in use.
func (state *State) resetApplicationColorsFor(look appearance) {
	if variant := state.applicationTheme.variant(look); variant != nil {
		variant.Colors = nil
		variant.Opacity = nil
	}
	state.refreshApplicationTheme()
	state.save()
}

// applicationEditPalette is the palette the color editor shows for look: what
// the look paints with, or for a look never used, what it will be seeded with.
func (state *State) applicationEditPalette(look appearance) *palette {
	if !state.applicationTheme.hasVariantColors(look) {
		pal := state.applicationSeedPalette(look)
		return &pal
	}
	return state.applicationTheme.paletteFor(look)
}

func blendApplicationColor(from, to gfx.Color, fraction float32) gfx.Color {
	return gfx.Color{
		Red: from.Red + (to.Red-from.Red)*fraction, Green: from.Green + (to.Green-from.Green)*fraction,
		Blue: from.Blue + (to.Blue-from.Blue)*fraction, Alpha: 1,
	}
}

func applicationRGB(color [3]uint8) gfx.Color {
	return gfx.RGB(color[0], color[1], color[2])
}
