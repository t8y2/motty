package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

func ctrlCEvent(target gfx.ID) gfx.KeyEvent {
	return gfx.KeyEvent{Target: target, Text: "c", Modifiers: gfx.ModifierControl}
}

func routeCtrlCEvent(state *State, event gfx.KeyEvent) gfx.EventResult {
	result := state.Shortcut(event)
	if !result.Handled {
		return state.Key(event)
	}
	return result
}

func TestCtrlCCopyProtectionModes(t *testing.T) {
	for _, test := range []struct {
		name      string
		mode      terminalCtrlCMode
		protocol  hostProtocol
		protected bool
	}{
		{"classic ssh", ctrlCClassic, protocolSSH, false},
		{"classic local", ctrlCClassic, protocolLocal, false},
		{"local protects local", ctrlCLocal, protocolLocal, true},
		{"local protects WSL", ctrlCLocal, protocolWSL, true},
		{"local leaves ssh alone", ctrlCLocal, protocolSSH, false},
		{"all protects ssh", ctrlCAll, protocolSSH, true},
		{"all protects local", ctrlCAll, protocolLocal, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
			state.terminalCtrlCMode = test.mode
			session := &state.sessions[0]
			session.dialedProtocol = test.protocol
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			event := ctrlCEvent(terminalTestHit(state, session))
			shell.say("hello world\r\n")
			state.Wake()
			shell.input = nil
			line := session.term.screen.LineNumber(0)
			session.term.selection = terminalSelection{selected: true, anchor: term.Point{Line: line}, focus: term.Point{Line: line, Column: 4}}
			if result := routeCtrlCEvent(state, event); result.ClipboardText != "hello" || len(shell.input) != 0 {
				t.Fatalf("selected: copied %q, sent %q", result.ClipboardText, shell.input)
			}
			if test.protected {
				now += 100 * time.Millisecond
				if result := routeCtrlCEvent(state, event); result.ClipboardText != "hello" || len(shell.input) != 0 {
					t.Fatalf("second copy interrupted: copied %q, sent %q", result.ClipboardText, shell.input)
				}
			}
			// Selection after a later press is determined by the terminal, not
			// by clipboard contents from a previous copy.
			session.term.selection = terminalSelection{}
			now += 100 * time.Millisecond
			if result := routeCtrlCEvent(state, event); !result.Handled || result.ClipboardText != "" {
				t.Fatalf("first unselected result: %+v", result)
			}
			want := "\x03"
			if test.protected {
				want = ""
			}
			if got := string(shell.input); got != want {
				t.Fatalf("first sent %q, want %q", got, want)
			}
			if !test.protected {
				return
			}
			now += 100 * time.Millisecond
			repeat := event
			repeat.Repeat = true
			routeCtrlCEvent(state, repeat)
			if len(shell.input) != 0 {
				t.Fatalf("held key interrupted: %q", shell.input)
			}
			routeCtrlCEvent(state, event)
			if got := string(shell.input); got != "\x03" {
				t.Fatalf("double press sent %q", got)
			}
			routeCtrlCEvent(state, repeat)
			if got := string(shell.input); got != "\x03" {
				t.Fatalf("repeat after interrupt sent %q", got)
			}
			routeCtrlCEvent(state, event)
			if got := string(shell.input); got != "\x03" {
				t.Fatalf("third press should start a new pair, got %q", got)
			}
		})
	}
}

