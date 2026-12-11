package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// sideDrawerPlacement resolves the unified drawer's dock placement, or its
// overlay drawer bounds when the window is too narrow to dock beside the panes.
func (state *State) sideDrawerPlacement(size gfx.Size) (components.DockPlacement, gfx.Rect, bool) {
	workspace := state.deck.ActiveWorkspace()
	placement := state.workspaceDockPlan(workspace, size).at[sidePanelDrawer]
	if placement.Docked {
		return placement, placement.Panel, false
	}
	viewport := state.visibleWorkspacePixelBounds(size)
	extent := state.panelDrawerExtent(sidePanelDrawer, state.sideDrawerPreferredWidth(viewport.Width), size)
	switch state.panelEdge(sidePanelDrawer) {
	case components.DockLeft:
		extent = min(extent, viewport.Width)
		return components.DockPlacement{}, gfx.Rect{X: viewport.X, Y: viewport.Y, Width: extent, Height: viewport.Height}, true
	case components.DockRight:
		extent = min(extent, viewport.Width)
		return components.DockPlacement{}, gfx.Rect{X: max(viewport.Right()-extent, viewport.X), Y: viewport.Y, Width: extent, Height: viewport.Height}, true
	}
	extent = min(extent, viewport.Height)
	return components.DockPlacement{}, gfx.Rect{X: viewport.X, Y: max(viewport.Bottom()-extent, viewport.Y), Width: viewport.Width, Height: extent}, true
}

// declareSideDrawer declares the unified terminal side drawer: its shared tab
// header, dock/close controls, active tool body, and dock divider or overlay.
func (state *State) declareSideDrawer(c ui.C) {
	drawer := &state.sideDrawer
	drawer.rect = gfx.Rect{}
	drawer.bodyRect = gfx.Rect{}
	drawer.docked = false
	drawer.overflowCount = 0
	drawer.overflowAnchor = ui.Box{}
	drawer.dockMenuAnchor = ui.Box{}

	if !state.sideDrawerOpen() {
		drawer.overflowOpen = false
		drawer.dockMenuOpen = false
		return
	}
	state.syncSideDrawerSession()
	size := state.viewport
	placement, base, overlay := state.sideDrawerPlacement(size)
	if base.Width <= 0 || base.Height <= 0 {
		return
	}
	activeTab := state.sideDrawerTabFor(state.deck.ActiveWorkspace())
	session := state.contextSession()
	bodyRect := gfx.Rect{
		X:      base.X,
		Y:      base.Y + infoBarHeight,
		Width:  base.Width,
		Height: max(base.Height-infoBarHeight, 0),
	}
	drawer.rect = base
	drawer.bodyRect = bodyRect

	if overlay {
		viewport := state.visibleWorkspacePixelBounds(size)
		side := state.panelDrawerSide(sidePanelDrawer)
		drawerSize := base.Width
		if side == ui.DrawerBottom {
			drawerSize = base.Height
		}
		var gap gfx.Rect
		switch side {
		case ui.DrawerLeft:
			gap = gfx.Rect{X: base.Right() - 1, Y: base.Y, Width: 1, Height: base.Height}
		case ui.DrawerRight:
			gap = gfx.Rect{X: base.X, Y: base.Y, Width: 1, Height: base.Height}
		default:
			gap = gfx.Rect{X: base.X, Y: base.Y, Width: base.Width, Height: 1}
		}
		inset := gfx.Insets{
			Top:    viewport.Y,
			Left:   viewport.X,
			Right:  max(size.Width-viewport.Right(), 0),
			Bottom: max(size.Height-viewport.Bottom(), 0),
		}
		drawer.drawerOpen = true
		spec := ui.DrawerSpec{Side: side, Size: drawerSize, Inset: inset, NonModal: true}
		if ui.Drawer(c, &drawer.drawerOpen, "", spec, func() {
			ui.Column(c).Fill().Background(state.pal.workspace).Clip().Children(func() {
				state.declareSideDrawerHeader(c, base.Width, activeTab, session)
				ui.Divider(c).Background(state.pal.line)
				state.declareSideDrawerBody(c, activeTab, bodyRect, gfx.Point{X: base.X, Y: base.Y + infoBarHeight}, session, true)
			})
			state.declareDockDivider(c, sidePanelDrawer, state.messages.SideDrawer.Resize, gap, gfx.Point{X: base.X, Y: base.Y}, false)
		}, nil) {
			c.After(state.closeSideDrawer)
		}
		state.declareSideDrawerMenus(c, activeTab)
		return
	}

	drawer.docked = true
	state.declareDockHandle(c, sidePanelDrawer, base, infoBarHeight)
	ui.Column(c).Absolute().Left(base.X).Top(base.Y).Size(base.Width, base.Height).
		Background(state.pal.workspace).Clip().
		HitWith(hitSideDrawerSurface, "", gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, SkipTab: true}).
		Children(func() {
			state.declareSideDrawerHeader(c, base.Width, activeTab, session)
			ui.Divider(c).Background(state.pal.line)
			state.declareSideDrawerBody(c, activeTab, bodyRect, gfx.Point{X: bodyRect.X, Y: bodyRect.Y}, session, false)
		})
	state.declareDockPlacement(c, sidePanelDrawer, state.messages.SideDrawer.Resize, placement)
	state.declareSideDrawerMenus(c, activeTab)
}

