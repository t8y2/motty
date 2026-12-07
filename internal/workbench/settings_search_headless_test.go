//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// TestTheSearchFieldSendsArrowsToTheResults drives the real field key route:
// without the field's own handler a text field spends Up and Down moving its
// caret, and the list under it never sees them.
func TestTheSearchFieldSendsArrowsToTheResults(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	config := app.Config{
		Width: 1200, Height: 840, Tree: Tree(), Paint: state.Paint,
		OnResize: state.Resize, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(context.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}
	view, err := headless.Open(state.WindowConfig(config), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	field := gfx.Rect{}
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitSettingsSearch && !hit.Block && hit.Bounds.Width > 0 {
			field = hit.Bounds
			break
		}
	}
	if field.Width <= 0 {
		t.Fatal("the search box is not on the page")
	}
	must(view.Click(field.X+field.Width/2, field.Y+field.Height/2))
	must(view.Rest())
	must(view.Type("font"))
	must(view.Rest())
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatalf("typing reached %d results", state.settings.count)
	}
	if state.settings.selected != -1 {
		t.Fatalf("a fresh search already chose row %d", state.settings.selected)
	}
	must(view.Keys("Down"))
	must(view.Rest())
	if state.settings.selected != 0 {
		t.Fatalf("Down did not reach the list: selected %d", state.settings.selected)
	}
	if !state.settingsSearching() || state.settings.search.String() != "font" {
		t.Fatalf("Down left the search: query %q", state.settings.search.String())
	}
	must(view.Keys("Enter"))
	must(view.Rest())
	if state.settingsSearching() || state.settings.search.RuneCount() != 0 {
		t.Fatalf("Enter left the search: query %q", state.settings.search.String())
	}
}

// TestSchemeDrawerOpensDuringSettingsSearchPreview ensures that opening the
// full color scheme drawer from a search-previewed Terminal page renders the
// drawer immediately instead of hiding it behind !settingsSearching() while
// schemeBrowserOpen locks scrolling.
func TestSchemeDrawerOpensDuringSettingsSearchPreview(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	config := app.Config{
		Width: 1200, Height: 840, Tree: Tree(), Paint: state.Paint,
		OnResize: state.Resize, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnScroll: state.Scroll,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(context.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}
	view, err := headless.Open(state.WindowConfig(config), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	findHit := func(id gfx.ID) (gfx.Rect, bool) {
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id && !hit.Block && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
				return hit.Bounds, true
			}
		}
		return gfx.Rect{}, false
	}

	field, ok := findHit(hitSettingsSearch)
	if !ok {
		t.Fatal("the search box is not on the page")
	}
	must(view.Click(field.X+field.Width/2, field.Y+field.Height/2))
	must(view.Rest())
	must(view.Type("color"))
	must(view.Rest())
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatalf("typing reached %d results", state.settings.count)
	}

	// Find and click the Color scheme result in the left search list.
	colorIdx := -1
	for i := 0; i < state.settings.count; i++ {
		if state.settings.results[i].category == settingsTerminal && state.settings.results[i].label == state.messages.Tools.SchemeGroup {
			colorIdx = i
			break
		}
	}
	if colorIdx < 0 {
		t.Fatal("color scheme result not found for query \"color\"")
	}
	resultRect, ok := findHit(hitSettingsResultList.At(colorIdx))
	if !ok {
		t.Fatalf("search result %d is not clickable", colorIdx)
	}
	must(view.Click(resultRect.X+resultRect.Width/2, resultRect.Y+resultRect.Height/2))
	must(view.Rest())
	if !state.settingsSearching() || state.settingsCategory != settingsTerminal {
		t.Fatalf("expected Terminal preview while searching, got searching=%t category=%d",
			state.settingsSearching(), state.settingsCategory)
	}

	// Click "All <N> themes" on the previewed Terminal page.
	browseAll, ok := findHit(hitSchemeBrowseAll)
	if !ok {
		t.Fatal("All themes button is not visible on the previewed Terminal page")
	}
	must(view.Click(browseAll.X+browseAll.Width/2, browseAll.Y+browseAll.Height/2))
	must(view.Rest())
	if !state.schemeBrowserOpen {
		t.Fatal("clicking All themes did not open schemeBrowserOpen")
	}
	if _, ok := findHit(hitSchemeSearch); !ok {
		t.Fatal("scheme drawer was not rendered while settings search was active")
	}

	// Pressing Escape dismisses the drawer without clearing the settings search
	// and unlocks scrolling on the settings page.
	must(view.Keys("Escape"))
	must(view.Rest())
	if state.schemeBrowserOpen {
		t.Fatal("Escape did not close the scheme drawer")
	}
	if !state.settingsSearching() {
		t.Fatal("closing the scheme drawer cleared the settings search")
	}
	viewport, ok := findHit(hitSettingsViewport)
	if !ok {
		t.Fatal("settings viewport is not present")
	}
	beforeScroll := state.settingsScroll
	must(view.Scroll(gfx.ScrollEvent{X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2, DeltaY: -120, Precise: true}))
	must(view.Rest())
	if state.settingsScroll == beforeScroll {
		t.Fatalf("settings page scroll remained locked at %v after closing scheme drawer", beforeScroll)
	}
}
