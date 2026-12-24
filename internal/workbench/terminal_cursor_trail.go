package workbench

import (
	"math"
	"strconv"
	"time"

	"motty/internal/term"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// cursorTrailMode selects the cursor smoothing preset, modeled after Kitty's
// cursor_trail (cursor_trail_decay + cursor_trail_start_threshold). The
// default is off so idle terminals pay zero extra work.
type cursorTrailMode uint8

const (
	cursorTrailOff cursorTrailMode = iota
	cursorTrailFast
	cursorTrailSmooth
	cursorTrailCustom
)

const (
	cursorTrailEpsilon      = float32(0.5) // logical px at which corners snap home
	cursorTrailFadeLog      = 3.0          // -ln(0.05): reaches 95% at decay seconds, matching Kitty's soft glide
	cursorTrailHeadAlpha    = float32(0.82)
	cursorTrailTailAlpha    = float32(0.32)
	cursorTrailMinSpanRatio = float32(0.05) // avoid zero-length gradient vectors

	// Performance and SSH/TUI safeguards.
	cursorTrailHideGrace    = 300 * time.Millisecond // keep anchor across brief Neovim cursor-hide redraws only
	cursorTrailMaxCellsHigh = float32(28)            // cap smear span so gg<->G does not flash the whole viewport
	cursorTrailBurstWindow  = 120 * time.Millisecond // rapid large-jump window for TUI redraw storm protection
	cursorTrailBurstLimit   = 6                      // >=6 jumps of >=3 cells in 120ms pauses the smear
	cursorTrailBurstCells   = float32(3.0)

	cursorTrailThresholdMin     = 0
	cursorTrailThresholdMax     = 10
	cursorTrailThresholdStep    = 1
	cursorTrailThresholdDefault = 0

	cursorTrailDwellMinMS     = 0
	cursorTrailDwellMaxMS     = 50
	cursorTrailDwellStepMS    = 1
	cursorTrailDwellDefaultMS = 0

	cursorTrailFastMinMS   = 20
	cursorTrailFastMaxMS   = 500
	cursorTrailSlowMinMS   = 20
	cursorTrailSlowMaxMS   = 800
	cursorTrailDecayStepMS = 10

	// Smooth uses Kitty-inspired defaults (cursor_trail 3,
	// cursor_trail_decay 0.1 0.4, cursor_trail_start_threshold -1).
	cursorTrailSmoothDwellMS = 3
	cursorTrailFastDefaultMS = 100
	cursorTrailSlowDefaultMS = 400
)

type cursorTrailSpec struct {
	decayFast float64       // seconds for leading corners
	decaySlow float64       // seconds for trailing corners
	minCells  int           // minimum jump in cells before activating from rest (0 = always)
	dwell     time.Duration // minimum rest time before a fresh jump triggers a trail
}

func normalizeCursorTrailThreshold(value int) int {
	return min(max(value, cursorTrailThresholdMin), cursorTrailThresholdMax)
}

func normalizeCursorTrailDwellMS(value int) int {
	return min(max(value, cursorTrailDwellMinMS), cursorTrailDwellMaxMS)
}

func normalizeCursorTrailFastMS(value int) int {
	if value <= 0 {
		return cursorTrailFastDefaultMS
	}
	return min(max(value, cursorTrailFastMinMS), cursorTrailFastMaxMS)
}

func normalizeCursorTrailSlowMS(value, fastMS int) int {
	if value <= 0 {
		value = cursorTrailSlowDefaultMS
	}
	value = min(max(value, cursorTrailSlowMinMS), cursorTrailSlowMaxMS)
	if value < fastMS {
		return fastMS
	}
	return value
}

func (state *State) cursorTrailSpec() (cursorTrailSpec, bool) {
	switch state.terminalCursorTrail {
	case cursorTrailFast:
		return cursorTrailSpec{decayFast: 0.06, decaySlow: 0.14, minCells: 0}, true
	case cursorTrailSmooth:
		return cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 0, dwell: cursorTrailSmoothDwellMS * time.Millisecond}, true
	case cursorTrailCustom:
		fastMS := normalizeCursorTrailFastMS(int(state.terminalCursorTrailFast.Value))
		slowMS := normalizeCursorTrailSlowMS(int(state.terminalCursorTrailSlow.Value), fastMS)
		threshold := normalizeCursorTrailThreshold(int(state.terminalCursorTrailThreshold.Value))
		dwellMS := normalizeCursorTrailDwellMS(int(state.terminalCursorTrailDwell.Value))
		return cursorTrailSpec{
			decayFast: float64(fastMS) / 1000,
			decaySlow: float64(slowMS) / 1000,
			minCells:  threshold,
			dwell:     time.Duration(dwellMS) * time.Millisecond,
		}, true
	default:
		return cursorTrailSpec{}, false
	}
}

