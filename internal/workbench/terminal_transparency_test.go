package workbench

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func TestTerminalTransparencyAppearanceSlider(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.windowComposited.Store(true)
	driver := paneDriver(t, state, gfx.Size{Width: 1200, Height: 800})
	clickPaintedHit(t, driver, hitWindowSettings)
	clickPaintedHit(t, driver, hitSettingsCategoryList.At(int(settingsAppearance)))
	slider := hitOf(t, driver, hitTerminalTransparency).Bounds
	x, y := slider.X+slider.Width/2, slider.Y+slider.Height/2
	if err := driver.Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x+slider.Width/4, y); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x+slider.Width/4, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	got := int(state.terminalTransparency.Value)
	if got < 70 || got > 85 {
		t.Fatalf("dragged to three quarters, got %d%%", got)
	}
	if err := driver.Key(gfx.KeyRight, 0); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || saved.TerminalTransparency != got+1 {
		t.Fatalf("after Right: state %v, saved %d, want %d, focus %v, slider %v, err %v", state.terminalTransparency.Value, saved.TerminalTransparency, got+1, driver.Snapshot().Focused, state.terminalTransparency.ID, err)
	}
	again := newTestState(t, state.options)
	if again.terminalTransparency.Value != float32(got+1) {
		t.Fatalf("restored transparency = %v", again.terminalTransparency.Value)
	}
}

func TestTerminalTransparencyPaint(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.options.TerminalTransparency = true
	state.windowComposited.Store(true)
	shell.say("\x1b[48;2;9;29;73mANSI\x1b[0m normal text\r\n")
	state.Wake()
	size := gfx.Size{Width: 1200, Height: 800}
	window := state.WindowConfig(app.Config{})
	clear := window.ClearColor
	if !window.Transparent || clear.Alpha != 0 {
		t.Fatalf("the window must composite over the desktop with a transparent clear: %+v", window)
	}
	for _, percent := range []int{0, 35, 100} {
		state.terminalTransparency.Value = float32(percent)
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		// Accumulate every fill covering these pixels; an opaque root anywhere
		// beneath the terminal would otherwise hide the desktop.
		alphaAt := func(x, y float32) float64 {
			alpha := clear.Alpha
			for _, r := range canvas.Rectangles() {
				if pointInRect(x, y, r.Bounds) && (!r.HasClip || pointInRect(x, y, r.ClipOf)) {
					a := float64(r.Color.Alpha)
					alpha = a + alpha*(1-a)
				}
			}
			return alpha
		}
		if got, want := alphaAt(600, 400), 1-float64(percent)/100; math.Abs(got-want) > .001 {
			t.Fatalf("at %d%% transparency terminal alpha = %v, want %v", percent, got, want)
		}
		if alphaAt(600, 2) != 1 {
			t.Fatalf("translucent title bar at %d%%", percent)
		}
		var explicitBG, text bool
		for _, r := range canvas.Rectangles() {
			explicitBG = explicitBG || r.Color == gfx.RGB(9, 29, 73)
		}
		for _, label := range canvas.Texts() {
			if strings.Contains(label.Value, "normal text") {
				text = true
				if label.Style.Color.Alpha != 1 {
					t.Fatalf("terminal text alpha = %v", label.Style.Color.Alpha)
				}
			}
		}
		if !explicitBG || !text {
			t.Fatalf("explicit background drawn = %t, terminal text drawn = %t", explicitBG, text)
		}
	}
	state.bg = backgroundState{set: true, pix: []byte{0, 0, 0, 0}, width: 1, height: 1}
	if state.showsBackground() {
		t.Fatal("an opaque picture would hide the desktop")
	}
	state.terminalTransparency.Value = 0
	if !state.showsBackground() {
		t.Fatal("returning to 0% did not restore the picture")
	}
	state.options.TerminalTransparency = false
	state.terminalTransparency.Value = 50
	if state.desktopTransparency() != 0 || !state.showsBackground() {
		t.Fatal("an unsupported host applied desktop transparency")
	}
}

