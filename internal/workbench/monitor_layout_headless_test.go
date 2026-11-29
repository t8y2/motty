//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	layoutcore "motty/internal/workspace"
)

func TestMonitorOuterPanelLayoutsAndResizeAtDisplayScales(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		for _, side := range []layoutcore.ContextSide{layoutcore.ContextLeft, layoutcore.ContextRight} {
			for _, left := range []bool{false, true} {
				t.Run(fmt.Sprintf("%g/files-%d/monitor-left-%v", scale, side, left), func(t *testing.T) {
					state, s := monitorFixture(t)
					original := s.stats
					id := state.deck.ActiveWorkspace()
					c, _ := state.deck.Context(id)
					setPanelSide(t, state, sidePanelFiles, side == layoutcore.ContextLeft)
					setPanelSide(t, state, sidePanelMonitor, left)
					_ = state.deck.SetContext(id, c)
					view, err := headless.Open(state.WindowConfig(app.Config{Title: "Panels", Width: 1600, Height: 900, Tree: Tree(), Paint: state.Paint, OnResize: state.Resize, OnPointer: state.Pointer, OnKey: state.Key}), nil, headless.Options{Scale: scale})
					if err != nil {
						t.Fatal(err)
					}
					defer view.Close()
					check := func() {
						t.Helper()
						m, f, term := state.monitorRect, state.contextRect, state.workspacePixelBounds(state.viewport)
						ordered := []gfx.Rect{f, term}
						if side == layoutcore.ContextRight {
							ordered = []gfx.Rect{term, f}
						}
						if left {
							ordered = append([]gfx.Rect{m}, ordered...)
						} else {
							ordered = append(ordered, m)
						}
						if rail, ok := state.terminalSideRailBounds(state.viewport); !ok {
							t.Fatal("shared terminal toolbar is missing")
						} else if state.terminalToolbarPosition == terminalToolbarLeft {
							if ordered[0].X != rail.X+rail.Width {
								t.Fatalf("panels do not begin inside the left rail: panels=%v rail=%v", ordered, rail)
							}
						} else if ordered[2].X+ordered[2].Width != rail.X {
							t.Fatalf("panels do not end inside the right rail: panels=%v rail=%v", ordered, rail)
						}
						for i := 0; i < 2; i++ {
							if ordered[i].X+ordered[i].Width > ordered[i+1].X {
								t.Fatalf("overlapping or wrong order: %v", ordered)
							}
						}
					}
					check()
					x := state.monitorDividerX()
					if hit, ok := hitByIDInSnapshot(view.Snapshot(), hitMonitorDivider); !ok {
						t.Fatal("the monitor divider has no hit")
					} else if hit.Bounds.X > x || x > hit.Bounds.X+hit.Bounds.Width {
						t.Fatalf("the divider's hit at %v does not contain the edge at %v", hit.Bounds, x)
					}
					delta := float32(40)
					if !left {
						delta = -delta
					}
					// The drag goes through the window's routing, as the pointer does:
					// a press on the divider, the motion, and the release.
					if err = view.Press(x, 200); err != nil {
						t.Fatal(err)
					}
					if err = view.Move(x+delta, 200); err != nil {
						t.Fatal(err)
					}
					if err = view.Release(x+delta, 200); err != nil {
						t.Fatal(err)
					}
					if state.monitorRect.Width != monitorWidth+40 {
						t.Fatalf("resize width=%v", state.monitorRect.Width)
					}
					check()
					left = !left
					hint := state.messages.Monitor.MoveRight
					if left {
						hint = state.messages.Monitor.MoveLeft
					}
					if err = view.ClickLabel(hint); err != nil {
						t.Fatal(err)
					}
					check()
					after, _ := state.deck.Context(id)
					if state.panelOnLeft(sidePanelFiles) != (side == layoutcore.ContextLeft) || state.panelOnLeft(sidePanelMonitor) != left || after.Width != c.Width || !after.Open || after.MonitorWidth != monitorWidth+40 || state.contextSession().stats != original {
						t.Fatal("moving panels changed content or widths")
					}
					_, fileHint := state.sftpPanelMoveAction()
					if err = view.ClickLabel(fileHint); err != nil {
						t.Fatal(err)
					}
					side = layoutcore.ContextRight - side
					check()
					after, _ = state.deck.Context(id)
					if state.panelOnLeft(sidePanelMonitor) != left || state.panelOnLeft(sidePanelFiles) != (side == layoutcore.ContextLeft) {
						t.Fatal("file move changed monitor side")
					}
					if dir := os.Getenv("MOTTY_PANEL_SCREENSHOTS"); dir != "" && scale == 1.5 {
						if err = view.Screenshot(filepath.Join(dir, fmt.Sprintf("panels-files-%d-monitor-left-%v.png", side, left))); err != nil {
							t.Fatal(err)
						}
						if left {
							s.stats.state = remoteStatsMeasuring
							s.stats.panel.count = 0
							if err = view.Resize(1600, 900); err != nil {
								t.Fatal(err)
							}
							if err = view.Screenshot(filepath.Join(dir, "panels-loading.png")); err != nil {
								t.Fatal(err)
							}
						}
					}
				})
			}
		}
	}
}

