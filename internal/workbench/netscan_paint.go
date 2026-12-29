package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// netScanSectionUI holds what the network-scanner page's declaration leaves for
// its DrawOver empty-state hook.
type netScanSectionUI struct {
	emptySlot ui.Box
	empty     bool
	emptyIcon uint8
	draw      func(*ui.DrawContext)
}

// declareNetScanWorkspace declares the built-in local network and port scanner
// page inside the workspace card. Paint only reads state; all scanning happens
// in background goroutines whose results are drained in Wake.
func (state *State) declareNetScanWorkspace() {
	if state.netScan.statusLang != state.language {
		state.refreshNetScanTexts()
	}
	canvas := ui.Canvas()
	view, m, pal := &state.netScan, state.messages.NetScan, state.pal
	bounds := state.catalogSectionBounds()

	unavailable := browserPlatform()
	isPorts := view.mode == netScanModePorts

	actionLabel, actionIcon, actionDanger := m.Scan, uint8(iconPlay), false
	if view.running {
		actionLabel, actionIcon, actionDanger = m.Stop, uint8(iconStop), true
	}
	const gap = float32(8)
	actionWidth := toolbarButtonWidth(canvas, actionLabel, true)
	clearWidth := toolbarButtonWidth(canvas, m.Clear, false)
	canClear := view.errorText != "" || view.statusText != "" ||
		(!isPorts && len(view.hosts) > 0) || (isPorts && len(view.ports) > 0)

	emptyTitle, emptySub, emptyIcon := "", "", uint8(iconRadio)
	empty := false
	switch {
	case unavailable:
		empty = true
		emptyTitle, emptySub, emptyIcon = m.UnavailableTitle, m.UnavailableSub, iconRadio
	case !isPorts && len(view.hosts) == 0:
		empty = true
		if view.networkScanned && !view.running && view.errorText == "" {
			emptyTitle, emptySub, emptyIcon = m.NoHostsTitle, m.NoHostsSub, iconSearch
		} else {
			emptyTitle, emptySub, emptyIcon = m.EmptyNetworkTitle, m.EmptyNetworkSub, iconRadio
		}
	case isPorts && len(view.ports) == 0:
		empty = true
		if view.portsScanned && !view.running && view.errorText == "" {
			emptyTitle, emptySub, emptyIcon = m.NoOpenPortsTitle, m.NoOpenPortsSub, iconSearch
		} else {
			emptyTitle, emptySub, emptyIcon = m.EmptyPortsTitle, m.EmptyPortsSub, iconPlug
		}
	}

	layout := &state.sectionBodies.netScan
	draw := layout.draw
	*layout = netScanSectionUI{empty: empty, emptyIcon: emptyIcon}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintNetScanWorkspace(d.Canvas) }
	}
	layout.draw = draw

	statusColor := pal.muted
	if view.errorText != "" {
		statusColor = pal.danger
	}

	body := ui.Column().Fill().PadSides(12, netScanSidePad, 0, netScanSidePad)
	body.Children(func() {
		// Header row: title + description on the left, mode switcher tabs on the right.
		ui.Row().MarginSides(4, 0, 12, 0).Gap(12).Items(ui.Center).Children(func() {
			ui.Column().Grow(1).Shrink(1).Gap(3).Children(func() {
				ui.Text(m.Title).FontSize(18).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis()
				state.declareCatalogDescription(m.Description)
			})
			prevMode := view.mode
			tabsWidth := max(float32(220), toolbarButtonWidth(canvas, m.TabNetwork, false)+toolbarButtonWidth(canvas, m.TabPorts, false)+16)
			ui.Tabs(&view.mode, netScanModeIndices[:], func(index int) string {
				if index == netScanModePorts {
					return m.TabPorts
				}
				return m.TabNetwork
			}).Size(tabsWidth, 32).Shrink(0)
			if view.mode != prevMode {
				mode := view.mode
				view.mode = prevMode
				ui.After(func() { state.setNetScanMode(mode) })
			}
		})

		// Toolbar controls for the active mode.
		if !isPorts {
			ui.Row().Height(40).Gap(gap).Items(ui.Center).Children(func() {
				if !view.targetBound {
					view.targetField.Bind(&view.target)
					view.targetBound = true
				}
				ui.TextField(&view.targetField, m.TargetLabel, m.TargetPlaceholder, ui.WithID(hitNetScanTarget)).
					Icon(lucideIcons[iconRadio]).Grow(1).MaxWidth(480).MinWidth(160).Height(40).Disabled(unavailable)
				ui.Spacer()
				state.declareButtonSized(hitNetScanAction, actionLabel, actionIcon, !actionDanger, actionDanger, !unavailable, toolbarFont, false).
					Size(actionWidth, toolbarHeight)
				state.declareButtonSized(hitNetScanClear, m.Clear, 0, false, false, canClear && !unavailable, toolbarFont, false).
					Size(clearWidth, toolbarHeight)
			})
		} else {
			ui.Column().Gap(8).Children(func() {
				ui.Row().Height(40).Gap(gap).Items(ui.Center).Children(func() {
					if !view.portHostBound {
						view.portHostField.Bind(&view.portHost)
						view.portHostBound = true
					}
					if !view.portRangeBound {
						view.portRangeField.Bind(&view.portRange)
						view.portRangeBound = true
					}
					ui.TextField(&view.portHostField, m.HostLabel, m.HostPlaceholder, ui.WithID(hitNetScanPortHost)).
						Icon(lucideIcons[iconHosts]).Width(min(240, max(140, bounds.Width*0.26))).Height(40).Disabled(unavailable)
					ui.TextField(&view.portRangeField, m.PortsLabel, m.PortsPlaceholder, ui.WithID(hitNetScanPortRange)).
						Icon(lucideIcons[iconPlug]).Grow(1).MinWidth(140).Height(40).Disabled(unavailable)
					state.declareButtonSized(hitNetScanAction, actionLabel, actionIcon, !actionDanger, actionDanger, !unavailable, toolbarFont, false).
						Size(actionWidth, toolbarHeight)
					state.declareButtonSized(hitNetScanClear, m.Clear, 0, false, false, canClear && !unavailable, toolbarFont, false).
						Size(clearWidth, toolbarHeight)
				})
				ui.Row().Height(26).Gap(6).Items(ui.Center).Children(func() {
					ui.Button(m.PresetCommon).Small().Outline().Shrink(0).Disabled(unavailable).Hit(hitNetScanPresetCommon, m.PresetCommon)
					ui.Button(m.PresetRemote).Small().Outline().Shrink(0).Disabled(unavailable).Hit(hitNetScanPresetRemote, m.PresetRemote)
					ui.Button(m.PresetTop).Small().Outline().Shrink(0).Disabled(unavailable).Hit(hitNetScanPresetTop, m.PresetTop)
					ui.Spacer()
					if view.resolvedTx != "" {
						ui.Text(view.resolvedTx).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
					}
				})
			})
		}

		// Results table or empty state.
		if empty {
			layout.emptySlot = state.reserveEmptyPageWithColor(bounds, emptyTitle, emptySub, "", pal.muted, gfx.ID{}, 0, false)
		} else if !isPorts {
			state.declareNetScanNetworkTable(bounds.Width - 2*netScanSidePad)
		} else {
			state.declareNetScanPortsTable(bounds.Width - 2*netScanSidePad)
		}

		// Footer bar.
		ui.Divider().Background(pal.line)
		ui.Row().Height(44).Gap(10).Items(ui.Center).Children(func() {
			ui.Text(view.countText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Shrink(0)
			ui.Text(view.statusText).FontSize(metrics.FontSizeS).Color(statusColor).Grow(1).Ellipsis()
		})
	})
	body.Clip().DrawOver(layout.draw)
}

