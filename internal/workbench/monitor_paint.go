package workbench

import (
	"github.com/vivaui/viva/components"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"
)

// monitorClockSteps is how many of the hand's positions a sweep shows. Each step
// repaints the whole window, so at 60 a 2 s interval kept it at 30 frames a
// second while nothing else changed.
const monitorClockSteps = 12

// monitorPageUI is what the monitor panel's page declaration leaves for its
// paint: the scroll area, and the interval control the menu hangs from.
type monitorPageUI struct {
	scroll ui.Box
}

// monitorPlacement resolves the monitor's dock placement, or its drawer bounds
// when it does not fit beside the panes.
func (state *State) monitorPlacement(size gfx.Size) (components.DockPlacement, gfx.Rect, bool) {
	workspace := state.deck.ActiveWorkspace()
	placement := state.workspaceDockPlan(workspace, size).at[sidePanelMonitor]
	if placement.Docked {
		return placement, placement.Panel, false
	}
	context, _ := state.deck.Context(workspace)
	extent := state.panelDrawerExtent(sidePanelMonitor, state.monitorPreferredWidth(context), size)
	switch state.panelEdge(sidePanelMonitor) {
	case components.DockLeft:
		return components.DockPlacement{}, gfx.Rect{X: 0, Y: 0, Width: extent, Height: size.Height}, true
	case components.DockRight:
		return components.DockPlacement{}, gfx.Rect{X: max(size.Width-extent, 0), Y: 0, Width: extent, Height: size.Height}, true
	}
	return components.DockPlacement{}, gfx.Rect{X: 0, Y: max(size.Height-extent, 0), Width: size.Width, Height: extent}, true
}

// monitorBaseBounds is the monitor's rectangle: its place beside the panes when
// it is docked, or its drawer's, which uses the whole window edge, and reports
// true then.
func (state *State) monitorBaseBounds(size gfx.Size) (gfx.Rect, bool) {
	_, bounds, drawer := state.monitorPlacement(size)
	return bounds, drawer
}

// declareIndependentMonitor declares the monitor panel in the workbench page:
// a drawer at narrow widths, otherwise a fixed region beside the panes.
func (state *State) declareIndependentMonitor() {
	if state.activeSection != sectionTerminal || !state.monitorShown(state.deck.ActiveWorkspace()) || state.sidePanelDetached(sidePanelMonitor) {
		return
	}
	size := state.viewport
	placement, base, drawer := state.monitorPlacement(size)
	if drawer {
		if activeDrawer, ok := state.activeWorkspaceDrawerPanel(size); !ok || activeDrawer != sidePanelMonitor {
			state.monitorRect = gfx.Rect{}
			return
		}
		state.monitorRect = base
		side := state.panelDrawerSide(sidePanelMonitor)
		open := true
		drawerSize := base.Width
		if side == ui.DrawerBottom {
			drawerSize = base.Height
		}
		ui.Drawer(&open, "", ui.DrawerSpec{
			Side:         side,
			Size:         drawerSize,
			NonModal:     state.aiApprovalPopupVisible(),
			InitialFocus: hitMonitorClose,
		}, func() {
			ui.Column().Fill().Draw(func(d *ui.DrawContext) {
				// The drawer's content is the panel: its own header, body and
				// footer, not the chrome and padding the drawer adds beside it.
				state.monitorRect = d.Rect
				state.paintMonitorSurface(d.Canvas, d.Rect)
			}).Children(func() {
				state.declareMonitorContent(base.Width, base.Height)
			})
		}, nil)
		if !open {
			state.after(func() { state.closeMonitor() })
		}
		return
	}
	state.monitorRect = base
	state.declareDockHandle(sidePanelMonitor, base, infoBarHeight)
	dockPanelBody(sidePanelMonitor, base).
		Draw(func(d *ui.DrawContext) {
			state.monitorRect = d.Rect
			state.paintMonitorSurfaceWithBackground(d.Canvas, d.Rect, true,
				state.wallpaperSurface(state.monitorColors().background))
		}).
		Children(func() { state.declareMonitorContent(base.Width, base.Height) })
	state.declareDockPlacement(sidePanelMonitor, state.messages.Monitor.Title, placement)
}

// monitorLabel paints a one-line label with a width-aware ellipsis.
func monitorLabel(c *gfx.Canvas, text string, b gfx.Rect, size float32, color gfx.Color, weight float32) {
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	c.Label(elide(c, text, size, weight, b.Width), b, gfx.TextStyle{Size: size, Color: color, Weight: weight})
}

