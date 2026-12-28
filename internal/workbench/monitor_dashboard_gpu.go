package workbench

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/monitoring"
	"motty/internal/remotestats"
)

var dashboardMetricNames = [5]string{"cpu", "memory", "network", "disks", "gpu"}
var hitDashboardDisplay = tree.Sub(dashboardHits, tree.Name("display"))
var hitDashboardGPUSelect = tree.Sub(dashboardHits, tree.Name("gpu-select"))
var hitDashboardGPUView = tree.Sub(dashboardHits, tree.Name("gpu-view"))
var hitDashboardGPULayoutList = tree.Sub(dashboardHits, tree.Name("gpu-layout"))

// dashboardGPUToggleWidth is the layout toggle beside a multi-GPU host's GPU
// page, and dashboardGPUToggleGap the space that keeps its content off it.
const (
	dashboardGPUToggleWidth = float32(32)
	dashboardGPUToggleGap   = float32(8)
	// dashboardGPUCards is how many cards share one GPU row: load, VRAM and the
	// running compute processes.
	dashboardGPUCards        = 3
	dashboardGPUCardHeight   = float32(224)
	dashboardGPUChartRowStep = float32(232)
	// dashboardGPUProcessLimit is how many lines the process card holds; the
	// rest are folded into a trailing "+N" line.
	dashboardGPUProcessLimit = 8
)

func (r *dashboardRow) configureDisplay(p *monitoring.Panel, id string) {
	for i, name := range dashboardMetricNames {
		r.visible[i] = p.Shows(id, name)
	}
	r.visible[4] = r.visible[4] && len(r.snapshot.GPUs) > 0
	r.graphCount = 0
	for _, metric := range [4]int{0, 1, 2, 4} {
		if r.visible[metric] {
			r.graphs[r.graphCount] = metric
			r.graphCount++
		}
	}
	for _, page := range []*int{&r.page, &r.simplePage} {
		if (*page == 1 && !r.visible[3]) || (*page == 2 && !r.visible[2]) || (*page == 3 && !r.visible[4]) {
			*page = 0
		}
	}
}

func dashboardViewValues(r *dashboardRow, simple bool) []int {
	values := []int{0}
	if !simple && r.visible[4] {
		values = append(values, 3)
	}
	if r.visible[3] {
		values = append(values, 1)
	}
	if r.visible[2] {
		values = append(values, 2)
	}
	if simple && r.visible[4] {
		values = append(values, 3)
	}
	return values
}
func (r *dashboardRow) prepareGPU() {
	if len(r.snapshot.GPUs) == 0 {
		r.gpuSeries = nil
		return
	}
	r.gpuChoice = 0
	for i, g := range r.snapshot.GPUs {
		if monitoring.GPUKey(g.Device) == r.gpuKey {
			r.gpuChoice = i
			break
		}
	}
	r.gpuKey = monitoring.GPUKey(r.snapshot.GPUs[r.gpuChoice].Device)
	if r.gpuPrepared == r.gpuKey {
		return
	}
	r.gpuPrepared = r.gpuKey
	duration := float64(0)
	if len(r.x) > 0 && len(r.snapshot.Points) > 0 {
		duration = float64(r.snapshot.Points[len(r.snapshot.Points)-1].At.Sub(r.origin))
	}
	r.prepareGPUSeries(duration)
}

