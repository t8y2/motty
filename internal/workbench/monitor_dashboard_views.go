package workbench

import (
	"fmt"
	"net"
	"strconv"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/monitoring"
	"motty/internal/sshconn"
	"motty/internal/workbench/icons"
)

func (s *State) dashboardLiveColor(running bool) gfx.Color {
	if !running {
		return s.pal.muted
	}
	green, _, _ := s.dashboardColors()
	return green
}
func (s *State) dashboardColors() (gfx.Color, gfx.Color, gfx.Color) {
	if s.pal.dark {
		return dashboardGreen, dashboardBlue, dashboardAmber
	}
	return gfx.RGB(12, 122, 91), gfx.RGB(27, 105, 179), gfx.RGB(162, 108, 12)
}
func dashboardHeadingHeight(w float32) float32 {
	if w < 900 {
		return 76
	}
	return 44
}

// paintDashboardHeading paints a card's identity, its status and its freshness.
// The view tabs and the terminal, sudo and retry actions are page controls
// drawn over the same place.
func (s *State) paintDashboardIdentity(c *gfx.Canvas, h Host, b gfx.Rect) {
	s.paintHostCatalogIcon(c, h, gfx.Rect{X: b.X, Y: b.Y + 9, Width: 34, Height: 34}, s.pal.workspace)
	label := gfx.Rect{X: b.X + 46, Y: b.Y + 3, Width: b.Width - 50, Height: 27}
	name := elide(c, h.Label, 16, gfx.WeightSemibold, label.Width)
	c.Label(name, label, gfx.TextStyle{Size: 16, Color: s.pal.text, Weight: gfx.WeightSemibold})
	if name != h.Label && h.ID != 0 {
		// The column may be narrower than the name: the whole name is still
		// reachable by hovering it, as a truncated file name is in the lists.
		c.HitWithOptions(hitDashboardHostLabel.At(int(h.ID)), label, h.Label, gfx.HitOptions{Hint: h.Label, SkipFocus: true})
	}
	monitorLabel(c, h.Address, gfx.Rect{X: b.X + 46, Y: b.Y + 30, Width: b.Width - 50, Height: 22}, 12, s.pal.muted, gfx.WeightRegular)
}

func (s *State) paintDashboardHeading(c *gfx.Canvas, p *monitoring.Panel, h Host, r *dashboardRow, b gfx.Rect) float32 {
	pal := s.pal
	source := s.dashboard.sources[h.CatalogID]
	canSudo := source != nil && source.session.phase == sshconn.PhaseConnected && source.session.host.System != sshconn.SystemWindows
	header := dashboardHeadingHeight(b.Width)
	y := b.Y
	s.paintHostCatalogIcon(c, h, gfx.Rect{X: b.X + 4, Y: y + 7, Width: 28, Height: 28}, pal.workspace)
	rects := s.dashboardHeadingRects(c, h, b, dashboardRetryShown(s, p, h, r))
	label := rects.name
	name := elide(c, h.Label, 15, gfx.WeightSemibold, label.Width)
	c.Label(name, label, gfx.TextStyle{Size: 15, Color: pal.text, Weight: gfx.WeightSemibold})
	if name != h.Label && h.ID != 0 {
		// The heading keeps the card's actions on one line, so a long name is
		// elided; hovering it still gives the whole name.
		c.HitWithOptions(hitDashboardHostLabel.At(int(h.ID)), label, h.Label, gfx.HitOptions{Hint: h.Label, SkipFocus: true})
	}
	port := h.Port
	if port == 0 {
		port = 22
	}
	address := net.JoinHostPort(h.Address, strconv.Itoa(int(port)))
	monitorLabel(c, address, rects.address, 12, pal.muted, gfx.WeightRegular)
	s.paintDashboardState(c, p, h, r, rects.retry)
	if b.Width > 1120 {
		end := min(rects.terminal.X, rects.display.X) - 12
		if canSudo {
			end = rects.sudo.X - 12
		}
		left := max(end-220, rects.retry.X+rects.retry.Width+12)
		width := end - left
		if width >= 170 {
			monitorRight(c, s.messages.Dashboard.Updated+" "+r.updated, gfx.Rect{X: left, Y: y + 7, Width: width, Height: 28}, 11, pal.muted, gfx.WeightRegular)
		}
	}
	return header
}