// paintMonitorSurface paints the monitor's background, header band and footer
// band under its page controls.
func (state *State) paintMonitorSurface(canvas *gfx.Canvas, b gfx.Rect) {
	state.paintMonitorSurfaceWithHeader(canvas, b, true)
}

func (state *State) paintMonitorSurfaceWithHeader(canvas *gfx.Canvas, b gfx.Rect, showHeader bool) {
	state.paintMonitorSurfaceWithBackground(canvas, b, showHeader, state.monitorColors().background)
}

func (state *State) paintMonitorSurfaceWithBackground(canvas *gfx.Canvas, b gfx.Rect, showHeader bool, background gfx.Color) {
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	canvas.Fill(b, background)
	if showHeader {
		canvas.Fill(gfx.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: infoBarHeight}, state.pal.workspace)
		canvas.Fill(gfx.Rect{X: b.X, Y: b.Y + infoBarHeight - 1, Width: b.Width, Height: 1}, state.pal.line)
	}
	if monitorShowsBody(state.contextSession()) {
		// The footer band is the sections' freshness line. A panel with nothing
		// to report has no footer, as the hand-painted one returned before it.
		canvas.Fill(gfx.Rect{X: b.X, Y: b.Y + b.Height - 24, Width: b.Width, Height: 24}, state.monitorColors().background)
	}
}

// monitorShowsBody reports whether the panel shows its scrolling sections
// rather than its loading, empty, paused or unsupported state.
func monitorShowsBody(session *Session) bool {
	return session != nil && session.stats != nil &&
		session.stats.state < remoteStatsUnsupported && session.stats.panel.count > 0
}

// declareMonitorContent declares the panel's header, navigation, host
// information, scroll body and footer.
func (state *State) declareMonitorContent(width, height float32) {
	state.declareMonitorContentWithHeader(width, height, true)
}

func (state *State) declareMonitorContentWithHeader(width, height float32, showHeader bool) {
	session := state.contextSession()
	m := state.messages.Monitor
	state.monitorUI = monitorPageUI{}
	ui.Column().Fill().Children(func() {
		if showHeader {
			ui.Row().Height(infoBarHeight).PadSides(0, 10, 0, 12).Items(ui.Center).Children(func() {
				ui.Icon(lucideIcons[iconGauge]).Size(16, 16).Color(state.pal.muted).Shrink(0)
				ui.Text(m.Title).FontSize(14).Weight(gfx.WeightSemibold).Color(state.pal.text).Shrink(0).MarginLeft(7)
				if session == nil || session.stats == nil {
					ui.Spacer()
				} else {
					p := &session.stats.panel
					live := session.stats.state == remoteStatsReady
					interval := state.declareMonitorInterval(p, live)
					interval.Height(26).Shrink(0).MarginLeft(12)
					state.declareMonitorMenu(interval)
					pause, hint := uint8(iconPause), m.Pause
					if p.paused {
						pause, hint = iconPlay, m.Resume
					}
					state.declareIconButton(hitMonitorPause, pause, hint, false, iconButtonQuiet).Size(24, 24).MarginLeft(4)
					ui.Spacer()
				}
				state.declareIconButton(hitMonitorClose, iconClose, state.messages.LabelCloseTab, false, iconButtonQuiet).
					Size(24, 24).MarginLeft(6)
			})
		}
		if session == nil || session.stats == nil {
			ui.Column().Grow(1).Items(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(m.NotConnected).FontSize(13).Color(state.pal.muted)
			})
			return
		}
		p := &session.stats.panel
		system := commandSystem(session)
		p.loginsUnsupported = system == sshconn.SystemWindows || p.device
		if p.language != state.language.String() {
			state.formatMonitor(session.stats)
		}
		ui.Row().Height(monitorControlsHeight).PadSides(6, 12, 0, 12).Children(func() {
			state.declareMonitorNavigation(p, width-24)
		})
		state.declareMonitorBody(session, p, width, height)
		state.declareMonitorProcessMenu(p)
		state.declareMonitorNetworkSortMenu(p)
		state.declareMonitorProcessRowMenu(p)
		state.declareMonitorProcessDetails()
		if monitorShowsBody(session) {
			state.declareMonitorFooter(session, p)
		}
	})
}

