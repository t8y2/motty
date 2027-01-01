package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The hosts page shows its hosts as a list or as cards. Both read the same rows
// (hostTreeRows), use the same ids for selecting, checking and opening a host and
// share one scroll position; only the layout differs.

type hostViewMode uint8

const (
	hostViewList hostViewMode = iota
	hostViewGrid
)

// hostGridHits is the place of the controls this file paints.
var hostGridHits = tree.Feature("host-grid")

// hitHostGridGroupPose names a group's row for the grid's relocation glide. It is
// keyed by the group's name, not its index, so a group that reorders keeps the
// same pose and glides to its new place while a group header keeps its index-based
// hit identity for pointer routing.
var hitHostGridGroupPose = tree.Sub(hostGridHits, tree.Name("group-pose"))

var (
	hitHostViewList = tree.ID(hostGridHits, "host-view-list")
	hitHostViewGrid = tree.ID(hostGridHits, "host-view-grid")
	hitHostViewTree = tree.ID(hostGridHits, "host-view-tree")
)

const (
	hostCardMinWidth         = float32(280)
	hostCardHeight           = float32(64)
	hostCardGap              = float32(12)
	hostCardTagPad           = float32(5)
	hostCardMinSubtitleWidth = float32(60)
	hostGridHeader           = float32(42)
	hostGridSectionHeader    = float32(30)
)

// hostGridDrag is the card grid's drag of a group header onto another group
// header. The list view drags through its Tree; the grid is painted by hand, so
// its headers are declared as a page DragState's sources and targets.
type hostGridDrag struct {
	state  ui.DragState
	accept func(source, target gfx.ID) bool
	drop   func(source, target gfx.ID)
}

// hostGridDropShare is the part of a group header's height that orders the group
// beside the target instead of inside it: its top and bottom quarters, as a Tree
// row's top and bottom quarters insert beside it.
const hostGridDropShare = float32(0.25)

// The wash and edge that mark a group the drag would join: the share of the
// accent mixed into the row behind the group, and the alpha of its edge.
const (
	hostGridDropWash = float32(0.10)
	hostGridDropEdge = float32(0.5)
)

// ensureHostGridDrag makes the callbacks the DragState keeps, once.
func (state *State) ensureHostGridDrag() *hostGridDrag {
	drag := &state.hostGridDrag
	if drag.accept == nil {
		drag.accept, drag.drop = state.hostGridDragAccept, state.hostGridDragDrop
	}
	return drag
}

// hostGridPaintState keeps the grid control's draw callback across paints. The
// grid is one Control whose Draw paints every visible card and group header, so
// their parts are declared in the page and the page routes their drag.
type hostGridPaintState struct {
	draw          func(*ui.DrawContext)
	tips          []hostTipCache
	glideWidth    float32
	glideWidthSet bool
}

// ensureHostGridPaint makes the grid's draw callback, once.
func (state *State) ensureHostGridPaint() *hostGridPaintState {
	paint := &state.hostGridPaint
	if paint.draw == nil {
		paint.draw = state.drawHostGrid
	}
	return paint
}

// hostGroupOpenHit maps a grid group header's identity back to its group. It is
// the drag's source, and the drop that puts a group inside another.
func (state *State) hostGroupOpenHit(id gfx.ID) (int, bool) {
	if id.Scope() != hitHostGroupOpenList {
		return 0, false
	}
	return state.hostGroupHeaderIndex(id)
}

// hostGridDropTarget maps an identity in a group header's drop area back to its
// group and where a drop there lands: its middle joins the group, its top and
// bottom strips place the dragged group before or after it.
func (state *State) hostGridDropTarget(id gfx.ID) (int, ui.TreeDrop, bool) {
	where := ui.TreeDropInside
	switch id.Scope() {
	case hitHostGroupOpenList:
	case hitHostGroupDropBeforeList:
		where = ui.TreeDropBefore
	case hitHostGroupDropAfterList:
		where = ui.TreeDropAfter
	default:
		return 0, 0, false
	}
	index, ok := state.hostGroupHeaderIndex(id)
	return index, where, ok
}

// hostGroupHeaderIndex is the group a numbered group header identity names.
func (state *State) hostGroupHeaderIndex(id gfx.ID) (int, bool) {
	index := item(id)
	if index < 0 || index >= len(state.hostGroups) {
		return 0, false
	}
	return index, true
}

