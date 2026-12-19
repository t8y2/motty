package workbench

import (
	"fmt"
	"hash/fnv"
	"math"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
)

// hitTabGroupList holds one hit ID per TabGroupID on the horizontal tab bar.
var hitTabGroupList = tree.Sub(shellHits, tree.Name("tab-group"))

const (
	tabGroupPillHeight   = float32(22)
	tabGroupPillPadX     = float32(8)
	tabGroupPillMaxWidth = float32(140)
	tabGroupPillMinWidth = float32(28)
	tabGroupPillDotWidth = float32(22)
	tabGroupAccentHeight = float32(2)
	tabGroupAccentTopY   = float32(1)
	tabGroupAccentRadius = float32(1)
)

// tabGroupColors is the curated Edge-style color palette for tab groups.
var tabGroupColors = [...]string{
	"#0f8a83", // Teal
	"#268bd2", // Blue
	"#d33682", // Pink
	"#df302a", // Red
	"#cb6b16", // Orange
	"#b58900", // Yellow
	"#6f8a00", // Green
	"#6c71c4", // Purple
}

func tabGroupColorLabels(m *i18n.Messages) [len(tabGroupColors)]string {
	return [...]string{
		m.ColorTeal,
		m.ColorBlue,
		m.ColorPink,
		m.ColorRed,
		m.ColorOrange,
		m.ColorYellow,
		m.ColorGreen,
		m.ColorPurple,
	}
}

func tabGroupAccentColor(color string) gfx.Color {
	if accent := hostAccent(color); accent.Alpha > 0 {
		return accent
	}
	return hostAccent(tabGroupColors[0])
}

func tabGroupPillInk(fill gfx.Color) gfx.Color {
	white := gfx.Color{Red: 1, Green: 1, Blue: 1, Alpha: 1}
	dark := gfx.Color{Red: 0.08, Green: 0.10, Blue: 0.13, Alpha: 1}
	if inkContrast(fill, white) >= inkContrast(fill, dark) {
		return white
	}
	return dark
}

func (state *State) nextTabGroupColor() string {
	groups := state.deck.TabGroups(nil)
	used := make(map[string]bool, len(groups))
	for _, group := range groups {
		used[strings.ToLower(group.Color)] = true
	}
	for _, color := range tabGroupColors {
		if !used[strings.ToLower(color)] {
			return color
		}
	}
	return tabGroupColors[len(groups)%len(tabGroupColors)]
}

type horizontalBarItemKind uint8

const (
	barItemWorkspace horizontalBarItemKind = iota
	barItemGroupPill
	barItemDocument
	barItemSettings
)

// horizontalBarItem describes one rendered slot in the horizontal titlebar tab
// strip: a group pill, a visible workspace tab, a docked document tab, or the
// settings tab.
type horizontalBarItem struct {
	kind       horizontalBarItemKind
	workspace  layoutcore.WorkspaceInfo
	group      layoutcore.TabGroup
	groupCount int
	doc        *fileDocument
	tabIndex   int // logical index in windowTab order (for tab numbers)
	deckIndex  int // index in state.workspaceTabs (for workspace/group start)
}

// horizontalSettingsPlace returns the settings tab's insertion gap among base
// tabs, snapping past the end of any tab group so settings never splits a group.
func (state *State) horizontalSettingsPlace() int {
	place := state.settingsTabPlace()
	if place <= 0 || place >= len(state.workspaceTabs) {
		return place
	}
	left := state.workspaceTabs[place-1].GroupID
	if left == 0 || left != state.workspaceTabs[place].GroupID {
		return place
	}
	for place < len(state.workspaceTabs) && state.workspaceTabs[place].GroupID == left {
		place++
	}
	return place
}

