package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

func TestBackspaceDeletesCurrentInputSelection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		start, end    int
		active, block bool
		want          string
	}{
		{"middle", 3, 5, true, false, "\x1b[D\x1b[D\x7f\x7f\x7f"},
		{"reverse", 5, 3, true, false, "\x1b[D\x1b[D\x7f\x7f\x7f"},
		{"four selected", 3, 6, true, false, "\x1b[D\x7f\x7f\x7f\x7f"},
		{"whole input", 2, 7, true, false, "\x7f\x7f\x7f\x7f\x7f\x7f"},
		{"prompt", 1, 5, true, false, "\x7f"},
		{"submitted", 3, 5, false, false, "\x7f"},
		{"rectangle", 3, 5, true, true, "\x7f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			state.terminalBackspaceSelection = true
			terminal := session.term
			terminal.screen = term.New(40, 6, 100)
			terminal.screen.SetPromptToken("test")
			terminal.screen.Write([]byte("\x1b]133;A;motty=test\a$ \x1b]133;B;motty=test\aabcdef"))
			terminal.commandReporting = true
			terminal.inputGuard.active = tc.active
			terminal.inputGuard.known = true
			terminal.inputGuard.prefix = "abcdef"
			terminal.selection.selectRange(term.Point{Line: 1, Column: tc.start}, term.Point{Line: 1, Column: tc.end})
			terminal.selection.block = tc.block
			shell.mu.Lock()
			shell.input = nil
			shell.mu.Unlock()
			state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyBackspace})
			shell.mu.Lock()
			got := string(shell.input)
			shell.mu.Unlock()
			if tc.name == "middle" && state.completion.autoHold.holds(session.ID) {
				t.Fatal("selection deletion kept automatic completion suppressed")
			}
			if tc.name == "whole input" && !terminal.inputGuard.eraseRequested {
				t.Fatal("whole-input deletion lost the erased-prompt signal")
			}
			if got != tc.want {
				t.Fatalf("wire = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBackspaceSelectionLeavesShellSuggestionAlone(t *testing.T) {
	for _, tc := range []struct {
		name, suggestion, cursor string
		start, end               int
		want                     string
	}{
		{"grey suggestion", "\x1b[90mcd", "\x1b[2D", 9, 9, "\x7f"},
		{"suggestion after editable suffix", "\x1b[90mcd", "\x1b[3D", 8, 9, "\x7f"},
		{"reported suggestion color", "\x1b]777;motty-suggestion;test;42\a\x1b[38;5;42mcd", "\x1b[2D", 9, 9, "\x7f"},
		{"selection before suggestion", "\x1b[90mcd", "\x1b[2D", 7, 8, "\x7f\x7f"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			state.terminalBackspaceSelection = true
			terminal := session.term
			terminal.screen = term.New(40, 6, 100)
			terminal.screen.SetPromptToken("test")
			terminal.screen.Write([]byte("\x1b]133;A;motty=test\a$ \x1b]133;B;motty=test\aecho ab" +
				tc.suggestion + "\x1b[0m" + tc.cursor))
			terminal.commandReporting = true
			terminal.inputGuard.active = true
			terminal.selection.selectRange(term.Point{Line: 1, Column: tc.start}, term.Point{Line: 1, Column: tc.end})
			before := len(shell.typed())
			state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyBackspace})
			if got := shell.typed()[before:]; got != tc.want {
				t.Fatalf("wire = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBackspaceSelectionSettingDefaultsAndPersistence(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if state.terminalBackspaceSelection || state.snapshot().TerminalBackspaceSelection {
		t.Fatal("selection deletion must default to off")
	}
	state.Click(hitSettingsBackspaceSelection)
	if !state.terminalBackspaceSelection {
		t.Fatal("settings toggle did not enable selection deletion")
	}
	saved := state.snapshot()
	if !saved.TerminalBackspaceSelection {
		t.Fatal("snapshot lost the enabled setting")
	}
	path := filepath.Join(t.TempDir(), "config.db")
	if err := saveState(path, saved); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := loadState(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := newTestState(t, testOptions(t))
	restored.restoreSettings(reloaded)
	if !restored.terminalBackspaceSelection {
		t.Fatal("restoring settings lost the enabled setting")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalInput)
	if restored.terminalBackspaceSelection {
		t.Fatal("restoring defaults left selection deletion enabled")
	}
}

func TestBackspaceSelectionDisabledKeepsNormalBackspace(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	terminal := session.term
	terminal.screen = term.New(40, 6, 100)
	terminal.screen.SetPromptToken("test")
	terminal.screen.Write([]byte("\x1b]133;A;motty=test\a$ \x1b]133;B;motty=test\aabcdef"))
	terminal.commandReporting = true
	terminal.inputGuard.active = true
	terminal.selection.selectRange(term.Point{Line: 1, Column: 3}, term.Point{Line: 1, Column: 6})
	shell.mu.Lock()
	shell.input = nil
	shell.mu.Unlock()
	state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyBackspace})
	if got := shell.typed(); got != "\x7f" {
		t.Fatalf("disabled setting sent %q, want one ordinary Backspace", got)
	}
}

func TestBackspaceSelectionSkipsIMEComposition(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.terminalBackspaceSelection = true
	session.term.screen = term.New(40, 6, 100)
	session.term.screen.SetPromptToken("test")
	session.term.screen.Write([]byte("\x1b]133;A;motty=test\a$ \x1b]133;B;motty=test\aabcdef"))
	session.term.commandReporting = true
	session.term.inputGuard.active = true
	session.term.selection.selectRange(term.Point{Line: 1, Column: 3}, term.Point{Line: 1, Column: 6})
	session.term.preedit.Composing = true
	if state.deleteInputSelection(session) {
		t.Fatal("selection deletion consumed an IME editing key")
	}
}

func TestBackspaceSelectionBroadcastUsesOrdinaryKey(t *testing.T) {
	state, world, _, shell1 := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	second := connect(t, state, world)
	second.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell2 := second.shell(t)
	shell2.say("\x1b[0m")
	state.Wake()
	state.terminalBackspaceSelection = true
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	session := &state.sessions[0]
	session.term.screen = term.New(40, 6, 100)
	session.term.screen.SetPromptToken("test")
	session.term.screen.Write([]byte("\x1b]133;A;motty=test\a$ \x1b]133;B;motty=test\aabcdef"))
	session.term.commandReporting = true
	session.term.inputGuard.active = true
	session.term.selection.selectRange(term.Point{Line: 1, Column: 3}, term.Point{Line: 1, Column: 6})
	before1, before2 := shell1.typed(), shell2.typed()
	state.terminalKey(session, gfx.KeyEvent{Key: gfx.KeyBackspace})
	for index, got := range []string{strings.TrimPrefix(shell1.typed(), before1), strings.TrimPrefix(shell2.typed(), before2)} {
		if got != "\x7f" {
			t.Fatalf("pane %d received %q, want ordinary Backspace", index, got)
		}
	}
}