// prepareGPUSeries rebuilds the per-GPU chart data, keeping each chart's cache
// and stable element id so a refresh reuses its canvas.
func (r *dashboardRow) prepareGPUSeries(duration float64) {
	if len(r.gpuSeries) != len(r.snapshot.GPUs) {
		series := make([]dashboardGPUSeries, len(r.snapshot.GPUs))
		for i := range series {
			if i < len(r.gpuSeries) {
				series[i] = r.gpuSeries[i]
			}
			for chart := 0; chart < 2; chart++ {
				series[i].ids[chart] = tree.ID(dashboardHits, fmt.Sprintf("gpu-chart-%s-%d-%d", r.idKey, i, chart))
			}
		}
		r.gpuSeries = series
	}
	for i := range r.gpuSeries {
		series := &r.gpuSeries[i]
		series.x = series.x[:0]
		for chart := range series.values {
			series.values[chart] = series.values[chart][:0]
		}
		if duration <= 0 {
			continue
		}
		for _, p := range r.snapshot.GPUs[i].Points {
			series.x = append(series.x, float32(float64(p.At.Sub(r.origin))/duration))
			for chart := range series.values {
				series.values[chart] = append(series.values[chart], p.Values[chart])
			}
		}
	}
}
func (r *dashboardRow) gpuIndex() int {
	if len(r.snapshot.GPUs) == 0 {
		return 0
	}
	return min(r.gpuChoice, len(r.snapshot.GPUs)-1)
}
func (r *dashboardRow) gpu() (remotestats.GPU, bool) {
	if len(r.snapshot.GPUs) == 0 {
		return remotestats.GPU{}, false
	}
	g := r.snapshot.GPUs[r.gpuIndex()]
	return g.Device, g.Present
}
func dashboardGPUName(g remotestats.GPU) string { return fmt.Sprintf("GPU%d · %s", g.Index, g.Name) }
func dashboardGPUPercent(g remotestats.GPU, present bool) string {
	if !present || g.UtilPercent < 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", g.UtilPercent)
}
func dashboardGPUReading(g remotestats.GPU, present bool) (memory, temperature, power, fan string) {
	memory, temperature, power, fan = "—", "—", "—", "—"
	if !present {
		return
	}
	memory = monitorGPUUsage(g.MemoryUsedBytes, g.MemoryTotalBytes, g.MemoryKnown)
	if g.TemperatureC >= 0 {
		temperature = fmt.Sprintf("%.0f°C", g.TemperatureC)
	}
	if g.PowerWatts >= 0 {
		power = fmt.Sprintf("%.0f W", g.PowerWatts)
		if g.PowerLimitWatts > 0 {
			power = fmt.Sprintf("%.0f / %.0f W", g.PowerWatts, g.PowerLimitWatts)
		}
	}
	if g.FanPercent >= 0 {
		fan = fmt.Sprintf("%.0f%%", g.FanPercent)
	}
	return
}
func dashboardGraphColumns(r *dashboardRow, w float32) int {
	if w < 1000 {
		return min(2, max(1, r.graphCount))
	}
	return max(1, r.graphCount)
}
func dashboardDiskColumns(w float32, n int) int {
	return min(max(1, n), max(1, min(4, int((w+8)/380))))
}

// dashboardGPUToggleShown reports whether the GPU page shows the layout toggle:
// it only has something to arrange when the host has several cards.
func dashboardGPUToggleShown(r *dashboardRow) bool {
	return r.page == 3 && len(r.snapshot.GPUs) > 1
}

// dashboardGPUToggleCount is how many header toggles the GPU page shows: the
// single/multi layout one.
func dashboardGPUToggleCount(r *dashboardRow) int {
	if !dashboardGPUToggleShown(r) {
		return 0
	}
	return 1
}

// dashboardGPUToggleReserve is the width the header keeps free for its toggle
// and the gap between it and the content.
func dashboardGPUToggleReserve(r *dashboardRow) float32 {
	if dashboardGPUToggleCount(r) == 0 {
		return 0
	}
	return dashboardGPUToggleWidth + dashboardGPUToggleGap
}

// dashboardGPUCardWidth is the width the selector card grid gets on the GPU
// page: the layout toggle keeps a column to the right of the cards.
func dashboardGPUCardWidth(r *dashboardRow, w float32) float32 {
	if reserve := dashboardGPUToggleReserve(r); reserve > 0 {
		return max(w-reserve, 120)
	}
	return w
}

func dashboardGPUGridColumns(w float32) int {
	return max(1, min(2, int(w/520)))
}

func dashboardGPUSummaryHeight(r *dashboardRow, w float32) float32 {
	if len(r.snapshot.GPUs) == 0 {
		return 0
	}
	cols := dashboardGPUGridColumns(dashboardGPUCardWidth(r, w))
	return float32((len(r.snapshot.GPUs)+cols-1)/cols)*40 + 8
}

// dashboardGPUProcesses returns the compute processes the snapshot's latest
// reading reported for this card and whether its driver reports them at all.
func dashboardGPUProcesses(r *dashboardRow, g remotestats.GPU) ([]remotestats.GPUProcess, bool) {
	key := monitoring.GPUKey(g)
	for _, sample := range r.snapshot.Sample.GPUs {
		if monitoring.GPUKey(sample) == key {
			return sample.Processes, sample.ProcessesKnown
		}
	}
	return nil, g.ProcessesKnown
}

