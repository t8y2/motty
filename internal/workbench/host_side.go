package workbench

import (
	"strconv"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hostSideHits     = tree.Feature("host-side")
	hitHostSideWidth = tree.ID(hostSideHits, "width")
)

// The hosts page's geometry. The toolbar spans the page; below it the group
// tree, when the user opens it and the window has room for both panes, stands
// beside the host list or grid.
const (
	hostsToolbarTop        = float32(14)
	hostsBodyGap           = float32(12)
	hostsBodyMargin        = float32(18)
	hostsBodyBottom        = float32(18)
	hostSideHeaderHeight   = float32(28)
	hostSideTreeGap        = float32(6)
	hostSideMinWidth       = float32(160)
	hostSideMaxWidth       = float32(360)
	hostSideDefaultWidth   = float32(220)
	hostSidePaneGap        = float32(12)
	hostListMinWidth       = float32(320)
	hostsTwoPaneWidth      = float32(620)
	hostDragGhostHeight    = float32(24)
	hostDragGhostRadius    = float32(4)
	hostDragGhostPadX      = float32(8)
	hostDragGhostFontSize  = float32(13)
	hostDragGhostMaxWidth  = float32(220)
	hostDragGhostOffsetX   = float32(8)
	hostDragGhostOffsetY   = float32(12)
	hostSideRowHeight      = hostsPanelGroupRow
	hostSideIndent         = hostsPanelIndent
	hostSideDisclosureSlot = float32(24)
	hostSideGutter         = paneDividerHitWidth/2 + 1
	hostsListTopGap        = float32(8)
)

// hostSideRowKind says what one row of the group tree is: the all-hosts row,
// the filter row for the ungrouped hosts, or a group. The tree is the page's
// navigator, so it lists the folders only; the hosts a folder holds are drawn by
// the list beside it.
type hostSideRowKind uint8

const (
	hostSideRowAll hostSideRowKind = iota
	hostSideRowUngrouped
	hostSideRowGroup
)

type hostSideRow struct {
	Kind hostSideRowKind
	// GroupIndex is the row's group. For the ungrouped row it is the unnamed
	// bucket, whose hosts the row narrows the list to: the bucket is a filter
	// here, never a folder row.
	GroupIndex int
	Depth      uint8
	// Branch says the group holds subgroups, so the tree offers the chevron
	// that opens them. A group of hosts alone has nothing to open here.
	Branch bool
	// Count is how many hosts the row shows under the filters in force. Only
	// the ungrouped filter row carries one: it stands for the hosts the list
	// beside it draws, not for a folder's whole subtree.
	Count int
}

// hostsToolbarHeight is the room the toolbar row keeps: its top margin, the
// row itself and the air before the panes below it.
func (state *State) hostsToolbarHeight(width float32) float32 {
	height := hostsToolbarTop + toolbarHeight + hostsBodyGap
	if state.hostFiltersBelow(width) {
		height += toolbarHeight + hostsBodyGap
	}
	return height
}

// hostsLayout places the toolbar, the group tree and the host list inside the
// page. The rectangles are relative to the page's slot; the painters translate
// them by the slot's origin.
type hostsLayout struct {
	pageWidth   float32
	sideVisible bool
	compact     bool
	anySelected bool
	// side, split and main are the two panes and the one-pixel divider between
	// them. side is zero when the tree is not shown.
	side, split, main    gfx.Rect
	sideHeader, sideTree gfx.Rect
	// rightHeader is the row over the list (its controls and filters, which
	// the batch actions replace while hosts are checked, so the list never moves) and list the room left for the rows below it.
	rightHeader       gfx.Rect
	rightHeaderHeight float32
	list              gfx.Rect
}

