package workbench

import (
	"fmt"
	"math"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// declarePaneEmpty renders the Termius-style empty pane state in authentic
// Motty styling: centered folder badge, concise prompt, and primary/secondary
// buttons to select a saved server or open a local folder.
func (w *sftpWindow) declarePaneEmpty(side int, bounds gfx.Rect) {
	state := w.owner
	pal, m := state.pal, state.messages.SFTPWindow
	theme := state.Theme()
	divider := state.sftpPaneDivider()
	ui.Column().Fill().Center().Pad(24).Background(state.sftpPaneListBg()).Children(func() {
		ui.Column().Width(min(300, max(bounds.Width-32, 160))).Gap(10).Items(ui.Center).Children(func() {
			ui.Row().Size(44, 44).Center().Radius(cornerPx(10)).Background(state.sftpPaneControlBg()).Border(1, divider).Children(func() {
				ui.Icon(lucideIcons[iconFolderOpen]).Size(20, 20).Color(pal.muted)
			})
			ui.Text(m.EmptyTitle).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).TextCenter()
			ui.Text(m.EmptyDescription).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).TextCenter().LineHeight(18)
			ui.Row().Gap(8).MarginSides(6, 0, 0, 0).Children(func() {
				ui.Button(m.SelectHost).Primary().Hit(sftpPaneSelectHostBtn[side], m.SelectHost)
				ui.Button(m.OpenLocal).Outline().Hit(sftpPaneOpenLocalBtn[side], m.OpenLocal)
			})
		})
	})
}

// declarePaneHostPicker renders the inline host selector inside a single pane:
// header (Back + Local files), search input, group/connected chips, and host rows.
func (w *sftpWindow) declarePaneHostPicker(side int, bounds gfx.Rect) {
	state := w.owner
	pal, m := state.pal, state.messages.SFTPWindow
	theme := state.Theme()
	pane := &w.panes[side]
	picker := &pane.picker

	// Build available group chips: All, Connected, plus distinct non-empty host groups.
	picker.groups = picker.groups[:0]
	picker.groups = append(picker.groups, sftpPickerGroupAll, sftpPickerGroupConn)
	seenGroups := make(map[string]struct{})
	for _, host := range state.hosts {
		if !host.isSSH() || host.bootTerminal() || host.ID == localHostID || host.Group == "" {
			continue
		}
		if _, ok := seenGroups[host.Group]; !ok {
			seenGroups[host.Group] = struct{}{}
			picker.groups = append(picker.groups, host.Group)
		}
	}
	// Filter hosts matching query and selected group chip.
	query := picker.searchEditor.String()
	picker.hosts = picker.hosts[:0]
	for _, host := range state.hosts {
		if state.sftpHostFilterMatch(host, query, picker.groupFilter) {
			picker.hosts = append(picker.hosts, host)
		}
	}

	divider := state.sftpPaneDivider()
	controlBg := state.sftpPaneControlBg()
	listBg := state.sftpPaneListBg()
	ui.Column().Fill().Background(listBg).Children(func() {
		// Header bar
		ui.Row().Height(40).Shrink(0).PadX(10).Gap(8).Items(ui.Center).Background(state.sftpChromeSurface()).Children(func() {
			state.declareIconButton(sftpPanePickerBack[side], iconChevronLeft, m.Back, false, iconButtonQuiet).Size(26, 26)
			ui.Text(m.SelectHost).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Grow(1)
			ui.Button(m.LocalFiles).Primary().Small().Hit(sftpPanePickerLocal[side], m.LocalFiles)
		})
		ui.Divider().Height(1).FillWidth().Background(divider)

		// Search box
		ui.Row().Shrink(0).Pad(8).Background(controlBg).Children(func() {
			if !picker.searchBound {
				picker.searchField.Bind(&picker.searchEditor)
				picker.searchBound = true
			}
			ui.TextField(&picker.searchField, m.SearchHosts, m.SearchHosts, ui.WithID(sftpPanePickerSearch[side])).
				Icon(lucideIcons[iconSearch]).Grow(1)
		})
		ui.Divider().Height(1).FillWidth().Background(divider)

		// Group filter chips wrap onto more lines when the pane is narrow so every
		// chip keeps its whole label and stays reachable.
		ui.Flow().Shrink(0).PadSides(6, 8, 6, 8).Gap(6).LineGap(6).Items(ui.Center).Background(controlBg).Children(func() {
			for index, group := range picker.groups {
				label := group
				if group == sftpPickerGroupAll {
					label = m.AllGroups
				} else if group == sftpPickerGroupConn {
					label = m.ConnectedGroup
				}
				selected := picker.groupFilter == group
				bg, fg, border := gfx.Color{}, pal.muted, divider
				if selected {
					bg, fg, border = pal.accent, pal.onAccent, pal.accent
				}
				ui.ButtonBase(label).Height(22).PadX(9).Radius(cornerPx(11)).Background(bg).Border(1, border).
					HitWith(sftpPanePickerGroupHits[side].At(index), label, gfx.HitOptions{Role: gfx.RoleButton, Selected: selected}).Children(func() {
					ui.Text(label).FontSize(theme.Metrics.FontSizeS).Color(fg).Ellipsis()
				})
			}
		})
		ui.Divider().Height(1).FillWidth().Background(divider)

		// Scrollable compact mini-card host grid (2 columns on standard panes, 1 on narrow)
		picker.badges = picker.badges[:0]
		cols := 1
		if bounds.Width >= 420 {
			cols = 2
		}
		if bounds.Width >= 740 {
			cols = 3
		}
		picker.listClip = ui.Scroll().Grow(1).Clip().AlwaysScrollbars().Pad(8).Children(func() {
			ui.Column().FillWidth().Gap(6).Children(func() {
				if len(picker.hosts) == 0 {
					ui.Column().FillWidth().Center().Pad(28).Children(func() {
						ui.Text(m.NoMatchingHosts).FontSize(theme.Metrics.FontSizeS).Color(pal.muted)
					})
					return
				}
				for start := 0; start < len(picker.hosts); start += cols {
					ui.Row().FillWidth().Gap(6).Children(func() {
						for col := range cols {
							index := start + col
							if index >= len(picker.hosts) {
								ui.Slot().Grow(1).Basis(0)
								continue
							}
							host := picker.hosts[index]
							live := state.connectedSessionForHostID(host.ID, host.linkOrigin) != nil
							rowID := sftpPanePickerHostHits[side].At(index)
							hovered := ui.Canvas().Hovered() == rowID
							baseBg := controlBg
							if hovered {
								baseBg = pal.surfaceSoft
							}
							bg := tabFill(pal, baseBg, host.Color, false)
							border := divider
							if tabColored(host.Color) {
								border = tabBorderColor(pal, host.Color, false)
							}
							displayAddr, detail := state.sftpPickerHostAddress(host)
							hint := host.Label
							if !state.hostPrivacy.enabled && detail != "" {
								hint += "\n" + detail
							}
							if host.Group != "" {
								hint += "\n" + host.Group
							}
							var badgeBox ui.Box
							ui.Row().Grow(1).Basis(0).Height(44).PadSides(5, 8, 5, 8).Gap(7).Items(ui.Center).
								Radius(cornerPx(7)).Background(bg).Border(1, border).
								HitWith(rowID, host.Label, gfx.HitOptions{Role: gfx.RoleButton, Hint: hint}).Children(func() {
								badgeBox = ui.Slot().Size(22, 22).Shrink(0)
								ui.Column().Grow(1).Shrink(1).Gap(1).Children(func() {
									ui.Row().FillWidth().Gap(4).Items(ui.Center).Children(func() {
										ui.Text(host.Label).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().Grow(1)
										if live {
											ui.Row().Shrink(0).PadSides(0, 5, 0, 5).Height(15).Items(ui.Center).Gap(3).Radius(cornerPx(4)).Background(withAlpha(pal.success, 0.14)).Children(func() {
												ui.Slot().Size(5, 5).Radius(cornerPx(3)).Background(pal.success).Shrink(0)
												ui.Text(m.ConnectedGroup).FontSize(10).Weight(gfx.WeightMedium).Color(pal.success)
											})
										} else if host.Group != "" {
											ui.Text(host.Group).FontSize(10).Color(pal.faint).MaxWidth(56).Ellipsis().Shrink(0)
										}
									})
									ui.Text(displayAddr).FontSize(11).Color(pal.muted).Ellipsis()
								})
							})
							picker.badges = append(picker.badges, sftpPickerBadge{host: host, box: badgeBox, background: bg})
						}
					})
				}
			})
		})
	})
}