// dashboardGPUAllActive reports whether the GPU page paints one stacked frame
// per card. A host whose card count dropped to one goes back to the single
// card view even if the layout toggle was left on multi.
func dashboardGPUAllActive(r *dashboardRow) bool {
	return r.gpuAll && len(r.snapshot.GPUs) > 1
}

// dashboardGPUCardColumns is how many cards share one row: load, VRAM and the
// process card sit side by side when the row is wide enough, and wrap below
// each other on a narrow one.
func dashboardGPUCardColumns(w float32) int {
	switch {
	case w >= 840:
		return 3
	case w >= 560:
		return 2
	default:
		return 1
	}
}

// dashboardGPUPlotHeight is the room a GPU's card row takes: one row of three
// cards on a wide host, wrapped onto more rows on a narrow one.
func dashboardGPUPlotHeight(w float32) float32 {
	cols := dashboardGPUCardColumns(w)
	rows := (dashboardGPUCards + cols - 1) / cols
	return float32(rows) * dashboardGPUChartRowStep
}

// dashboardGPUBlockHeight is one stacked frame's height in the multi-GPU view:
// its header, its row of cards and its statistics strip.
func dashboardGPUBlockHeight(w float32) float32 {
	return float32(40) + dashboardGPUPlotHeight(w) + 36
}

func dashboardGPUAllHeight(r *dashboardRow, w float32) float32 {
	height := float32(0)
	for i := range r.snapshot.GPUs {
		if i > 0 {
			height += 12
		}
		height += dashboardGPUBlockHeight(w)
	}
	return height
}

func dashboardGPUProcessMemory(p remotestats.GPUProcess) string {
	if !p.MemoryKnown {
		return "—"
	}
	return monitorBytes(p.MemoryUsedBytes)
}

func (s *State) declareDashboardDisplay(p *monitoring.Panel, h Host, r *dashboardRow, rect gfx.Rect, y float32) {
	if h.ID == 0 {
		return
	}
	m := s.messages.Dashboard
	accessible := m.Display + " · " + h.Label
	anchor := s.declareIconButton(hitDashboardDisplay.At(int(h.ID)), iconSettings, accessible, false, iconButtonQuiet)
	anchor.Absolute().Left(rect.X).Top(y+rect.Y).Size(rect.Width, rect.Height)
	if anchor.Clicked() {
		r.infoOpen = !r.infoOpen
	}
	ui.Menu(anchor, &r.infoOpen, func(menu *ui.MenuItems) {
		menu.WidthRange(240, 300)
		menu.Label(h.Label)
		menu.Label(m.DisplayHint)
		menu.Label(m.DisplayViews)
		labels := [5]string{m.CPU, m.Memory, m.Network, m.Disk, s.messages.Monitor.GPU}
		for metric, name := range dashboardMetricNames {
			missingGPU := metric == 4 && len(r.snapshot.GPUs) == 0
			item := menu.Item(labels[metric]).Checked(p.Shows(h.CatalogID, name))
			if missingGPU {
				item.Description(m.GPUUnavailable)
			}
			if item.Clicked() {
				ui.After(func() { s.toggleDashboardMetric(p, h.CatalogID, name) })
			}
		}
		menu.Separator()
		if menu.Item(m.RestoreDisplay).Clicked() {
			ui.After(func() { delete(p.Display, h.CatalogID); s.reconcileDashboard(); s.save() })
		}
	})
}
func (s *State) toggleDashboardMetric(p *monitoring.Panel, host, name string) {
	if p.Display == nil {
		p.Display = make(map[string]monitoring.Display)
	}
	settings := p.Display[host]
	settings.Hidden = slices.Clone(settings.Hidden)
	if p.Shows(host, name) {
		settings.Hidden = append(settings.Hidden, name)
	} else {
		settings.Hidden = slices.DeleteFunc(settings.Hidden, func(v string) bool { return v == name })
	}
	p.Display[host] = settings
	s.reconcileDashboard()
	s.save()
}