// declareMonitorProcessSearch declares the search box the process tab carries.
// The rows it narrows are the reading already in hand: typing filters them and
// clearing the query brings them all back without asking the host again.
func (state *State) declareMonitorProcessSearch(p *monitorView) {
	m := state.messages.Monitor
	ui.Row().Height(monitorProcessSearchRow).PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
		ui.TextField(&p.procSearch, m.ProcessSearch, m.ProcessSearchPlaceholder, ui.WithID(hitMonitorProcSearch)).
			Height(28).FillWidth()
	})
}

// declareMonitorNetworkSearch declares the search box the network card carries.
// Like the process query it narrows the reading already in hand and never asks
// the host for another one.
func (state *State) declareMonitorNetworkSearch(p *monitorView) {
	m := state.messages.Monitor
	ui.Row().Height(monitorProcessSearchRow).PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
		ui.TextField(&p.networkSearch, m.NetworkSearch, m.NetworkSearchPlaceholder, ui.WithID(hitMonitorNetSearch)).
			Height(28).FillWidth()
	})
}

// declareMonitorNavigation declares the overview/processes/disks/network strip.
// Its labels come from monitorPageOptions, the same list the keyboard moves
// through, so the strip and the keys cannot disagree about the order.
func (state *State) declareMonitorNavigation(p *monitorView, width float32) {
	options := state.monitorPageOptions()
	pages := []int{0, 1, 2, 3}
	if p.device {
		// A switch has no disks or processes to page through; its interfaces
		// are the second page and the only other one.
		pages = []int{0, 3}
	}
	ui.Tabs(&p.page, pages, func(index int) string { return options[index].Label }).Size(max(width, 120), 32)
}

// declareMonitorInterval declares the refresh interval as a page button with
// the animated clock in it; its menu hangs from the same box.
func (state *State) declareMonitorInterval(p *monitorView, live bool) ui.Box {
	m := state.messages.Monitor
	hint := m.Interval
	// The interval was a ghost button: the recipe owns its hover, press and
	// focus ring, exactly as components.BeginButton drew it.
	expanded := state.monitorMenu && state.monitorMenuSession == state.activeSessionID
	button := ui.ButtonBase(hint).Height(26).PadX(4).Gap(4).Radius(radius.control).Ghost().
		HitWith(hitMonitorInterval, hint, gfx.HitOptions{Role: gfx.RoleButton, Expandable: true, Expanded: expanded, Value: p.intervalText}).
		Shrink(0)
	button.Children(func() {
		ui.Slot().Size(16, 16).Draw(func(d *ui.DrawContext) {
			state.paintMonitorRefreshClock(d.Canvas, p, d.Rect, live)
		})
		ui.Text(p.intervalText).FontSize(12).Weight(gfx.WeightMedium).Color(state.Theme().Foreground).Ellipsis().Shrink(1)
		ui.Icon(lucideIcons[iconChevronDown]).Size(11, 11).Color(state.Theme().MutedForeground).Shrink(0)
	})
	return button
}

// paintMonitorRefreshClock draws the animated hands of the interval control and
// schedules the next sweep while collection is live.
func (state *State) paintMonitorRefreshClock(c *gfx.Canvas, p *monitorView, b gfx.Rect, live bool) {
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	b = gfx.Rect{X: b.X + (b.Width-16)/2, Y: b.Y + (b.Height-16)/2, Width: 16, Height: 16}
	state.paintMonitorRefreshHands(c, p, b, live)
}

func (state *State) paintMonitorRefreshHands(c *gfx.Canvas, p *monitorView, b gfx.Rect, live bool) {
	frame := monitorRefreshFrame(c, p, live)
	theme := state.Theme()
	c.DrawIcon(remoteRefreshClock, b, theme.MutedForeground)
	c.DrawIcon(remoteRefreshHands[frame], b, theme.MutedForeground)
}

// monitorRefreshFrame is the hand position of the refresh clock, and the frame
// request that moves it on: a live sweep repaints one step at a time, an idle or
// reduced-motion one does not.
func monitorRefreshFrame(c *gfx.Canvas, p *monitorView, live bool) int {
	running := live && !p.paused && p.count > 0
	now := c.Now()
	if p.refreshReset || running != p.refreshRunning || p.refreshVersion != p.version || now < p.refreshStarted {
		p.refreshStarted, p.refreshVersion, p.refreshRunning, p.refreshReset = now, p.version, running, false
	}
	frame := 0
	if running && !c.ReduceMotion() {
		period := time.Duration(max(p.interval, 1)) * time.Second
		step := period / monitorClockSteps
		elapsed := max(now-p.refreshStarted, 0)
		frame = int(elapsed*monitorClockSteps/period) % monitorClockSteps * (len(remoteRefreshHands) / monitorClockSteps)
		c.RequestFrameIn(step - elapsed%step)
	}
	return frame
}

