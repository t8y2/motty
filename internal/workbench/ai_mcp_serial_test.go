package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/serial"
	"motty/internal/sshconn"
)

type serialMCPClient struct {
	*AIHub
	t     *testing.T
	state *State
	wake  <-chan struct{}
}

// Only the test goroutine runs window callbacks, including those posted by
// background log writers. The MCP request waits for its replies off-window.
func (client serialMCPClient) dispatch(ctx context.Context, name string, raw []byte) gate.Result {
	client.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, serialReopenWait)
	defer cancel()
	done := make(chan gate.Result, 1)
	go func() { done <- client.AIHub.dispatch(ctx, name, raw) }()
	for {
		select {
		case result := <-done:
			if ctx.Err() == nil {
				return result
			}
		case <-ctx.Done():
		case <-client.wake:
			client.state.drainAI()
			continue
		}
		client.t.Fatalf("dispatch %s: %v", name, ctx.Err())
	}
}

// serialMCPFixture opens a desktop serial console tab whose device is a
// scripted shell, and a hub through which MCP clients reach that desktop.
func serialMCPFixture(t *testing.T) (serialMCPClient, *State, *Session, *streamWorld) {
	t.Helper()
	_, options := newWorld(t)
	wake := make(chan struct{}, 1)
	options.Invalidate = func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	addStreamHost(state, Host{Label: "Console", Address: "/dev/ttyUSB0", Protocol: protocolSerial, Line: serial.Default})
	openHost(state)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no active serial session")
	}
	waitUntil(t, state, "the serial shell", func() bool { return session.term.shell != nil && session.phase == sshconn.PhaseConnected })
	hub := &AIHub{windows: []*hubWindow{{id: 1, state: state}}, mode: gate.ModeAllowAll, calls: t.Context()}
	return serialMCPClient{AIHub: hub, t: t, state: state, wake: wake}, state, session, streams
}

// serialStructured decodes the JSON body of a successful serial tool result.
func serialStructured(t *testing.T, result gate.Result) map[string]string {
	t.Helper()
	if result.IsError {
		t.Fatalf("serial tool failed: %s", result.Text)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(result.Text), &got); err != nil {
		t.Fatalf("serial tool result is not JSON: %q (%v)", result.Text, err)
	}
	return got
}