func (s *State) declareDashboardGPUControls(p *monitoring.Panel, h Host, r *dashboardRow, row gfx.Rect, y float32) {
	if h.ID == 0 || len(r.snapshot.GPUs) == 0 {
		return
	}
	if p.Simple {
		if r.simplePage != 0 || !r.visible[4] {
			return
		}
		_, data := dashboardSimpleColumns(row, s.dashboardSimpleHostColumn(row))
		count := 0
		for _, v := range r.visible {
			if v {
				count++
			}
		}
		width := (row.Width - data - 48) / float32(count)
		s.declareDashboardGPUSelect(r, data+float32(count-1)*width+34, y+4, max(70, width-46))
		return
	}
	if r.page != 3 && (r.page != 0 || !r.visible[4]) {
		return
	}
	header := dashboardHeadingHeight(row.Width)
	if r.page == 3 {
		if dashboardGPUToggleShown(r) {
			// The layout toggle switches the page between the selected card's
			// charts and one stacked frame per GPU.
			icon, hint := iconRows2, s.messages.Dashboard.GPUAll
			if dashboardGPUAllActive(r) {
				icon, hint = iconColumns2, s.messages.Dashboard.GPUSingle
			}
			s.declareIconButton(hitDashboardGPULayoutList.At(int(h.ID)), icon, hint, false, iconButtonQuiet).
				Absolute().Left(row.Width-dashboardGPUToggleWidth).Top(y+header).Size(dashboardGPUToggleWidth, 32)
		}
		if dashboardGPUAllActive(r) {
			return
		}
		area := dashboardGPUCardWidth(r, row.Width)
		cols := dashboardGPUGridColumns(area)
		width := (area - float32(cols-1)*8) / float32(cols)
		for i, g := range r.snapshot.GPUs {
			memory, temp, _, _ := dashboardGPUReading(g.Device, g.Present)
			label := fmt.Sprintf("%s   %s · %s · %s", dashboardGPUName(g.Device), dashboardGPUPercent(g.Device, g.Present), memory, temp)
			var b ui.Box
			if i == r.gpuChoice {
				// The selected card keeps the quiet outline; the others stay plain
				// until clicked.
				b = ui.Button(label).Outline().Small().Hit(hitDashboardGPUSelect.At(int(h.ID)*remotestats.MaxGPUs+i), label)
			} else {
				b = ui.Button(label).Ghost().Small().Hit(hitDashboardGPUSelect.At(int(h.ID)*remotestats.MaxGPUs+i), label)
			}
			b.Absolute().Left(float32(i%cols)*(width+8)).Top(y+header+float32(i/cols)*40).Size(width, 32).
				Tooltip(label).Children(func() {
				ui.Text(label).Weight(gfx.WeightMedium).Ellipsis()
			})
		}
		return
	}
	cols := dashboardGraphColumns(r, row.Width)
	width := (row.Width - float32(cols-1)*8) / float32(cols)
	for i, metric := range r.graphs[:r.graphCount] {
		if metric == 4 {
			s.declareDashboardGPUSelect(r, float32(i%cols)*(width+8)+34, y+header+float32(i/cols)*164+5, max(70, width-115))
		}
	}
}

func (s *State) declareDashboardGPUSelect(r *dashboardRow, x, y, width float32) {
	old := r.gpuChoice
	values := make([]int, len(r.snapshot.GPUs))
	for n := range values {
		values[n] = n
	}
	ui.Select(&r.gpuChoice, values, func(n int) string { return dashboardGPUName(r.snapshot.GPUs[n].Device) }).Label(s.messages.Monitor.GPU).Absolute().Left(x).Top(y).Size(width, 26)
	if old != r.gpuChoice {
		r.gpuKey = monitoring.GPUKey(r.snapshot.GPUs[r.gpuChoice].Device)
		r.gpuPrepared = ""
		r.prepareGPU()
	}
}

func (s *State) paintDashboardGPUChart(c *gfx.Canvas, r *dashboardRow, b gfx.Rect, index int) {
	s.paintDashboardGPUChartFor(c, r, b, r.gpuIndex(), index)
}

