package workbench

import (
	"fmt"
	"sync"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

type hostsPanelDesktopRecorder struct {
	*followingDesktop
	mu     sync.Mutex
	wheels []desktop.Wheel
	keys   []desktop.KeyEvent
}

func (r *hostsPanelDesktopRecorder) SendWheel(x, y int, wheel desktop.Wheel, buttons desktop.Buttons) error {
	r.mu.Lock()
	r.wheels = append(r.wheels, wheel)
	r.mu.Unlock()
	return nil
}

func (r *hostsPanelDesktopRecorder) SendKey(event desktop.KeyEvent) error {
	r.mu.Lock()
	r.keys = append(r.keys, event)
	r.mu.Unlock()
	return nil
}

func (r *hostsPanelDesktopRecorder) takeWheels() []desktop.Wheel {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.wheels
	r.wheels = nil
	return out
}

func (r *hostsPanelDesktopRecorder) takeKeys() []desktop.KeyEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.keys
	r.keys = nil
	return out
}

func hostsPanelInteractionDriver(t *testing.T, state *State, size gfx.Size) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "hosts-panel-interaction", Width: int(size.Width), Height: int(size.Height),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
		OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if context.Terminal {
				return state.TerminalInput(context)
			}
			return nil
		},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

func setupRDPWithHostsPanel(t *testing.T, floating bool, extraHosts int, withGroup bool) (*State, *hostsPanelDesktopRecorder, gfx.Size) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.hosts[0].Protocol = protocolRDP
	group := ""
	if withGroup {
		group = "Lab"
		state.hostGroups = append(state.hostGroups, hostGroup{Name: group, Expanded: true})
	}
	for i := 0; i < extraHosts; i++ {
		state.hosts = append(state.hosts, Host{
			ID:       uint32(100 + i),
			Label:    fmt.Sprintf("Extra-%02d", i+1),
			Address:  fmt.Sprintf("10.0.1.%d", i+1),
			Protocol: protocolSSH,
			Group:    group,
		})
	}
	openHost(state)
	state.sessions[0].term.live = true
	remote := &hostsPanelDesktopRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}
	state.sessions[0].desk = newDesktopView(remote, true)
	state.rdpFloatingHosts = floating
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	return state, remote, size
}

