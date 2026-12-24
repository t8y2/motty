package workspace

import (
	"errors"
	"slices"
)

// TabGroupID identifies one manual tab group in a deck. Zero means ungrouped.
type TabGroupID uint32

// ErrTabGroupNotFound means a deck operation named a tab group that does not exist.
var ErrTabGroupNotFound = errors.New("workspace: tab group not found")

// TabGroup stores metadata for a manual group of contiguous workspace tabs.
type TabGroup struct {
	ID        TabGroupID
	Title     string
	Color     string
	Collapsed bool
}

// TabGroupDTO is the persistence representation of a TabGroup.
type TabGroupDTO struct {
	ID        TabGroupID `json:"id"`
	Title     string     `json:"title,omitempty"`
	Color     string     `json:"color,omitempty"`
	Collapsed bool       `json:"collapsed,omitempty"`
}

// TabGroups appends all active tab groups in creation order.
func (deck *Deck) TabGroups(dst []TabGroup) []TabGroup {
	return append(dst, deck.groups...)
}

// TabGroup looks up a tab group by ID.
func (deck *Deck) TabGroup(id TabGroupID) (TabGroup, bool) {
	if id == 0 {
		return TabGroup{}, false
	}
	for _, group := range deck.groups {
		if group.ID == id {
			return group, true
		}
	}
	return TabGroup{}, false
}

// WorkspaceGroup returns the tab group ID owning workspace id, or 0 if ungrouped.
func (deck *Deck) WorkspaceGroup(id WorkspaceID) TabGroupID {
	workspace, ok := deck.workspace(id)
	if !ok {
		return 0
	}
	return workspace.groupID
}

// TabGroupMembers appends all workspace IDs belonging to group id in deck order.
func (deck *Deck) TabGroupMembers(id TabGroupID, dst []WorkspaceID) []WorkspaceID {
	if id == 0 {
		return dst
	}
	for index := range deck.workspaces {
		if deck.workspaces[index].groupID == id {
			dst = append(dst, deck.workspaces[index].id)
		}
	}
	return dst
}

// CreateTabGroup creates a new tab group with the given title and color and
// places all specified members into it as a contiguous run anchored at the
// first member's position.
func (deck *Deck) CreateTabGroup(title, color string, members ...WorkspaceID) (TabGroupID, error) {
	if len(members) == 0 {
		return 0, ErrWorkspaceNotFound
	}
	unique := make([]WorkspaceID, 0, len(members))
	for _, id := range members {
		if _, ok := deck.workspace(id); !ok {
			return 0, ErrWorkspaceNotFound
		}
		if !slices.Contains(unique, id) {
			unique = append(unique, id)
		}
	}
	gid := deck.allocateGroupID()
	deck.groups = append(deck.groups, TabGroup{ID: gid, Title: title, Color: color})

	// Place the first member's current position as the anchor; if it was inside
	// another group with remaining members on both sides, place the new group
	// after the old group so the old group stays contiguous.
	firstID := unique[0]
	firstIdx := deck.workspaceIndex(firstID)
	oldGroup := deck.workspaces[firstIdx].groupID

	// Assign groupID on all members first.
	for _, id := range unique {
		if ws, ok := deck.workspace(id); ok {
			ws.groupID = gid
		}
	}

	// Collect all new-group records in the requested order and remove them from
	// deck.workspaces, tracking where the anchor should land.
	var anchor WorkspaceID
	if oldGroup != 0 {
		// Find the first workspace after oldGroup's remaining span.
		lastOld := -1
		for i := range deck.workspaces {
			if deck.workspaces[i].groupID == oldGroup {
				lastOld = i
			}
		}
		if lastOld >= 0 {
			for i := lastOld + 1; i < len(deck.workspaces); i++ {
				if deck.workspaces[i].groupID != gid {
					anchor = deck.workspaces[i].id
					break
				}
			}
		}
	}
	if anchor == 0 {
		for i := firstIdx + 1; i < len(deck.workspaces); i++ {
			if deck.workspaces[i].groupID != gid {
				anchor = deck.workspaces[i].id
				break
			}
		}
	}

	moved := make([]workspaceRecord, 0, len(unique))
	for _, id := range unique {
		if ws, ok := deck.workspace(id); ok {
			moved = append(moved, *ws)
		}
	}
	kept := make([]workspaceRecord, 0, len(deck.workspaces)-len(moved))
	for i := range deck.workspaces {
		if deck.workspaces[i].groupID != gid {
			kept = append(kept, deck.workspaces[i])
		}
	}
	insertAt := len(kept)
	if anchor != 0 {
		for i := range kept {
			if kept[i].id == anchor {
				insertAt = i
				break
			}
		}
	}
	insertAt = snapOutsideGroup(kept, insertAt)
	deck.workspaces = slices.Insert(kept, insertAt, moved...)
	deck.pruneEmptyGroups()
	return gid, nil
}

// SetTabGroupMeta updates a tab group's title and color.
func (deck *Deck) SetTabGroupMeta(id TabGroupID, title, color string) error {
	index := deck.groupIndex(id)
	if index < 0 {
		return ErrTabGroupNotFound
	}
	deck.groups[index].Title = title
	deck.groups[index].Color = color
	return nil
}

