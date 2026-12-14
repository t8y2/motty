//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestRetainedSettingsSearchKeepsEditorKeysAndClearAction(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Width: 1200, Height: 840, Tree: Tree(), Paint: state.Paint,
		OnResize: state.Resize, OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, Invalidator: &invalidator,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	repaint := func() {
		t.Helper()
		invalidator.Invalidate()
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		repaint()
	}
	input := state.windowPage().TextInput(app.TextInputContext{ID: hitSettingsSearch})
	if input == nil || input.Editor != &state.settings.search {
		t.Fatal("the retained settings search lost its platform editor")
	}
	state.settings.search.Insert("font")
	repaint()
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatal("the programmatically edited retained query did not update the results")
	}
	clear := gfx.Rect{}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == state.messages.SearchClear && hit.Role == gfx.RoleButton {
			clear = hit.Bounds
		}
	}
	if clear.Width <= 0 {
		t.Fatal("the changed query did not publish its clear action")
	}
	if err := driver.Click(clear.X+clear.Width/2, clear.Y+clear.Height/2); err != nil {
		t.Fatal(err)
	}
	repaint()
	if state.settingsSearching() || state.settings.search.RuneCount() != 0 {
		t.Fatal("the retained field's clear action did not return to categories")
	}
	hit := hitOf(t, driver, hitSettingsSearch)
	if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type("font"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyDown, 0); err != nil {
		t.Fatal(err)
	}
	if state.settings.selected != 0 || !state.settingsSearching() {
		t.Fatal("the retained field's Down key did not reach search results")
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.settings.search.RuneCount() != 0 || state.settingsSearching() {
		t.Fatal("Escape did not clear the retained search")
	}
}
