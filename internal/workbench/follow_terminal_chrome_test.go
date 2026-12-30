package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

func paintedRectAt(canvas *gfx.Canvas, bounds gfx.Rect) (gfx.Rectangle, bool) {
	var found gfx.Rectangle
	ok := false
	for _, rect := range canvas.Rectangles() {
		if rect.Bounds == bounds && rect.Color.Alpha > 0 {
			found, ok = rect, true
		}
	}
	return found, ok
}

func TestSectionChromeFollowsTerminalColorScheme(t *testing.T) {
	size := gfx.Size{Width: 1280, Height: 800}
	windowBounds := gfx.Rect{Width: size.Width, Height: size.Height}

	for _, tc := range []struct {
		name     string
		mode     appearanceMode
		schemeID string
		wantSeg  func(*palette) ui.SegmentStyle
	}{
		{
			name:     "dark mode with gruvbox-dark",
			mode:     appearancePinnedDark,
			schemeID: "gruvbox-dark",
			wantSeg: func(p *palette) ui.SegmentStyle {
				return ui.SegmentStyle{Track: p.surfaceSoft, Selected: p.surfaceHot, Borderless: true}
			},
		},
		{
			name:     "light mode with solarized-light",
			mode:     appearancePinnedLight,
			schemeID: "solarized-light",
			wantSeg: func(p *palette) ui.SegmentStyle {
				return ui.SegmentStyle{Track: p.surfaceHot, Selected: p.surface, Borderless: true}
			},
		},
		{
			name:     "dark mode with solarized-light",
			mode:     appearancePinnedDark,
			schemeID: "solarized-light",
			wantSeg: func(p *palette) ui.SegmentStyle {
				return ui.SegmentStyle{Track: p.surfaceHot, Selected: p.surface, Borderless: true}
			},
		},
		{
			name:     "light mode with gruvbox-dark",
			mode:     appearancePinnedLight,
			schemeID: "gruvbox-dark",
			wantSeg: func(p *palette) ui.SegmentStyle {
				return ui.SegmentStyle{Track: p.surfaceSoft, Selected: p.surfaceHot, Borderless: true}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.chooseAppearanceMode(tc.mode)
			state.appearanceFollowTerminal = true
			if !state.setTerminalScheme(tc.schemeID) {
				t.Fatalf("failed to select terminal scheme %q", tc.schemeID)
			}

			wantANSIBlue := gfx.RGB(state.pal.ansi[4][0], state.pal.ansi[4][1], state.pal.ansi[4][2])
			wantANSIBlue.Alpha = 0.30
			if !state.pal.dark {
				wantANSIBlue.Alpha = 0.22
			}
			if got := state.Theme().Selection; got != wantANSIBlue {
				t.Fatalf("selection = %v, want terminal scheme ANSI blue %v", got, wantANSIBlue)
			}
			if got, want := state.pal.settingsSegments(), tc.wantSeg(state.pal); got != want {
				t.Fatalf("settingsSegments() = %+v, want %+v", got, want)
			}

			wantFrame := state.applicationGround(state.pal.shell)
			wantWorkspace := state.applicationGround(state.pal.workspace)

			for _, sec := range []struct {
				name      string
				section   uint8
				fullBleed bool
			}{
				{"hosts", sectionHosts, false},
				{"workspaces", sectionWorkspaces, false},
				{"forwards", sectionForwards, false},
				{"settings", sectionSettings, true},
			} {
				state.activeSection = sec.section
				var canvas gfx.Canvas
				state.Paint(&canvas, size)
				if got := state.sectionFullBleed(); got != sec.fullBleed {
					t.Fatalf("%s: sectionFullBleed() = %t, want %t", sec.name, got, sec.fullBleed)
				}
				if got := state.windowFrameColor(); got != wantFrame {
					t.Fatalf("%s: windowFrameColor() = %v, want %v", sec.name, got, wantFrame)
				}
				if rect, ok := paintedRectAt(&canvas, windowBounds); !ok || rect.Color != wantFrame {
					t.Fatalf("%s: window frame rect color = %v (found=%t), want %v", sec.name, rect.Color, ok, wantFrame)
				}
				wsBounds := state.chrome.workspaceSlot.Rect()
				wsFill := wsBounds.Inset(gfx.All(workspaceBorder))
				rect, ok := paintedRectAt(&canvas, wsFill)
				if !ok || rect.Color != wantWorkspace {
					t.Fatalf("%s: workspace rect color = %v (found=%t), want %v", sec.name, rect.Color, ok, wantWorkspace)
				}
				wantRadius := radius.surface - workspaceBorder
				if sec.fullBleed {
					wantRadius = 0
				}
				if rect.Radius != wantRadius {
					t.Fatalf("%s: workspace fill radius = %v, want %v", sec.name, rect.Radius, wantRadius)
				}
			}
		})
	}
}