func (s *State) paintDashboardState(c *gfx.Canvas, p *monitoring.Panel, h Host, r *dashboardRow, b gfx.Rect) {
	dashboardGreen, _, _ := s.dashboardColors()
	running := s.dashboard.running[p.ID]
	if p.Metrics(h.CatalogID) == 0 {
		monitorLabel(c, s.messages.Dashboard.Stopped, b, 12, s.pal.muted, gfx.WeightRegular)
		return
	}
	if !running && r.snapshot.Status != monitoring.Missing {
		return
	}
	if dashboardRetryShown(s, p, h, r) {
		return
	}
	label := s.dashboardStatus(r.snapshot.Status, running, r.snapshot.HasSample)
	if r.snapshot.Status == monitoring.Missing {
		label = s.messages.Dashboard.Missing
	}
	color := s.pal.muted
	if running && r.snapshot.Status == monitoring.Live {
		color = dashboardGreen
	}
	if running && r.snapshot.Status >= monitoring.Failed {
		color = s.pal.warning
	}
	monitorLabel(c, label, b, 12, color, gfx.WeightMedium)
}

// A simple row's heading band is as tall as its shortest row. A disk or network
// table grows the row below that band, where the view strip stays at its top.
const (
	dashboardSimpleRowLeast = float32(116)
	dashboardSimpleTabInset = float32(7)
)

func dashboardSimpleHeight(r *dashboardRow) float32 {
	n := 0
	if r.simplePage == 1 {
		n = len(r.disks)
	}
	if r.simplePage == 2 {
		n = len(r.snapshot.Details.Networks)
	}
	if r.simplePage == 3 {
		n = len(r.snapshot.GPUs)
	}
	if r.visible[4] {
		return max(float32(146), 40+float32(n)*30)
	}
	return max(dashboardSimpleRowLeast, 40+float32(n)*30)
}

// The simple view's table has three columns: the host identity, the per-host
// view strip, and the metric cells. The host column starts as a share of the
// row and can be dragged; the metric cells keep a readable least width, so a
// wider host column grows the table instead of crushing them.
const (
	dashboardSimpleViewColumn  = float32(58)
	dashboardSimpleTail        = float32(48) // room the metric cells leave at the row's right end
	dashboardSimpleGutter      = float32(12) // the row's right edge inside the scroll content
	dashboardSimpleHostLeast   = float32(160)
	dashboardSimpleHostMost    = float32(1200)
	dashboardSimpleMetricLeast = float32(110)
	// The host name's left inset, its right gap and a little slack: the column
	// width that paints the whole name.
	dashboardSimpleNameInset = float32(78)
	// The host divider sits this far inside the column boundary, in the gap
	// between the name and the view strip.
	dashboardSimpleDividerInset = float32(4)
)

func dashboardSimpleColumns(b gfx.Rect, host float32) (float32, float32) {
	return b.X + host, b.X + host + dashboardSimpleViewColumn
}

// dashboardSimpleHostColumn is the width of the simple view's host column. The
// table's own share applies until the user drags its divider; the chosen width
// is kept for the session, as the file lists keep theirs.
func (s *State) dashboardSimpleHostColumn(b gfx.Rect) float32 {
	if host := s.dashboardChosenHostColumn(); host > 0 {
		return host
	}
	return min(float32(260), b.Width*.24)
}

// dashboardChosenHostColumn is the width the user dragged or fitted, clamped to
// the column's least and most; zero while the table's own share applies.
func (s *State) dashboardChosenHostColumn() float32 {
	d := &s.dashboard
	if !d.simpleChosen || d.simpleHost <= 0 {
		return 0
	}
	return min(max(d.simpleHost, dashboardSimpleHostLeast), dashboardSimpleHostMost)
}

// fitDashboardSimpleHost sizes the host column to the longest name the table
// shows, so a double click on the divider reveals every label.
func (s *State) fitDashboardSimpleHost(c *gfx.Canvas, ids []string) {
	longest := float32(0)
	for _, id := range ids {
		if host, ok := s.dashboardHost(id); ok {
			longest = max(longest, c.TextWidthWeight(host.Label, 16, gfx.WeightSemibold))
		}
	}
	d := &s.dashboard
	d.simpleHost = min(max(longest+dashboardSimpleNameInset, dashboardSimpleHostLeast), dashboardSimpleHostMost)
	d.simpleChosen = true
}

// dashboardVisibleMetrics counts the metric cells a row shows, so the table can
// reserve their least width before it decides how wide the host column may be.
func dashboardVisibleMetrics(r *dashboardRow) int {
	count := 0
	for _, shown := range r.visible {
		if shown {
			count++
		}
	}
	return count
}

func (s *State) paintDashboardProblem(c *gfx.Canvas, p *monitoring.Panel, h Host, r *dashboardRow, b gfx.Rect) {
	if r.snapshot.Status >= monitoring.Failed || s.dashboard.running[p.ID] && r.snapshot.Status != monitoring.Live {
		s.paintDashboardState(c, p, h, r, b)
	}
}