func (s *State) paintDashboardGPUChartFor(c *gfx.Canvas, r *dashboardRow, b gfx.Rect, gpuIndex, index int) {
	if gpuIndex < 0 || gpuIndex >= len(r.snapshot.GPUs) || gpuIndex >= len(r.gpuSeries) {
		return
	}
	history := r.snapshot.GPUs[gpuIndex]
	g, present := history.Device, history.Present
	series := &r.gpuSeries[gpuIndex]
	label := s.messages.Monitor.Utilization
	if index == 1 {
		label = s.messages.Monitor.GPUMemory
	}
	if len(series.x) == 0 || !present || (index == 0 && g.UtilPercent < 0) || (index == 1 && g.MemoryTotalBytes == 0 && !g.MemoryKnown && g.MemoryUsedBytes == 0) {
		monitorCenter(c, s.messages.Monitor.GPUMetricsUnavailable, b, 12, s.pal.muted, gfx.WeightRegular)
		return
	}
	cache := &series.charts[index]
	size := gfx.Size{Width: b.Width, Height: b.Height}
	theme := s.Theme()
	theme.Border = gfx.Color{}
	focused := c.Focused() == series.ids[index]
	if cache.version == r.snapshot.Version && cache.size == size && cache.theme == theme && cache.language == s.language && cache.scale == c.PixelScale() && cache.focused == focused {
		c.Embed(&cache.canvas, gfx.Point{X: b.X, Y: b.Y}, 0)
		return
	}
	green, blue, _ := s.dashboardColors()
	color := green
	if index == 1 {
		color = blue
	}
	cache.canvas.BeginEmbedded(c, 0)
	cache.series[0].color = color
	cache.series[0].label = label
	cache.series[0].values = series.values[index]
	options := monitorChartOptions{xMin: 0, xMax: 1, fixedY: true, yMin: 0, yMax: 100, xTicks: 3, formatX: r.clock, formatY: dashboardPercent, label: label, focused: focused}
	if index == 1 {
		options.fixedY = g.MemoryTotalBytes > 0
		options.yMax = float32(float64(g.MemoryTotalBytes) / (1 << 30))
		options.formatY = func(dst []byte, v float32) []byte {
			dst = strconv.AppendFloat(dst, float64(v), 'f', 0, 32)
			return append(dst, " GiB"...)
		}
	}
	paintMonitorTrend(&cache.canvas, gfx.Rect{Width: b.Width, Height: b.Height}, series.ids[index], series.x, cache.series[:1], options)
	cache.canvas.EndFrame()
	cache.version, cache.size, cache.theme = r.snapshot.Version, size, theme
	cache.language, cache.scale, cache.focused = s.language, c.PixelScale(), focused
	c.Embed(&cache.canvas, gfx.Point{X: b.X, Y: b.Y}, 0)
}
func (s *State) paintDashboardGPUSummary(c *gfx.Canvas, r *dashboardRow, b gfx.Rect) {
	area := dashboardGPUCardWidth(r, b.Width)
	cols := dashboardGPUGridColumns(area)
	width := (area - float32(cols-1)*8) / float32(cols)
	for i, g := range r.snapshot.GPUs {
		box := gfx.Rect{X: b.X + float32(i%cols)*(width+8), Y: b.Y + float32(i/cols)*40, Width: width, Height: 32}
		if !s.dashboardShown(box) {
			continue
		}
		memory, temp, _, _ := dashboardGPUReading(g.Device, g.Present)
		paintRoundedBorder(c, box, cornerPx(6), 1, s.pal.line, s.pal.workspace)
		monitorLabel(c, fmt.Sprintf("%s   %s · %s · %s", dashboardGPUName(g.Device), dashboardGPUPercent(g.Device, g.Present), memory, temp), box.Inset(gfx.All(7)), 12, s.pal.text, gfx.WeightRegular)
	}
}

// paintDashboardGPUChartBox paints one titled chart card: its label and
// reading on the header row, the plot below.
func (s *State) paintDashboardGPUChartBox(c *gfx.Canvas, r *dashboardRow, b gfx.Rect, gpuIndex, index int, g remotestats.GPU, present bool, memory string) {
	m := s.messages.Monitor
	label := m.Utilization
	if index == 1 {
		label = m.GPUMemory
	}
	paintRoundedBorder(c, b, cornerPx(7), 1, s.pal.line, s.pal.workspace)
	monitorLabel(c, label, gfx.Rect{X: b.X + 12, Y: b.Y + 6, Width: b.Width / 2, Height: 28}, 13, s.pal.text, gfx.WeightMedium)
	value := dashboardGPUPercent(g, present)
	if index == 1 {
		value = memory
	}
	monitorRight(c, value, gfx.Rect{X: b.X + b.Width/2, Y: b.Y + 6, Width: b.Width/2 - 12, Height: 28}, 16, s.pal.text, gfx.WeightSemibold)
	s.paintDashboardGPUChartFor(c, r, gfx.Rect{X: b.X + 4, Y: b.Y + 38, Width: b.Width - 8, Height: b.Height - 42}, gpuIndex, index)
}