// declareSideDrawerHeader declares the shared top strip: tool icon tabs on the
// left (with automatic overflow into "…"), a draggable spacer in the middle,
// and dock-position + close controls on the right.
func (state *State) declareSideDrawerHeader(c ui.C, width float32, activeTab sideDrawerTab, session *Session) {
	var tabBuf [drawerTabCount]sideDrawerTab
	tabs := state.sideDrawerVisibleTabs(tabBuf[:0], session, activeTab)
	shown, overflow := fitSideDrawerTabs(tabs, activeTab, width)
	state.sideDrawer.overflowCount = len(overflow)
	for i, tab := range overflow {
		state.sideDrawer.overflowTabs[i] = tab
	}

	m := state.messages.SideDrawer
	ui.Row(c).Height(infoBarHeight-1).FillWidth().PadSides(0, 8, 0, 8).Gap(sideDrawerTabGap).Items(ui.Center).
		Background(state.pal.workspace).Children(func() {
		for _, tab := range shown {
			style := iconButtonQuiet
			if tab == activeTab {
				style = iconButtonActive
			}
			state.declareIconButton(c, hitSideDrawerTab.At(int(tab)), tab.icon(), state.sideDrawerTabLabel(tab), false, style).
				Size(sideDrawerTabButton, sideDrawerTabButton)
		}
		if len(overflow) > 0 {
			moreStyle := iconButtonQuiet
			if state.sideDrawer.overflowOpen {
				moreStyle = iconButtonActive
			}
			state.sideDrawer.overflowAnchor = state.declareIconButton(c, hitSideDrawerMore, iconEllipsis, m.MoreTabs, false, moreStyle).
				Size(sideDrawerTabButton, sideDrawerTabButton)
		}
		ui.Spacer(c)
		dockStyle := iconButtonQuiet
		if state.sideDrawer.dockMenuOpen {
			dockStyle = iconButtonActive
		}
		state.sideDrawer.dockMenuAnchor = state.declareIconButton(c, hitSideDrawerDock, iconPanelsTopLeft, m.DockPosition, false, dockStyle).
			Size(sideDrawerTabButton, sideDrawerTabButton)
		state.declareIconButton(c, hitSideDrawerClose, iconClose, m.Close, false, iconButtonQuiet).
			Size(sideDrawerTabButton, sideDrawerTabButton)
	})
}