func (state *State) hostsLayout(width, height float32) hostsLayout {
	layout := hostsLayout{pageWidth: width}
	top := state.hostsToolbarHeight(width)
	bodyHeight := max(height-top-hostsBodyBottom, 0)
	inner := max(width-2*hostsBodyMargin, 0)
	if state.hostSide.open && state.hasHostFilter() && width >= hostsTwoPaneWidth {
		sideWidth := state.hostSidePaneWidth()
		sideWidth = min(max(sideWidth, hostSideMinWidth), hostSideMaxWidth)
		// The list keeps its own least width; a window that cannot hold both
		// panes falls back to the group chips over the list.
		if maxSide := inner - 1 - hostSidePaneGap - hostListMinWidth; maxSide >= hostSideMinWidth {
			sideWidth = min(sideWidth, maxSide)
			layout.sideVisible = true
			layout.side = gfx.Rect{X: hostsBodyMargin, Y: top, Width: sideWidth, Height: bodyHeight}
			layout.split = gfx.Rect{X: layout.side.X + sideWidth, Y: top, Width: 1, Height: bodyHeight}
			layout.main = gfx.Rect{X: layout.split.X + 1 + hostSidePaneGap, Y: top, Width: inner - sideWidth - 1 - hostSidePaneGap, Height: bodyHeight}
		}
	}
	if !layout.sideVisible {
		layout.main = gfx.Rect{X: hostsBodyMargin, Y: top, Width: inner, Height: bodyHeight}
	}
	layout.anySelected = len(state.hostSelections) > 0
	layout.compact = layout.main.Width < 450
	headerHeight := float32(hostHeaderRowHeight)
	if layout.compact {
		headerHeight += hostHeaderRowHeight + hostHeaderRowGap
	}
	layout.rightHeader = gfx.Rect{X: layout.main.X, Y: layout.main.Y, Width: layout.main.Width, Height: headerHeight}
	layout.rightHeaderHeight = headerHeight
	layout.list = gfx.Rect{
		X: layout.main.X, Y: layout.main.Y + headerHeight + hostsListTopGap,
		Width: layout.main.Width, Height: max(layout.main.Height-headerHeight-hostsListTopGap, 0),
	}
	if state.hostView == hostViewList && len(state.hostTreeRows) > 0 {
		layout.list.Y += hostColumnHeaderHeight
		layout.list.Height = max(layout.list.Height-hostColumnHeaderHeight, 0)
	}
	if layout.sideVisible {
		layout.sideHeader = gfx.Rect{X: layout.side.X, Y: layout.side.Y, Width: layout.side.Width - hostSideGutter, Height: hostSideHeaderHeight}
		layout.sideTree = gfx.Rect{
			X: layout.side.X, Y: layout.side.Y + hostSideHeaderHeight + hostSideTreeGap,
			Width: layout.side.Width - hostSideGutter, Height: max(bodyHeight-hostSideHeaderHeight-hostSideTreeGap, 0),
		}
	}
	return layout
}

func (state *State) hostSidePaneWidth() float32 {
	if state.hostSide.width <= 0 {
		return hostSideDefaultWidth
	}
	return state.hostSide.width
}

// hostCatalogSide is the group tree beside the host list or grid: the visible
// groups of the hierarchy as a framework Tree, with scrolling and drag and drop
// owned by TreeState. The host list in the right pane keeps its own Tree; the
// grid is painted by hand.
type hostCatalogSide struct {
	tree    ui.TreeState
	node    func(int) ui.TreeNode
	label   func(int) string
	key     func(int) int
	content func(int)
	canDrop func(int, int, ui.TreeDrop) bool

	// c is the declaration being used while the Tree asks content for its rows.
	// area is the Tree, scroll its scroll state as of the last paint, and
	// bounds the room it occupies in the window.
	area   ui.Box
	scroll *ui.ScrollState
	bounds gfx.Rect
	// split is the page's divider between the tree and the list. Its Pos is
	// the width the user chose, in pixels; the layout gives the side pane that
	// width, clamped to the window and the two panes' least widths.
	split ui.SplitterState
	// open is the user's choice of the tree pane; visible says the layout could
	// show it beside the list on this window.
	open    bool
	visible bool
	// width is the width the user chose. visibleWidth is the width the layout
	// could give it, which a narrow window clamps below width; the divider is
	// painted and dragged at the visible one.
	width, visibleWidth float32
	// folded is the tree's own record of the groups whose subgroups it hides.
	// The list beside it folds the same hierarchy by its own state, so closing
	// a folder here never takes the hosts out of the list; a name not in the
	// map is open.
	folded map[string]bool
	// disclosure is the chevron column the tree lays out, kept here so a leaf
	// row can reserve the same column and line its folder up with the branches.
	disclosure base.TreeDisclosure
}

