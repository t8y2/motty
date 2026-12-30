package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/slurm"
)

func (s *State) slurmText() *i18n.SlurmMessages { return i18n.Slurm(s.language) }

func (s *State) slurmPage(page slurmPage) {
	s.remote.slurm.switchPage(page)
	s.refreshSlurm()
}

func (s *State) declareSlurm() {
	v, m := s.remote.slurm, s.slurmText()
	busy := s.remote.loading
	if !busy && !v.pending && v.config != s.slurmConfig() {
		v.pending = true
		s.postRemoteToolsUpdate(func(s *State) {
			v.pending = false
			if s.remote.loading || s.remote.slurm != v || v.config == s.slurmConfig() {
				return
			}
			v.applyConfig(s.slurmConfig())
			if v.page == slurmMonitor && s.remote.auto.enabled {
				s.refreshSlurm()
			}
		})
	}
	rp := s.remoteColors()
	ui.Column().Fill().Background(rp.shell).EllipsisTooltip(true).Children(func() {
		ui.Flow().FillWidth().Shrink(0).Background(rp.recessed).PadSides(8, 16, 8, 16).Gap(10).LineGap(6).Items(ui.Center).Children(func() {
			next := v.page
			width := s.viewport.Width
			tabWidth := min(float32(360), width-32)
			available := width - 32 - 10 - 54 - max(130, s.remoteAutoWidth())
			minTabs := float32(156)
			if s.language == i18n.English || s.language == i18n.Russian {
				minTabs = 232
			}
			if available >= minTabs {
				tabWidth = min(tabWidth, available)
			}
			if ui.Choice(&next, []slurmPage{slurmJobs, slurmNodes, slurmMonitor}, func(p slurmPage) string { return []string{m.Jobs, m.Nodes, m.Monitor}[p] }).Width(tabWidth).Height(32).Disabled(busy).Changed() {
				ui.After(func() { s.slurmPage(next) })
			}
			ui.Row().Height(30).Grow(1).Gap(6).Items(ui.Center).Children(func() {
				ui.Spacer()
				s.remoteWindow.declareRefreshControls()
			})
		})
		if v.page == slurmMonitor {
			s.slurmMonitoring()
		} else {
			s.slurmFilters()
			s.slurmTable(s.viewport.Width < 720)
		}
		s.slurmFooter()
	})
}

