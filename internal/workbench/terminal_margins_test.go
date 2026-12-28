package workbench

import (
	"testing"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

// A resize on alternate-screen entry makes programs such as Vim redraw
// without their opening message, before the user has pressed a key.
func TestTerminalKeepMarginsAcrossScreenSwitches(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bottom int
		gutter terminalGutter
	}{
		{"none", 0, gutterOff},
		{"bottom", 5, gutterOff},
		{"numbers", 0, gutterNumbers},
		{"both", 5, gutterNumbers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			session.host.System = sshconn.SystemLinux
			state.terminalBottomRows = tc.bottom
			state.setTerminalGutter(tc.gutter)
			state.Resize(gfx.Size{Width: 1100, Height: 720})
			main := state.layout()
			shell.say("\x1b[?1049h")
			state.Wake()
			full := state.layout()
			if full.bottomGap != 0 || (full.cols > main.cols) != (tc.gutter != gutterOff) || full.rows != main.rows+tc.bottom {
				t.Fatalf("default alternate screen did not use the whole pane: %+v -> %+v", main, full)
			}

			// A settings reload must also refit a program that is already open.
			saved := state.snapshot()
			saved.TerminalKeepMargins = true
			state.restoreSettings(saved)
			if got := state.layout(); got != main || shell.lastSize() != state.terminalSize(main.cols, main.rows) {
				t.Fatalf("alternate screen with margins = %+v, PTY = %+v, want %+v", got, shell.lastSize(), main)
			}
			for range 2 {
				before := shell.resizeCount()
				for _, seq := range []string{"\x1b[?1049l", "\x1b[?1049h"} {
					shell.say(seq)
					state.Wake()
					if got := state.layout(); got != main || shell.resizeCount() != before {
						t.Fatalf("switch %q changed grid or resized PTY: %+v -> %+v", seq, main, got)
					}
				}
			}
			before := shell.resizeCount()
			state.Resize(gfx.Size{Width: 900, Height: 650})
			cols, rows := session.term.screen.Size()
			if shell.resizeCount() != before+1 || shell.lastSize() != state.terminalSize(cols, rows) {
				t.Fatalf("window resize: PTY = %+v, grid = %dx%d", shell.lastSize(), cols, rows)
			}
			shell.say("\x1b[?1049l")
			state.Wake()
			if got := state.layout(); got.cols != cols || got.rows != rows || shell.resizeCount() != before+1 {
				t.Fatalf("leaving alternate screen after resize: %+v, want %dx%d", got, cols, rows)
			}
		})
	}
}

func TestTerminalKeepMarginsSettingPersistsAndResets(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	state.Click(hitSettingsKeepMargins)
	restored := newTestState(t, options)
	if !restored.terminalKeepMargins {
		t.Fatal("keep margins setting was not saved")
	}
	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if restored.terminalKeepMargins {
		t.Fatal("reset should restore full-screen expansion")
	}
}