func (state *State) hostSideFns() *hostCatalogSide {
	side := &state.hostSide
	if side.node != nil {
		return side
	}
	side.node = state.hostSideNode
	side.label = state.hostSideLabel
	side.key = state.hostSideKey
	side.content = state.hostSideDeclareRow
	side.canDrop = state.hostSideCanDrop
	side.tree.Node = side.node
	side.tree.Key = side.key
	side.tree.CanDrop = side.canDrop
	side.tree.Indent = hostSideIndent
	side.disclosure = base.TreeDisclosure{Slot: hostSideDisclosureSlot}
	side.tree.Disclosure = &side.disclosure
	return side
}

// hostSideEntry is row i of the tree.
func (state *State) hostSideEntry(i int) (hostSideRow, bool) {
	if i < 0 || i >= len(state.hostSideRows) {
		return hostSideRow{}, false
	}
	return state.hostSideRows[i], true
}

// hostSideKeyUngrouped is the key of the ungrouped hosts' filter row: a number
// no group's key can take, since a group's is twice its index plus one.
const hostSideKeyUngrouped = 1 << 30

// hostSideKey names a row by its place in the model: the all-hosts row is 0,
// an ungrouped row keeps hostSideKeyUngrouped and a group is twice its index
// plus one, so rows keep their focus as groups open and close above them and no
// row's key is another's.
func (state *State) hostSideKey(i int) int {
	row, ok := state.hostSideEntry(i)
	if !ok {
		return 0
	}
	switch row.Kind {
	case hostSideRowUngrouped:
		return hostSideKeyUngrouped
	case hostSideRowGroup:
		return 2*row.GroupIndex + 1
	}
	return 0
}

func (state *State) hostSideNode(i int) ui.TreeNode {
	row, ok := state.hostSideEntry(i)
	if !ok {
		return ui.TreeNode{Height: hostSideRowHeight}
	}
	if row.Kind == hostSideRowGroup {
		g := state.hostGroups[row.GroupIndex]
		return ui.TreeNode{
			Depth: int(row.Depth), Branch: row.Branch,
			Expanded: state.hostSideExpanded(g),
			Selected: state.hostFilterOn && state.hostFilter == g.Name, Height: hostSideRowHeight,
		}
	}
	if row.Kind == hostSideRowUngrouped {
		return ui.TreeNode{Height: hostSideRowHeight, Selected: state.hostFilterOn && hostGroupIsBucket(state.hostFilter)}
	}
	return ui.TreeNode{Height: hostSideRowHeight, Selected: !state.hostFilterOn}
}

func (state *State) hostSideLabel(i int) string {
	row, ok := state.hostSideEntry(i)
	if !ok {
		return ""
	}
	if row.Kind == hostSideRowGroup {
		return state.hostGroupLabel(state.hostGroups[row.GroupIndex])
	}
	if row.Kind == hostSideRowUngrouped {
		return state.messages.HostFilterUngrouped
	}
	return state.messages.HostFilterAll
}

