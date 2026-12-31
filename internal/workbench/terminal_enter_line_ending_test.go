package workbench

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/telnet"
	"motty/internal/term"
)

// telnetConsole opens a Telnet host with a real telnet.Session on one end of a
// pipe and returns the server side, so a test sees the exact NVT bytes the
// device receives.
func telnetConsole(t *testing.T, enterCRLF bool) (*State, *Session, net.Conn) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { server.Close() })
	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.openStream = func(ctx context.Context, request streamRequest) (Shell, error) {
		return telnet.Start(client, telnet.Config{Cols: 80, Rows: 24, Notify: request.Notify}), nil
	}
	addStreamHost(state, Host{
		Label: "Switch", Address: "switch.example.com", Port: defaultTelnetPort,
		Protocol: protocolTelnet, EnterCRLF: enterCRLF,
	})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil
	})
	return state, session, server
}

func readWire(t *testing.T, server net.Conn, n int) string {
	t.Helper()
	data := make([]byte, n)
	server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(server, data); err != nil {
		t.Fatalf("reading %d wire bytes: %v", n, err)
	}
	return string(data)
}

// The device behind a Telnet host that chose CRLF for Enter needs every line
// break, pasted ones included, to be CR LF; a bare CR becomes CR NUL in NVT
// and the device answers the NUL with question marks (#3508).
func TestTelnetPasteUsesTheHostsEnterLineEnding(t *testing.T) {
	for _, tt := range []struct {
		name      string
		enterCRLF bool
		want      string
	}{
		{"CRLF host", true, "show version\r\nshow running\r\n"},
		{"CR host keeps NVT CR NUL", false, "show version\r\x00show running\r\x00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state, session, server := telnetConsole(t, tt.enterCRLF)
			state.pasteConfirmOff = true
			state.pasteTerminalText(session, "show version\nshow running\n")
			if got := readWire(t, server, len(tt.want)); got != tt.want {
				t.Fatalf("pasted wire bytes = %q, want %q", got, tt.want)
			}
		})
	}
}

// Every line break the terminal synthesises uses the host's Enter bytes: paste,
// the line-by-line paste queue, the assistant and a plain Enter. A modified
// Enter chord keeps its legacy bytes, as it did before the CRLF option.
func TestConsoleTextInputUsesTheHostsEnterLineEnding(t *testing.T) {
	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	state.pasteConfirmOff = true
	addStreamHost(state, Host{
		Label: "Console", Address: "switch.example.com", Port: defaultTelnetPort,
		Protocol: protocolTelnet, EnterCRLF: true,
	})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the console shell", func() bool {
		return session.term != nil && session.term.shell != nil
	})
	shell := streams.shells[0]
	take := func() string {
		t.Helper()
		got := shell.typed()
		shell.mu.Lock()
		shell.input = nil
		shell.mu.Unlock()
		return got
	}

	state.pasteTerminalText(session, "one\ntwo")
	if got, want := take(), "one\r\ntwo"; got != want {
		t.Errorf("paste sent %q, want %q", got, want)
	}

	// Line-by-line paste submits each line with its own Enter.
	state.startPasteQueue(session, []string{"first", "second"}, pasteOptions{submitLast: true})
	state.advancePasteQueue(session, state.now()+time.Hour)
	state.advancePasteQueue(session, state.now()+2*time.Hour)
	if got, want := take(), "first\r\nsecond\r\n"; got != want {
		t.Errorf("line-by-line paste sent %q, want %q", got, want)
	}

	session.term.sendAssistant([]byte("login\r"))
	if got, want := take(), "login\r\n"; got != want {
		t.Errorf("assistant command sent %q, want %q", got, want)
	}

	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got, want := take(), "\r\n"; got != want {
		t.Errorf("plain Enter sent %q, want %q", got, want)
	}
	key(state, 0, gfx.KeyEvent{Text: "m", Modifiers: gfx.ModifierControl})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift})
	if got, want := take(), "\r\r"; got != want {
		t.Errorf("Ctrl+M and Shift+Enter sent %q, want %q", got, want)
	}
}

