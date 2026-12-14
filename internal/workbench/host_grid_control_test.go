//go:build darwin || windows || linux

package workbench

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// gridPageWindow opens the host grid through the workbench page, as a window
// does, so clicks, focus, menus and the grid's page drag are routed by the page.
func gridPageWindow(t *testing.T, state *State, size gfx.Size) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Hosts", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	return view
}

// Hover the card before asking a native snapshot for its initially hidden checkbox.
func revealHostGridCheckbox(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	if id.Scope() != hitHostCheckList {
		return
	}
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, id); ok {
		return
	}
	if card, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostList.At(item(id))); ok {
		b := card.Bounds
		if err := view.Driver().Move(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
}

// A card takes the pointer through the page: a click selects and focuses it, its
// checkbox toggles the checked set, and a secondary press opens the host menu.
func TestHostGridCardTakesPointerSelectionCheckboxAndMenu(t *testing.T) {
	state := manyHostsState(t, 3)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	view := gridPageWindow(t, state, size)
	host := state.hosts[0]
	center := func(id gfx.ID) (float32, float32) {
		t.Helper()
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("%s is not painted", tree.Text(id))
		}
		return hit.Bounds.X + hit.Bounds.Width/2, hit.Bounds.Y + hit.Bounds.Height/2
	}
	card, check := hitHostList.At(int(host.ID)), hitHostCheckList.At(int(host.ID))
	x, y := center(card)
	if err := view.Driver().Click(x, y); err != nil {
		t.Fatal(err)
	}
	if state.selectedHostID != host.ID {
		t.Fatalf("the card click selected %d, want %d", state.selectedHostID, host.ID)
	}
	if state.hostSelected(host.ID) {
		t.Fatal("a normal card click must not check it for batch actions")
	}
	if focused := view.Snapshot().Focused; focused != card {
		t.Fatalf("the card click focused %s, want %s", tree.Text(focused), tree.Text(card))
	}
	x, y = center(check)
	if err := view.Driver().Click(x, y); err != nil {
		t.Fatal(err)
	}
	if !state.hostSelected(host.ID) {
		t.Fatal("the card checkbox did not check the host")
	}
	// Checking a host adds the batch actions row, so the card moved: read the
	// fresh frame before pressing it.
	x, y = center(card)
	if err := view.Driver().ClickButton(x, y, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !state.hostMenu.open || state.hostMenu.host != host.ID {
		t.Fatalf("the card's secondary press opened %+v", state.hostMenu)
	}
}

func TestHostGridCheckboxVisibilityFollowsHoverAndCheckedHosts(t *testing.T) {
	state := manyHostsState(t, 3)
	state.hostView = hostViewGrid
	state.hosts[0].Group, state.hosts[1].Group, state.hosts[2].Group = "Alpha", "Alpha", "Beta"
	state.hostDataChanged()
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	driver := view.Driver()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Rest())
	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		h, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !ok {
			t.Fatalf("missing control %s", tree.Text(id))
		}
		return h
	}
	absent := func(ids ...gfx.ID) {
		t.Helper()
		for _, id := range ids {
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, id); ok {
				t.Fatalf("hidden control %s still takes clicks", tree.Text(id))
			}
		}
	}
	hover := func(id gfx.ID) {
		t.Helper()
		b := hit(id).Bounds
		must(driver.Move(b.X+b.Width/2, b.Y+b.Height/2))
		must(view.Rest())
	}
	click := func(id gfx.ID) {
		t.Helper()
		hover(id)
		b := hit(id).Bounds
		must(driver.Click(b.X+b.Width/2, b.Y+b.Height/2))
		must(view.Rest())
	}
	first, other := int(state.hosts[0].ID), int(state.hosts[2].ID)
	firstCard, firstCheck := hitHostList.At(first), hitHostCheckList.At(first)
	otherCheck := hitHostCheckList.At(other)
	alpha := state.hostGroupIndex("Alpha")
	header, groupCheck := hitHostGroupOpenList.At(alpha), hitHostGroupCheck.At(alpha)
	headerTextBounds := func(label string) gfx.Rect {
		t.Helper()
		bounds := hit(header).Bounds
		for _, text := range view.Snapshot().Texts {
			if text.Value == label && text.Bounds.Y >= bounds.Y && text.Bounds.Y < bounds.Y+bounds.Height {
				return text.Bounds
			}
		}
		t.Fatalf("missing group header text %q", label)
		return gfx.Rect{}
	}
	if offset := hit(hitHostFilterAll).Bounds.X - state.chrome.hostList.X; offset > 24 {
		t.Errorf("the hidden select-all box still indents the filter chip by %g", offset)
	}
	absent(firstCheck, otherCheck, groupCheck, hitHostSelectAll)
	idleName := headerTextBounds("Alpha")
	idleCount := headerTextBounds(state.hostGroups[alpha].Count)
	if offset := idleName.X - hit(header).Bounds.X; offset > 26 {
		t.Errorf("group label starts too far from the chevron: %g", offset)
	}
	hover(header)
	check := hit(groupCheck).Bounds
	if headerTextBounds("Alpha") != idleName || headerTextBounds(state.hostGroups[alpha].Count) != idleCount {
		t.Fatal("revealing the checkbox moved the group name or count")
	}
	if check.X < idleCount.X+idleCount.Width {
		t.Errorf("the group checkbox is not after the count: count=%+v check=%+v", idleCount, check)
	}
	absent(firstCheck, otherCheck)
	hover(firstCard)
	hit(firstCheck)
	absent(otherCheck, groupCheck, hitHostSelectAll)

	click(firstCheck)
	if !hit(firstCheck).Checked || !hit(groupCheck).Mixed || !hit(hitHostSelectAll).Mixed {
		t.Fatal("checking one host did not mark the host and both partial scopes")
	}
	if hit(otherCheck).Checked {
		t.Fatal("the visible host in the other group was unexpectedly checked")
	}
	otherGroup := hitHostGroupCheck.At(state.hostGroupIndex("Beta"))
	if hit(otherGroup).Checked || hit(otherGroup).Mixed {
		t.Fatal("the checkbox for the unselected group should be visible and empty")
	}

	click(firstCheck)
	hit(firstCheck)
	absent(otherCheck, groupCheck, hitHostSelectAll)
	hover(hitSearch)
	absent(firstCheck, otherCheck, groupCheck, hitHostSelectAll)

	hover(header)
	click(groupCheck)
	if !hit(groupCheck).Checked || len(state.hostSelections) != 2 {
		t.Fatal("the group checkbox did not check the full group")
	}
	click(firstCheck)
	click(header)
	if !hit(groupCheck).Mixed || len(state.hostSelections) != 1 {
		t.Fatal("the collapsed group did not preserve its partial selection")
	}
	absent(firstCheck)
	hit(otherCheck)
}

