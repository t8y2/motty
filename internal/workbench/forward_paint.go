package workbench

import (
	"fmt"
	"net"
	"strconv"

	"motty/internal/i18n"
	"motty/internal/portforward"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// forwardSectionUI is what the forwards page's declaration leaves for its paint.
type forwardSectionUI struct {
	add, empty ui.Box
	addWidth   float32
	addIcon    uint8
	condensed  bool
	// The header shows these instead of the add button while rules are checked.
	batchClear, batchStart, batchStop, batchSettings, batchDelete ui.Box
	batchClearWidth, batchStartWidth, batchStopWidth              float32
	batchSettingsWidth, batchDeleteWidth                          float32
	batchClearIcon, batchStartIcon, batchStopIcon                 uint8
	batchSettingsIcon, batchDeleteIcon                            uint8
	// listScroll is the page list's scroll area, so a long list can be moved
	// from elsewhere.
	listScroll *ui.ScrollState
	// listBox is the list's header and rows together, so a test can compare its
	// edges with the other catalog pages.
	listBox ui.Box
	// draw is the page hook that paints the empty state. It is kept so a paint
	// does not build a closure for the hook.
	draw func(*ui.DrawContext)
}

// The forward list keeps the widths its rows read at: five data columns and the
// one its row actions take at the end.
const (
	// forwardActionsWidth is the room the one button of a port's row takes;
	// forwardRuleActionsWidth is the room a rule's four buttons need.
	forwardActionsWidth     = float32(92)
	forwardRuleActionsWidth = float32(124)
	forwardStatusLeast      = float32(110)
	// forwardTreeIndent is one level of the forwards tree, which is the room
	// a branch's chevron takes: a port's columns then start under its rule's
	// instead of after them.
	forwardTreeIndent = float32(24)
	// forwardTreeGutter is the room the tree keeps at a row's end, which the
	// headings above the rows give up so their columns stay aligned.
	forwardTreeGutter = float32(8)
	// forwardPortHeadingHeight is the caption above the table an open rule's
	// ports form: shorter than a row, so the table stays compact.
	forwardPortHeadingHeight = float32(28)
	// forwardPortHeadingKeyBase keeps a heading's row key clear of the forward
	// numbers, which the tree takes half of: keys are the numbers gfx.Index
	// names, from zero to 2^31-1.
	forwardPortHeadingKeyBase = 1 << 30
	// forwardHostKeyBase keeps a host's row key clear of both: hosts carry no
	// record number either, and sit below the headings' base.
	forwardHostKeyBase = 3 << 29
	// forwardModeHelpWidth, forwardModeHelpPad and forwardModeHelpArrow size the
	// card that explains a forward type: the panel, its padding, and the SSH hop
	// drawn between its two sides.
	forwardModeHelpWidth = float32(360)
	forwardModeHelpPad   = float32(12)
	forwardModeHelpArrow = float32(40)
	// forwardModeHelpIcon and forwardModeHelpOutset size the help icon and the
	// room around it that presses it, so the pointer need not land on its pixels.
	forwardModeHelpIcon   = float32(26)
	forwardModeHelpOutset = float32(8)
	// forwardSidePad is the body's padding on each side, which the rows and
	// their headings sit inside.
	forwardSidePad = float32(18)
)

// declareForwardsWorkspace declares the forwards page in the workbench page:
// its header, its open/empty body and its footer. The button, the rows and the
// empty state's icon are painted into the slots it leaves.
func (state *State) declareForwardsWorkspace() {
	canvas := ui.Canvas()
	pal, messages := state.pal, state.messages
	state.syncForwardBrowsers()
	state.rebuildForwardRows()
	state.syncForwardList()
	selected, hasSelection := state.forwardRuleByID(state.selectedForwardID)
	// The title keeps a readable column beside the button; a card too narrow for
	// both shows the button as its icon, whose tooltip names it.
	const (
		titleLeast  = float32(220)
		gap         = float32(10)
		searchLeast = float32(120)
		searchMost  = float32(260)
	)
	bounds := state.catalogSectionBounds()
	checkedCount := state.forwardCheckedCount()
	var (
		addWidth, clearWidth, startWidth, stopWidth, settingsWidth, deleteWidth float32
		addIcon, clearIcon, startIcon, stopIcon, settingsIcon, deleteIcon       uint8
		condensed                                                               bool
	)
	deleteLabel := fmt.Sprintf("%s (%d)", messages.ForwardDeleteConfirm, checkedCount)
	if checkedCount > 0 {
		labeled := searchLeast + gap +
			toolbarButtonWidth(canvas, messages.ForwardBatchClearSelection, false) + gap +
			toolbarButtonWidth(canvas, messages.ForwardBatchStartAll, false) + gap +
			toolbarButtonWidth(canvas, messages.ForwardBatchStopAll, false) + gap +
			toolbarButtonWidth(canvas, messages.ForwardBatchSettings, false) + gap +
			toolbarButtonWidth(canvas, deleteLabel, true) + gap + titleLeast
		condensed = labeled > bounds.Width-36
		clearWidth, clearIcon = toolbarButtonLayout(canvas, messages.ForwardBatchClearSelection, 0, 0, condensed)
		startWidth, startIcon = toolbarButtonLayout(canvas, messages.ForwardBatchStartAll, 0, iconPlay, condensed)
		stopWidth, stopIcon = toolbarButtonLayout(canvas, messages.ForwardBatchStopAll, 0, iconStop, condensed)
		settingsWidth, settingsIcon = toolbarButtonLayout(canvas, messages.ForwardBatchSettings, 0, iconSliders, condensed)
		deleteWidth, deleteIcon = toolbarButtonLayout(canvas, deleteLabel, iconTrash, iconTrash, condensed)
	} else {
		labeled := searchLeast + gap + toolbarButtonWidth(canvas, messages.ForwardAdd, true) + gap + titleLeast
		condensed = labeled > bounds.Width-36
		addWidth, addIcon = toolbarButtonLayout(canvas, messages.ForwardAdd, iconPlus, iconPlus, condensed)
	}
	detailColor := pal.muted
	if selected.hasError() {
		detailColor = pal.danger
	}
	canAdd := state.sshHostCount() > 0
	view := &state.sectionBodies.forwards
	draw := view.draw
	*view = forwardSectionUI{
		addWidth: addWidth, addIcon: addIcon, condensed: condensed,
		batchClearWidth: clearWidth, batchStartWidth: startWidth, batchStopWidth: stopWidth,
		batchSettingsWidth: settingsWidth, batchDeleteWidth: deleteWidth,
		batchClearIcon: clearIcon, batchStartIcon: startIcon, batchStopIcon: stopIcon,
		batchSettingsIcon: settingsIcon, batchDeleteIcon: deleteIcon,
	}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintForwardsWorkspace(d.Canvas) }
	}
	view.draw = draw
	body := ui.Column().Fill().PadSides(12, forwardSidePad, 0, forwardSidePad)
	body.Children(func() {
		ui.Row().MinHeight(58).Gap(gap).MarginSides(0, 0, 12, 0).Items(ui.Start).Children(func() {
			ui.Column().Grow(1).Gap(3).MarginSides(4, 0, 0, 0).Children(func() {
				ui.Text(messages.ForwardTitle).FontSize(18).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis()
				description := messages.ForwardDescription
				if checkedCount > 0 {
					description = fmt.Sprintf(messages.ForwardBatchSelectedFmt, checkedCount)
				}
				state.declareCatalogDescription(description)
			})
			// The search box narrows the list to the rules naming what it holds;
			// it stays while rules are checked, so a batch can be picked from it.
			if len(state.forwards) > 0 {
				if !state.forwardSearchBound {
					state.forwardSearchField.Bind(&state.forwardSearch)
					state.forwardSearchBound = true
				}
				ui.TextField(&state.forwardSearchField, messages.NavSearch, messages.ForwardSearchPlaceholder, ui.WithID(hitForwardSearch)).
					Icon(lucideIcons[iconSearch]).Width(searchMost).MinWidth(searchLeast).Height(toolbarHeight).Shrink(1)
			}
			if checkedCount > 0 {
				view.batchClear = state.declareButtonSized(hitForwardBatchClearSelection, messages.ForwardBatchClearSelection, clearIcon, false, false, true, toolbarFont, condensed).Size(clearWidth, toolbarHeight)
				view.batchStop = state.declareButtonSized(hitForwardBatchStopAll, messages.ForwardBatchStopAll, stopIcon, false, false, true, toolbarFont, condensed).Size(stopWidth, toolbarHeight)
				view.batchStart = state.declareButtonSized(hitForwardBatchStartAll, messages.ForwardBatchStartAll, startIcon, false, false, true, toolbarFont, condensed).Size(startWidth, toolbarHeight)
				view.batchSettings = state.declareButtonSized(hitForwardBatchSettings, messages.ForwardBatchSettings, settingsIcon, false, false, true, toolbarFont, condensed).Size(settingsWidth, toolbarHeight)
				view.batchDelete = state.declareButtonSized(hitForwardBatchDelete, deleteLabel, deleteIcon, true, true, true, toolbarFont, condensed).Size(deleteWidth, toolbarHeight)
			} else {
				view.add = state.declareButtonSized(hitForwardAdd, messages.ForwardAdd, addIcon, true, false, canAdd, toolbarFont, condensed).Size(addWidth, toolbarHeight)
			}
		})
		// A running SSH browser is listed even when no forward is saved.
		if state.forwardListRows() == 0 {
			view.empty = state.reserveEmptyPage(bounds, messages.ForwardEmpty, messages.ForwardEmptySub, messages.ForwardAdd, hitForwardAdd, iconForward, canAdd)
		} else {
			state.declareForwardList(bounds)
		}
		ui.Divider().Background(pal.line)
		ui.Row().Height(50).PadSides(8, 0, 20, 0).Items(ui.Center).Children(func() {
			ui.Text(state.forwardCountText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Width(260)
			if hasSelection {
				if detail := selected.detail(); detail != "" {
					ui.Text(detail).FontSize(metrics.FontSizeS).Color(detailColor).Grow(1)
				}
			}
		})
	})
	body.Clip().DrawOver(view.draw)
}

