package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestRDPFloatingHostsSettingIsAboveTheWindowToolbarTools(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		state := newTestState(t, freshOptions(t))
		state.setLanguage(language)
		state.activeSection, state.settingsCategory = sectionSettings, settingsLayout
		size := gfx.Size{Width: 640, Height: 480}
		for _, group := range []toolbarGroup{toolbarTerminal, toolbarSFTP} {
			state.openToolbarSettings(group)
			canvas, _ := paintAt(state, size)
			if _, ok := hitByID(canvas, hitSettingsRDPFloatingHosts); ok {
				t.Fatal("the RDP switch appeared outside the Window toolbar editor")
			}
		}
		state.openToolbarSettings(toolbarWindow)
		driver := paneDriver(t, state, size)
		toggle := hitOf(t, driver, hitSettingsRDPFloatingHosts).Bounds
		if toggle.Bottom() > state.toolbarEditor.list.Rect().Y {
			t.Fatal("the RDP switch overlaps the toolbar list")
		}
		if err := driver.Click(toggle.X+toggle.Width/2, toggle.Y+toggle.Height/2); err != nil {
			t.Fatal(err)
		}
		if !state.snapshot().RDPFloatingHosts || state.modal != modalToolbarSettings {
			t.Fatal("the switch did not save the RDP preference")
		}
		state.Click(hitToolbarReset)
		if state.snapshot().RDPFloatingHosts {
			t.Fatal("reset did not restore docked behavior")
		}
	}
}

func TestRDPHostsOverlayIsOptInAndScopedToRDP(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	rdp, _, _, _, _ := followState(t, 1, true, size)
	rdp.hostsPanel.open = false
	closed := rdp.windowDockPlan(size).content
	rdp.hostsPanel.open = true
	if rdp.windowDockPlan(size).content.Width >= closed.Width {
		t.Fatal("the default must leave room for the docked RDP host list")
	}
	rdp.restoreLocal(savedState{RDPFloatingHosts: true})
	if !rdp.snapshot().RDPFloatingHosts {
		t.Fatal("the enabled preference did not round-trip")
	}
	rdp.hostsPanel.open = true
	if got := rdp.windowDockPlan(size).content; got != closed {
		t.Fatalf("the opt-in took space from RDP: got %v, want %v", got, closed)
	}
	terminal, _ := panelState(t, nil)
	terminal.rdpFloatingHosts = true
	terminal.hostsPanel.open = false
	closed = terminal.windowDockPlan(size).content
	terminal.hostsPanel.open = true
	if terminal.windowDockPlan(size).content.Width >= closed.Width {
		t.Fatal("the RDP-only switch floated the terminal host list")
	}
}

func TestRDPHostsPanelFloatsWithoutResizingDesktop(t *testing.T) {
	for _, edge := range []components.DockEdge{components.DockLeft, components.DockRight, components.DockBottom} {
		size := gfx.Size{Width: 1400, Height: 900}
		state, session, server, _, screen := followState(t, 1, true, size)
		state.rdpFloatingHosts = true
		state.setPanelEdge(sidePanelHosts, edge)
		state.hostsPanel.open = false
		screen.paint(size, 0)
		pane := session.desk.area
		target := state.desktopTargetFor(session)
		requests := len(server.asked())
		state.Click(hitHostsPanel)
		screen.paint(size, time.Second)
		screen.paint(size, time.Second+desktopResizeDelay)
		if !state.windowDockPlan(size).docked(sidePanelHosts) || state.hostsPanel.bounds.Width <= 0 {
			t.Fatal("open panel was not laid out")
		}
		if session.desk.area != pane || state.desktopTargetFor(session) != target || len(server.asked()) != requests {
			t.Fatalf("edge %v: opening resized RDP: before=%v after=%v requests=%v", edge, pane, session.desk.area, server.asked())
		}
		state.Click(hitHostsPanel)
		screen.paint(size, 2*time.Second)
		screen.paint(size, 2*time.Second+desktopResizeDelay)
		if session.desk.area != pane || len(server.asked()) != requests {
			t.Fatal("closing the overlay changed the desktop")
		}
	}
}

func TestRDPHostsOverlayTakesClicksOnlyInsidePanel(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	state, session, server, _, screen := followState(t, 1, true, size)
	state.rdpFloatingHosts = true
	state.hostsPanel.open = true
	screen.paint(size, time.Second)
	driver := paneDriver(t, state, size)
	panel := state.hostsPanel.bounds
	if panel.Width <= 0 || panel.Height <= 0 {
		t.Fatal("the hosts panel did not open")
	}
	count := func() int {
		server.mu.Lock()
		defer server.mu.Unlock()
		return len(server.pointer)
	}
	initial := count()
	if err := driver.Click(panel.X+panel.Width/2, panel.Y+panel.Height-16); err != nil {
		t.Fatal(err)
	}
	if count() != initial {
		t.Fatal("click inside the panel reached the desktop")
	}
	area := session.desk.area
	if err := driver.Click(area.X+area.Width/2, area.Y+area.Height/2); err != nil {
		t.Fatal(err)
	}
	if count() == initial {
		t.Fatal("click on the exposed desktop did not reach the server")
	}
}
