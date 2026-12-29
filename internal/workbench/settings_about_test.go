package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/update"
)

// Version strings are interface text, not terminal output: choosing an
// interface font must reach the About page's build facts and the changelog's
// version chips instead of leaving them in the fixed-pitch face.
func TestVersionTextUsesTheInterfaceFont(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	facts := aboutFacts()
	values := []string{facts.versionText, facts.platform, facts.runtime, facts.buildText(state.messages.About)}

	state.selectSettingsCategory(settingsAbout)
	canvas := new(gfx.Canvas)
	state.Paint(canvas, gfx.Size{Width: 1400, Height: 4000})
	for _, value := range values {
		found := false
		for _, text := range canvas.Texts() {
			if text.Value != value {
				continue
			}
			found = true
			if text.Style.Mono {
				t.Errorf("About value %q is drawn in the monospace face", value)
			}
		}
		if !found {
			t.Errorf("About page does not show %q", value)
		}
	}

	state.selectSettingsCategory(settingsUpdates)
	canvas = new(gfx.Canvas)
	state.Paint(canvas, gfx.Size{Width: 1400, Height: 12000})
	version := "v" + update.Current
	found := false
	for _, text := range canvas.Texts() {
		if text.Value != version {
			continue
		}
		found = true
		if text.Style.Mono {
			t.Errorf("changelog version chip %q is drawn in the monospace face", version)
		}
	}
	if !found {
		t.Errorf("changelog does not show %q", version)
	}
}