func (state *State) hostSideDeclareRow(i int) {
	side := &state.hostSide

	row, ok := state.hostSideEntry(i)
	if !ok {
		return
	}
	pal := state.pal
	dragging := false
	if from, _, ok := side.tree.DragSource(); ok && from == i {
		dragging = true
	}
	textColor, countColor := pal.text, pal.faint
	if dragging {
		// The row stays where it is while the ghost carries its name.
		textColor.Alpha *= 0.5
		countColor.Alpha *= 0.5
	}
	line := ui.Row().Fill().Height(hostSideRowHeight).Gap(6).Items(ui.Center)
	if row.Kind == hostSideRowAll || row.Kind == hostSideRowUngrouped {
		// The two filter rows have no chevron or folder, so they keep their
		// gutter; their names line up with the groups below them.
		line = line.PadSides(0, 0, 0, 46)
	} else if !row.Branch {
		// A leaf keeps the chevron's column so its folder and name sit at the
		// depth they would with one, as a file manager's folders do.
		line = line.PadSides(0, 0, 0, hostSideDisclosureSlot)
	}
	line.Children(func() {
		if row.Kind == hostSideRowGroup {
			g := state.hostGroups[row.GroupIndex]
			label := g.Label
			if hostGroupIsBucket(g.Name) {
				label = state.messages.HostGroupDefault
			}
			folder := lucideIcons[iconFolderSolid]
			if !row.Branch || state.hostSideExpanded(g) {
				folder = lucideIcons[iconFolderSolidOpen]
			}
			ui.Icon(folder).Size(16, 16).Shrink(0)
			ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(textColor).Ellipsis().Shrink(1)
			ui.Text(g.Digits).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(countColor).Shrink(0)
			return
		}
		if row.Kind == hostSideRowUngrouped {
			ui.Text(state.messages.HostFilterUngrouped).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(textColor).Ellipsis().Shrink(1)
			ui.Text(strconv.Itoa(row.Count)).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(countColor).Shrink(0)
			return
		}
		ui.Text(state.messages.HostFilterAll).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(textColor).Ellipsis().Shrink(1)
		ui.Text(state.hostTotalDigits).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(countColor).Shrink(0)
	})
}

// rebuildHostSideRows lists the rows the group tree shows: the all-hosts row,
// the ungrouped hosts' filter row, then the group hierarchy the list is showing,
// groups only. The tree is the page's navigator, so it never repeats the hosts
// the list beside it draws: choosing a group narrows that list to what the group
// holds. The unnamed bucket is not a group, so the tree has no bucket folder row
// and never repeats the ungrouped hosts; the filter row above the folders keeps
// them one press away. The search and protocol filters narrow it as they narrow
// the list.
func (state *State) rebuildHostSideRows() {
	rows := state.hostSideRows[:0]
	rows = append(rows, hostSideRow{Kind: hostSideRowAll})
	// The ungrouped hosts have no folder row, so their filter row is the way to
	// them while the tree stands in for the chips. Like the group rows, it is
	// listed only while the search, protocol and tag filters leave a host to show; its
	// count is the ungrouped hosts the list beside it draws, so choosing the row
	// never leads to an empty list.
	if bucket := state.hostGroupIndex(""); bucket >= 0 {
		if count := state.visibleUngroupedHosts(); count > 0 {
			rows = append(rows, hostSideRow{Kind: hostSideRowUngrouped, GroupIndex: bucket, Count: count})
		}
	}
	branches := state.hostSideBranches()
	treeRows := state.appendHostTreeRows(nil, state.visible, &state.hostSearchGroups, false, false, "", state.hostSideExpanded, false, false)
	for _, entry := range treeRows {
		if entry.Kind != hostTreeGroup {
			continue
		}
		rows = append(rows, hostSideRow{Kind: hostSideRowGroup, GroupIndex: entry.GroupIndex, Depth: entry.Depth, Branch: branches[entry.GroupIndex]})
	}
	state.hostSideRows = rows
}

// visibleUngroupedHosts counts ungrouped hosts in the search, protocol and tag
// scope. The selected group filters the list, never its navigation destinations.
func (state *State) visibleUngroupedHosts() int {
	count := 0
	for _, index := range state.visible {
		if index < 0 || index >= len(state.hosts) {
			continue
		}
		host := state.hosts[index]
		if hostGroupIsBucket(host.Group) {
			count++
		}
	}
	return count
}

