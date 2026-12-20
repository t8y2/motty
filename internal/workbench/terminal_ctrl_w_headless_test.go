//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// Ctrl+W reaches the focused terminal through the real window event path by
// default; the Keyboard shortcuts setting hands it to Close tab instead,
// through the close confirmation.
func TestCtrlWInFocusedTerminalThroughTheWindow(t *testing.T) {
	for _, closes := range []bool{false, true} {
		name := "default sends Ctrl+W to the shell"
		if closes {
			name = "setting closes the tab"
		}
		t.Run(name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.shortcuts.chords.Set(shortcutCloseTab, ctrlWChord)
			state.terminalCtrlWCloseTab = closes
			window, err := headless.Open(state.WindowConfig(app.Config{
				Title: "terminal Ctrl+W", Width: 1400, Height: 900,
				Paint: state.Paint, TextInput: state.TerminalInput,
				OnPointer: state.Pointer, OnKey: state.Key,
				OnShortcut: state.Shortcut, OnResize: state.Resize,
			}), nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer window.Close()
			if err := window.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)); err != nil {
				t.Fatal(err)
			}
			shell.input = nil
			if err := window.Keys("ctrl+w"); err != nil {
				t.Fatal(err)
			}
			if !closes {
				if got := string(shell.input); got != "\x17" {
					t.Fatalf("Ctrl+W sent %q to the shell, want the word-delete key", got)
				}
				if state.modal != modalNone || len(state.sessions) != 1 {
					t.Fatalf("Ctrl+W did not leave the terminal open: modal=%v sessions=%d", state.modal, len(state.sessions))
				}
				return
			}
			if len(shell.input) != 0 {
				t.Fatalf("the shell received %q", shell.input)
			}
			if state.modal != modalCloseTabs || len(state.sessions) != 1 {
				t.Fatalf("Ctrl+W did not ask to close the tab: modal=%v sessions=%d", state.modal, len(state.sessions))
			}
			state.Click(hitTabsCloseConfirm)
			if len(state.sessions) != 0 {
				t.Fatalf("confirming left %d sessions open", len(state.sessions))
			}
		})
	}
}
