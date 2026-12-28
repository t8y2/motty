package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestAIPanelOnRDPDesktopAndPerTab(t *testing.T) {
	t.Run("rdp_panel_overlays_without_resize", func(t *testing.T) {
		size := gfx.Size{Width: 1440, Height: 900}
		state, session, server, _, screen := followState(t, 1, true, size)
		defer func() { _ = server.Close() }()

		screen.paint(size, 0)
		initialW, initialH := session.desk.area.Width, session.desk.area.Height

		// Opening the AI assistant over an RDP desktop must float as a drawer
		// and never shrink the desktop pane or trigger a remote resize.
		state.setAIPanelOpen(true)
		screen.paint(size, 10*time.Millisecond)
		if state.ai.panel.mode != aiPanelDrawer {
			t.Fatalf("AI panel mode on RDP desktop = %v, want aiPanelDrawer (%v)", state.ai.panel.mode, aiPanelDrawer)
		}
		if session.desk.area.Width != initialW || session.desk.area.Height != initialH {
			t.Fatalf("desktop area changed on open: got %.0fx%.0f, want %.0fx%.0f", session.desk.area.Width, session.desk.area.Height, initialW, initialH)
		}

		// Advance past desktopResizeDelay.
		screen.paint(size, 10*time.Millisecond+desktopResizeDelay+time.Millisecond)
		if got := server.asked(); len(got) != 0 {
			t.Fatalf("opening AI panel triggered RDP resizes: %+v", got)
		}

		// Closing the AI assistant must also keep the desktop pane size and send no resize.
		state.setAIPanelOpen(false)
		screen.paint(size, 500*time.Millisecond)
		screen.paint(size, 500*time.Millisecond+desktopResizeDelay+time.Millisecond)
		if got := server.asked(); len(got) != 0 {
			t.Fatalf("closing AI panel triggered RDP resizes: %+v", got)
		}
	})

	t.Run("ai_panel_open_state_isolated_per_tab", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		size := gfx.Size{Width: 1440, Height: 900}
		state.Resize(size)

		// Create two workspaces/tabs.
		tab1, _, err := state.deck.Create("Tab 1")
		if err != nil {
			t.Fatalf("Create tab1: %v", err)
		}
		tab2, _, err := state.deck.Create("Tab 2")
		if err != nil {
			t.Fatalf("Create tab2: %v", err)
		}
		state.deck.ActivateWorkspace(tab1)
		state.setActiveSection(sectionTerminal)

		// Open AI panel on tab1 only.
		state.setAIPanelOpen(true)
		if !state.aiPanelVisible() {
			t.Fatal("expected AI panel open on tab1")
		}

		if !state.workspaceDockPlan(tab1, size).docked(sidePanelAssistant) ||
			state.workspaceDockPlan(tab2, size).docked(sidePanelAssistant) {
			t.Fatal("only the workspace with its assistant open should reserve dock space")
		}

		// Switching to tab2 should keep AI panel closed there.
		state.deck.ActivateWorkspace(tab2)
		if state.aiPanelVisible() {
			t.Fatal("expected AI panel closed on tab2")
		}

		if !state.workspaceDockPlan(tab1, size).docked(sidePanelAssistant) ||
			state.workspaceDockPlan(tab2, size).docked(sidePanelAssistant) {
			t.Fatal("switching workspaces changed their assistant dock space")
		}

		// Opening AI panel on tab2 and closing it should not close tab1.
		state.setAIPanelOpen(true)
		if !state.aiPanelVisible() {
			t.Fatal("expected AI panel open on tab2 after toggle")
		}
		state.setAIPanelOpen(false)
		if state.aiPanelVisible() {
			t.Fatal("expected AI panel closed on tab2 after close")
		}

		state.deck.ActivateWorkspace(tab1)
		if !state.aiPanelVisible() {
			t.Fatal("expected AI panel to remain open on tab1")
		}
	})
}

func TestAIPanelSectionVisibilityIsIndependentOfWorkspace(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	size := gfx.Size{Width: 1440, Height: 900}
	state.Resize(size)
	tab, _, err := state.deck.Create("Tab")
	if err != nil {
		t.Fatal(err)
	}
	state.deck.ActivateWorkspace(tab)
	state.setActiveSection(sectionHosts)
	state.setAIPanelOpen(true)
	if !state.aiPanelVisible() {
		t.Fatal("expected assistant open on Hosts")
	}
	if state.workspaceDockPlan(tab, size).docked(sidePanelAssistant) {
		t.Fatal("Hosts assistant took space from the hidden workspace")
	}

	state.setActiveSection(sectionTerminal)
	if state.aiPanelVisible() {
		t.Fatal("opening the Hosts assistant also opened the workspace assistant")
	}
	state.setAIPanelOpen(true)
	state.setActiveSection(sectionHosts)
	state.setAIPanelOpen(false)

	if !state.workspaceDockPlan(tab, size).docked(sidePanelAssistant) {
		t.Fatal("closing the Hosts assistant changed the hidden workspace geometry")
	}
	state.setActiveSection(sectionTerminal)
	if !state.aiPanelVisible() {
		t.Fatal("closing the Hosts assistant also closed the workspace assistant")
	}
	state.setActiveSection(sectionHosts)
	if state.aiPanelVisible() {
		t.Fatal("expected assistant to stay closed on Hosts")
	}
}