// paintDashboardGPUStats paints the temperature, power and fan strip of a card.
func (s *State) paintDashboardGPUStats(c *gfx.Canvas, b gfx.Rect, g remotestats.GPU, present bool) {
	_, temp, power, fan := dashboardGPUReading(g, present)
	paintRoundedBorder(c, b, cornerPx(6), 1, s.pal.line, s.pal.workspace)
	for i, text := range [3]string{s.messages.Monitor.Temperature + " " + temp, s.messages.Monitor.Power + " " + power, s.messages.Dashboard.Fan + " " + fan} {
		box := gfx.Rect{X: b.X + float32(i)*b.Width/3, Y: b.Y, Width: b.Width / 3, Height: b.Height}
		monitorCenter(c, text, box, 13, s.pal.text, gfx.WeightMedium)
		if i > 0 {
			c.Fill(gfx.Rect{X: box.X, Y: b.Y + 9, Width: 1, Height: 18}, s.pal.line)
		}
	}
}

// paintDashboardGPUProcesses paints the running compute processes card, on the
// same row as the load and VRAM charts, with the memory each holds.
func (s *State) paintDashboardGPUProcesses(c *gfx.Canvas, r *dashboardRow, g remotestats.GPU, b gfx.Rect) {
	processes, known := dashboardGPUProcesses(r, g)
	m, pal := s.messages.Monitor, s.pal
	paintRoundedBorder(c, b, cornerPx(7), 1, pal.line, pal.workspace)
	monitorLabel(c, m.Processes, gfx.Rect{X: b.X + 12, Y: b.Y + 6, Width: b.Width - 24, Height: 28}, 13, pal.text, gfx.WeightMedium)
	y := b.Y + 40
	if !known {
		monitorLabel(c, m.Unavailable, gfx.Rect{X: b.X + 12, Y: y, Width: b.Width - 24, Height: 20}, 11.5, pal.muted, gfx.WeightRegular)
		return
	}
	if len(processes) == 0 {
		monitorLabel(c, m.NoProcesses, gfx.Rect{X: b.X + 12, Y: y, Width: b.Width - 24, Height: 20}, 11.5, pal.muted, gfx.WeightRegular)
		return
	}
	limit := min(len(processes), dashboardGPUProcessLimit)
	overflow := len(processes) > limit
	if overflow {
		limit--
	}
	for i := 0; i < limit; i++ {
		process := processes[i]
		name := fmt.Sprintf("%s · PID %d", process.Name, process.PID)
		monitorLabel(c, name, gfx.Rect{X: b.X + 12, Y: y, Width: max(b.Width-152, 60), Height: 20}, 11.5, pal.text, gfx.WeightRegular)
		memory := dashboardGPUProcessMemory(process)
		monitorRight(c, memory, gfx.Rect{X: b.X + b.Width - 140, Y: y, Width: 128, Height: 20}, 11.5, pal.muted, gfx.WeightRegular)
		y += 20
	}
	if overflow {
		monitorLabel(c, fmt.Sprintf("… +%d", len(processes)-limit), gfx.Rect{X: b.X + 12, Y: y, Width: b.Width - 24, Height: 20}, 11, pal.muted, gfx.WeightRegular)
	}
}

func (s *State) paintDashboardGPUView(c *gfx.Canvas, r *dashboardRow, b gfx.Rect) {
	if dashboardGPUAllActive(r) {
		s.paintDashboardGPUAll(c, r, b)
		return
	}
	y := b.Y + dashboardGPUSummaryHeight(r, b.Width)
	cols := dashboardGPUCardColumns(b.Width)
	width := (b.Width - float32(cols-1)*8) / float32(cols)
	index := r.gpuIndex()
	g, present := r.gpu()
	memory, _, _, _ := dashboardGPUReading(g, present)
	for i := 0; i < dashboardGPUCards; i++ {
		box := gfx.Rect{X: b.X + float32(i%cols)*(width+8), Y: y + float32(i/cols)*dashboardGPUChartRowStep, Width: width, Height: dashboardGPUCardHeight}
		if !s.dashboardShown(box) {
			continue
		}
		if i == dashboardGPUCards-1 {
			s.paintDashboardGPUProcesses(c, r, g, box)
			continue
		}
		s.paintDashboardGPUChartBox(c, r, box, index, i, g, present, memory)
	}
	y += dashboardGPUPlotHeight(b.Width)
	stats := gfx.Rect{X: b.X, Y: y, Width: b.Width, Height: 36}
	if s.dashboardShown(stats) {
		s.paintDashboardGPUStats(c, stats, g, present)
	}
}