// sftpPickerHostAddress formats a host picker card's connection line the same
// way session tabs do: protocol followed by the address, e.g. "SSH user@host:22".
// Privacy mode masks the whole line.
func (state *State) sftpPickerHostAddress(host Host) (display, detail string) {
	addr := state.sessionAddress(host)
	protocol := state.hostProtocolTagLabel(host)
	switch {
	case protocol != "" && addr != "":
		detail = protocol + " " + addr
	case protocol != "":
		detail = protocol
	default:
		detail = addr
	}
	if state.hostPrivacy.enabled {
		return "••••••", ""
	}
	return detail, detail
}

// subtabHost resolves the live Host metadata for a pane sub-tab so its icon,
// OS badge, color, tags, and notes stay synchronized with the host catalog and
// any borrowed live terminal session.
func (tab *sftpPaneTab) subtabHost() Host {
	if tab == nil || tab.isLocal() {
		return Host{ID: localHostID}
	}
	host := tab.session.host
	state := tab.owner.owner
	if state != nil {
		if host.linkOrigin == 0 {
			if live, ok := state.hostByID(tab.session.HostID); ok {
				if host.System != sshconn.SystemUnknown && live.System == sshconn.SystemUnknown {
					live.System = host.System
				}
				host = live
			}
		}
		if tab.sourceSessionID != 0 {
			if src, ok := state.sessionByIDPointer(tab.sourceSessionID); ok {
				if src.host.System != sshconn.SystemUnknown {
					host.System = src.host.System
				}
				if host.Color == "" && src.host.Color != "" {
					host.Color = src.host.Color
				}
			}
		}
	}
	return host
}

// subtabColor resolves the host/workspace accent color used to tint a pane
// sub-tab, matching the top-bar session tab color rules.
func (tab *sftpPaneTab) subtabColor() string {
	if tab == nil || tab.isLocal() {
		return ""
	}
	state := tab.owner.owner
	if state != nil && tab.sourceSessionID != 0 {
		for _, ws := range state.workspaceTabs {
			if sess := state.tabSession(ws); sess != nil && sess.ID == tab.sourceSessionID {
				return state.tabColor(ws)
			}
		}
	}
	return tab.subtabHost().Color
}

// subtabLight returns the connection status indicator for a remote pane sub-tab,
// using the same light kinds and palette tokens as top-bar session tabs.
func (tab *sftpPaneTab) subtabLight() (bool, lightKind, gfx.Color) {
	if tab == nil || tab.isLocal() {
		return false, lightIdle, gfx.Color{}
	}
	pal := tab.owner.owner.pal
	switch {
	case tab.pendingConnect:
		return true, lightIdle, pal.faint
	case tab.connected():
		return true, lightOn, pal.success
	case tab.connecting():
		return true, lightBusy, pal.warning
	case tab.session.failed():
		return true, lightFault, pal.danger
	default:
		return true, lightIdle, pal.faint
	}
}

// subtabHoverHint builds the multi-line hover tooltip for a pane sub-tab,
// matching top-bar session tabs (identity, current path, address, tags, notes,
// and connection status while respecting Privacy Mode).
func (tab *sftpPaneTab) subtabHoverHint() string {
	if tab == nil || tab.owner == nil || tab.owner.owner == nil {
		return ""
	}
	state := tab.owner.owner
	m := state.messages
	var lines []string
	title := tab.title()
	if !tab.isLocal() && tab.view != nil && tab.view.sudo {
		title += " · " + m.SFTPModeToggle
	}
	if title != "" {
		lines = append(lines, title)
	}
	dir := ""
	if folder := tab.folder(); folder != nil && folder.path != "" {
		dir = folder.displayFilename(folder.path)
	} else if tab.initialPath != "" {
		dir = tab.initialPath
	}
	if dir != "" {
		lines = append(lines, dir)
	}
	if !tab.isLocal() {
		liveHost := tab.subtabHost()
		probe := tab.session
		probe.host = liveHost
		if probe.Address == "" {
			probe.Address = state.sessionAddress(liveHost)
		}
		probe.tabDetailValid = false
		if detail := state.tabHoverDetail(&probe); detail != "" {
			lines = append(lines, detail)
		}
		switch {
		case tab.pendingConnect:
			lines = append(lines, m.SFTPWindow.PendingConnectHint)
		case tab.connecting():
			lines = append(lines, fmt.Sprintf(m.SFTPWindow.ConnectingFmt, tab.title()))
		case !tab.connected():
			lines = append(lines, m.SFTPWindow.Disconnected)
		}
	}
	return strings.Join(lines, "\n")
}