// hostGridDragAccept takes a group header only where the list view would: inside
// another group, not into the source or what is inside it, and not beside a group
// of its own name. A drop beside the target's top or bottom edge is accepted only
// when the manual order can place the group there.
func (state *State) hostGridDragAccept(source, target gfx.ID) bool {
	if state.activeSection != sectionHosts || state.modal != modalNone ||
		state.hostSort.enabled || state.hostView != hostViewGrid {
		return false
	}
	from, ok := state.hostGroupOpenHit(source)
	if !ok {
		return false
	}
	to, where, ok := state.hostGridDropTarget(target)
	if !ok {
		return false
	}
	if where == ui.TreeDropInside {
		return state.hostGroupMoveAllowed(from, to)
	}
	return state.hostGroupMoveBesideAllowed(from, to)
}

// hostGridDragDrop moves the dragged group under the group it was let go on, or,
// in the strips at that group's edges, beside it in the target's folder.
func (state *State) hostGridDragDrop(source, target gfx.ID) {
	if state.activeSection != sectionHosts || state.modal != modalNone || state.hostSort.enabled {
		return
	}
	from, ok := state.hostGroupOpenHit(source)
	if !ok {
		return
	}
	to, where, ok := state.hostGridDropTarget(target)
	if !ok {
		return
	}
	var moved bool
	switch where {
	case ui.TreeDropInside:
		if !state.hostGroupMoveAllowed(from, to) {
			return
		}
		moved = state.moveHostGroup(state.hostGroups[from].Name, state.hostGroups[to].Name)
	case ui.TreeDropBefore, ui.TreeDropAfter:
		if !state.hostGroupMoveBesideAllowed(from, to) {
			return
		}
		moved = state.moveHostGroupBeside(from, to, where == ui.TreeDropAfter)
	default:
		return
	}
	if !moved {
		state.status, state.dialogError = state.dialogError, ""
	}
}

// hostGridDropZones is where a group header's top and bottom strips are: the
// shares of its cell that order the group beside the header. The rest of the
// cell joins the group.
func hostGridDropZones(cell gfx.Rect) (before, after gfx.Rect) {
	height := cell.Height * hostGridDropShare
	before = gfx.Rect{X: cell.X, Y: cell.Y, Width: cell.Width, Height: height}
	after = gfx.Rect{X: cell.X, Y: cell.Y + cell.Height - height, Width: cell.Width, Height: height}
	return before, after
}

// paintHostGridDrop marks where a dragged group would land: a line at the edge it
// would be inserted at, or a wash and edge around the group it would join, as the
// list's Tree marks its rows.
func (state *State) paintHostGridDrop(canvas *gfx.Canvas, cell gfx.Rect, where ui.TreeDrop) {
	if where == ui.TreeDropInside {
		// The row's wash is painted opaque under a translucent edge: a filled
		// translucent border would fill the whole cell with its border colour.
		wash := mixColor(state.pal.surfaceSoft, state.pal.accent, hostGridDropWash)
		canvas.RoundedBorder(cell, radius.control, 2, withAlpha(state.pal.accent, hostGridDropEdge), wash)
		return
	}
	y := cell.Y - 1
	if where == ui.TreeDropAfter {
		y = cell.Y + cell.Height - 1
	}
	canvas.Fill(gfx.Rect{X: cell.X + 8, Y: y, Width: max(cell.Width-16, 0), Height: 2}, state.pal.accent)
}

func hostViewFromString(value string) hostViewMode {
	if value == "grid" {
		return hostViewGrid
	}
	return hostViewList
}

func (mode hostViewMode) saved() string {
	if mode == hostViewGrid {
		return "grid"
	}
	return ""
}

func (state *State) clickHostView(id gfx.ID) bool {
	if id == hitHostViewTree {
		// The group tree stands beside either layout: it is a pane, not a third
		// view, so the list and grid choices keep working with it open.
		if state.activeSection == sectionHosts && state.modal == modalNone && state.hasHostFilter() {
			state.hostSide.open = !state.hostSide.open
			if state.hostSide.open {
				state.revealHostFilterGroup()
				state.rebuildHostTreeRows()
			}
			state.save()
		}
		return true
	}
	var mode hostViewMode
	switch id {
	case hitHostViewList:
		mode = hostViewList
	case hitHostViewGrid:
		mode = hostViewGrid
	default:
		return false
	}
	if state.activeSection == sectionHosts && state.modal == modalNone && state.hostView != mode {
		state.hostView, state.hostsScroll = mode, 0
		state.hostFieldsMenu = false
		state.save()
	}
	return true
}

