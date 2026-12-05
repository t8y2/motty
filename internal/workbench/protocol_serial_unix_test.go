//go:build !windows

package workbench

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"motty/internal/serial"
)

// A serial device carries one console: opening the host again must return to
// the tab already on it, not dial a second reader that would split the device's
// output with the first and leave the tab in front blank.
func TestOpeningASerialHostAgainReturnsToItsTab(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer master.Close()
	defer slave.Close()

	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	host := addStreamHost(state, Host{Label: "Console", Address: slave.Name(), Protocol: protocolSerial, Line: serial.Default})
	first := state.openHostSession(host)
	if first == nil {
		t.Fatal("the first open made no session")
	}
	// A second press while the line is still opening returns to that tab too,
	// rather than racing it with a second reader.
	if whileDialing := state.openHostSession(host); whileDialing == nil || whileDialing.ID != first.ID {
		t.Fatalf("opening the host while it dials made session %v, want %d", whileDialing, first.ID)
	}
	waitUntil(t, state, "the shell", func() bool { return first.term != nil && first.term.shell != nil })

	// The same saved host and another entry for the same device both come back
	// to the tab that holds the line.
	other := addStreamHost(state, Host{Label: "Console again", Address: slave.Name(), Protocol: protocolSerial, Line: serial.Default})
	for _, again := range []Host{host, other} {
		opened := state.openHostSession(again)
		if opened == nil || opened.ID != first.ID {
			t.Fatalf("opening %q made session %v, want the tab on the device", again.Label, opened)
		}
	}
	if len(state.sessions) != 1 {
		t.Fatalf("sessions = %d, want the tab on the device alone", len(state.sessions))
	}
	if state.activeSessionID != first.ID {
		t.Fatalf("active session = %d, want %d", state.activeSessionID, first.ID)
	}

	master.Close()
	waitUntil(t, state, "the end", func() bool { return first.term.shell == nil && first.term.ended })
}

func TestSerialHostTalksToARealTTY(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer master.Close()
	defer slave.Close()

	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	addStreamHost(state, Host{Label: "Console", Address: slave.Name(), Protocol: protocolSerial, Line: serial.Default})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the shell", func() bool { return session.term != nil && session.term.shell != nil })

	master.Write([]byte("U-Boot 2024.01\r\nautoboot: "))
	waitUntil(t, state, "the boot banner", func() bool { return strings.Contains(screenText(state, 0), "autoboot:") })
	session.term.send([]byte("\r"))
	got := make([]byte, 1)
	master.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(master, got); err != nil || got[0] != '\r' {
		t.Fatalf("the device received %q, %v: bytes must pass untouched", got, err)
	}

	// Unplugging the adapter ends the tab with a reason.
	master.Close()
	waitUntil(t, state, "the end", func() bool { return session.term.shell == nil && session.term.ended })

	// The log names the port, the line it was opened at, and why the tab
	// ended: a stream reports no status of its own, so without this the story
	// would stop at "Connected" and say nothing about the end.
	log := string(appendConnectionLog(nil, session))
	for _, want := range []string{"Target: " + slave.Name(), "Line: 115200 8N1", "Connection error: "} {
		if !strings.Contains(log, want) {
			t.Fatalf("connection log does not contain %q:\n%s", want, log)
		}
	}
}