func (w *sftpWindow) measureSubtabWidth(canvas *gfx.Canvas, tab *sftpPaneTab) float32 {
	if tab == nil {
		return 0
	}
	if w.subtabInlineEditing(tab.id) {
		titleW := min(max(float32(math.Ceil(float64(canvas.TextWidthWeight(w.subtabInline.editor.String(), metrics.FontSizeS, gfx.WeightMedium))))+16, 88), 148)
		return 5 + 18 + 6 + titleW + 6 + 2
	}
	titleW := min(float32(math.Ceil(float64(canvas.TextWidthWeight(tab.title(), metrics.FontSizeS, gfx.WeightMedium)))), 136)
	// PadLeft(5) + badge(18+6) + title + optional lock(16) + light/gap + close(18) + PadRight(3) + border(2)
	extra := float32(4)
	if !tab.isLocal() {
		extra = 6 + 8 + 2
	}
	if tab.locked {
		extra += 16
	}
	return 5 + 18 + 6 + titleW + extra + 18 + 3 + 2
}

// declarePaneSubtabStrip renders the always-visible 34px sub-tab bar above a
// connected pane using the same visual language as top-bar session tabs (OS/
// host icon badge, host color tinting, right-side status light, hover tooltip,
// and close button), with smooth horizontal scrolling and pinned controls when
// tabs overflow.
func (w *sftpWindow) declarePaneSubtabStrip(side int, paneWidth float32) {
	state := w.owner
	pal, m := state.pal, state.messages
	pane := &w.panes[side]
	pane.subtabs = pane.subtabs[:0]
	activeTab := w.activeTabOn(side)
	canvas := ui.Canvas()

	// Measure total width of open sub-tabs to decide whether horizontal scroll
	// arrows need to appear while keeping the '+' button always pinned.
	widths := make([]float32, len(pane.tabs))
	totalW := float32(0)
	ensureID := pane.subtabEnsureTabID
	if ensureID == 0 && activeTab != nil {
		ensureID = activeTab.id
	}
	ensureStart, ensureEnd := float32(0), float32(0)
	hasEnsurePos := false
	for index, tab := range pane.tabs {
		if tab == nil || tab.closed {
			continue
		}
		if totalW > 0 {
			totalW += barGap
		}
		start := totalW
		tw := w.measureSubtabWidth(canvas, tab)
		widths[index] = tw
		totalW += tw
		if ensureID != 0 && tab.id == ensureID {
			ensureStart, ensureEnd, hasEnsurePos = start, totalW, true
		}
	}

	// Available room inside the 34px strip (PadX 8 each side + pinned '+' 24 + gap 4).
	baseAvail := max(paneWidth-16-24-4, 40)
	overflow := totalW > baseAvail
	pane.subtabOverflow = overflow
	// When overflowing, reserve room for the dropdown chevron (24) + divider (7) + gap (4).
	viewW := baseAvail
	if overflow {
		viewW = max(baseAvail-35, 40)
		pane.subtabMaxScroll = max(totalW-viewW, 0)
		if pane.subtabEnsureActive && hasEnsurePos {
			if ensureStart < pane.subtabScroll {
				pane.subtabScroll = ensureStart
			} else if ensureEnd > pane.subtabScroll+viewW {
				pane.subtabScroll = ensureEnd - viewW
			}
			pane.subtabEnsureActive = false
			pane.subtabEnsureTabID = 0
		}
		pane.subtabScroll = min(max(pane.subtabScroll, 0), pane.subtabMaxScroll)
	} else {
		pane.subtabScroll = 0
		pane.subtabMaxScroll = 0
		pane.subtabEnsureActive = false
		pane.subtabEnsureTabID = 0
		pane.subtabMenuOpen = false
		pane.subtabMenuPinned = false
		pane.subtabOverflowAnchor = ui.Box{}
		pane.subtabMenuRect = gfx.Rect{}
	}

	divider := state.sftpPaneDivider()
	pane.subtabStrip = ui.Row().Height(sftpSubtabStripHeight).FillWidth().Shrink(0).PadX(8).Gap(4).Items(ui.Center).Background(state.sftpChromeSurface()).Children(func() {
		pane.subtabClip = ui.Row().Grow(1).Shrink(1).Height(28).Items(ui.Center).Clip().Children(func() {
			firstPending := true
			for index, tab := range pane.tabs {
				if tab == nil || tab.closed {
					continue
				}
				active := activeTab != nil && tab.id == activeTab.id
				tabID := sftpPaneSubtabHits[side].At(index)
				closeID := sftpPaneSubtabCloseHits[side].At(index)
				hovered := ui.Canvas().Hovered() == tabID || ui.Canvas().Hovered() == closeID
				dropTarget := w.drag.active && w.drag.target.kind == sftpDragSubtab && w.drag.target.subtabID == tab.id

				fg := pal.muted
				fill := pal.tab
				switch {
				case active:
					fill, fg = pal.tabActive, pal.text
				case hovered:
					fill, fg = pal.tabHover, pal.text
				}
				color := tab.subtabColor()
				fill = tabFill(pal, fill, color, active)
				edge := tabBorderColor(pal, color, active)
				if dropTarget {
					fill, fg, edge = pal.surfaceHot, pal.text, pal.accent
				}

				host := tab.subtabHost()
				showLight, lKind, lColor := tab.subtabLight()
				label := tab.title()
				editing := w.subtabInlineEditing(tab.id)
				tabOptions := gfx.HitOptions{Role: gfx.RoleTab, Selected: active}
				if !editing {
					tabOptions.Hint = tab.subtabHoverHint()
				} else {
					tabOptions.SkipFocus = true
				}

				leftMargin := float32(barGap)
				if firstPending {
					leftMargin = -pane.subtabScroll
					firstPending = false
				}

				var badgeBox, titleBox, lightBox ui.Box
				draggingThis := w.subtabDrag.active && w.subtabDrag.side == side && tab.id == w.subtabDrag.tabID
				rowBox := ui.Row().Height(25).Shrink(0).MarginSides(0, 0, 0, leftMargin).PadSides(0, 3, 0, 5).Items(ui.Center).Radius(radius.item).Background(fill).Border(1, edge).
					HitWith(tabID, label, tabOptions)
				if draggingThis {
					rowBox = rowBox.Opacity(0.25)
				}
				box := rowBox.Children(func() {
					badgeBox = ui.Slot().Size(18, 18).MarginSides(0, 6, 0, 0).Shrink(0)
					if editing {
						editW := min(max(float32(math.Ceil(float64(ui.Canvas().TextWidthWeight(w.subtabInline.editor.String(), metrics.FontSizeS, gfx.WeightMedium))))+16, 88), 148)
						titleBox = ui.Slot().Size(editW, 18).MarginSides(0, 3, 0, 0).Shrink(0)
						return
					}
					ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg).LineHeight(18).MaxWidth(136).Ellipsis()
					if tab.locked {
						ui.Icon(lucideIcons[iconLock]).Size(12, 12).Shrink(0).MarginSides(0, 0, 0, 4).Color(fg)
					}
					if showLight {
						lightBox = ui.Slot().Size(8, 16).MarginSides(0, 2, 0, 6).Shrink(0)
					} else {
						ui.Slot().Size(4, 1).Shrink(0)
					}
					var closeFill gfx.Color
					if ui.Canvas().Hovered() == closeID {
						closeFill = pal.line
						if active {
							closeFill = pal.tabCloseHot
						}
					}
					closeColor := fg
					if !active && !hovered {
						closeColor = pal.faint
					}
					ui.Row().Size(18, 18).Shrink(0).Center().Radius(radius.item).Background(closeFill).
						HitWith(closeID, m.SFTPWindow.ClosePaneTab, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: m.SFTPWindow.ClosePaneTab}).Children(func() {
						ui.Icon(lucideIcons[iconClose]).Size(12, 12).Color(closeColor)
					})
				})
				pane.subtabs = append(pane.subtabs, sftpSubtabBox{
					tabID:      tab.id,
					box:        box,
					badge:      badgeBox,
					title:      titleBox,
					light:      lightBox,
					editing:    editing,
					background: fill,
					host:       host,
					showLight:  showLight,
					lightKind:  lKind,
					lightColor: lColor,
				})
			}
			if !overflow {
				state.declareIconButton(sftpPaneSubtabAdd[side], iconPlus, m.SFTPWindow.NewPaneTab, false, iconButtonQuiet).Size(24, 24).MarginSides(0, 0, 0, 4)
			}
		})
		if overflow {
			ui.Row().Shrink(0).Gap(2).Items(ui.Center).Children(func() {
				ui.Slot().Width(1).Height(14).MarginSides(0, 2, 0, 2).Background(divider)
				triggerBg, triggerFg := gfx.Color{}, pal.muted
				if pane.subtabMenuOpen {
					triggerBg, triggerFg = pal.tabActive, pal.text
				} else if ui.Canvas().Hovered() == sftpPaneSubtabOverflow[side] {
					triggerBg, triggerFg = pal.tabHover, pal.text
				}
				pane.subtabOverflowAnchor = ui.Row().Size(24, 24).Shrink(0).Center().Radius(radius.item).Background(triggerBg).
					HitWith(sftpPaneSubtabOverflow[side], fmt.Sprintf("%d", len(pane.tabs)), gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true}).
					HitOutset(4, 2, 10, 2).Children(func() {
					ui.Icon(lucideIcons[iconChevronDown]).Size(14, 14).Color(triggerFg)
				})
				state.declareIconButton(sftpPaneSubtabAdd[side], iconPlus, m.SFTPWindow.NewPaneTab, false, iconButtonQuiet).Size(24, 24)
			})
		}
	})
	ui.Divider().Height(1).FillWidth().Background(divider)
}

