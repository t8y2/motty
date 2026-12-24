package workbench

// applicationSeedPalette is what a variant without colors of its own starts
// from: the terminal scheme chosen for that look, else the built-in palette.
func (state *State) applicationSeedPalette(look appearance) palette {
	if scheme, ok := state.schemeByID(state.terminalSchemes[look]); ok {
		return paletteFromScheme(look.palette(), scheme)
	}
	return *look.palette()
}

// 自定义外观的深/浅变体以对应终端配色为独立快照；已有手动覆盖或模板配置优先，不随终端后续变化。
func (state *State) seedApplicationThemeVariant(look appearance) {
	pal := state.applicationSeedPalette(look)
	variant := state.applicationTheme.ensureVariant(look)
	variant.BaseColors = make(map[string]string, len(applicationColors))
	for _, token := range applicationColors {
		variant.BaseColors[token.key] = applicationColorHex(*token.color(&pal))
	}
	state.applicationThemeUI.opacity.Value = float32(state.applicationOpacity())
}

func (state *State) ensureActiveCustomVariantSeeded() {
	if state.appearanceMode != appearanceCustom {
		return
	}
	look := state.resolveCustomAppearance()
	if !state.applicationTheme.hasVariantColors(look) {
		state.seedApplicationThemeVariant(look)
	}
}
