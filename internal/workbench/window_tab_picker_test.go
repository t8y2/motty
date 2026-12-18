package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestWindowTabPickerFollowsBarOrderAndRevealsSelection(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for i := 1; i <= 12; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
	}
	doc := &fileDocument{owner: state, cacheKey: "notes", name: "notes.txt"}
	state.openDocumentInMainTab(doc)
	state.openSettings()
	if !state.placeSettingsTab(1) || !state.activateTab(0) {
		t.Fatal("could not place settings after the first tab")
	}
	view := verticalTabsWindow(t, state, gfx.Size{Width: 1000, Height: 680})
	if state.tabStrip.max <= 0 || state.tabStrip.offset != 0 {
		t.Fatalf("expected the first tab in an overflowing strip, offset=%v max=%v", state.tabStrip.offset, state.tabStrip.max)
	}
	picker := dualLabelHit(t, view, state.messages.TabStripList, gfx.RoleButton)
	next := dualLabelHit(t, view, state.messages.TabStripScrollRight, gfx.RoleButton)
	add := dualLabelHit(t, view, state.messages.LabelNewTab, gfx.RoleButton)
	if next.Bounds.X+next.Bounds.Width > add.Bounds.X+0.5 || add.Bounds.X+add.Bounds.Width > picker.Bounds.X+0.5 {
		t.Fatal("the picker overlaps the scroll or new-tab button")
	}
	clickSnapshotHit(t, view, picker.ID)
	first := dualLabelHit(t, view, "host-01", gfx.RoleMenuItem)
	settings := dualLabelHit(t, view, state.messages.NavSettings, gfx.RoleMenuItem)
	second := dualLabelHit(t, view, "host-02", gfx.RoleMenuItem)
	target := dualLabelHit(t, view, "host-09", gfx.RoleMenuItem)
	file := dualLabelHit(t, view, doc.name, gfx.RoleMenuItem)
	if !first.Selected || settings.Selected {
		t.Fatal("picker does not identify the active tab")
	}
	if first.Bounds.Y >= settings.Bounds.Y || settings.Bounds.Y >= second.Bounds.Y || target.Bounds.Y >= file.Bounds.Y {
		t.Fatal("picker order does not match the bar")
	}
	clickSnapshotHit(t, view, target.ID)
	if state.activeSessionID != state.sessions[8].ID || state.tabStrip.offset <= 0 {
		t.Fatal("did not activate and reveal the hidden tab")
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	active := dualLabelHit(t, view, "host-09", gfx.RoleTab)
	next = dualLabelHit(t, view, state.messages.TabStripScrollRight, gfx.RoleButton)
	if active.Bounds.X+active.Bounds.Width > next.Bounds.X+0.5 {
		t.Fatal("the scroll arrow covers the selected tab")
	}
	if _, ok := snapshotMenuHit(view, "host-09"); ok {
		t.Fatal("picker stayed open")
	}
	clickSnapshotHit(t, view, picker.ID)
	clickSnapshotHit(t, view, dualLabelHit(t, view, doc.name, gfx.RoleMenuItem).ID)
	if state.activeDocumentTab != doc.tabID || state.activeSection != sectionDocument {
		t.Fatal("did not activate the document tab")
	}
	clickSnapshotHit(t, view, picker.ID)
	clickSnapshotHit(t, view, dualLabelHit(t, view, state.messages.NavSettings, gfx.RoleMenuItem).ID)
	if !state.settingsTabActive() {
		t.Fatal("did not activate the settings tab")
	}
}

func TestWindowTabPickerScrollsWhenTallerThanWindow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for i := 1; i <= 32; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
	}
	state.activateTab(0)
	view := verticalTabsWindow(t, state, gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight})
	picker := dualLabelHit(t, view, state.messages.TabStripList, gfx.RoleButton)
	clickSnapshotHit(t, view, picker.ID)
	first := dualLabelHit(t, view, "host-01", gfx.RoleMenuItem)
	if err := view.Scroll(gfx.ScrollEvent{X: first.Bounds.X + 10, Y: first.Bounds.Y + 10, DeltaY: 1200}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	last := dualLabelHit(t, view, "host-32", gfx.RoleMenuItem)
	clickSnapshotHit(t, view, last.ID)
	if state.activeSessionID != state.sessions[31].ID {
		t.Fatal("the last tab was not reachable")
	}
}

func TestWindowTabPickerClosesWhenTabsFit(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setHorizontalTabWidthMode(tabWidthUniform)
	for i := 0; i < 10; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("server-%d", i))
	}
	view := verticalTabsWindow(t, state, gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight})
	picker := dualLabelHit(t, view, state.messages.TabStripList, gfx.RoleButton)
	clickSnapshotHit(t, view, picker.ID)
	if err := view.Keys("escape"); err != nil {
		t.Fatal(err)
	}
	if state.tabPickerOpen {
		t.Fatal("Escape left the picker open")
	}
	clickSnapshotHit(t, view, picker.ID)
	if err := view.Resize(2000, 720); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, picker.ID); ok {
		t.Fatal("picker shown while all tabs fit")
	}
	if _, ok := snapshotMenuHit(view, "server-0"); ok {
		t.Fatal("picker left open after its button was removed")
	}
}

func TestWindowTabPickerCancelsWhenSessionEnds(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for i := 1; i <= 14; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
	}
	state.activateTab(0)
	original, ended := state.sessions[0].ID, state.sessions[1].ID
	view := verticalTabsWindow(t, state, gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight})
	clickSnapshotHit(t, view, hitWindowBarTabsList)
	bounds := dualLabelHit(t, view, "host-07", gfx.RoleMenuItem).Bounds
	x, y := bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	state.closeEndedSession(ended)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := state.activeSessionID; got != original || state.tabPickerOpen {
		t.Fatalf("picker should have closed without switching from %d to %d", original, got)
	}
}

func TestWindowTabPickerRevealsTabAfterToolbarResize(t *testing.T) {
	state, _, _, _ := liveSession(t)
	prod := state.deck.ActiveWorkspace()
	for i := 1; i <= 14; i++ {
		openNamedTestTab(t, state, fmt.Sprintf("host-%02d", i))
	}
	const index = 8
	if err := state.deck.MoveWorkspace(prod, index); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	state.Click(hitHome)
	view := verticalTabsWindow(t, state, gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight})
	strip := &state.tabStrip
	start, width := tabStripTabPosition(strip.widths, index, strip.pitch, strip.tabWidth)
	initial := strip.area.Width
	if state.activeSection != sectionHosts || state.chrome.bar.tabs[index].label != "Production" {
		t.Fatalf("bad setup: section=%d, tab=%q", state.activeSection, state.chrome.bar.tabs[index].label)
	}
	// Put the right edge of the target five pixels to the left of the arrow.
	strip.scrollBy(start + width + barButtonSize + 5 - initial - strip.offset)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	clickSnapshotHit(t, view, hitWindowBarTabsList)
	clickSnapshotHit(t, view, dualLabelHit(t, view, "Production", gfx.RoleMenuItem).ID)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	active := dualLabelHit(t, view, "Production", gfx.RoleTab)
	next := dualLabelHit(t, view, state.messages.TabStripScrollRight, gfx.RoleButton)
	if !active.Selected || active.Bounds.X+active.Bounds.Width > next.Bounds.X+0.5 {
		t.Fatalf("selected tab covered by %v px", active.Bounds.X+active.Bounds.Width-next.Bounds.X)
	}
}