func (w *sftpWindow) anySubtabMenuOpen() bool {
	if w == nil {
		return false
	}
	return w.panes[0].subtabMenuOpen || w.panes[1].subtabMenuOpen
}

func (w *sftpWindow) closeSubtabMenus() bool {
	if w == nil {
		return false
	}
	closed := false
	for side := range 2 {
		if w.panes[side].subtabMenuOpen {
			w.panes[side].subtabMenuOpen = false
			w.panes[side].subtabMenuPinned = false
			w.panes[side].subtabMenuRect = gfx.Rect{}
			closed = true
		}
	}
	return closed
}

// declareSubtabOverflowPopovers declares vertical hover/click popovers for
// panes whose sub-tab strips overflow, showing every open sub-tab with its OS/
// host icon, host color tint, directory path, status light, and quick close.
func (w *sftpWindow) declareSubtabOverflowPopovers() {
	if w == nil || w.owner == nil {
		return
	}
	state := w.owner
	pal, m := state.pal, state.messages
	hovered := ui.Canvas().Hovered()
	blocked := w.anyModalOpen() || w.drag.active || w.ui.menuOpen || w.headerMenuOpen() || w.anyPlacesMenuOpen() || w.subtabContextMenu.open || w.subtabInlineActive()

	for side := range 2 {
		pane := &w.panes[side]
		if pane.mode != sftpPaneTabs || !pane.subtabOverflow || !pane.subtabOverflowAnchor.Valid() || blocked {
			pane.subtabMenuOpen = false
			pane.subtabMenuPinned = false
			pane.subtabMenuRect = gfx.Rect{}
			continue
		}
		overTrigger := hovered == sftpPaneSubtabOverflow[side]
		overMenu := hovered == sftpPaneSubtabMenuCard[side] ||
			tree.Within(hovered.Scope(), sftpPaneSubtabMenuHits[side]) ||
			tree.Within(hovered.Scope(), sftpPaneSubtabMenuCloseHits[side]) ||
			tree.Within(hovered.Scope(), sftpPaneSubtabMenuScope[side])
		if overTrigger {
			pane.subtabMenuOpen = true
			// Close the opposite pane's hover menu so at most one is open at a time.
			if other := &w.panes[1-side]; other.subtabMenuOpen && !other.subtabMenuPinned {
				other.subtabMenuOpen = false
				other.subtabMenuRect = gfx.Rect{}
			}
		} else if !pane.subtabMenuPinned && !overMenu {
			pane.subtabMenuOpen = false
			pane.subtabMenuRect = gfx.Rect{}
		}
		if !pane.subtabMenuOpen {
			continue
		}

		activeTab := w.activeTabOn(side)
		divider := state.sftpPaneDivider()
		const popoverPad = float32(6)
		const popoverWidth = float32(216)
		const rowHeight = float32(25)
		const rowGap = float32(4)
		rowCount := 0
		for _, tab := range pane.tabs {
			if tab != nil && !tab.closed {
				rowCount++
			}
		}
		listHeight := min(float32(rowCount)*rowHeight+max(float32(rowCount-1)*rowGap, 0), 300)
		spec := ui.PopoverSpec{
			Scope:            sftpPaneSubtabMenuCard[side],
			Side:             components.PopoverBottom,
			Align:            ui.End,
			Offset:           4,
			Width:            popoverWidth,
			Padding:          popoverPad,
			Margin:           8,
			NoDismiss:        !pane.subtabMenuPinned,
			KeepOpenOnAnchor: true,
		}
		if ui.Popover(pane.subtabOverflowAnchor, &pane.subtabMenuOpen, spec, func() {
			ui.Column().FillWidth().Height(listHeight).
				HitWith(sftpPaneSubtabMenuCard[side], m.SFTPWindow.Title, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
				HitOutset(popoverPad+6, popoverPad, popoverPad, popoverPad).Children(func() {
				ui.Scroll().FillWidth().Grow(1).Clip().AlwaysScrollbars().Children(func() {
					ui.Column().FillWidth().Gap(rowGap).Children(func() {
						for index, tab := range pane.tabs {
							if tab == nil || tab.closed {
								continue
							}
							active := activeTab != nil && tab.id == activeTab.id
							itemID := sftpPaneSubtabMenuHits[side].At(index)
							closeID := sftpPaneSubtabMenuCloseHits[side].At(index)
							rowHovered := ui.Canvas().Hovered() == itemID || ui.Canvas().Hovered() == closeID

							fg := pal.muted
							baseFill := pal.tab
							switch {
							case active:
								baseFill, fg = pal.tabActive, pal.text
							case rowHovered:
								baseFill, fg = pal.tabHover, pal.text
							}
							color := tab.subtabColor()
							rowFill := tabFill(pal, baseFill, color, active)
							rowBorder := divider
							if active || tabColored(color) {
								rowBorder = tabBorderColor(pal, color, active)
							}

							host := tab.subtabHost()
							showLight, lKind, lColor := tab.subtabLight()
							label := tab.title()

							ui.Row().FillWidth().Height(rowHeight).PadSides(0, 3, 0, 5).Items(ui.Center).
								Radius(radius.item).Background(rowFill).Border(1, rowBorder).
								HitWith(itemID, label, gfx.HitOptions{Role: gfx.RoleButton, Selected: active, Hint: tab.subtabHoverHint()}).Children(func() {
								ui.Slot().Size(18, 18).MarginSides(0, 6, 0, 0).Shrink(0).DrawOver(func(d *ui.DrawContext) {
									state.paintHostCatalogIcon(d.Canvas, host, d.Rect, rowFill)
								})
								ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg).LineHeight(18).Ellipsis().Grow(1)
								if tab.locked {
									ui.Icon(lucideIcons[iconLock]).Size(12, 12).Shrink(0).MarginSides(0, 0, 0, 4).Color(fg)
								}
								if showLight {
									ui.Slot().Size(8, 16).MarginSides(0, 2, 0, 6).Shrink(0).DrawOver(func(d *ui.DrawContext) {
										paintLight(d.Canvas, d.Rect.X+d.Rect.Width/2, d.Rect.Y+d.Rect.Height/2, lKind, lColor, rowFill)
									})
								} else {
									ui.Slot().Size(4, 1).Shrink(0)
								}
								var closeFill gfx.Color
								if ui.Canvas().Hovered() == closeID {
									closeFill = pal.line
									if active {
										closeFill = pal.tabCloseHot
									}
								}
								closeColor := fg
								if !active && !rowHovered {
									closeColor = pal.faint
								}
								ui.Row().Size(18, 18).Shrink(0).Center().Radius(radius.item).Background(closeFill).
									HitWith(closeID, m.SFTPWindow.ClosePaneTab, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true, Hint: m.SFTPWindow.ClosePaneTab}).Children(func() {
									ui.Icon(lucideIcons[iconClose]).Size(12, 12).Color(closeColor)
								})
							})
						}
					})
				})
			}).DrawOver(func(d *ui.DrawContext) {
				pane.subtabMenuRect = gfx.Rect{
					X:      d.Rect.X - popoverPad,
					Y:      d.Rect.Y - popoverPad,
					Width:  d.Rect.Width + 2*popoverPad,
					Height: d.Rect.Height + 2*popoverPad,
				}
			})
		}) {
			pane.subtabMenuOpen = false
			pane.subtabMenuPinned = false
			pane.subtabMenuRect = gfx.Rect{}
		}
	}
}