func (s *State) slurmFilters() {
	v, m := s.remote.slurm, s.slurmText()
	width, busy := s.viewport.Width, s.remote.loading
	jobs := v.page == slurmJobs
	parts, states := []string{""}, []string{""}
	add := func(xs *[]string, value string) {
		for item := range strings.SplitSeq(value, ",") {
			if !slices.Contains(*xs, item) {
				*xs = append(*xs, item)
			}
		}
	}
	var running, waiting int
	if jobs {
		items := v.jobs
		if v.filter == "finished" {
			items = v.finished
		}
		for _, j := range items {
			add(&parts, j.Partition)
		}
		for _, j := range v.jobs {
			switch j.State {
			case "RUNNING":
				running++
			case "PENDING":
				waiting++
			}
		}
	} else {
		for _, n := range v.nodes {
			add(&parts, n.Partitions)
			add(&states, n.State)
		}
	}
	reset := func() { clear(v.selected); v.list = ui.ListState{} }
	ui.Flow().FillWidth().Shrink(0).Gap(8).LineGap(6).PadSides(8, 16, 8, 16).Items(ui.Center).Children(func() {
		search := m.SearchNodes
		if jobs {
			search = m.SearchJobs
		}
		field := ui.TextField(&v.searchField, search, search).Icon(lucideIcons[iconSearch]).Width(min(310, max(134, width-854))).Height(30)
		if v.query.RuneCount() > 0 {
			field = field.Action(lucideIcons[iconClose], s.messages.Tools.RemoteSearchClear)
		}
		if field.ActionClicked() {
			v.clearSearch()
			reset()
		}
		if field.Changed() {
			reset()
		}
		filters := func() {
			if jobs {
				if ui.Select(&v.all, []bool{false, true}, func(all bool) string {
					if all {
						return m.Everyone
					}
					return m.Mine
				}).Width(112).Height(30).Disabled(busy).Changed() {
					ui.After(func() { v.jobs = nil; v.expand = false; s.slurmPage(slurmJobs) })
				}
				old := v.filter
				name := func(value string) string {
					switch value {
					case "finished":
						return m.Finished
					case "RUNNING":
						return fmt.Sprintf("%s %d", m.Running, running)
					case "PENDING":
						return fmt.Sprintf("%s %d", m.Pending, waiting)
					}
					return fmt.Sprintf("%s %d", m.All, len(v.jobs))
				}
				options := []string{"", "RUNNING", "PENDING", "finished"}
				var changed bool
				if width >= 1060 {
					changed = ui.Choice(&v.filter, options, name).Width(420).Height(30).Disabled(busy).Changed()
				} else {
					changed = ui.Select(&v.filter, options, name).Width(126).Height(30).Disabled(busy).Changed()
				}
				if changed {
					reset()
					if old == "finished" || v.filter == "finished" {
						v.partition = ""
						v.finished = nil
						v.note = ""
						ui.After(s.refreshSlurm)
					}
				}
			} else {
				if ui.Select(&v.nodeState, states, func(x string) string {
					if x == "" {
						return m.States
					}
					return s.slurmState(x)
				}).Width(122).Height(30).Changed() {
					reset()
				}
			}
			if ui.Select(&v.partition, parts, func(x string) string {
				if x == "" {
					return m.Partitions
				}
				return x
			}).Width(120).Height(30).Changed() {
				reset()
			}
		}
		if width < 665 {
			text := m.Filter
			var count int
			for _, active := range []bool{jobs && v.all, v.partition != "", v.nodeState != "", v.filter != ""} {
				if active {
					count++
				}
			}
			if count > 0 {
				text += fmt.Sprintf(" (%d)", count)
			}
			button := ui.Button(text).Small().Icon(lucideIcons[iconSliders]).Outline().Height(30)
			if button.Clicked() {
				v.filterMenu = !v.filterMenu
			}
			ui.Popover(button, &v.filterMenu, ui.PopoverSpec{Align: ui.End, Width: 174, ConsumeOutsidePress: true}, func() {
				ui.Column().FillWidth().Gap(6).Items(ui.Center).Children(filters)
			})
		} else {
			filters()
		}
		ui.Spacer()
		if jobs {
			if v.expand && v.filter != "finished" && ui.Button(m.Collapse).Ghost().Small().Disabled(busy).Clicked() {
				ui.After(s.toggleSlurmArrays)
			}
			if ui.Button(m.Submit).Primary().Small().Disabled(busy).Clicked() {
				ui.After(func() { v.submit = true })
			}
		} else if ui.Button(m.Allocate).Primary().Small().Disabled(busy || v.stale).Clicked() {
			ui.After(func() { v.requestNode(slurm.Node{}) })
		}
	})
}

func (s *State) toggleSlurmArrays() {
	v := s.remote.slurm
	v.expand = !v.expand
	clear(v.selected)
	v.list = ui.ListState{}
	s.refreshSlurm()
}

func (s *State) slurmFooter() {
	v, m := s.remote.slurm, s.slurmText()
	rp := s.remoteColors()
	ui.Row().Height(32).PadX(12).Gap(8).FillWidth().Shrink(0).Items(ui.Center).Background(rp.recessed).Children(func() {
		if v.page == slurmMonitor {
			ui.Text(s.slurmModeLabel(v.config.Mode)).Color(rp.muted).FontSize(12).Shrink(0)
			count := 0
			for _, watch := range v.steps {
				count += watch.Count()
			}
			if count > 0 {
				ui.Text(fmt.Sprintf(m.StepActive, count)).Color(rp.muted).FontSize(12).Ellipsis()
			}
		} else if v.page == slurmNodes && !v.stale {
			s.slurmSummary()
		}
		msg := s.slurmStatus()
		c := rp.muted
		if v.err != nil || v.failure != "" {
			c = rp.red
		}
		if t := s.remote.collectedAt; !t.IsZero() && (v.stale || msg == "" && s.viewport.Width >= 560) {
			if msg != "" {
				msg += "  "
			}
			msg += m.Stale + " " + t.Format("15:04:05")
		}
		ui.Text(msg).FontSize(12).Color(c).Grow(1).Basis(0).MinWidth(0).TextEnd().Ellipsis()
		if v.page == slurmMonitor && ui.Button(s.messages.NavSettings).Icon(lucideIcons[iconSettings]).IconOnly().Ghost().Size(26, 26).Tooltip(s.messages.NavSettings).Clicked() {
			ui.After(s.openSlurmSettings)
		}
	})
}

