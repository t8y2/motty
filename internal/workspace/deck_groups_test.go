package workspace

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestDeckTabGroupLifecycleAndContiguity(t *testing.T) {
	var deck Deck
	w1, _, _ := deck.Create("one")
	w2, _, _ := deck.Create("two")
	w3, _, _ := deck.Create("three")
	w4, _, _ := deck.Create("four")

	// Create group from non-adjacent tabs w1 and w3: they must become contiguous.
	g1, err := deck.CreateTabGroup("Info", "#2aa198", w1, w3)
	if err != nil {
		t.Fatalf("CreateTabGroup: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after CreateTabGroup: %v", err)
	}
	gotIDs := workspaceOrderIDs(&deck)
	wantIDs := []WorkspaceID{w1, w3, w2, w4}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("order after CreateTabGroup = %v, want %v", gotIDs, wantIDs)
	}
	if members := deck.TabGroupMembers(g1, nil); !slices.Equal(members, []WorkspaceID{w1, w3}) {
		t.Fatalf("members = %v, want [%d %d]", members, w1, w3)
	}

	// Add w4 to g1: moves right after w3.
	if err := deck.SetWorkspaceGroup(w4, g1); err != nil {
		t.Fatalf("SetWorkspaceGroup add: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after add: %v", err)
	}
	if got := workspaceOrderIDs(&deck); !slices.Equal(got, []WorkspaceID{w1, w3, w4, w2}) {
		t.Fatalf("order after add = %v, want [%d %d %d %d]", got, w1, w3, w4, w2)
	}

	// Remove middle member w3 from g1: moves right after g1's remaining span so g1 stays contiguous.
	if err := deck.SetWorkspaceGroup(w3, 0); err != nil {
		t.Fatalf("SetWorkspaceGroup remove: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after remove: %v", err)
	}
	if got := workspaceOrderIDs(&deck); !slices.Equal(got, []WorkspaceID{w1, w4, w3, w2}) {
		t.Fatalf("order after remove = %v, want [%d %d %d %d]", got, w1, w4, w3, w2)
	}

	// Update meta and collapsed state.
	if err := deck.SetTabGroupMeta(g1, "Ops", "#268bd2"); err != nil {
		t.Fatalf("SetTabGroupMeta: %v", err)
	}
	if err := deck.SetTabGroupCollapsed(g1, true); err != nil {
		t.Fatalf("SetTabGroupCollapsed: %v", err)
	}
	group, ok := deck.TabGroup(g1)
	if !ok || group.Title != "Ops" || group.Color != "#268bd2" || !group.Collapsed {
		t.Fatalf("unexpected group state: %+v ok=%v", group, ok)
	}

	// Removing all members auto-prunes the group.
	if _, err := deck.RemoveWorkspace(w1, nil); err != nil {
		t.Fatalf("RemoveWorkspace w1: %v", err)
	}
	if _, err := deck.RemoveWorkspace(w4, nil); err != nil {
		t.Fatalf("RemoveWorkspace w4: %v", err)
	}
	if groups := deck.TabGroups(nil); len(groups) != 0 {
		t.Fatalf("expected empty group to be pruned, got %+v", groups)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after prune: %v", err)
	}
}