// paintPaneSubtabParts draws each pane sub-tab's OS/host icon badge and
// connection status light (clipped to the sub-tab viewport) as well as the
// real host icons inside the inline mini-card host picker.
func (w *sftpWindow) paintPaneSubtabParts(canvas *gfx.Canvas) {
	if w == nil || w.owner == nil {
		return
	}
	state := w.owner
	for side := range 2 {
		pane := &w.panes[side]
		if pane.mode == sftpPaneSelectHost && len(pane.picker.badges) > 0 {
			if pane.picker.listClip.Valid() {
				clipRect := pane.picker.listClip.Rect()
				if clipRect.Width > 0 && clipRect.Height > 0 {
					canvas.Clip(clipRect)
					for i := range pane.picker.badges {
						b := &pane.picker.badges[i]
						if !b.box.Valid() {
							continue
						}
						r := b.box.Rect()
						if r.Width > 0 && r.Height > 0 {
							state.paintHostCatalogIcon(canvas, b.host, r, b.background)
						}
					}
					canvas.Unclip()
				}
			}
			continue
		}
		if pane.mode != sftpPaneTabs || len(pane.subtabs) == 0 {
			continue
		}
		clipped := false
		if pane.subtabClip.Valid() {
			clipRect := pane.subtabClip.Rect()
			if clipRect.Width > 0 && clipRect.Height > 0 {
				canvas.Clip(clipRect)
				clipped = true
			}
		}
		for i := range pane.subtabs {
			item := &pane.subtabs[i]
			if !item.box.Valid() {
				continue
			}
			if w.subtabDrag.active && w.subtabDrag.side == side && item.tabID == w.subtabDrag.tabID {
				continue
			}
			tabRect := item.box.Rect()
			if tabRect.Width <= 0 || tabRect.Height <= 0 {
				continue
			}
			if item.badge.Valid() {
				badge := item.badge.Rect()
				if badge.Width > 0 && badge.Height > 0 {
					state.paintHostCatalogIcon(canvas, item.host, badge, item.background)
				}
			}
			if item.editing && item.title.Valid() {
				titleRect := item.title.Rect()
				if titleRect.Width > 0 && titleRect.Height > 0 {
					w.paintSubtabInlineField(canvas, titleRect)
				}
			}
			if item.showLight && item.light.Valid() {
				light := item.light.Rect()
				if light.Width > 0 && light.Height > 0 {
					paintLight(canvas, light.X+light.Width/2, light.Y+light.Height/2, item.lightKind, item.lightColor, item.background)
				}
			}
		}
		if clipped {
			canvas.Unclip()
		}
	}
	w.paintSubtabDragGhost(canvas)
}

