package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// commandW presses the close shortcut with the modifier this platform's defaults
// use: Command on macOS, Control elsewhere.
func commandW(state *State) gfx.EventResult {
	return state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "w", Key: gfx.Key('w')})
}

func TestControlWBelongsToTheRunningTerminal(t *testing.T) {
	for _, test := range []struct{ name, output, want string }{
		{"shell", "", "\x17"},
		{"alternate screen", "\x1b[?1049h", "\x17"},
		{"kitty releases", "\x1b[=3u", "\x1b[119;5:1u\x1b[119;5:3u"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			// Exercise the Windows/Linux close binding on macOS too.
			state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'w'})
			shell.say(test.output)
			state.Wake()
			target := terminalTestHit(state, &state.sessions[0])
			shell.input = nil
			for _, release := range []bool{false, true} {
				event := gfx.KeyEvent{Target: target, Text: "w", Modifiers: gfx.ModifierControl, Release: release}
				if result := state.Shortcut(event); result.Handled {
					t.Fatalf("Ctrl+W release=%v was taken by the application: %+v", release, result)
				}
				state.Key(event)
			}
			if got := string(shell.input); got != test.want {
				t.Fatalf("Ctrl+W sent %q, want %q", got, test.want)
			}
			if state.modal != modalNone || len(state.sessions) != 1 {
				t.Fatalf("Ctrl+W closed the terminal or opened a dialog: modal=%v sessions=%d", state.modal, len(state.sessions))
			}
		})
	}
}

func TestAReboundCloseShortcutStillClosesTheRunningTerminal(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'w'})
	result := state.Shortcut(gfx.KeyEvent{Target: terminalTestHit(state, &state.sessions[0]), Key: gfx.Key('w'), Text: "w", Modifiers: gfx.ModifierControl | gfx.ModifierShift})
	if !result.Handled || state.modal != modalCloseTabs {
		t.Fatalf("the rebound close shortcut did not ask to close: result=%+v modal=%v", result, state.modal)
	}
}

func TestTerminalShortcutPriorityInSplitPanes(t *testing.T) {
	state, first, second, firstID, secondID := twoPanes(t)
	state.terminalShortcutPriority = true
	state.shortcuts.chords.Set(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 'j'})
	first.say("\x1b[=3u")
	state.Wake()
	event := gfx.KeyEvent{Target: terminalTestHitByID(state, firstID), Modifiers: gfx.ModifierMeta, Text: "j"}
	for _, release := range []bool{false, true} {
		event.Release = release
		if state.Shortcut(event).Handled {
			t.Fatal("Motty intercepted the focused pane's chord")
		}
		state.Key(event)
	}
	if got := first.typed(); got != "\x1b[106;9:1u\x1b[106;9:3u" || second.typed() != "" {
		t.Fatalf("keyboard protocol input went to %q / %q", got, second.typed())
	}
	if !state.terminalTakesShortcuts(terminalTestHitByID(state, secondID)) {
		t.Fatal("the other live pane cannot take shortcuts")
	}
	if err := finishAppLock(t, state, appLockEnable, "", "shortcut fixture password"); err != nil {
		t.Fatal(err)
	}
	state.shortcuts.chords.Set(shortcutAppLock, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'u'})
	result := state.Shortcut(gfx.KeyEvent{Target: event.Target, Modifiers: gfx.ModifierControl, Text: "u"})
	if !result.Handled || !state.appLocked() {
		t.Fatal("the rebound app lock shortcut did not lock the window")
	}
}

func TestControlWStillClosesTheConnectionPageAfterTheShellOpens(t *testing.T) {
	for _, staleTarget := range []bool{false, true} {
		t.Run(map[bool]string{false: "no focus", true: "stale terminal focus"}[staleTarget], func(t *testing.T) {
			world, options := newClockedWorld(t)
			state := newTestState(t, options)
			fake := connect(t, state, world.world)
			fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			shell := fake.shell(t)
			session := &state.sessions[0]
			if session.term.shell == nil || !state.showsProgress(session) {
				t.Fatal("setup: a silent open shell must still show the connection page")
			}
			state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'w'})
			var target gfx.ID
			if staleTarget {
				target = terminalTestHit(state, session)
			}
			result := state.Shortcut(gfx.KeyEvent{Target: target, Text: "w", Modifiers: gfx.ModifierControl})
			if !result.Handled || state.modal != modalCloseTabs {
				t.Fatalf("Ctrl+W did not ask to close the connection page: result=%+v modal=%v", result, state.modal)
			}
			if len(shell.input) != 0 {
				t.Fatalf("the hidden shell received %q", shell.input)
			}
		})
	}
}