// hostSideBranches says which groups hold subgroups under the filters in force:
// only those show a chevron. The hierarchy is read once with every folder open,
// so a folded folder keeps the chevron that opens it again, and a group of hosts
// alone gets none.
func (state *State) hostSideBranches() []bool {
	branches := make([]bool, len(state.hostGroups))
	open := func(hostGroup) bool { return true }
	rows := state.appendHostTreeRows(nil, state.visible, &state.hostSearchGroups, false, false, "", open, false, false)
	// The rows are depth first: a group row's subgroups are the rows that follow
	// it before the next row at its depth or above.
	var path []hostSideBranchDepth
	for _, row := range rows {
		for len(path) > 0 && path[len(path)-1].depth >= row.Depth {
			path = path[:len(path)-1]
		}
		if len(path) > 0 {
			branches[path[len(path)-1].group] = true
		}
		path = append(path, hostSideBranchDepth{depth: row.Depth, group: row.GroupIndex})
	}
	return branches
}

// hostSideBranchDepth is one open folder while hostSideBranches walks the rows.
type hostSideBranchDepth struct {
	depth uint8
	group int
}

// hostSideExpanded says whether the tree shows a group's subgroups. The tree
// folds its own rows: the list beside it reads the catalog's expansion, so the
// two views never hide each other's rows.
func (state *State) hostSideExpanded(group hostGroup) bool {
	return !state.hostSide.folded[group.Name]
}

// toggleHostSideGroup opens or closes a group's subgroups in the tree.
func (state *State) toggleHostSideGroup(index int) {
	if index < 0 || index >= len(state.hostGroups) {
		return
	}
	name := state.hostGroups[index].Name
	if hostGroupIsBucket(name) { // the unnamed bucket has no subgroups to open
		return
	}
	if state.hostSide.folded == nil {
		state.hostSide.folded = make(map[string]bool)
	}
	state.hostSide.folded[name] = !state.hostSide.folded[name]
	state.rebuildHostSideRows()
}

// setHostSideFolds opens or closes every group's subgroups in the tree.
func (state *State) setHostSideFolds(expanded bool) {
	if expanded {
		clear(state.hostSide.folded)
	} else {
		if state.hostSide.folded == nil {
			state.hostSide.folded = make(map[string]bool)
		}
		for _, group := range state.hostGroups {
			if !hostGroupIsBucket(group.Name) {
				state.hostSide.folded[group.Name] = true
			}
		}
	}
	state.rebuildHostSideRows()
}

// hostSideGroup is the group a row names, or -1 for the all-hosts row.
func (state *State) hostSideGroup(i int) int {
	row, ok := state.hostSideEntry(i)
	if !ok || row.Kind != hostSideRowGroup {
		return -1
	}
	return row.GroupIndex
}

// hostSideCanDrop accepts a drag only between two groups: the tree lists the
// folders, so a folder moves into another or beside it, never into itself or
// what is inside it, and never beside a group of its own name.
func (state *State) hostSideCanDrop(from, to int, where ui.TreeDrop) bool {
	if state.hostSort.enabled || state.activeSection != sectionHosts || state.modal != modalNone || from == to {
		return false
	}
	source, sourceOK := state.hostSideEntry(from)
	target, targetOK := state.hostSideEntry(to)
	if !sourceOK || !targetOK || source.Kind != hostSideRowGroup || target.Kind != hostSideRowGroup {
		return false
	}
	switch where {
	case ui.TreeDropInside:
		return state.hostGroupMoveAllowed(source.GroupIndex, target.GroupIndex)
	case ui.TreeDropBefore, ui.TreeDropAfter:
		return state.hostGroupMoveBesideAllowed(source.GroupIndex, target.GroupIndex)
	}
	return false
}