// hostGridColumns is how many cards fit across width. The count depends on the
// width alone, never on which groups are open: folding a group must not change
// the width of the cards in another group.
func hostGridColumns(width float32) int {
	return max(int((width+hostCardGap)/(hostCardMinWidth+hostCardGap)), 1)
}

// hostGridMeasure returns the total card layout height at width when
// targetHostID == 0, or the vertical offset of targetHostID when non-zero.
func (state *State) hostGridMeasure(width float32, targetHostID uint32) (float32, bool) {
	columns := hostGridColumns(width)
	var height float32
	run, lastHeaderGroup, runGroup := 0, -1, -1
	flush := func() {
		if run > 0 {
			height += float32((run+columns-1)/columns) * (hostCardHeight + hostCardGap)
			run = 0
		}
	}
	for _, entry := range state.hostTreeRows {
		if entry.Kind == hostTreeGroup {
			flush()
			height += hostGridHeader
			lastHeaderGroup, runGroup = entry.GroupIndex, -1
			continue
		}
		if entry.GroupIndex != runGroup {
			flush()
			runGroup = entry.GroupIndex
			if lastHeaderGroup >= 0 && entry.GroupIndex != lastHeaderGroup {
				height += hostGridSectionHeader
				lastHeaderGroup = entry.GroupIndex
			}
		}
		if targetHostID != 0 && state.hosts[entry.HostIndex].ID == targetHostID {
			return height + float32(run/columns)*(hostCardHeight+hostCardGap), true
		}
		run++
	}
	flush()
	if targetHostID != 0 {
		return 0, false
	}
	return height, true
}

// hostGridHeight is the height of the whole card layout at width.
func (state *State) hostGridHeight(width float32) float32 {
	height, _ := state.hostGridMeasure(width, 0)
	return height
}

// declareHostGrid declares the card grid inside the hosts page as one control:
// its Draw paints only what is on screen, scrolled by hostsScroll, as the list's
// Tree declares only its visible rows. The cards and group headers keep their
// application identities, so the central click dispatch still owns them, while
// the control places their parts in the page and routes their drag.
func (state *State) declareHostGrid(bounds gfx.Rect) {
	content := state.hostListHeight(bounds.Width)
	_, geometry := hostListScrollArea(nil, state.Theme(), bounds, content, state.hostsScroll, state.hostListBarRevealed())
	if geometry.MaxOffsetY > 0 {
		// Taking the bar's strip narrows the list; the cards pack to the width they
		// are really given, so read the height again at the reserved width.
		content = state.hostListHeight(geometry.Viewport.Width)
		_, geometry = hostListScrollArea(nil, state.Theme(), bounds, content, state.hostsScroll, state.hostListBarRevealed())
	}
	canvas := ui.Canvas()
	if state.hostRevealID != 0 {
		state.hostsScroll = state.sessionLogHostOffset(state.hostRevealID, geometry.Viewport.Width)
		focus := hitHostList.At(int(state.hostRevealID))
		if state.hostSort.enabled {
			focus = hitHostSortHandles.At(int(state.hostRevealID))
		}
		canvas.RequestFocus(focus)
		state.hostRevealID = 0
		_, geometry = hostListScrollArea(nil, state.Theme(), bounds, content, state.hostsScroll, state.hostListBarRevealed())
	}
	state.hostsContent, state.hostsScroll = content, geometry.OffsetY
	viewport := geometry.Viewport
	// The sort's edge scroll reads the pointer in window coordinates; the last
	// paint's absolute viewport is what the list view uses for the same check.
	if state.hostSortAutoScrollFrame(canvas, state.hostsGridViewport, content) {
		_, geometry = hostListScrollArea(nil, state.Theme(), bounds, content, state.hostsScroll, state.hostListBarRevealed())
		state.hostsScroll = geometry.OffsetY
		viewport = geometry.Viewport
	}
	paint := state.ensureHostGridPaint()
	if state.hostGridHandlers.Pointer == nil {
		state.hostGridHandlers.Pointer = state.hostGridPointer
	}
	ui.Control(state.messages.NavHosts, &state.hostGridHandlers).
		Absolute().Left(viewport.X).Top(viewport.Y).Width(viewport.Width).Height(viewport.Height).Clip().
		Draw(paint.draw)
}