func (mode cursorTrailMode) String() string {
	switch mode {
	case cursorTrailFast:
		return "fast"
	case cursorTrailSmooth:
		return "smooth"
	case cursorTrailCustom:
		return "custom"
	default:
		return "off"
	}
}

func cursorTrailModeFromString(value string) cursorTrailMode {
	switch value {
	case "fast", "compact":
		return cursorTrailFast
	case "smooth", "airy":
		return cursorTrailSmooth
	case "custom":
		return cursorTrailCustom
	default:
		return cursorTrailOff
	}
}

func (state *State) setTerminalCursorTrail(mode cursorTrailMode) bool {
	if state.terminalCursorTrail == mode {
		return false
	}
	state.terminalCursorTrail = mode
	if mode == cursorTrailOff {
		state.resetCursorTrails()
	}
	return true
}

func (state *State) resetCursorTrails() {
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil {
			t.trail.reset()
		}
	}
}

func (state *State) paintCursorTrailSettings(page *settingsPage) {
	t := state.messages.Tools
	hint := ""
	if state.terminalCursorTrail != cursorTrailOff && page.canvas().ReduceMotion() {
		hint = t.CursorTrailDescription
	}
	// The mode and, for a mode of its own, the four lengths it tracks: each row
	// names the field it writes.
	page.editing("terminal_cursor_trail")
	settingsChoiceRow(page, t.CursorTrailRow, hint, &state.terminalCursorTrail, settingsCursorTrailChoices[:], state.settingsCursorTrailLabel,
		func() {
			if state.terminalCursorTrail == cursorTrailOff {
				state.resetCursorTrails()
			}
			state.save()
		}, nil)
	if state.terminalCursorTrail != cursorTrailCustom {
		return
	}
	paintTrailSlider := func(id gfx.ID, label, description string, slider *ui.SliderState, minVal, maxVal, step float32, suffix string, after func()) {
		page.lineFor(gfx.ID{}, label, description, 182, func() {
			ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
				wasDragging := slider.Dragging()
				control := ui.Slider(slider).Range(minVal, maxVal).Step(step).
					Label(label).Hit(id, label).Grow(1).Shrink(1)
				slider.ID = id
				changed := control.Changed()
				if changed && after != nil {
					after()
				}
				if !slider.Dragging() && (wasDragging || changed) {
					state.save()
				}
				ui.Text(strconv.Itoa(int(slider.Value)) + suffix).FontSize(metrics.FontSizeS).Color(state.pal.muted).MinWidth(metrics.ScaledText(52)).Shrink(0).TextEnd()
			})
		})
	}
	page.editing("terminal_cursor_trail_dwell_ms")
	paintTrailSlider(
		hitCursorTrailDwell,
		t.CursorTrailDwellRow,
		t.CursorTrailDwellDescription,
		&state.terminalCursorTrailDwell,
		cursorTrailDwellMinMS,
		cursorTrailDwellMaxMS,
		cursorTrailDwellStepMS,
		"ms",
		nil,
	)
	page.editing("terminal_cursor_trail_threshold")
	paintTrailSlider(
		hitCursorTrailThreshold,
		t.CursorTrailThresholdRow,
		t.CursorTrailThresholdDescription,
		&state.terminalCursorTrailThreshold,
		cursorTrailThresholdMin,
		cursorTrailThresholdMax,
		cursorTrailThresholdStep,
		t.CursorTrailCellsUnit,
		nil,
	)
	page.editing("terminal_cursor_trail_fast_ms")
	paintTrailSlider(
		hitCursorTrailFast,
		t.CursorTrailFastRow,
		t.CursorTrailFastDescription,
		&state.terminalCursorTrailFast,
		cursorTrailFastMinMS,
		cursorTrailFastMaxMS,
		cursorTrailDecayStepMS,
		"ms",
		func() {
			if state.terminalCursorTrailSlow.Value < state.terminalCursorTrailFast.Value {
				state.terminalCursorTrailSlow.Value = state.terminalCursorTrailFast.Value
			}
		},
	)
	page.editing("terminal_cursor_trail_slow_ms")
	paintTrailSlider(
		hitCursorTrailSlow,
		t.CursorTrailSlowRow,
		t.CursorTrailSlowDescription,
		&state.terminalCursorTrailSlow,
		cursorTrailSlowMinMS,
		cursorTrailSlowMaxMS,
		cursorTrailDecayStepMS,
		"ms",
		func() {
			if state.terminalCursorTrailSlow.Value < state.terminalCursorTrailFast.Value {
				state.terminalCursorTrailSlow.Value = state.terminalCursorTrailFast.Value
			}
		},
	)
}