// horizontalBarItems builds the ordered list of visible items in the horizontal
// tab bar, collapsing hidden group members behind their group pill.
func (state *State) horizontalBarItems() []horizontalBarItem {
	items := state.chrome.barItemsScratch[:0]
	settingsPlace := state.horizontalSettingsPlace()
	settingsEmitted := false
	if settingsPlace == 0 {
		items = append(items, horizontalBarItem{kind: barItemSettings, tabIndex: 0})
		settingsEmitted = true
	}
	logicalIndex := 0
	if settingsPlace == 0 {
		logicalIndex = 1
	}
	for i := 0; i < len(state.workspaceTabs); i++ {
		ws := state.workspaceTabs[i]
		var group layoutcore.TabGroup
		var hasGroup bool
		if ws.GroupID != 0 {
			group, hasGroup = state.deck.TabGroup(ws.GroupID)
		}
		if hasGroup && (i == 0 || state.workspaceTabs[i-1].GroupID != ws.GroupID) {
			end := i + 1
			for end < len(state.workspaceTabs) && state.workspaceTabs[end].GroupID == ws.GroupID {
				end++
			}
			items = append(items, horizontalBarItem{
				kind:       barItemGroupPill,
				group:      group,
				groupCount: end - i,
				deckIndex:  i,
			})
		}
		if !hasGroup || !group.Collapsed {
			items = append(items, horizontalBarItem{
				kind:      barItemWorkspace,
				workspace: ws,
				tabIndex:  logicalIndex,
				deckIndex: i,
			})
		}
		logicalIndex++
		if settingsPlace == i+1 {
			items = append(items, horizontalBarItem{kind: barItemSettings, tabIndex: logicalIndex})
			settingsEmitted = true
			logicalIndex++
		}
	}
	visibleFileIndex := 0
	for _, doc := range state.documentTabs {
		if doc == nil || doc.closed || !doc.inMainTab {
			continue
		}
		baseIndex := len(state.workspaceTabs) + visibleFileIndex
		visibleFileIndex++
		items = append(items, horizontalBarItem{
			kind:     barItemDocument,
			doc:      doc,
			tabIndex: logicalIndex,
		})
		logicalIndex++
		if settingsPlace == baseIndex+1 {
			items = append(items, horizontalBarItem{kind: barItemSettings, tabIndex: logicalIndex})
			settingsEmitted = true
			logicalIndex++
		}
	}
	if settingsPlace >= 0 && !settingsEmitted {
		items = append(items, horizontalBarItem{kind: barItemSettings, tabIndex: logicalIndex})
	}
	state.chrome.barItemsScratch = items
	return items
}

// horizontalActiveBarSlot returns the horizontalBarItems index that represents
// the currently active window tab (falling back to a collapsed group's pill).
func (state *State) horizontalActiveBarSlot(items []horizontalBarItem) int {
	active, ok := state.activeWindowTab()
	if !ok {
		return -1
	}
	var collapsedGroup layoutcore.TabGroupID
	if active.kind == windowTabWorkspace {
		gid := state.deck.WorkspaceGroup(layoutcore.WorkspaceID(active.id))
		if g, exists := state.deck.TabGroup(gid); exists && g.Collapsed {
			collapsedGroup = gid
		}
	}
	for index, it := range items {
		switch it.kind {
		case barItemWorkspace:
			if active.kind == windowTabWorkspace && uint32(it.workspace.ID) == active.id {
				return index
			}
		case barItemGroupPill:
			if collapsedGroup != 0 && it.group.ID == collapsedGroup {
				return index
			}
		case barItemDocument:
			if active.kind == windowTabDocument && it.doc != nil && it.doc.tabID == active.id {
				return index
			}
		case barItemSettings:
			if active.kind == windowTabSettings {
				return index
			}
		}
	}
	return -1
}

// horizontalTabGroupSignature hashes all horizontal group metadata so
// windowBarGeometry invalidates whenever groups are created, edited, collapsed,
// or reordered.
func (state *State) horizontalTabGroupSignature() uint64 {
	if state.tabOrientation != tabsHorizontal {
		return 0
	}
	groups := state.deck.TabGroups(nil)
	if len(groups) == 0 {
		return 0
	}
	h := fnv.New64a()
	for _, g := range groups {
		var collapsed byte
		if g.Collapsed {
			collapsed = 1
		}
		fmt.Fprintf(h, "%d\x00%s\x00%s\x00%d\n", g.ID, g.Title, g.Color, collapsed)
	}
	for _, ws := range state.workspaceTabs {
		fmt.Fprintf(h, "%d:%d;", ws.ID, ws.GroupID)
	}
	return h.Sum64()
}