func TestHostGridKeyboardFocusRevealsCheckbox(t *testing.T) {
	state := manyHostsState(t, 3)
	state.hostView = hostViewGrid
	view := gridPageWindow(t, state, gfx.Size{Width: 1400, Height: 900})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	for steps := len(view.Snapshot().Hits) + 1; steps > 0; steps-- {
		if err := view.Keys("Tab"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		focused := view.Snapshot().Focused
		if focused.Scope() == hitHostList {
			id := hitHostCheckList.At(item(focused))
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, id); !ok {
				t.Fatal("the keyboard-focused host did not reveal its checkbox")
			}
			if err := view.Keys("Space"); err != nil {
				t.Fatal(err)
			}
			if !state.hostSelected(uint32(item(focused))) {
				t.Fatal("Space did not check the keyboard-focused host")
			}
			return
		}
	}
	t.Fatal("keyboard did not reach a host card")
}

// Double-clicking a card connects to its host, as double-clicking a list row does.
func TestDoubleClickingACardConnectsToIt(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	canvas, _ := paintAt(state, size)
	host := state.hosts[0]
	card, ok := hitByID(canvas, hitHostList.At(int(host.ID)))
	if !ok {
		t.Fatal("the first card is not painted")
	}
	doubleClick(state, card.ID)
	if len(world.configs) != 1 || world.configs[0].Host != host.Address || world.configs[0].User != host.User {
		t.Fatalf("the card double click dialed %+v, want %s@%s", world.configs, host.User, host.Address)
	}
}

// Dragging a card grid group header onto another moves its hosts, through the
// page that routes the part drag.
func TestHostGridGroupDragThroughThePage(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	view := gridPageWindow(t, state, size)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	hit := func(path string) gfx.Hit {
		t.Helper()
		index := state.hostGroupIndex(path)
		if index < 0 {
			t.Fatalf("missing group %q", path)
		}
		found, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostGroupOpenList.At(index))
		if !ok {
			t.Fatalf("group %q has no header", path)
		}
		return found
	}
	source, target := hit("Team/Prod"), hit("Team2")
	driver := view.Driver()
	if err := driver.Press(source.Bounds.X+8, source.Bounds.Y+source.Bounds.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	// Take a fresh frame once the press has been routed to the page.
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	x, y := target.Bounds.X+target.Bounds.Width/2, target.Bounds.Y+target.Bounds.Height/2
	if err := driver.Move(x, y); err != nil {
		t.Fatal(err)
	}
	if !state.hostGridDrag.state.Dragging() || state.hostGridDrag.state.Target() != target.ID {
		t.Fatalf("part drag source=%v target=%v dragging=%v",
			state.hostGridDrag.state.Source(), state.hostGridDrag.state.Target(), state.hostGridDrag.state.Dragging())
	}
	if err := driver.Release(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if state.hosts[0].Group != "Team2/Prod/EU" {
		t.Fatalf("the page drag left the subtree at %q", state.hosts[0].Group)
	}
}

// TestProductionDeclaresNoUIView keeps the grid on Control parts: Motty no longer
// paints a surface through ui.View, so every page part is declared by the page
// and routed by it.
func TestProductionDeclaresNoUIView(t *testing.T) {
	root := moduleRoot(t)
	count, err := countUIViewUses(root)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("%d ui.View uses remain in production sources under %s", count, root)
	}
}

