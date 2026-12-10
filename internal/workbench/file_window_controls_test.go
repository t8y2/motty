//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
)

// The window buttons Viva draws at the trailing end of a content window's
// titlebar must follow the look the application is showing, not the one it had
// when the window was opened: a file window that stayed open across an
// appearance switch kept the glyph color of the old look and vanished against
// the new titlebar (issue #2466).
func TestFileWindowControlsFollowTheAppearance(t *testing.T) {
	d := documentFixture(t)
	owner := d.owner
	manager := &owner.fileWindows
	manager.documents = map[string]*fileDocument{d.cacheKey: d}
	manager.order = []string{d.cacheKey}
	manager.active = d.cacheKey

	owner.chooseAppearanceMode(appearancePinnedDark)
	configs := map[string]app.Config{
		"shared file window": manager.config(),
		"document window":    d.config(),
		"comparison window":  d.comparisonConfig(),
	}
	dark := owner.pal.text
	owner.chooseAppearanceMode(appearancePinnedLight)
	if owner.pal.text == dark {
		t.Fatal("the light and dark palettes paint text in the same color")
	}
	for name, config := range configs {
		if config.WindowControls == nil {
			t.Fatalf("%s: no window controls style, so the buttons keep the look the window was opened with", name)
		}
		style := config.WindowControls()
		if style.Foreground != owner.pal.text {
			t.Fatalf("%s after switching to light: window controls foreground = %v, want the palette's text %v", name, style.Foreground, owner.pal.text)
		}
		if style.CloseName != owner.messages.LabelWindowClose {
			t.Fatalf("%s: close button name = %q, want %q", name, style.CloseName, owner.messages.LabelWindowClose)
		}
	}
}

// The transfer window has the same titlebar and the same buttons, so it follows
// the look the same way.
func TestSFTPWindowControlsFollowTheAppearance(t *testing.T) {
	state, w, _, _, _ := dualSFTPFixture(t, 1)
	config := w.config()
	if config.WindowControls == nil {
		t.Fatal("transfer window: no window controls style, so the buttons keep the look the window was opened with")
	}
	state.chooseAppearanceMode(appearancePinnedLight)
	if style := config.WindowControls(); style.Foreground != state.pal.text {
		t.Fatalf("transfer window after switching to light: window controls foreground = %v, want the palette's text %v", style.Foreground, state.pal.text)
	}
}
