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