func (state *State) paintNetScanWorkspace(canvas *gfx.Canvas) {
	layout := &state.sectionBodies.netScan
	if layout.empty {
		state.drawReservedEmptyPage(canvas, layout.emptySlot, layout.emptyIcon)
	}
}

func (state *State) declareNetScanNetworkTable(tableWidth float32) {
	view, m := &state.netScan, state.messages.NetScan
	canvas, theme := ui.Canvas(), state.Theme()

	view.hostColumns = [netScanNetworkColumns]components.TableColumn{
		{Width: 128},
		{Width: 148},
		{Width: 146},
		{Width: 168},
		{Width: 68, Alignment: components.TableAlignRight},
		{Width: 0},
	}
	view.hostHeadings = [netScanNetworkColumns]string{
		m.ColumnIP, m.ColumnHost, m.ColumnMAC, m.ColumnPorts, m.ColumnLatency, m.ColumnActions,
	}
	components.FitTableHeadings(canvas, theme, view.hostColumns[:], view.hostHeadings[:])
	fitNetScanColumns(view.hostColumns[:], tableWidth, 280)

	headerHeight := components.TableHeaderHeight(theme)
	headerPad := theme.Metrics.GapItem
	ui.Column().Grow(1).Shrink(1).MarginSides(12, 0, 0, 0).Children(func() {
		ui.Row().Height(headerHeight).Shrink(0).FillWidth().Gap(0).Items(ui.Center).Children(func() {
			for col := 0; col < netScanNetworkColumns; col++ {
				width := view.hostColumns[col].Width
				if width <= 0 {
					break
				}
				cell := ui.Text(view.hostHeadings[col]).Weight(gfx.WeightMedium).PadX(headerPad).Width(width).Shrink(0)
				if view.hostColumns[col].Alignment == components.TableAlignRight {
					cell = cell.TextEnd()
				}
				cell.Ellipsis()
			}
			ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
		})
		ui.List(&view.hostList, len(view.hosts), view.hostRowDecl).Grow(1).Shrink(1).MinHeight(0).FillWidth().
			Scrollbars().Label(m.NetworkListLabel)
	})
}

