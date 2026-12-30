package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestMonitorColorsKeepBuiltInDarkAndLightDefaults(t *testing.T) {
	state := newTestState(t, freshOptions(t))

	state.chooseAppearanceMode(appearancePinnedDark)
	if got := state.monitorColors(); got != monitorDarkColors {
		t.Fatalf("built-in dark monitor colors = %+v, want %+v", got, monitorDarkColors)
	}

	state.chooseAppearanceMode(appearancePinnedLight)
	if got := state.monitorColors(); got != monitorLightColors {
		t.Fatalf("built-in light monitor colors = %+v, want %+v", got, monitorLightColors)
	}
}

func TestMonitorColorsFollowCustomApplicationTheme(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.chooseAppearanceMode(appearanceCustom)

	workspace := gfx.RGB(25, 25, 25)
	surface := gfx.RGB(38, 38, 38)
	border := gfx.RGB(58, 58, 58)
	text := gfx.RGB(235, 235, 235)
	muted := gfx.RGB(160, 160, 160)

	state.setApplicationColor("workspace", workspace)
	state.setApplicationColor("surface", surface)
	state.setApplicationColor("border", border)
	state.setApplicationColor("text", text)
	state.setApplicationColor("muted", muted)

	got := state.monitorColors()
	want := monitorColors{
		background: workspace,
		surface:    surface,
		border:     border,
		text:       text,
		muted:      muted,
		track:      border,
		cpu:        monitorDarkColors.cpu,
		memory:     monitorDarkColors.memory,
		disk:       monitorDarkColors.disk,
		network:    monitorDarkColors.network,
		netRX:      monitorDarkColors.netRX,
		netTX:      monitorDarkColors.netTX,
	}
	if got != want {
		t.Fatalf("custom dark monitor colors = %+v, want %+v", got, want)
	}

	// A custom theme with a light card surface switches metric accents to the
	// darker light-mode inks so values remain legible on the card.
	lightSurface := gfx.RGB(246, 244, 240)
	state.setApplicationColor("surface", lightSurface)
	got = state.monitorColors()
	if got.surface != lightSurface {
		t.Fatalf("custom light surface = %+v, want %+v", got.surface, lightSurface)
	}
	if got.cpu != monitorLightColors.cpu || got.memory != monitorLightColors.memory ||
		got.disk != monitorLightColors.disk || got.network != monitorLightColors.network ||
		got.netRX != monitorLightColors.netRX || got.netTX != monitorLightColors.netTX {
		t.Fatalf("metric colors on light surface = (%v, %v, %v, %v, %v, %v), want light inks",
			got.cpu, got.memory, got.disk, got.network, got.netRX, got.netTX)
	}
}

func TestMonitorColorsFollowTerminalSchemeWhenAppearanceFollowsTerminal(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.chooseAppearanceMode(appearancePinnedDark)
	state.appearanceFollowTerminal = true

	if !state.setTerminalScheme("gruvbox-dark") {
		t.Fatal("failed to select gruvbox-dark terminal scheme")
	}
	got := state.monitorColors()
	if got.background != state.pal.workspace || got.surface != state.pal.surface ||
		got.border != state.pal.line || got.track != state.pal.line {
		t.Fatalf("follow-terminal dark monitor colors = %+v, want palette workspace=%v surface=%v line=%v",
			got, state.pal.workspace, state.pal.surface, state.pal.line)
	}
	if got.cpu != monitorDarkColors.cpu {
		t.Fatalf("follow-terminal dark cpu accent = %v, want %v", got.cpu, monitorDarkColors.cpu)
	}

	if !state.setTerminalScheme("solarized-light") {
		t.Fatal("failed to select solarized-light terminal scheme")
	}
	got = state.monitorColors()
	if got.background != state.pal.workspace || got.surface != state.pal.surface ||
		got.border != state.pal.line || got.track != state.pal.line {
		t.Fatalf("follow-terminal light monitor colors = %+v, want palette workspace=%v surface=%v line=%v",
			got, state.pal.workspace, state.pal.surface, state.pal.line)
	}
	if got.cpu != monitorLightColors.cpu {
		t.Fatalf("follow-terminal light cpu accent = %v, want %v", got.cpu, monitorLightColors.cpu)
	}

	// Switching back to the default scheme restores the built-in monitor palette.
	if !state.setTerminalScheme(defaultSchemeID) {
		t.Fatal("failed to reset terminal scheme to default")
	}
	if got := state.monitorColors(); got != monitorDarkColors {
		t.Fatalf("default scheme monitor colors = %+v, want %+v", got, monitorDarkColors)
	}

	// With appearanceFollowTerminal disabled, changing only the terminal scheme
	// keeps the built-in monitor palette unchanged.
	state.appearanceFollowTerminal = false
	if !state.setTerminalScheme("gruvbox-dark") {
		t.Fatal("failed to select gruvbox-dark terminal scheme")
	}
	if got := state.monitorColors(); got != monitorDarkColors {
		t.Fatalf("built-in dark with non-followed terminal scheme = %+v, want %+v", got, monitorDarkColors)
	}
}
