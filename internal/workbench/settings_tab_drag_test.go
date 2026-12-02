package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// paintTabs paints once and returns the tab strip's current geometry.
func paintTabs(t *testing.T, state *State) gfx.Canvas {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	return canvas
}

// dragTab drags a tab from one point to another and lets go.
func dragTab(state *State, target gfx.ID, from, to gfx.Point) {
	press(state, target, from)
	dragTo(state, target, to)
	release(state, target, to)
}

// windowTabOrder names the bar's tabs in display order, for tests.
func windowTabOrder(state *State) []windowTab {
	tabs := make([]windowTab, 0, state.windowTabCount())
	for index := 0; index < state.windowTabCount(); index++ {
		if tab, ok := state.windowTabAt(index); ok {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

// The settings tab follows the pointer along the bar like any other tab, and
// the workspace order is left alone when it passes between them.
func TestDraggingTheSettingsTabMovesItAlongTheBar(t *testing.T) {
	state, tabs := fourTabs(t)
	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	settings := hitCenter(t, &canvas, hitSettingsTab)
	first := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))

	before := state.settingsTabIndex()
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: first.X - state.tabStrip.tabWidth/2, Y: first.Y})
	if state.settingsTabIndex() != 0 {
		t.Fatalf("settings tab stood at %d after the drag, want 0 (was %d)", state.settingsTabIndex(), before)
	}
	if got := tabOrder(state); len(got) != len(tabs) || got[0] != tabs[0] || got[3] != tabs[3] {
		t.Fatalf("the settings drag reordered the workspaces: %v", got)
	}
	if state.activeSection != sectionSettings {
		t.Fatalf("the dragged settings tab left the page: section %d", state.activeSection)
	}

	// Then put it between the second and third workspace tabs.
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	second := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: second.X + state.tabStrip.tabWidth/2, Y: second.Y})
	if got, want := state.settingsTabIndex(), 2; got != want {
		t.Fatalf("settings tab stood at %d, want %d", got, want)
	}
	order := windowTabOrder(state)
	if len(order) != len(tabs)+1 || order[1].id != uint32(tabs[1]) || order[2].kind != windowTabSettings {
		t.Fatalf("order after the second drag: %+v", order)
	}
}

// A workspace tab can move past a settings tab that sits among the workspaces,
// and the settings tab still follows the tab it was put after.
func TestDraggingAWorkspaceTabPastTheSettingsTabKeepsTheAnchor(t *testing.T) {
	state, tabs := fourTabs(t)
	state.Click(hitSettings)
	canvas := paintTabs(t, state)

	// Put settings after the second workspace tab.
	settings := hitCenter(t, &canvas, hitSettingsTab)
	second := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: second.X + state.tabStrip.tabWidth/2, Y: second.Y})
	if got := state.settingsTabIndex(); got != 2 {
		t.Fatalf("settings tab stood at %d, want 2", got)
	}

	// Bring the first workspace tab to the end of the bar.
	canvas = paintTabs(t, state)
	from := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	last := hitCenter(t, &canvas, hitTabList.At(int(tabs[3])))
	dragTab(state, hitTabList.At(int(tabs[0])), from, gfx.Point{X: last.X + state.tabStrip.tabWidth/2, Y: last.Y})

	if got := tabOrder(state); len(got) != len(tabs) || got[0] != tabs[1] || got[3] != tabs[0] {
		t.Fatalf("workspace order %v, want %v", got, []layoutcore.WorkspaceID{tabs[1], tabs[2], tabs[3], tabs[0]})
	}
	order := windowTabOrder(state)
	if len(order) != len(tabs)+1 || order[0].id != uint32(tabs[1]) || order[1].kind != windowTabSettings || order[2].id != uint32(tabs[2]) {
		t.Fatalf("the settings tab did not stay after its anchor: %+v", order)
	}
}

// The arrow keys between tabs walk the bar in the order it shows, with the
// settings tab where it was dragged.
func TestArrowKeyTabOrderFollowsTheSettingsTab(t *testing.T) {
	state, tabs := fourTabs(t)
	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	second := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitSettingsTab, hitCenter(t, &canvas, hitSettingsTab), gfx.Point{X: second.X + state.tabStrip.tabWidth/2, Y: second.Y})

	options := state.windowTabOptionsOrdered()
	if len(options) != len(tabs)+1 {
		t.Fatalf("%d tab options, want %d", len(options), len(tabs)+1)
	}
	if options[1].ID != hitTabList.At(int(tabs[1])) || options[2].ID != hitSettingsTab || options[3].ID != hitTabList.At(int(tabs[2])) {
		t.Fatalf("option order after the settings drag: %+v", options)
	}
}

