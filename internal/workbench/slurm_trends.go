package workbench

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var slurmSamplesScope = tree.Sub(remoteToolsHits, tree.Name("slurm-sample"))
var slurmTrendsScope = tree.Sub(remoteToolsHits, tree.Name("slurm-trend"))

func (v *slurmView) checkMetrics() {
	if !v.hasGPU() {
		for metric := range v.metrics {
			if slurmGPUMetric(metric) {
				v.metrics[metric] = false
			}
		}
	}
	if !slices.Contains(v.metrics[:], true) {
		v.metrics[slurmEfficiency] = true
	}
}

func (s *State) slurmTrendPicker(labels [slurmMetricCount]string, choices []int) {
	v := s.remote.slurm
	count := 0
	for _, i := range choices {
		if v.metrics[i] {
			count++
		}
	}
	label := fmt.Sprintf("%s (%d)", s.slurmText().Curves, count)
	button := ui.Button(label).Outline().Icon(lucideIcons[iconChevronDown]).Height(30)
	if button.Clicked() {
		v.metricMenu = !v.metricMenu
	}
	ui.Popover(button, &v.metricMenu, ui.PopoverSpec{Align: ui.Start, Width: 244, ConsumeOutsidePress: true}, func() {
		h := min(float32(len(choices)*30), max(90, s.viewport.Height-180))
		ui.Scroll().Height(h).FillWidth().Scrollbars().Children(func() {
			for _, i := range choices {
				ui.Checkbox(&v.metrics[i], labels[i]).FillWidth().Height(30).Shrink(0).Disabled(count == 1 && v.metrics[i])
			}
		})
	})
}

// Share the time window and job colors, but keep each metric on its own scale.
func (s *State) slurmTrends(labels [slurmMetricCount]string, choices []int, colors []gfx.Color) {
	v := s.remote.slurm
	var selected []int
	for _, i := range choices {
		if v.metrics[i] {
			selected = append(selected, i)
		}
	}
	cols := 1
	if len(selected) == 3 && s.viewport.Width >= 1050 {
		cols = 3
	} else if len(selected) > 1 && s.viewport.Width >= 740 {
		cols = 2
	}
	rows := (len(selected) + cols - 1) / cols
	end := v.history[len(v.history)-1].at
	frames := v.history
	for len(frames) > 0 && end.Sub(frames[0].at) > time.Duration(v.minutes)*time.Minute {
		frames = frames[1:]
	}
	x := make([]float32, len(frames))
	for i, f := range frames {
		x[i] = float32(f.at.Sub(end).Seconds())
	}
	keys := make([]string, len(v.watched))
	jobs := make([]string, len(v.watched))
	for i, j := range v.watched {
		keys[i], jobs[i] = j.Key(), j.ID
	}
	trend := slurmTrendWindow{frames: frames, end: end, minutes: v.minutes, x: x, keys: keys, jobs: jobs, colors: colors}
	// Each hit covers the time nearest a sample, so every chart can read the
	// same frame without keeping mouse coordinates in the window model.
	trend.hover = -1
	if index, ok := ui.Canvas().Hovered().In(slurmSamplesScope); ok && len(frames) > 0 {
		trend.hover = index / slurmMetricCount
		if trend.hover >= len(frames) {
			trend.hover = -1
		}
	}
	grid := func() {
		ui.Column().Fill().PadX(12).Gap(6).Children(func() {
			for row := range rows {
				ui.Row().FillWidth().Grow(1).Basis(0).Gap(16).Children(func() {
					for _, metric := range selected[row*cols : min((row+1)*cols, len(selected))] {
						trend.plot(metric, labels[metric])
					}
					if cols == 2 && row == rows-1 && len(selected)%2 == 1 {
						ui.Spacer().Grow(1).Basis(0)
					}
				})
			}
		})
	}
	// Fill short grids, and scroll only when the charts need a minimum height.
	ui.Scroll().FillWidth().Grow(1).Basis(0).MinHeight(0).Scrollbars().Children(func() {
		ui.Column().FillWidth().FillHeight().MinHeight(float32(rows) * 152).Children(grid)
	})
}

type slurmTrendWindow struct {
	hover      int
	frames     []slurmFrame
	end        time.Time
	minutes    int
	x          []float32
	keys, jobs []string
	colors     []gfx.Color
}