func (state *State) hostGridPointer(event gfx.PointerEvent) gfx.EventResult {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary ||
		state.activeSection != sectionHosts || state.modal != modalNone || state.hostSort.enabled {
		return gfx.EventResult{}
	}
	state.openHostBlankMenu(gfx.Point{X: event.X, Y: event.Y})
	return gfx.EventResult{Handled: true, Repaint: true}
}

// drawHostGrid paints the card grid's control: only the cards and group headers
// on screen, each with the application identity it has always had and, for a
// group header, its part in the page's drag.
func (state *State) drawHostGrid(d *ui.DrawContext) {
	rows, canvas, viewport := state.hostTreeRows, d.Canvas, d.Rect
	if viewport.Width <= 0 || viewport.Height <= 0 {
		return
	}
	drag := state.ensureHostGridDrag()
	columns := hostGridColumns(viewport.Width)
	cardWidth := (viewport.Width - float32(columns-1)*hostCardGap) / float32(columns)
	state.beginHostSortPaint(canvas, viewport)
	paint := state.ensureHostGridPaint()
	// Card widths and column wrapping follow viewport.Width; snap instead of
	// gliding whenever it changes so resizing does not rebase springs across
	// every column. Coordinates are relative to the viewport origin and scroll
	// so chrome shifts and scrolling never trigger a glide.
	glideMotion := gfx.Motion{}
	if paint.glideWidthSet && paint.glideWidth == viewport.Width {
		glideMotion = rowGlideMotion
	}
	paint.glideWidth, paint.glideWidthSet = viewport.Width, true
	tipIndex := 0
	y := viewport.Y - state.hostsScroll
	bottom := viewport.Y + viewport.Height
	lastHeaderGroup := -1
	// The header rows a dragged card can be let go on, this frame.
	state.hostSort.headers = state.hostSort.headers[:0]
	for index := 0; index < len(rows) && y < bottom; {
		if rows[index].Kind == hostTreeGroup {
			// Its text sits on the same line as a group row's in the list view.
			groupIndex := rows[index].GroupIndex
			lastHeaderGroup = groupIndex
			if y+hostGridHeader > viewport.Y {
				// The header's cell is the drag source; its middle joins the group
				// and the strips at its edges order the group beside it. Its name
				// toggles the group on a click, as the list's group row does.
				group := state.hostGroups[groupIndex]
				id := hitHostGroupOpenList.At(groupIndex)
				cell := gfx.Rect{X: viewport.X, Y: y + 4, Width: viewport.Width, Height: hostGridHeader - 8}
				state.hostSort.headers = append(state.hostSort.headers, hostSortGroupCell{groupIndex: groupIndex, cell: cell})
				// The header glides to a new place when a host moving between
				// groups changes how tall the groups above it are, or when the
				// group itself reorders, the way a list row slides to its place.
				poseID := hitHostGridGroupPose.ID(tree.Name(group.Name))
				canvas.BeginGlide(poseID, 0, gfx.Point{X: cell.X - viewport.X, Y: cell.Y - viewport.Y + state.hostsScroll}, glideMotion)
				if canvas.Hovered() == id {
					canvas.Rounded(cell, radius.control, state.pal.surfaceSoft)
				}
				// The group name is already the header's text and its accessible
				// name; a hover hint would only open a tooltip over the cards below.
				canvas.HitWithOptions(id, cell, state.hostGroupLabel(group), gfx.HitOptions{
					Role: gfx.RoleButton, Expanded: state.hostSearchGroups.expanded(group),
				})
				d.DragSource(&drag.state, id, cell)
				// The cell is the fallback drop, declared first so the edge strips
				// are asked before it: a drop that cannot order the group there
				// still joins it.
				d.DropTarget(&drag.state, id, cell, drag.accept, drag.drop)
				before, after := hostGridDropZones(cell)
				d.DropTarget(&drag.state, hitHostGroupDropBeforeList.At(groupIndex), before, drag.accept, drag.drop)
				d.DropTarget(&drag.state, hitHostGroupDropAfterList.At(groupIndex), after, drag.accept, drag.drop)
				if target, where, ok := state.hostGridDropTarget(drag.state.Target()); ok && target == groupIndex {
					state.paintHostGridDrop(canvas, cell, where)
				}
				// A card dragged out of its own group is marked on the group it
				// would join, the same wash and edge a dragged group gets.
				if cross := state.hostSort.cross; cross.kind == hostSortCrossGroup && cross.groupIndex == groupIndex {
					state.paintHostGridDrop(canvas, cell, ui.TreeDropInside)
				}
				state.paintHostGridHeader(canvas, cell, groupIndex, rows[index].Depth)
				canvas.EndPose()
			}
			y += hostGridHeader
			index++
			continue
		}
		groupIndex := rows[index].GroupIndex
		if lastHeaderGroup >= 0 && groupIndex != lastHeaderGroup {
			if y+hostGridSectionHeader > viewport.Y {
				cell := gfx.Rect{X: viewport.X, Y: y, Width: viewport.Width, Height: hostGridSectionHeader}
				// Slot 1 of the group's pose identity: the divider glides with
				// its group rather than jumping under it.
				poseID := hitHostGridGroupPose.ID(tree.Name(state.hostGroups[groupIndex].Name))
				canvas.BeginGlide(poseID, 1, gfx.Point{X: cell.X - viewport.X, Y: cell.Y - viewport.Y + state.hostsScroll}, glideMotion)
				state.paintHostGridSectionDivider(canvas, cell, groupIndex, rows[index].Depth)
				canvas.EndPose()
			}
			y += hostGridSectionHeader
			lastHeaderGroup = groupIndex
			if y >= bottom {
				break
			}
		}
		end := index
		for end < len(rows) && end-index < columns && rows[end].Kind == hostTreeHost && rows[end].GroupIndex == groupIndex {
			end++
		}
		if y+hostCardHeight >= viewport.Y {
			// Every row has all its columns, so the last card is no wider than the rest.
			for column := 0; column < columns && index+column < end; column++ {
				card := gfx.Rect{
					X:      viewport.X + float32(column)*(cardWidth+hostCardGap),
					Y:      y,
					Width:  cardWidth,
					Height: hostCardHeight,
				}
				host := state.hosts[rows[index+column].HostIndex]
				// A card glides from where it was to where a reorder or a move
				// between groups puts it, the way a list row slides to its place.
				canvas.BeginGlide(hitHostList.At(int(host.ID)), 0, gfx.Point{X: card.X - viewport.X, Y: card.Y - viewport.Y + state.hostsScroll}, glideMotion)
				if tipIndex >= len(paint.tips) {
					paint.tips = append(paint.tips, hostTipCache{})
				}
				state.paintHostCard(canvas, card, host, &paint.tips[tipIndex])
				tipIndex++
				canvas.EndPose()
			}
		}
		y += hostCardHeight + hostCardGap
		index = end
	}
	state.endHostSortPaint()
}