func TestCtrlCCopyProtectionRequiresConsecutivePresses(t *testing.T) {
	for _, test := range []struct {
		name    string
		between func(*State, *Session, *time.Duration)
	}{
		{"expired", func(_ *State, _ *Session, now *time.Duration) { *now += ctrlCDoublePress + time.Millisecond }},
		{"another key", func(s *State, session *Session, _ *time.Duration) {
			s.Key(gfx.KeyEvent{Target: terminalTestHit(s, session), Key: gfx.KeyRight})
		}},
		{"mouse", func(s *State, session *Session, _ *time.Duration) {
			s.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Target: terminalTestHit(s, session)})
		}},
		{"text", func(s *State, session *Session, _ *time.Duration) {
			s.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
		}},
		{"shell replaced", func(_ *State, session *Session, now *time.Duration) { session.term.shellOpened = *now }},
		{"window deactivated", func(s *State, _ *Session, _ *time.Duration) { s.WindowConfig(app.Config{}).OnDeactivate() }},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.terminalCtrlCMode = ctrlCAll
			session := &state.sessions[0]
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			event := ctrlCEvent(terminalTestHit(state, session))
			routeCtrlCEvent(state, event)
			now += 100 * time.Millisecond
			test.between(state, session, &now)
			shell.input = nil
			routeCtrlCEvent(state, event)
			if len(shell.input) != 0 {
				t.Fatalf("intervening input still interrupted: %q", shell.input)
			}
			routeCtrlCEvent(state, event)
			if got := string(shell.input); got != "\x03" {
				t.Fatalf("next consecutive press sent %q", got)
			}
		})
	}
}

func TestCtrlCCopyProtectionKittyRelease(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalCtrlCMode = ctrlCAll
	state.terminalShortcutPriority = true
	state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
	shell.say("\x1b[=3u")
	state.Wake()
	event := ctrlCEvent(terminalHit(state, 0))
	release := event
	release.Release = true
	shell.input = nil
	routeCtrlCEvent(state, event)
	routeCtrlCEvent(state, release)
	if len(shell.input) != 0 {
		t.Fatalf("first press/release sent %q", shell.input)
	}
	routeCtrlCEvent(state, event)
	routeCtrlCEvent(state, release)
	if got, want := string(shell.input), "\x1b[99;5:1u\x1b[99;5:3u"; got != want {
		t.Fatalf("second press/release sent %q, want %q", got, want)
	}
}

func TestCtrlCCopyProtectionSettings(t *testing.T) {
	state, _, _, _ := liveSession(t)
	if state.terminalCtrlCMode != ctrlCClassic {
		t.Fatal("existing profile changed behavior")
	}
	for _, mode := range []terminalCtrlCMode{ctrlCLocal, ctrlCAll} {
		state.terminalCtrlCMode = mode
		saved := state.snapshot()
		state.terminalCtrlCMode = ctrlCClassic
		state.restoreSettings(saved)
		if state.terminalCtrlCMode != mode {
			t.Fatalf("mode %q did not survive restore", mode)
		}
	}
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalInput)
	if state.terminalCtrlCMode != ctrlCClassic {
		t.Fatal("restoring input defaults did not restore traditional behavior")
	}
	saved := state.snapshot()
	saved.TerminalCtrlCMode = "unsupported"
	state.restoreSettings(saved)
	if state.terminalCtrlCMode != ctrlCClassic {
		t.Fatal("invalid mode did not fall back to traditional behavior")
	}
}