// paintDashboardGPUAll paints one stacked frame per GPU: its header, its row of
// load, VRAM and process cards, and its statistics strip.
func (s *State) paintDashboardGPUAll(c *gfx.Canvas, r *dashboardRow, b gfx.Rect) {
	pal := s.pal
	fontSize := s.Theme().Metrics.FontSizeM
	y := b.Y
	cols := dashboardGPUCardColumns(b.Width)
	width := (b.Width - float32(cols-1)*8) / float32(cols)
	for index, history := range r.snapshot.GPUs {
		if index > 0 {
			y += 12
		}
		g, present := history.Device, history.Present
		memory, temp, _, _ := dashboardGPUReading(g, present)
		headerW := b.Width
		if index == 0 {
			if reserve := dashboardGPUToggleReserve(r); reserve > 0 {
				headerW = max(b.Width-reserve, 120)
			}
		}
		head := gfx.Rect{X: b.X, Y: y, Width: headerW, Height: 32}
		if s.dashboardShown(head) {
			paintRoundedBorder(c, head, cornerPx(6), 1, pal.line, pal.workspace)
			label := fmt.Sprintf("%s   %s · %s · %s", dashboardGPUName(g), dashboardGPUPercent(g, present), memory, temp)
			monitorLabel(c, label, gfx.Rect{X: head.X + 12, Y: head.Y + 7, Width: max(headerW-24, 40), Height: 18}, fontSize, pal.text, gfx.WeightMedium)
		}
		y += 40
		for card := 0; card < dashboardGPUCards; card++ {
			box := gfx.Rect{X: b.X + float32(card%cols)*(width+8), Y: y + float32(card/cols)*dashboardGPUChartRowStep, Width: width, Height: dashboardGPUCardHeight}
			if !s.dashboardShown(box) {
				continue
			}
			if card == dashboardGPUCards-1 {
				s.paintDashboardGPUProcesses(c, r, g, box)
				continue
			}
			s.paintDashboardGPUChartBox(c, r, box, index, card, g, present, memory)
		}
		y += dashboardGPUPlotHeight(b.Width)
		stats := gfx.Rect{X: b.X, Y: y, Width: b.Width, Height: 36}
		if s.dashboardShown(stats) {
			s.paintDashboardGPUStats(c, stats, g, present)
		}
		y += 36
	}
}

func (s *State) paintDashboardGPUSimple(c *gfx.Canvas, r *dashboardRow, b gfx.Rect) {
	labels := [5]string{s.messages.Monitor.GPU, s.messages.Monitor.Utilization, s.messages.Monitor.GPUMemory, s.messages.Monitor.Temperature, s.messages.Monitor.Power}
	positions := [6]float32{0, .30, .43, .65, .79, 1}
	for i, label := range labels {
		monitorLabel(c, label, gfx.Rect{X: b.X + b.Width*positions[i], Y: b.Y + 8, Width: b.Width*(positions[i+1]-positions[i]) - 8, Height: 18}, 11, s.pal.muted, gfx.WeightMedium)
	}
	for n, g := range r.snapshot.GPUs {
		memory, temp, power, _ := dashboardGPUReading(g.Device, g.Present)
		cells := [5]string{dashboardGPUName(g.Device), dashboardGPUPercent(g.Device, g.Present), memory, temp, power}
		for i, value := range cells {
			monitorLabel(c, value, gfx.Rect{X: b.X + b.Width*positions[i], Y: b.Y + 30 + float32(n)*30, Width: b.Width*(positions[i+1]-positions[i]) - 8, Height: 26}, 12, s.pal.text, gfx.WeightRegular)
		}
	}
}