// declareForwardList declares the forwards page's headings and rows. The rows are
// the page's list, so each one can carry the buttons that act on it; the page
// declares the headings above them.
func (state *State) declareForwardList(bounds gfx.Rect) {
	canvas, messages := ui.Canvas(), state.messages
	// A search that matched nothing leaves the page with its table, and says so
	// where the rows would be: the rules themselves are still saved.
	if len(state.forwardRows) == 0 {
		ui.Column().Grow(1).Shrink(1).MinHeight(0).Items(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
			ui.Text(messages.ForwardNoMatches).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).Ellipsis()
			ui.Text(messages.ForwardNoMatchesSub).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis()
		})
		return
	}
	state.forwardColumns = [...]components.TableColumn{
		{Width: 180}, {Width: 160}, {Width: 170}, {Width: 210}, {Width: 0}, {Width: forwardRuleActionsWidth},
	}
	state.forwardHeadings = [...]string{
		messages.ForwardColumnName, messages.ForwardColumnHost, messages.ForwardColumnListener,
		messages.ForwardColumnDestination, messages.ForwardColumnStatus, "",
	}
	components.FitTableHeadings(canvas, state.Theme(), state.forwardColumns[:], state.forwardHeadings[:])
	// The headings start where the tree puts a branch's content, and end where
	// its rows do, so a leaf row, a rule row and its ports share their columns.
	state.fitForwardColumns(bounds.Width - 2*forwardSidePad - 2*forwardTreeIndent - forwardTreeGutter)
	theme := state.Theme()
	headerHeight := components.TableHeaderHeight(theme)
	headerPad := theme.Metrics.GapItem
	listColumn := ui.Column().Grow(1).Shrink(1).MinHeight(0)
	listColumn.Children(func() {
		ui.Row().Height(headerHeight).Shrink(0).FillWidth().Gap(0).Items(ui.Center).Children(func() {
			// A host is a branch at the left and a rule is its branch, so the
			// headings start where a rule's and a port's columns do.
			ui.Slot().Width(2 * forwardTreeIndent).Height(headerHeight).Shrink(0)
			for column := range 5 {
				width := state.forwardColumns[column].Width
				if width <= 0 {
					continue
				}
				if column == 0 {
					// The heading carries the list's select-all box, in the column
					// the rows carry their own, so both line up.
					shown, checked := state.forwardVisibleChecked()
					ui.Row().Width(width).Height(headerHeight).Shrink(0).PadX(headerPad).Gap(6).Items(ui.Center).Children(func() {
						ui.Checkbox(state.pageFlag(shown > 0 && shown == checked), "").Size(16, 16).Shrink(0).
							Hit(hitForwardSelectAll, messages.ForwardSelectAll)
						ui.Text(state.forwardHeadings[column]).Weight(gfx.WeightMedium).Grow(1).Basis(0).Ellipsis()
					})
					continue
				}
				ui.Text(state.forwardHeadings[column]).Weight(gfx.WeightMedium).PadX(headerPad).Width(width).Shrink(0).Ellipsis()
			}
			ui.Slot().Width(state.forwardColumns[5].Width).Height(headerHeight).Shrink(0)
			// The tree gives its rows this much room at their end, so the
			// headings above them give it up to keep their columns aligned.
			ui.Slot().Width(forwardTreeGutter).Height(headerHeight).Shrink(0)
			ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
		})
		state.forwardTree.RowHeight = components.TableRowHeight(theme)
		state.forwardTree.Indent = forwardTreeIndent
		area := ui.Tree(&state.forwardTree, len(state.forwardRows), state.forwardTreeLabel, state.forwardTreeContent).
			Grow(1).Shrink(1).MinHeight(0).FillWidth().
			Scrollbars().ScrollbarIDs(hitForwardScrollThumb, gfx.ID{}).ScrollbarSize(catalogBarGutter).
			ScrollbarLabels(messages.ForwardListScroll, "").Label(messages.ForwardTitle)
		state.sectionBodies.forwards.listScroll = area.ScrollState()
		state.takeForwardListSelection()
	})
	state.sectionBodies.forwards.listBox = listColumn
}

