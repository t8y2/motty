package workspace

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestMoveAndDuplicateWithinSplitTab(t *testing.T) {
	var deck Deck
	id, a, err := deck.Create("workspace")
	if err != nil {
		t.Fatal(err)
	}
	b, err := deck.Split(id, a, Vertical)
	if err != nil {
		t.Fatal(err)
	}
	right, err := deck.SplitInTab(id, a, Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if err := deck.Move(id, right, a, Vertical, .4, Before); err != nil {
		t.Fatal(err)
	}
	layout, _ := deck.Layout(id)
	if layout.TabRoot(SessionID(a)) != layout.TabRoot(SessionID(right)) {
		t.Fatal("moving a pane created another tab")
	}
	copyID, err := deck.Split(id, right, Vertical)
	if err != nil {
		t.Fatal(err)
	}
	assertSessions(t, layout, SessionID(right), SessionID(a), SessionID(copyID), SessionID(b))
	if err := deck.DTO().Validate(); err != nil {
		t.Fatal(err)
	}
	if layout.TabRoot(SessionID(a)) == layout.TabRoot(SessionID(copyID)) {
		t.Fatal("duplicate should open beside the entire tab")
	}
}

func TestSplitTabTemplateRoundTripAndRetain(t *testing.T) {
	var deck Deck
	id, first, err := deck.Create("workspace")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deck.Split(id, first, Vertical); err != nil {
		t.Fatal(err)
	}
	right, err := deck.SplitInTab(id, first, Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deck.SplitInTab(id, right, Vertical); err != nil {
		t.Fatal(err)
	}
	layout, _ := deck.Layout(id)
	data, err := json.Marshal(layout.TabSpec())
	if err != nil {
		t.Fatal(err)
	}
	// Readers from before split tabs reject a tab preset with a custom tree.
	var legacy struct {
		Kind    string
		Columns uint8
		Tree    *DTO
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Kind != "tabs" || legacy.Columns != 0 || legacy.Tree != nil {
		t.Fatalf("older readers cannot open this tab preset: %s", data)
	}
	var saved LayoutSpec
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Equal(layout.TabSpec()) {
		t.Fatalf("round trip: %s", data)
	}
	kept, err := saved.Retain([]int{1, 3, 4}, 4)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := NewLayout([]SessionID{11, 22, 33}, kept)
	if err != nil {
		t.Fatal(err)
	}
	if !kept.Tabbed() || restored.TabRoot(11) != restored.TabRoot(22) || restored.TabRoot(22) == restored.TabRoot(33) {
		t.Fatalf("removing a missing host changed tab boundaries: %+v", kept)
	}
}

func TestTabFocusFollowsPaneWhenLayoutIsRebuilt(t *testing.T) {
	deck, ids, _ := deckWith(t, 2)
	id := ids[0]
	panes := deck.Panes(id, nil)
	first, other := panes[0].ID, panes[1].ID
	right, err := deck.SplitInTab(id, first, Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if !deck.ActivatePane(id, other) {
		t.Fatal("could not switch tabs")
	}
	layout, _ := deck.Layout(id)
	// Reordering the two panes must not transfer focus to the old position.
	if err := deck.SetLayout(id, []PaneID{right, first, other}, layout.TabSpec()); err != nil {
		t.Fatal(err)
	}
	if got := layout.TabFocus(SessionID(first)); got != SessionID(right) {
		t.Fatalf("remembered pane = %d, want %d", got, right)
	}
}

func TestBackgroundClosePreservesFocusInSurvivingSplit(t *testing.T) {
	deck, ids, _ := deckWith(t, 2)
	id := ids[0]
	panes := deck.Panes(id, nil)
	left, other := panes[0].ID, panes[1].ID
	right, err := deck.SplitInTab(id, left, Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	bottom, err := deck.SplitInTab(id, right, Vertical)
	if err != nil {
		t.Fatal(err)
	}
	deck.ActivatePane(id, other)
	if _, err := deck.ClosePane(id, left); err != nil {
		t.Fatal(err)
	}
	layout, _ := deck.Layout(id)
	if got := layout.TabFocus(SessionID(right)); got != SessionID(bottom) {
		t.Fatalf("remaining split focused pane %d, want %d", got, bottom)
	}
}

func TestCustomLayoutDropsTabBoundaries(t *testing.T) {
	deck, ids, _ := deckWith(t, 1)
	id := ids[0]
	if _, err := deck.SplitInTab(id, deck.ActivePane(id), Horizontal); err != nil {
		t.Fatal(err)
	}
	layout, _ := deck.Layout(id)
	tabbed := layout.TabSpec()
	custom := layout.Spec()
	if custom.Tree.Nodes[0].InTab || !tabbed.Tree.Nodes[0].InTab {
		t.Fatal("only the tabbed spec should group the panes")
	}

	// Older custom trees may still contain the original tab markers.
	custom.Tree = tabbed.Tree
	restored, err := NewLayout([]SessionID{10, 20}, custom)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Split(10, 30, Vertical, .5, After); err != nil {
		t.Fatal(err)
	}
	assertSessions(t, &restored, 10, 30, 20)
	if !tabbed.Tree.Nodes[0].InTab {
		t.Fatal("loading the custom layout modified the saved tabbed tree")
	}
}

func TestReorderTabPositions(t *testing.T) {
	deck, ids, _ := deckWith(t, 3)
	id := ids[0]
	first := deck.Panes(id, nil)[0].ID
	right, err := deck.SplitInTab(id, first, Horizontal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deck.SplitInTab(id, right, Vertical); err != nil {
		t.Fatal(err)
	}
	layout, _ := deck.Layout(id)
	spec := layout.TabSpec()
	// [1, 2, 3] [4] [5]. A move within a tab still reorders individual
	// panes, whereas crossing its boundary moves all three together.
	for _, tc := range []struct {
		from, to int
		want     []int
		start    int
	}{
		{1, 3, []int{2, 3, 1, 4, 5}, 0},
		{3, 1, []int{3, 1, 2, 4, 5}, 0},
		{2, 5, []int{4, 5, 1, 2, 3}, 2},
		{5, 2, []int{5, 1, 2, 3, 4}, 1},
	} {
		next, order, err := spec.ReorderTab(5, tc.from, tc.to)
		if err != nil || !slices.Equal(order, tc.want) || !next.Tabbed() {
			t.Fatalf("move %d to %d: order %v, err %v", tc.from, tc.to, order, err)
		}
		restored, err := NewLayout(sessionIDs(5), next)
		if err != nil {
			t.Fatal(err)
		}
		root := restored.TabRoot(SessionID(tc.start + 1))
		for i := range order {
			grouped := restored.TabRoot(SessionID(i+1)) == root
			if grouped != (i >= tc.start && i < tc.start+3) {
				t.Fatalf("move %d to %d: wrong tab at position %d", tc.from, tc.to, i+1)
			}
		}
	}
}