func TestControlWOnlyYieldsWhenTheTerminalOwnsTheKey(t *testing.T) {
	for _, test := range []struct {
		name     string
		target   func(*State) gfx.ID
		ended    bool
		modifier gfx.Modifiers
		wantPass bool
	}{
		{"no focus", func(*State) gfx.ID { return gfx.ID{} }, false, gfx.ModifierControl, false},
		{"tab focus", func(s *State) gfx.ID { return hitTabList.At(int(s.workspaceTabs[0].ID)) }, false, gfx.ModifierControl, false},
		{"ended terminal", func(s *State) gfx.ID { return terminalTestHit(s, &s.sessions[0]) }, true, gfx.ModifierControl, false},
		{"Command W", func(s *State) gfx.ID { return terminalTestHit(s, &s.sessions[0]) }, false, gfx.ModifierMeta, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: test.modifier, Char: 'w'})
			state.sessions[0].term.ended = test.ended
			result := state.Shortcut(gfx.KeyEvent{Target: test.target(state), Text: "w", Modifiers: test.modifier})
			if result.Handled == test.wantPass {
				t.Fatalf("handled=%v, want pass-through=%v", result.Handled, test.wantPass)
			}
		})
	}
}

func TestCommandWClosesAConnectingTab(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	connect(t, state, world)
	if state.deck.ActiveWorkspace() == 0 {
		t.Fatal("connecting opened no tab")
	}

	result := commandW(state)
	if !result.Handled {
		t.Fatalf("Command+W was not handled: %+v", result)
	}
	if len(state.sessions) != 0 {
		t.Fatalf("sessions = %d, want the connecting session closed", len(state.sessions))
	}
	if tabs := state.deck.Workspaces(nil); len(tabs) != 0 {
		t.Fatalf("tabs = %+v, want the tab itself gone", tabs)
	}
	if state.activeSection != sectionHosts {
		t.Fatalf("section = %v, want the host list", state.activeSection)
	}
}

func TestCommandWClosesOnlyTheActivePaneOfASplitWorkspace(t *testing.T) {
	state := threeVisiblePaneState(t)
	tabs := len(state.deck.Workspaces(nil))
	panes := len(state.Panes(nil))
	sessions := len(state.sessions)
	closing := state.activeSessionID

	commandW(state)
	if got := len(state.Panes(nil)); got != panes-1 {
		t.Fatalf("panes = %d, want %d", got, panes-1)
	}
	if len(state.sessions) != sessions-1 {
		t.Fatalf("sessions = %d, want %d", len(state.sessions), sessions-1)
	}
	if _, ok := state.sessionByID(closing); ok {
		t.Fatal("the active pane's session survived")
	}
	if got := len(state.deck.Workspaces(nil)); got != tabs {
		t.Fatalf("tabs = %d, want the workspace kept (%d)", got, tabs)
	}
	if _, _, ok := state.deck.PaneForSession(layoutcore.SessionID(state.activeSessionID)); !ok {
		t.Fatal("the new active session has no pane")
	}
}

// An empty pane has no session behind it, which is exactly what Command+W has to
// still close: first the pane, and then, as the last one, the tab.
func TestCommandWClosesAnEmptyPane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openEmptyTab(state) // a tab of one empty pane
	workspace := state.deck.ActiveWorkspace()
	state.Click(hitPaneSplitHorizontal)
	if panes := state.deck.Panes(workspace, nil); len(panes) != 2 || panes[0].SessionID != 0 {
		t.Fatalf("setup panes = %+v", panes)
	}
	if result := commandW(state); !result.Handled {
		t.Fatalf("Command+W on an empty pane: %+v", result)
	}
	if panes := state.deck.Panes(workspace, nil); len(panes) != 1 {
		t.Fatalf("panes = %+v, want the empty pane closed", panes)
	}
	commandW(state)
	if _, ok := state.deck.Layout(workspace); ok {
		t.Fatal("the last empty pane did not close its tab")
	}
}

// "+" opens a tab holding one empty pane: Command+W closes that tab too.
func TestCommandWClosesANewEmptyTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openEmptyTab(state)
	workspace := state.deck.ActiveWorkspace()
	if state.activeSessionID != 0 && state.deck.ActivePane(workspace) == 0 {
		t.Fatalf("setup: active session %d", state.activeSessionID)
	}
	tabs := len(state.deck.Workspaces(nil))
	commandW(state)
	if got := len(state.deck.Workspaces(nil)); got != tabs-1 {
		t.Fatalf("tabs = %d, want %d: Command+W left the empty tab", got, tabs-1)
	}
}