// A multi-line clipboard paste goes through the review dialog, and sending it
// whole still reaches the device with the host's Enter bytes.
func TestTelnetReviewedPasteUsesTheHostsEnterLineEnding(t *testing.T) {
	state, session, server := telnetConsole(t, true)
	state.pasteTerminalText(session, "one\ntwo\n")
	if state.modal != modalPasteReview {
		t.Fatalf("modal = %v, want the paste review", state.modal)
	}
	state.Click(hitPasteReviewWhole)
	const want = "one\r\ntwo\r\n"
	if got := readWire(t, server, len(want)); got != want {
		t.Fatalf("reviewed paste wire bytes = %q, want %q", got, want)
	}
}

// Each pane applies its host's Enter and deletion key settings when input is
// broadcast. Ctrl+M keeps its own encoding on every host.
func TestBroadcastInputUsesEachHostsKeySettings(t *testing.T) {
	_, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	hostCR := addStreamHost(state, Host{
		Label: "CR", Address: "cr.example.com", Port: defaultTelnetPort, Protocol: protocolTelnet,
	})
	hostCRLF := addStreamHost(state, Host{
		Label: "CRLF", Address: "crlf.example.com", Port: defaultTelnetPort, Protocol: protocolTelnet, EnterCRLF: true,
		DeleteKeys: term.DeleteKeys{Backspace: term.DeleteSequenceVT220, Delete: term.DeleteSequenceCtrlH},
	})
	state.openHostSession(hostCR)
	state.openHostSession(hostCRLF)
	waitUntil(t, state, "both console shells", func() bool {
		if len(state.sessions) < 2 || len(streams.shells) != 2 {
			return false
		}
		for index := range state.sessions[:2] {
			if state.sessions[index].term == nil || state.sessions[index].term.shell == nil {
				return false
			}
		}
		return true
	})
	for _, shell := range streams.shells {
		shell.say("ready\r\n")
	}
	waitUntil(t, state, "both console sessions connected", func() bool {
		for index := range state.sessions[:2] {
			if workspaceSessionState(&state.sessions[index]) != workspacePaneConnected {
				return false
			}
		}
		return true
	})
	crShell, crlfShell := streams.shells[0], streams.shells[1]
	take := func(shell *fakeShell) string {
		t.Helper()
		got := shell.typed()
		shell.mu.Lock()
		shell.input = nil
		shell.mu.Unlock()
		return got
	}
	state.broadcastAll = true
	source := &state.sessions[0]
	if source.HostID != hostCR.ID {
		t.Fatalf("first session is host %d, want the CR host %d", source.HostID, hostCR.ID)
	}

	state.terminalKey(source, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got, want := take(crShell), "\r"; got != want {
		t.Errorf("CR host Enter = %q, want %q", got, want)
	}
	if got, want := take(crlfShell), "\r\n"; got != want {
		t.Errorf("CRLF host Enter = %q, want %q", got, want)
	}

	state.typed(source, []byte("a\rb"))
	if got, want := take(crShell), "a\rb"; got != want {
		t.Errorf("CR host paste = %q, want %q", got, want)
	}
	if got, want := take(crlfShell), "a\r\nb"; got != want {
		t.Errorf("CRLF host paste = %q, want %q", got, want)
	}

	state.terminalKey(source, gfx.KeyEvent{Text: "m", Modifiers: gfx.ModifierControl})
	if got, want := take(crShell), "\r"; got != want {
		t.Errorf("CR host Ctrl+M = %q, want %q", got, want)
	}
	if got, want := take(crlfShell), "\r"; got != want {
		t.Errorf("CRLF host Ctrl+M = %q, want %q", got, want)
	}
	// Broadcast physical keys so each terminal applies its own host mappings.
	state.terminalKey(source, gfx.KeyEvent{Key: gfx.KeyBackspace})
	state.terminalKey(source, gfx.KeyEvent{Key: gfx.KeyDelete})
	if got, want := take(crShell), "\x7f\x1b[3~"; got != want {
		t.Errorf("default host Backspace/Delete = %q, want %q", got, want)
	}
	if got, want := take(crlfShell), "\x1b[3~\b"; got != want {
		t.Errorf("custom host Backspace/Delete = %q, want %q", got, want)
	}

}