// fitSideDrawerTabs partitions tabs into directly visible buttons and overflow
// entries for width, keeping active visible whenever possible.
func fitSideDrawerTabs(tabs []sideDrawerTab, active sideDrawerTab, width float32) (shown, overflow []sideDrawerTab) {
	const (
		padX          = float32(16)
		trailingTools = 2*(sideDrawerTabButton+sideDrawerTabGap) + 8
		slot          = sideDrawerTabButton + sideDrawerTabGap
	)
	available := width - padX - trailingTools
	maxFit := max(int((available+sideDrawerTabGap)/slot), 1)
	if len(tabs) <= maxFit {
		return tabs, nil
	}
	// Reserve one button slot for the overflow ellipsis trigger.
	maxWithMore := max(int((available-slot+sideDrawerTabGap)/slot), 1)
	if maxWithMore >= len(tabs) {
		return tabs, nil
	}
	var kept [drawerTabCount]bool
	for i := range maxWithMore {
		kept[tabs[i]] = true
	}
	if !kept[active] {
		for _, tab := range tabs {
			if tab == active {
				kept[tabs[maxWithMore-1]] = false
				kept[active] = true
				break
			}
		}
	}
	var shownBuf, overflowBuf [drawerTabCount]sideDrawerTab
	sn, on := 0, 0
	for _, tab := range tabs {
		if kept[tab] {
			shownBuf[sn] = tab
			sn++
		} else {
			overflowBuf[on] = tab
			on++
		}
	}
	return shownBuf[:sn], overflowBuf[:on]
}

// declareSideDrawerMenus declares the tab overflow menu and dock-edge menu.
func (state *State) declareSideDrawerMenus(c ui.C, activeTab sideDrawerTab) {
	drawer := &state.sideDrawer
	if drawer.overflowOpen && drawer.overflowCount > 0 && drawer.overflowAnchor.Valid() {
		open := true
		ui.Menu(c, drawer.overflowAnchor, &open, func(menu *ui.MenuItems) {
			for i := range drawer.overflowCount {
				tab := drawer.overflowTabs[i]
				item := menu.Item(state.sideDrawerTabLabel(tab)).Chosen(tab == activeTab)
				if item.Clicked() {
					chosen := tab
					c.After(func() { state.openSideDrawer(chosen) })
				}
			}
		})
		if !open {
			drawer.overflowOpen = false
		}
	}
	if drawer.dockMenuOpen && drawer.dockMenuAnchor.Valid() {
		open := true
		current := state.panelEdge(sidePanelDrawer)
		ui.Menu(c, drawer.dockMenuAnchor, &open, func(menu *ui.MenuItems) {
			for _, edge := range sideDrawerEdgeChoices {
				item := menu.Item(state.sideDrawerEdgeLabel(edge)).Chosen(edge == current)
				if item.Clicked() {
					chosen := edge
					c.After(func() {
						state.sideDrawer.dockMenuOpen = false
						state.setPanelEdge(sidePanelDrawer, chosen)
					})
				}
			}
		})
		if !open {
			drawer.dockMenuOpen = false
		}
	}
}

// declareSideDrawerBody declares the currently selected tool inside the drawer's
// body area below the tab strip.
func (state *State) declareSideDrawerBody(c ui.C, tab sideDrawerTab, bodyRect gfx.Rect, origin gfx.Point, session *Session, overlay bool) {
	if bodyRect.Width <= 0 || bodyRect.Height <= 0 {
		return
	}
	// Fill() sets Size[AxisY]=dimFill (flexBasis=0, grow=1) so tall scrollable
	// tools such as AI Assistant stay strictly bounded to bodyRect.Height rather
	// than expanding to their content's preferred height and oscillating.
	ui.Column(c).Fill().Clip().Children(func() {
		switch tab {
		case drawerTabMonitor:
			state.declareSideDrawerMonitor(c, bodyRect)
		case drawerTabFiles:
			state.declareSideDrawerFiles(c, bodyRect, origin, session, overlay)
		case drawerTabCommands:
			state.declareSideDrawerCommands(c, bodyRect)
		case drawerTabAssistant:
			state.declareSideDrawerAssistant(c, bodyRect, overlay)
		case drawerTabNotes:
			state.declareSideDrawerNotes(c, bodyRect)
		}
	})
}

func (state *State) declareSideDrawerMonitor(c ui.C, bodyRect gfx.Rect) {
	state.monitorRect = bodyRect
	ui.Column(c).Fill().Draw(func(d *ui.DrawContext) {
		state.monitorRect = d.Rect
		state.paintMonitorSurface(d.Canvas, d.Rect)
	}).Children(func() {
		state.declareMonitorContent(c, bodyRect.Width, bodyRect.Height)
	})
}