// A window the platform could not composite shows no desktop, so the setting
// must not make the terminal translucent over a black surface.
func TestTerminalTransparencyNeedsACompositedWindow(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.terminalTransparency.Value = 50
	config := state.WindowConfig(app.Config{})
	if !config.Transparent || config.OnTransparentChange == nil {
		t.Fatalf("the window did not ask for transparency: %+v", config)
	}
	if state.desktopTransparency() != 0 {
		t.Fatal("transparency applied before the platform composited the window")
	}
	config.OnTransparentChange(true)
	if state.desktopTransparency() == 0 {
		t.Fatal("transparency not applied once the window is composited")
	}
	config.OnTransparentChange(false)
	if state.desktopTransparency() != 0 {
		t.Fatal("transparency stayed on after the platform reported no compositing")
	}
}

func TestTerminalTransparencyKeepsAppLockOpaque(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.TerminalTransparency = true
	state.windowComposited.Store(true)
	state.terminalTransparency.Value = 100
	if err := finishAppLock(t, state, appLockEnable, "", "fixture password"); err != nil {
		t.Fatal(err)
	}
	state.lockApplication()
	if !state.appLocked() {
		t.Fatal("expected the active terminal to be locked")
	}

	size := gfx.Size{Width: 1200, Height: 800}
	bounds := gfx.Rect{Width: size.Width, Height: size.Height}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for _, fill := range canvas.Rectangles() {
		if fill.Bounds == bounds && fill.Color.Alpha == 1 && (!fill.HasClip || fill.ClipOf == bounds) {
			return
		}
	}
	t.Fatal("lock screen did not cover the transparent terminal with an opaque background")
}

// compositedAlphaAt accumulates every rectangle covering (x, y), snapping each
// clip the same way Viva's render.ScissorOf does (nearest device pixel).
func compositedAlphaAt(canvas *gfx.Canvas, x, y float32) (alpha float64, lastOpaque gfx.Color) {
	for _, r := range canvas.Rectangles() {
		if !pointInRect(x, y, r.Bounds) {
			continue
		}
		if r.HasClip && !pointInRect(x, y, canvas.SnapBox(r.ClipOf, 0)) {
			continue
		}
		a := float64(r.Color.Alpha)
		alpha = a + alpha*(1-a)
		if r.Color.Alpha >= 1 {
			lastOpaque = r.Color
		}
	}
	return alpha, lastOpaque
}

