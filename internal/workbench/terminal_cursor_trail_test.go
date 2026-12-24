package workbench

import (
	"math"
	"testing"
	"time"

	"motty/internal/term"

	"github.com/vivaui/viva/gfx"
)

func TestCursorTrailModeRoundTrip(t *testing.T) {
	cases := []struct {
		raw  string
		want cursorTrailMode
	}{
		{"", cursorTrailOff},
		{"off", cursorTrailOff},
		{"unknown", cursorTrailOff},
		{"fast", cursorTrailFast},
		{"compact", cursorTrailFast}, // legacy saved value
		{"smooth", cursorTrailSmooth},
		{"airy", cursorTrailSmooth}, // legacy saved value
		{"custom", cursorTrailCustom},
	}
	for _, tc := range cases {
		if got := cursorTrailModeFromString(tc.raw); got != tc.want {
			t.Errorf("cursorTrailModeFromString(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	for _, mode := range []cursorTrailMode{cursorTrailOff, cursorTrailFast, cursorTrailSmooth, cursorTrailCustom} {
		if got := cursorTrailModeFromString(mode.String()); got != mode {
			t.Errorf("round trip %v -> %q -> %v", mode, mode.String(), got)
		}
	}
}

func TestCursorTrailThresholdDecayAndSettle(t *testing.T) {
	const cellW, cellH = float32(10), float32(20)
	smoothSpec := cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 0}
	base := func(col, row int, now time.Duration, spec cursorTrailSpec) cursorTrailInput {
		return cursorTrailInput{
			rect:  cursorRectLocal(col, row, term.CursorBlock, cursorNormal, cellW, cellH),
			cellW: cellW, cellH: cellH, cols: 80, rows: 24,
			spec: spec, enabled: true, now: now,
		}
	}

	var trail cursorTrail
	if trail.update(base(0, 0, 0, smoothSpec)) {
		t.Fatal("initial seed should not animate")
	}

	// Threshold 0 triggers on single-cell typing moves.
	if !trail.update(base(1, 0, 16*time.Millisecond, smoothSpec)) {
		t.Fatal("single-cell typing move should trigger a trail when threshold is 0")
	}
	if trail.update(base(1, 0, 2*time.Second, smoothSpec)) {
		t.Fatal("single-cell trail should settle cleanly")
	}

	// Custom threshold 3 skips a 2-cell move and triggers on a 3-cell move.
	gated := cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 3}
	if trail.update(base(3, 0, 2*time.Second+16*time.Millisecond, gated)) {
		t.Fatal("2-cell move should be skipped when start threshold is 3")
	}
	if !trail.update(base(6, 0, 2*time.Second+32*time.Millisecond, gated)) {
		t.Fatal("3-cell move should trigger when start threshold is 3")
	}

	// Jumping right starts a trail where leading corners outpace trailing corners.
	if !trail.update(base(25, 0, 2*time.Second+48*time.Millisecond, smoothSpec)) {
		t.Fatal("19-cell jump should stay active")
	}
	if !trail.update(base(25, 0, 2*time.Second+78*time.Millisecond, smoothSpec)) {
		t.Fatal("trail should still be animating at 30ms")
	}
	leadAdvance := trail.corners[1].X - 40 // TR started at col 3 + width 10
	tailAdvance := trail.corners[0].X - 30 // TL started at col 3
	if leadAdvance <= tailAdvance {
		t.Fatalf("leading advance %v must exceed trailing advance %v", leadAdvance, tailAdvance)
	}

	// Diagonal jump keeps convex hull valid (at least 3 points, finite bounds).
	if !trail.update(base(35, 12, 2*time.Second+94*time.Millisecond, smoothSpec)) {
		t.Fatal("diagonal jump should stay active")
	}
	var buf [8]gfx.Point
	n := trail.hull(0, 0, &buf)
	if n < 3 {
		t.Fatalf("convex hull vertex count = %d, want >= 3", n)
	}
	for i := 0; i < n; i++ {
		if math.IsNaN(float64(buf[i].X)) || math.IsNaN(float64(buf[i].Y)) {
			t.Fatalf("hull vertex %d is NaN: %+v", i, buf[i])
		}
	}

	// Long elapsed time settles cleanly and stops animating.
	if trail.update(base(35, 12, 4*time.Second, smoothSpec)) {
		t.Fatal("trail should settle after long elapsed time")
	}
	if trail.moving {
		t.Fatal("trail.moving should be false once settled")
	}
}

func TestCursorTrailCustomSpecClamping(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.terminalCursorTrail = cursorTrailCustom
	state.terminalCursorTrailDwell.Value = 5
	state.terminalCursorTrailThreshold.Value = 4
	state.terminalCursorTrailFast.Value = 250
	state.terminalCursorTrailSlow.Value = 120 // lower than fast

	spec, enabled := state.cursorTrailSpec()
	if !enabled {
		t.Fatal("custom mode should be enabled")
	}
	if spec.dwell != 5*time.Millisecond || spec.minCells != 4 || spec.decayFast != 0.25 || spec.decaySlow != 0.25 {
		t.Fatalf("got spec %+v, want dwell=5ms minCells=4 decayFast=0.25 decaySlow=0.25", spec)
	}
}