func (s *State) slurmState(x string) string {
	m := s.slurmText()
	switch x {
	case "RUNNING":
		return m.Running
	case "PENDING":
		return m.Pending
	case "IDLE":
		return m.Idle
	case "MIXED":
		return m.Mixed
	case "ALLOCATED":
		return m.Allocated
	case "Resources":
		return m.Resources
	case "Priority":
		return m.Priority
	case "":
		return m.Gone
	}
	return x
}

func slurmPair(a, b int, mem bool) string {
	if a < 0 || b <= 0 {
		return "—"
	}
	if mem {
		number := func(n int) string { return strings.TrimSuffix(strconv.FormatFloat(float64(n)/1024, 'f', 1, 64), ".0") }
		return number(a) + "/" + number(b)
	}
	return fmt.Sprintf("%d/%d", a, b)
}

func (s *State) slurmSummary() {
	v, m := s.remote.slurm, s.slurmText()
	var cpu, used, mem, reserved, gpu, allocated int
	for _, n := range v.nodes {
		if n.CPUs >= 0 && n.AllocCPUs >= 0 {
			cpu += n.CPUs
			used += n.AllocCPUs
		}
		if n.Memory >= 0 && n.AllocMemory >= 0 {
			mem += n.Memory
			reserved += n.AllocMemory
		}
		if n.GPUs > 0 {
			gpu += n.GPUs
			if n.AllocGPUs < 0 {
				allocated = -1
			} else if allocated >= 0 {
				allocated += n.AllocGPUs
			}
		}
	}
	if s.remote.slurm.err != nil {
		return
	}
	items := []string{fmt.Sprintf("%s %d", m.Nodes, len(v.nodes)), m.Allocated + " CPU " + slurmPair(used, cpu, false)}
	if gpu > 0 {
		items = append(items, "GPU "+slurmPair(allocated, gpu, false))
	}
	if s.viewport.Width >= 780 {
		items = append(items, m.Memory+" "+slurmPair(reserved, mem, true))
	}
	ui.Text(strings.Join(items, "    ")).FontSize(12).Color(s.pal.muted).Ellipsis()
}