func TestCtrlCCopyProtectionHeadless(t *testing.T) {
	for _, tc := range []struct {
		name     string
		action   shortcutAction
		priority bool
	}{
		{"copy", shortcutCopy, true},
		{"cut", shortcutCut, false},
		{"new tab passed to terminal", shortcutNewTab, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, other := ctrlCSplit(t)
			state.terminalCtrlCMode = ctrlCAll
			state.terminalShortcutPriority = tc.priority
			state.shortcuts.chords.Unbind(shortcutCopy)
			state.shortcuts.chords.Set(tc.action, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			window, err := headless.Open(state.WindowConfig(app.Config{
				Title: "Ctrl+C copy protection", Width: 1100, Height: 740,
				Paint: state.Paint, TextInput: state.TerminalInput,
				OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
			}), nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer window.Close()
			if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
				t.Fatal(err)
			}
			shell.say("hello world\r\n")
			state.Wake()
			if err := window.Frame(); err != nil {
				t.Fatal(err)
			}
			session := &state.sessions[0]
			line := session.term.screen.LineNumber(0)
			session.term.selection = terminalSelection{selected: true, anchor: term.Point{Line: line}, focus: term.Point{Line: line, Column: 4}}
			window.Driver().SetClipboard("")
			shell.input, other.input = nil, nil
			if err := window.Keys("ctrl+c"); err != nil {
				t.Fatal(err)
			}
			if got := window.Driver().Clipboard(); got != "hello" || len(shell.input) != 0 || len(other.input) != 0 {
				t.Fatalf("selected first copy got %q, sent %q, other %q", got, shell.input, other.input)
			}
			now += ctrlCDoublePress + time.Millisecond
			session.term.selection = terminalSelection{}
			window.Driver().SetClipboard("unchanged")
			if err := window.Keys("ctrl+c"); err != nil {
				t.Fatal(err)
			}
			if got := window.Driver().Clipboard(); got != "unchanged" || len(shell.input) != 0 || len(other.input) != 0 {
				t.Fatalf("empty first press got %q, sent %q, other %q", got, shell.input, other.input)
			}
			now += 100 * time.Millisecond
			if err := window.Keys("ctrl+c"); err != nil {
				t.Fatal(err)
			}
			if got := string(shell.input); got != "\x03" || len(other.input) != 0 {
				t.Fatalf("double press sent %q, other %q", got, other.input)
			}
			shell.input = nil
			if err := window.Keys("ctrl+shift+c"); err != nil {
				t.Fatal(err)
			}
			if len(shell.input) != 0 || len(other.input) != 0 {
				t.Fatalf("Ctrl+Shift+C interrupted: %q", shell.input)
			}
		})
	}
}

func TestCtrlCCopyProtectionAcceptSuggestionBinding(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       completionMode
		suggestion bool
	}{
		{"list", completionList, true},
		{"inline", completionInline, true},
		{"no suggestion", completionInline, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			state.terminalCtrlCMode = ctrlCAll
			state.setCompletionMode(tc.mode)
			state.shortcuts.chords.Unbind(shortcutCopy)
			state.shortcuts.chords.Set(shortcutAcceptSuggestion, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
			if tc.suggestion {
				state.snippets.list = []snippet{{Name: "example", Command: "printf hello"}}
			}
			var line string
			shell.onWrite = func(input []byte) {
				line += string(input)
				shell.say("\r$ " + line)
			}
			advance(100 * time.Millisecond)
			typeTerminalText(state, "printf ")
			state.Wake()
			if tc.mode == completionList {
				if !state.completion.list.active {
					t.Fatal("expected a visible completion list")
				}
			} else if _, shown := state.commandGhost(&state.sessions[0], state.sessions[0].term.presentedCursor().Visible); shown != tc.suggestion {
				t.Fatalf("inline suggestion visible=%t, want %t", shown, tc.suggestion)
			}
			before := len(shell.typed())
			event := ctrlCEvent(terminalHit(state, 0))
			routeCtrlCEvent(state, event)
			if tc.suggestion {
				if got := shell.typed()[before:]; got != "hello" {
					t.Fatalf("accept suggestion sent %q, want %q", got, "hello")
				}
				if state.ctrlCGuard.armed != nil {
					t.Fatal("accepting a suggestion armed an interrupt")
				}
				return
			}
			if got := shell.typed()[before:]; got != "" {
				t.Fatalf("first press without a suggestion sent %q", got)
			}
			advance(100 * time.Millisecond)
			routeCtrlCEvent(state, event)
			if got := shell.typed()[before:]; got != "\x03" {
				t.Fatalf("double press without a suggestion sent %q, want Ctrl+C", got)
			}
		})
	}
}

func ctrlCSplit(t *testing.T) (*State, *fakeShell, *fakeShell) {
	t.Helper()
	state, world, _, localShell := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	remote := connect(t, state, world)
	remote.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	remoteShell := remote.shell(t)
	remoteShell.say("\x1b[0m")
	state.Wake()
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	state.ActivatePane(state.sessions[0].ID)
	return state, localShell, remoteShell
}