func TestCursorTrailStartsAfterIdlePause(t *testing.T) {
	const cellW, cellH = float32(10), float32(20)
	smoothSpec := cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 0}
	base := func(col, row int, now time.Duration) cursorTrailInput {
		return cursorTrailInput{
			rect:  cursorRectLocal(col, row, term.CursorBlock, cursorNormal, cellW, cellH),
			cellW: cellW, cellH: cellH, cols: 80, rows: 24,
			spec: smoothSpec, enabled: true, now: now,
		}
	}

	var trail cursorTrail
	if trail.update(base(0, 0, 0)) {
		t.Fatal("initial seed should not animate")
	}
	// After pausing for several seconds, jumping must still start from dt=0
	// instead of consuming the idle gap and snapping straight to the target.
	if !trail.update(base(10, 5, 5*time.Second)) {
		t.Fatal("jump after idle pause must start a visible trail")
	}
	if !trail.moving || trail.corners != rectCorners(base(0, 0, 0).rect) {
		t.Fatal("first frame after idle pause should start from the previous cursor corners")
	}
	if !trail.update(base(10, 5, 5*time.Second+16*time.Millisecond)) {
		t.Fatal("trail should still be animating 16ms after starting")
	}
}

func TestCursorTrailSmoothDwellMatchesKittyConfig(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.terminalCursorTrail = cursorTrailSmooth
	spec, enabled := state.cursorTrailSpec()
	if !enabled {
		t.Fatal("smooth mode should be enabled")
	}
	if spec.dwell != 3*time.Millisecond || spec.decayFast != 0.10 || spec.decaySlow != 0.40 || spec.minCells != 0 {
		t.Fatalf("smooth spec = %+v, want dwell=3ms decayFast=0.10 decaySlow=0.40 minCells=0", spec)
	}

	const cellW, cellH = float32(10), float32(20)
	base := func(col, row int, now time.Duration) cursorTrailInput {
		return cursorTrailInput{
			rect:  cursorRectLocal(col, row, term.CursorBlock, cursorNormal, cellW, cellH),
			cellW: cellW, cellH: cellH, cols: 80, rows: 24,
			spec: spec, enabled: true, now: now,
		}
	}

	var trail cursorTrail
	if trail.update(base(0, 0, 0)) {
		t.Fatal("initial seed should not animate")
	}
	// Moving after only 1ms (< 3ms dwell) skips the trail.
	if trail.update(base(10, 0, time.Millisecond)) {
		t.Fatal("jump before dwell elapsed should not trigger a trail")
	}
	// Moving after 5ms (>= 3ms dwell) triggers the trail.
	if !trail.update(base(20, 0, 6*time.Millisecond)) {
		t.Fatal("jump after dwell elapsed should trigger a trail")
	}
}

func TestCursorTrailResetsOnContextChanges(t *testing.T) {
	const cellW, cellH = float32(10), float32(20)
	var trail cursorTrail
	in := cursorTrailInput{
		rect:  cursorRectLocal(0, 0, term.CursorBlock, cursorNormal, cellW, cellH),
		cellW: cellW, cellH: cellH, cols: 80, rows: 24,
		spec: cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 0}, enabled: true, now: 0,
	}
	trail.update(in)

	// Start a jump.
	in.rect = cursorRectLocal(30, 0, term.CursorBlock, cursorNormal, cellW, cellH)
	in.now = 16 * time.Millisecond
	if !trail.update(in) {
		t.Fatal("expected trail to start")
	}

	// Scrolling the viewport cancels the active smear instead of streaking across history.
	in.viewLine = 5
	in.now = 32 * time.Millisecond
	if trail.update(in) {
		t.Fatal("expected scrollback change to snap trail")
	}

	// Reduced motion always suppresses trails.
	in.rect = cursorRectLocal(60, 10, term.CursorBlock, cursorNormal, cellW, cellH)
	in.reduce = true
	in.now = 48 * time.Millisecond
	if trail.update(in) {
		t.Fatal("expected reduced motion to suppress trail")
	}
}