func (s *State) slurmTable(narrow bool) {
	v, m := s.remote.slurm, s.slurmText()
	jobs := v.page == slurmJobs
	entries := v.jobs
	reason := m.Reason
	if v.filter == "finished" {
		entries = v.finished
		reason = m.Exit
	}
	query := strings.ToLower(strings.TrimSpace(v.query.String()))
	match := func(partition, value string) bool {
		return (v.partition == "" || slices.Contains(strings.Split(partition, ","), v.partition)) && (query == "" || strings.Contains(strings.ToLower(value), query))
	}
	var rows []int
	var selected []slurm.Job
	hasArrays := slices.ContainsFunc(entries, func(j slurm.Job) bool { return strings.Contains(j.ID, "_[") })
	if jobs {
		for i, j := range entries {
			if (v.filter == "" || v.filter == "finished" || j.State == v.filter) && match(j.Partition, j.ID+" "+j.Name+" "+j.User+" "+j.Nodes) {
				if v.focusJob != "" && (j.ID == v.focusJob || strings.HasPrefix(j.ID, v.focusJob+"_")) {
					v.list.ScrollIntoView(len(rows))
					v.focusJob = ""
				}
				rows = append(rows, i)
				if v.selected[j.Key()] {
					selected = append(selected, j)
				}
			}
		}
	} else {
		for i, n := range v.nodes {
			if (v.nodeState == "" || v.nodeState == n.State) && match(n.Partitions, n.Name+" "+n.GRES) {
				rows = append(rows, i)
			}
		}
	}
	rp := s.remoteColors()
	// Node names must not absorb the remaining width on a wide display.
	nodeWidth := max(float32(76), min(float32(112), s.viewport.Width-305))
	compact := s.viewport.Width < 520
	stateWidth := float32(106)
	if compact {
		stateWidth = 80
	}
	open := func(i int) {
		if jobs {
			j := entries[i]
			v.job = &j
			v.detailGroups = map[int]string{0: m.Jobs, 9: m.ResourceGroup}
			why := j.Reason
			if why == "None" || why == "(null)" {
				why = ""
			}
			v.detail = [][2]string{{"ID", j.ID}, {m.User, j.User}, {m.State, s.slurmState(j.State)}, {reason, why}, {m.Partition, j.Partition}, {m.Nodes, j.Nodes}, {m.Queued, j.Submitted}, {m.Elapsed, j.Elapsed}, {m.Limit, j.Limit}, {"CPU", strconv.Itoa(j.CPUs)}, {"GPU", s.slurmGPU(j)}}
		} else {
			n := v.nodes[i]
			v.node = &n
			v.detailGroups = map[int]string{0: m.Node, 4: m.Allocated}
			v.detail = [][2]string{{m.State, s.slurmState(n.State)}, {m.Partition, n.Partitions}, {m.Reason, n.Reason}, {m.Load, n.Load}, {"CPU", slurmPair(n.AllocCPUs, n.CPUs, false)}, {m.Memory, slurmPair(n.AllocMemory, n.Memory, true)}, {"GPU", slurmPair(n.AllocGPUs, n.GPUs, false)}, {"GRES", n.GRES}}
		}
	}
	// Header and rows share widths. Small docks keep identity and state visible.
	row := func(i int) {
		header := i < 0
		cell := func(value string, width float32, end bool) {
			c := rp.text
			if header {
				c = rp.muted
			}
			if value == "" {
				value = "—"
			}
			b := ui.Text(value).Color(c).Ellipsis().FontSize(12)
			if width == 0 {
				b.Grow(1).Basis(0).MinWidth(0)
			} else {
				b.Width(width).Shrink(0)
			}
			if end {
				b.TextEnd()
			}
		}
		status := func(code, reason string) {
			if header {
				cell(m.State, stateWidth, false)
				return
			}
			c := rp.muted
			switch code {
			case "RUNNING", "IDLE":
				c = rp.green
			case "MIXED", "ALLOCATED":
				c = rp.blue
			case "PENDING":
				c = rp.amber
			default:
				if strings.Contains(code, "DOWN") || strings.Contains(code, "DRAIN") {
					c = rp.red
				}
			}
			ui.Column().Width(stateWidth).Shrink(0).Children(func() {
				ui.Row().FillWidth().Gap(6).Items(ui.Center).Children(func() {
					ui.Slot().Size(6, 6).Radius(3).Background(c)
					ui.Text(s.slurmState(code)).FontSize(12).Color(c).Ellipsis()
				})
				if code == "PENDING" && reason != "" {
					ui.Text(s.slurmState(reason)).FontSize(11).Color(rp.muted).Ellipsis()
				}
			})
		}
		identity := func(label string, w float32) {
			button := ui.ButtonBase(label).Ghost().Width(w).Height(30).Shrink(0).Justify(ui.Start).Items(ui.Center).PadX(0).Tooltip(label)
			button.Children(func() { ui.Text(label).FontSize(12).Ellipsis().Color(rp.text) })
			if jobs {
				s.slurmJobMenu(button, entries[i])
			}
			if button.Clicked() {
				ui.After(func() { open(i) })
			}
		}
		if jobs {
			j := slurm.Job{ID: "ID", Name: m.Name, User: m.User, Partition: m.Partition, Elapsed: m.Elapsed, Nodes: m.Nodes}
			cpu, gpu := "CPU", "GPU"
			if !header {
				j = entries[i]
				cpu = strconv.Itoa(j.CPUs)
				gpu = s.slurmGPU(j)
			}
			if v.filter != "finished" && (!v.all || hasArrays) {
				if header {
					ui.Slot().Width(24)
				} else if strings.Contains(j.ID, "_[") {
					if ui.Button(m.Expand).Ghost().Icon(lucideIcons[iconChevronRight]).IconOnly().Size(24, 24).Tooltip(m.Expand).Disabled(s.remote.loading).Clicked() {
						ui.After(s.toggleSlurmArrays)
					}
				} else if v.all {
					ui.Slot().Width(24)
				} else {
					checked := v.selected[j.Key()]
					if ui.Checkbox(&checked, "").Label(j.ID).Width(24).Disabled(!j.Actionable() || s.remote.loading || v.stale).Changed() {
						if checked {
							v.selected[j.Key()] = true
						} else {
							delete(v.selected, j.Key())
						}
					}
				}
			}
			if compact {
				if header {
					cell(m.Name+" / ID", 0, false)
				} else {
					ui.Column().Grow(1).Basis(0).MinWidth(0).Children(func() {
						ui.Text(j.Name).FontSize(12).Ellipsis()
						ui.Text(j.ID).FontSize(11).Color(rp.muted).Ellipsis()
					})
				}
			} else {
				if header {
					cell("ID", 108, false)
				} else {
					ui.Key(j.Key())
					identity(j.ID, 108)
				}
				cell(j.Name, 0, false)
			}
			if v.all && !narrow {
				cell(j.User, 86, false)
			}
			status(j.State, j.Reason)
			if !narrow {
				cell(j.Partition, 88, false)
				cell(cpu, 42, true)
			}
			cell(gpu, 62, true)
			if !narrow && (!v.all || s.viewport.Width >= 840) {
				cell(j.Elapsed, 88, true)
			}
			if s.viewport.Width >= 900 {
				ui.Slot().Width(10).Shrink(0)
				cell(j.Nodes, nodeWidth, false)
			}
		} else {
			n := slurm.Node{Name: m.Node, Partitions: m.Partition}
			cpu, mem, gpu := "CPU", m.Memory, "GPU"
			if !header {
				n = v.nodes[i]
				cpu = slurmPair(n.AllocCPUs, n.CPUs, false)
				mem = slurmPair(n.AllocMemory, n.Memory, true)
				gpu = slurmPair(n.AllocGPUs, n.GPUs, false)
			}
			if header {
				cell(m.Node, nodeWidth, false)
			} else {
				identity(n.Name, nodeWidth)
			}
			if !narrow {
				cell(n.Partitions, 112, false)
			}
			status(n.State, "")
			if narrow {
				cell(cpu, 0, true)
				cell(gpu, 56, true)
			} else {
				cell(cpu, 90, true)
				cell(mem, 132, true)
				cell(gpu, 74, true)
				if s.viewport.Width >= 840 {
					gres := slurmGPUModels(n.GRES)
					if header {
						gres = m.GPUModel
					}
					ui.Slot().Width(10).Shrink(0)
					cell(gres, 0, false)
				}
			}
		}
	}
	ui.Row().Height(28).PadX(12).Shrink(0).FillWidth().Gap(8).Items(ui.Center).Background(rp.recessed).Children(func() { row(-1) })
	if len(rows) == 0 {
		ui.Text(m.Empty).Color(rp.muted).Grow(1).TextCenter()
	} else {
		ui.List(&v.list, len(rows), func(r ui.ListRow) {
			if r.Index < 0 || r.Index >= len(rows) {
				return
			}
			i := rows[r.Index]
			label := ""
			if jobs {
				label = entries[i].ID + " " + entries[i].Name
			} else {
				label = v.nodes[i].Name + " " + v.nodes[i].Partitions
			}
			r.Element.Height(40).Items(ui.Center).Children(func() {
				line := ui.Row().FillWidth().Height(40).PadX(12).Items(ui.Center).Gap(8)
				if jobs {
					ui.Key(entries[i].Key())
				}
				line.HitWith(ui.ID(), label, gfx.HitOptions{Role: gfx.RoleButton}).Hover(ui.Look{}.Background(rp.rowHover))
				if jobs && v.selected[entries[i].Key()] {
					line.Background(rp.blueSoft)
				}
				line.Children(func() { row(i) })
				if jobs {
					s.slurmJobMenu(line, entries[i])
				}
				if line.Clicked() {
					ui.After(func() { open(i) })
				}
			})
		}).Grow(1).Basis(0).MinHeight(0).Scrollbars().Label([]string{m.Jobs, m.Nodes}[v.page])
	}
	if len(selected) > 0 {
		ui.Flow().FillWidth().Background(rp.blueSoft).PadSides(8, 12, 8, 12).Gap(8).Shrink(0).Items(ui.Center).Children(func() {
			ui.Text(fmt.Sprintf(m.Selected, len(selected))).Color(rp.blue)
			if ui.Button(s.messages.Tools.RemoteClearSelection).Ghost().Small().Clicked() {
				ui.After(func() { clear(v.selected) })
			}
			ui.Spacer()
			if ui.Button(m.Watch).Primary().Small().Disabled(s.remote.loading || v.stale).Clicked() {
				ui.After(func() { s.watchSlurm(selected) })
			}
			if ui.Button(m.Cancel).Small().Outline().Disabled(s.remote.loading || v.stale || len(selected) > 256).Clicked() {
				ui.After(func() { v.confirm = selected })
			}
		})
	}
}

