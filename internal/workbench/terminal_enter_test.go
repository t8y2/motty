package workbench

import (
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostEnterKeyChangesOnlyPlainEnter(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	session.host.EnterCRLF = true
	var recorded string
	session.term.completionInput = func(input []byte) { recorded += string(input) }
	// DECSET 9001 is ignored on systems without Windows console records.
	win32Press, win32Release := "\r\n", ""
	if runtime.GOOS == "windows" {
		win32Press, win32Release = "\x1b[13;28;13;1;0;1_", "\x1b[13;28;13;0;0;1_"
	}
	for _, tt := range []struct {
		name          string
		mode          string
		key           gfx.KeyEvent
		wire, logical string
	}{
		{"plain", "", gfx.KeyEvent{Key: gfx.KeyEnter}, "\r\n", "\r"},
		{"release", "", gfx.KeyEvent{Key: gfx.KeyEnter, Release: true}, "", ""},
		{"Shift+Enter", "", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift}, "\r", "\r"},
		{"kitty Shift+Enter", "\x1b[>1u", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift}, "\x1b[13;2u", "\x1b[13;2u"},
		{"modifyOtherKeys Shift+Enter", "\x1b[>4;2m", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift}, "\x1b[27;2;13~", "\x1b[27;2;13~"},
		{"modifyOtherKeys Ctrl+Enter", "\x1b[>4;1m", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl}, "\x1b[27;5;13~", "\x1b[27;5;13~"},
		{"modifyOtherKeys plain Enter", "\x1b[>4;2m", gfx.KeyEvent{Key: gfx.KeyEnter}, "\r\n", "\r"},
		{"Ctrl+Enter", "", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl}, "\r", "\r"},
		{"kitty Ctrl+Enter", "\x1b[>1u", gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl}, "\x1b[13;5u", "\x1b[13;5u"},
		{"Ctrl+M", "", gfx.KeyEvent{Text: "m", Modifiers: gfx.ModifierControl}, "\r", "\r"},
		{"kitty legacy Enter", "\x1b[>1u", gfx.KeyEvent{Key: gfx.KeyEnter}, "\r\n", "\r"},
		{"kitty encoded Enter", "\x1b[>8u", gfx.KeyEvent{Key: gfx.KeyEnter}, "\x1b[13u", "\x1b[13u"},
		{"kitty release report", "\x1b[>10u", gfx.KeyEvent{Key: gfx.KeyEnter, Release: true}, "\x1b[13;1:3u", ""},
		{"Win32 Enter", "\x1b[?9001h", gfx.KeyEvent{Key: gfx.KeyEnter, Win32: gfx.Win32Key{VirtualKey: 13, ScanCode: 28, Unicode: 13}}, win32Press, "\r"},
		{"Win32 release report", "\x1b[?9001h", gfx.KeyEvent{Key: gfx.KeyEnter, Release: true, Win32: gfx.Win32Key{VirtualKey: 13, ScanCode: 28, Unicode: 13}}, win32Release, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			shell.say("\x1b[=0u\x1b[>4m\x1b[?9001l" + tt.mode)
			state.Wake()
			before := len(shell.typed())
			recorded = ""
			key(state, 0, tt.key)
			if got := shell.typed()[before:]; got != tt.wire || recorded != tt.logical {
				t.Errorf("wire %q, logical %q; want %q, %q", got, recorded, tt.wire, tt.logical)
			}
		})
	}
}

func TestBroadcastEnterUsesEachHostsLineEnding(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	for _, name := range []string{"cr", "crlf"} {
		host := testWorkspaceHost(name, name+".example.com")
		host.EnterCRLF = name == "crlf"
		state.newHostSession(host)
		finishWorkspaceConnection(t, state, world.conns[len(world.conns)-1])
	}
	state.broadcastAll = true
	for i := range state.sessions {
		state.terminalKey(&state.sessions[i], gfx.KeyEvent{Key: gfx.KeyEnter})
	}
	for i, want := range []string{"\r\r", "\r\n\r\n"} {
		if got := world.conns[i].shell(t).typed(); got != want {
			t.Errorf("host %d received %q, want %q", i, got, want)
		}
	}

	// Only the second program requests all keys and releases. A physical
	// Enter in the first pane still reaches it in its own protocol.
	peer := world.conns[1].shell(t)
	peer.say("\x1b[>10u")
	state.Wake()
	before := len(peer.typed())
	var logical string
	state.sessions[1].term.completionInput = func(input []byte) { logical += string(input) }
	for _, released := range []bool{false, true} {
		state.terminalKey(&state.sessions[0], gfx.KeyEvent{Key: gfx.KeyEnter, Release: released})
	}
	if got, want := peer.typed()[before:], "\x1b[13;1:1u\x1b[13;1:3u"; got != want {
		t.Errorf("negotiated Enter press and release = %q, want %q", got, want)
	}
	if logical != "\x1b[13;1:1u" {
		t.Errorf("peer tracked %q as typing; only the key press is typing", logical)
	}
}