// moduleRoot is the directory of the module holding the test, wherever the test
// binary was started.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test's working directory")
		}
		dir = parent
	}
}

// countUIViewUses counts selector expressions ui.View in the non-test Go files
// below root, skipping directories that hold no production source.
func countUIViewUses(root string) (count int, err error) {
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".private", "node_modules", "testdata", "vendor", "website", "artifacts", "assets":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "View" {
				return true
			}
			if qualifier, ok := selector.X.(*ast.Ident); ok && qualifier.Name == "ui" {
				count++
			}
			return true
		})
		return nil
	})
	return count, err
}

// A click on a group header still toggles it: the press is the header's drag
// source, but a press that does not move stays a click.
func TestHostGridHeaderClickTogglesGroup(t *testing.T) {
	state := nestedHostGroupState(t)
	state.hostView = hostViewGrid
	size := gfx.Size{Width: 1400, Height: 900}
	view := gridPageWindow(t, state, size)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	index := state.hostGroupIndex("Team/Prod")
	header, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostGroupOpenList.At(index))
	if !ok {
		t.Fatal("the group header is not painted")
	}
	expanded := state.hostGroups[index].Expanded
	if err := view.Driver().Click(header.Bounds.X+8, header.Bounds.Y+header.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.hostGroups[index].Expanded == expanded {
		t.Fatal("clicking the group header did not toggle the group")
	}
}

func TestHostGridSelectAllKeepsKeyboardFocusWhenCleared(t *testing.T) {
	for _, compact := range []bool{false, true} {
		name := "wide"
		if compact {
			name = "compact"
		}
		t.Run(name, func(t *testing.T) {
			state := nestedHostGroupState(t)
			state.hostView = hostViewGrid
			size := gfx.Size{Width: 1400, Height: 900}
			if compact {
				state.ai.open, state.ai.panelWidth = true, 5000
				size.Width = 1262
			}
			view := gridPageWindow(t, state, size)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			press := func(key string) {
				t.Helper()
				must(view.Keys(key))
				must(view.Rest())
			}
			selectAll := func() (gfx.Hit, bool) {
				return hitByIDSnapshot(view.Snapshot().Hits, hitHostSelectAll)
			}
			must(view.Rest())
			if state.chrome.headerPlan.compactHostControls != compact {
				t.Fatal("fixture did not reach the expected toolbar layout")
			}
			if _, ok := selectAll(); ok {
				t.Fatal("the untouched grid should hide select-all")
			}

			firstID := hitHostCheckList.At(int(state.hosts[0].ID))
			revealHostGridCheckbox(t, view, firstID)
			first, ok := hitByIDSnapshot(view.Snapshot().Hits, firstID)
			if !ok {
				t.Fatal("could not reveal the first host checkbox")
			}
			must(view.Click(first.Bounds.X+first.Bounds.Width/2, first.Bounds.Y+first.Bounds.Height/2))
			must(view.Rest())
			for steps := len(view.Snapshot().Hits) + 1; steps > 0 && view.Snapshot().Focused != hitHostSelectAll; steps-- {
				press("Shift+Tab")
			}
			if view.Snapshot().Focused != hitHostSelectAll {
				t.Fatal("keyboard could not reach select-all")
			}

			press("Space")
			if len(state.hostSelections) != len(state.hosts) {
				t.Fatal("Space did not select all hosts")
			}
			press("Space")
			if len(state.hostSelections) != 0 {
				t.Fatal("Space did not clear the selection")
			}
			box, visible := selectAll()
			if focused := view.Snapshot().Focused; !visible || box.Checked || box.Mixed || focused != hitHostSelectAll {
				t.Fatalf("after clearing, select-all visible=%v checked=%v mixed=%v focus=%s", visible, box.Checked, box.Mixed, tree.Text(focused))
			}

			press("Space")
			if len(state.hostSelections) != len(state.hosts) {
				t.Fatal("Space did not select all hosts again")
			}
			press("Space")
			press("Tab")
			if focused := view.Snapshot().Focused; focused == (gfx.ID{}) || focused == hitHostSelectAll {
				t.Fatalf("Tab did not advance from select-all: focus=%s", tree.Text(focused))
			}
			if _, ok := selectAll(); ok {
				t.Fatal("the empty select-all stayed visible after focus left")
			}
		})
	}
}