func TestCursorTrailOffAndReduceMotionRequestNoFrames(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalCursorSteady = true
	state.terminalCursorTrail = cursorTrailSmooth

	now := time.Second
	var canvas gfx.Canvas
	canvas.SetClock(func() time.Duration { return now })
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, terminalHit(state, 0), false)
	paint := func() {
		canvas.BeginFrame()
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		canvas.EndFrame()
	}

	// Seed the cursor at the initial position.
	paint()
	// Jump across the screen to trigger the trail.
	shell.say("\x1b[10;30H")
	state.Wake()
	now += 16 * time.Millisecond
	paint()
	if delay, ok := canvas.NextFrame(); !ok || delay != 0 {
		t.Fatalf("expected display-cadence frame for active cursor trail, got delay=%v ok=%v", delay, ok)
	}

	// Once settled, no animation frame is requested.
	now += 2 * time.Second
	paint()
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("expected idle canvas after trail settled, got delay=%v", delay)
	}

	// Jumping after an idle pause through a brief cursor-hide frame (as Neovim
	// does when redrawing) must still smear and emit shaded trail triangles.
	now += 5 * time.Second
	shell.say("\x1b[?25l")
	state.Wake()
	paint()
	shell.say("\x1b[20;50H\x1b[?25h")
	state.Wake()
	now += 16 * time.Millisecond
	canvas.Reset()
	canvas.SetClock(func() time.Duration { return now })
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, terminalHit(state, 0), false)
	paint()
	if delay, ok := canvas.NextFrame(); !ok || delay != 0 {
		t.Fatalf("expected display-cadence frame after hide/show jump, got delay=%v ok=%v", delay, ok)
	}
	foundTrail := false
	for _, tr := range canvas.Triangles() {
		if tr.Shaded && tr.HasClip {
			foundTrail = true
			break
		}
	}
	if !foundTrail {
		t.Fatal("expected shaded trail triangles to be painted after jump")
	}

	// ReduceMotion suppresses trails even when enabled.
	state.animationsOff = true
	shell.say("\x1b[18;45H")
	state.Wake()
	now += 16 * time.Millisecond
	paint()
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("expected no frame when animations are off, got delay=%v", delay)
	}
	state.animationsOff = false

	// Turning the trail off prevents frames on subsequent jumps.
	state.setTerminalCursorTrail(cursorTrailOff)
	shell.say("\x1b[2;2H")
	state.Wake()
	now += 16 * time.Millisecond
	paint()
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("expected no frame when cursor trail is off, got delay=%v", delay)
	}
}

func TestCursorTrailSafeguards(t *testing.T) {
	const cellW, cellH = float32(10), float32(20)
	spec := cursorTrailSpec{decayFast: 0.10, decaySlow: 0.40, minCells: 0}
	makeIn := func(col, row int, now time.Duration) cursorTrailInput {
		return cursorTrailInput{
			rect:  cursorRectLocal(col, row, term.CursorBlock, cursorNormal, cellW, cellH),
			cellW: cellW, cellH: cellH, cols: 120, rows: 40,
			spec: spec, enabled: true, now: now,
		}
	}

	// 1. Long jumps clamp smear span to maxTrailSpan without collapsing the trail.
	var trail cursorTrail
	trail.update(makeIn(0, 0, 0))
	if !trail.update(makeIn(110, 39, 50*time.Millisecond)) {
		t.Fatal("clamped long jump should still animate")
	}
	tc, hc := pointsCenter(trail.corners), pointsCenter(trail.target)
	span := float32(math.Hypot(float64(tc.X-hc.X), float64(tc.Y-hc.Y)))
	wantMax := maxTrailSpan(cellH, 40)
	if span > wantMax+0.5 {
		t.Fatalf("clamped trail span = %v, want <= %v", span, wantMax)
	}

	// 2. Rapid large-jump bursts (e.g. TUI redraw storms) suppress animation.
	trail.reset()
	trail.update(makeIn(0, 0, 0))
	active := false
	for i := 1; i <= cursorTrailBurstLimit; i++ {
		col := (i * 20) % 100
		active = trail.update(makeIn(col, i%30, time.Duration(i*10)*time.Millisecond))
	}
	if active {
		t.Fatal("expected burst protection to snap trail during rapid large jumps")
	}

	// Once the burst window cools down, normal jumps animate again.
	if !trail.update(makeIn(50, 10, 500*time.Millisecond)) {
		t.Fatal("expected trail to recover after burst window expires")
	}

	// 3. Prolonged cursor hiding (>300ms) and inactive windows clear the trail.
	state, _, _, shell := liveSession(t)
	state.terminalCursorSteady = true
	state.terminalCursorTrail = cursorTrailSmooth
	now := time.Second
	var canvas gfx.Canvas
	paint := func(winActive bool) {
		canvas.Reset()
		canvas.SetClock(func() time.Duration { return now })
		canvas.SetWindowActive(winActive)
		canvas.SetInteraction(gfx.ID{}, gfx.ID{}, terminalHit(state, 0), false)
		canvas.BeginFrame()
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		canvas.EndFrame()
	}
	paint(true)
	shell.say("\x1b[?25l")
	state.Wake()
	paint(true)
	now += cursorTrailHideGrace + 50*time.Millisecond
	paint(true)
	if state.sessions[0].term.trail.seeded {
		t.Fatal("expected prolonged cursor hiding to clear trail anchor")
	}
	// Re-seed and jump while window is inactive: no frame should be requested.
	shell.say("\x1b[?25h")
	state.Wake()
	paint(true)
	shell.say("\x1b[15;40H")
	state.Wake()
	now += 16 * time.Millisecond
	paint(false)
	if delay, ok := canvas.NextFrame(); ok {
		t.Fatalf("expected no animation frame when window is inactive, got delay=%v", delay)
	}
}