func TestDeckMoveWorkspaceToSlotAndMoveTabGroup(t *testing.T) {
	var deck Deck
	w1, _, _ := deck.Create("one")
	w2, _, _ := deck.Create("two")
	w3, _, _ := deck.Create("three")
	w4, _, _ := deck.Create("four")
	w5, _, _ := deck.Create("five")

	g1, _ := deck.CreateTabGroup("G1", "#2aa198", w1, w2)
	g2, _ := deck.CreateTabGroup("G2", "#d33682", w4, w5)
	// Current order: [g1: w1, w2], w3, [g2: w4, w5]

	// Drag w3 into g1 between w1 and w2.
	if err := deck.MoveWorkspaceToSlot(w3, 1, g1); err != nil {
		t.Fatalf("MoveWorkspaceToSlot into g1: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after move into g1: %v", err)
	}
	if got := workspaceOrderIDs(&deck); !slices.Equal(got, []WorkspaceID{w1, w3, w2, w4, w5}) {
		t.Fatalf("order = %v, want [%d %d %d %d %d]", got, w1, w3, w2, w4, w5)
	}
	if deck.WorkspaceGroup(w3) != g1 {
		t.Fatalf("w3 group = %d, want %d", deck.WorkspaceGroup(w3), g1)
	}

	// Move entire group g2 before g1 (index 0).
	if err := deck.MoveTabGroup(g2, 0); err != nil {
		t.Fatalf("MoveTabGroup g2->0: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after MoveTabGroup: %v", err)
	}
	if got := workspaceOrderIDs(&deck); !slices.Equal(got, []WorkspaceID{w4, w5, w1, w3, w2}) {
		t.Fatalf("order after MoveTabGroup = %v, want [%d %d %d %d %d]", got, w4, w5, w1, w3, w2)
	}

	// Attempting to move g2 into the middle of g1 snaps cleanly outside g1 without splitting it.
	if err := deck.MoveTabGroup(g2, 3); err != nil {
		t.Fatalf("MoveTabGroup g2->middle of g1: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after MoveTabGroup snap: %v", err)
	}

	// Drag w3 back out of g1 to end ungrouped.
	if err := deck.MoveWorkspaceToSlot(w3, 5, 0); err != nil {
		t.Fatalf("MoveWorkspaceToSlot ungroup: %v", err)
	}
	if deck.WorkspaceGroup(w3) != 0 {
		t.Fatalf("w3 should be ungrouped, got %d", deck.WorkspaceGroup(w3))
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after ungroup drag: %v", err)
	}

	// Ungroup g1 leaves tabs intact.
	if err := deck.UngroupTabGroup(g1); err != nil {
		t.Fatalf("UngroupTabGroup: %v", err)
	}
	if _, ok := deck.TabGroup(g1); ok {
		t.Fatal("g1 still exists after UngroupTabGroup")
	}
	if deck.WorkspaceGroup(w1) != 0 || deck.WorkspaceGroup(w2) != 0 {
		t.Fatal("ungrouped members still have groupID")
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after UngroupTabGroup: %v", err)
	}
}

func TestDeckTabGroupDTORoundTripAndNormalization(t *testing.T) {
	var deck Deck
	w1, _, _ := deck.Create("one")
	w2, _, _ := deck.Create("two")
	w3, _, _ := deck.Create("three")
	g1, _ := deck.CreateTabGroup("Info", "#2aa198", w1, w2)
	_ = deck.SetTabGroupCollapsed(g1, true)

	dto := deck.DTO()
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded DeckDTO
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	restored, err := RestoreDeck(decoded)
	if err != nil {
		t.Fatalf("RestoreDeck: %v", err)
	}
	groups := restored.TabGroups(nil)
	if len(groups) != 1 || groups[0].Title != "Info" || groups[0].Color != "#2aa198" || !groups[0].Collapsed {
		t.Fatalf("restored groups = %+v", groups)
	}
	if restored.WorkspaceGroup(w1) != g1 || restored.WorkspaceGroup(w2) != g1 || restored.WorkspaceGroup(w3) != 0 {
		t.Fatalf("restored memberships mismatch: w1=%d w2=%d w3=%d", restored.WorkspaceGroup(w1), restored.WorkspaceGroup(w2), restored.WorkspaceGroup(w3))
	}

	// Simulate corrupted DTO with non-contiguous group members and an empty orphan group.
	decoded.TabGroups = append(decoded.TabGroups, TabGroupDTO{ID: 99, Title: "Empty", Color: "#df302a"})
	decoded.Workspaces[1], decoded.Workspaces[2] = decoded.Workspaces[2], decoded.Workspaces[1]
	normalized, err := RestoreDeck(decoded)
	if err != nil {
		t.Fatalf("RestoreDeck corrupted DTO: %v", err)
	}
	if err := normalized.Validate(); err != nil {
		t.Fatalf("Validate normalized deck: %v", err)
	}
	if got := normalized.TabGroups(nil); len(got) != 1 || got[0].ID != g1 {
		t.Fatalf("expected empty group pruned, got %+v", got)
	}
	if got := workspaceOrderIDs(&normalized); !slices.Equal(got, []WorkspaceID{w1, w2, w3}) {
		t.Fatalf("expected non-contiguous group compacted, got %v", got)
	}

	// ExportWorkspace clears GroupID so Import into another deck succeeds cleanly.
	exported, ok := restored.ExportWorkspace(w1)
	if !ok || exported.GroupID != 0 {
		t.Fatalf("ExportWorkspace ok=%v GroupID=%d", ok, exported.GroupID)
	}
	var other Deck
	if _, err := other.Import(exported, nil, 0); err != nil {
		t.Fatalf("Import exported grouped workspace: %v", err)
	}
}