// cursorTrail tracks the four animated corners of one terminal's cursor in
// grid-local logical pixels (relative to geometry.left, geometry.top), so
// moving panes or toggling sidebars does not trigger spurious trails.
type cursorTrail struct {
	corners     [4]gfx.Point // TL, TR, BR, BL current animated positions
	target      [4]gfx.Point // TL, TR, BR, BL destination cursor rectangle
	lastTime    time.Duration
	targetSince time.Duration // when the cursor entered the current settled target
	hideSince   time.Duration // when cursor visibility first dropped
	hideSeen    bool
	burstStart  time.Duration // start of the current rapid large-jump window
	burstCount  int
	cellW       float32
	cellH       float32
	cols        int
	rows        int
	viewLine    int
	altScreen   bool
	seeded      bool
	moving      bool
}

func (trail *cursorTrail) reset() {
	*trail = cursorTrail{}
}

type cursorTrailInput struct {
	rect      gfx.Rect // grid-local cursor rectangle
	cellW     float32
	cellH     float32
	cols      int
	rows      int
	viewLine  int
	altScreen bool
	spec      cursorTrailSpec
	enabled   bool
	now       time.Duration
	reduce    bool
}

// cursorRectLocal returns the cursor's destination rectangle in grid-local
// logical pixels.
func cursorRectLocal(caretX, cursorY int, style term.CursorStyle, thickness cursorThickness, cellW, cellH float32) gfx.Rect {
	x := float32(caretX) * cellW
	y := float32(cursorY) * cellH
	switch style {
	case term.CursorBar:
		return gfx.Rect{X: x, Y: y, Width: thickness.bar(), Height: cellH}
	case term.CursorUnderline:
		h := thickness.underline()
		return gfx.Rect{X: x, Y: y + cellH - h, Width: cellW, Height: h}
	default:
		return gfx.Rect{X: x, Y: y, Width: cellW, Height: cellH}
	}
}

func rectCorners(r gfx.Rect) [4]gfx.Point {
	return [4]gfx.Point{
		{X: r.X, Y: r.Y},
		{X: r.X + r.Width, Y: r.Y},
		{X: r.X + r.Width, Y: r.Y + r.Height},
		{X: r.X, Y: r.Y + r.Height},
	}
}

func pointsCenter(pts [4]gfx.Point) gfx.Point {
	return gfx.Point{
		X: (pts[0].X + pts[1].X + pts[2].X + pts[3].X) * 0.25,
		Y: (pts[0].Y + pts[1].Y + pts[2].Y + pts[3].Y) * 0.25,
	}
}

