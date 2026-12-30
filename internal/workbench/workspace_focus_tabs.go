package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
	"strconv"
)

var hitWorkspaceFocusTab = tree.Sub(shellHits, tree.Name("pane-focus-tab"))

type workspaceFocusTabLabels struct {
	title, status, label, tooltip string
	width                         float32
}

type workspaceFocusTabs struct {
	ghostDraw func(*ui.DrawContext)
	drag      workspaceFocusDrag
	bounds    [layoutcore.MaxPanes]gfx.Rect
	scroll    *ui.ScrollState
	labels    [layoutcore.MaxPanes]workspaceFocusTabLabels
	workspace layoutcore.WorkspaceID
	pane      layoutcore.PaneID
	width     float32
}

func (state *State) declareWorkspaceFocusTabs(content gfx.Rect) {
	id := state.deck.ActiveWorkspace()
	if state.focusTabs.drag.pane != 0 && !state.workspaceFocusDragValid() {
		state.focusTabs.drag = workspaceFocusDrag{}
	}
	if !state.terminalPage() || !state.deck.PaneMaximized(id) || state.borderlessActive() {
		return
	}
	frame := state.workspaceFocusTabsBounds(id, state.viewport)
	active := state.deck.ActivePane(id)
	changed := state.focusTabs.workspace != id || state.focusTabs.pane != active || state.focusTabs.width != frame.Width
	var total, left, right float32
	for index, pane := range state.panes {
		tab := state.workspaceFocusTabLabel(index, pane)
		chrome := float32(44)
		if pane.SessionID != 0 {
			chrome += barToolSize + 4 // the switch button
		}
		width := min(workspacePaneTabWidth, max(96, ui.Canvas().TextWidth(tab.label, metrics.FontSizeS)+chrome))
		if pane.ID == active {
			left, right = total, total+width
		}
		changed = changed || width != tab.width
		tab.width = width
		total += width
	}
	state.focusTabs.workspace, state.focusTabs.pane, state.focusTabs.width = id, active, frame.Width
	ui.Part("pane-focus-tabs")
	ui.Stack().Absolute().Left(frame.X).Top(frame.Y).Size(frame.Width, frame.Height).Background(state.workspaceStripGround()).Children(func() {
		ui.Slot().Absolute().Left(0).Top(0).Size(frame.Width, 1).Background(state.pal.line)
		area := ui.Scroll().Fill().Sideways().Scrollbars()
		state.focusTabs.scroll = area.ScrollState()
		state.scrollWorkspaceFocusDrag()
		if changed || area.ScrollState().ContentWidth == 0 {
			scroll := area.ScrollState()
			if left < scroll.OffsetX {
				scroll.ScrollToX(left)
			}
			if right > scroll.OffsetX+frame.Width {
				scroll.ScrollToX(right - frame.Width)
			}
		}
		area.Children(func() {
			ui.Row().Width(total).Height(workspacePaneTabsHeight).Children(func() {
				for index, pane := range state.panes {
					state.declareWorkspaceFocusTab(index, pane)
				}
			})
		})
	})
}

func (state *State) workspaceFocusTabLabel(index int, pane Pane) *workspaceFocusTabLabels {
	title, status := state.messages.LabelNewTab, ""
	if session, ok := state.sessionByIDPointer(pane.SessionID); ok {
		title = session.Title
		status, _ = state.sessionStatus(session)
	}
	cached := &state.focusTabs.labels[index]
	if cached.label == "" || cached.title != title || cached.status != status {
		cached.title, cached.status = title, status
		cached.label, cached.tooltip = strconv.Itoa(index+1)+" "+title, title+"  "+status
	}
	return cached
}

func (state *State) declareWorkspaceFocusTab(index int, pane Pane) {
	cached := &state.focusTabs.labels[index]
	label := cached.label
	fill := state.pal.surfaceHot
	border := withAlpha(state.pal.line, .9)
	if pane.Active || state.focusTabs.drag.active && state.focusTabs.drag.pane == pane.ID {
		fill = withAlpha(state.pal.accent, .12).Over(fill)
		border = withAlpha(state.pal.accent, .55)
	}
	// The switch button sits beside the tab, not inside it, so it is a control
	// of its own rather than part of the tab's name and press.
	ui.Row().Width(cached.width).Height(workspacePaneTabsHeight-4).MarginSides(2, 0, 2, 0).
		Items(ui.Center).Background(fill).Border(1, border).Radius(cornerPx(commandsChipRadius)).
		Draw(func(d *ui.DrawContext) {
			state.drawWorkspaceFocusTabDrag(d, index)
		}).Children(func() {
		ui.Row().Grow(1).MinWidth(0).FillHeight().PadX(10).Gap(6).Items(ui.Center).Radius(cornerPx(commandsChipRadius)).
			Hover(ui.Look{}.Background(withAlpha(state.pal.accent, .08).Over(fill))).
			HitWith(hitWorkspaceFocusTab.At(int(pane.ID)), label, gfx.HitOptions{Role: gfx.RoleTab, Selected: pane.Active}).
			Tooltip(cached.tooltip).Children(func() {
			ui.Text(strconv.Itoa(index + 1)).FontSize(metrics.FontSizeS).Color(state.pal.muted).Shrink(0)
			ui.Text(cached.title).FontSize(metrics.FontSizeS).Color(state.pal.text).Grow(1).MinWidth(0).Ellipsis()
			if pane.Active {
				ui.Text("●").FontSize(9).Color(state.pal.success).Shrink(0)
			}
		})
		if pane.SessionID != 0 {
			state.declareSwitchConnectionButton(hitFocusTabSwitchConnectionList.At(int(pane.SessionID))).MarginSides(0, 4, 0, 0)
		}
	})
}

func (state *State) selectWorkspaceFocusTab(pane layoutcore.PaneID, focusContent bool) {
	id := state.deck.ActiveWorkspace()
	previous := state.deck.ActivePane(id)
	if !state.deck.PaneMaximized(id) || !state.activatePane(id, pane) {
		return
	}
	if focusContent {
		state.workspaceHeaderFocusPending = state.activePaneContentFocus()
	}
	if previous != pane {
		state.save()
	}
}