// fitForwardColumns fits the list's columns to the room its card has: the
// actions keep the width their buttons need at the end, the status keeps a
// readable column, and the four data columns before them share what is left in
// proportion to the widths they read well at, so a narrow card ellipsizes its
// cells instead of cutting the status and the actions off the row.
func (state *State) fitForwardColumns(width float32) {
	width = max(width, 0)
	actions := min(forwardRuleActionsWidth, width)
	state.forwardColumns[5].Width = actions
	content := width - actions
	fixed := float32(0)
	for column := range 4 {
		fixed += state.forwardColumns[column].Width
	}
	status := content - fixed
	if status < forwardStatusLeast {
		status = min(forwardStatusLeast, content)
		if scale := min(1, (content-status)/max(fixed, 1)); scale < 1 {
			for column := range 4 {
				state.forwardColumns[column].Width *= scale
			}
		}
	}
	state.forwardColumns[4].Width = max(status, 0)
	state.fitForwardSubColumns(width)
}

// fitForwardSubColumns fits the columns of the table an open rule's ports form
// to the room those rows have: their button keeps its width, the status keeps a
// readable column, and the listener and the destination share the rest.
func (state *State) fitForwardSubColumns(width float32) {
	width = max(width, 0)
	actions := min(forwardActionsWidth, width)
	state.forwardSubColumns[3] = actions
	content := width - actions
	status := min(forwardStatusLeast, max(content, 0))
	state.forwardSubColumns[2] = status
	rest := max(content-status, 0)
	state.forwardSubColumns[0] = rest * 0.5
	state.forwardSubColumns[1] = rest * 0.5
}

// declareForwardRowContent declares what one row of the forwards tree shows: a
// rule's own cells and the buttons that act on all of its ports; under an open
// rule, the heading of its ports' own table; and one port's cells with the
// button that starts or stops it alone. Each button acts on the row it is on,
// whatever row the page has selected.
func (state *State) declareForwardRowContent(row int) {
	if row < 0 || row >= len(state.forwardRows) {
		return
	}
	view := state.forwardRows[row]
	theme := state.Theme()
	pad := theme.Metrics.GapItem
	height := state.forwardTree.RowHeight
	if view.Kind == forwardRowPortHeading {
		height = forwardPortHeadingHeight
	}
	if view.Kind == forwardRowHost {
		state.declareForwardHostCells(view, height, pad)
		return
	}
	// One inner row keeps the tree's gap out of the columns: the tree spaces its
	// children, and a row that is one child has nothing to space.
	cells := ui.Row().Grow(1).Height(height).Gap(0).Items(ui.Center)
	if view.Kind == forwardRowBrowser || view.Kind == forwardRowRule && len(view.Rule.Entries) < 2 {
		// A branch keeps the chevron's room itself; a leaf pads the same, so both
		// start their columns under the headings.
		cells = cells.PadLeft(forwardTreeIndent)
	}
	cells.Children(func() {
		switch view.Kind {
		case forwardRowPortHeading:
			state.declareForwardPortHeadingCells(pad)
		case forwardRowPort:
			state.declareForwardPortCells(view, height, pad)
		case forwardRowBrowser:
			state.declareForwardBrowserCells(view, height, pad)
		default:
			if len(view.Rule.Entries) > 1 {
				state.declareForwardRuleCells(view, height, pad)
			} else {
				state.declareForwardSingleCells(view, height, pad)
			}
		}
		if view.Kind != forwardRowPortHeading {
			ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
		}
	})
}