// SetTabGroupCollapsed sets whether a tab group is collapsed in the horizontal bar.
func (deck *Deck) SetTabGroupCollapsed(id TabGroupID, collapsed bool) error {
	index := deck.groupIndex(id)
	if index < 0 {
		return ErrTabGroupNotFound
	}
	deck.groups[index].Collapsed = collapsed
	return nil
}

// SetWorkspaceGroup moves workspace id into groupID (appending to that group's
// contiguous run) or removes it from its current group when groupID is 0.
func (deck *Deck) SetWorkspaceGroup(id WorkspaceID, groupID TabGroupID) error {
	from := deck.workspaceIndex(id)
	if from < 0 {
		return ErrWorkspaceNotFound
	}
	if groupID != 0 && deck.groupIndex(groupID) < 0 {
		return ErrTabGroupNotFound
	}
	oldGroup := deck.workspaces[from].groupID
	if oldGroup == groupID {
		return nil
	}
	moved := deck.workspaces[from]
	moved.groupID = groupID
	kept := slices.Delete(append([]workspaceRecord(nil), deck.workspaces...), from, from+1)

	var insertAt int
	if groupID != 0 {
		_, end := groupSpan(kept, groupID)
		if end >= 0 {
			insertAt = end
		} else {
			insertAt = min(from, len(kept))
			insertAt = snapOutsideGroup(kept, insertAt)
		}
	} else {
		// Place right after the remaining members of oldGroup so oldGroup stays contiguous.
		_, end := groupSpan(kept, oldGroup)
		if end >= 0 {
			insertAt = end
		} else {
			insertAt = min(from, len(kept))
		}
		insertAt = snapOutsideGroup(kept, insertAt)
	}
	deck.workspaces = slices.Insert(kept, insertAt, moved)
	deck.pruneEmptyGroups()
	return nil
}

// UngroupTabGroup dissolves a tab group while keeping all its workspaces open
// in their current order.
func (deck *Deck) UngroupTabGroup(id TabGroupID) error {
	index := deck.groupIndex(id)
	if index < 0 {
		return ErrTabGroupNotFound
	}
	for i := range deck.workspaces {
		if deck.workspaces[i].groupID == id {
			deck.workspaces[i].groupID = 0
		}
	}
	deck.groups = slices.Delete(deck.groups, index, index+1)
	return nil
}

// MoveWorkspaceToSlot moves workspace id to deck index beforeIndex (in the
// current deck slice before removal, clamped to 0..len) and assigns targetGroup
// (0 for ungrouped), maintaining group contiguity and cleaning up empty groups.
func (deck *Deck) MoveWorkspaceToSlot(id WorkspaceID, beforeIndex int, targetGroup TabGroupID) error {
	from := deck.workspaceIndex(id)
	if from < 0 {
		return ErrWorkspaceNotFound
	}
	if targetGroup != 0 && deck.groupIndex(targetGroup) < 0 {
		return ErrTabGroupNotFound
	}
	beforeIndex = min(max(beforeIndex, 0), len(deck.workspaces))
	insertAt := beforeIndex
	if from < beforeIndex {
		insertAt--
	}
	moved := deck.workspaces[from]
	moved.groupID = targetGroup
	kept := slices.Delete(append([]workspaceRecord(nil), deck.workspaces...), from, from+1)
	insertAt = min(max(insertAt, 0), len(kept))

	if targetGroup == 0 {
		insertAt = snapOutsideGroup(kept, insertAt)
	} else {
		start, end := groupSpan(kept, targetGroup)
		if start >= 0 {
			insertAt = min(max(insertAt, start), end)
		} else {
			insertAt = snapOutsideGroup(kept, insertAt)
		}
	}
	deck.workspaces = slices.Insert(kept, insertAt, moved)
	deck.pruneEmptyGroups()
	return nil
}

// MoveTabGroup moves all members of group id as an atomic unit so they stand
// immediately before deck index beforeIndex (in the pre-move deck order).
// Moving never splits another tab group.
func (deck *Deck) MoveTabGroup(id TabGroupID, beforeIndex int) error {
	if deck.groupIndex(id) < 0 {
		return ErrTabGroupNotFound
	}
	beforeIndex = min(max(beforeIndex, 0), len(deck.workspaces))
	var anchor WorkspaceID
	for i := beforeIndex; i < len(deck.workspaces); i++ {
		if deck.workspaces[i].groupID != id {
			anchor = deck.workspaces[i].id
			break
		}
	}
	moved := make([]workspaceRecord, 0, len(deck.workspaces))
	kept := make([]workspaceRecord, 0, len(deck.workspaces))
	for i := range deck.workspaces {
		if deck.workspaces[i].groupID == id {
			moved = append(moved, deck.workspaces[i])
		} else {
			kept = append(kept, deck.workspaces[i])
		}
	}
	if len(moved) == 0 {
		deck.pruneEmptyGroups()
		return nil
	}
	insertAt := len(kept)
	if anchor != 0 {
		for i := range kept {
			if kept[i].id == anchor {
				insertAt = i
				break
			}
		}
	}
	insertAt = snapOutsideGroup(kept, insertAt)
	deck.workspaces = slices.Insert(kept, insertAt, moved...)
	return nil
}