func TestControlTabLeavesTheSettingsButtonPage(t *testing.T) {
	state, _ := fourTabs(t)
	state.Click(hitWindowSettings)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	if state.activeSection != sectionSettings || !state.settingsTab {
		t.Fatalf("the settings button did not open settings: section %d tab %t", state.activeSection, state.settingsTab)
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyTab, Modifiers: gfx.ModifierControl}); !result.Handled {
		t.Fatalf("Control+Tab was not handled: %+v", result)
	}
	if state.activeSection != sectionTerminal {
		t.Fatalf("Control+Tab stayed on section %d", state.activeSection)
	}
}

// The settings tab can also pass a file-manager tab, which keeps its own order
// among the other file managers.
func TestDraggingTheSettingsTabPastAFileTab(t *testing.T) {
	state, _, file, _, _ := openSFTPTabFixture(t)
	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	if got, want := state.settingsTabIndex(), state.baseTabCount(); got != want {
		t.Fatalf("settings tab stood at %d, want the end %d", got, want)
	}

	fileID := sftpFileTabID(file.session.ID)
	fileHit := hitCenter(t, &canvas, fileID)
	dragTab(state, hitSettingsTab, hitCenter(t, &canvas, hitSettingsTab), gfx.Point{X: fileHit.X - state.tabStrip.tabWidth/2, Y: fileHit.Y})
	order := windowTabOrder(state)
	if len(order) < 2 || order[len(order)-2].kind != windowTabSettings || order[len(order)-1].id != file.session.ID {
		t.Fatalf("settings did not move before the file tab: %+v", order)
	}

	canvas = paintTabs(t, state)
	fileHit = hitCenter(t, &canvas, fileID)
	dragTab(state, hitSettingsTab, hitCenter(t, &canvas, hitSettingsTab), gfx.Point{X: fileHit.X + state.tabStrip.tabWidth/2, Y: fileHit.Y})
	order = windowTabOrder(state)
	if len(order) < 2 || order[len(order)-2].id != file.session.ID || order[len(order)-1].kind != windowTabSettings {
		t.Fatalf("settings did not move after the file tab: %+v", order)
	}
}

// When the settings tab stands first in the bar, dragging either the second
// tab or a later workspace tab ahead of it puts that tab first and moves the
// settings tab behind it (issue 1893).
func TestDraggingAWorkspaceTabBeforeFirstSettingsTab(t *testing.T) {
	state, tabs := fourTabs(t)
	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	settings := hitCenter(t, &canvas, hitSettingsTab)
	first := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: first.X - state.tabStrip.tabWidth/2, Y: first.Y})
	if got := state.settingsTabIndex(); got != 0 {
		t.Fatalf("settings tab stood at %d, want 0", got)
	}

	// Second tab (tabs[0]) dragged before the first tab (settings).
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	second := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	beforeSettings := gfx.Point{X: settings.X - state.tabStrip.tabWidth/2, Y: settings.Y}
	target := hitTabList.At(int(tabs[0]))
	press(state, target, second)
	dragTo(state, target, beforeSettings)
	if state.tabDrag.drop.kind != dropReorder || state.tabDrag.drop.slot != 0 {
		t.Fatalf("dragging the second tab before settings produced drop %+v, want reorder at slot 0", state.tabDrag.drop)
	}
	release(state, target, beforeSettings)

	order := windowTabOrder(state)
	if len(order) != len(tabs)+1 || order[0].kind != windowTabWorkspace || order[0].id != uint32(tabs[0]) || order[1].kind != windowTabSettings {
		t.Fatalf("order after dragging second tab before settings: %+v", order)
	}

	// Put settings back at the front, then drag the third bar tab (tabs[1]) ahead of settings.
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	first = hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: first.X - state.tabStrip.tabWidth/2, Y: first.Y})
	if got := state.settingsTabIndex(); got != 0 {
		t.Fatalf("settings tab stood at %d, want 0", got)
	}

	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	third := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	beforeSettings = gfx.Point{X: settings.X - state.tabStrip.tabWidth/2, Y: settings.Y}
	dragTab(state, hitTabList.At(int(tabs[1])), third, beforeSettings)

	order = windowTabOrder(state)
	if len(order) != len(tabs)+1 ||
		order[0].kind != windowTabWorkspace || order[0].id != uint32(tabs[1]) ||
		order[1].kind != windowTabSettings ||
		order[2].kind != windowTabWorkspace || order[2].id != uint32(tabs[0]) {
		t.Fatalf("order after dragging third tab before settings: %+v", order)
	}

	// Put settings back at the front, then drop tabs[1] between settings and tabs[0]:
	// settings stays first and tabs[1] becomes second.
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	first = hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: first.X - state.tabStrip.tabWidth/2, Y: first.Y})

	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	secondTab := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	thirdTab := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	between := gfx.Point{X: (settings.X + secondTab.X) / 2, Y: settings.Y}
	dragTab(state, hitTabList.At(int(tabs[0])), thirdTab, between)

	order = windowTabOrder(state)
	if len(order) != len(tabs)+1 ||
		order[0].kind != windowTabSettings ||
		order[1].kind != windowTabWorkspace || order[1].id != uint32(tabs[0]) ||
		order[2].kind != windowTabWorkspace || order[2].id != uint32(tabs[1]) {
		t.Fatalf("order after dragging third tab between settings and second tab: %+v", order)
	}
}