// paneScreenRect returns the window-space rectangle of pane side (0 = left,
// 1 = right) derived from w.ui.body and the active split position.
func (w *sftpWindow) paneScreenRect(side int) gfx.Rect {
	body := w.ui.body
	if body.Width <= 0 || body.Height <= 0 {
		return gfx.Rect{}
	}
	leftW := w.paneSplitWidth(body.Width)
	if side == 0 {
		return gfx.Rect{X: body.X, Y: body.Y, Width: leftW, Height: body.Height}
	}
	return gfx.Rect{
		X:      body.X + leftW + sftpWindowSplitExtent,
		Y:      body.Y,
		Width:  max(body.Width-leftW-sftpWindowSplitExtent, 0),
		Height: body.Height,
	}
}

func (w *sftpWindow) cancelSubtabDrag() bool {
	if !w.subtabDrag.armed && !w.subtabDrag.active {
		return false
	}
	w.subtabDrag = sftpSubtabDrag{}
	return true
}

// subtabDragPointer handles pressing and dragging any pane sub-tab to reorder
// it within its pane (mirroring top-bar session tab drag) or move it cleanly
// to the opposite pane (including empty or host-picker panes).
func (w *sftpWindow) subtabDragPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if (w.subtabDrag.armed || w.subtabDrag.active) && (event.Kind == gfx.PointerDown || event.Kind == gfx.PointerUp) && event.Button != gfx.PointerButtonPrimary {
		dragTabID := w.subtabDrag.tabID
		w.cancelSubtabDrag()
		if hit := w.subtabHitFor(dragTabID); !hit.IsZero() {
			handled.Focus = hit
		}
		return handled, true
	}
	if event.Kind == gfx.PointerDown {
		if event.Button == gfx.PointerButtonMiddle {
			if side, tab, ok := w.subtabTargetAt(event.Target, true); ok {
				w.closeSubtabMenus()
				w.closeSubtabContextMenu()
				w.requestClosePaneTab(side, tab.id)
				return handled, true
			}
			return gfx.EventResult{}, false
		}
		if event.Button == gfx.PointerButtonSecondary {
			if side, tab, ok := w.subtabTargetAt(event.Target, true); ok {
				w.openSubtabContextMenu(side, tab.id, gfx.Point{X: event.X, Y: event.Y})
				return handled, true
			}
			return gfx.EventResult{}, false
		}
		if event.Button != gfx.PointerButtonPrimary || event.ClickCount < 1 {
			return gfx.EventResult{}, false
		}
		for side := range 2 {
			idx, ok := event.Target.In(sftpPaneSubtabHits[side])
			if !ok {
				continue
			}
			pane := &w.panes[side]
			if idx < 0 || idx >= len(pane.tabs) || pane.tabs[idx] == nil || pane.tabs[idx].closed {
				return gfx.EventResult{}, false
			}
			tab := pane.tabs[idx]
			if event.ClickCount == 2 {
				return w.handleSubtabDoubleClick(side, tab), true
			}
			rect := gfx.Rect{X: event.X - 40, Y: event.Y - 12, Width: 110, Height: 25}
			for _, item := range pane.subtabs {
				if item.tabID == tab.id && item.box.Valid() {
					rect = item.box.Rect()
					break
				}
			}
			w.cancelDrag()
			w.subtabDrag = sftpSubtabDrag{
				armed:     true,
				side:      side,
				crossSide: -1,
				tabID:     tab.id,
				startX:    event.X,
				startY:    event.Y,
				atX:       event.X,
				atY:       event.Y,
				grabX:     min(max(event.X-rect.X, 0), rect.Width),
				width:     rect.Width,
				rectY:     rect.Y,
				rectH:     rect.Height,
			}
			handled.Focus = event.Target
			return handled, true
		}
		return gfx.EventResult{}, false
	}

	if !w.subtabDrag.armed && !w.subtabDrag.active {
		return gfx.EventResult{}, false
	}

	switch event.Kind {
	case gfx.PointerMove:
		w.subtabDrag.atX, w.subtabDrag.atY = event.X, event.Y
		if !w.subtabDrag.active {
			if math.Hypot(float64(event.X-w.subtabDrag.startX), float64(event.Y-w.subtabDrag.startY)) < 6 {
				return handled, true
			}
			w.subtabDrag.active = true
			w.closeSubtabMenus()
			w.selectPaneTab(w.subtabDrag.side, w.subtabDrag.tabID)
		}

		// Detect cross-pane drop using screen-space pane bounds so dragging
		// across the split or onto an empty/picker opposite pane is seamless.
		otherSide := 1 - w.subtabDrag.side
		otherRect := w.paneScreenRect(otherSide)
		w.subtabDrag.crossSide = -1
		if otherRect.Width > 0 && event.X >= otherRect.X && event.X <= otherRect.X+otherRect.Width {
			otherPane := &w.panes[otherSide]
			if otherPane.mode != sftpPaneTabs {
				// Empty or host-picker opposite pane: whole pane accepts the drop.
				if event.Y >= otherRect.Y-24 && event.Y <= otherRect.Y+otherRect.Height {
					w.subtabDrag.crossSide = otherSide
					return handled, true
				}
			} else if event.Y >= otherRect.Y-24 && event.Y <= otherRect.Y+sftpSubtabStripHeight+48 {
				w.subtabDrag.crossSide = otherSide
				return handled, true
			}
		}

		// Same-pane live reordering as the ghost midpoint crosses sibling tabs.
		pane := &w.panes[w.subtabDrag.side]
		if pane.subtabMaxScroll > 0 && pane.subtabClip.Valid() {
			clip := pane.subtabClip.Rect()
			const edge = float32(22)
			if event.X < clip.X+edge && pane.subtabScroll > 0 {
				pane.subtabScroll = max(pane.subtabScroll-14, 0)
			} else if event.X > clip.X+clip.Width-edge && pane.subtabScroll < pane.subtabMaxScroll {
				pane.subtabScroll = min(pane.subtabScroll+14, pane.subtabMaxScroll)
			}
		}

		curIdx := -1
		for i, tab := range pane.tabs {
			if tab != nil && tab.id == w.subtabDrag.tabID {
				curIdx = i
				break
			}
		}
		if curIdx < 0 || len(pane.tabs) < 2 {
			return handled, true
		}
		boxOf := func(tabID uint64) (gfx.Rect, bool) {
			for _, item := range pane.subtabs {
				if item.tabID == tabID && item.box.Valid() {
					return item.box.Rect(), true
				}
			}
			return gfx.Rect{}, false
		}
		ghostCenter := event.X - w.subtabDrag.grabX + w.subtabDrag.width/2
		if curIdx > 0 {
			if prevRect, ok := boxOf(pane.tabs[curIdx-1].id); ok && ghostCenter < prevRect.X+prevRect.Width/2 {
				pane.tabs[curIdx], pane.tabs[curIdx-1] = pane.tabs[curIdx-1], pane.tabs[curIdx]
				w.subtabDrag.moved = true
				if hit := w.subtabHitFor(w.subtabDrag.tabID); !hit.IsZero() {
					handled.Focus = hit
				}
				return handled, true
			}
		}
		if curIdx < len(pane.tabs)-1 {
			if nextRect, ok := boxOf(pane.tabs[curIdx+1].id); ok && ghostCenter > nextRect.X+nextRect.Width/2 {
				pane.tabs[curIdx], pane.tabs[curIdx+1] = pane.tabs[curIdx+1], pane.tabs[curIdx]
				w.subtabDrag.moved = true
				if hit := w.subtabHitFor(w.subtabDrag.tabID); !hit.IsZero() {
					handled.Focus = hit
				}
				return handled, true
			}
		}
		return handled, true

	case gfx.PointerUp:
		drag := w.subtabDrag
		w.subtabDrag = sftpSubtabDrag{}
		if !drag.active {
			w.closeSubtabMenus()
			w.selectPaneTab(drag.side, drag.tabID)
			if hit := w.subtabHitFor(drag.tabID); !hit.IsZero() {
				handled.Focus = hit
			}
			return handled, true
		}
		if drag.crossSide >= 0 {
			w.movePaneTabToSide(drag.side, drag.crossSide, drag.tabID)
			if hit := w.subtabHitFor(drag.tabID); !hit.IsZero() {
				handled.Focus = hit
			}
			return handled, true
		}
		if drag.moved && w.owner != nil {
			w.owner.save()
		}
		if hit := w.subtabHitFor(drag.tabID); !hit.IsZero() {
			handled.Focus = hit
		}
		return handled, true

	case gfx.PointerExit:
		if !event.Captured {
			dragTabID := w.subtabDrag.tabID
			w.cancelSubtabDrag()
			if hit := w.subtabHitFor(dragTabID); !hit.IsZero() {
				handled.Focus = hit
			}
		}
		return handled, true
	}
	return gfx.EventResult{}, false
}