const (
	slurmEfficiency = iota
	slurmAnon
	slurmTotal
	slurmSM
	slurmVRAM
	slurmPeak
	slurmCores
	slurmCache
	slurmCardUtil
	slurmCardMemory
	slurmMetricCount
)

func slurmValues(sample slurm.Sample, ok bool) [slurmMetricCount]float64 {
	if !ok {
		var values [slurmMetricCount]float64
		for i := range values {
			values[i] = -1
		}
		return values
	}
	total, anon := sample.Node.MemoryMiB()
	sm, vram := sample.Node.GPUUsage()
	cores := -1.0
	if sample.Efficiency >= 0 && sample.CPUs > 0 {
		cores = sample.Efficiency * float64(sample.CPUs) / 100
	}
	cache := -1.0
	if n := sample.Node; n != nil && n.Cache != nil && *n.Cache >= 0 {
		cache = float64(*n.Cache) / (1 << 20)
	}
	util, used := sample.Node.CardUsage()
	return [slurmMetricCount]float64{sample.Efficiency, anon, total, sm, vram, sample.Peak, cores, cache, util, used}
}

func slurmReading(metric int, value float64) string {
	if value < 0 {
		return "—"
	}
	switch metric {
	case slurmEfficiency, slurmSM, slurmCardUtil:
		if value > 0 && value < 0.1 {
			return "<0.1%"
		}
		return fmt.Sprintf("%.1f%%", value)
	case slurmCores:
		if value > 0 && value < 0.01 {
			return "<0.01"
		}
		return fmt.Sprintf("%.2f", value)
	default:
		if value >= 1024 {
			return fmt.Sprintf("%.2f GiB", value/1024)
		}
		return fmt.Sprintf("%.1f MiB", value)
	}
}

