//go:build windows || darwin || linux

package workbench

import (
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

// dialogRowHits returns the list rows a dialog paints, in order.
func dialogRowHits(hits []gfx.Hit) []gfx.Hit {
	var rows []gfx.Hit
	for _, hit := range hits {
		if hit.Role == gfx.RoleOption && !hit.Block {
			rows = append(rows, hit)
		}
	}
	return rows
}

// switchHit returns the switch named label among the hits a paint made.
func switchHit(hits []gfx.Hit, label string) (gfx.Hit, bool) {
	for _, hit := range hits {
		if hit.Role == gfx.RoleSwitch && hit.Label == label && !hit.Block {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// The Sidebar dialog is the toolbar editor's dialog with the pages in it: the
// same surface, the same card rows in a page List, the same switch column. A
// change that makes one drift from the other breaks this.
func TestSidebarSettingsDialogMatchesTheToolbarDialog(t *testing.T) {
	size := gfx.Size{Width: 1200, Height: 900}
	paint := func(state *State) []gfx.Hit {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return canvas.Hits()
	}
	sidebar := newTestState(t, testOptions(t))
	sidebar.setLanguage(i18n.Chinese)
	sidebar.activeSection, sidebar.settingsCategory = sectionSettings, settingsLayout
	sidebar.Click(hitSidebarSettingsOpen)
	if sidebar.modal != modalSidebarSettings {
		t.Fatal("the Sidebar row did not open its dialog")
	}
	sidebarHits := paint(sidebar)
	sidebarRows := dialogRowHits(sidebarHits)
	if len(sidebarRows) != len(sidebar.sidebarEditor.pages) {
		t.Fatalf("sidebar dialog painted %d rows, want one per page (%d)", len(sidebarRows), len(sidebar.sidebarEditor.pages))
	}

	toolbar := newTestState(t, testOptions(t))
	toolbar.setLanguage(i18n.Chinese)
	toolbar.activeSection, toolbar.settingsCategory = sectionSettings, settingsLayout
	toolbar.openToolbarSettings(toolbarWindow)
	toolbarHits := paint(toolbar)
	toolbarRows := dialogRowHits(toolbarHits)
	if len(toolbarRows) == 0 {
		t.Fatal("toolbar dialog painted no rows")
	}

	// The rows share the toolbar editor's column, card height and pitch.
	got, want := sidebarRows[0].Bounds, toolbarRows[0].Bounds
	if got.X != want.X || got.Width != want.Width {
		t.Fatalf("sidebar row %v does not sit in the toolbar row's column %v", got, want)
	}
	if got.Height != toolbarEntryHeight || want.Height != toolbarEntryHeight {
		t.Fatalf("row heights are %g and %g, want the toolbar's %g", got.Height, want.Height, toolbarEntryHeight)
	}
	if len(sidebarRows) > 1 {
		sidebarPitch := sidebarRows[1].Bounds.Y - sidebarRows[0].Bounds.Y
		toolbarPitch := toolbarRows[1].Bounds.Y - toolbarRows[0].Bounds.Y
		if sidebarPitch != toolbarPitch {
			t.Fatalf("sidebar row pitch %g is not the toolbar's %g", sidebarPitch, toolbarPitch)
		}
	}

	// Each row starts with the toolbar's 28px drag handle.
	sidebarHandle, ok := hitByIDSnapshot(sidebarHits, hitSidebarHandles.At(0))
	if !ok || sidebarHandle.Bounds.Width != 28 {
		t.Fatalf("the sidebar row has no 28px drag handle: %v %v", sidebarHandle.Bounds, ok)
	}
	toolbarHandle, ok := hitByIDSnapshot(toolbarHits, hitToolbarHandles.At(0))
	if !ok {
		t.Fatal("the toolbar dialog painted no drag handle")
	}
	if sidebarHandle.Bounds.X != toolbarHandle.Bounds.X ||
		sidebarHandle.Bounds.Y-sidebarRows[0].Bounds.Y != toolbarHandle.Bounds.Y-toolbarRows[0].Bounds.Y {
		t.Fatalf("sidebar handle %v does not sit where the toolbar handle %v does", sidebarHandle.Bounds, toolbarHandle.Bounds)
	}

	// Its switches sit in the toolbar entries' switches' column and line.
	sidebarSwitch, ok := switchHit(sidebarHits, sidebar.navPageLabel(sidebar.sidebarEditor.pages[0].page))
	if !ok {
		t.Fatal("the sidebar dialog painted no switch for its first page")
	}
	spec, ok := toolbarSpecFor(toolbarWindow, toolbar.toolbars.entries(toolbarWindow)[0].Key)
	if !ok {
		t.Fatal("the toolbar's first entry has no spec")
	}
	toolbarSwitch, ok := switchHit(toolbarHits, toolbar.toolbarLabel(spec.id))
	if !ok {
		t.Fatal("the toolbar dialog painted no switch for its first entry")
	}
	if sidebarSwitch.Bounds.X != toolbarSwitch.Bounds.X || sidebarSwitch.Bounds.Width != toolbarSwitch.Bounds.Width {
		t.Fatalf("sidebar switch %v is not in the toolbar switch's column %v", sidebarSwitch.Bounds, toolbarSwitch.Bounds)
	}
	sidebarSwitchOffset := sidebarSwitch.Bounds.Y - sidebarRows[0].Bounds.Y
	toolbarSwitchOffset := toolbarSwitch.Bounds.Y - toolbarRows[0].Bounds.Y
	if delta := sidebarSwitchOffset - toolbarSwitchOffset; delta < -0.5 || delta > 0.5 {
		t.Fatalf("switches have different offsets within their rows: %v and %v", sidebarSwitchOffset, toolbarSwitchOffset)
	}

	// Both surfaces are 560 wide, so the close buttons keep the same right edge,
	// and both lists place their first row the same way. The corner's close is
	// the 32px one: the footer's Close wears the same target.
	closeHit := func(hits []gfx.Hit, id gfx.ID) (gfx.Hit, bool) {
		for _, hit := range hits {
			if hit.ID == id && !hit.Block && hit.Bounds.Width == 32 {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	sidebarClose, ok := closeHit(sidebarHits, hitSidebarSettingsClose)
	if !ok {
		t.Fatal("the sidebar dialog painted no close button")
	}
	toolbarClose, ok := closeHit(toolbarHits, hitToolbarSettingsClose)
	if !ok {
		t.Fatal("the toolbar dialog painted no close button")
	}
	if sidebarClose.Bounds.X+sidebarClose.Bounds.Width != toolbarClose.Bounds.X+toolbarClose.Bounds.Width {
		t.Fatalf("sidebar dialog is not the toolbar dialog's width: %v and %v", sidebarClose.Bounds, toolbarClose.Bounds)
	}
	sidebarRowOffset := sidebarRows[0].Bounds.Y - sidebar.sidebarEditor.list.Rect().Y
	toolbarRowOffset := toolbarRows[0].Bounds.Y - toolbar.toolbarEditor.list.Rect().Y
	if delta := sidebarRowOffset - toolbarRowOffset; delta < -0.5 || delta > 0.5 {
		t.Fatalf("first rows have different offsets within their lists: %v and %v", sidebarRowOffset, toolbarRowOffset)
	}
}

// The pages are a page List: the wheel over the body scrolls it to the last
// page, and the list reports its end.
func TestSidebarSettingsListScrollsToTheLastPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.activeSection, state.settingsCategory = sectionSettings, settingsLayout
	state.Click(hitSidebarSettingsOpen)
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	view, err := headless.Open(state.WindowConfig(app.Config{Width: 640, Height: 480, Tree: Tree(), Invalidator: &invalidator, OnWake: state.Wake, Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize}), nil, headless.Options{Scale: 1.25})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	view.Driver().Advance(250 * time.Millisecond)
	box := state.sidebarEditor.list.Rect()
	if err := view.Scroll(gfx.ScrollEvent{X: box.X + box.Width/2, Y: box.Y + box.Height/2, DeltaY: 2000}); err != nil {
		t.Fatal(err)
	}
	view.Driver().Advance(250 * time.Millisecond)
	last := state.sidebarEditor.pages[len(state.sidebarEditor.pages)-1]
	hit, ok := switchHit(view.Snapshot().Hits, state.navPageLabel(last.page))
	if !ok {
		t.Fatalf("the last page %q was not painted at the end", state.navPageLabel(last.page))
	}
	list := state.sidebarEditor.list.Rect()
	if hit.Bounds.Y < list.Y-1 || hit.Bounds.Y+hit.Bounds.Height > list.Y+list.Height+1 {
		t.Fatalf("last switch %v is not inside list %v after scrolling to the end", hit.Bounds, list)
	}
	if !state.sidebarEditor.rows.AtEnd() {
		t.Fatal("the list did not report its end after scrolling to the bottom")
	}
}

// The pages are reordered like the toolbar's tools: a move lands in the
// sidebar's own rows, is what the file saves, and a move back to the table's
// order writes nothing.
func TestSidebarSettingsReorderMovesThePages(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.activeSection, state.settingsCategory = sectionSettings, settingsLayout
	state.Click(hitSidebarSettingsOpen)
	pages := state.sidebarEditor.pages
	if len(pages) != len(sidebarPages) {
		t.Fatalf("the dialog offers %d pages, want all %d, Hosts included", len(pages), len(sidebarPages))
	}
	last := len(pages) - 1
	state.moveSidebarPage(last, 1)
	rows := state.navPages()
	if rows[1].page != navPageNotes {
		t.Fatalf("the moved row is %v, want notes", rows[1].page)
	}
	if got := state.sidebarEditor.pages[1].page; got != navPageNotes {
		t.Fatalf("the open dialog still lists %v at the new place", got)
	}
	keys := state.navOrderKeys()
	if len(keys) != len(sidebarPages) || keys[1] != navPageNotes.key() {
		t.Fatalf("saved order %v does not name the moved row second", keys)
	}

	restored := newTestState(t, testOptions(t))
	restored.setNavOrder(keys)
	if !slices.Equal(restored.navOrderKeys(), keys) {
		t.Fatalf("restored order %v, want %v", restored.navOrderKeys(), keys)
	}

	state.moveSidebarPage(1, last+1)
	if state.navRows != nil || state.navOrderKeys() != nil {
		t.Fatal("moving the rows back to the table's order did not clear the saved order")
	}
}

// An order from another build is cleaned: unknown keys and repeats are
// dropped, and a page the file does not name still shows, after the named
// ones, in the table's order.
func TestSidebarOrderCleansASavedOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setNavOrder([]string{"notes", "notes", "from-a-newer-build", "hosts", "snippets"})
	var got []navPage
	for _, item := range state.navPages() {
		got = append(got, item.page)
	}
	want := []navPage{navPageNotes, navPageHosts, navPageSnippets, navPageWorkspaces, navPageMonitor, navPageSessionLogs, navPageKeychain, navPageProxies, navPageForwards, navPageKnownHosts}
	if !slices.Equal(got, want) {
		t.Fatalf("cleaned order %v, want %v", got, want)
	}
}

// The sidebar paints the rows in the arranged order.
func TestSidebarPaintFollowsTheArrangedOrder(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Chinese)
	state.setNavOrder([]string{"notes", "hosts", "workspaces", "dashboard", "session-logs", "keychain", "proxies", "forwards", "known-hosts", "snippets"})
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	first, second := gfx.Hit{}, gfx.Hit{}
	for _, hit := range canvas.Hits() {
		if hit.Role != gfx.RoleMenuItem || hit.Block {
			continue
		}
		if hit.ID == hitNotes {
			first = hit
		}
		if hit.ID == hitHosts {
			second = hit
		}
	}
	if first.ID.IsZero() || second.ID.IsZero() {
		t.Fatal("the sidebar painted no rows for notes and hosts")
	}
	if first.Bounds.Y >= second.Bounds.Y {
		t.Fatalf("notes row %v is not above hosts row %v", first.Bounds, second.Bounds)
	}
}

// Escape closes the dialog, as it does the toolbar editor.
func TestSidebarSettingsClosesOnEscape(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.activeSection, state.settingsCategory = sectionSettings, settingsLayout
	state.Click(hitSidebarSettingsOpen)
	if state.modal != modalSidebarSettings {
		t.Fatal("the Sidebar row did not open its dialog")
	}
	result := state.sidebarSettingsKey(gfx.KeyEvent{Key: gfx.KeyEscape})
	if !result.Handled {
		t.Fatal("Escape was not handled")
	}
	if state.modal != modalNone {
		t.Fatal("Escape did not close the dialog")
	}
}