// hostSideChanges applies what the user did to the tree in this declaration:
// choosing the all-hosts row clears the filter, choosing the ungrouped row or a
// group narrows the list beside it to those hosts or that group's contents, and
// a dragged group moves where it was dropped. A group's chevron opens or closes
// its subgroups in the tree alone, leaving the list beside it as it is.
func (state *State) hostSideChanges() {
	side := &state.hostSide
	fold := treeClickOnce(ui.Canvas())
	if i, ok := side.tree.Toggled(); ok && fold {
		if row, found := state.hostSideEntry(i); found && row.Kind == hostSideRowGroup {
			group := row.GroupIndex
			ui.After(func() { state.toggleHostSideGroup(group) })
		}
	}
	if i, ok := side.tree.Chosen(); ok && fold {
		if row, found := state.hostSideEntry(i); found {
			switch row.Kind {
			case hostSideRowAll:
				if state.hostFilterOn {
					ui.After(func() { state.setHostFilter(false, "") })
				}
			case hostSideRowUngrouped:
				if !state.hostFilterOn || !hostGroupIsBucket(state.hostFilter) {
					ui.After(func() { state.setHostFilter(true, "") })
				}
			case hostSideRowGroup:
				name := state.hostGroups[row.GroupIndex].Name
				ui.After(func() { state.setHostFilter(true, name) })
			}
		}
	}
	if move, ok := side.tree.Dropped(); ok {
		source, sourceOK := state.hostSideEntry(move.From)
		target, targetOK := state.hostSideEntry(move.To)
		if !sourceOK || !targetOK || source.Kind != hostSideRowGroup || target.Kind != hostSideRowGroup {
			return
		}
		path, parent := state.hostGroups[source.GroupIndex].Name, state.hostGroups[target.GroupIndex].Name
		if path == "" {
			return
		}
		switch move.Where {
		case ui.TreeDropInside:
			ui.After(func() {
				if state.activeSection != sectionHosts || state.modal != modalNone {
					return
				}
				if !state.moveHostGroup(path, parent) {
					state.status, state.dialogError = state.dialogError, ""
				}
			})
		case ui.TreeDropBefore, ui.TreeDropAfter:
			after := move.Where == ui.TreeDropAfter
			ui.After(func() {
				if state.activeSection != sectionHosts || state.modal != modalNone {
					return
				}
				sourceAt, targetAt := state.hostGroupIndex(path), state.hostGroupIndex(parent)
				if sourceAt < 0 || targetAt < 0 || !state.moveHostGroupBeside(sourceAt, targetAt, after) {
					state.status, state.dialogError = state.dialogError, ""
				}
			})
		}
	}
}

// declareHostsSide declares the group tree and its header inside the hosts
// page. The tree's rows are the page's, so its keys, wheel and ownership are
// the page's.
func (state *State) declareHostsSide(layout hostsLayout) {
	side := state.hostSideFns()
	side.visible = layout.sideVisible
	side.visibleWidth = layout.side.Width
	m, pal := state.messages, state.pal
	ui.Row().Absolute().Left(layout.sideHeader.X).Top(layout.sideHeader.Y).
		Width(layout.sideHeader.Width).Height(layout.sideHeader.Height).PadSides(0, 4, 0, 8).Gap(6).Items(ui.Center).Children(func() {
		ui.Text(m.HostCatalog.Groups).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).Ellipsis().Shrink(1)
		ui.Spacer()
		expand, collapse := state.hostSideExpansionActions()
		state.declareIconButton(hitHostSideExpandAll, iconChevronsExpand, m.HostGroupActions.ExpandAll, !expand, iconButtonQuiet).Size(24, 24)
		state.declareIconButton(hitHostSideCollapseAll, iconChevronsCollapse, m.HostGroupActions.CollapseAll, !collapse, iconButtonQuiet).Size(24, 24)
	})

	side.tree.RowHeight = hostSideRowHeight
	if state.hostSort.enabled {
		side.tree.CanDrop = nil
	} else {
		side.tree.CanDrop = side.canDrop
	}
	area := ui.Tree(&side.tree, len(state.hostSideRows), side.label, side.content).
		Absolute().Left(layout.sideTree.X).Top(layout.sideTree.Y).
		Width(layout.sideTree.Width).Height(layout.sideTree.Height).
		Scrollbars().ScrollbarSize(hostListBarWidth)
	side.area = area
	side.scroll = area.ScrollState()
	state.hostSideChanges()
}