func (state *State) declareSideDrawerFiles(c ui.C, bodyRect gfx.Rect, origin gfx.Point, session *Session, overlay bool) {
	state.contextRect = gfx.Rect{}
	state.contextPanelScope = 0
	state.contextPanelMode = contextPanelNone
	state.contextPanelDocked = !overlay
	state.contextDrawerOpen = false
	if session != nil && !session.canBrowseFiles() {
		state.declareSideDrawerUnavailable(c)
		return
	}
	state.declareContextPanelBody(c, bodyRect, origin, session)
	if !overlay {
		state.contextPanelScope = tree.Sub(tree.Feature(shellPageRoot), tree.Name(contextPanelPart))
	}
	if session != nil && session.files != nil && session.files.dialog != sftpDialogNone {
		state.declareSFTPDialog(c, gfx.Rect{Width: state.viewport.Width, Height: state.viewport.Height}, session.files)
	}
}

func (state *State) declareSideDrawerCommands(c ui.C, bodyRect gfx.Rect) {
	if !state.commandsBarAvailable() {
		state.declareSideDrawerUnavailable(c)
		return
	}
	ui.Slot(c).Fill().Draw(func(d *ui.DrawContext) {
		state.paintCommandsEmbedded(d.Canvas, d.Rect)
	})
}

func (state *State) declareSideDrawerAssistant(c ui.C, bodyRect gfx.Rect, overlay bool) {
	panel := &state.ai.panel
	panel.declared = true
	panel.rect = bodyRect
	if overlay {
		panel.mode = aiPanelDrawer
	} else {
		panel.mode = aiPanelDocked
	}
	if panel.overDraw == nil {
		panel.overDraw = state.paintAIPanelOver
	}
	c.Part(aiPanelPart)
	ui.Column(c).Fill().Background(state.pal.workspace).Children(func() {
		state.declareAIPanelBody(c)
	})
}

func (state *State) declareSideDrawerNotes(c ui.C, bodyRect gfx.Rect) {
	v := state.noteSidebarState()
	n := &v.content
	state.noteTokens()
	state.noteTokensFor(&n.view)
	p := state.ensureNotePage(n, noteSurfaceSidebar)
	p.c = c
	v.bounds = bodyRect
	n.sourceBounds, n.previewBounds = gfx.Rect{}, gfx.Rect{}
	state.syncNoteSidebar()
	state.noteTreeRows(n, true)
	column := ui.Column(c).Fill()
	column.DrawOver(p.afterLayout)
	column.Children(func() {
		state.declareNoteSidebarColumn(c, n, bodyRect, bodyRect.Width)
	})
	if focus := n.view.focus; !focus.IsZero() {
		c.Canvas().RequestFocusOnce(focus)
		n.view.focus = gfx.ID{}
	}
}

func (state *State) declareSideDrawerUnavailable(c ui.C) {
	ui.Column(c).Fill().Items(ui.Center).Justify(ui.Center).PadX(16).Children(func() {
		ui.Text(c, state.messages.SideDrawer.Unavailable).FontSize(metrics.FontSizeS).Color(state.pal.muted)
	})
}

// paintSideDrawer paints the outer hairline separating a docked unified drawer
// from an adjacent toolbar rail, matching every other docked panel.
func (state *State) paintSideDrawer(canvas *gfx.Canvas) {
	if !state.sideDrawerOpen() || !state.sideDrawer.docked {
		return
	}
	state.paintPanelOuterEdge(canvas, sidePanelDrawer, state.sideDrawer.rect)
}

// clickSideDrawer handles clicks on the unified drawer's header controls.
func (state *State) clickSideDrawer(id gfx.ID) bool {
	if state.modal != modalNone || !state.sideDrawerOpen() {
		return false
	}
	switch {
	case id == hitSideDrawerClose:
		state.closeSideDrawer()
		return true
	case id == hitSideDrawerMore:
		state.sideDrawer.overflowOpen = !state.sideDrawer.overflowOpen
		state.sideDrawer.dockMenuOpen = false
		return true
	case id == hitSideDrawerDock:
		state.sideDrawer.dockMenuOpen = !state.sideDrawer.dockMenuOpen
		state.sideDrawer.overflowOpen = false
		return true
	case id.Scope() == hitSideDrawerTab:
		tab := sideDrawerTab(item(id))
		if tab < drawerTabCount {
			state.openSideDrawer(tab)
			return true
		}
	}
	return false
}