// A 1px dockGap at fractional display scales (125%, 150%, 175%, 250%) can snap
// adjacent panel and terminal edges ceil(scale) device pixels apart while a 1px
// hairline spans floor(scale) device pixels. With desktop transparency enabled
// (no opaque root fill), every device pixel in the divider gap must remain
// opaque without bleeding into the transparent terminal (#2585).
func TestTerminalTransparencyKeepsDockDividersOpaque(t *testing.T) {
	size := gfx.Size{Width: 1200, Height: 800}
	scales := []float32{1.0, 1.25, 1.5, 1.75, 2.0, 2.5}
	edges := []struct {
		name string
		edge components.DockEdge
	}{
		{"left", components.DockLeft},
		{"right", components.DockRight},
		{"bottom", components.DockBottom},
	}

	for _, scale := range scales {
		for _, tc := range edges {
			t.Run(fmt.Sprintf("files-%s/scale=%.2f", tc.name, scale), func(t *testing.T) {
				state, _, _, _ := openTestSFTP(t)
				state.options.TerminalTransparency = true
				state.windowComposited.Store(true)
				state.terminalTransparency.Value = 35
				state.setPanelEdge(sidePanelFiles, tc.edge)

				var canvas gfx.Canvas
				canvas.SetPixelScale(scale)
				state.Paint(&canvas, size)

				plan := state.workspaceDockPlan(state.deck.ActiveWorkspace(), size)
				pl := plan.at[sidePanelFiles]
				if !pl.Docked {
					t.Fatalf("files panel not docked on %s", tc.name)
				}
				gap := canvas.SnapBox(pl.Divider, 0)
				termBounds := canvas.SnapBox(state.workspacePixelBounds(size), 0)

				// Every device pixel inside the snapped divider gap must be fully opaque
				// and carry the crisp pal.line hairline.
				if tc.edge != components.DockBottom {
					y := gap.Y + gap.Height/2
					startDev := int(math.Floor(float64(gap.X)*float64(scale) + 0.5))
					endDev := int(math.Floor(float64(gap.Right())*float64(scale) + 0.5))
					if endDev <= startDev {
						t.Fatalf("empty snapped divider gap %+v", gap)
					}
					for dx := startDev; dx < endDev; dx++ {
						x := (float32(dx) + 0.5) / scale
						alpha, color := compositedAlphaAt(&canvas, x, y)
						if alpha < 0.999 || color != state.pal.line {
							t.Fatalf("divider pixel devX=%d (x=%.4f) alpha=%v color=%+v, want 1 / %+v (gap=%+v)", dx, x, alpha, color, state.pal.line, gap)
						}
					}
				} else {
					x := gap.X + gap.Width/2
					startDev := int(math.Floor(float64(gap.Y)*float64(scale) + 0.5))
					endDev := int(math.Floor(float64(gap.Bottom())*float64(scale) + 0.5))
					if endDev <= startDev {
						t.Fatalf("empty snapped divider gap %+v", gap)
					}
					for dy := startDev; dy < endDev; dy++ {
						y := (float32(dy) + 0.5) / scale
						alpha, color := compositedAlphaAt(&canvas, x, y)
						if alpha < 0.999 || color != state.pal.line {
							t.Fatalf("divider pixel devY=%d (y=%.4f) alpha=%v color=%+v, want 1 / %+v (gap=%+v)", dy, y, alpha, color, state.pal.line, gap)
						}
					}
				}

				// The terminal immediately beside the divider must keep its configured transparency.
				tx, ty := termBounds.X+termBounds.Width/2, termBounds.Y+termBounds.Height/2
				if alpha, _ := compositedAlphaAt(&canvas, tx, ty); math.Abs(alpha-0.65) > 0.001 {
					t.Fatalf("terminal interior alpha = %v, want 0.65", alpha)
				}
			})
		}
	}

	// Sibling docked panels (hosts + files on left, plus two panels sharing the
	// bottom dock band) must leave no transparent seam outside the terminal area
	// at any scale.
	wide := gfx.Size{Width: 1400, Height: 800}
	for _, scale := range []float32{1.0, 1.25, 1.5, 1.75, 2.0, 2.5} {
		t.Run(fmt.Sprintf("siblings/scale=%.2f", scale), func(t *testing.T) {
			state, _, _, _ := openTestSFTP(t)
			state.options.TerminalTransparency = true
			state.windowComposited.Store(true)
			state.terminalTransparency.Value = 100
			state.hostsPanel.open = true
			state.setPanelEdge(sidePanelHosts, components.DockLeft)
			state.setPanelEdge(sidePanelFiles, components.DockLeft)
			state.setPanelEdge(sidePanelAssistant, components.DockBottom)
			state.setPanelEdge(sidePanelMonitor, components.DockBottom)
			state.setAIPanelOpen(true)
			workspace := state.deck.ActiveWorkspace()
			ctx, _ := state.deck.Context(workspace)
			ctx.MonitorOpen = true
			_ = state.deck.SetContext(workspace, ctx)

			var canvas gfx.Canvas
			canvas.SetPixelScale(scale)
			state.Paint(&canvas, wide)

			winPlan := state.windowDockPlan(wide)
			plan := state.workspaceDockPlan(workspace, wide)
			if !winPlan.docked(sidePanelHosts) || !plan.docked(sidePanelFiles) || !plan.docked(sidePanelAssistant) || !plan.docked(sidePanelMonitor) {
				t.Fatalf("expected all 4 panels docked: hosts=%v files=%v assistant=%v monitor=%v",
					winPlan.docked(sidePanelHosts), plan.docked(sidePanelFiles), plan.docked(sidePanelAssistant), plan.docked(sidePanelMonitor))
			}

			termBounds := canvas.SnapBox(state.workspacePixelBounds(wide), 0)
			devW := int(wide.Width * scale)
			for _, sampleY := range []float32{200, 700} {
				for dx := 0; dx < devW; dx++ {
					x := (float32(dx) + 0.5) / scale
					if pointInRect(x, sampleY, termBounds) {
						continue
					}
					if alpha, _ := compositedAlphaAt(&canvas, x, sampleY); alpha < 0.999 {
						t.Fatalf("transparent seam at scale=%.2f devX=%d (x=%.4f, y=%.0f): alpha=%v (term=%+v)", scale, dx, x, sampleY, alpha, termBounds)
					}
				}
			}
			// Sample vertically through the bottom-dock top divider and the seam between the two bottom panels.
			devH := int(wide.Height * scale)
			seam := plan.at[sidePanelAssistant].Seam
			if seam.Width <= 0 || seam.Height <= 0 {
				t.Fatalf("expected non-empty bottom seam between assistant and monitor, got %+v", seam)
			}
			bottomGapX := seam.X + seam.Width/2
			for _, sampleX := range []float32{termBounds.X + 40, bottomGapX} {
				for dy := 0; dy < devH; dy++ {
					y := (float32(dy) + 0.5) / scale
					if pointInRect(sampleX, y, termBounds) {
						continue
					}
					if alpha, _ := compositedAlphaAt(&canvas, sampleX, y); alpha < 0.999 {
						t.Fatalf("transparent vertical seam at scale=%.2f devY=%d (x=%.4f, y=%.4f): alpha=%v (term=%+v)", scale, dy, sampleX, y, alpha, termBounds)
					}
				}
			}
		})
	}

	// Focusing the divider paints a translucent focus ring; the underlying divider
	// gap must still remain opaque at fractional scales.
	t.Run("focused-divider/scale=1.50", func(t *testing.T) {
		state, _, _, _ := openTestSFTP(t)
		state.options.TerminalTransparency = true
		state.windowComposited.Store(true)
		state.terminalTransparency.Value = 100
		state.setPanelEdge(sidePanelFiles, components.DockLeft)

		var canvas gfx.Canvas
		canvas.SetPixelScale(1.5)
		canvas.SetInteraction(gfx.ID{}, gfx.ID{}, hitContextDivider, true)
		state.Paint(&canvas, size)

		gap := canvas.SnapBox(state.workspaceDockPlan(state.deck.ActiveWorkspace(), size).at[sidePanelFiles].Divider, 0)
		y := gap.Y + gap.Height/2
		startDev := int(math.Floor(float64(gap.X)*1.5 + 0.5))
		endDev := int(math.Floor(float64(gap.Right())*1.5 + 0.5))
		for dx := startDev; dx < endDev; dx++ {
			x := (float32(dx) + 0.5) / 1.5
			if alpha, _ := compositedAlphaAt(&canvas, x, y); alpha < 0.999 {
				t.Fatalf("focused divider pixel devX=%d alpha=%v, want 1", dx, alpha)
			}
		}
	})
}

