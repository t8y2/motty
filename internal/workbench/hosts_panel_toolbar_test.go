package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostsPanelToolbarHiddenOutsideSessionPage(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.hostsPanel.open = false

	// On a session page, the session manager toggle is visible and interactive.
	canvas, _ := paintedTexts(state)
	hit, ok := hitByID(canvas, hitHostsPanel)
	if !ok {
		t.Fatal("expected hitHostsPanel on session page")
	}
	if hit.Disabled {
		t.Fatal("expected hitHostsPanel to be enabled on wide session page")
	}

	// Switching to the hosts page hides the button and keeps its state untouched.
	state.setActiveSection(sectionHosts)
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostsPanel); ok {
		t.Fatal("hitHostsPanel should be hidden on hosts page")
	}
	state.Click(hitHostsPanel)
	if state.hostsPanel.open {
		t.Fatal("clicking hitHostsPanel on hosts page should not toggle hostsPanel.open")
	}
	state.executeShortcut(shortcutHostsPanel)
	if state.hostsPanel.open {
		t.Fatal("shortcutHostsPanel on hosts page should not toggle hostsPanel.open")
	}
	state.openCommandPalette()
	if slices.ContainsFunc(state.commandPalette.entries, func(e commandPaletteEntry) bool { return e.target == hitHostsPanel }) {
		t.Fatal("command palette should not offer hitHostsPanel on hosts page")
	}
	state.closeCommandPalette()

	// Settings page hides the button too, while toolbar settings keep the entry enabled.
	state.setActiveSection(sectionSettings)
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostsPanel); ok {
		t.Fatal("hitHostsPanel should be hidden on settings page")
	}
	if !state.toolbarVisible(toolbarWindow, hitHostsPanel) {
		t.Fatal("toolbarVisible should stay true so toolbar settings counts remain accurate")
	}

	// Returning to the session page restores the button and clicking toggles the panel.
	state.setActiveSection(sectionTerminal)
	canvas, _ = paintedTexts(state)
	if hit, ok := hitByID(canvas, hitHostsPanel); !ok || hit.Disabled {
		t.Fatalf("expected enabled hitHostsPanel after returning to session page (ok=%v disabled=%v)", ok, hit.Disabled)
	}
	state.Click(hitHostsPanel)
	if !state.hostsPanel.open {
		t.Fatal("clicking hitHostsPanel on session page should open the session manager")
	}
}

func TestHostsPanelToolbarVisibleOnRDPSessionPage(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.sessions[0].host.Protocol = protocolRDP
	state.sessions[0].term = nil
	state.hostsPanel.open = false
	state.moveToolbarDockTool(hitHostsPanel, toolbarDockLeftTop, gfx.ID{}, false)

	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitSFTPOpen); ok {
		t.Fatal("expected hitSFTPOpen to be absent on RDP desktop session page")
	}
	hit, ok := hitByID(canvas, hitHostsPanel)
	if !ok {
		t.Fatal("expected hitHostsPanel to remain visible on RDP desktop session page")
	}
	if hit.Disabled {
		t.Fatal("expected hitHostsPanel to be enabled on wide RDP desktop session page")
	}
	state.Click(hitHostsPanel)
	if !state.hostsPanel.open {
		t.Fatal("clicking hitHostsPanel on RDP desktop session page should open the session manager")
	}
}

func TestHostsPanelToolbarDisabledOnNarrowSessionPage(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.hostsPanel.open = false
	narrow := gfx.Size{Width: 640, Height: 760}
	state.viewport = narrow

	var canvas gfx.Canvas
	state.Paint(&canvas, narrow)
	hit, ok := hitByID(&canvas, hitHostsPanel)
	if !ok {
		t.Fatal("expected hitHostsPanel to remain visible on narrow session page")
	}
	if !hit.Disabled {
		t.Fatal("expected hitHostsPanel to be disabled when viewport is narrower than hostsPanelMinFrame")
	}
	state.Click(hitHostsPanel)
	if state.hostsPanel.open {
		t.Fatal("clicking disabled hitHostsPanel on narrow session page should not toggle hostsPanel.open")
	}
	state.executeShortcut(shortcutHostsPanel)
	if state.hostsPanel.open {
		t.Fatal("shortcutHostsPanel on narrow session page should not toggle hostsPanel.open")
	}
}

func TestHostsPanelDockReserveKeepsBackgroundTerminalSize(t *testing.T) {
	tests := []struct {
		name           string
		zone           toolbarDockZone
		visibleReserve func(*State) float32
	}{
		{"side", toolbarDockLeftTop, func(state *State) float32 {
			return state.toolbarDockSideReserveFor(true, state.terminalPage())
		}},
		{"bottom", toolbarDockBottom, func(state *State) float32 {
			return state.toolbarDockBottomReserve(state.terminalPage())
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			state.hostsPanel.open = false
			state.moveToolbarDockTool(hitHostsPanel, test.zone, gfx.ID{}, false)
			state.Resize(gfx.Size{Width: 1400, Height: 900})
			if test.visibleReserve(state) == 0 {
				t.Fatal("the session page should reserve room for its docked button")
			}

			state.setActiveSection(sectionHosts)
			if reserve := test.visibleReserve(state); reserve != 0 {
				t.Fatalf("hosts page reserved %v for the hidden button", reserve)
			}
			state.Resize(gfx.Size{Width: 1300, Height: 800})
			backgroundCols, backgroundRows := state.sessions[0].term.screen.Size()

			state.activateWorkspace(state.deck.ActiveWorkspace())
			cols, rows := state.sessions[0].term.screen.Size()
			if cols != backgroundCols || rows != backgroundRows {
				t.Fatalf("returning to the session resized its screen from %dx%d to %dx%d", backgroundCols, backgroundRows, cols, rows)
			}
		})
	}
}