func (state *State) hasHorizontalTabGroups() bool {
	return state.tabOrientation == tabsHorizontal && len(state.deck.TabGroups(nil)) > 0
}

func horizontalGroupPillWidth(canvas *gfx.Canvas, group layoutcore.TabGroup) float32 {
	title := strings.TrimSpace(group.Title)
	if title == "" {
		return tabGroupPillDotWidth
	}
	textWidth := float32(math.Ceil(float64(canvas.TextWidthWeight(title, metrics.FontSizeS, gfx.WeightMedium))))
	return min(tabGroupPillMaxWidth, max(tabGroupPillMinWidth, textWidth+2*tabGroupPillPadX))
}

func (state *State) tabGroupDisplayName(group layoutcore.TabGroup) string {
	if title := strings.TrimSpace(group.Title); title != "" {
		return title
	}
	return state.messages.TabGroupUnnamed
}

func (state *State) tabGroupPillHint(group layoutcore.TabGroup, count int) string {
	name := state.tabGroupDisplayName(group)
	summary := fmt.Sprintf(state.messages.TabGroupTabsCountFmt, count)
	return name + " · " + summary
}

func (state *State) tabGroupContainsActive(groupID layoutcore.TabGroupID) bool {
	if state.activeSection != sectionTerminal || groupID == 0 {
		return false
	}
	activeID := state.deck.ActiveWorkspace()
	return activeID != 0 && state.deck.WorkspaceGroup(activeID) == groupID
}

// declareTabGroupPill declares one Edge-style colored group pill in the
// horizontal tab bar.
func (state *State) declareTabGroupPill(it horizontalBarItem, probe bool, geometry barGeometry, index int, first, scroll float32) barTab {
	width := geometry.widthAt(index)
	if probe {
		if index >= 0 && index < len(geometry.tabWidths) {
			width = geometry.tabWidths[index]
		}
		slot := ui.Slot().Width(width).MinWidth(width).Height(barTabHeight).Shrink(0).MarginSides(0, barGap, 0, 0)
		state.chrome.probeTabs = append(state.chrome.probeTabs, slot)
		return barTab{groupPill: true, group: it.group, groupCount: it.groupCount}
	}
	group := it.group
	id := hitTabGroupList.At(int(group.ID))
	accent := tabGroupAccentColor(group.Color)
	hovered := ui.Canvas().Hovered() == id
	fill := accent
	if hovered {
		fill = accent.Mix(gfx.Color{Red: 1, Green: 1, Blue: 1, Alpha: 1}, 0.14)
	}
	ink := tabGroupPillInk(fill)
	title := strings.TrimSpace(group.Title)
	hint := state.tabGroupPillHint(group, it.groupCount)

	activeCollapsed := group.Collapsed && state.tabGroupContainsActive(group.ID)
	dragInto := state.tabDrag.active && state.tabDrag.drop.kind == dropReorder &&
		state.tabDrag.drop.intoCollapsedGroup == group.ID

	var borderColor gfx.Color
	borderWidth := float32(0)
	if dragInto {
		borderColor = state.pal.text
		borderWidth = 2
	} else if activeCollapsed {
		borderColor = state.pal.text.WithAlpha(0.75)
		borderWidth = 1.5
	}

	pill := ui.Row().Size(width, tabGroupPillHeight).Shrink(0).
		MarginSides(0, barGap, 0, first).
		HitOutset(barTabReach, 0, barTabReach, 0).
		Glide(tabGlideMotion, gfx.Point{X: scroll}).
		Center().Radius(radius.item).Background(fill)
	if borderWidth > 0 {
		pill.Border(borderWidth, borderColor)
	}
	if title != "" {
		pill.PadSides(0, tabGroupPillPadX, 0, tabGroupPillPadX)
	}
	pill.HitWith(id, state.tabGroupDisplayName(group), gfx.HitOptions{
		Role:     gfx.RoleButton,
		Expanded: !group.Collapsed,
		Hint:     hint,
	}).Children(func() {
		if title != "" {
			ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(ink).LineHeight(tabGroupPillHeight).Ellipsis()
		} else {
			ui.Slot().Size(8, 8).Radius(4).Background(ink.WithAlpha(0.9))
		}
	})
	state.openTabGroupEditorOn(ui.Canvas(), group.ID, id)
	return barTab{
		groupPill:   true,
		group:       group,
		groupCount:  it.groupCount,
		id:          id,
		label:       state.tabGroupDisplayName(group),
		box:         pill,
		glided:      true,
		glideScroll: gfx.Point{X: scroll},
	}
}