// declareMonitorMenu declares the interval popup from the interval control.
func (state *State) declareMonitorMenu(anchor ui.Box) {
	if !state.monitorMenu || state.monitorMenuSession != state.activeSessionID || !anchor.Valid() {
		return
	}
	session := state.contextSession()
	if session == nil || session.stats == nil {
		return
	}
	p := &session.stats.panel
	ids := [...]gfx.ID{hitMonitorEvery1, hitMonitorEvery2, hitMonitorEvery5, hitMonitorEvery10}
	open := true
	ui.Menu(anchor, &open, func(menu *ui.MenuItems) {
		for index, seconds := range monitorIntervals {
			item := menu.Item(state.messages.Monitor.IntervalLabels[index]).Chosen(p.interval == seconds)
			if item.Clicked() {
				id := ids[index]
				state.after(func() {
					state.click(id, true)
					state.invalidateDetachedPanels()
				})
			}
		}
	})
	if !open {
		state.monitorMenu = false
	}
}

// declareMonitorProcessMenu declares the process list's sort popup, hanging it
// off the control that list painted last: choosing a sort re-orders the rows the
// panel already holds, so nothing is asked of the host.
func (state *State) declareMonitorProcessMenu(p *monitorView) {
	if !p.sortMenu || p.sortAnchor.Width <= 0 {
		return
	}
	m := state.messages.Monitor
	ids := [...]gfx.ID{hitMonitorSortCPU, hitMonitorSortMemory, hitMonitorSortPID, hitMonitorSortName}
	labels := [...]string{m.SortCPU, m.SortMemory, m.SortPID, m.SortName}
	open := true
	ui.MenuAt(&open, p.sortAnchor, func(menu *ui.MenuItems) {
		for index, label := range labels {
			item := menu.Item(label).Chosen(p.procSort == index)
			if item.Clicked() {
				id := ids[index]
				state.after(func() {
					state.click(id, true)
					state.invalidateDetachedPanels()
				})
			}
		}
	})
	if !open {
		p.sortMenu = false
	}
}

// declareMonitorNetworkSortMenu declares the network list's sort popup, hanging
// it off the control its card painted last: choosing an order re-sorts the rows
// already in hand, so nothing is asked of the host.
func (state *State) declareMonitorNetworkSortMenu(p *monitorView) {
	if !p.networkSortMenu || p.networkSortAnchor.Width <= 0 {
		return
	}
	m := state.messages.Monitor
	ids := [...]gfx.ID{
		hitMonitorSortNetDefault, hitMonitorSortNetActivity, hitMonitorSortNetName, hitMonitorSortNetRx,
		hitMonitorSortNetTx, hitMonitorSortNetTotalRx, hitMonitorSortNetTotalTx,
	}
	keys := [...]int{
		networkSortDefault, networkSortActivity, networkSortName, networkSortReceive,
		networkSortSend, networkSortReceivedTotal, networkSortSentTotal,
	}
	labels := [...]string{
		m.NetworkSortDefault, m.NetworkSortActivity, m.NetworkSortName, m.NetworkSortReceive,
		m.NetworkSortSend, m.NetworkSortReceivedTotal, m.NetworkSortSentTotal,
	}
	open := true
	ui.MenuAt(&open, p.networkSortAnchor, func(menu *ui.MenuItems) {
		for index, label := range labels {
			item := menu.Item(label).Chosen(p.networkSort == keys[index])
			if item.Clicked() {
				id := ids[index]
				state.after(func() {
					state.click(id, true)
					state.invalidateDetachedPanels()
				})
			}
		}
	})
	if !open {
		p.networkSortMenu = false
	}
}