// paintSubtabDragGhost renders the floating dragged sub-tab following the
// pointer smoothly across the entire workspace bar, with a calm translucent
// drop highlight on the opposite pane during a cross-pane move.
func (w *sftpWindow) paintSubtabDragGhost(canvas *gfx.Canvas) {
	if !w.subtabDrag.active || w.owner == nil {
		return
	}
	state := w.owner
	pal := state.pal
	tab, _ := w.findTabByID(w.subtabDrag.tabID)
	if tab == nil || tab.closed {
		return
	}

	tint := state.transferBlue()
	if dst := w.subtabDrag.crossSide; dst >= 0 && dst <= 1 {
		dstRect := w.paneScreenRect(dst)
		if dstRect.Width > 0 && dstRect.Height > 0 {
			if w.panes[dst].mode == sftpPaneTabs && w.panes[dst].subtabStrip.Valid() {
				strip := w.panes[dst].subtabStrip.Rect()
				inset := gfx.Rect{X: strip.X + 3, Y: strip.Y + 2, Width: max(strip.Width-6, 0), Height: max(strip.Height-4, 0)}
				canvas.Rounded(inset, cornerPx(6), withAlpha(tint, 0.14))
				canvas.RoundedOutline(inset, cornerPx(6), 1.5, withAlpha(tint, 0.65))
			} else {
				// Empty or host-picker opposite pane: gently tint the pane and mark the top tab dock zone.
				canvas.Rounded(dstRect, cornerPx(4), withAlpha(tint, 0.06))
				dock := gfx.Rect{X: dstRect.X + 6, Y: dstRect.Y + 4, Width: max(dstRect.Width-12, 0), Height: sftpSubtabStripHeight - 6}
				canvas.Rounded(dock, cornerPx(6), withAlpha(tint, 0.14))
				canvas.RoundedOutline(dock, cornerPx(6), 1.5, withAlpha(tint, 0.65))
			}
		}
	}

	ghostW := max(w.subtabDrag.width, 72)
	ghostH := max(w.subtabDrag.rectH, 25)
	ghostX := w.subtabDrag.atX - w.subtabDrag.grabX
	if w.ui.body.Width > 0 {
		ghostX = min(max(ghostX, w.ui.body.X+4), max(w.ui.body.X+4, w.ui.body.X+w.ui.body.Width-ghostW-4))
	}
	ghostY := w.subtabDrag.rectY
	rect := gfx.Rect{X: ghostX, Y: ghostY, Width: ghostW, Height: ghostH}
	color := tab.subtabColor()
	fill := tabFill(pal, pal.tabActive, color, true)
	canvas.Rounded(rect, radius.item, fill)
	canvas.RoundedOutline(rect, radius.item, 1.25, withAlpha(tint, 0.85))

	host := tab.subtabHost()
	badgeRect := gfx.Rect{X: rect.X + 5, Y: rect.Y + (rect.Height-18)/2, Width: 18, Height: 18}
	state.paintHostCatalogIcon(canvas, host, badgeRect, fill)

	showLight, lKind, lColor := tab.subtabLight()
	rightReserve := float32(24)
	if showLight {
		rightReserve += 14
	}
	textX := badgeRect.X + badgeRect.Width + 6
	textW := max(rect.X+rect.Width-rightReserve-textX, 0)
	if textW > 0 {
		canvas.Label(tab.title(), gfx.Rect{X: textX, Y: rect.Y + (rect.Height-18)/2, Width: textW, Height: 18}, gfx.TextStyle{
			Size:   metrics.FontSizeS,
			Weight: gfx.WeightMedium,
			Color:  pal.text,
		})
	}
	if showLight {
		lx := rect.X + rect.Width - 26
		paintLight(canvas, lx, rect.Y+rect.Height/2, lKind, lColor, fill)
	}
}