func TestBackgroundPictureKeepsDockDividerOpaqueAtFractionalScale(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.options.TerminalTransparency = false
	state.terminalTransparency.Value = 0
	state.bg = backgroundState{
		set: true, pix: []byte{20, 40, 60, 255}, width: 1, height: 1,
	}
	state.bg.visibility.Value = 40
	state.setPanelEdge(sidePanelFiles, components.DockLeft)
	if !state.showsBackground() {
		t.Fatal("expected background picture mode to be active")
	}

	size := gfx.Size{Width: 1200, Height: 800}
	var canvas gfx.Canvas
	canvas.SetPixelScale(1.5)
	state.Paint(&canvas, size)

	gap := canvas.SnapBox(state.workspaceDockPlan(state.deck.ActiveWorkspace(), size).at[sidePanelFiles].Divider, 0)
	y := gap.Y + gap.Height/2
	startDev := int(math.Floor(float64(gap.X)*1.5 + 0.5))
	endDev := int(math.Floor(float64(gap.Right())*1.5 + 0.5))
	for dx := startDev; dx < endDev; dx++ {
		x := (float32(dx) + 0.5) / 1.5
		if alpha, _ := compositedAlphaAt(&canvas, x, y); alpha < 0.999 {
			t.Fatalf("background-mode divider pixel devX=%d alpha=%v, want 1", dx, alpha)
		}
	}
	termBounds := canvas.SnapBox(state.workspacePixelBounds(size), 0)
	if alpha, _ := compositedAlphaAt(&canvas, termBounds.X+termBounds.Width/2, termBounds.Y+termBounds.Height/2); math.Abs(alpha-0.6) > 0.001 {
		t.Fatalf("terminal interior alpha over background picture = %v, want 0.6", alpha)
	}
}