// update advances the trail state and reports whether a trail polygon should
// be painted and another animation frame requested.
func (trail *cursorTrail) update(in cursorTrailInput) bool {
	if !in.enabled || in.reduce || in.cellW <= 0 || in.cellH <= 0 || in.spec.decayFast <= 0 || in.spec.decaySlow <= 0 {
		trail.reset()
		return false
	}
	target := rectCorners(in.rect)
	contextChanged := !trail.seeded ||
		trail.cols != in.cols ||
		trail.rows != in.rows ||
		trail.viewLine != in.viewLine ||
		trail.altScreen != in.altScreen ||
		math.Abs(float64(trail.cellW-in.cellW)) > 0.01 ||
		math.Abs(float64(trail.cellH-in.cellH)) > 0.01

	if contextChanged {
		trail.snap(target, in)
		return false
	}

	targetChanged := trail.target != target
	if targetChanged {
		oldCenter := pointsCenter(trail.target)
		newCenter := pointsCenter(target)
		dxCells := float32(math.Abs(float64(newCenter.X-oldCenter.X))) / in.cellW
		dyCells := float32(math.Abs(float64(newCenter.Y-oldCenter.Y))) / in.cellH

		// Protect against TUI redraw storms / high-frequency cursor thrashing
		// without affecting normal typing or single-cell navigation.
		if dxCells >= cursorTrailBurstCells || dyCells >= cursorTrailBurstCells {
			if trail.burstCount == 0 || in.now-trail.burstStart > cursorTrailBurstWindow {
				trail.burstStart = in.now
				trail.burstCount = 1
			} else {
				trail.burstCount++
			}
			if trail.burstCount >= cursorTrailBurstLimit {
				trail.snapKeepingBurst(target, in)
				return false
			}
		}

		if !trail.moving {
			if in.spec.dwell > 0 && in.now-trail.targetSince < in.spec.dwell {
				trail.snap(target, in)
				return false
			}
			if in.spec.minCells > 0 {
				minThreshold := float32(in.spec.minCells) - 0.01
				if dxCells < minThreshold && dyCells < minThreshold {
					trail.snap(target, in)
					return false
				}
			}
			trail.corners = trail.target
			trail.lastTime = in.now
			trail.moving = true
		}
		trail.target = target
		trail.clampLength(maxTrailSpan(in.cellH, in.rows))
	}

	if !trail.moving {
		trail.lastTime = in.now
		return false
	}

	dt := in.now - trail.lastTime
	if dt < 0 {
		dt = 0
	}
	trail.lastTime = in.now

	if dt > 0 {
		trail.step(dt.Seconds(), in.spec)
	}

	if trail.converged() {
		trail.corners = trail.target
		trail.moving = false
		return false
	}
	return true
}

func (trail *cursorTrail) snap(target [4]gfx.Point, in cursorTrailInput) {
	trail.burstStart = 0
	trail.burstCount = 0
	trail.snapKeepingBurst(target, in)
}

func (trail *cursorTrail) snapKeepingBurst(target [4]gfx.Point, in cursorTrailInput) {
	trail.corners = target
	trail.target = target
	trail.lastTime = in.now
	trail.targetSince = in.now
	trail.hideSeen = false
	trail.cellW = in.cellW
	trail.cellH = in.cellH
	trail.cols = in.cols
	trail.rows = in.rows
	trail.viewLine = in.viewLine
	trail.altScreen = in.altScreen
	trail.seeded = true
	trail.moving = false
}

func maxTrailSpan(cellH float32, rows int) float32 {
	limit := cursorTrailMaxCellsHigh * cellH
	if halfView := float32(rows) * cellH * 0.55; halfView > 0 && halfView < limit {
		limit = max(halfView, 8*cellH)
	}
	return limit
}

// clampLength translates the trailing corners closer to the destination when a
// jump spans most of a large screen, keeping the smear focused and bounding
// rasterized area without distorting the cursor's shape.
func (trail *cursorTrail) clampLength(maxLen float32) {
	if maxLen <= 0 {
		return
	}
	trailCenter := pointsCenter(trail.corners)
	targetCenter := pointsCenter(trail.target)
	dx := trailCenter.X - targetCenter.X
	dy := trailCenter.Y - targetCenter.Y
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	if dist <= maxLen || dist < 1e-4 {
		return
	}
	scale := maxLen/dist - 1
	shiftX := dx * scale
	shiftY := dy * scale
	for i := range trail.corners {
		trail.corners[i].X += shiftX
		trail.corners[i].Y += shiftY
	}
}

