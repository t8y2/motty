package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"

	"motty/internal/ai/store"
)

// wheelDriver is paneDriver with the wheel the main window gives its page: the page
// routes a wheel first and hands what no control takes to the application's handler,
// which paneDriver's config leaves out.
func wheelDriver(t *testing.T, state *State, size gfx.Size) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "wheel", Width: int(size.Width), Height: int(size.Height),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
		OnScroll: state.Scroll,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

// defaultModelHits reads the default-model field and its open list from a driver's
// last paint: where the field is, how many rows the list shows and where the list is.
func defaultModelHits(driver *app.Driver) (field, list gfx.Hit, rows int) {
	for _, hit := range driver.Snapshot().Hits {
		switch {
		case hit.ID == hitAIDefaultModelSelect && !hit.IsLabel && !hit.Backdrop && field.ID.IsZero():
			field = hit
		case hit.Role == gfx.RoleListBox && !hit.IsLabel:
			list = hit
		case hit.Role == gfx.RoleOption && !hit.IsLabel:
			rows++
		}
	}
	return field, list, rows
}

// The list of the default-model field hangs off its field. A wheel outside the open
// list scrolls the page: while any of the field is in view the list moves with it, and
// once the fixed title has hidden the field whole the list closes, as a press outside
// closes it. It used to stay, pinned at the top of the page over the providers, with
// the rest of the window under its dismiss backdrop (issue #3542).
func TestAIDefaultModelListClosesWhenItsFieldIsScrolledOutOfSight(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "p", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	models := []store.Model{{Name: "m1", Enabled: true}, {Name: "m2", Enabled: true}, {Name: "m3", Enabled: true}}
	if err := db.SaveModels("p", models); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("p", "m1"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	size := gfx.Size{Width: 1000, Height: 640}
	driver := wheelDriver(t, state, size)
	clickPaintedHit(t, driver, hitAIDefaultModelSelect)
	field, list, rows := defaultModelHits(driver)
	if rows != len(models) || list.Bounds.Y < field.Bounds.Y+field.Bounds.Height {
		t.Fatalf("the open list shows %d rows at %v: want %d under the field %v", rows, list.Bounds, len(models), field.Bounds)
	}
	viewport := state.settings.declared.scroll.Rect()
	// A trackpad's wheel in the page's room, clear of the list: it moves the page
	// by exactly what it reports.
	wheel := func(dy float32) {
		t.Helper()
		before := state.settingsScroll
		if err := driver.Scroll(gfx.ScrollEvent{X: viewport.X + 20, Y: viewport.Y + viewport.Height - 8, DeltaY: dy, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if state.settingsScroll != before+dy {
			t.Fatalf("the wheel moved the page from %v to %v, want %v: the page has no room to scroll its first row under the title", before, state.settingsScroll, before+dy)
		}
	}

	// Half under the title: the list is still the field's, and moved with it. What
	// the page reports of the field is the part of it that is in view.
	wheel((field.Bounds.Y + field.Bounds.Height) - (viewport.Y + field.Bounds.Height/2))
	moved, list, rows := defaultModelHits(driver)
	if moved.ID.IsZero() || moved.Bounds.Height <= 0 || moved.Bounds.Height >= field.Bounds.Height {
		t.Fatalf("half under the title, the field at %v shows none of its %v: want part of it in view", moved.Bounds, field.Bounds.Height)
	}
	if rows != len(models) || list.Bounds.Y < moved.Bounds.Y+moved.Bounds.Height {
		t.Fatalf("half under the title, the field at %v has %d rows of its list at %v: want all %d under it", moved.Bounds, rows, list.Bounds, len(models))
	}
	// Out of sight: the list closes and lets the page go.
	wheel(moved.Bounds.Height + 1)
	moved, _, rows = defaultModelHits(driver)
	if rows != 0 || (!moved.ID.IsZero() && moved.Bounds.Height > 0) {
		t.Fatalf("scrolled %v past the title's edge, the field is at %v and its list shows %d rows: want the field hidden and the list closed", moved.Bounds.Height+1, moved.Bounds, rows)
	}
	if state.windowPage().Overlay() {
		t.Fatal("the field is out of sight, its list is gone, and the page still holds an overlay")
	}
	// Back at the top, the list stays closed, and nothing was chosen on the way.
	wheel(-state.settingsScroll)
	field, _, rows = defaultModelHits(driver)
	if rows != 0 || field.Bounds.Height <= 0 {
		t.Fatalf("back at the top: %d rows of the list, field %v: want the list closed on the field in view", rows, field.Bounds)
	}
	if provider, selections, err := db.ModelSelections(); err != nil || provider != "p" || selections["p"] != "m1" {
		t.Fatalf("the default model is %q %v (error %v) after the list closed: want p/m1", provider, selections, err)
	}
}