func TestDesktopSerialCloseAndReopen(t *testing.T) {
	hub, state, session, streams := serialMCPFixture(t)
	handle := hubHandle(1, sessionHandle(session.ID))
	args := fmt.Sprintf(`{"session_id":%q}`, handle)
	call := func(name string) gate.Result {
		t.Helper()
		return hub.dispatch(t.Context(), name, []byte(args))
	}

	if len(streams.shells) != 1 {
		t.Fatalf("fixture dialed %d shells, want 1", len(streams.shells))
	}
	first := streams.shells[0]
	oldConn := session.conn
	session.term.screen.Write([]byte("U-Boot> "))
	state.Wake()

	// Closing releases the device and the tab keeps its screen.
	got := serialStructured(t, call(mcpSerialClose))
	if got["status"] != "closed" || got["session_id"] != handle {
		t.Fatalf("serial_close result = %v", got)
	}
	first.mu.Lock()
	closed := first.closed
	first.mu.Unlock()
	if !closed {
		t.Fatal("serial_close did not close the device stream")
	}
	if session.term.shell != nil || !session.term.ended || !session.disconnected {
		t.Fatalf("after close: shell=%v ended=%v disconnected=%v", session.term.shell != nil, session.term.ended, session.disconnected)
	}
	if _, ok := state.sessionByIDPointer(session.ID); !ok {
		t.Fatal("serial_close closed the tab instead of keeping it")
	}
	if !strings.Contains(session.term.screen.Text(), "U-Boot>") {
		t.Fatalf("screen lost: %q", session.term.screen.Text())
	}
	// A closed port cannot be closed again, and its tab still reads.
	if res := call(mcpSerialClose); !res.IsError || !strings.Contains(res.Text, "not open") {
		t.Fatalf("second serial_close = %+v", res)
	}
	if res := hub.dispatch(t.Context(), tools.NameTerminalRead, []byte(fmt.Sprintf(`{"session":%q}`, handle))); res.IsError || !strings.Contains(res.Text, "U-Boot>") {
		t.Fatalf("terminal_read after close = %+v", res)
	}
	if res := hub.dispatch(t.Context(), tools.NameListSessions, []byte(`{}`)); res.IsError || !strings.Contains(res.Text, handle) || !strings.Contains(res.Text, "not connected") {
		t.Fatalf("list_sessions after close = %+v", res)
	}

	// A device another program holds is reported by serial_reopen itself, and
	// the user's reconnect policy must not keep retrying for it in the
	// background after the tool has reported that the port stayed closed.
	state.connectionReconnect = reconnectThree
	streams.err = errors.New("device busy")
	if res := call(mcpSerialReopen); !res.IsError || !strings.Contains(res.Text, "device busy") {
		t.Fatalf("serial_reopen with busy device = %+v", res)
	}
	if len(streams.shells) != 1 || session.term.shell != nil {
		t.Fatal("a failed reopen handed out a shell")
	}
	if session.reconnectPending || session.reconnectAttempt != 0 {
		t.Fatalf("failed serial_reopen armed a background retry: pending=%v attempt=%d", session.reconnectPending, session.reconnectAttempt)
	}

	// Once released, reopening in the same tab works and dials the saved
	// serial settings again.
	streams.err = nil
	got = serialStructured(t, call(mcpSerialReopen))
	if got["status"] != "ready" || got["session_id"] != handle {
		t.Fatalf("serial_reopen result = %v", got)
	}
	if len(streams.shells) != 2 || session.term.shell != streams.shells[1] {
		t.Fatalf("reopen dialed %d shells, term shell updated=%v", len(streams.shells), session.term.shell == streams.shells[1])
	}
	if session.conn == nil || session.conn == oldConn || session.disconnected || session.term.ended {
		t.Fatal("reopen did not install a fresh serial connection")
	}
	requests := streams.requests()
	if len(requests) != 3 {
		t.Fatalf("dial requests = %d, want 3 (open, busy reopen, successful reopen)", len(requests))
	}
	for index, request := range requests {
		if request.Host.Protocol != protocolSerial || request.Host.Address != "/dev/ttyUSB0" || request.Host.Line != serial.Default {
			t.Fatalf("dial %d asked for %+v", index, request.Host)
		}
	}
	if !strings.Contains(session.term.screen.Text(), "U-Boot>") {
		t.Fatalf("screen lost across reopen: %q", session.term.screen.Text())
	}

	// An already open console is left alone.
	got = serialStructured(t, call(mcpSerialReopen))
	if got["status"] != "ready" || len(streams.requests()) != 3 {
		t.Fatalf("reopen of open console = %v, dials = %d", got, len(streams.requests()))
	}

	// The reopened console is usable: its first output makes it ready.
	streams.shells[1].say("login: ")
	state.Wake()
	if res := hub.dispatch(t.Context(), tools.NameTerminalRead, []byte(fmt.Sprintf(`{"session":%q}`, handle))); res.IsError || !strings.Contains(res.Text, "login:") {
		t.Fatalf("terminal_read after reopen = %+v", res)
	}
	if res := hub.dispatch(t.Context(), tools.NameListSessions, []byte(`{}`)); res.IsError || !strings.Contains(res.Text, "ready") {
		t.Fatalf("list_sessions after reopen = %+v", res)
	}
}