// Keep both sides in the same unit and avoid rounding small, nonzero readings to zero.
func slurmMemoryPair(used, capacity float64) string {
	if used < 0 && capacity <= 0 {
		return "—"
	}
	scale, unit := 1.0, " MiB"
	if max(used, capacity) >= 1024 {
		scale, unit = 1024, " GiB"
	}
	number := func(v float64) string {
		if v < 0 {
			return "—"
		}
		v /= scale
		if v > 0 && v < 0.1 {
			return "<0.1"
		}
		return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
	}
	if capacity <= 0 {
		capacity = -1
	}
	return number(used) + "/" + number(capacity) + unit
}

func slurmResourceReading(metric int, value float64, j slurm.Job, node *slurm.NodeSample) string {
	switch metric {
	case slurmEfficiency:
		if value >= 0 && node.Estimated() {
			return "≈ " + slurmReading(metric, value)
		}
	case slurmTotal:
		return slurmMemoryPair(value, j.MemoryMiB)
	case slurmCardMemory:
		return slurmMemoryPair(value, node.CardCapacityMiB())
	case slurmCores:
		if j.CPUs > 0 {
			return slurmReading(metric, value) + "/" + strconv.Itoa(j.CPUs)
		}
	}
	return slurmReading(metric, value)
}

func (s *State) slurmMetrics() ([slurmMetricCount]string, []int) {
	m := s.slurmText()
	metrics := [slurmMetricCount]string{m.Efficiency, m.Anon, m.Total, m.GPUSM, m.ProcessVRAM, m.Peak, m.Cores, m.Cache, m.CardUtil, m.CardMemory}
	choices := []int{slurmEfficiency, slurmCores, slurmTotal, slurmAnon, slurmCache, slurmSM, slurmVRAM, slurmCardUtil, slurmCardMemory, slurmPeak}
	if !s.remote.slurm.hasGPU() {
		choices = slices.DeleteFunc(choices, slurmGPUMetric)
	}
	return metrics, choices
}