func assertWindowTabOrder(t *testing.T, state *State, want ...windowTab) {
	t.Helper()
	got := windowTabOrder(state)
	if len(got) != len(want) {
		t.Fatalf("window tab order = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("window tab order = %+v, want %+v (mismatch at %d)", got, want, i)
		}
	}
}

// Workspace tabs can cross the settings tab in either direction whether the
// settings tab sits in the middle (even when dragging its own anchor), at the
// end, or next to a single workspace tab.
func TestDraggingWorkspaceTabsAcrossSettingsInMiddleEndAndSingleTab(t *testing.T) {
	state, tabs := fourTabs(t)
	state.Click(hitSettings)

	// Start with settings at the end (windowTabNone): drag the last workspace
	// past settings so settings moves in front of it.
	canvas := paintTabs(t, state)
	settings := hitCenter(t, &canvas, hitSettingsTab)
	last := hitCenter(t, &canvas, hitTabList.At(int(tabs[3])))
	dragTab(state, hitTabList.At(int(tabs[3])), last, gfx.Point{X: settings.X + state.tabStrip.tabWidth/2, Y: settings.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[0])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[1])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[2])},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[3])},
	)

	// Drag tabs[3] back ahead of settings.
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	t3 := hitCenter(t, &canvas, hitTabList.At(int(tabs[3])))
	dragTab(state, hitTabList.At(int(tabs[3])), t3, gfx.Point{X: settings.X - state.tabStrip.tabWidth/2, Y: settings.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[0])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[1])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[2])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[3])},
		windowTab{kind: windowTabSettings},
	)

	// Put settings after tabs[1], then drag tabs[1] (its anchor) right past
	// settings; settings stays after tabs[0].
	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	t1 := hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitSettingsTab, settings, gfx.Point{X: t1.X + state.tabStrip.tabWidth/2, Y: t1.Y})

	canvas = paintTabs(t, state)
	settings = hitCenter(t, &canvas, hitSettingsTab)
	t1 = hitCenter(t, &canvas, hitTabList.At(int(tabs[1])))
	dragTab(state, hitTabList.At(int(tabs[1])), t1, gfx.Point{X: settings.X + state.tabStrip.tabWidth/2, Y: settings.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[0])},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[1])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[2])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[3])},
	)

	// Dragging tabs[0] (now the anchor) to the end keeps settings between
	// tabs[1] and tabs[2] rather than pulling settings along to the end.
	canvas = paintTabs(t, state)
	t0 := hitCenter(t, &canvas, hitTabList.At(int(tabs[0])))
	t3 = hitCenter(t, &canvas, hitTabList.At(int(tabs[3])))
	dragTab(state, hitTabList.At(int(tabs[0])), t0, gfx.Point{X: t3.X + state.tabStrip.tabWidth/2, Y: t3.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[1])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[2])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[3])},
		windowTab{kind: windowTabWorkspace, id: uint32(tabs[0])},
	)

	// Even with a single workspace tab, it can trade places with settings in
	// both directions.
	single := newTestState(t, testOptions(t))
	openHost(single)
	only := single.deck.Workspaces(nil)[0].ID
	single.Click(hitSettings)
	canvas = paintTabs(t, single)
	sHit := hitCenter(t, &canvas, hitSettingsTab)
	wHit := hitCenter(t, &canvas, hitTabList.At(int(only)))
	dragTab(single, hitSettingsTab, sHit, gfx.Point{X: wHit.X - single.tabStrip.tabWidth/2, Y: wHit.Y})
	assertWindowTabOrder(t, single, windowTab{kind: windowTabSettings}, windowTab{kind: windowTabWorkspace, id: uint32(only)})

	canvas = paintTabs(t, single)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	wHit = hitCenter(t, &canvas, hitTabList.At(int(only)))
	dragTab(single, hitTabList.At(int(only)), wHit, gfx.Point{X: sHit.X - single.tabStrip.tabWidth/2, Y: sHit.Y})
	assertWindowTabOrder(t, single, windowTab{kind: windowTabWorkspace, id: uint32(only)}, windowTab{kind: windowTabSettings})
}