// declareMonitorBody declares the scrollable sections, or the loading, empty
// and unsupported states in their place.
func (state *State) declareMonitorBody(session *Session, p *monitorView, width, height float32) {
	m := state.messages.Monitor
	system := commandSystem(session)
	if session.stats.state >= remoteStatsUnsupported || p.count == 0 {
		message := state.remoteStatsText(session.stats)
		unsupported := !monitorSupported(system)
		if unsupported {
			message = m.UnsupportedPlatform
		}
		if p.paused {
			message = m.Paused
		}
		loading := session.stats.state == remoteStatsMeasuring && !p.paused && !unsupported
		retry := session.stats.state >= remoteStatsUnsupported && !unsupported && (!session.interactiveOnlySession() || p.device)
		ui.Column().Grow(1).Basis(0).Items(ui.Center).Justify(ui.Center).Children(func() {
			if loading {
				ui.Spinner().Size(16, 16)
			}
			line := ui.Paragraph(message, 4).FontSize(13).LineHeight(18).Width(max(width-32, 0)).
				TextCenter().Color(state.monitorColors().muted)
			if loading {
				line.MarginTop(16)
			}
			if retry {
				ui.Button(m.Retry).Hit(hitMonitorRetry, m.Retry).Secondary().MinWidth(min(width-32, 200)).Height(32).MarginTop(12)
			}
		})
		return
	}
	if p.device && session.stats.state == remoteStatsReady {
		if reason := state.deviceDiagnosticsText(session.stats.diagnostics); reason != "" {
			ui.Paragraph(reason, 4).FontSize(13).LineHeight(18).Width(max(width-24, 0)).
				MarginLeft(12).MarginTop(6).Color(state.monitorColors().muted)
		}
	}
	// The rows the list draws are the reading narrowed by the search box; it is
	// rebuilt here, once per frame, so a reading or a query that changed since
	// the last paint can never leave the card at the wrong height.
	// The box owns its text; the rows narrow from it before the page is measured,
	// so the card is never a frame too tall or too short for what it shows.
	p.procQuery = p.procSearch.Text()
	p.refilterProcesses()
	p.networkQuery = p.networkSearch.Text()
	p.refilterNetworks()
	p.contentHeight = monitorContentHeight(p, state.monitorCurrentSSHUser(session))
	scroll := ui.Scroll().Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter).
		HitWith(hitMonitorScroll, m.Title, gfx.HitOptions{Role: gfx.RoleGroup})
	if area := scroll.ScrollState(); area != nil {
		if p.scroll != p.scrollSynced {
			area.ScrollTo(p.scroll)
			p.scrollSynced = p.scroll
			ui.Canvas().RequestFrame()
		}
	}
	state.monitorUI.scroll = scroll
	scroll.Children(func() {
		if p.page == 1 {
			state.declareMonitorProcessPage(session, p)
			return
		}
		if p.page == 3 {
			state.declareMonitorNetworkPage(session, p)
			return
		}
		ui.Slot().FillWidth().Height(p.contentHeight).Draw(func(d *ui.DrawContext) {
			state.paintMonitorSections(d.Canvas, session, session.stats, d.Rect, state.monitorDrawViewport(d))
		})
	})
	scroll.DrawOver(func(d *ui.DrawContext) {
		if area := scroll.ScrollState(); area != nil {
			p.scroll = area.Offset
			p.scrollSynced = area.Offset
		}
	})
}

// monitorDrawViewport is the part of the scrolled content the window shows, in
// the on-screen coordinates the slots paint in. The scroll area's own rectangle
// is that band: the layout has already moved its children by the offset, so the
// visible rows lie between its top and its bottom whatever part of the page is
// currently drawn. Reading it from the scroll box, not from a slot, keeps the
// band right when that slot scrolls out and Viva culls its paint.
func (state *State) monitorDrawViewport(d *ui.DrawContext) gfx.Rect {
	if state.monitorUI.scroll.Valid() {
		if box := state.monitorUI.scroll.Rect(); box.Width > 0 && box.Height > 0 {
			return box
		}
	}
	return d.Rect
}

// declareMonitorProcessPage declares the process tab in the pieces it scrolls
// as: the meters, the process card, and the line that points at the tools
// window. The card is a page control — its header, its search box and its rows
// are declared together — because a text field cannot live in a painted slot.
func (state *State) declareMonitorProcessPage(session *Session, p *monitorView) {
	ui.Slot().FillWidth().Height(monitorProcessTopHeight(p)).Draw(func(d *ui.DrawContext) {
		state.paintMonitorProcessTop(d.Canvas, p, d.Rect, state.monitorDrawViewport(d))
	})
	state.declareMonitorProcessCard(p)
	ui.Slot().FillWidth().Height(monitorProcessHintHeight()).Draw(func(d *ui.DrawContext) {
		state.paintMonitorProcessHint(d.Canvas, d.Rect, state.monitorDrawViewport(d))
	})
}