// step moves each corner toward its target corner using frame-rate-independent
// exponential decay. Corners aligned with the travel direction use decayFast;
// trailing corners use decaySlow, producing the signature tapered smear.
func (trail *cursorTrail) step(dt float64, spec cursorTrailSpec) {
	trailCenter := pointsCenter(trail.corners)
	targetCenter := pointsCenter(trail.target)
	dirX := float64(targetCenter.X - trailCenter.X)
	dirY := float64(targetCenter.Y - trailCenter.Y)
	dirLen := math.Hypot(dirX, dirY)
	if dirLen > 1e-4 {
		dirX /= dirLen
		dirY /= dirLen
	} else {
		dirX, dirY = 0, 0
	}

	// Box-normalized corner directions (TL, TR, BR, BL) so thin bar and
	// underline cursors get the exact same leading/trailing separation as blocks.
	cornerSigns := [4][2]float64{
		{-1, -1},
		{+1, -1},
		{+1, +1},
		{-1, +1},
	}

	for i := range trail.corners {
		align := 0.5
		if dirLen > 1e-4 {
			// Normalize dot against the max projection |dirX| + |dirY| so pure
			// cardinal moves map leading corners to 1.0 and trailing corners to 0.0.
			denom := math.Abs(dirX) + math.Abs(dirY)
			dot := (cornerSigns[i][0]*dirX + cornerSigns[i][1]*dirY) / denom
			align = 0.5 + 0.5*dot
			if align < 0 {
				align = 0
			} else if align > 1 {
				align = 1
			}
		}
		decay := spec.decaySlow + (spec.decayFast-spec.decaySlow)*align
		factor := float32(1 - math.Exp(-cursorTrailFadeLog*dt/decay))
		trail.corners[i].X += (trail.target[i].X - trail.corners[i].X) * factor
		trail.corners[i].Y += (trail.target[i].Y - trail.corners[i].Y) * factor
	}
}

func (trail *cursorTrail) converged() bool {
	for i := range trail.corners {
		if math.Abs(float64(trail.target[i].X-trail.corners[i].X)) > float64(cursorTrailEpsilon) ||
			math.Abs(float64(trail.target[i].Y-trail.corners[i].Y)) > float64(cursorTrailEpsilon) {
			return false
		}
	}
	return true
}

// cursorTrailHull writes the convex hull of the animated trailing corners and
// the destination corners into dst so the ribbon stays continuous without
// self-crossing on diagonal jumps.
func (trail *cursorTrail) hull(originX, originY float32, dst *[8]gfx.Point) int {
	var all [8]gfx.Point
	for i := 0; i < 4; i++ {
		all[i] = gfx.Point{X: originX + trail.corners[i].X, Y: originY + trail.corners[i].Y}
		all[4+i] = gfx.Point{X: originX + trail.target[i].X, Y: originY + trail.target[i].Y}
	}
	// Insertion sort over 8 points avoids heap allocations and closure overhead.
	for i := 1; i < len(all); i++ {
		key := all[i]
		j := i - 1
		for j >= 0 && (all[j].X > key.X || (all[j].X == key.X && all[j].Y > key.Y)) {
			all[j+1] = all[j]
			j--
		}
		all[j+1] = key
	}

	var unique [8]gfx.Point
	n := 0
	for i := 0; i < len(all); i++ {
		if n > 0 && math.Abs(float64(all[i].X-unique[n-1].X)) < 0.01 && math.Abs(float64(all[i].Y-unique[n-1].Y)) < 0.01 {
			continue
		}
		unique[n] = all[i]
		n++
	}
	if n <= 2 {
		copy(dst[:], unique[:n])
		return n
	}

	var hull [10]gfx.Point
	k := 0
	for i := 0; i < n; i++ {
		for k >= 2 && crossPoints(hull[k-2], hull[k-1], unique[i]) <= 0 {
			k--
		}
		hull[k] = unique[i]
		k++
	}
	lower := k + 1
	for i := n - 2; i >= 0; i-- {
		for k >= lower && crossPoints(hull[k-2], hull[k-1], unique[i]) <= 0 {
			k--
		}
		hull[k] = unique[i]
		k++
	}
	out := k - 1
	if out > len(dst) {
		out = len(dst)
	}
	copy(dst[:], hull[:out])
	return out
}