func TestSectionChromeKeepsBuiltInColorsWithoutSchemePalette(t *testing.T) {
	size := gfx.Size{Width: 1280, Height: 800}
	windowBounds := gfx.Rect{Width: size.Width, Height: size.Height}

	for _, tc := range []struct {
		name           string
		mode           appearanceMode
		followTerminal bool
		schemeID       string
		section        uint8
		wantFrame      gfx.Color
		wantWorkspace  gfx.Color
		wantSeg        ui.SegmentStyle
	}{
		{
			name:           "dark hosts without follow",
			mode:           appearancePinnedDark,
			followTerminal: false,
			schemeID:       "gruvbox-dark",
			section:        sectionHosts,
			wantFrame:      darkPalette.shell,
			wantWorkspace:  darkPalette.workspace,
			wantSeg:        ui.SegmentStyle{Track: gfx.RGB(36, 39, 46), Selected: gfx.RGB(49, 54, 65), Borderless: true},
		},
		{
			name:           "dark settings with default scheme",
			mode:           appearancePinnedDark,
			followTerminal: true,
			schemeID:       defaultSchemeID,
			section:        sectionSettings,
			wantFrame:      gfx.RGB(21, 24, 29),
			wantWorkspace:  gfx.RGB(25, 28, 33),
			wantSeg:        ui.SegmentStyle{Track: gfx.RGB(36, 39, 46), Selected: gfx.RGB(49, 54, 65), Borderless: true},
		},
		{
			name:           "light hosts without follow",
			mode:           appearancePinnedLight,
			followTerminal: false,
			schemeID:       "solarized-light",
			section:        sectionHosts,
			wantFrame:      lightPalette.shell,
			wantWorkspace:  lightPalette.surface,
			wantSeg:        ui.SegmentStyle{Track: lightPalette.surfaceHot, Selected: lightPalette.surface, Borderless: true},
		},
		{
			name:           "light settings with default scheme",
			mode:           appearancePinnedLight,
			followTerminal: true,
			schemeID:       defaultSchemeID,
			section:        sectionSettings,
			wantFrame:      lightPalette.shell,
			wantWorkspace:  lightPalette.workspace,
			wantSeg:        ui.SegmentStyle{Track: lightPalette.surfaceHot, Selected: lightPalette.surface, Borderless: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.chooseAppearanceMode(tc.mode)
			state.appearanceFollowTerminal = tc.followTerminal
			state.terminalSchemes[state.terminalSchemeAppearance()] = tc.schemeID
			state.rebuildTerminalLook()
			state.activeSection = tc.section

			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			if got, want := state.sectionFullBleed(), tc.section == sectionSettings; got != want {
				t.Fatalf("sectionFullBleed() = %t, want %t", got, want)
			}
			if got := state.windowFrameColor(); got != tc.wantFrame {
				t.Fatalf("windowFrameColor() = %v, want %v", got, tc.wantFrame)
			}
			if rect, ok := paintedRectAt(&canvas, windowBounds); !ok || rect.Color != tc.wantFrame {
				t.Fatalf("window frame rect color = %v (found=%t), want %v", rect.Color, ok, tc.wantFrame)
			}
			wsBounds := state.chrome.workspaceSlot.Rect()
			wsFill := wsBounds.Inset(gfx.All(workspaceBorder))
			if rect, ok := paintedRectAt(&canvas, wsFill); !ok || rect.Color != tc.wantWorkspace {
				t.Fatalf("workspace rect color = %v (found=%t), want %v", rect.Color, ok, tc.wantWorkspace)
			}
			if got := state.pal.settingsSegments(); got != tc.wantSeg {
				t.Fatalf("settingsSegments() = %+v, want %+v", got, tc.wantSeg)
			}
		})
	}
}