// declareForwardHostCells declares a host's row: the host it is, the address it
// reaches, how many rules and ports hang under it, the status across them, and
// the switch that starts or stops them all. Its rules are the rows under it, so
// it takes the host and summary columns and leaves the table's own cells empty.
func (state *State) declareForwardHostCells(view forwardRowView, height, pad float32) {
	host, messages := view.Host, state.messages
	index := -1
	for at := range state.forwardHosts {
		if state.forwardHosts[at].Key == host.Key {
			index = at
		}
	}
	summary := fmt.Sprintf(messages.ForwardRuleCountFmt, len(host.Rules), host.ports())
	address := host.Share.HostAddress
	if port := host.Share.HostPort; port != 0 && port != 22 {
		address = net.JoinHostPort(address, strconv.Itoa(int(port)))
	}
	ui.Row().Grow(1).Height(height).Gap(0).Items(ui.Center).Children(func() {
		if width := state.forwardColumns[0].Width; width > 0 {
			ui.Text(host.Label).Weight(gfx.WeightMedium).PadX(pad).Width(width).Shrink(0).Ellipsis()
		}
		if width := state.forwardColumns[1].Width; width > 0 {
			ui.Text(address).FontSize(metrics.FontSizeS).Color(state.pal.muted).PadX(pad).Width(width).Shrink(0).Ellipsis()
		}
		summaryWidth := state.forwardColumns[2].Width + state.forwardColumns[3].Width
		if summaryWidth > 0 {
			ui.Text(summary).FontSize(metrics.FontSizeS).Color(state.pal.faint).PadX(pad).Width(summaryWidth).Shrink(0).Ellipsis()
		}
		if width := state.forwardColumns[4].Width; width > 0 {
			label, color := host.badge(messages, state.pal)
			state.declareForwardBadge(label, color, width, height, pad)
		}
		state.declareForwardHostActions(host, index, height)
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(state.Theme().Border)
	})
}

// declareForwardHostActions declares a host row's single button: start every
// port under the host, or stop the ones that run.
func (state *State) declareForwardHostActions(host forwardHost, index int, height float32) {
	if width := state.forwardColumns[5].Width; width <= 0 || index < 0 {
		return
	}
	toggleIcon, toggleLabel := uint8(iconPlay), state.messages.ForwardStart
	if host.active() {
		toggleIcon, toggleLabel = iconStop, state.messages.ForwardStop
	}
	ui.Row().Width(state.forwardColumns[5].Width).Height(height).Shrink(0).
		Justify(ui.End).Items(ui.Center).PadSides(0, 10, 0, 0).Gap(2).Children(func() {
		state.declareIconButton(hitForwardHostStartStop.At(index), toggleIcon, toggleLabel, false, iconButtonQuiet).Size(24, 24)
	})
}

// declareForwardPortHeadingCells heads the table an open rule's ports form: the
// ports' columns are their own, so their names start at the left of it.
func (state *State) declareForwardPortHeadingCells(pad float32) {
	messages := state.messages
	headings := [3]string{messages.ForwardColumnListener, messages.ForwardColumnDestination, messages.ForwardColumnStatus}
	for column, heading := range headings {
		width := state.forwardSubColumns[column]
		if width <= 0 {
			continue
		}
		ui.Text(heading).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.faint).
			PadX(pad).Width(width).Shrink(0).Ellipsis()
	}
	ui.Slot().Width(state.forwardSubColumns[3]).Shrink(0)
}

// declareForwardRuleCells declares a rule's cells while its ports show under it:
// its name and host, how many ports it holds, its status across them, and the
// buttons that edit the rule, start or stop every port and remove it. The ports
// are the table under the row, so the row names their count and no single port.
func (state *State) declareForwardRuleCells(view forwardRowView, height, pad float32) {
	rule, messages := view.Rule, state.messages
	id := int(rule.primaryID())
	state.declareForwardNameCell(rule, rule.Label, height, pad)
	// The host is the row above, and the ports are the table under this one, so
	// the row names their count and keeps the host's column at its width.
	labels := [4]string{rule.Label, "", fmt.Sprintf(messages.ForwardPortsFmt, len(rule.Entries)), ""}
	for column := 1; column < len(labels); column++ {
		width := state.forwardColumns[column].Width
		if width <= 0 {
			continue
		}
		if label := labels[column]; label != "" {
			ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
			continue
		}
		ui.Slot().Width(width).Height(height).Shrink(0)
	}
	state.declareForwardStatus(rule, height, pad)
	state.declareForwardActions(rule, id, height)
}

// declareForwardNameCell declares the first column of a rule's row: the box that
// checks the rule for the batch buttons, and its name. The heading above the
// column carries the list's select-all box, so the two line up.
func (state *State) declareForwardNameCell(rule forwardRule, label string, height, pad float32) {
	width := state.forwardColumns[0].Width
	if width <= 0 {
		return
	}
	primaryID := int(rule.primaryID())
	ui.Row().Width(width).Height(height).Shrink(0).PadX(pad).Gap(6).Items(ui.Center).Children(func() {
		ui.Checkbox(state.pageFlag(state.forwardChecked[uint32(primaryID)]), "").Size(16, 16).Shrink(0).
			Hit(hitForwardRowCheckList.At(primaryID), state.messages.ForwardRowSelect)
		ui.Text(label).Grow(1).Basis(0).Ellipsis()
	})
}