func TestMonitorSideWithFilesClosedAndAIDocked(t *testing.T) {
	state, _ := monitorFixture(t)
	id := state.deck.ActiveWorkspace()
	size := gfx.Size{Width: 2000, Height: 900}
	state.ai.open = true
	for _, side := range []layoutcore.ContextSide{layoutcore.ContextLeft, layoutcore.ContextRight} {
		c, _ := state.deck.Context(id)
		setPanelSide(t, state, sidePanelFiles, side == layoutcore.ContextLeft)
		setPanelSide(t, state, sidePanelMonitor, side == layoutcore.ContextLeft)
		c.Open = false
		_ = state.deck.SetContext(id, c)
		state.Paint(&gfx.Canvas{}, size)
		term := state.workspacePixelBounds(size)
		monitor := state.monitorRect
		if term.Width < minPaneWidth || monitor.X+monitor.Width > size.Width-state.aiReserve(id, size) {
			t.Fatalf("overlapping AI: %v %v", term, monitor)
		}
		if base := state.baseWorkspacePixelBounds(size); side == layoutcore.ContextLeft && monitor.X != base.X {
			t.Fatalf("monitor at %v, not at the content's left edge %v", monitor.X, base.X)
		}
		c.Open = true
		_ = state.deck.SetContext(id, c)
		state.Paint(&gfx.Canvas{}, size)
		fileWidth := c.Width
		x := state.contextRect.X - 40
		if side == layoutcore.ContextLeft {
			x = state.contextRect.X + state.contextRect.Width + 40
		}
		state.dragContextDivider(gfx.PointerEvent{Viewport: size, X: x})
		after, _ := state.deck.Context(id)
		if after.Width <= fileWidth || after.MonitorWidth != c.MonitorWidth {
			t.Fatalf("file divider changed wrong panel: %+v", after)
		}
	}
}

func TestMonitorMeasuringCentersSpinnerAndText(t *testing.T) {
	state, s := monitorFixture(t)
	s.stats.state = remoteStatsMeasuring
	s.stats.panel.count = 0
	size := gfx.Size{Width: 1280, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	found := false
	for _, text := range canvas.Texts() {
		if text.Value == state.remoteStatsText(s.stats) {
			found = true
			body := state.monitorScrollArea(&s.stats.panel).Geometry().Viewport
			center := text.Bounds.X + canvas.TextWidthWeight(text.Value, 13, gfx.WeightRegular)/2
			if math.Abs(float64(center-(body.X+body.Width/2))) > 1 {
				t.Fatalf("text not horizontally centered: %v", text.Bounds)
			}
			if text.Bounds.Y+text.Bounds.Height/2 < body.Y || text.Bounds.Y+text.Bounds.Height/2 > body.Y+body.Height {
				t.Fatalf("loading text is outside the panel body: %v body %v", text.Bounds, body)
			}
		}
	}
	if !found {
		t.Fatal("missing loading text")
	}
	if _, scheduled := canvas.NextFrame(); !scheduled {
		t.Fatal("spinner is not animated")
	}
}

func TestMonitorDrawerFollowsItsOwnSide(t *testing.T) {
	for _, left := range []bool{false, true} {
		state, _ := monitorFixture(t)
		id := state.deck.ActiveWorkspace()
		c, _ := state.deck.Context(id)
		c.Open = false
		setPanelSide(t, state, sidePanelMonitor, left)
		_ = state.deck.SetContext(id, c)
		view, err := headless.Open(state.WindowConfig(app.Config{Width: 800, Height: 700, Tree: Tree(), Paint: state.Paint, OnResize: state.Resize, OnPointer: state.Pointer}), nil, headless.Options{Scale: 1.25})
		if err != nil {
			t.Fatal(err)
		}
		if !state.monitorDrawer(state.viewport) || (state.monitorRect.X < 400) != left {
			t.Fatalf("wrong drawer side: left=%v bounds=%v", left, state.monitorRect)
		}
		view.Close()
	}
}