func (deck *Deck) allocateGroupID() TabGroupID {
	deck.nextGroupID++
	if deck.nextGroupID == 0 {
		deck.nextGroupID++
	}
	return deck.nextGroupID
}

func (deck *Deck) groupIndex(id TabGroupID) int {
	if id == 0 {
		return -1
	}
	for i := range deck.groups {
		if deck.groups[i].ID == id {
			return i
		}
	}
	return -1
}

// pruneEmptyGroups deletes any group that no longer owns a workspace.
func (deck *Deck) pruneEmptyGroups() {
	if len(deck.groups) == 0 {
		return
	}
	kept := deck.groups[:0]
	for _, group := range deck.groups {
		hasMember := false
		for i := range deck.workspaces {
			if deck.workspaces[i].groupID == group.ID {
				hasMember = true
				break
			}
		}
		if hasMember {
			kept = append(kept, group)
		}
	}
	clear(deck.groups[len(kept):])
	deck.groups = kept
}

// NormalizeGroups compacts any non-contiguous group runs and removes empty groups.
func (deck *Deck) NormalizeGroups() {
	deck.normalizeGroups()
}

// normalizeGroups ensures restored groups are valid, non-empty, and contiguous
// without failing restore on a hand-edited or partially corrupted DTO.
func (deck *Deck) normalizeGroups() {
	if len(deck.groups) == 0 {
		for i := range deck.workspaces {
			deck.workspaces[i].groupID = 0
		}
		return
	}
	valid := make(map[TabGroupID]struct{}, len(deck.groups))
	dedup := deck.groups[:0]
	for _, group := range deck.groups {
		if group.ID == 0 {
			continue
		}
		if _, exists := valid[group.ID]; exists {
			continue
		}
		valid[group.ID] = struct{}{}
		dedup = append(dedup, group)
		deck.nextGroupID = max(deck.nextGroupID, group.ID)
	}
	clear(deck.groups[len(dedup):])
	deck.groups = dedup

	for i := range deck.workspaces {
		if gid := deck.workspaces[i].groupID; gid != 0 {
			if _, ok := valid[gid]; !ok {
				deck.workspaces[i].groupID = 0
			}
		}
	}

	// Compact any non-contiguous group members to their group's first occurrence.
	reordered := make([]workspaceRecord, 0, len(deck.workspaces))
	placed := make([]bool, len(deck.workspaces))
	for i := range deck.workspaces {
		if placed[i] {
			continue
		}
		gid := deck.workspaces[i].groupID
		reordered = append(reordered, deck.workspaces[i])
		placed[i] = true
		if gid != 0 {
			for j := i + 1; j < len(deck.workspaces); j++ {
				if !placed[j] && deck.workspaces[j].groupID == gid {
					reordered = append(reordered, deck.workspaces[j])
					placed[j] = true
				}
			}
		}
	}
	deck.workspaces = reordered
	deck.pruneEmptyGroups()
}

// validateGroups verifies group ID uniqueness, non-emptiness, and contiguity.
func (deck *Deck) validateGroups() error {
	if len(deck.groups) == 0 {
		for i := range deck.workspaces {
			if deck.workspaces[i].groupID != 0 {
				return ErrInvalidLayout
			}
		}
		return nil
	}
	known := make(map[TabGroupID]int, len(deck.groups))
	for _, group := range deck.groups {
		if group.ID == 0 {
			return ErrInvalidLayout
		}
		if _, exists := known[group.ID]; exists {
			return ErrInvalidLayout
		}
		known[group.ID] = 0
	}
	closed := make(map[TabGroupID]bool, len(deck.groups))
	var current TabGroupID
	for i := range deck.workspaces {
		gid := deck.workspaces[i].groupID
		if gid != current {
			if current != 0 {
				closed[current] = true
			}
			if gid != 0 {
				if _, ok := known[gid]; !ok || closed[gid] {
					return ErrInvalidLayout
				}
			}
			current = gid
		}
		if gid != 0 {
			known[gid]++
		}
	}
	for _, count := range known {
		if count == 0 {
			return ErrInvalidLayout
		}
	}
	return nil
}

// groupSpan returns [start, end) of groupID in list, or (-1, -1) if absent.
func groupSpan(list []workspaceRecord, groupID TabGroupID) (start, end int) {
	start, end = -1, -1
	if groupID == 0 {
		return start, end
	}
	for i := range list {
		if list[i].groupID == groupID {
			if start < 0 {
				start = i
			}
			end = i + 1
		}
	}
	return start, end
}

// snapOutsideGroup adjusts insertAt so inserting an ungrouped item or another
// group never splits an existing contiguous group in list.
func snapOutsideGroup(list []workspaceRecord, insertAt int) int {
	if insertAt <= 0 || insertAt >= len(list) {
		return insertAt
	}
	left := list[insertAt-1].groupID
	if left == 0 || left != list[insertAt].groupID {
		return insertAt
	}
	_, end := groupSpan(list, left)
	return end
}