// declareForwardSingleCells declares a rule of one port as the table always
// showed it: the port's listener and destination on the rule's own row.
func (state *State) declareForwardSingleCells(view forwardRowView, height, pad float32) {
	rule := view.Rule
	first := rule.primary()
	id := int(rule.primaryID())
	// The host is the row above: a rule names its own settings, not its host.
	labels := rule.cells(state.messages)
	labels[1] = ""
	state.declareForwardNameCell(rule, labels[0], height, pad)
	for column := 1; column < len(labels); column++ {
		label := labels[column]
		width := state.forwardColumns[column].Width
		if width <= 0 {
			continue
		}
		if column == 2 {
			if target := first.listenerURL(); target != "" {
				ui.Button(label).Link().TextStart().PadX(pad).Width(width).Height(height).Shrink(0).
					HitWith(hitForwardListenerLinks.At(id), label, gfx.HitOptions{Role: gfx.RoleLink, Cursor: gfx.PointerCursorHand}).
					Tooltip(target).Children(func() {
					ui.Text(label).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
				})
				continue
			}
		}
		ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
	}
	state.declareForwardStatus(rule, height, pad)
	state.declareForwardActions(rule, id, height)
}

// declareForwardPortCells declares one port under its rule, in the ports' own
// columns: its listener, its destination, its own status, and the button that
// starts or stops it alone.
func (state *State) declareForwardPortCells(view forwardRowView, height, pad float32) {
	port, messages := view.Port, state.messages
	label := port.displayListener(messages)
	if width := state.forwardSubColumns[0]; width > 0 {
		if target := port.listenerURL(); target != "" {
			ui.Button(label).Link().TextStart().PadX(pad).Width(width).Height(height).Shrink(0).
				HitWith(hitForwardListenerLinks.At(int(port.ID)), label, gfx.HitOptions{Role: gfx.RoleLink, Cursor: gfx.PointerCursorHand}).
				Tooltip(target).Children(func() {
				ui.Text(label).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
			})
		} else {
			ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
		}
	}
	if width := state.forwardSubColumns[1]; width > 0 {
		ui.Text(port.displayDestination(messages)).PadX(pad).Width(width).Shrink(0).Ellipsis()
	}
	if width := state.forwardSubColumns[2]; width > 0 {
		badge, color := port.status.badge(messages, state.pal)
		state.declareForwardBadge(badge, color, width, height, pad)
	}
	toggleIcon, toggleLabel := uint8(iconPlay), messages.ForwardStart
	if forwardRunnerActive(port) {
		toggleIcon, toggleLabel = iconStop, messages.ForwardStop
	}
	ui.Row().Width(state.forwardSubColumns[3]).Height(height).Shrink(0).
		Justify(ui.End).Items(ui.Center).PadSides(0, 10, 0, 0).Gap(2).Children(func() {
		state.declareIconButton(hitForwardPortToggle.At(int(port.ID)), toggleIcon, toggleLabel, false, iconButtonQuiet).Size(24, 24)
	})
}

// declareForwardStatus declares a rule's aggregate status badge.
func (state *State) declareForwardStatus(rule forwardRule, height, pad float32) {
	if width := state.forwardColumns[4].Width; width > 0 {
		label, color := rule.badge(state.messages, state.pal)
		state.declareForwardBadge(label, color, width, height, pad)
	}
}

func (state *State) declareForwardBadge(label string, color gfx.Color, width, height, pad float32) {
	ui.Row().Width(width).Shrink(0).PadX(pad).Items(ui.Center).Children(func() {
		ui.Badge(label).MaxWidthPercent(100).Height(22).PadX(7).PadY(0).Radius(11).
			Background(withAlpha(color, 0.14)).Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).Ellipsis().EllipsisTooltip(true)
		})
	})
}

// declareForwardActions declares a rule row's buttons: edit, start or stop every
// port, remove the rule.
func (state *State) declareForwardActions(rule forwardRule, id int, height float32) {
	messages := state.messages
	toggleIcon, toggleLabel := uint8(iconPlay), messages.ForwardStart
	if rule.active() {
		toggleIcon, toggleLabel = iconStop, messages.ForwardStop
	}
	// The actions keep clear of the hover scrollbar's lane at the row's end.
	ui.Row().Width(state.forwardColumns[5].Width).Height(height).Shrink(0).
		Justify(ui.End).Items(ui.Center).PadSides(0, 10, 0, 0).Gap(2).Children(func() {
		state.declareIconButton(hitForwardRowEditList.At(id), iconPencil, messages.ForwardEdit, false, iconButtonQuiet).Size(24, 24)
		state.declareIconButton(hitForwardCopyList.At(id), iconCopy, messages.ForwardCopyRule, false, iconButtonQuiet).Size(24, 24)
		state.declareIconButton(hitForwardRowToggleList.At(id), toggleIcon, toggleLabel, false, iconButtonQuiet).Size(24, 24)
		state.declareIconButton(hitForwardRowRemoveList.At(id), iconTrash, messages.ForwardRemove, false, iconButtonQuiet).Size(24, 24)
	})
}

func (status forwardStatus) badge(messages i18n.Messages, pal *palette) (string, gfx.Color) {
	switch status {
	case forwardHostUnavailable:
		return messages.ForwardHostUnavailable, pal.danger
	case forwardStoppedError:
		return messages.ForwardStoppedError, pal.danger
	case forwardRunningError:
		return messages.ForwardRunningError, pal.danger
	case forwardWaiting:
		return messages.ForwardWaiting, pal.warning
	case forwardStarting:
		return messages.ForwardStarting, pal.warning
	case forwardRunning:
		return messages.ForwardRunning, pal.success
	default:
		return messages.ForwardStopped, pal.muted
	}
}

// paintForwardsWorkspace paints the forwards page's empty state into the slot
// its declaration left. The rows are the page's list.
func (state *State) paintForwardsWorkspace(canvas *gfx.Canvas) {
	view := &state.sectionBodies.forwards
	if state.forwardListRows() == 0 {
		state.drawReservedEmptyPage(canvas, view.empty, iconForward)
	}
}

