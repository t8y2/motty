//go:build windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestCtrlCCopyProtectionWin32Release(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalCtrlCMode = ctrlCAll
	shell.say("\x1b[?9001h")
	state.Wake()
	if !state.sessions[0].term.screen.Modes().Win32Input {
		t.Fatal("Win32 input mode not negotiated")
	}
	event := ctrlCEvent(terminalHit(state, 0))
	event.Win32 = gfx.Win32Key{VirtualKey: 'C', ScanCode: 0x2e, Unicode: 3, ControlState: 8, Repeat: 1}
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
	if got, want := string(shell.input), "\x1b[67;46;3;1;8;1_\x1b[67;46;3;0;8;1_"; got != want {
		t.Fatalf("second press/release sent %q, want %q", got, want)
	}
}