func TestCtrlCCopyProtectionPaneIsolation(t *testing.T) {
	state, localShell, remoteShell := ctrlCSplit(t)
	first, second := &state.sessions[0], &state.sessions[1]
	first.dialedProtocol = protocolWSL
	state.terminalCtrlCMode = ctrlCLocal
	state.shortcuts.chords.Set(shortcutCopy, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
	firstEvent := ctrlCEvent(terminalTestHit(state, first))
	localShell.input, remoteShell.input = nil, nil
	routeCtrlCEvent(state, firstEvent)
	// Even a focus round trip with no keyboard traffic cancels the arm.
	state.ActivatePane(second.ID)
	state.ActivatePane(first.ID)
	routeCtrlCEvent(state, firstEvent)
	if len(localShell.input) != 0 || len(remoteShell.input) != 0 {
		t.Fatalf("focus round trip interrupted: local=%q remote=%q", localShell.input, remoteShell.input)
	}
	routeCtrlCEvent(state, firstEvent)
	if got := string(localShell.input); got != "\x03" || len(remoteShell.input) != 0 {
		t.Fatalf("protected interrupt: local=%q remote=%q", got, remoteShell.input)
	}
	// Normal mode retains existing deliberate broadcast behavior.
	state.terminalCtrlCMode = ctrlCClassic
	localShell.input, remoteShell.input = nil, nil
	routeCtrlCEvent(state, firstEvent)
	if string(localShell.input) != "\x03" || string(remoteShell.input) != "\x03" {
		t.Fatalf("legacy broadcast changed: local=%q remote=%q", localShell.input, remoteShell.input)
	}
}

func TestCtrlCCopyProtectionSync(t *testing.T) {
	for _, mode := range []terminalCtrlCMode{ctrlCLocal, ctrlCAll} {
		entries, _, _, err := splitState(savedState{TerminalCtrlCMode: string(mode)}, newConfigBase(), nil)
		if err != nil {
			t.Fatal(err)
		}
		// Another device receives the shared records without this device's local data.
		restored, _, err := joinState(entries, nil)
		if err != nil || restored.TerminalCtrlCMode != string(mode) {
			t.Fatalf("sync %q: got %q, %v", mode, restored.TerminalCtrlCMode, err)
		}
	}
}

func TestCtrlCCopyProtectionFollowsLocalTabAcrossWindows(t *testing.T) {
	source, _, _, shell := liveSession(t)
	dest := newTestState(t, testOptions(t))
	source.terminalCtrlCMode, dest.terminalCtrlCMode = ctrlCLocal, ctrlCLocal
	// A tab opened through the local terminal picker carries localHostID,
	// even if the user runs an SSH client inside that shell.
	source.sessions[0].HostID = localHostID
	shell.input = nil
	routeCtrlCEvent(source, ctrlCEvent(terminalHit(source, 0)))
	if len(shell.input) != 0 {
		t.Fatalf("local tab sent %q", shell.input)
	}
	payload, ok := source.detachWorkspace(source.deck.ActiveWorkspace())
	if !ok || !dest.attachPayload(payload, tabDrop{kind: dropReorder}) {
		t.Fatal("could not move the local tab")
	}
	event := ctrlCEvent(terminalHit(dest, 0))
	routeCtrlCEvent(dest, event)
	if len(shell.input) != 0 {
		t.Fatalf("first press in another window sent %q", shell.input)
	}
	routeCtrlCEvent(dest, event)
	if got := string(shell.input); got != "\x03" {
		t.Fatalf("second press in another window sent %q", got)
	}
}

func TestCtrlCCopyProtectionKeepsNewTabBinding(t *testing.T) {
	state, _, _, shell := liveSession(t)
	if state.terminalCtrlCMode != ctrlCClassic {
		t.Fatal("protection should default to off")
	}
	state.terminalCtrlCMode = ctrlCAll
	state.terminalShortcutPriority = false
	state.shortcuts.chords.Unbind(shortcutCopy)
	state.shortcuts.chords.Set(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'c'})
	shell.input = nil
	result := routeCtrlCEvent(state, ctrlCEvent(terminalTestHit(state, &state.sessions[0])))
	if !result.Handled || state.modal != modalCommandPalette || !state.commandPalette.connect || len(shell.input) != 0 {
		t.Fatalf("new tab: handled=%v modal=%v sent=%q", result.Handled, state.modal, shell.input)
	}
}