func crossPoints(o, a, b gfx.Point) float32 {
	return (a.X-o.X)*(b.Y-o.Y) - (a.Y-o.Y)*(b.X-o.X)
}

func (state *State) paintCursorTrail(
	canvas *gfx.Canvas,
	t *terminal,
	geometry terminalGeometry,
	caretX int,
	cursor term.Cursor,
	cols, rows, baseLine int,
	focused, composing, inactive bool,
	color gfx.Color,
) {
	spec, enabled := state.cursorTrailSpec()
	if !enabled || t.unwrapActive() || !focused || composing || cursor.Y >= rows || !canvas.WindowActive() {
		t.trail.reset()
		return
	}
	now := canvas.Now()
	if t.sync != nil {
		return
	}
	if !cursor.Visible {
		// Keep the last settled position across brief Neovim cursor-hide frames,
		// but clear it if a TUI leaves the cursor hidden for longer than the grace window.
		if !t.trail.hideSeen {
			t.trail.hideSeen = true
			t.trail.hideSince = now
		} else if now-t.trail.hideSince > cursorTrailHideGrace {
			t.trail.reset()
		}
		return
	}
	t.trail.hideSeen = false
	cellW, cellH := state.cellWidth, state.cellHeight
	active := t.trail.update(cursorTrailInput{
		rect:      cursorRectLocal(caretX, cursor.Y, cursor.Style, state.terminalCursorThickness, cellW, cellH),
		cellW:     cellW,
		cellH:     cellH,
		cols:      cols,
		rows:      rows,
		viewLine:  baseLine,
		altScreen: t.presentedAltScreen(),
		spec:      spec,
		enabled:   enabled,
		now:       now,
		reduce:    canvas.ReduceMotion(),
	})
	if !active {
		return
	}
	canvas.RequestFrame()

	var hullBuf [8]gfx.Point
	polyLen := t.trail.hull(geometry.left, geometry.top, &hullBuf)
	if polyLen < 3 {
		return
	}
	poly := hullBuf[:polyLen]

	minX, minY := poly[0].X, poly[0].Y
	maxX, maxY := poly[0].X, poly[0].Y
	for _, p := range poly[1:] {
		minX = min(minX, p.X)
		minY = min(minY, p.Y)
		maxX = max(maxX, p.X)
		maxY = max(maxY, p.Y)
	}
	// Slight pad keeps antialiased outer edges from being trimmed by bounds.
	minX -= 0.5
	minY -= 0.5
	maxX += 0.5
	maxY += 0.5
	bounds := gfx.Rect{X: minX, Y: minY, Width: max(maxX-minX, 1), Height: max(maxY-minY, 1)}

	builder := canvas.PathBuilder()
	builder.MoveTo(poly[0].X-bounds.X, poly[0].Y-bounds.Y)
	for _, p := range poly[1:] {
		builder.LineTo(p.X-bounds.X, p.Y-bounds.Y)
	}
	builder.Close()

	base := color
	if inactive {
		base.Alpha *= 0.45
	}
	headColor := withAlpha(base, base.Alpha*cursorTrailHeadAlpha)
	tailColor := withAlpha(base, base.Alpha*cursorTrailTailAlpha)

	tailCenter := pointsCenter(t.trail.corners)
	headCenter := pointsCenter(t.trail.target)
	start := gfx.Point{X: geometry.left + tailCenter.X - bounds.X, Y: geometry.top + tailCenter.Y - bounds.Y}
	end := gfx.Point{X: geometry.left + headCenter.X - bounds.X, Y: geometry.top + headCenter.Y - bounds.Y}
	span := float32(math.Hypot(float64(end.X-start.X), float64(end.Y-start.Y)))
	style := gfx.PathStyle{Fill: headColor}
	if span > cursorTrailMinSpanRatio {
		gradient := gfx.LinearGradient{
			Start: start,
			End:   end,
			From:  tailColor,
			To:    headColor,
		}
		style.FillGradient = &gradient
	}
	canvas.DrawPath(builder.Path(bounds.Width, bounds.Height), bounds, style)
}