// With file-manager tabs open, workspace drops stay within the workspace prefix
// (including settings when it precedes the file tabs) and never falsely show a
// drop mark past a file tab.
func TestDraggingWorkspaceTabsWithSettingsAndFileTab(t *testing.T) {
	state, _, file, _, _ := openSFTPTabFixture(t)
	state.activeSection = sectionHosts
	state.selectedHostID = state.hosts[1].ID
	openHost(state)
	tabs := tabOrder(state)
	if len(tabs) != 2 {
		t.Fatalf("%d workspace tabs, want 2", len(tabs))
	}
	w0, w1 := tabs[0], tabs[1]
	fileTab := windowTab{kind: windowTabFile, id: file.session.ID}
	fileID := sftpFileTabID(file.session.ID)

	// Open settings (at the end after F0): dragging w0 past F0/settings clamps
	// before F0 and keeps settings after F0.
	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	w0Hit := hitCenter(t, &canvas, hitTabList.At(int(w0)))
	sHit := hitCenter(t, &canvas, hitSettingsTab)
	press(state, hitTabList.At(int(w0)), w0Hit)
	dragTo(state, hitTabList.At(int(w0)), gfx.Point{X: sHit.X + state.tabStrip.tabWidth/2, Y: sHit.Y})
	if state.tabDrag.drop.kind != dropReorder || state.tabDrag.drop.slot != 2 {
		t.Fatalf("dragging w0 over trailing settings produced drop %+v, want slot 2 before file tab", state.tabDrag.drop)
	}
	release(state, hitTabList.At(int(w0)), gfx.Point{X: sHit.X + state.tabStrip.tabWidth/2, Y: sHit.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(w1)},
		windowTab{kind: windowTabWorkspace, id: uint32(w0)},
		fileTab,
		windowTab{kind: windowTabSettings},
	)

	// Put settings before w1 (at slot 0), then drag w1 before settings.
	canvas = paintTabs(t, state)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	w1Hit := hitCenter(t, &canvas, hitTabList.At(int(w1)))
	dragTab(state, hitSettingsTab, sHit, gfx.Point{X: w1Hit.X - state.tabStrip.tabWidth/2, Y: w1Hit.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(w1)},
		windowTab{kind: windowTabWorkspace, id: uint32(w0)},
		fileTab,
	)

	canvas = paintTabs(t, state)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	w1Hit = hitCenter(t, &canvas, hitTabList.At(int(w1)))
	dragTab(state, hitTabList.At(int(w1)), w1Hit, gfx.Point{X: sHit.X - state.tabStrip.tabWidth/2, Y: sHit.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(w1)},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(w0)},
		fileTab,
	)

	// Dragging w0 (already before F0) onto F0 is a no-op because workspaces
	// cannot move behind file tabs.
	canvas = paintTabs(t, state)
	w0Hit = hitCenter(t, &canvas, hitTabList.At(int(w0)))
	fHit := hitCenter(t, &canvas, fileID)
	press(state, hitTabList.At(int(w0)), w0Hit)
	dragTo(state, hitTabList.At(int(w0)), gfx.Point{X: fHit.X + state.tabStrip.tabWidth/2, Y: fHit.Y})
	if state.tabDrag.drop.kind != dropNone {
		t.Fatalf("dragging last workspace past file tab produced drop %+v, want dropNone", state.tabDrag.drop)
	}
	release(state, hitTabList.At(int(w0)), w0Hit)

	// Move settings right after w0 (just before F0), then drag w0 past settings.
	canvas = paintTabs(t, state)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	w0Hit = hitCenter(t, &canvas, hitTabList.At(int(w0)))
	dragTab(state, hitSettingsTab, sHit, gfx.Point{X: w0Hit.X + state.tabStrip.tabWidth/2, Y: w0Hit.Y})

	canvas = paintTabs(t, state)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	w0Hit = hitCenter(t, &canvas, hitTabList.At(int(w0)))
	dragTab(state, hitTabList.At(int(w0)), w0Hit, gfx.Point{X: sHit.X + state.tabStrip.tabWidth/2, Y: sHit.Y})
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(w1)},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(w0)},
		fileTab,
	)
}