// forwardDialogBodyHeight is the room the editor's fields take: its shared rows,
// the port rows it shows before they scroll, the button that adds one, and the
// switches under them.
func (state *State) forwardDialogBodyHeight() float32 {
	theme := ui.PageTheme()
	editor := &state.forwardEditor
	visible := min(max(len(editor.ports), 1), forwardPortRowVisible)
	height := 4 * dialogRowHeight(theme) // name, host, type, listener address
	height += forwardPortCaptionLine + float32(visible)*forwardPortRowHeight + forwardPortAddLine + 10
	if modeUsesServerDestination(editor.mode) {
		height += dialogCheckRowHeight
		if editor.viaShell {
			height += dialogRowHeight(theme)
		}
	}
	height += 2 * dialogCheckRowHeight
	if editor.bindExposed() {
		height += 38
	}
	return withError(height, state.forwardDialogError)
}

// declareForwardDialog declares the forward editor as a dialog of the workbench
// page.
func (state *State) declareForwardDialog() {
	messages := state.messages
	dialogTitle := messages.ForwardDialogTitle
	submitLabel := messages.ForwardCreate
	if state.forwardEditor.editing {
		dialogTitle = messages.ForwardEditDialogTitle
		submitLabel = messages.ForwardSave
	}
	bodyHeight := state.forwardDialogBodyHeight()
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 620, messages.ForwardDialogDescription, bodyHeight)
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: dialogTitle, Description: messages.ForwardDialogDescription,
		Width: 620, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitForwardDialogClose, InitialFocusID: hitForwardDialogLabel,
	})
	dialog.Body(func() { state.declareForwardDialogBody() })
	dialog.Footer(func() {
		if dialogButton(messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickForwardDialog(hitForwardDialogCancel) })
		}
		if dialogButton(submitLabel, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickForwardDialog(hitForwardDialogSubmit) })
		}
	})
}

// declareForwardDialogBody lays out the forward editor: the settings every port
// of the rule shares, then its port rows, the resume box and the error line, and
// paints the fields into their slots.
func (state *State) declareForwardDialogBody() {
	editor, messages := &state.forwardEditor, state.messages
	mode := editor.mode
	b := &editor.dialogBody
	*b = forwardDialogBody{}
	rowHeight := dialogRowHeight(ui.PageTheme())
	column := ui.Column().Fill().PadSides(2, 4, 0, 4)
	column.Children(func() {
		state.declareForwardSharedField(hitForwardDialogLabel, forwardSharedLabel, messages.ForwardFieldName, "").FillWidth()
		ui.FormField(&editor.hostRow, messages.ForwardFieldHost).Height(rowHeight).Children(func() {
			choices := state.forwardHostChoices()
			ui.Combobox(&editor.hostChoice, choices, state.hostPickerName, messages.ForwardFieldHost).
				Describe(func(i int) ui.ComboboxOption { return state.hostPickerOption(choices[i]) }).
				Placeholder(messages.HostPickerSearch).Empty(messages.HostPickerNoMatches).FillWidth()
		})
		if editor.hostChoice != editor.hostID {
			state.applyForwardHostChoice(editor.hostChoice)
			editor.hostChoice = editor.hostID
		}
		modeBox := ui.Column().Height(rowHeight).Children(func() { state.declareForwardMode() })
		ui.Text(state.forwardModeSummary(mode)).FontSize(metrics.FontSizeS).Color(state.pal.muted).
			MarginSides(6, 0, 10, 2).Ellipsis()
		// The card hangs off the type section, below the switch it explains, so it
		// never covers the options the user is about to press.
		state.declareForwardModeHelp(modeBox)
		bindTitle := messages.ForwardFieldBindAddress
		if modeListensOnServer(mode) {
			bindTitle = messages.ForwardFieldServerBind
		}
		state.declareForwardSharedField(hitForwardDialogBindAddress, forwardSharedBind, bindTitle, messages.ForwardBindPlaceholder).FillWidth()
		state.declareForwardPorts()
		if editor.bindExposed() {
			ui.Wrap(messages.ForwardBindWarning).Height(38).FontSize(ui.PageTheme().Metrics.FontSizeS).
				Weight(gfx.WeightMedium).Color(state.pal.danger).MarginSides(6, 0, 0, 0)
		}
		if modeUsesServerDestination(mode) {
			_, b.viaShellHelp = state.declareDialogCheckHelp(hitForwardDialogViaShell, messages.ForwardFieldViaShell, editor.viaShell, dialogCheckGapAbove, dialogCheckGapBelow)
			if editor.viaShell {
				state.declareForwardSharedField(hitForwardDialogRelay, forwardSharedRelay, messages.ForwardFieldRelay, messages.ForwardRelayPlaceholder).FillWidth()
			}
		}
		_, b.autoStartHelp = state.declareDialogCheckHelp(hitForwardDialogAutoStart, messages.ForwardFieldAutoStart, editor.autoStart, dialogCheckGapAbove, dialogCheckGapBelow)
		_, b.resumeHelp = state.declareDialogCheckHelp(hitForwardDialogResume, messages.ForwardFieldResume, editor.resume, dialogCheckGapAbove, dialogCheckGapBelow)
		if state.forwardDialogError != "" {
			ui.Text(state.forwardDialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).MarginSides(6, 0, 0, 0)
		}
	})
	column.DrawOver(func(d *ui.DrawContext) { state.paintForwardDialogFields(d.Canvas, mode) })
}

