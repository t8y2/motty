package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

func TestTabStripKeepsVisibleActiveTabInViewWhenLockChangesWidth(t *testing.T) {
	var strip tabStrip
	tabs := []layoutcore.WorkspaceInfo{{ID: 1}, {ID: 2}, {ID: 3}}
	area := gfx.Rect{Width: 300}
	strip.layout(area, 300, tabs, 100, 96, 3)
	offset := strip.layout(area, 354, tabs, 118, 114, 3)
	if float32(2*118+114)-offset > area.Width {
		t.Fatal("adding a lock pushed the active tab's close button offscreen")
	}
	// User scrolling must still be respected on a resize or another lock change.
	strip.offset = 0
	if got := strip.layout(gfx.Rect{Width: 280}, 354, tabs, 118, 114, 3); got != 0 {
		t.Fatal("geometry change undid a deliberate scroll")
	}
}

func manyTabs(t *testing.T, count int) (*State, *gfx.Canvas) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	for range count {
		openEmptyTab(state)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	return state, &canvas
}

func TestNewTabButtonStaysVisibleWhenTabsOverflow(t *testing.T) {
	state, canvas := manyTabs(t, 30)
	plus, ok := hitByID(canvas, hitNewTab)
	if !ok {
		t.Fatal("the new-tab button is not painted")
	}
	search, _ := hitByID(canvas, hitCommandPalette)
	if plus.Bounds.X+plus.Bounds.Width > 1400 || plus.Bounds.X < 0 {
		t.Fatalf("the new-tab button is off the window: %+v", plus.Bounds)
	}
	for _, tab := range state.workspaceTabs {
		hit, ok := hitByID(canvas, hitTabList.At(int(tab.ID)))
		if ok && hit.Bounds.X+hit.Bounds.Width > plus.Bounds.X {
			t.Fatalf("tab %d (%+v) runs under the new-tab button (%+v)", tab.ID, hit.Bounds, plus.Bounds)
		}
	}
	if plus.Bounds.X+plus.Bounds.Width > search.Bounds.X {
		t.Fatalf("the new-tab button %+v overlaps the bar's buttons %+v", plus.Bounds, search.Bounds)
	}
	if state.tabStrip.max <= 0 {
		t.Fatal("thirty tabs must overflow a 1400px window")
	}
}

func TestFewTabsDoNotScrollAndNewTabFollowsTheLastTab(t *testing.T) {
	state, canvas := manyTabs(t, 3)
	if state.tabStrip.max != 0 {
		t.Fatalf("three tabs scroll by %v", state.tabStrip.max)
	}
	last, _ := hitByID(canvas, hitTabList.At(int(state.workspaceTabs[2].ID)))
	plus, ok := hitByID(canvas, hitNewTab)
	if !ok || plus.Bounds.X < last.Bounds.X+last.Bounds.Width {
		t.Fatalf("new tab %+v should sit after the last tab %+v", plus.Bounds, last.Bounds)
	}
}

func TestWheelOverTheTabsScrollsThemAndOnlyThere(t *testing.T) {
	state, _ := manyTabs(t, 30)
	// The newest tab is active, so the strip starts scrolled to the end.
	end := state.tabStrip.offset
	if end <= 0 || end != state.tabStrip.max {
		t.Fatalf("the active (last) tab is not scrolled into view: offset %v max %v", end, state.tabStrip.max)
	}
	over := state.tabStrip.area
	result := state.Scroll(gfx.ScrollEvent{X: over.X + 40, Y: over.Y + 14, DeltaY: -120, Viewport: state.viewport})
	if !result.Handled || !result.Repaint || state.tabStrip.offset != end-120 {
		t.Fatalf("scroll over the tabs: %+v offset %v", result, state.tabStrip.offset)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if state.tabStrip.offset != end-120 {
		t.Fatalf("the next paint undid the scroll: %v", state.tabStrip.offset)
	}
	state.Scroll(gfx.ScrollEvent{X: over.X, Y: over.Y, DeltaX: -100000})
	if state.tabStrip.offset != 0 {
		t.Fatalf("scrolling past the start must stop at 0, got %v", state.tabStrip.offset)
	}
	before := state.tabStrip.offset
	state.Scroll(gfx.ScrollEvent{X: 700, Y: 400, DeltaY: 100, Viewport: state.viewport})
	if state.tabStrip.offset != before {
		t.Fatal("a wheel over the page moved the tabs")
	}
}

func TestTabShowsFullTitleAsHoverHintWhenLabelIsElided(t *testing.T) {
	state := newTestState(t, testOptions(t))
	const longTitle = "production-db-replica-01 · /var/lib/postgresql/16/main/data"
	id, _, err := state.deck.Create(longTitle)
	if err != nil {
		t.Fatal(err)
	}
	state.deck.ActivateWorkspace(id)
	state.activeSessionID = 0
	state.activeSection = sectionTerminal
	state.rebuildTabOptions()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 600, Height: 900})
	hit, ok := hitByID(&canvas, hitTabList.At(int(id)))
	if !ok {
		t.Fatal("the tab is not painted")
	}
	if hit.Hint != longTitle {
		t.Fatalf("hovering the tab should show its full title, got hint %q want %q", hit.Hint, longTitle)
	}
}