// paintTabGroupAccents draws the Edge-style colored top bar spanning from each
// expanded group pill across all of its visible member tabs.
func (state *State) paintTabGroupAccents(canvas *gfx.Canvas, strip gfx.Rect, tabs []barTab) {
	if state.tabOrientation != tabsHorizontal || len(tabs) == 0 {
		return
	}
	canvas.Clip(strip)
	defer canvas.Unclip()
	for i := 0; i < len(tabs); i++ {
		if !tabs[i].groupPill || tabs[i].group.Collapsed {
			continue
		}
		group := tabs[i].group
		pillRect := tabs[i].box.Rect()
		if pillRect.Width <= 0 {
			continue
		}
		left := pillRect.X
		right := pillRect.X + pillRect.Width
		for j := i + 1; j < len(tabs); j++ {
			if tabs[j].groupPill || tabs[j].settings || tabs[j].document || tabs[j].workspace.GroupID != group.ID {
				break
			}
			memberRect := tabs[j].box.Rect()
			if memberRect.Width > 0 {
				right = max(right, memberRect.X+memberRect.Width)
			}
		}
		if right <= left {
			continue
		}
		accent := tabGroupAccentColor(group.Color)
		line := gfx.Rect{
			X:      left,
			Y:      strip.Y + tabGroupAccentTopY,
			Width:  right - left,
			Height: tabGroupAccentHeight,
		}
		canvas.Rounded(line, tabGroupAccentRadius, accent)
	}
}