// With no tab open the host list is all there is, and Command+W closes the
// window, as it does in any macOS app.
func TestCommandWOnTheHostListClosesTheWindow(t *testing.T) {
	closed := 0
	options := testOptions(t)
	options.CloseWindow = func() { closed++ }
	state := New(options)
	t.Cleanup(state.Close)

	if result := commandW(state); !result.Handled {
		t.Fatalf("Command+W on the host list: %+v", result)
	}
	if closed != 1 {
		t.Fatalf("window close requests = %d, want 1", closed)
	}
}

// Tabs kept open behind the host list are not what Command+W is aimed at: the
// page on show is, so the tab survives and the window is asked to close.
func TestCommandWOnTheHostListLeavesTabsOpenBehindIt(t *testing.T) {
	closed := 0
	world, options := newWorld(t)
	options.CloseWindow = func() { closed++ }
	state := newTestState(t, options)
	connect(t, state, world)
	state.activeSection = sectionHosts
	tabs := len(state.deck.Workspaces(nil))

	commandW(state)
	if closed != 1 {
		t.Fatalf("window close requests = %d, want 1", closed)
	}
	if got := len(state.deck.Workspaces(nil)); got != tabs {
		t.Fatalf("tabs = %d, want %d: Command+W closed a tab that was not on show", got, tabs)
	}
}

func TestCloseTabShortcutClosesEndedAndReleasedRDPTabs(t *testing.T) {
	t.Run("ended RDP tab", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			chord  keymap.Chord
			event  func(gfx.ID) gfx.KeyEvent
			viaKey bool
		}{
			{
				name:  "Ctrl+W",
				chord: keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'w'},
				event: func(target gfx.ID) gfx.KeyEvent {
					return gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl, Key: gfx.Key('w'), Text: "w"}
				},
			},
			{
				name:  "Cmd+W",
				chord: keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 'w'},
				event: func(target gfx.ID) gfx.KeyEvent {
					return gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierMeta, Key: gfx.Key('w'), Text: "w"}
				},
			},
			{
				name:  "Ctrl+F4 via Key",
				chord: keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyF4},
				event: func(target gfx.ID) gfx.KeyEvent {
					return gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl, Key: gfx.KeyF4}
				},
				viaKey: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				remote := newFileDesktop()
				state, session := fileDesktopState(t, remote, true, Options{})
				state.shortcuts.chords.Set(shortcutCloseTab, tc.chord)
				target := hitTerminalList.At(int(session.ID))

				state.endDesktop(session)
				if !session.desk.ended || session.desk.released {
					t.Fatalf("setup: ended=%v released=%v", session.desk.ended, session.desk.released)
				}

				ev := tc.event(target)
				var result gfx.EventResult
				if tc.viaKey {
					result = state.Key(ev)
				} else {
					result = state.Shortcut(ev)
				}
				if !result.Handled {
					t.Fatalf("close shortcut %s on ended RDP tab was not handled: %+v", tc.name, result)
				}
				if len(state.sessions) != 0 || len(state.deck.Workspaces(nil)) != 0 {
					t.Fatalf("ended RDP tab survived close shortcut %s: sessions=%d tabs=%d", tc.name, len(state.sessions), len(state.deck.Workspaces(nil)))
				}
			})
		}
	})

	t.Run("live RDP tab waits for release then closes", func(t *testing.T) {
		remote := newFileDesktop()
		state, session := fileDesktopState(t, remote, true, Options{})
		state.shortcuts.chords.Set(shortcutCloseTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'w'})
		target := hitTerminalList.At(int(session.ID))
		ev := gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl, Key: gfx.Key('w'), Text: "w"}

		// While captured, Ctrl+W belongs to the remote desktop.
		if result := state.Shortcut(ev); result.Handled || len(state.sessions) != 1 {
			t.Fatalf("captured RDP tab did not leave Ctrl+W to the remote: result=%+v sessions=%d", result, len(state.sessions))
		}
		// After releasing keyboard capture, Ctrl+W closes the RDP tab.
		state.toggleCapture(session.desk)
		if result := state.Shortcut(ev); !result.Handled {
			t.Fatalf("released RDP tab did not handle Ctrl+W: %+v", result)
		}
		if len(state.sessions) != 0 || len(state.deck.Workspaces(nil)) != 0 {
			t.Fatalf("released RDP tab survived Ctrl+W: sessions=%d tabs=%d", len(state.sessions), len(state.deck.Workspaces(nil)))
		}
	})

	t.Run("ended RDP tab does not toggle capture on escape chord", func(t *testing.T) {
		remote := newFileDesktop()
		state, session := fileDesktopState(t, remote, true, Options{})
		target := hitTerminalList.At(int(session.ID))
		state.endDesktop(session)
		escape := gfx.KeyEvent{Target: target, Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Text: "g"}
		state.Key(escape)
		if session.desk.released {
			t.Fatal("escape chord toggled capture on an ended RDP tab")
		}
	})
}