// A tab whose session is a host connection shows what the tab cannot fit on
// hover: the dialed connection, then the host's tags and notes. Privacy Mode
// hides that whole block rather than leaking a value the host list masks.
func TestTabHoverShowsConnectionTagsAndNotes(t *testing.T) {
	state := newTestState(t, testOptions(t))
	t.Cleanup(state.Close)
	openHost(state)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("the opened host has no session")
	}
	session.host.Tags = "prod, api"
	session.host.Notes = "Owner: ops\nPrimary"
	session.host.finish()
	id := state.deck.ActiveWorkspace()
	want := sessionHandle(session.ID) + ":" + session.Title + "\n" + session.Address +
		"\n" + state.messages.FieldTags + ": " + session.host.Tags + "\n" + session.host.Notes
	if hit := tabHit(t, state, id); hit.Hint != want {
		t.Fatalf("tab hint = %q, want %q", hit.Hint, want)
	}
	state.hostPrivacy.enabled = true
	if want := sessionHandle(session.ID) + ":" + session.Title; tabHit(t, state, id).Hint != want {
		t.Fatalf("privacy tab hint = %q, want %q", tabHit(t, state, id).Hint, want)
	}
}

func TestActivatingATabScrollsItIntoView(t *testing.T) {
	state, _ := manyTabs(t, 30)
	state.Scroll(gfx.ScrollEvent{X: state.tabStrip.area.X, Y: 10, DeltaX: -100000})
	first := state.workspaceTabs[0].ID
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	state.Click(hitTabList.At(int(first)))
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := hitByID(&canvas, hitTabList.At(int(first)))
	if !ok || hit.Bounds.X < state.tabStrip.area.X || hit.Bounds.X+hit.Bounds.Width > state.tabStrip.area.X+state.tabStrip.area.Width+0.5 {
		t.Fatalf("the activated tab is not fully visible: %+v in %+v (%v)", hit.Bounds, state.tabStrip.area, ok)
	}
}

func TestTabClickRegionReachesTheWindowTopEdge(t *testing.T) {
	state, canvas := manyTabs(t, 3)
	for _, tab := range state.workspaceTabs {
		hit, ok := hitByID(canvas, hitTabList.At(int(tab.ID)))
		if !ok {
			t.Fatalf("tab %d is not painted", tab.ID)
		}
		if hit.Bounds.Y > 0 || hit.Bounds.Y+hit.Bounds.Height < windowBarHeight {
			t.Fatalf("tab %d click region %+v leaves a gap against the top edge or the content below the bar", tab.ID, hit.Bounds)
		}
	}
}

func TestNewTabButtonSitsOnTheTabsCentreLine(t *testing.T) {
	state, canvas := manyTabs(t, 2)
	plus, _ := hitByID(canvas, hitNewTab)
	tab, _ := hitByID(canvas, hitTabList.At(int(state.workspaceTabs[0].ID)))
	if plus.Bounds.Y+plus.Bounds.Height/2 != tab.Bounds.Y+tab.Bounds.Height/2 {
		t.Fatalf("new-tab button %+v is off the tabs' centre line %+v", plus.Bounds, tab.Bounds)
	}
}

// Horizontal tabs are adaptive by default: a longer name takes more room than a
// short one, up to the configured maximum, and never below the minimum a tab
// needs for its chrome. A crowded strip narrows them to the minimum (covered by
// TestLockedTabKeepsItsTitleRoomInACrowdedStrip).
func TestHorizontalTabsSizeToTheirTitles(t *testing.T) {
	short, long, maximum := paintShortAndLongTabs(t, tabWidthAdaptive)
	if short < barTabMin || long < barTabMin {
		t.Fatalf("a tab is narrower than the minimum %v: short %v, long %v", barTabMin, short, long)
	}
	if long > maximum {
		t.Fatalf("a tab is wider than the maximum %v: %v", maximum, long)
	}
	if short >= long {
		t.Fatalf("a short title tab (%v) should be narrower than a long title tab (%v)", short, long)
	}
	if long < maximum*0.99 {
		t.Fatalf("a long title should reach the maximum width %v, got %v", maximum, long)
	}
}

// With the uniform width mode every horizontal tab takes the same width, as in
// Chrome and Windows Terminal: a short name and a long one are equal, both the
// configured maximum while the strip has room, narrowed together when it is not.
func TestUniformHorizontalTabsShareOneWidth(t *testing.T) {
	short, long, maximum := paintShortAndLongTabs(t, tabWidthUniform)
	if short != long {
		t.Fatalf("uniform tabs of different titles must share one width: short %v, long %v", short, long)
	}
	if short != maximum {
		t.Fatalf("with room to spare a uniform tab should take the maximum %v, got %v", maximum, short)
	}
}

// paintShortAndLongTabs lays out one tab named "db" and one with a long name in
// the given width mode, returning both settled widths and the configured maximum.
func paintShortAndLongTabs(t *testing.T, mode horizontalTabWidthMode) (short, long, maximum float32) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	const longTitle = "production-database-replica-eu-west-1-primary"
	shortID, _, err := state.deck.Create("db")
	if err != nil {
		t.Fatal(err)
	}
	longID, _, err := state.deck.Create(longTitle)
	if err != nil {
		t.Fatal(err)
	}
	state.setHorizontalTabWidthMode(mode)
	state.deck.ActivateWorkspace(longID)
	state.activeSessionID = 0
	state.activeSection = sectionTerminal
	state.rebuildTabOptions()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	geometry := state.chrome.geometry
	short = geometry.widthAt(state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(shortID)}))
	long = geometry.widthAt(state.windowTabIndex(windowTab{kind: windowTabWorkspace, id: uint32(longID)}))
	return short, long, state.horizontalTabMaxWidth()
}