// Undocking a split pane or dropping a tab from another window in front of a
// leading settings tab places the new tab first and moves settings behind it.
func TestUndockingAndCrossWindowDropBeforeFirstSettingsTab(t *testing.T) {
	// Split a workspace, put settings first, and undock a pane to slot 0.
	state, ids := threeTabs(t)
	frame := state.workspacePixelBounds(state.viewport)
	dockTarget := hitTabList.At(int(ids[0]))
	press(state, dockTarget, tabCenter(state, ids[0]))
	dockAt := gfx.Point{X: frame.X + frame.Width*0.1, Y: frame.Y + frame.Height/2}
	dragTo(state, dockTarget, dockAt)
	release(state, dockTarget, dockAt)

	state.Click(hitSettings)
	canvas := paintTabs(t, state)
	sHit := hitCenter(t, &canvas, hitSettingsTab)
	firstHit := hitCenter(t, &canvas, hitTabList.At(int(ids[1])))
	dragTab(state, hitSettingsTab, sHit, gfx.Point{X: firstHit.X - state.tabStrip.tabWidth/2, Y: firstHit.Y})

	canvas = paintTabs(t, state)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	state.activateWorkspace(ids[2])
	state.refreshWorkspaceViews()
	bar := pixelBounds(frame, state.panes[0].Bounds)
	undockFrom := gfx.Point{X: bar.X + bar.Width/2, Y: bar.Y + infoBarHeight/2}
	undockTo := gfx.Point{X: sHit.X - state.tabStrip.tabWidth/2, Y: sHit.Y}
	ground := hitPaneActivateList.At(0)
	press(state, ground, undockFrom)
	dragTo(state, ground, undockTo)
	if state.tabDrag.drop.kind != dropReorder || state.tabDrag.drop.slot != 0 {
		t.Fatalf("undock before settings produced drop %+v, want slot 0", state.tabDrag.drop)
	}
	release(state, ground, undockTo)

	undocked := state.deck.ActiveWorkspace()
	assertWindowTabOrder(t, state,
		windowTab{kind: windowTabWorkspace, id: uint32(undocked)},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(ids[1])},
		windowTab{kind: windowTabWorkspace, id: uint32(ids[2])},
	)

	// Cross-window drag dropped before the first settings tab of the target window.
	pair := newTwoWindows(t)
	liveTab(t, pair.first, pair.firstW, 0)
	liveTab(t, pair.first, pair.firstW, 1)
	liveTab(t, pair.second, pair.secondW, 2)
	existing := tabOrder(pair.second)[0]

	pair.second.Click(hitSettings)
	canvas = paintTabs(t, pair.second)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	wHit := hitCenter(t, &canvas, hitTabList.At(int(existing)))
	dragTab(pair.second, hitSettingsTab, sHit, gfx.Point{X: wHit.X - pair.second.tabStrip.tabWidth/2, Y: wHit.Y})

	canvas = paintTabs(t, pair.second)
	sHit = hitCenter(t, &canvas, hitSettingsTab)
	moving := tabOrder(pair.first)[0]
	screenDrop := gfx.Point{X: 1500 + sHit.X - pair.second.tabStrip.tabWidth/2, Y: sHit.Y}
	dragAcross(pair.first, moving, screenDrop, gfx.Point{})

	secondTabs := tabOrder(pair.second)
	if len(secondTabs) != 2 {
		t.Fatalf("second window has %d workspace tabs, want 2", len(secondTabs))
	}
	assertWindowTabOrder(t, pair.second,
		windowTab{kind: windowTabWorkspace, id: uint32(secondTabs[0])},
		windowTab{kind: windowTabSettings},
		windowTab{kind: windowTabWorkspace, id: uint32(existing)},
	)
}
