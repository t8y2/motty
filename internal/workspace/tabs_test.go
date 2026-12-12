package workspace

import (
	"encoding/json"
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