// paintDashboardNetworkHeader paints the shared sortable Viva header for both
// dashboard network views. Its cells are focusable RoleButton hits, so Tab
// reaches them and Enter or Space activates the same sort as a click. It
// returns the column rectangles the rows below align to.
func (s *State) paintDashboardNetworkHeader(c *gfx.Canvas, h Host, r *dashboardRow, b gfx.Rect, columns []networkColumn, inset, gap, y, height, fontSize float32) []gfx.Rect {
	rects := networkColumnRects(b.X, b.Width, columns, inset, gap)
	if len(rects) == 0 {
		return rects
	}
	m, tools := s.messages.Dashboard, s.messages.Tools
	tableColumns := make([]components.TableColumn, len(columns))
	headers := make([]components.TableHeader, len(columns))
	for index, column := range columns {
		alignment := components.TableAlignLeft
		if column.numeric {
			alignment = components.TableAlignRight
		}
		sort := components.TableSortNone
		description := tools.RemoteSortAction
		if r.networkSort == column.sortKey && r.networkSort != networkSortDefault {
			ascending := r.networkSortDir >= 0
			if column.numeric {
				ascending = r.networkSortDir < 0
			}
			if ascending {
				sort, description = components.TableSortAscending, tools.RemoteSortAscending
			} else {
				sort, description = components.TableSortDescending, tools.RemoteSortDescending
			}
		}
		tableColumns[index] = components.TableColumn{Width: rects[index].Width + gap, Alignment: alignment}
		headers[index] = components.TableHeader{
			ID: hitDashboardNetworkSort.At(int(h.ID)*16 + column.id), Label: networkColumnLabel(m, column.id),
			Sort: sort, Description: description,
		}
	}
	pad := gap / 2
	usable := max(0, b.Width-2*inset)
	table := components.BeginTable(c, s.Theme(), gfx.Rect{X: b.X + inset - pad, Y: y, Width: usable, Height: height}, tableColumns).
		HeaderHeight(height).FontSize(fontSize).CellPadding(pad).Foreground(s.pal.muted)
	table.SortableHeader(headers)
	return rects
}

func (s *State) paintDashboardDeviceView(c *gfx.Canvas, p *monitoring.Panel, h Host, r *dashboardRow, b gfx.Rect) {
	m, pal := s.messages.Dashboard, s.pal
	label := m.Network
	metric := 2
	if r.page == 1 {
		label = s.messages.Monitor.PrimaryDisk
		metric = 3
	}
	chart := gfx.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: 170}
	if s.dashboardShown(chart) {
		c.RoundedBorder(chart, cornerPx(7), 1, pal.line, pal.workspace)
		c.DrawIcon([]gfx.Icon{icons.Wifi, icons.HardDrive}[r.page%2], gfx.Rect{X: chart.X + 12, Y: chart.Y + 11, Width: 14, Height: 14}, pal.muted)
		monitorLabel(c, label, gfx.Rect{X: chart.X + 34, Y: chart.Y + 4, Width: 180, Height: 28}, 13, pal.text, gfx.WeightMedium)
		s.paintDashboardChart(c, p, h, r, gfx.Rect{X: chart.X + 8, Y: chart.Y + 33, Width: chart.Width - 16, Height: chart.Height - 36}, metric, label)
	}
	y := b.Y + 178
	if r.snapshot.DetailsFailed {
		monitorLabel(c, s.messages.Monitor.DetailsUnavailable, gfx.Rect{X: b.X + 12, Y: y, Width: b.Width - 24, Height: 42}, 12, pal.warning, gfx.WeightRegular)
		return
	}
	if r.page == 1 {
		positions := []float32{b.X + 12, b.X + b.Width*.30, b.X + b.Width*.40, b.X + b.Width*.50, b.X + b.Width*.60, b.X + b.Width*.72, b.X + b.Width*.84, b.X + b.Width - 10}
		for i, label := range []string{m.Mount, m.Used, m.Total, m.Available, m.Read, m.Write, s.messages.Dashboard.Disk} {
			monitorLabel(c, label, gfx.Rect{X: positions[i], Y: y, Width: positions[i+1] - positions[i] - 8, Height: 28}, 12, pal.muted, gfx.WeightMedium)
		}
		y += 30
		for _, disk := range r.snapshot.Details.Disks {
			if !s.dashboardShown(gfx.Rect{Y: y, Height: 32}) {
				y += 38
				continue
			}
			color := pal.text
			if disk.Virtual {
				color = pal.muted
			}
			read, write := "—", "—"
			if disk.HasIO {
				read, write = dashboardRate(disk.ReadBytesPerSecond), dashboardRate(disk.WriteBytesPerSecond)
			}
			for i, value := range []string{disk.Path, monitorBytes(disk.Used), monitorBytes(disk.Total), monitorBytes(disk.Available), read, write, fmt.Sprintf("%.0f%%", disk.Percent)} {
				monitorLabel(c, value, gfx.Rect{X: positions[i], Y: y, Width: positions[i+1] - positions[i] - 10, Height: 32}, 13, color, gfx.WeightRegular)
			}
			y += 38
		}
	} else {
		rxColor, _, txColor := s.dashboardColors()
		// The search row sits between the chart and the table; its declared text
		// field covers the left side and its declared button the activity toggle
		// on the right.
		y += dashboardNetworkSearchRow
		columns := networkVisibleColumns(s.dashboard.networkColumns)
		rects := s.paintDashboardNetworkHeader(c, h, r, b, columns, 8, 8, y, 28, 12)
		y += 30
		rows := r.dashboardNetworkRows(r.networkSearch.Text())
		if len(rows) == 0 {
			text := "—"
			if len(r.snapshot.Details.Networks) > 0 {
				text = m.NetworkNoMatch
			}
			monitorLabel(c, text, gfx.Rect{X: b.X + 8, Y: y, Width: b.Width - 16, Height: 32}, 13, pal.muted, gfx.WeightRegular)
		}
		for index, n := range rows {
			if !s.dashboardShown(gfx.Rect{Y: y, Height: 32}) {
				y += 38
				continue
			}
			for i, column := range columns {
				cell := gfx.Rect{X: rects[i].X, Y: y, Width: rects[i].Width, Height: 32}
				if column.id == networkColInterface {
					paintNetworkLEDs(c, cell.X, y+13, n, rxColor, txColor)
					monitorLabel(c, n.Name, gfx.Rect{X: cell.X + 18, Y: y, Width: max(0, cell.Width-18), Height: 32}, 13, pal.text, gfx.WeightRegular)
					continue
				}
				value, missing := networkCellText(n, column.id)
				color := pal.text
				if column.id == networkColReceive {
					color = rxColor
				} else if column.id == networkColSend {
					color = txColor
				} else if missing {
					color = pal.muted
				}
				if column.numeric {
					monitorRight(c, value, cell, 13, color, gfx.WeightRegular)
				} else {
					monitorLabel(c, value, cell, 13, color, gfx.WeightRegular)
				}
			}
			c.HitWithOptions(hitDashboardNetworkCell.At(int(h.ID)*64+index), gfx.Rect{X: b.X + 8, Y: y, Width: b.Width - 16, Height: 32}, n.Name,
				gfx.HitOptions{Hint: s.networkRowHint(n), SkipFocus: true})
			y += 38
		}
	}
	c.Fill(gfx.Rect{X: b.X, Y: b.Y + b.Height - 6, Width: b.Width, Height: 1}, pal.line)
}