// declareForwardPorts lays out the rule's port rows: their captions, the rows
// themselves in a scroll area that keeps the dialog's actions on screen, and the
// button that appends one.
func (state *State) declareForwardPorts() {
	editor, messages := &state.forwardEditor, state.messages
	ui.Column().FillWidth().MarginSides(0, 0, 10, 0).Children(func() {
		ui.Row().Height(forwardPortCaptionLine).FillWidth().Gap(6).Items(ui.Center).Children(func() {
			caption := func(label string, grow float32) {
				ui.Text(label).FontSize(metrics.FontSizeS).Color(state.pal.muted).Grow(grow).Basis(0).Ellipsis()
			}
			portTitle := messages.ForwardFieldLocalPort
			if modeListensOnServer(editor.mode) {
				portTitle = messages.ForwardFieldServerPort
			}
			caption(portTitle, 22)
			if editor.usesClientDestination() {
				ui.Text(messages.ForwardClientChoice).FontSize(metrics.FontSizeS).Color(state.pal.muted).Grow(66).Basis(0).Ellipsis()
			} else {
				caption(messages.ForwardFieldDestination, 44)
				caption(messages.ForwardFieldDestinationPort, 22)
			}
			ui.Slot().Width(forwardPortActionsWidth).Height(forwardPortCaptionLine)
		})
		list := ui.Scroll().MaxHeight(forwardPortRowVisible * forwardPortRowHeight).FillWidth().
			Scrollbars().ScrollbarSize(catalogBarGutter).Label(messages.ForwardPortsScroll)
		list.Children(func() {
			for index := range editor.ports {
				state.declareForwardPortRow(index)
			}
		})
		ui.Row().Height(forwardPortAddLine).Items(ui.Center).Children(func() {
			width := toolbarButtonWidth(ui.Canvas(), messages.ForwardAddPort, true)
			state.declareButtonSized(hitForwardPortAdd, messages.ForwardAddPort, iconPlus, false, false, true, toolbarFont, false).
				Size(width, toolbarHeight)
		})
	})
}

// declareForwardPortRow declares one port row: its listener port, the
// destination it reaches, and the buttons that copy it under itself or remove it.
func (state *State) declareForwardPortRow(index int) {
	editor, messages := &state.forwardEditor, state.messages
	if index < 0 || index >= len(editor.ports) {
		return
	}
	row := editor.ports[index]
	if !row.bound {
		for field := forwardPortField(0); field < forwardPortFieldCount; field++ {
			row.texts[field].Bind(row.field(field))
		}
		row.bound = true
	}
	ui.Row().Height(forwardPortRowHeight).FillWidth().Gap(6).Items(ui.Center).Children(func() {
		ui.TextField(&row.texts[forwardPortFieldLocal], messages.ForwardFieldLocalPort, messages.ForwardPortListPlaceholder, ui.WithID(hitForwardPortLocal.At(index))).
			Grow(22).Basis(0)
		if editor.usesClientDestination() {
			// The caption row above already says where clients choose their
			// destination; a row keeps its width without repeating it.
			ui.Slot().Grow(66).Basis(0)
		} else {
			placeholder := messages.ForwardDestinationPlaceholder
			if modeListensOnServer(editor.mode) {
				placeholder = messages.ForwardLocalDestinationHint
			}
			ui.TextField(&row.texts[forwardPortFieldDestination], messages.ForwardFieldDestination, placeholder, ui.WithID(hitForwardPortDestination.At(index))).
				Grow(44).Basis(0)
			ui.TextField(&row.texts[forwardPortFieldDestinationPort], messages.ForwardFieldDestinationPort, "", ui.WithID(hitForwardPortDestinationPort.At(index))).
				Grow(22).Basis(0)
		}
		state.declareIconButton(hitForwardPortDuplicate.At(index), iconCopy, messages.ForwardDuplicatePort, false, iconButtonQuiet).Size(24, 24)
		state.declareIconButton(hitForwardPortRemove.At(index), iconTrash, messages.ForwardRemovePort, len(editor.ports) <= 1, iconButtonQuiet).Size(24, 24)
	})
}

// paintForwardDialogFields paints the forward editor's help icons into the
// slots the body laid out.
func (state *State) paintForwardDialogFields(canvas *gfx.Canvas, mode portforward.Mode) {
	messages := state.messages
	b := &state.forwardEditor.dialogBody
	if modeUsesServerDestination(mode) {
		state.paintHelpIcon(canvas, hitForwardDialogViaShellHelp, messages.ForwardViaShellHelp, b.viaShellHelp.Rect())
	}
	state.paintHelpIcon(canvas, hitForwardDialogAutoStartHelp, messages.ForwardAutoStartHelp, b.autoStartHelp.Rect())
	state.paintHelpIcon(canvas, hitForwardDialogResumeHelp, messages.ForwardResumeHelp, b.resumeHelp.Rect())
}

// forwardModeChoices are the four kinds of forward the dialog offers.
var forwardModeChoices = [...]portforward.Mode{
	portforward.ModeLocal, portforward.ModeRemote, portforward.ModeSOCKS5, portforward.ModeHTTPConnect,
}

func (state *State) forwardModeLabel(mode portforward.Mode) string {
	m := state.messages
	switch mode {
	case portforward.ModeRemote:
		return m.ForwardModeRemote
	case portforward.ModeSOCKS5:
		return m.ForwardModeSOCKS5
	case portforward.ModeHTTPConnect:
		return m.ForwardModeHTTPConnect
	}
	return m.ForwardModeLocal
}

// declareForwardMode declares the forward type switch in the dialog body. It is
// a page Choice, so its arrows move between the options.
func (state *State) declareForwardMode() {
	metrics := ui.PageTheme().Metrics
	gap := metrics.GapItem / 2
	var help ui.Box
	ui.Row().Height(forwardModeHelpIcon).Gap(6).Items(ui.Center).Children(func() {
		ui.Text(state.messages.ForwardFieldType).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).LineHeight(metrics.FontSizeM + 4).Ellipsis().Shrink(1)
		help = ui.Slot().Size(forwardModeHelpIcon, forwardModeHelpIcon).Shrink(0).
			Hit(hitForwardDialogModeHelp, state.messages.ForwardModeHelpTitle).
			// The room under the icon is the switch's: its outset reaches the
			// sides and up, never down over the first option.
			HitOutset(forwardModeHelpOutset, forwardModeHelpOutset, 0, forwardModeHelpOutset)
		ui.Spacer().Grow(1)
	})
	help.DrawOver(func(d *ui.DrawContext) {
		paintIcon(d.Canvas, iconHelp, insetRect(help.Rect(), 0.14), state.pal.muted)
	})
	choice := ui.Choice(&state.forwardEditor.mode, forwardModeChoices[:], state.forwardModeLabel).Height(metrics.ControlHeight).MarginSides(gap, 0, 0, 0)
	// Any press on the switch clears a validation error, including a press on the
	// mode that is already chosen.
	if _, clicked := choice.ChosenIndex(); clicked {
		state.forwardDialogError = ""
	}
}

