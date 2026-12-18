package workbench

import (
	"strconv"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

const focusTabsInset = float32(6)

var (
	hitWorkspaceFocusTab = tree.Sub(shellHits, tree.Name("pane-focus-tab"))
	hitFocusTabCreate    = tree.ID(shellHits, "pane-focus-create")
	hitFocusTabAdd       = tree.ID(shellHits, "pane-focus-add")
	hitFocusTabMux       = tree.ID(shellHits, "pane-focus-mux")
	hitFocusTabSplit     = tree.ID(shellHits, "pane-focus-split")
	hitFocusTabClose     = tree.Sub(shellHits, tree.Name("pane-focus-close"))
)

type workspaceFocusTabLabels struct {
	title, status, label, tooltip string
	chord                         keymap.Chord
	width                         float32
}

type emptyTerminalHost struct {
	target savedSession
	badge  Host
}

type workspaceFocusTabs struct {
	emptyHosts map[layoutcore.WorkspaceID]*emptyTerminalHost
	ghostDraw  func(*ui.DrawContext)
	drag       workspaceFocusDrag
	bounds     [layoutcore.MaxPanes]gfx.Rect
	scroll     *ui.ScrollState
	labels     [layoutcore.MaxPanes]workspaceFocusTabLabels
	workspace  layoutcore.WorkspaceID
	pane       layoutcore.PaneID
	width      float32
}

func (state *State) rememberEmptyHost(id layoutcore.WorkspaceID, empty *emptyTerminalHost) {
	if state.focusTabs.emptyHosts == nil {
		state.focusTabs.emptyHosts = make(map[layoutcore.WorkspaceID]*emptyTerminalHost)
	}
	state.focusTabs.emptyHosts[id] = empty
}

// Remember the catalog identity, so an edited host follows its current settings
// and a deleted host cannot silently resolve to a different one at the same address.
func (session *Session) emptyTerminalTarget() savedSession {
	if session.HostID == localHostID {
		return savedSession{Local: true, LocalShell: session.host.localShell}
	}
	if id := session.savedCatalogID(); id != "" {
		return savedSession{SavedHost: true, CatalogID: id}
	}
	target := session.savedSession()
	target.WorkspaceCommand = WorkspaceCommand{}
	return target
}

func (state *State) emptyTerminalHost(target savedSession) (Host, bool) {
	var host Host
	var ok bool
	if target.SavedHost && target.CatalogID != "" {
		host, ok = state.hostByCatalogID(state.resolveMerged(target.CatalogID))
	} else {
		host, ok = state.restoreSessionHost(target)
	}
	return host, ok && !host.isWeb() && !host.isDesktop()
}

func (state *State) restoreEmptyTerminals(targets map[layoutcore.WorkspaceID]savedSession) {
	clear(state.focusTabs.emptyHosts)
	for id, target := range targets {
		panes := state.deck.Panes(id, nil)
		if len(panes) != 1 || panes[0].SessionID != 0 {
			continue
		}
		if host, ok := state.emptyTerminalHost(target); ok {
			// Merge aliases are available only during the reload that folded the hosts.
			if target.SavedHost {
				target.CatalogID = host.CatalogID
			}
			state.rememberEmptyHost(id, &emptyTerminalHost{target: target, badge: host})
		}
	}
}

func (state *State) createTerminalInEmptyTab() {
	id := state.deck.ActiveWorkspace()
	empty := state.focusTabs.emptyHosts[id]
	if !state.terminalPage() || empty == nil {
		return
	}
	host, ok := state.emptyTerminalHost(empty.target)
	if !ok {
		// A deleted host leaves the ordinary connection picker in this pane.
		delete(state.focusTabs.emptyHosts, id)
		state.pendingFocus = hitNewTabLocal
		return
	}
	state.pendingWorkspace, state.pendingPane = id, state.deck.ActivePane(id)
	if state.newHostSession(host) != nil {
		state.workspaceHeaderFocusPending = state.activePaneContentFocus()
	}
}

func (state *State) declareEmptyTerminal(width float32) {
	m, pal := state.messages, state.pal
	ui.Column().Fill().Items(ui.Center).Justify(ui.Center).Background(pal.workspace).Children(func() {
		ui.Column().Width(min(292, max(0, width-24))).Pad(18).Items(ui.Center).
			Border(1, pal.line).Radius(radius.popup).Background(pal.surface).Children(func() {
			ui.Text(m.TerminalEmptyTitle).FontSize(16).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(24)
			ui.Text(m.TerminalEmptyHint).FontSize(metrics.FontSizeM).Color(pal.muted).LineHeight(22).MarginSides(4, 0, 14, 0)
			fill := pal.success.Mix(pal.text, .12)
			ui.ButtonBase(m.TerminalCreate).Height(36).PadX(16).Gap(6).Radius(radius.control).
				Background(fill).Hover(ui.Look{}.Background(fill.Mix(pal.text, .12))).
				Focus(ui.Look{}.Ring(2, pal.focus)).HitWith(hitFocusTabCreate, m.TerminalCreate, gfx.HitOptions{Role: gfx.RoleButton}).
				Children(func() {
					ui.Icon(lucideIcons[iconPlus]).Color(pal.workspace)
					ui.Text(m.TerminalCreate).FontSize(14).Weight(gfx.WeightSemibold).Color(pal.workspace)
				})
		})
	})
}

func (state *State) declareWorkspaceFocusTabs(content gfx.Rect) {
	id := state.deck.ActiveWorkspace()
	if state.focusTabs.drag.pane != 0 && !state.workspaceFocusDragValid() {
		state.focusTabs.drag = workspaceFocusDrag{}
	}
	if !state.terminalPage() || !state.showFocusTabs(id) {
		return
	}
	frame := state.workspaceFocusTabsBounds(id, state.viewport)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	ui.Part("pane-focus-tabs")
	ui.Stack().Absolute().Left(frame.X).Top(frame.Y).Size(frame.Width, frame.Height).Background(state.workspaceStripGround()).Children(func() {
		var edge float32
		if state.terminalFocusTabsTop {
			edge = frame.Height - 1
		}
		ui.Slot().Absolute().Left(0).Top(edge).Size(frame.Width, 1).Background(state.pal.line)
		ui.Row().Fill().PadX(focusTabsInset).Items(ui.Center).Children(func() {
			state.declareFocusTabList(id, frame)
			if session != nil && state.paintsTerminalPane(session) {
				state.declareFocusTabActions(session)
				ui.Spacer()
				state.declareFocusTabStatus(session, frame.Width)
			}
		})
	})
}

func (state *State) declareFocusTabActions(session *Session) {
	disabled := len(state.panes) >= state.workspacePanes() || session.host.Address == "" || session.host.Protocol == protocolSerial
	state.declareIconButtonWithOptions(hitFocusTabAdd, iconPlus, state.messages.TerminalSessionAdd, disabled, iconButtonQuiet, 17, gfx.HitOptions{SkipFocus: true}).
		Size(26, 26).MarginSides(0, 0, 0, 4)
	if muxHost(session) {
		open := state.muxPanelVisible()
		off := !open && !muxOffered(session)
		ink := state.pal.text
		if open {
			ink = state.pal.success
		}
		if off {
			ink = state.pal.faint
		}
		ui.ButtonBase(state.messages.Mux.Title).Size(26, 26).Shrink(0).Radius(radius.control).
			Hover(ui.Look{}.Background(state.pal.surfaceHot)).
			HitWith(hitFocusTabMux, state.messages.Mux.Title, gfx.HitOptions{Role: gfx.RoleButton, Checked: open, Disabled: off, SkipFocus: true}).
			Tooltip(state.messages.Mux.Title).Children(func() {
			ui.Text("∞").FontSize(20).Color(ink)
		})
	}
	if len(state.panes) == 1 {
		state.declareIconButtonWithOptions(hitFocusTabSplit, iconColumns2, state.messages.PaneSplitHorizontal, disabled || !state.canSplitActivePane(layoutcore.Horizontal), iconButtonQuiet, 16, gfx.HitOptions{SkipFocus: true}).Size(26, 26)
	} else if !session.term.find.open {
		state.declareSessionMaximizeButton(session)
	}
}

func (state *State) declareFocusTabStatus(session *Session, width float32) {
	status, color := state.sessionStatus(session)
	if width >= 480 {
		state.declareLatencyTag(session)
	}
	if session.busy {
		ui.Spinner().Size(14, 14).Shrink(0)
	}
	if width >= 340 {
		if status == state.messages.HostStateConnected {
			color = state.pal.muted
		}
		ui.Text(status).FontSize(metrics.FontSizeS).Color(color).MaxWidth(width*.25).Ellipsis().MarginSides(0, 8, 0, 10)
	}
	state.declarePaneBroadcastPause(session)
}

func (state *State) declareFocusTabList(id layoutcore.WorkspaceID, frame gfx.Rect) {
	active := state.deck.ActivePane(id)
	changed := state.focusTabs.workspace != id || state.focusTabs.pane != active
	first, _ := state.sessionByIDPointer(state.panes[0].SessionID)
	sameHost := first != nil
	for _, pane := range state.panes[1:] {
		session, ok := state.sessionByIDPointer(pane.SessionID)
		if !ok || first == nil || session.HostID != first.HostID || session.Address != first.Address {
			sameHost = false
			break
		}
	}
	var total, left, right float32
	for index, pane := range state.panes {
		tab := state.workspaceFocusTabLabel(index, pane, sameHost)
		w := min(workspacePaneTabWidth, max(82, ui.Canvas().TextWidthWeight(tab.title, metrics.FontSizeS, gfx.WeightSemibold)+52))
		if pane.ID == active {
			left, right = total, total+w
		}
		changed = changed || w != tab.width
		tab.width = w
		total += w
	}
	area := ui.Scroll().Width(total).MinWidth(0).Shrink(1).FillHeight().Sideways().Scrollbars()
	scroll := area.ScrollState()
	state.focusTabs.scroll = scroll
	state.scrollWorkspaceFocusDrag()
	width := scroll.ViewportWidth
	if width == 0 {
		width = frame.Width
	}
	changed = changed || state.focusTabs.width != width
	state.focusTabs.workspace, state.focusTabs.pane, state.focusTabs.width = id, active, width
	if changed || scroll.ContentWidth == 0 {
		if left < scroll.OffsetX {
			scroll.ScrollToX(left)
		}
		if right > scroll.OffsetX+width {
			scroll.ScrollToX(right - width)
		}
	}
	area.Children(func() {
		ui.Row().Width(total).Height(frame.Height).Children(func() {
			for index, pane := range state.panes {
				state.declareWorkspaceFocusTab(index, pane)
			}
		})
	})
}

func (state *State) workspaceFocusTabLabel(index int, pane Pane, sameHost bool) *workspaceFocusTabLabels {
	title, status := state.messages.LabelNewTab, ""
	if session, ok := state.sessionByIDPointer(pane.SessionID); ok {
		title = session.Title
		if sameHost && !session.customTitle && session.containerCommand == "" && session.desk == nil {
			title = state.messages.IconTerminal
			if index > 0 {
				title += " " + strconv.Itoa(index)
			}
		}
		status, _ = state.sessionStatus(session)
	}
	chord := state.focusTabChord(index)
	cached := &state.focusTabs.labels[index]
	if cached.label == "" || cached.title != title || cached.status != status || cached.chord != chord {
		cached.title, cached.status, cached.chord = title, status, chord
		cached.label, cached.tooltip = title, title+"  "+status
		if chord.Valid() {
			cached.tooltip += "  " + chord.Label()
		}
	}
	return cached
}

func (state *State) declareWorkspaceFocusTab(index int, pane Pane) {
	cached := &state.focusTabs.labels[index]
	pal := state.pal
	text := pal.muted
	weight := gfx.WeightRegular
	var fill gfx.Color
	if pane.Active {
		text = pal.text
		fill = withAlpha(pal.success, .055)
		weight = gfx.WeightSemibold
	}
	if drag := state.focusTabs.drag; drag.active && drag.pane == pane.ID {
		fill = pal.surfaceSoft
	}
	ui.Row().Width(cached.width).Height(workspacePaneTabsHeight).PadSides(0, 6, 0, 12).Gap(6).Items(ui.Center).
		Background(fill).Hover(ui.Look{}.Background(withAlpha(pal.text, .08))).
		Focus(ui.Look{}.Ring(1, pal.focus)).
		HitWith(hitWorkspaceFocusTab.At(int(pane.ID)), cached.label, gfx.HitOptions{Role: gfx.RoleTab, Selected: pane.Active}).
		Tooltip(cached.tooltip).Draw(func(d *ui.DrawContext) {
		if pane.Active {
			y := d.Rect.Y
			if state.terminalFocusTabsTop {
				y += d.Rect.Height - 2
			}
			d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 6, Y: y, Width: d.Rect.Width - 12, Height: 2}, 1, pal.success)
		}
		state.drawWorkspaceFocusTabDrag(d, index)
	}).Children(func() {
		ui.Text(cached.title).FontSize(metrics.FontSizeS).Weight(weight).Color(text).Grow(1).MinWidth(0).Ellipsis()
		state.declareIconButtonWithOptions(hitFocusTabClose.At(int(pane.ID)), iconClose, state.messages.LabelCloseTab, false, iconButtonQuiet, 14, gfx.HitOptions{SkipFocus: true}).Size(20, 20)
	})
}

func (state *State) selectWorkspaceFocusTab(pane layoutcore.PaneID, focusContent bool) {
	id := state.deck.ActiveWorkspace()
	previous := state.deck.ActivePane(id)
	if !state.showFocusTabs(id) || !state.activatePane(id, pane) {
		return
	}
	if focusContent {
		state.workspaceHeaderFocusPending = state.activePaneContentFocus()
	}
	if previous != pane {
		state.save()
	}
}
