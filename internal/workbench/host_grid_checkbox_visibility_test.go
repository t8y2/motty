//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func manyHostsState(t *testing.T, count int) *State {
	t.Helper()
	_, options := newWorld(t)
	hosts := make([]savedHost, count)
	for index := range hosts {
		hosts[index] = savedHost{Label: fmt.Sprintf("Host %02d", index), Address: fmt.Sprintf("10.0.0.%d", index+1), User: "ops", Port: 22}
	}
	if err := saveState(options.StatePath, savedState{Hosts: hosts}); err != nil {
		t.Fatal(err)
	}
	return newTestState(t, options)
}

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

func TestHostGridSelectAllKeepsKeyboardFocusWhenCleared(t *testing.T) {
	for _, compact := range []bool{false, true} {
		name := "wide"
		if compact {
			name = "compact"
		}
		t.Run(name, func(t *testing.T) {
			state := manyHostsState(t, 3)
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