func TestDesktopSerialToolsGuards(t *testing.T) {
	hub, _, session, streams := serialMCPFixture(t)
	handle := hubHandle(1, sessionHandle(session.ID))

	hub.mode = gate.ModeObserve
	if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))); !res.IsError || !res.Denied {
		t.Fatalf("observe mode serial_close = %+v", res)
	}
	hub.mode = gate.ModeAllowAll

	for _, raw := range []string{
		`{}`,
		`{"session_id":""}`,
		fmt.Sprintf(`{"session_id":%q,"extra":1}`, handle),
		fmt.Sprintf(`{"session":"%s"}`, handle),
		`{"session_id":"` + handle + `"}` + " trailing",
	} {
		if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(raw)); !res.IsError {
			t.Fatalf("serial_close accepted %s: %+v", raw, res)
		}
	}
	// A window-local handle is not the hub handle list_sessions returns.
	if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(fmt.Sprintf(`{"session_id":%q}`, sessionHandle(session.ID)))); !res.IsError {
		t.Fatalf("serial_close accepted a handle without its window: %+v", res)
	}

	// A busy console is not pulled out under its command or transfer.
	session.term.exec = &aiExec{}
	if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))); !res.IsError || !strings.Contains(res.Text, "command is running") {
		t.Fatalf("serial_close with running command = %+v", res)
	}
	session.term.exec = nil
	session.transfer.phase = transferRunning
	if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))); !res.IsError || !strings.Contains(res.Text, "file transfer") {
		t.Fatalf("serial_close during transfer = %+v", res)
	}
	session.transfer.phase = transferNone
	if !serialPortOpen(session) {
		t.Fatal("refused serial_close closed the port")
	}

	// Other protocols are not serial consoles.
	session.host.Protocol = protocolTelnet
	if res := hub.dispatch(t.Context(), mcpSerialClose, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))); !res.IsError || !strings.Contains(res.Text, "serial console") {
		t.Fatalf("serial_close on telnet = %+v", res)
	}
	if res := hub.dispatch(t.Context(), mcpSerialReopen, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))); !res.IsError || !strings.Contains(res.Text, "serial console") {
		t.Fatalf("serial_reopen on telnet = %+v", res)
	}
	session.host.Protocol = protocolSerial

	// Reopening a console that never stopped stays a no-op.
	dials := len(streams.requests())
	got := serialStructured(t, hub.dispatch(t.Context(), mcpSerialReopen, []byte(fmt.Sprintf(`{"session_id":%q}`, handle))))
	if got["status"] != "ready" || len(streams.requests()) != dials {
		t.Fatalf("serial_reopen on open console = %v, dials %d -> %d", got, dials, len(streams.requests()))
	}
}

func TestDesktopSerialCloseStopsPendingReconnect(t *testing.T) {
	hub, state, session, streams := serialMCPFixture(t)
	handle := hubHandle(1, sessionHandle(session.ID))
	args := []byte(fmt.Sprintf(`{"session_id":%q}`, handle))
	call := func(name string) gate.Result {
		t.Helper()
		return hub.dispatch(t.Context(), name, args)
	}
	if got := serialStructured(t, call(mcpSerialClose)); got["status"] != "closed" {
		t.Fatalf("serial_close result = %v", got)
	}
	// A device that dropped under the reconnect policy leaves a retry waiting.
	// serial_close has to stop it even though no port is open at that moment.
	state.connectionReconnect = reconnectThree
	if !state.queueReconnect(session) || !session.reconnectPending {
		t.Fatal("fixture could not queue a reconnect")
	}
	if got := serialStructured(t, call(mcpSerialClose)); got["status"] != "closed" {
		t.Fatalf("serial_close over a pending retry = %v", got)
	}
	if session.reconnectPending || session.reconnectAttempt != 0 {
		t.Fatalf("serial_close left a retry armed: pending=%v attempt=%d", session.reconnectPending, session.reconnectAttempt)
	}
	if len(streams.requests()) != 1 || !session.disconnected {
		t.Fatalf("serial_close over a pending retry dialled again: dials=%d disconnected=%v", len(streams.requests()), session.disconnected)
	}
}

func TestDesktopSerialActionNamesDialledTarget(t *testing.T) {
	_, _, session, _ := serialMCPFixture(t)
	// A saved host edit updates the tab's host settings, but the open
	// connection still holds the device it was actually dialled with.
	session.host.Address = "/dev/ttyUSB9"
	session.host.Line = serial.Settings{Baud: 9600, DataBits: 7, Parity: serial.ParityEven, StopBits: 2}
	closeSummary := serialActionSummary(i18n.English, mcpSerialClose, session.host, session.conn, false)
	if !strings.Contains(closeSummary, "/dev/ttyUSB0 (115200 8N1)") || strings.Contains(closeSummary, "/dev/ttyUSB9") {
		t.Fatalf("close summary names settings other than the open device: %q", closeSummary)
	}
	reopenSummary := serialActionSummary(i18n.English, mcpSerialReopen, session.host, session.conn, false)
	if !strings.Contains(reopenSummary, "/dev/ttyUSB9 (9600 7E2)") {
		t.Fatalf("reopen summary does not name the settings the new dial will use: %q", reopenSummary)
	}
	// Stopping a queued retry names the settings that retry would dial, not
	// the device of a previous failed attempt.
	retrySummary := serialActionSummary(i18n.English, mcpSerialClose, session.host, session.conn, true)
	if !strings.Contains(retrySummary, "/dev/ttyUSB9 (9600 7E2)") || strings.Contains(retrySummary, "/dev/ttyUSB0") {
		t.Fatalf("stop-reconnect summary names the stale dialled device: %q", retrySummary)
	}
}