func (t slurmTrendWindow) plot(metric int, name string) {
	label := name
	scale := float32(1)
	switch metric {
	case slurmAnon, slurmTotal, slurmCache, slurmVRAM, slurmCardMemory, slurmPeak:
		label += " (GiB)"
		scale = 1024
	case slurmEfficiency, slurmSM, slurmCardUtil:
		label += " (%)"
	}
	ui.Column().Grow(1).Basis(0).MinWidth(0).FillHeight().PadY(4).Children(func() {
		ui.Row().FillWidth().Height(22).Items(ui.Center).Gap(8).Children(func() {
			ui.Text(label).FontSize(12).Ellipsis()
			if t.hover < 0 {
				return
			}
			ui.Spacer()
			frame := t.frames[t.hover]
			ui.Text(frame.at.Format("15:04:05")).FontSize(11).Shrink(0)
			for i, key := range t.keys {
				if i == 3 {
					break
				}
				reading := "—"
				if values, ok := frame.values[key]; ok {
					reading = slurmReading(metric, values[metric])
				}
				ui.Text(reading).FontSize(12).Color(t.colors[i]).Shrink(0)
			}
		})
		ui.Slot().Grow(1).FillWidth().Draw(func(d *ui.DrawContext) {
			series := make([]monitorChartSeries, len(t.keys))
			for i, key := range t.keys {
				points := make([]float32, len(t.frames))
				for index, f := range t.frames {
					values, ok := f.values[key]
					if !ok || values[metric] < 0 {
						points[index] = float32(math.NaN())
						continue
					}
					points[index] = float32(values[metric]) / scale
				}
				series[i] = monitorChartSeries{label: t.jobs[i], color: t.colors[i%len(t.colors)], values: points}
			}
			percent := metric == slurmEfficiency || metric == slurmSM || metric == slurmCardUtil
			paintMonitorTrend(d.Canvas, d.Rect, slurmTrendsScope.At(metric), t.x, series, monitorChartOptions{
				label: label, xTicks: 4, xMin: -float32(t.minutes * 60), xMax: 0, fixedY: percent, yMax: 100,
				formatX: func(dst []byte, n float32) []byte {
					return t.end.Add(time.Duration(n)*time.Second).AppendFormat(dst, "15:04")
				},
				formatY: func(dst []byte, n float32) []byte {
					precision := 0
					if !percent && n < 10 {
						precision = 2
					}
					return strconv.AppendFloat(dst, float64(n), 'f', precision, 32)
				},
			})
			t.cursor(d, metric)
		})
	})
}

// Use the same axis insets as paintMonitorTrend. Coalesce samples closer than
// two pixels so a long history does not create thousands of tiny controls.
func (t slurmTrendWindow) cursor(d *ui.DrawContext, metric int) {
	b := d.Rect
	b.X += 30
	b.Width -= 34
	b.Y += 4
	b.Height -= 20
	if b.Width < 2 || b.Height < 1 || len(t.x) == 0 {
		return
	}
	pos := func(i int) float32 { return b.X + b.Width*(1+t.x[i]/float32(t.minutes*60)) }
	if t.hover >= 0 {
		d.Canvas.Fill(gfx.Rect{X: pos(t.hover) - 0.5, Y: b.Y, Width: 1, Height: b.Height}, withAlpha(t.colors[0], .48))
	}
	left := max(b.X, pos(0)-4)
	for i := range t.x {
		right := b.X + b.Width
		if i+1 < len(t.x) {
			right = (pos(i) + pos(i+1)) / 2
			if right-left < 2 {
				continue
			}
		}
		id := slurmSamplesScope.At(i*slurmMetricCount + metric)
		region := gfx.Rect{X: left, Y: b.Y, Width: right - left, Height: b.Height}
		if d.Canvas.Hovered() == id && len(t.keys) > 3 {
			frame := t.frames[i]
			text := frame.at.Format("15:04:05")
			for j, key := range t.keys {
				value := "—"
				if readings, ok := frame.values[key]; ok {
					value = slurmReading(metric, readings[metric])
				}
				text += "\n" + t.jobs[j] + "  " + value
			}
			d.Canvas.HoverHint(0, region, text, id)
		}
		d.Canvas.HitWithOptions(id, region, "", gfx.HitOptions{Cursor: gfx.PointerCursorCrosshair, SkipFocus: true, SkipTab: true})
		left = right
	}
}