// declareHostsSplit declares the divider between the group tree and the list as
// a page Splitter. Its one-pixel line sits where the old handle did, its
// pointer strip is the usual eight pixels, and its least widths are the old
// LimitsPx: hostSideMinWidth of tree and hostListMinWidth of list.
func (state *State) declareHostsSplit(layout hostsLayout) {
	side := &state.hostSide
	// The Splitter's position is the width the panes were laid out with, so a
	// drag starts from where the divider is drawn, not from a stale width.
	side.split.Pos = layout.side.Width
	side.width = layout.side.Width
	span := layout.side.Width + 1 + hostSidePaneGap + layout.main.Width
	ui.Row().Absolute().Left(layout.side.X).Top(layout.side.Y).
		Width(span).Height(layout.side.Height).Children(func() {
		ui.Slot().Width(layout.side.Width).Height(layout.side.Height).Shrink(0)
		// The old handle's FractionForKey moved it 5% of the room per arrow.
		side.split.StepFraction = .05
		ui.Splitter(&side.split).SplitterThickness(1).Mins(hostSideMinWidth, hostListMinWidth).
			HitWith(hitHostSideWidth, state.messages.HostCatalog.ResizeGroups,
				gfx.HitOptions{Role: gfx.RoleSeparator, Cursor: gfx.PointerCursorResizeHorizontal})
		ui.Slot().Grow(1).Height(layout.side.Height).MarginLeft(hostSidePaneGap).Shrink(0)
	})
}

// hostSideRowFromHit maps a pointer target to the row it names: a row of the
// tree or its chevron.
func (state *State) hostSideRowFromHit(id gfx.ID) (hostSideRow, bool) {
	if id.IsZero() {
		return hostSideRow{}, false
	}
	for i := range state.hostSideRows {
		if id == state.hostSide.tree.RowID(i) || id == state.hostSide.tree.DisclosureID(i) {
			return state.hostSideRows[i], true
		}
	}
	return hostSideRow{}, false
}

// hostSidePointer opens a group's actions on a secondary press. The divider's
// drag is the page Splitter's; this only persists the width it left behind.
func (state *State) hostSidePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	side := &state.hostSide
	if state.activeSection != sectionHosts || state.modal != modalNone || !side.visible {
		return gfx.EventResult{}, false
	}
	if event.Kind == gfx.PointerUp && side.split.Dragging() {
		if side.split.Pos > 0 {
			side.width = side.split.Pos
		}
		state.save()
	}
	if event.Kind != gfx.PointerDown {
		return gfx.EventResult{}, false
	}
	at := gfx.Point{X: event.X, Y: event.Y}
	if event.Button != gfx.PointerButtonSecondary {
		return gfx.EventResult{}, false
	}
	row, rowOK := state.hostSideRowFromHit(event.Target)
	if !rowOK {
		// A press on the tree's own ground starts a catalog at the top level;
		// a menu's backdrop carries its own target and stays with it.
		if !event.OnSurface && event.Target.IsZero() {
			if area := side.area.Rect(); pointInRect(event.X, event.Y, area) {
				state.openHostBlankMenu(at)
				return gfx.EventResult{Handled: true, Repaint: true}, true
			}
		}
		return gfx.EventResult{}, false
	}
	if row.Kind != hostSideRowGroup {
		return gfx.EventResult{}, false
	}
	state.openHostGroupActions(state.hostGroups[row.GroupIndex].Name, at)
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// hostDragGhostSource is the name a drag is carrying and where the pointer is:
// the group tree's row first, then the list's.
func (state *State) hostDragGhostSource() (string, gfx.Point, bool) {
	side := &state.hostSide
	if side.visible && side.tree.Dragging() {
		if row, at, ok := side.tree.DragSource(); ok {
			if entry, found := state.hostSideEntry(row); found {
				switch entry.Kind {
				case hostSideRowGroup:
					return state.hostGroupChipLabel(state.hostGroups[entry.GroupIndex]), at, true
				case hostSideRowUngrouped:
					return state.messages.HostFilterUngrouped, at, true
				}
				return state.messages.HostFilterAll, at, true
			}
		}
	}
	if state.hostView != hostViewGrid && state.hostList.tree.Dragging() {
		if row, at, ok := state.hostList.tree.DragSource(); ok && row >= 0 && row < len(state.hostTreeRows) {
			entry := state.hostTreeRows[row]
			if entry.Kind == hostTreeGroup {
				return state.hostGroupChipLabel(state.hostGroups[entry.GroupIndex]), at, true
			}
			return state.hosts[entry.HostIndex].Label, at, true
		}
	}
	return "", gfx.Point{}, false
}