// declareMonitorProcessCard declares the process card as one control: its
// surface and border, the header that opens and closes it, and — while open —
// the search box and the painted rows.
func (state *State) declareMonitorProcessCard(p *monitorView) {
	colors := state.monitorColors()
	// The painted cards around this one sit monitorInset in from the content
	// edge; a declared card has to ask for the same margin, or it is the widest
	// thing on the page.
	card := ui.Column().FillWidth().Height(monitorProcessHeight(p)).
		MarginSides(0, monitorInset, 0, monitorInset).
		Background(colors.surface).Radius(cornerPx(10)).Border(1, colors.border)
	card.Children(func() {
		ui.Slot().FillWidth().Height(32).Draw(func(d *ui.DrawContext) {
			state.paintMonitorProcessHeader(d.Canvas, p, d.Rect)
		})
		if !p.procsOpen {
			return
		}
		state.declareMonitorProcessSearch(p)
		ui.Slot().FillWidth().Height(monitorProcessRowsHeight(p)).Draw(func(d *ui.DrawContext) {
			state.paintMonitorProcessRows(d.Canvas, p, d.Rect, state.monitorDrawViewport(d))
		})
	})
}

// declareMonitorNetworkPage declares the network tab in the pieces it scrolls
// as: the traffic tile, the interfaces card (with its search box and sort
// control) and the listening-ports card. The interfaces card is declared as a
// control because a text field cannot live in a painted slot.
func (state *State) declareMonitorNetworkPage(session *Session, p *monitorView) {
	ui.Slot().FillWidth().Height(8 + 142 + monitorGap).Draw(func(d *ui.DrawContext) {
		x := d.Rect.X + monitorInset
		state.paintMonitorNetworkTile(d.Canvas, p,
			gfx.Rect{X: x, Y: d.Rect.Y + 8, Width: max(0, d.Rect.Width-2*monitorInset), Height: 142}, true)
	})
	state.declareMonitorNetworkCard(p)
	ui.Slot().FillWidth().Height(monitorGap + monitorListensHeight(p) + monitorBottomPadding).Draw(func(d *ui.DrawContext) {
		x := d.Rect.X + monitorInset
		state.paintMonitorListensCard(d.Canvas, p, session,
			gfx.Rect{X: x, Y: d.Rect.Y + monitorGap, Width: max(0, d.Rect.Width-2*monitorInset), Height: monitorListensHeight(p)},
			state.monitorDrawViewport(d))
	})
}

func (state *State) declareMonitorNetworkCard(p *monitorView) {
	colors := state.monitorColors()
	card := ui.Column().FillWidth().Height(monitorNetworkCardHeight(p)).
		MarginSides(0, monitorInset, 0, monitorInset).
		Background(colors.surface).Radius(cornerPx(10)).Border(1, colors.border)
	card.Children(func() {
		ui.Slot().FillWidth().Height(32).Draw(func(d *ui.DrawContext) {
			state.paintMonitorNetworkHeader(d.Canvas, p, d.Rect)
		})
		state.declareMonitorNetworkSearch(p)
		ui.Slot().FillWidth().Height(monitorNetworkRowsHeight(p)).Draw(func(d *ui.DrawContext) {
			state.paintMonitorNetworkRows(d.Canvas, p, d.Rect, state.monitorDrawViewport(d))
		})
	})
}

// declareMonitorFooter declares the freshness line under the body.
func (state *State) declareMonitorFooter(session *Session, p *monitorView) {
	m, colors := state.messages.Monitor, state.monitorColors()
	footer := m.Updated
	fc := colors.muted
	if p.paused {
		footer = m.Paused
		fc = state.pal.warning
	}
	if (p.detailsFailed || p.sample.CPUUnavailable || p.sample.NetworkUnavailable) && !p.paused {
		footer = m.DetailsUnavailable
	}
	// What an action did is newer than any reading: it leads the line until its
	// notice expires, then the freshness line has the footer back.
	glyph := icons.Clock3
	if p.actionStatus != "" && time.Since(p.actionAt) < monitorActionNotice {
		footer = p.actionStatus
		fc = colors.muted
		if p.actionFailed {
			fc, glyph = state.pal.danger, icons.CircleAlert
		}
	}
	ui.Row().Height(24).PadSides(0, 12, 0, 12).Gap(6).Items(ui.Center).Children(func() {
		ui.Icon(glyph).Size(12, 12).Color(fc).Shrink(0)
		ui.Text(footer).FontSize(10).Color(fc).Ellipsis()
	})
}