func (state *State) declareNetScanHostRow(row ui.ListRow) {
	view, m := &state.netScan, state.messages.NetScan
	if row.Index < 0 || row.Index >= len(view.hosts) {
		return
	}
	rec := &view.hosts[row.Index]
	theme := state.Theme()
	height := max(components.TableRowHeight(theme), float32(38))
	pad := theme.Metrics.GapItem

	element := row.Element.Height(height).Shrink(0).FillWidth().Gap(0).Items(ui.Center).
		Focus(ui.Look{}.Ring(1.5, state.pal.focus))
	if row.Selected() {
		element = element.Background(theme.Muted)
	} else {
		element = element.
			Hover(ui.Look{}.Background(theme.Hover)).
			Pressed(ui.Look{}.Background(theme.Muted))
	}
	element.Children(func() {
		cells := [5]string{rec.ipText, rec.hostText, rec.macText, rec.portsText, rec.rttText}
		for col := 0; col < 5; col++ {
			width := view.hostColumns[col].Width
			if width <= 0 {
				break
			}
			cell := ui.Text(cells[col]).PadX(pad).Width(width).Shrink(0)
			if view.hostColumns[col].Alignment == components.TableAlignRight {
				cell = cell.TextEnd()
			}
			cell.Ellipsis()
		}
		if actionW := view.hostColumns[5].Width; actionW > 0 {
			ui.Row().Width(actionW).Height(height).PadX(pad).Gap(4).Items(ui.Center).Shrink(0).Children(func() {
				if rec.sshPort > 0 {
					ui.Button("SSH").Small().PadX(8).Primary().Shrink(0).Hit(hitNetScanHostSSH.At(rec.id), rec.sshLabel)
				}
				if rec.rdpPort > 0 {
					ui.Button("RDP").Small().PadX(8).Primary().Shrink(0).Hit(hitNetScanHostRDP.At(rec.id), rec.rdpLabel)
				}
				if rec.vncPort > 0 {
					ui.Button("VNC").Small().PadX(8).Primary().Shrink(0).Hit(hitNetScanHostVNC.At(rec.id), rec.vncLabel)
				}
				ui.Button(m.ScanPorts).Small().PadX(8).Outline().Shrink(0).Hit(hitNetScanHostPorts.At(rec.id), rec.scanLabel)
				ui.Button(m.AddHost).Small().PadX(8).Outline().Shrink(0).Hit(hitNetScanHostAdd.At(rec.id), rec.addLabel)
			})
		}
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
	})
}

