package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// verticalTabsWindow opens the workbench window on state, for a test that has
// to drive real key and pointer traversal rather than the handlers alone.
func verticalTabsWindow(t *testing.T, state *State, size gfx.Size) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	return view
}

// steadyAllocs is the fewest allocations per call that several measurements of
// paint saw. AllocsPerRun counts every goroutine's allocations, so background
// work the session started (desktop resources, the completion catalog) and a
// loaded CI runner add their own now and then to a loop that allocates nothing.
// A paint that really allocates does so on every call, in every measurement,
// and still fails.
func steadyAllocs(paint func()) float64 {
	best := testing.AllocsPerRun(50, paint)
	for attempt := 0; attempt < 6 && best != 0; attempt++ {
		best = min(best, testing.AllocsPerRun(50, paint))
	}
	return best
}

func TestVerticalSidebarKeepsSessionColumnWhenNavigationFolds(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setTabOrientation(tabsVertical)
	state.setVerticalTabsWidth(navigationWidth + 40)
	_, id := openNamedTestTab(t, state, "active-host")
	state.Click(hitHome)
	view := verticalTabsWindow(t, state, gfx.Size{Width: 1250, Height: 800})

	hostsTab := dualLabelHit(t, view, "active-host", gfx.RoleTab)
	if hostsTab.Offscreen {
		t.Fatal("the existing session is offscreen on the hosts page")
	}
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHosts); !ok {
		t.Fatal("missing the hosts link in the sidebar")
	}
	clickSnapshotHit(t, view, hostsTab.ID)

	sessionTab := dualLabelHit(t, view, "active-host", gfx.RoleTab)
	if !state.terminalPage() || state.activeSessionID != id || sessionTab.Offscreen {
		t.Fatal("the session did not open with its tab still visible")
	}
	if sessionTab.Bounds.X != hostsTab.Bounds.X || sessionTab.Bounds.Width != hostsTab.Bounds.Width ||
		sessionTab.Bounds.Y >= hostsTab.Bounds.Y {
		t.Fatalf("folding navigation changed the sidebar column: hosts=%+v session=%+v", hostsTab.Bounds, sessionTab.Bounds)
	}
	for _, page := range state.navPages() {
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, page.id); ok {
			t.Errorf("page %q still has a sidebar row", state.navPageLabel(page.page))
		}
	}
	clickSnapshotHit(t, view, hitAppNavigation)
	for _, page := range state.navPages() {
		label := state.navPageLabel(page.page)
		if _, ok := snapshotMenuHit(view, label); !ok {
			t.Errorf("missing folded page %q in the menu", label)
		}
	}
	hosts, ok := snapshotMenuHit(view, state.messages.NavHosts)
	if !ok {
		t.Fatal("missing the hosts page in the menu")
	}
	clickSnapshotHit(t, view, hosts.ID)
	returned := dualLabelHit(t, view, "active-host", gfx.RoleTab)
	if state.activeSection != sectionHosts || returned.ID != hostsTab.ID || returned.Offscreen {
		t.Fatal("returning to the hosts page lost the existing session tab")
	}
}