// forwardModeSummary is the one line under the type switch that says which side
// listens and which side is reached, so the two are never guessed from a port.
func (state *State) forwardModeSummary(mode portforward.Mode) string {
	m := state.messages
	switch mode {
	case portforward.ModeRemote:
		return m.ForwardModeSummaryRemote
	case portforward.ModeSOCKS5:
		return m.ForwardModeSummarySOCKS5
	case portforward.ModeHTTPConnect:
		return m.ForwardModeSummaryHTTPConnect
	}
	return m.ForwardModeSummaryLocal
}

// declareForwardModeHelp hangs the card that draws the chosen type: which side
// listens, which side is reached, and which fields name them. A press on the
// help icon opens it and a press anywhere else closes it, so it never depends on
// where the pointer happens to rest.
func (state *State) declareForwardModeHelp(anchor ui.Box) {
	editor := &state.forwardEditor
	open := editor.modeHelpOpen
	if !open {
		return
	}
	title, summary, _, _ := state.forwardModeHelpText(editor.mode)
	ui.Popover(anchor, &open, ui.PopoverSpec{
		Scope: hitForwardDialogModeHelpCard, DismissID: hitForwardDialogModeHelpCard, KeepOpenOnAnchor: true,
		Side: components.PopoverBottom, Align: ui.Start, Offset: 4, Width: forwardModeHelpWidth, Padding: forwardModeHelpPad,
		Title: title, Description: summary,
	}, state.declareForwardModeHelpBody)
	if !open {
		editor.modeHelpOpen = false
	}
}

// declareForwardModeHelpBody is the card's content: the type's name, the two
// sides of the rule drawn as boxes joined by the SSH hop, and what the fields
// name on each side.
func (state *State) declareForwardModeHelpBody() {
	editor, m := &state.forwardEditor, state.messages
	metrics := ui.PageTheme().Metrics
	mode := editor.mode
	title, _, client, server := state.forwardModeHelpText(mode)
	arrow := "→"
	if mode == portforward.ModeRemote {
		arrow = "←"
	}
	ui.Row().FillWidth().Gap(8).Items(ui.Center).
		HitWith(hitForwardDialogModeHelpCard, title, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
		HitOutset(forwardModeHelpPad, forwardModeHelpPad, forwardModeHelpPad, forwardModeHelpPad).Children(func() {
		state.declareForwardModeHelpBox(m.ForwardHelpThisComputer, client)
		ui.Column().Width(forwardModeHelpArrow).Items(ui.Center).Gap(2).Children(func() {
			ui.Text(arrow).FontSize(metrics.FontSizeM).Color(state.pal.text)
			ui.Text("SSH").FontSize(metrics.FontSizeS).Color(state.pal.muted)
		})
		state.declareForwardModeHelpBox(m.ForwardHelpServer, server)
	})
}

// declareForwardModeHelpBox draws one side of the rule: the machine it is on,
// over the address there that the side names.
func (state *State) declareForwardModeHelpBox(title, value string) {
	metrics := ui.PageTheme().Metrics
	ui.Column().Grow(1).Basis(0).Pad(8).Gap(2).Border(1, state.pal.line).Radius(radius.control).Children(func() {
		ui.Text(title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.text).Ellipsis()
		ui.Text(value).FontSize(metrics.FontSizeS).Color(state.pal.muted).Ellipsis()
	})
}

// forwardModeHelpText names the two sides of a type: the box on this machine,
// the box on the server, and the sentence over them that says which fields name
// which side.
func (state *State) forwardModeHelpText(mode portforward.Mode) (title, summary, client, server string) {
	m := state.messages
	switch mode {
	case portforward.ModeRemote:
		return m.ForwardFieldType + " · " + m.ForwardModeRemote, m.ForwardModeHelpRemote,
			m.ForwardHelpTarget + " 127.0.0.1:3000", m.ForwardHelpListen + " 127.0.0.1:8080"
	case portforward.ModeSOCKS5:
		return m.ForwardFieldType + " · " + m.ForwardModeSOCKS5, m.ForwardModeHelpSOCKS5,
			m.ForwardHelpListen + " 127.0.0.1:1080", m.ForwardHelpClientChoice
	case portforward.ModeHTTPConnect:
		return m.ForwardFieldType + " · " + m.ForwardModeHTTPConnect, m.ForwardModeHelpHTTPConnect,
			m.ForwardHelpListen + " 127.0.0.1:8080", m.ForwardHelpClientChoice
	}
	return m.ForwardFieldType + " · " + m.ForwardModeLocal, m.ForwardModeHelpLocal,
		m.ForwardHelpListen + " 127.0.0.1:8080", m.ForwardHelpTarget + " 10.0.2.21:5432"
}

// declareForwardSharedField declares one of the settings every port of the rule
// shares: a labelled row around a page text bound to the field's editor. The
// caller sizes the row.
func (state *State) declareForwardSharedField(id gfx.ID, field int, title, placeholder string) ui.Box {
	editor := &state.forwardEditor
	if !editor.bound[field] {
		var target *text.Editor
		switch field {
		case forwardSharedLabel:
			target = &editor.label
		case forwardSharedBind:
			target = &editor.bindAddress
		default:
			target = &editor.relay
		}
		editor.texts[field].Bind(target)
		editor.bound[field] = true
	}
	return ui.FormField(&editor.rows[field], title).Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		ui.TextField(&editor.texts[field], title, placeholder, ui.WithID(id))
	})
}