// clickPaneWorkspaceControl handles clicks on the empty state, inline host
// picker, sub-tab strip, and inline connecting/pending controls.
func (w *sftpWindow) clickPaneWorkspaceControl(id gfx.ID) bool {
	for side := range 2 {
		switch id {
		case sftpPaneSelectHostBtn[side], sftpPaneSubtabAdd[side]:
			w.closeSubtabMenus()
			w.openPaneHostPicker(side)
			return true
		case sftpPaneSubtabOverflow[side]:
			pane := &w.panes[side]
			if pane.subtabMenuPinned && pane.subtabMenuOpen {
				pane.subtabMenuOpen = false
				pane.subtabMenuPinned = false
				pane.subtabMenuRect = gfx.Rect{}
			} else {
				w.closeSubtabMenus()
				pane.subtabMenuOpen = true
				pane.subtabMenuPinned = true
			}
			return true
		case sftpPaneOpenLocalBtn[side], sftpPanePickerLocal[side]:
			w.openLocalTab(side, w.owner.localSideStart(), true)
			return true
		case sftpPanePickerBack[side]:
			w.closePaneHostPicker(side)
			return true
		case sftpPaneConnectClose[side]:
			if tab := w.visibleTabOn(side); tab != nil {
				w.requestClosePaneTab(side, tab.id)
			}
			return true
		case sftpPaneConnectRetry[side]:
			if tab := w.visibleTabOn(side); tab != nil && !tab.isLocal() && (tab.session.failed() || tab.session.phase == sshconn.PhaseClosed) {
				tab.connect()
			}
			return true
		case sftpPaneConnectAuth[side]:
			if tab := w.visibleTabOn(side); tab != nil && !tab.isLocal() {
				w.owner.raiseSFTPAuthentication(&tab.session)
			}
			return true
		case sftpPaneConnectStart[side]:
			if tab := w.visibleTabOn(side); tab != nil && tab.pendingConnect {
				w.connectPendingTab(tab, true)
			}
			return true
		case sftpPaneContainer[side]:
			if tab := w.visibleTabOn(side); tab != nil {
				w.toggleContainerMenu(side, tab)
			}
			return true
		case sftpWindowContainerMode[side]:
			if tab := w.visibleTabOn(side); tab != nil && tab.view != nil && tab.view.container {
				w.setActiveSide(side)
				if w.owner.toggleSFTPContainerReadOnly(tab.view) {
					w.invalidate()
				}
			}
			return true
		}
		if idx, ok := id.In(sftpPanePickerGroupHits[side]); ok {
			groups := w.panes[side].picker.groups
			if idx >= 0 && idx < len(groups) {
				w.panes[side].picker.groupFilter = groups[idx]
				return true
			}
		}
		if idx, ok := id.In(sftpPanePickerHostHits[side]); ok {
			hosts := w.panes[side].picker.hosts
			if idx >= 0 && idx < len(hosts) {
				w.openRemoteTabFromHost(side, hosts[idx], "", true)
				return true
			}
		}
		if idx, ok := id.In(sftpPaneSubtabCloseHits[side]); ok {
			if idx >= 0 && idx < len(w.panes[side].tabs) {
				w.requestClosePaneTab(side, w.panes[side].tabs[idx].id)
				return true
			}
		}
		if idx, ok := id.In(sftpPaneSubtabHits[side]); ok {
			if idx >= 0 && idx < len(w.panes[side].tabs) {
				w.closeSubtabMenus()
				w.selectPaneTab(side, w.panes[side].tabs[idx].id)
				return true
			}
		}
		if idx, ok := id.In(sftpPaneSubtabMenuCloseHits[side]); ok {
			if idx >= 0 && idx < len(w.panes[side].tabs) {
				w.requestClosePaneTab(side, w.panes[side].tabs[idx].id)
				return true
			}
		}
		if idx, ok := id.In(sftpPaneSubtabMenuHits[side]); ok {
			if idx >= 0 && idx < len(w.panes[side].tabs) {
				tabID := w.panes[side].tabs[idx].id
				w.promotePaneTabToFront(side, tabID)
				w.selectPaneTab(side, tabID)
				w.closeSubtabMenus()
				return true
			}
		}
	}
	return false
}

// subtabDropTarget checks if (x, y) is over any ready sub-tab header other than
// the dragged source tab, enabling drag-and-drop directly onto background tabs.
func (w *sftpWindow) subtabDropTarget(x, y float32, fromTabID uint64) (*sftpPaneTab, int, string, bool) {
	if w == nil || w.anyModalOpen() || w.ui.menuOpen || w.headerMenuOpen() {
		return nil, -1, "", false
	}
	for side := range 2 {
		pane := &w.panes[side]
		if pane.mode != sftpPaneTabs {
			continue
		}
		for _, item := range pane.subtabs {
			if item.tabID == fromTabID || !item.box.Valid() {
				continue
			}
			rect := item.box.Rect()
			if rect.Width <= 0 || !pointInRect(x, y, rect) {
				continue
			}
			tab, _ := w.findTabByID(item.tabID)
			if tab == nil || !tab.ready() {
				continue
			}
			folder := tab.folder()
			if folder == nil || folder.path == "" {
				continue
			}
			return tab, side, folder.path, true
		}
	}
	return nil, -1, "", false
}

// declarePanePendingConnect renders the lightweight saved-session prompt for a
// background remote tab restored from workspace memory.
func (w *sftpWindow) declarePanePendingConnect(side int, tab *sftpPaneTab, bounds gfx.Rect) {
	state := w.owner
	pal, m := state.pal, state.messages.SFTPWindow
	theme := state.Theme()
	addr := tab.address()
	if state.hostPrivacy.enabled && addr != "" {
		addr = "••••••"
	}
	ui.Column().Fill().Center().Pad(20).Background(state.sftpPaneListBg()).Children(func() {
		ui.Column().Width(min(360, max(bounds.Width-40, 160))).Gap(10).Items(ui.Center).Children(func() {
			ui.Row().Size(48, 48).Center().Radius(cornerPx(12)).Background(state.sftpPaneControlBg()).Border(1, state.sftpPaneDivider()).Children(func() {
				ui.Icon(lucideIcons[iconHosts]).Size(22, 22).Color(pal.muted)
			})
			ui.Text(tab.title()).FontSize(theme.Metrics.FontSizeL).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().TextCenter()
			ui.Text(addr).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Ellipsis().TextCenter()
			ui.Text(m.PendingConnectHint).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).TextCenter().LineHeight(18)
			ui.Row().Gap(8).MarginSides(6, 0, 0, 0).Children(func() {
				ui.Button(w.owner.messages.ConnClose).Outline().Hit(sftpPaneConnectClose[side], w.owner.messages.ConnClose)
				ui.Button(m.ConnectNow).Primary().Hit(sftpPaneConnectStart[side], m.ConnectNow)
			})
		})
	})
}

func (w *sftpWindow) transferButtonLabel(fromSide int) string {
	src := w.visibleTabOn(fromSide)
	dst := w.visibleTabOn(1 - fromSide)
	if src == nil || dst == nil {
		return w.owner.messages.SFTPWindow.Title
	}
	m := w.owner.messages.SFTPWindow
	switch {
	case src.isLocal() && !dst.isLocal():
		return m.Upload
	case !src.isLocal() && dst.isLocal():
		return m.Download
	default:
		return fmt.Sprintf(m.CopyToFmt, dst.title())
	}
}