// toggleTabGroupCollapsed collapses or expands a horizontal tab group. When
// collapsing the group that holds the active tab, focus switches to the nearest
// visible uncollapsed workspace tab if one exists.
func (state *State) toggleTabGroupCollapsed(id layoutcore.TabGroupID) {
	group, ok := state.deck.TabGroup(id)
	if !ok {
		return
	}
	collapsing := !group.Collapsed
	if err := state.deck.SetTabGroupCollapsed(id, collapsing); err != nil {
		return
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if collapsing && state.tabGroupContainsActive(id) {
		if neighbor := state.nearestVisibleWorkspaceOutsideGroup(id); neighbor != 0 {
			state.activateWorkspace(neighbor)
		}
	}
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.save()
}

func (state *State) nearestVisibleWorkspaceOutsideGroup(groupID layoutcore.TabGroupID) layoutcore.WorkspaceID {
	first, last := -1, -1
	for i, ws := range state.workspaceTabs {
		if ws.GroupID == groupID {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return 0
	}
	isVisible := func(ws layoutcore.WorkspaceInfo) bool {
		if ws.GroupID == 0 {
			return true
		}
		g, ok := state.deck.TabGroup(ws.GroupID)
		return !ok || !g.Collapsed
	}
	for i := last + 1; i < len(state.workspaceTabs); i++ {
		if isVisible(state.workspaceTabs[i]) {
			return state.workspaceTabs[i].ID
		}
	}
	for i := first - 1; i >= 0; i-- {
		if isVisible(state.workspaceTabs[i]) {
			return state.workspaceTabs[i].ID
		}
	}
	return 0
}

func (state *State) createTabGroupForWorkspace(wsID layoutcore.WorkspaceID) {
	color := state.nextTabGroupColor()
	gid, err := state.deck.CreateTabGroup("", color, wsID)
	if err != nil {
		return
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.save()
	state.openTabGroupEditor(gid)
}

func (state *State) addWorkspaceToTabGroup(wsID layoutcore.WorkspaceID, groupID layoutcore.TabGroupID) {
	if err := state.deck.SetWorkspaceGroup(wsID, groupID); err != nil {
		return
	}
	if group, ok := state.deck.TabGroup(groupID); ok && group.Collapsed {
		_ = state.deck.SetTabGroupCollapsed(groupID, false)
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.save()
}

func (state *State) removeWorkspaceFromTabGroup(wsID layoutcore.WorkspaceID) {
	if err := state.deck.SetWorkspaceGroup(wsID, 0); err != nil {
		return
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.save()
}

func (state *State) ungroupTabGroup(groupID layoutcore.TabGroupID) {
	if err := state.deck.UngroupTabGroup(groupID); err != nil {
		return
	}
	if state.tabGroupEditor.open && state.tabGroupEditor.groupID == groupID {
		state.closeTabGroupEditor()
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	state.chrome.geometry.valid = false
	state.rebuildTabOptions()
	state.save()
}

func (state *State) closeTabGroup(groupID layoutcore.TabGroupID) {
	if state.tabGroupEditor.open && state.tabGroupEditor.groupID == groupID {
		state.closeTabGroupEditor()
	}
	members := state.deck.TabGroupMembers(groupID, nil)
	if len(members) == 0 {
		return
	}
	keep := state.nearestVisibleWorkspaceOutsideGroup(groupID)
	state.askCloseTabs(keep, func(position int) bool {
		if position < 0 || position >= len(state.workspaceTabs) {
			return false
		}
		return state.workspaceTabs[position].GroupID == groupID
	})
}

func (state *State) newTabInGroup(groupID layoutcore.TabGroupID) {
	state.closeTabGroupEditor()
	group, ok := state.deck.TabGroup(groupID)
	if !ok {
		return
	}
	if group.Collapsed {
		_ = state.deck.SetTabGroupCollapsed(groupID, false)
		state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
		state.chrome.geometry.valid = false
	}
	state.pendingTabGroup = groupID
	if state.terminalOnly {
		state.openLocalTerminal()
		state.pendingFocus = state.activeTerminalFocusHit()
	} else {
		state.openConnectPicker()
	}
}

// groupedHorizontalTabDrop calculates the drop target on the horizontal tab bar
// when one or more manual tab groups exist. It handles both dragging a whole
// group pill (unit != nil) and dragging a single tab into/out of groups.
func (state *State) groupedHorizontalTabDrop(at gfx.Point, source layoutcore.WorkspaceID, unit []layoutcore.WorkspaceID) tabDrop {
	strip := &state.tabStrip
	geometry := state.chrome.geometry
	items := state.horizontalBarItems()
	// Clamp workspace drops to the workspace+pill prefix (including settings if
	// it stands before document tabs).
	maxSlot := len(items)
	for i, it := range items {
		if it.kind == barItemDocument {
			maxSlot = i
			break
		}
	}
	if maxSlot == 0 {
		return tabDrop{}
	}

	// Case 1: Dragging an entire horizontal tab group by its pill.
	if len(unit) > 0 && state.tabDrag.tabGroupID != 0 {
		dragGID := state.tabDrag.tabGroupID
		bestSlot := -1
		bestDist := float32(math.MaxFloat32)
		for s := 0; s <= maxSlot; s++ {
			// Only allow dropping at top-level boundaries, never inside an expanded group.
			if s > 0 && s < maxSlot && items[s].kind == barItemWorkspace && items[s].workspace.GroupID != 0 {
				continue
			}
			x := state.horizontalTabBoundary(s)
			dist := float32(math.Abs(float64(at.X - x)))
			if dist < bestDist {
				bestDist = dist
				bestSlot = s
			}
		}
		if bestSlot < 0 {
			return tabDrop{}
		}
		boundary := horizontalSlotDeckBoundary(items, bestSlot, maxSlot, len(state.workspaceTabs))
		groupStart, groupEnd := state.workspaceGroupDeckSpan(dragGID)
		if groupStart >= 0 && (boundary == groupStart || boundary == groupEnd) {
			return tabDrop{}
		}
		return tabDrop{
			kind:     dropReorder,
			boundary: boundary,
			slot:     bestSlot,
			hasSlot:  true,
			moveUnit: true,
			zone:     state.tabInsertion(state.horizontalTabBoundary(bestSlot)),
		}
	}

	// Case 2: Dragging a single workspace tab.
	// First check if the pointer is directly over a collapsed group pill.
	posInStrip := at.X + strip.offset - strip.origin
	sourceGroup := layoutcore.TabGroupID(0)
	if source != 0 {
		sourceGroup = state.deck.WorkspaceGroup(source)
	}
	for i := 0; i < maxSlot; i++ {
		it := items[i]
		if it.kind != barItemGroupPill || !it.group.Collapsed || it.group.ID == sourceGroup {
			continue
		}
		start := geometry.startAt(i)
		end := start + geometry.widthAt(i)
		if posInStrip >= start && posInStrip <= end {
			return tabDrop{
				kind:               dropReorder,
				boundary:           it.deckIndex + it.groupCount,
				slot:               i,
				hasSlot:            true,
				hasGroupTarget:     true,
				targetGroup:        it.group.ID,
				intoCollapsedGroup: it.group.ID,
			}
		}
	}

	slot := state.horizontalTabSlot(at.X, maxSlot)
	boundary := horizontalSlotDeckBoundary(items, slot, maxSlot, len(state.workspaceTabs))
	var targetGroup layoutcore.TabGroupID

	var leftItem, rightItem *horizontalBarItem
	if slot > 0 {
		leftItem = &items[slot-1]
	}
	if slot < maxSlot {
		rightItem = &items[slot]
	}

	switch {
	case leftItem != nil && leftItem.kind == barItemGroupPill && !leftItem.group.Collapsed:
		// Immediately after an expanded group pill -> start of that group.
		targetGroup = leftItem.group.ID
		boundary = leftItem.deckIndex
	case leftItem != nil && rightItem != nil &&
		leftItem.kind == barItemWorkspace && rightItem.kind == barItemWorkspace &&
		leftItem.workspace.GroupID != 0 && leftItem.workspace.GroupID == rightItem.workspace.GroupID:
		// Between two visible members of the same group.
		targetGroup = leftItem.workspace.GroupID
		boundary = rightItem.deckIndex
	case leftItem != nil && leftItem.kind == barItemWorkspace && leftItem.workspace.GroupID != 0:
		// Trailing edge of an expanded group: dropping while still over the
		// right half of the group's last member appends inside the group;
		// dragging past its right edge exits the group.
		lastRight := geometry.startAt(slot-1) + geometry.widthAt(slot-1)
		if posInStrip <= lastRight {
			targetGroup = leftItem.workspace.GroupID
		} else {
			targetGroup = 0
		}
	default:
		targetGroup = 0
	}

	// Suppress true no-op drops where neither position nor group changes.
	if source != 0 {
		sourceSlot := -1
		for i := 0; i < maxSlot; i++ {
			if items[i].kind == barItemWorkspace && items[i].workspace.ID == source {
				sourceSlot = i
				break
			}
		}
		if sourceSlot >= 0 && targetGroup == sourceGroup && (slot == sourceSlot || slot == sourceSlot+1) {
			return tabDrop{}
		}
	}

	return tabDrop{
		kind:           dropReorder,
		boundary:       boundary,
		slot:           slot,
		hasSlot:        true,
		hasGroupTarget: true,
		targetGroup:    targetGroup,
		zone:           state.tabInsertion(state.horizontalTabBoundary(slot)),
	}
}

func horizontalSlotDeckBoundary(items []horizontalBarItem, slot, maxSlot, deckLen int) int {
	for i := slot; i < maxSlot; i++ {
		switch items[i].kind {
		case barItemGroupPill, barItemWorkspace:
			return items[i].deckIndex
		}
	}
	return deckLen
}

func (state *State) workspaceGroupDeckSpan(groupID layoutcore.TabGroupID) (start, end int) {
	start, end = -1, -1
	for i, ws := range state.workspaceTabs {
		if ws.GroupID == groupID {
			if start < 0 {
				start = i
			}
			end = i + 1
		}
	}
	return start, end
}

func (state *State) drawTabGroupGhost(canvas *gfx.Canvas, bounds gfx.Rect, title, color string, count int) {
	accent := tabGroupAccentColor(color)
	ink := tabGroupPillInk(accent)
	label := title
	if count > 0 {
		label = fmt.Sprintf("%s (%d)", title, count)
	}
	canvas.Rounded(bounds, radius.item, accent)
	canvas.LabelCenter(canvas.FitLine(label, metrics.FontSizeS, gfx.WeightMedium, max(bounds.Width-16, 0)), bounds,
		gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: ink})
}