// paintHostGridSectionDivider separates a parent group's direct host cards from
// the preceding subgroup's cards so they do not visually merge into the subgroup.
func (state *State) paintHostGridSectionDivider(canvas *gfx.Canvas, cell gfx.Rect, groupIndex int, depth uint8) {
	if groupIndex < 0 || groupIndex >= len(state.hostGroups) {
		return
	}
	pal, group := state.pal, state.hostGroups[groupIndex]
	label := group.Label
	if hostGroupIsBucket(group.Name) {
		label = state.messages.HostGroupDefault
	}
	indent := float32(max(0, int(depth)-1)) * 22
	x := cell.X + indent
	right := cell.X + cell.Width - 2
	maxLabel := max(0, right-x)
	style := gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.muted}
	labelWidth := min(canvas.TextWidthWeight(label, style.Size, style.Weight), maxLabel)
	if labelWidth > 0 {
		paintHostGridLine(canvas, label, gfx.Rect{X: x, Y: cell.Y, Width: labelWidth, Height: cell.Height}, 20, style)
	}
	lineX := x + labelWidth + 8
	if lineX < right {
		lineY := cell.Y + cell.Height/2
		canvas.Fill(gfx.Rect{X: lineX, Y: lineY, Width: right - lineX, Height: 1}, withAlpha(pal.line, 0.7))
	}
}