func (s *State) showSlurmSample(j slurm.Job, latest map[string]slurm.Sample) {
	v, m := s.remote.slurm, s.slurmText()
	metrics, choices := s.slurmMetrics()
	sample, ok := latest[j.Key()]
	values := slurmValues(sample, ok)
	details := [][2]string{{"ID", j.ID}, {m.Name, j.Name}, {m.State, s.slurmState(j.State)}, {m.Nodes, j.Nodes}, {m.Elapsed, j.Elapsed}, {"GPU", s.slurmGPU(j)}}
	v.job = &j
	v.detailGroups = map[int]string{0: m.Jobs}
	if sample.ExternOnly {
		details = append(details, [2]string{"Slurm", m.ExternOnly})
	}
	v.detailGroups[len(details)] = m.Usage
	for _, metric := range choices {
		label := metrics[metric]
		switch metric {
		case slurmTotal:
			label = m.MainMemory
		case slurmCardMemory:
			label = m.VRAM
		}
		value := slurmResourceReading(metric, values[metric], j, sample.Node)
		details = append(details, [2]string{label, value})
	}
	if n := sample.Node; n != nil {
		v.detailGroups[len(details)] = m.Devices
		for _, card := range n.Cards {
			if card.Model != "" {
				info := card.Model
				if card.Temp > 0 {
					info += fmt.Sprintf("    %d °C", card.Temp)
				}
				if card.Power > 0 {
					info += fmt.Sprintf("    %.1f W", float64(card.Power)/1000)
				}
				details = append(details, [2]string{fmt.Sprintf("GPU %d", card.Minor), info})
			}
			if len(n.Cards) > 1 || card.Model == "" {
				details = append(details, [2]string{strings.TrimSpace(fmt.Sprintf("%s /dev/nvidia%d", card.Host, card.Minor)), slurmReading(slurmCardUtil, float64(card.Util)) + "    " + slurmMemoryPair(float64(card.Used), float64(card.Total))})
			}
		}
		v.detailGroups[len(details)] = m.Processes
		for _, p := range n.GPU {
			details = append(details, [2]string{strings.TrimSpace(fmt.Sprintf("%s GPU %d   PID %d", p.Host, p.GPU, p.PID)), fmt.Sprintf("SM  %s    %s  %s", slurmReading(slurmSM, float64(p.SM)), m.VRAM, slurmReading(slurmVRAM, float64(p.MiB)))})
		}
	}
	v.detail = details
}