// paintHostDragGhost is DBX's drag chip: the carried row's name on a raised
// surface beside the pointer, clamped inside the hosts page.
func (state *State) paintHostDragGhost(canvas *gfx.Canvas, bounds gfx.Rect) {
	label, at, ok := state.hostDragGhostSource()
	if !ok {
		return
	}
	maxText := hostDragGhostMaxWidth - 2*hostDragGhostPadX
	textWidth := canvas.TextWidth(label, hostDragGhostFontSize)
	if textWidth > maxText {
		label, textWidth = cutHostDragLabel(canvas, label, maxText)
	}
	width := textWidth + 2*hostDragGhostPadX
	rect := gfx.Rect{X: at.X + hostDragGhostOffsetX, Y: at.Y - hostDragGhostOffsetY, Width: width, Height: hostDragGhostHeight}
	rect.X = min(max(rect.X, bounds.X+8), max(bounds.X+bounds.Width-width-8, bounds.X+8))
	rect.Y = min(max(rect.Y, bounds.Y+8), max(bounds.Y+bounds.Height-hostDragGhostHeight-8, bounds.Y+8))
	canvas.Elevate(rect, cornerPx(hostDragGhostRadius), gfx.ShadowMD)
	paintRoundedBorder(canvas, rect, cornerPx(hostDragGhostRadius), 1, state.pal.line, state.pal.surface)
	canvas.Label(label, gfx.Rect{X: rect.X + hostDragGhostPadX, Y: rect.Y, Width: rect.Width - 2*hostDragGhostPadX, Height: hostDragGhostHeight},
		gfx.TextStyle{Size: hostDragGhostFontSize, Color: state.pal.text})
}

// cutHostDragLabel shortens label with an ellipsis until it fits maxWidth.
func cutHostDragLabel(canvas *gfx.Canvas, label string, maxWidth float32) (string, float32) {
	runes := []rune(label)
	for len(runes) > 1 {
		runes = runes[:len(runes)-1]
		cut := string(runes) + "…"
		if width := canvas.TextWidth(cut, hostDragGhostFontSize); width <= maxWidth {
			return cut, width
		}
	}
	const ellipsis = "…"
	return ellipsis, canvas.TextWidth(ellipsis, hostDragGhostFontSize)
}

// scrollHostSideTree moves the group tree with the wheel over its rows.
func (state *State) scrollHostSideTree(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	side := &state.hostSide
	if !side.visible || side.scroll == nil || !pointInRect(event.X, event.Y, side.bounds) {
		return gfx.EventResult{}, false
	}
	return side.scroll.Wheel(event), true
}
