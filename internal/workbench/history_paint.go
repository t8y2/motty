package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/cmdhistory"
)

// declareHistoryPanel declares the command history side panel in the workbench
// page: its header, search box, scope switch and rows, then the divider the
// user drags to size it.
func (state *State) declareHistoryPanel() {
	if !state.terminalPage() {
		return
	}
	panel := &state.history.panel
	placement := state.workspaceDockPlan(state.deck.ActiveWorkspace(), state.viewport).at[sidePanelHistory]
	if !placement.Docked || placement.Panel.Width <= 0 || placement.Panel.Height <= 0 {
		panel.bounds, panel.body = gfx.Rect{}, gfx.Rect{}
		panel.rowScope = 0
		panel.clickedRow = -1
		return
	}
	if panel.stale {
		state.loadHistoryPanel()
		panel.stale = false
	}
	if !panel.bound {
		panel.field.Bind(&panel.search)
		panel.bound = true
	}
	state.rankHistoryPanel()
	m, pal := state.messages.History, state.pal
	x, y, width, height := placement.Panel.X, placement.Panel.Y, placement.Panel.Width, placement.Panel.Height
	state.declareDockHandle(sidePanelHistory, placement.Panel, historyPanelHeader)
	ui.Part("history-panel")
	ui.Column().Absolute().Left(x).Top(y).Size(width, height).Clip().Background(state.wallpaperSurface(pal.workspace)).Children(func() {
		ui.Row().Height(historyPanelHeader).Shrink(0).FillWidth().PadSides(0, 6, 0, 12).Gap(2).Items(ui.Center).Children(func() {
			ui.Text(m.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Grow(1).MinWidth(0)
			if ui.Button(m.Close).Icon(lucideIcons[iconClose]).IconOnly().Ghost().Size(28, 28).Shrink(0).Tooltip(m.Close).Hit(hitHistoryPanelClose, m.Close).Clicked() {
				canvas := ui.Canvas()
				ui.After(func() {
					state.toggleHistoryPanel()
					canvas.RequestFocus(state.activeTerminalFocusHit())
				})
			}
		})
		ui.Row().Height(historyPanelSearch).Shrink(0).FillWidth().PadSides(0, 8, 6, 8).Gap(2).Items(ui.Center).Children(func() {
			input := ui.TextField(&panel.field, m.Title, m.Placeholder, ui.WithID(hitHistoryPanelSearch)).
				Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(28).Grow(1).MinWidth(0)
			if panel.search.String() != "" {
				input = input.Action(lucideIcons[iconClose], state.messages.SearchClear)
				if input.ActionClicked() {
					panel.field.SetText("")
					panel.rankKey = ""
				}
			}
			if input.Changed() {
				panel.rankKey = ""
			}
		})
		ui.Row().Height(historyPanelScope).Shrink(0).FillWidth().PadSides(0, 8, 6, 8).Items(ui.Center).Children(func() {
			if ui.Choice(&panel.all, historyScopeChoices[:], state.historyScopeLabel).Fill().Height(28).Changed() {
				panel.rankKey = ""
			}
		})
		panel.bounds = placement.Panel
		panel.body = gfx.Rect{
			X: x, Y: y + historyPanelHeader + historyPanelSearch + historyPanelScope,
			Width: width, Height: max(height-historyPanelHeader-historyPanelSearch-historyPanelScope, 0),
		}
		state.declareHistoryPanelBody(panel)
	})
	state.declareDockPlacement(sidePanelHistory, m.Resize, placement)
}

// declareHistoryPanelBody declares the rows, or what stands in their place while
// the history is empty or the search finds nothing.
func (state *State) declareHistoryPanelBody(panel *historyPanelState) {
	m, pal := state.messages.History, state.pal
	hostKey, hostEmpty := state.historyPanelHost()
	empty := ""
	switch {
	case !state.history.on && len(panel.entries) == 0:
		empty = m.EmptyOff
	case !panel.all && hostKey == "":
		empty = hostEmpty
	case len(panel.entries) == 0:
		empty = m.EmptyNone
	case len(panel.ranked) == 0:
		empty = m.Empty
	}
	panel.rowScope = 0
	panel.clickedRow = -1
	if empty != "" {
		ui.Column().Grow(1).FillWidth().Items(ui.Center).PadSides(16, 24, 16, 24).Children(func() {
			ui.Paragraph(empty, 4).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18).TextCenter().FillWidth()
		})
	} else {
		ui.List(&panel.list, len(panel.ranked), state.declareHistoryPanelRow).
			Grow(1).Basis(0).MinHeight(0).FillWidth().PadSides(4, 4, 4, 4).Scrollbars().Label(m.Title)
		if index, submitted := panel.list.Submitted(); submitted && index >= 0 && index < len(panel.ranked) {
			execution := panel.entries[panel.ranked[index]]
			ui.After(func() { state.focusHistoryResult(state.executeHistoryExecution(execution)) })
		}
		if panel.clickedRow >= 0 && panel.clickedRow < len(panel.ranked) {
			execution := panel.entries[panel.ranked[panel.clickedRow]]
			ui.After(func() { state.revealHistoryExecution(execution) })
		}
	}
	ui.Text(m.Hint).FontSize(metrics.FontSizeS).Color(pal.faint).LineHeight(18).Ellipsis().Shrink(0).PadSides(0, 10, 8, 10)
}