func (s *State) slurmMonitoring() {
	v, m := s.remote.slurm, s.slurmText()
	rp := s.remoteColors()
	colors := v.watchColors([]gfx.Color{rp.blue, rp.purple, rp.green, rp.amber, rp.red})
	metrics, choices := s.slurmMetrics()
	width := s.viewport.Width
	ui.Flow().FillWidth().Shrink(0).PadSides(8, 12, 8, 12).Gap(8).Items(ui.Center).Children(func() {
		if len(v.watched) > 0 {
			s.slurmTrendPicker(metrics, choices)
			ui.Select(&v.minutes, []int{5, 15, 30, 60}, func(i int) string { return fmt.Sprintf(m.Last, i) }).Width(128).Height(30)
		}
		ui.Spacer()
		if ui.Button(m.Add).Primary().Small().Disabled(s.remote.loading).Clicked() {
			ui.After(s.openSlurmPicker)
		}
	})
	if len(v.watched) == 0 {
		ui.Text(m.NoWatch).Color(rp.muted).Grow(1).FillWidth().TextCenter()
		return
	}
	latest := v.latest
	// Keep the summary independent of the chart selector and available probes.
	columns := [...]struct {
		metric int
		label  string
	}{
		{slurmEfficiency, "CPU"}, {slurmTotal, m.MainMemory},
		{slurmCardUtil, m.GPUUsage}, {slurmCardMemory, m.VRAM},
	}
	stacked := width < 680
	cells := func(head bool, j slurm.Job, values [slurmMetricCount]float64) {
		for _, col := range columns {
			value, c := col.label, rp.muted
			if !head {
				value, c = slurmResourceReading(col.metric, values[col.metric], j, latest[j.Key()].Node), rp.text
			}
			if value == "—" {
				c = rp.muted
			}
			cell := ui.Text(value).FontSize(12).TextEnd().Color(c).Ellipsis()
			w := float32(88)
			if col.metric == slurmTotal || col.metric == slurmCardMemory {
				w = 124
			} else if col.metric == slurmEfficiency {
				w = 72
			}
			cell.Grow(w).Basis(0).MinWidth(0)
			if !stacked {
				cell.MinWidth(w)
			}
		}
	}
	ui.Row().Height(28).Shrink(0).PadX(12).Gap(8).FillWidth().Items(ui.Center).Background(rp.recessed).Children(func() {
		if !stacked {
			ui.Slot().Width(8)
			ui.Text(m.Jobs).Grow(200).Basis(0).FontSize(12).Color(rp.muted).Ellipsis()
		}
		cells(true, slurm.Job{}, [slurmMetricCount]float64{})
		if !stacked {
			ui.Slot().Width(30)
		}
	})
	rowHeight := float32(36)
	if stacked {
		rowHeight = 60
	}
	height := min(rowHeight*float32(len(v.watched)), max(rowHeight, s.viewport.Height*0.35-28))
	ui.Scroll().Height(height).Shrink(0).FillWidth().Scrollbars().Children(func() {
		for i, j := range v.watched {
			sample, ok := latest[j.Key()]
			values := slurmValues(sample, ok)
			title := j.ID + " " + j.Name
			row := func() {
				line := ui.Row().Height(36).PadX(12).Gap(8).FillWidth().Items(ui.Center).Shrink(0)
				ui.Key(j.Key())
				line.HitWith(ui.ID(), title, gfx.HitOptions{Role: gfx.RoleButton}).Hover(ui.Look{}.Background(rp.rowHover))
				s.slurmJobMenu(line, j)
				if line.Clicked() {
					ui.After(func() { s.showSlurmSample(j, latest) })
				}
				line.Children(func() {
					ui.Slot().Size(8, 8).Radius(4).Background(colors[i])
					ui.Key(j.Key())
					identity := ui.ButtonBase(title).Ghost().Grow(200).Basis(0).MinWidth(0).Height(30).Gap(10).PadX(0).Items(ui.Center).Tooltip(title)
					identity.Children(func() {
						ui.Text(j.ID).Width(86).Shrink(0).Ellipsis().FontSize(12).Color(rp.text)
						ui.Text(j.Name).Grow(1).Basis(0).Ellipsis().FontSize(12).Color(rp.muted)
					})
					s.slurmJobMenu(identity, j)
					if identity.Clicked() {
						ui.After(func() { s.showSlurmSample(j, latest) })
					}
					if !stacked {
						cells(false, j, values)
					}
					if ui.Button(m.Remove).Ghost().Icon(lucideIcons[iconClose]).IconOnly().Size(30, 28).Tooltip(m.Remove).Disabled(s.remote.loading).Clicked() {
						ui.After(func() {
							v.steps.stop(j.Key())
							delete(v.colors, j.Key())
							v.queueAt = time.Time{}
							v.failure = ""
							v.watched = slices.Delete(v.watched, i, i+1)
							v.checkMetrics()
							if len(v.watched) == 0 {
								v.stopCollectors()
								v.history, v.latest = nil, nil
							} else {
								s.refreshSlurm()
							}
						})
					}
				})
			}
			if stacked {
				ui.Column().FillWidth().Height(60).Shrink(0).Children(func() {
					row()
					readings := ui.Row().Height(24).PadX(12).Gap(8).FillWidth().Items(ui.Center)
					ui.Key("values-" + j.Key())
					readings.HitWith(ui.ID(), title, gfx.HitOptions{SkipTab: true, SkipFocus: true})
					s.slurmJobMenu(readings, j)
					readings.Children(func() { cells(false, j, values) })
					if readings.Clicked() {
						ui.After(func() { s.showSlurmSample(j, latest) })
					}
				})
			} else {
				row()
			}
		}
	})
	if s.viewport.Height >= 300 && len(v.history) > 0 {
		s.slurmTrends(metrics, choices, colors)
	}
}

// Preserve each job's legend entry when another watch is removed.
func (v *slurmView) watchColors(palette []gfx.Color) []gfx.Color {
	if v.colors == nil {
		v.colors = make(map[string]int)
	}
	used := make([]int, len(palette))
	for _, idx := range v.colors {
		used[idx]++
	}
	out := make([]gfx.Color, len(v.watched))
	for i, j := range v.watched {
		idx, ok := v.colors[j.Key()]
		if !ok {
			idx = slices.Index(used, slices.Min(used))
			v.colors[j.Key()] = idx
			used[idx]++
		}
		out[i] = palette[idx]
	}
	return out
}

// GRES can also contain unrelated resources, counts and socket bindings.
// Keep the unmodified string in the node dialog only.
func slurmGPUModels(gres string) string {
	var models []string
	for entry := range strings.SplitSeq(gres, ",") {
		spec, _, _ := strings.Cut(strings.TrimSpace(entry), "(")
		fields := strings.Split(spec, ":")
		if len(fields) < 3 || fields[0] != "gpu" || fields[1] == "" || slices.Contains(models, fields[1]) {
			continue
		}
		models = append(models, fields[1])
	}
	return strings.Join(models, ", ")
}