func TestDeckMoveWorkspaceAndReorderPreserveGroupContiguity(t *testing.T) {
	var deck Deck
	w1, _, _ := deck.Create("one")
	w2, _, _ := deck.Create("two")
	w3, _, _ := deck.Create("three")
	w4, _, _ := deck.Create("four")

	g1, err := deck.CreateTabGroup("G1", "#2aa198", w1, w2)
	if err != nil {
		t.Fatalf("CreateTabGroup: %v", err)
	}

	// Moving an ungrouped tab into the middle of g1 must preserve contiguity.
	if err := deck.MoveWorkspace(w3, 1); err != nil {
		t.Fatalf("MoveWorkspace w3->1: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after MoveWorkspace w3->1: %v", err)
	}
	if restored, err := RestoreDeck(deck.DTO()); err != nil || restored.Validate() != nil {
		t.Fatalf("RestoreDeck after MoveWorkspace w3->1: err=%v validate=%v", err, restored.Validate())
	}

	// Moving a grouped tab away from its group must also preserve contiguity.
	if err := deck.MoveWorkspace(w1, 3); err != nil {
		t.Fatalf("MoveWorkspace w1->3: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after MoveWorkspace w1->3: %v", err)
	}

	// Atomic ReorderWorkspaces with a split group permutation must normalize cleanly.
	if err := deck.ReorderWorkspaces([]WorkspaceID{w1, w3, w2, w4}); err != nil {
		t.Fatalf("ReorderWorkspaces: %v", err)
	}
	if err := deck.Validate(); err != nil {
		t.Fatalf("Validate after ReorderWorkspaces: %v", err)
	}
	if members := deck.TabGroupMembers(g1, nil); !slices.Equal(members, []WorkspaceID{w1, w2}) {
		t.Fatalf("g1 members after ReorderWorkspaces = %v, want [%d %d]", members, w1, w2)
	}
	if restored, err := RestoreDeck(deck.DTO()); err != nil || restored.Validate() != nil {
		t.Fatalf("RestoreDeck after ReorderWorkspaces: err=%v validate=%v", err, restored.Validate())
	}

	// Invalid permutations are rejected.
	if err := deck.ReorderWorkspaces([]WorkspaceID{w1, w2}); err != ErrWorkspaceNotFound {
		t.Fatalf("ReorderWorkspaces short slice err = %v, want ErrWorkspaceNotFound", err)
	}
	if err := deck.ReorderWorkspaces([]WorkspaceID{w1, w1, w3, w4}); err != ErrInvalidLayout {
		t.Fatalf("ReorderWorkspaces duplicate err = %v, want ErrInvalidLayout", err)
	}
}

func workspaceOrderIDs(deck *Deck) []WorkspaceID {
	tabs := deck.Workspaces(nil)
	ids := make([]WorkspaceID, len(tabs))
	for i, tab := range tabs {
		ids[i] = tab.ID
	}
	return ids
}
