//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

// TextSelectionArea registers Copy and Select All in Viva. Exercise those
// registrations through the product's window routing, including a key whose
// old target disappeared when the user switched settings categories.
func TestAboutSelectionShortcutLifetimeThroughWindowRouting(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.chooseLanguage(i18n.Chinese)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAbout)
	config := state.WindowConfig(app.Config{
		Title: "Motty", Width: 1400, Height: 1200, Tree: Tree(),
		Paint: state.Paint, OnWake: state.Wake, OnResize: state.Resize,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnPointer: state.Pointer,
	})
	driver, err := app.NewDriver(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	chord := func(char rune) {
		t.Helper()
		handled, err := driver.ShortcutChord(ui.Primary, char)
		must(err)
		if !handled {
			t.Fatalf("the selected About text did not handle Primary+%c", char)
		}
	}
	clickCategory := func(category settingsCategory) {
		t.Helper()
		hit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitSettingsCategoryList.At(int(category)))
		if !ok {
			t.Fatalf("settings category %d is not published", category)
		}
		must(driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2))
	}
	selectAndCopy := func() gfx.ID {
		t.Helper()
		facts := aboutFacts()
		var platform gfx.Text
		for _, text := range driver.Snapshot().Texts {
			if text.Value == facts.platform {
				platform = text
				break
			}
		}
		if platform.Bounds.Width <= 0 {
			t.Fatal("the About platform text is not published")
		}
		must(driver.Click(platform.Bounds.X+2, platform.Bounds.Y+platform.Bounds.Height/2))
		chord('a')
		selected := state.settings.aboutSelection.Text()
		if !strings.Contains(selected, facts.platform) || !strings.Contains(selected, facts.runtime) {
			t.Fatalf("Select All lost the About facts: %q", selected)
		}
		driver.SetClipboard("")
		chord('c')
		if got := driver.Clipboard(); got != selected {
			t.Fatalf("Copy = %q, want the selected facts %q", got, selected)
		}
		return driver.Snapshot().Focused
	}

	oldTarget := selectAndCopy()
	if oldTarget.IsZero() {
		t.Fatal("selecting the About text did not give its region the keyboard")
	}
	clickCategory(settingsGeneral)
	driver.SetClipboard("unrelated clipboard")
	stale := config.OnShortcut(gfx.KeyEvent{Target: oldTarget, Modifiers: ui.Primary, Text: "a"})
	if stale.Handled {
		t.Fatal("the unmounted About region still handled its shortcut")
	}
	if got := driver.Clipboard(); got != "unrelated clipboard" {
		t.Fatalf("an unmounted selection changed the clipboard: %q", got)
	}
	clickCategory(settingsAbout)
	selectAndCopy()
}