// paintHostGridHeader draws the row that opens or closes a group of cards. The
// cell is the page hit and drag region; the content is indented by the group's
// depth, and the actions button keeps the 38 pixels reserved at the right.
func (state *State) paintHostGridHeader(canvas *gfx.Canvas, cell gfx.Rect, groupIndex int, depth uint8) {
	pal, group := state.pal, state.hostGroups[groupIndex]
	label := group.Label
	if hostGroupIsBucket(group.Name) {
		label = state.messages.HostGroupDefault
	}
	chevron := iconChevronRight
	if state.hostSearchGroups.expanded(group) {
		chevron = iconChevronDown
	}
	content := cell
	content.X += float32(depth) * 22
	content.Width = max(0, content.Width-float32(depth)*22-38)
	right := content.X + content.Width - 2 // the row's right padding
	icon := gfx.Rect{X: content.X, Y: content.Y + (content.Height-16)/2, Width: 16, Height: 16}
	const (
		checkWidth = 24
		checkGap   = 4
	)
	textX := icon.X + icon.Width + 6
	// Reserve trailing room so even a truncated name stays still on hover.
	textWidth := max(right-textX-checkWidth-checkGap, 0)
	pin := float32(0)
	if group.Pinned {
		pin = 20 // the star and the gap after it
		paintIcon(canvas, uint8(iconStar), gfx.Rect{X: textX, Y: content.Y + (content.Height-14)/2, Width: 14, Height: 14}, pal.accent)
	}
	countWidth := canvas.TextWidthWeight(group.Count, metrics.FontSizeS, gfx.WeightMedium)
	labelWidth := min(canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightSemibold), max(textWidth-pin-6-countWidth, 0))
	textX += pin
	paintHostGridLine(canvas, label, gfx.Rect{X: textX, Y: content.Y, Width: labelWidth, Height: content.Height},
		23, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightSemibold, Color: pal.text})
	countX := textX + labelWidth + 6
	paintHostGridLine(canvas, group.Count, gfx.Rect{X: countX, Y: content.Y, Width: countWidth, Height: content.Height},
		21, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.faint})
	groupCheck := gfx.Rect{X: countX + countWidth + checkGap, Y: content.Y + (content.Height-28)/2, Width: checkWidth, Height: 28}
	paintIcon(canvas, uint8(chevron), icon, pal.muted)
	headerID := hitHostGroupOpenList.At(groupIndex)
	checkID := hitHostGroupCheck.At(groupIndex)
	moreID := hitHostGroupMore.At(groupIndex)
	state.hostGroupRowEvents(canvas, headerID, groupIndex, cell)
	if state.showHostGridCheck(canvas, headerID, checkID) || canvas.Hovered() == moreID || canvas.FocusVisible() == moreID {
		state.paintHostScopeCheckbox(canvas, checkID, groupCheck, state.hostScopeSelection.groups[groupIndex])
	}
}

// paintHostGridLine paints one line of the grid, cut to its slot's width and
// centered in it at leading as a Text element would be.
func paintHostGridLine(canvas *gfx.Canvas, value string, slot gfx.Rect, leading float32, style gfx.TextStyle) {
	if value == "" {
		return
	}
	line := canvas.FitLine(value, style.Size, style.Weight, slot.Width)
	canvas.Label(line, gfx.Rect{
		X: slot.X, Y: slot.Y + max((slot.Height-leading)/2, 0), Width: slot.Width, Height: leading,
	}, style)
}

// Keep the check available when the pointer or keyboard moves from its owner
// to the check itself, without declaring a hit for a hidden check.
func (state *State) showHostGridCheck(canvas *gfx.Canvas, owner, check gfx.ID) bool {
	hovered, focus := canvas.Hovered(), canvas.FocusVisible()
	return len(state.hostSelections) != 0 || hovered == owner || hovered == check || focus == owner || focus == check
}

