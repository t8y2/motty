//go:build darwin || windows || linux

package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	layoutcore "motty/internal/workspace"
)

func openTabGroupTestWindow(t *testing.T, state *State, width, height int) *headless.Session {
	t.Helper()
	var nativeInput app.TextInput
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: width, Height: height, Tree: Tree(),
		Paint: state.Paint, OnResize: state.Resize, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			editor := state.EditorFor(context.ID)
			if editor == nil {
				return nil
			}
			nativeInput = app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
			return &nativeInput
		},
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Resize(width, height); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

func addTestWorkspaceTab(t *testing.T, state *State, title string) layoutcore.WorkspaceID {
	t.Helper()
	wsID, _, err := state.deck.Create(title)
	if err != nil {
		t.Fatalf("deck.Create(%q): %v", title, err)
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.setActiveSection(sectionTerminal)
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	return wsID
}

func findTabGroupHit(view *headless.Session, id gfx.ID) (gfx.Hit, bool) {
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

func mustFindHit(t *testing.T, view *headless.Session, id gfx.ID) gfx.Hit {
	t.Helper()
	hit, ok := findTabGroupHit(view, id)
	if !ok {
		t.Fatalf("missing hit %v in snapshot", id)
	}
	return hit
}

func dragPointToPoint(t *testing.T, view *headless.Session, from, to gfx.Point) {
	t.Helper()
	drv := view.Driver()
	if err := drv.Press(from.X, from.Y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	mid := gfx.Point{X: (from.X + to.X) / 2, Y: (from.Y + to.Y) / 2}
	if err := drv.Move(mid.X, mid.Y); err != nil {
		t.Fatal(err)
	}
	if err := drv.Move(to.X, to.Y); err != nil {
		t.Fatal(err)
	}
	if err := drv.Release(to.X, to.Y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

func TestHorizontalTabGroupCreateEditCollapseAndExpand(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	defer state.Close()

	w1 := addTestWorkspaceTab(t, state, "alpha")
	w2 := addTestWorkspaceTab(t, state, "beta")
	w3 := addTestWorkspaceTab(t, state, "gamma")
	state.activateWorkspace(w1)

	view := openTabGroupTestWindow(t, state, 1100, 700)

	// Right-click w1 to confirm the horizontal tab context menu offers "Add Tab to Group".
	w1Before := mustFindHit(t, view, hitTabList.At(int(w1)))
	if err := view.Driver().Press(w1Before.Bounds.X+w1Before.Bounds.Width/2, w1Before.Bounds.Y+w1Before.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !state.tabMenu.open {
		t.Fatal("right-clicking tab w1 did not open tab context menu")
	}
	foundAddToGroup := false
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == state.messages.MenuAddTabToGroup {
			foundAddToGroup = true
			break
		}
	}
	if !foundAddToGroup {
		t.Fatalf("missing %q submenu item in horizontal tab context menu", state.messages.MenuAddTabToGroup)
	}
	if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	// Create a group for w1: editor popover opens automatically.
	state.createTabGroupForWorkspace(w1)
	if err := view.Driver().Paint(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	groups := state.deck.TabGroups(nil)
	if len(groups) != 1 {
		t.Fatalf("expected 1 tab group, got %d", len(groups))
	}
	gid := groups[0].ID
	if !state.tabGroupEditor.open || state.tabGroupEditor.groupID != gid {
		t.Fatalf("expected group editor popover open for group %d", gid)
	}

	// Click the name field, type "Info", pick Pink swatch, and press Enter to close editor.
	nameHit := mustFindHit(t, view, hitTabGroupNameField)
	if err := view.Click(nameHit.Bounds.X+nameHit.Bounds.Width/2, nameHit.Bounds.Y+nameHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("Info"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	swatchHit := mustFindHit(t, view, hitTabGroupColors.At(2))
	if err := view.Click(swatchHit.Bounds.X+swatchHit.Bounds.Width/2, swatchHit.Bounds.Y+swatchHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	group, ok := state.deck.TabGroup(gid)
	if !ok || group.Title != "Info" || group.Color != tabGroupColors[2] {
		t.Fatalf("unexpected group after edit: %+v ok=%v", group, ok)
	}
	if state.tabGroupEditor.open {
		t.Fatal("group editor should close after Escape")
	}

	// Add w2 to the group and verify pill sits to the left of w1 and w2.
	state.addWorkspaceToTabGroup(w2, gid)
	if err := view.Driver().Paint(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	pillHit := mustFindHit(t, view, hitTabGroupList.At(int(gid)))
	w1Hit := mustFindHit(t, view, hitTabList.At(int(w1)))
	w2Hit := mustFindHit(t, view, hitTabList.At(int(w2)))
	if !(pillHit.Bounds.X < w1Hit.Bounds.X && w1Hit.Bounds.X < w2Hit.Bounds.X) {
		t.Fatalf("unexpected horizontal ordering: pill=%.1f w1=%.1f w2=%.1f", pillHit.Bounds.X, w1Hit.Bounds.X, w2Hit.Bounds.X)
	}

	// Click the pill to collapse: w1 & w2 disappear from the bar and active switches to visible w3.
	if err := view.Click(pillHit.Bounds.X+pillHit.Bounds.Width/2, pillHit.Bounds.Y+pillHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	group, _ = state.deck.TabGroup(gid)
	if !group.Collapsed {
		t.Fatal("clicking expanded group pill did not collapse group")
	}
	if _, visible := findTabGroupHit(view, hitTabList.At(int(w1))); visible {
		t.Fatal("collapsed group member w1 should be hidden from horizontal bar")
	}
	if _, visible := findTabGroupHit(view, hitTabList.At(int(w2))); visible {
		t.Fatal("collapsed group member w2 should be hidden from horizontal bar")
	}
	if state.deck.ActiveWorkspace() != w3 {
		t.Fatalf("active workspace after collapsing active group = %d, want %d", state.deck.ActiveWorkspace(), w3)
	}

	// Click the collapsed pill again to expand: w1 and w2 return to the bar.
	pillHit = mustFindHit(t, view, hitTabGroupList.At(int(gid)))
	if err := view.Click(pillHit.Bounds.X+pillHit.Bounds.Width/2, pillHit.Bounds.Y+pillHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	group, _ = state.deck.TabGroup(gid)
	if group.Collapsed {
		t.Fatal("clicking collapsed group pill did not expand group")
	}
	mustFindHit(t, view, hitTabList.At(int(w1)))
	mustFindHit(t, view, hitTabList.At(int(w2)))
}

func TestHorizontalTabGroupDragInOutAndGroupUnitReorder(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	defer state.Close()

	w1 := addTestWorkspaceTab(t, state, "one")
	w2 := addTestWorkspaceTab(t, state, "two")
	w3 := addTestWorkspaceTab(t, state, "three")
	w4 := addTestWorkspaceTab(t, state, "four")

	g1, err := state.deck.CreateTabGroup("Ops", tabGroupColors[0], w1, w2)
	if err != nil {
		t.Fatal(err)
	}
	g2, err := state.deck.CreateTabGroup("DB", tabGroupColors[1], w4)
	if err != nil {
		t.Fatal(err)
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false

	view := openTabGroupTestWindow(t, state, 1100, 700)

	// 1. Drag ungrouped w3 into expanded group g1 between w1 and w2.
	w1Hit := mustFindHit(t, view, hitTabList.At(int(w1)))
	w2Hit := mustFindHit(t, view, hitTabList.At(int(w2)))
	w3Hit := mustFindHit(t, view, hitTabList.At(int(w3)))
	between12 := gfx.Point{X: (w1Hit.Bounds.X + w1Hit.Bounds.Width + w2Hit.Bounds.X) / 2, Y: w1Hit.Bounds.Y + w1Hit.Bounds.Height/2}
	dragPointToPoint(t, view, gfx.Point{X: w3Hit.Bounds.X + w3Hit.Bounds.Width/2, Y: w3Hit.Bounds.Y + w3Hit.Bounds.Height/2}, between12)

	if state.deck.WorkspaceGroup(w3) != g1 {
		t.Fatalf("dragging w3 between g1 members did not add it to g1: group=%d want=%d", state.deck.WorkspaceGroup(w3), g1)
	}
	if err := state.deck.Validate(); err != nil {
		t.Fatalf("Validate after drag into g1: %v", err)
	}

	// 2. Drag w3 out of g1 to the left of g1's pill -> ungroups w3 at index 0.
	g1Pill := mustFindHit(t, view, hitTabGroupList.At(int(g1)))
	w3Hit = mustFindHit(t, view, hitTabList.At(int(w3)))
	beforeG1 := gfx.Point{X: g1Pill.Bounds.X + 2, Y: g1Pill.Bounds.Y + g1Pill.Bounds.Height/2}
	dragPointToPoint(t, view, gfx.Point{X: w3Hit.Bounds.X + w3Hit.Bounds.Width/2, Y: w3Hit.Bounds.Y + w3Hit.Bounds.Height/2}, beforeG1)

	if state.deck.WorkspaceGroup(w3) != 0 {
		t.Fatalf("dragging w3 left of g1 pill did not ungroup it: group=%d", state.deck.WorkspaceGroup(w3))
	}
	if err := state.deck.Validate(); err != nil {
		t.Fatalf("Validate after drag out of g1: %v", err)
	}

	// 3. Collapse g2 and drag ungrouped w3 directly onto g2's collapsed pill -> joins g2.
	state.toggleTabGroupCollapsed(g2)
	if err := view.Driver().Paint(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	g2Pill := mustFindHit(t, view, hitTabGroupList.At(int(g2)))
	w3Hit = mustFindHit(t, view, hitTabList.At(int(w3)))
	dragPointToPoint(t, view,
		gfx.Point{X: w3Hit.Bounds.X + w3Hit.Bounds.Width/2, Y: w3Hit.Bounds.Y + w3Hit.Bounds.Height/2},
		gfx.Point{X: g2Pill.Bounds.X + g2Pill.Bounds.Width/2, Y: g2Pill.Bounds.Y + g2Pill.Bounds.Height/2},
	)
	if state.deck.WorkspaceGroup(w3) != g2 {
		t.Fatalf("dropping w3 on collapsed g2 pill did not join g2: group=%d want=%d", state.deck.WorkspaceGroup(w3), g2)
	}
	if err := state.deck.Validate(); err != nil {
		t.Fatalf("Validate after drag onto collapsed pill: %v", err)
	}

	// 4. Drag g2's pill before g1's pill -> entire g2 unit moves ahead of g1.
	g1Pill = mustFindHit(t, view, hitTabGroupList.At(int(g1)))
	g2Pill = mustFindHit(t, view, hitTabGroupList.At(int(g2)))
	dragPointToPoint(t, view,
		gfx.Point{X: g2Pill.Bounds.X + g2Pill.Bounds.Width/2, Y: g2Pill.Bounds.Y + g2Pill.Bounds.Height/2},
		gfx.Point{X: g1Pill.Bounds.X + 2, Y: g1Pill.Bounds.Y + g1Pill.Bounds.Height/2},
	)
	tabs := state.deck.Workspaces(nil)
	gotOrder := make([]layoutcore.WorkspaceID, len(tabs))
	for i, tab := range tabs {
		gotOrder[i] = tab.ID
	}
	wantOrder := []layoutcore.WorkspaceID{w4, w3, w1, w2}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("order after dragging group pill = %v, want %v", gotOrder, wantOrder)
	}
	if err := state.deck.Validate(); err != nil {
		t.Fatalf("Validate after group drag: %v", err)
	}
}

func TestHorizontalTabGroupUngroupCloseVerticalPreserveAndAutoExpand(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	defer state.Close()

	w1 := addTestWorkspaceTab(t, state, "web-1")
	w2 := addTestWorkspaceTab(t, state, "web-2")
	w3 := addTestWorkspaceTab(t, state, "db-1")

	gid, err := state.deck.CreateTabGroup("Web", tabGroupColors[0], w1, w2)
	if err != nil {
		t.Fatal(err)
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false

	view := openTabGroupTestWindow(t, state, 1100, 700)

	// Right-clicking the group pill opens the editor popover; clicking Ungroup dissolves the group.
	pillHit := mustFindHit(t, view, hitTabGroupList.At(int(gid)))
	if err := view.Driver().Press(pillHit.Bounds.X+pillHit.Bounds.Width/2, pillHit.Bounds.Y+pillHit.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !state.tabGroupEditor.open {
		t.Fatal("right-clicking group pill did not open group editor popover")
	}
	ungroupHit := mustFindHit(t, view, hitTabGroupUngroup)
	if err := view.Click(ungroupHit.Bounds.X+ungroupHit.Bounds.Width/2, ungroupHit.Bounds.Y+ungroupHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(state.deck.TabGroups(nil)) != 0 || len(state.workspaceTabs) != 3 {
		t.Fatalf("ungroup should remove group and keep all 3 tabs: groups=%d tabs=%d", len(state.deck.TabGroups(nil)), len(state.workspaceTabs))
	}

	// Re-group w1 & w2, collapse, switch to vertical tabs and back -> group survives intact.
	gid, _ = state.deck.CreateTabGroup("Web", tabGroupColors[0], w1, w2)
	_ = state.deck.SetTabGroupCollapsed(gid, true)
	state.activateWorkspace(w3)
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])

	state.setTabOrientation(tabsVertical)
	state.setTabOrientation(tabsHorizontal)
	if g, ok := state.deck.TabGroup(gid); !ok || !g.Collapsed || g.Title != "Web" {
		t.Fatalf("switching vertical->horizontal lost group state: %+v ok=%v", g, ok)
	}

	// Activating a workspace inside a collapsed group auto-expands the group.
	state.activateWorkspace(w1)
	if g, ok := state.deck.TabGroup(gid); !ok || g.Collapsed {
		t.Fatalf("activating collapsed group member did not auto-expand group: %+v ok=%v", g, ok)
	}

	// Closing a group with a locked tab triggers batch close confirmation instead of silently dropping it.
	_ = state.deck.SetLocked(w1, true)
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.closeTabGroup(gid)
	if state.modal != modalCloseTabs {
		t.Fatalf("closing group with locked tab did not open confirmation modal: modal=%d", state.modal)
	}
	state.Click(hitTabsCloseConfirm)
	if len(state.deck.TabGroups(nil)) != 0 || len(state.workspaceTabs) != 1 || state.workspaceTabs[0].ID != w3 {
		t.Fatalf("confirming close group did not clean up members: groups=%d tabs=%v", len(state.deck.TabGroups(nil)), state.workspaceTabs)
	}
}

func TestHorizontalTabGroupPersistsAcrossRestart(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := New(options)
	w1 := addTestWorkspaceTab(t, state, "srv-a")
	w2 := addTestWorkspaceTab(t, state, "srv-b")
	w3 := addTestWorkspaceTab(t, state, "srv-c")
	gid, err := state.deck.CreateTabGroup("Prod", tabGroupColors[3], w1, w2)
	if err != nil {
		t.Fatal(err)
	}
	_ = state.deck.SetTabGroupCollapsed(gid, true)
	state.activateWorkspace(w3)
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.save()
	state.Close()

	reloaded := New(options)
	defer reloaded.Close()
	groups := reloaded.deck.TabGroups(nil)
	if len(groups) != 1 || groups[0].Title != "Prod" || groups[0].Color != tabGroupColors[3] || !groups[0].Collapsed {
		t.Fatalf("reloaded tab groups = %+v, want collapsed Prod (%s)", groups, tabGroupColors[3])
	}
	members := reloaded.deck.TabGroupMembers(groups[0].ID, nil)
	if len(members) != 2 {
		t.Fatalf("reloaded group member count = %d, want 2", len(members))
	}
}