func (state *State) declareNetScanPortsTable(tableWidth float32) {
	view, m := &state.netScan, state.messages.NetScan
	canvas, theme := ui.Canvas(), state.Theme()

	view.portColumns = [netScanPortColumns]components.TableColumn{
		{Width: 84, Alignment: components.TableAlignRight},
		{Width: 140},
		{Width: 280},
		{Width: 84, Alignment: components.TableAlignRight},
		{Width: 0},
	}
	view.portHeadings = [netScanPortColumns]string{
		m.ColumnPort, m.ColumnService, m.ColumnBanner, m.ColumnLatency, m.ColumnActions,
	}
	components.FitTableHeadings(canvas, theme, view.portColumns[:], view.portHeadings[:])
	fitNetScanColumns(view.portColumns[:], tableWidth, 200)

	headerHeight := components.TableHeaderHeight(theme)
	headerPad := theme.Metrics.GapItem
	ui.Column().Grow(1).Shrink(1).MarginSides(10, 0, 0, 0).Children(func() {
		ui.Row().Height(headerHeight).Shrink(0).FillWidth().Gap(0).Items(ui.Center).Children(func() {
			for col := 0; col < netScanPortColumns; col++ {
				width := view.portColumns[col].Width
				if width <= 0 {
					break
				}
				cell := ui.Text(view.portHeadings[col]).Weight(gfx.WeightMedium).PadX(headerPad).Width(width).Shrink(0)
				if view.portColumns[col].Alignment == components.TableAlignRight {
					cell = cell.TextEnd()
				}
				cell.Ellipsis()
			}
			ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
		})
		ui.List(&view.portList, len(view.ports), view.portRowDecl).Grow(1).Shrink(1).MinHeight(0).FillWidth().
			Scrollbars().Label(m.PortsListLabel)
	})
}

func (state *State) declareNetScanPortRow(row ui.ListRow) {
	view, m := &state.netScan, state.messages.NetScan
	if row.Index < 0 || row.Index >= len(view.ports) {
		return
	}
	rec := &view.ports[row.Index]
	theme := state.Theme()
	height := max(components.TableRowHeight(theme), float32(38))
	pad := theme.Metrics.GapItem

	element := row.Element.Height(height).Shrink(0).FillWidth().Gap(0).Items(ui.Center).
		Focus(ui.Look{}.Ring(1.5, state.pal.focus))
	if row.Selected() {
		element = element.Background(theme.Muted)
	} else {
		element = element.
			Hover(ui.Look{}.Background(theme.Hover)).
			Pressed(ui.Look{}.Background(theme.Muted))
	}
	element.Children(func() {
		cells := [4]string{rec.portText, rec.serviceText, rec.bannerText, rec.rttText}
		for col := 0; col < 4; col++ {
			width := view.portColumns[col].Width
			if width <= 0 {
				break
			}
			cell := ui.Text(cells[col]).PadX(pad).Width(width).Shrink(0)
			if view.portColumns[col].Alignment == components.TableAlignRight {
				cell = cell.TextEnd()
			}
			cell.Ellipsis()
		}
		if actionW := view.portColumns[4].Width; actionW > 0 {
			ui.Row().Width(actionW).Height(height).PadX(pad).Gap(4).Items(ui.Center).Shrink(0).Children(func() {
				if rec.connectable {
					ui.Button(m.Connect).Small().PadX(8).Primary().Shrink(0).Hit(hitNetScanPortConnect.At(rec.id), rec.connectLabel)
				}
				ui.Button(m.AddHost).Small().PadX(8).Outline().Shrink(0).Hit(hitNetScanPortAdd.At(rec.id), rec.addLabel)
			})
		}
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
	})
}

// fitNetScanColumns distributes table width while reserving room for the
// trailing actions column on narrower windows.
func fitNetScanColumns(columns []components.TableColumn, totalWidth, minActionWidth float32) {
	if len(columns) == 0 {
		return
	}
	last := len(columns) - 1
	avail := max(totalWidth, 0)
	fixedSum := float32(0)
	for i := 0; i < last; i++ {
		fixedSum += columns[i].Width
	}
	// If fixed columns plus the action column exceed available width, scale the
	// fixed columns down proportionally so the action buttons stay reachable.
	if maxFixed := avail - minActionWidth; maxFixed > 0 && fixedSum > maxFixed && fixedSum > 0 {
		scale := maxFixed / fixedSum
		for i := 0; i < last; i++ {
			columns[i].Width = max(48, columns[i].Width*scale)
		}
	}
	remaining := avail
	for i := 0; i < last; i++ {
		w := min(columns[i].Width, remaining)
		columns[i].Width = w
		remaining -= w
	}
	columns[last].Width = remaining
}