func (state *State) paintHostCard(canvas *gfx.Canvas, card gfx.Rect, host Host, tip *hostTipCache) {
	pal := state.pal
	id := hitHostList.At(int(host.ID))
	selected := host.ID == state.selectedHostID
	background, edge, edgeWidth := pal.surface, withAlpha(pal.line, 0.8), float32(1)
	switch {
	case state.hostSortDragging(host.ID):
		background, edge, edgeWidth = pal.surfaceSoft, pal.accent, 1.5
	case state.hostSortTarget(host.ID):
		edge, edgeWidth = pal.accent, 2
	case selected:
		background, edge, edgeWidth = pal.accentSoft, pal.accent, 1.5
	case state.hostSortHovered(canvas, host.ID):
		background, edge, edgeWidth = pal.surfaceSoft, pal.accent, 1.5
	case canvas.Hovered() == id:
		background, edge = pal.surfaceSoft, withAlpha(pal.line, 0.9)
	}
	// The icon badge picks its fill from the exact card background
	// (hostBadgeFill); give it the pre-tint one so a selected card keeps the
	// contrasting badge instead of accentSoft-on-accentSoft.
	badgeBackground := background
	background = tintHostSurface(background, host.Color, .10)
	if state.hostSortDragging(host.ID) {
		canvas.Elevate(card, radius.surface, gfx.ShadowMD)
	}
	canvas.RoundedBorder(card, radius.surface, edgeWidth, edge, background)
	paintHostColorMark(canvas, card, host.Color)
	if !state.hostSort.enabled {
		canvas.HitWithOptions(id, card, state.hostPrivacySemanticLabel(host), gfx.HitOptions{
			Role: gfx.RoleButton, Selected: selected, Hint: tip.tooltip(state, host),
		})
		state.hostRowEvents(canvas, id, host)
	}
	if canvas.FocusVisible() == id {
		canvas.RoundedBorder(card, radius.surface, 1.5, pal.focus, gfx.Color{})
	}

	// The avatar sits beside the two text rows, with the status light on its corner.
	_, dot := state.hostStatus(host)
	kind, _ := state.hostLight(host)
	checkWidth, checkHeight := components.CheckboxHitExtent(state.Theme())
	left := card.X + 14
	right := card.Right() - 12
	avatar := gfx.Rect{X: left, Y: card.Y + (card.Height-36)/2, Width: 36, Height: 36}
	check := gfx.Rect{X: right - checkWidth, Y: card.Bottom() - checkHeight, Width: checkWidth, Height: checkHeight}
	textX := left + 36 + 12
	textWidth := max(check.X-12-textX, 0)
	// Keep the protocol and selection control in the same trailing column.
	protocolLabel := state.hostProtocolTagLabel(host)
	protocolWidth := max(canvas.TextWidthWeight(protocolLabel, metrics.FontSizeS, gfx.WeightMedium)+15, 46)
	nameWidth := textWidth
	showProtocol := protocolWidth+8 <= right-textX
	if showProtocol {
		nameWidth = right - protocolWidth - 8 - textX
		host.target = hostCardTarget(host)
	}
	subtitle := state.hostCardConnection(host)
	var tagList [maxHostTags]string
	subtitleWidth := textWidth
	tagCount := 0
	var tagWidth float32
	if host.Tags != "" {
		fullWidth := canvas.TextWidth(subtitle, metrics.FontSizeS) + 1
		if state.hostPrivacy.enabled {
			fullWidth = state.hostPrivacyConnectionWidth(canvas, host, textWidth)
		}
		budget := max(textWidth-min(fullWidth, hostCardMinSubtitleWidth)-8, 0)
		tagCount, tagWidth = fitHostCardTags(canvas, host.Tags, budget, &tagList)
		if tagCount > 0 {
			subtitleWidth = min(fullWidth, textWidth-tagWidth-8)
		}
	}
	// The title and the connection line are 22 and 1+19 tall, centered as the
	// column was in the card's row.
	columnTop := card.Y + (card.Height-42)/2
	nameBounds := gfx.Rect{X: textX, Y: columnTop, Width: nameWidth, Height: 22}
	connectionBounds := gfx.Rect{X: textX, Y: columnTop + 23, Width: subtitleWidth, Height: 19}
	nameStyle := gfx.TextStyle{Size: metrics.FontSizeM, Weight: gfx.WeightSemibold, Color: pal.text}
	if state.hostPrivacy.nameHidden() {
		state.paintHostPrivacyMask(canvas, nameBounds, host.Label, nameStyle)
	} else {
		paintHostGridLine(canvas, host.Label, nameBounds, 22, nameStyle)
	}
	if state.hostPrivacy.enabled {
		state.paintHostPrivacyConnection(canvas, connectionBounds, host)
	} else {
		style := gfx.TextStyle{Size: metrics.FontSizeS, Color: pal.muted}
		line := fitHostCardConnection(canvas, host, subtitle, subtitleWidth, style)
		canvas.Label(line, connectionBounds, style)
	}
	if showProtocol {
		pill := gfx.Rect{X: right - protocolWidth, Y: columnTop + 2, Width: protocolWidth, Height: 18}
		paintHostProtocolTag(canvas, pill, protocolLabel, hostProtocolTagColor(pal, host.Protocol))
	}
	if tagCount > 0 {
		pillX := textX + textWidth - tagWidth
		pillY := columnTop + 23 + (19-18)/2
		for _, tag := range tagList[:tagCount] {
			width := canvas.TextWidthWeight(tag, metrics.FontSizeS, gfx.WeightMedium)
			pill := gfx.Rect{X: pillX, Y: pillY, Width: width + 2*hostCardTagPad + 1, Height: 18}
			canvas.Rounded(pill, 9, pal.surfaceSoft)
			canvas.Label(tag, gfx.Rect{X: pill.X + hostCardTagPad, Y: pill.Y, Width: width + 1, Height: 18},
				gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: pal.muted})
			pillX += pill.Width + 5
		}
	}
	checkID := hitHostCheckList.At(int(host.ID))
	if state.hostSort.enabled {
		state.declareHostSortItem(host, card, check)
	} else if state.showHostGridCheck(canvas, id, checkID) {
		side := components.CheckboxExtent(state.Theme())
		bounds := gfx.Rect{X: check.X + (check.Width-side)/2, Y: check.Y + (check.Height-side)/2, Width: side, Height: side}
		components.BeginCheckbox(canvas, state.Theme(), checkID, bounds, state.hostSelected(host.ID)).
			Label(state.hostPrivacySemanticLabel(host)).Paint()
	}
	state.paintHostCatalogIcon(canvas, host, avatar, badgeBackground)
	if kind != lightIdle {
		corner := gfx.Rect{X: avatar.X + 27, Y: avatar.Y + 27, Width: 14, Height: 14}
		canvas.Rounded(corner, corner.Width/2, background)
		paintLight(canvas, corner.X+corner.Width/2, corner.Y+corner.Height/2, kind, dot, background)
	}
}