func TestHostsPanelWheelDoesNotLeakToDesktop(t *testing.T) {
	for _, floating := range []bool{false, true} {
		mode := "docked"
		if floating {
			mode = "floating"
		}
		t.Run(mode, func(t *testing.T) {
			state, remote, size := setupRDPWithHostsPanel(t, floating, 2, false)
			driver := hostsPanelInteractionDriver(t, state, size)
			panel := state.hostsPanel.bounds
			pic := hitOf(t, driver, hitTerminalList.At(int(state.sessions[0].ID)))

			// Positive control: wheel on the exposed remote desktop reaches the remote.
			remote.takeWheels()
			if err := driver.Scroll(gfx.ScrollEvent{
				X: pic.Bounds.X + pic.Bounds.Width - 40, Y: pic.Bounds.Y + 40,
				DeltaY: 120, Viewport: size,
			}); err != nil {
				t.Fatal(err)
			}
			if got := remote.takeWheels(); len(got) == 0 {
				t.Fatal("positive control failed: wheel over exposed desktop did not reach remote")
			}

			// Header, search box, and unfilled list must never leak wheel events.
			searchHit := hitOf(t, driver, hitHostsPanelSearch)
			spots := []struct {
				name string
				x, y float32
			}{
				{"header", panel.X + 40, panel.Y + 16},
				{"search", searchHit.Bounds.X + 20, searchHit.Bounds.Y + 10},
				{"unfilled list", state.hostsPanel.body.X + 40, state.hostsPanel.body.Y + 15},
			}
			for _, spot := range spots {
				remote.takeWheels()
				if err := driver.Scroll(gfx.ScrollEvent{X: spot.x, Y: spot.y, DeltaY: 120, Viewport: size}); err != nil {
					t.Fatal(err)
				}
				if got := remote.takeWheels(); len(got) != 0 {
					t.Errorf("%s: wheel over %s leaked to remote desktop: %v", mode, spot.name, got)
				}
			}
		})

		t.Run(mode+"_overflow_list", func(t *testing.T) {
			state, remote, size := setupRDPWithHostsPanel(t, floating, 40, true)
			driver := hostsPanelInteractionDriver(t, state, size)
			body := state.hostsPanel.body
			if state.hostsPanel.tree.Scroll == nil || state.hostsPanel.tree.Scroll.Content <= state.hostsPanel.tree.Scroll.Viewport {
				t.Fatalf("%s: precondition failed: host list did not overflow viewport (%+v)", mode, state.hostsPanel.tree.Scroll)
			}

			// Mid-list scroll should scroll the host tree itself without leaking to remote.
			remote.takeWheels()
			if err := driver.Scroll(gfx.ScrollEvent{
				X: body.X + 40, Y: body.Y + 40, DeltaY: 120, Precise: true, Viewport: size,
			}); err != nil {
				t.Fatal(err)
			}
			if got := remote.takeWheels(); len(got) != 0 {
				t.Errorf("%s: mid-list wheel leaked to remote desktop: %v", mode, got)
			}
			if state.hostsPanel.tree.Scroll.Offset <= 0 {
				t.Errorf("%s: host tree did not scroll (offset=%v)", mode, state.hostsPanel.tree.Scroll.Offset)
			}

			// Scroll to the bottom, then wheel down again: must not leak.
			if err := driver.Scroll(gfx.ScrollEvent{
				X: body.X + 40, Y: body.Y + 40, DeltaY: 100000, Precise: true, Viewport: size,
			}); err != nil {
				t.Fatal(err)
			}
			remote.takeWheels()
			if err := driver.Scroll(gfx.ScrollEvent{
				X: body.X + 40, Y: body.Y + 40, DeltaY: 120, Viewport: size,
			}); err != nil {
				t.Fatal(err)
			}
			if got := remote.takeWheels(); len(got) != 0 {
				t.Errorf("%s: wheel at list bottom leaked to remote desktop: %v", mode, got)
			}
		})
	}
}

func TestHostsPanelCtrlWheelDoesNotZoomTerminal(t *testing.T) {
	state, _ := panelState(t, nil)
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	driver := hostsPanelInteractionDriver(t, state, size)
	panel := state.hostsPanel.bounds
	searchHit := hitOf(t, driver, hitHostsPanelSearch)
	initial := state.terminalFontSize

	for _, spot := range []struct {
		name string
		x, y float32
	}{
		{"header", panel.X + 40, panel.Y + 16},
		{"search", searchHit.Bounds.X + 20, searchHit.Bounds.Y + 10},
		{"unfilled list", state.hostsPanel.body.X + 40, state.hostsPanel.body.Y + 15},
	} {
		if err := driver.Scroll(gfx.ScrollEvent{
			X: spot.x, Y: spot.y, DeltaY: -120, Modifiers: primaryModifier, Viewport: size,
		}); err != nil {
			t.Fatal(err)
		}
		if state.terminalFontSize != initial {
			t.Errorf("primary+wheel over hosts panel %s zoomed terminal font from %v to %v",
				spot.name, initial, state.terminalFontSize)
			state.setTerminalFontSize(initial)
		}
	}

	// Positive control: primary+wheel over the terminal pane itself still zooms.
	termHit := hitOf(t, driver, state.activeTerminalFocusHit())
	if err := driver.Scroll(gfx.ScrollEvent{
		X: termHit.Bounds.X + 40, Y: termHit.Bounds.Y + 40,
		DeltaY: -120, Modifiers: primaryModifier, Viewport: size,
	}); err != nil {
		t.Fatal(err)
	}
	if state.terminalFontSize <= initial {
		t.Fatalf("positive control failed: primary+wheel over terminal did not zoom (font=%v)", state.terminalFontSize)
	}
}