// dashboardViewIcons is the leading glyph of each host view: overview, disks
// and network, in the order the view strip declares them.
func dashboardViewIcons(index int) gfx.Icon {
	if index == 3 {
		return icons.Cpu
	}
	if index < 0 || index >= 3 {
		return gfx.Icon{}
	}
	return [...]gfx.Icon{icons.Gauge, icons.HardDrive, icons.Wifi}[index]
}

// dashboardViewOptions is the host view strip; the page declares it as ui.Tabs
// and the window's key handler still uses Viva's tab navigation.
func (s *State) dashboardViewOptions(host uint32, simple bool) [4]components.TabOption {
	labels := [3]string{s.messages.Monitor.Overview, s.messages.Monitor.Disks, s.messages.Monitor.Network}
	var out [4]components.TabOption
	out[3].Disabled = true
	for i, label := range labels {
		id := hitDashboardViewList.At(int(host)*3 + i)
		if simple {
			id = hitDashboardSimpleViewList.At(int(host)*3 + i)
		}
		out[i] = components.TabOption{ID: id, Label: label, Icon: []gfx.Icon{icons.Gauge, icons.HardDrive, icons.Wifi}[i], Disabled: host == 0}
	}
	if p := s.dashboardPanel(); p != nil {
		if h, ok := s.hostByID(host); ok {
			out[1].Disabled = !p.Shows(h.CatalogID, "disks")
			out[2].Disabled = !p.Shows(h.CatalogID, "network")
			if row := s.dashboard.rows[p.ID+"/"+h.CatalogID]; row != nil && row.visible[4] {
				index := int(host) * 2
				if simple {
					index++
				}
				out[3] = components.TabOption{ID: hitDashboardGPUView.At(index), Label: s.messages.Monitor.GPU, Icon: icons.Cpu}
				if !simple {
					out[1], out[2], out[3] = out[3], out[1], out[2]
				}
			}
		}
	}
	return out
}

func (s *State) dashboardDiskMessage(r *dashboardRow) string {
	if r.snapshot.DetailsFailed {
		return s.messages.Monitor.DetailsUnavailable
	}
	if r.snapshot.Status >= monitoring.Failed && !r.snapshot.HasSample {
		return s.dashboardStatus(r.snapshot.Status, true, false)
	}
	if r.snapshot.Details.CPUCount > 0 {
		return s.messages.Monitor.NoDisks
	}
	return s.messages.Monitor.WaitingDetails
}