// hostCardTarget omits only the scheme identified by the visible badge.
// Web schemes and SSH tunnels still distinguish otherwise identical targets.
func hostCardTarget(host Host) string {
	switch host.Protocol {
	case protocolRDP, protocolVNC, protocolSPICE, protocolTelnet, protocolFTP:
		if !host.ViaSSH {
			if host.Port == host.defaultPort() {
				return host.Address
			}
			return connectionAddressAndPort(host)
		}
	}
	return host.target
}

// hostCardConnection adds the account only when the target does not already
// include it. VNC and SPICE tunnels carry the SSH account in their target.
func (state *State) hostCardConnection(host Host) string {
	switch {
	case host.target == "":
		return state.hostSubtitle(host)
	case host.Protocol == protocolSerial, host.Protocol == protocolVNC, host.Protocol == protocolSPICE, host.Protocol == protocolADB, host.Protocol == protocolWeb:
		return host.target
	case host.Protocol == protocolRDP:
		if host.User == "" {
			return host.target
		}
		return host.User + "@" + host.target
	}
	user := state.hostSubtitle(host)
	if user == "" {
		return host.target
	}
	return user + "@" + host.target
}

// Reserve the entire port suffix before eliding a long account or address.
func fitHostCardConnection(canvas *gfx.Canvas, host Host, text string, width float32, style gfx.TextStyle) string {
	if host.Port == 0 || host.Port == host.defaultPort() {
		return canvas.FitLine(text, style.Size, style.Weight, width)
	}
	if canvas.TextWidthWeight(text, style.Size, style.Weight) <= width {
		return text
	}
	if colon := strings.LastIndexByte(text, ':'); colon >= 0 {
		port := text[colon:]
		room := width - canvas.TextWidthWeight(port, style.Size, style.Weight)
		if room > 0 {
			return canvas.FitLine(text[:colon], style.Size, style.Weight, room) + port
		}
	}
	return canvas.FitLine(text, style.Size, style.Weight, width)
}

// fitHostCardTags picks the host tags whose card pills fit whole in width, in
// order, returning both the count and the exact horizontal span they occupy.
// When the first tag pill alone exceeds width, it is shortened with an ellipsis
// so the card still shows that the host is tagged.
func fitHostCardTags(canvas *gfx.Canvas, tags string, width float32, shown *[maxHostTags]string) (int, float32) {
	pad := 2*hostCardTagPad + 1
	count, used := 0, float32(0)
	for remaining := tags; remaining != "" && count < len(shown); {
		tag, tail, found := strings.Cut(remaining, ", ")
		pill := canvas.TextWidthWeight(tag, metrics.FontSizeS, gfx.WeightMedium) + pad
		gap := float32(0)
		if count > 0 {
			gap = 5
		}
		if used+gap+pill > width {
			if count == 0 {
				if label := fitTagLabel(canvas, tag, width-pad); label != "" {
					shown[0] = label
					return 1, canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium) + pad
				}
			}
			break
		}
		shown[count] = tag
		count++
		used += gap + pill
		if !found {
			break
		}
		remaining = tail
	}
	return count, used
}