func TestHostsPanelRowClickKeepsFocusOverDesktop(t *testing.T) {
	for _, floating := range []bool{false, true} {
		mode := "docked"
		if floating {
			mode = "floating"
		}
		t.Run(mode, func(t *testing.T) {
			state, remote, size := setupRDPWithHostsPanel(t, floating, 3, true)
			driver := hostsPanelInteractionDriver(t, state, size)
			desktopHit := hitTerminalList.At(int(state.sessions[0].ID))

			// Locate a group row and two consecutive host rows in the painted tree.
			groupIdx, hostIdx := -1, -1
			for i, row := range state.hostsPanel.rows {
				if row.Kind == hostTreeGroup && groupIdx < 0 {
					groupIdx = i
				}
				if row.Kind == hostTreeHost && hostIdx < 0 && i+1 < len(state.hostsPanel.rows) && state.hostsPanel.rows[i+1].Kind == hostTreeHost {
					hostIdx = i
				}
			}
			if groupIdx < 0 || hostIdx < 0 {
				t.Fatalf("missing group (%d) or consecutive host rows (%d) in %+v", groupIdx, hostIdx, state.hostsPanel.rows)
			}

			// Clicking a group row keeps focus on the group row instead of returning to RDP.
			groupID := state.hostsPanel.tree.RowID(groupIdx)
			groupHit := hitOf(t, driver, groupID)
			if err := driver.Click(groupHit.Bounds.X+30, groupHit.Bounds.Y+groupHit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if got := driver.Snapshot().Focused; got != groupID {
				t.Fatalf("%s: focus after clicking group row = %v, want %v (desktop=%v)", mode, got, groupID, desktopHit)
			}

			// Clicking a host row keeps focus on that host row; Down moves selection and Enter connects.
			hostID := state.hostsPanel.tree.RowID(hostIdx)
			nextHostID := state.hostsPanel.tree.RowID(hostIdx + 1)
			hostHit := hitOf(t, driver, hostID)
			if err := driver.Click(hostHit.Bounds.X+30, hostHit.Bounds.Y+hostHit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			if got := driver.Snapshot().Focused; got != hostID {
				t.Fatalf("%s: focus after clicking host row = %v, want %v (desktop=%v)", mode, got, hostID, desktopHit)
			}

			remote.takeKeys()
			if err := driver.Key(gfx.KeyDown, 0); err != nil {
				t.Fatal(err)
			}
			if keys := remote.takeKeys(); len(keys) != 0 {
				t.Fatalf("%s: KeyDown after clicking host row leaked to remote desktop: %+v", mode, keys)
			}
			if got := driver.Snapshot().Focused; got != nextHostID {
				t.Fatalf("%s: focus after KeyDown = %v, want next row %v", mode, got, nextHostID)
			}

			// Clicking back on the desktop picture returns focus to the remote desktop.
			pic := hitOf(t, driver, desktopHit)
			if err := driver.Click(pic.Bounds.X+pic.Bounds.Width-40, pic.Bounds.Y+40); err != nil {
				t.Fatal(err)
			}
			if got := driver.Snapshot().Focused; got != desktopHit {
				t.Fatalf("%s: focus after clicking desktop picture = %v, want %v", mode, got, desktopHit)
			}

			// Clicking the host row again and pressing Enter connects without leaking Enter to RDP.
			hostHit = hitOf(t, driver, hostID)
			if err := driver.Click(hostHit.Bounds.X+30, hostHit.Bounds.Y+hostHit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			sessionsBefore := len(state.sessions)
			remote.takeKeys()
			if err := driver.Key(gfx.KeyEnter, 0); err != nil {
				t.Fatal(err)
			}
			if keys := remote.takeKeys(); len(keys) != 0 {
				t.Fatalf("%s: KeyEnter after clicking host row leaked to remote desktop: %+v", mode, keys)
			}
			if len(state.sessions) != sessionsBefore+1 {
				t.Fatalf("%s: KeyEnter did not open selected host (sessions %d -> %d)", mode, sessionsBefore, len(state.sessions))
			}
		})
	}
}