// declareHistoryPanelRow declares one run: its command above, and when and on
// which host it ran below.
func (state *State) declareHistoryPanelRow(row ui.ListRow) {
	panel := &state.history.panel
	index := row.Index
	if index < 0 || index >= len(panel.ranked) {
		return
	}
	panel.rowScope = row.ID.Scope()
	if canvas := ui.Canvas(); canvas != nil && canvas.Clicked(row.ID) {
		if info, ok := canvas.ClickInfo(); !ok || !info.DoubleClick() {
			panel.clickedRow = index
		}
	}
	execution := panel.entries[panel.ranked[index]]
	pal := state.pal
	selected := row.Selected()
	label := execution.Command + ", " + state.historyExecutionDetail(execution)
	row.Element.Height(historyPanelRow).PadX(8).Radius(radius.control).Label(label)
	if selected {
		row.Element.Background(pal.surfaceSoft)
	}
	row.Element.Children(func() {
		ui.Column().Grow(1).MinWidth(0).Justify(ui.Center).Gap(2).Children(func() {
			ui.Text(execution.Command).FontSize(metrics.FontSizeM).Color(pal.text).Ellipsis()
			ui.Text(state.historyExecutionDetail(execution)).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis()
		})
	})
	state.declareHistoryPanelRowMenu(row.Element, execution)
}

// declareHistoryPanelRowMenu gives one run its context menu: a secondary press
// opens it at the pointer and Shift+F10 opens it from the focused row, both
// through Viva's ContextMenu.
func (state *State) declareHistoryPanelRowMenu(target ui.Box, execution cmdhistory.Execution) {
	m := state.messages.History
	ui.ContextMenu(target, func(menu *ui.MenuItems) {
		if menu.Item(m.Execute).Icon(lucideIcons[iconPlay]).Clicked() {
			ui.After(func() { state.focusHistoryResult(state.executeHistoryExecution(execution)) })
		}
		if menu.Item(m.Copy).Icon(lucideIcons[iconCopy]).Clicked() {
			ui.After(func() { state.copyHistoryExecution(execution) })
		}
		if menu.Item(m.CopyToTerminal).Icon(lucideIcons[iconTerminal]).Clicked() {
			ui.After(func() { state.focusHistoryResult(state.copyHistoryExecutionToTerminal(execution)) })
		}
		menu.Separator()
		if menu.Item(m.Remove).Icon(lucideIcons[iconTrash]).Destructive().Clicked() {
			ui.After(func() { state.deleteHistoryExecution(execution) })
		}
	})
}

// historyExecutionDetail is the second line of a run row: its time and host.
func (state *State) historyExecutionDetail(execution cmdhistory.Execution) string {
	when := execution.At.Local()
	now := time.Now()
	var stamp string
	switch {
	case when.Year() == now.Year() && when.YearDay() == now.YearDay():
		stamp = when.Format("15:04:05")
	case when.Year() == now.Year():
		stamp = when.Format("01-02 15:04")
	default:
		stamp = when.Format("2006-01-02 15:04")
	}
	host := state.historyHostLabel(execution.Host)
	if host == "" {
		return stamp
	}
	return stamp + " · " + host
}
