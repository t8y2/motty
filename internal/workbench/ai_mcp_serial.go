package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

// Desktop HTTP MCP control of a serial console's port. serial_close lets an
// agent release a device another program needs (a flasher, a bootloader tool),
// and serial_reopen brings the same tab back without the user touching the
// window. Both only reach serial sessions already open in this desktop.
const (
	mcpSerialClose  = "serial_close"
	mcpSerialReopen = "serial_reopen"

	// Serial opening performs no handshake: a device that is present opens at
	// once, and one that is missing or held elsewhere fails at once. Waiting
	// briefly lets serial_reopen report those results instead of always making
	// the caller poll. A device that is still opening at the deadline stays
	// connecting, and the caller can check list_sessions.
	serialReopenWait = 5 * time.Second
	serialReopenPoll = 20 * time.Millisecond
)

var errNotSerialSession = errors.New("this action requires an open desktop serial console session")

func desktopSerialTools() []tools.Spec {
	const schema = `{"type":"object","properties":{"session_id":{"type":"string","minLength":1,"maxLength":64}},"required":["session_id"],"additionalProperties":false}`
	return []tools.Spec{
		{
			Name: mcpSerialClose, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Close the port held by an open desktop serial console session and release the device, leaving the tab and its retained screen in place. Pass session_id from list_sessions. The console becomes not connected; serial_reopen opens the port again. Refuses while a command or file transfer is using the console, and for sessions that are not serial consoles. Follows the HTTP MCP access level.",
		},
		{
			Name: mcpSerialReopen, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Open the port again for a closed desktop serial console session in its original tab, using that tab's current serial settings (saved host edits included). Pass session_id from list_sessions. Returns status ready once the port is open, connecting if it is still opening, or an error when the device is missing or cannot be opened. An already open session is left unchanged. Follows the HTTP MCP access level.",
		},
	}
}

func decodeDesktopSerialArgs(raw []byte) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		return "", errors.New("provide session_id from list_sessions")
	}
	value, ok := fields["session_id"]
	if !ok {
		return "", errors.New("provide session_id from list_sessions")
	}
	var handle string
	if json.Unmarshal(value, &handle) != nil || handle == "" || len(handle) > 64 {
		return "", errors.New("provide session_id from list_sessions")
	}
	return handle, nil
}

func (state *State) desktopSerialTarget(local string) (*Session, error) {
	session, err := state.aiSession(local)
	if err != nil {
		return nil, err
	}
	if session.host.Protocol != protocolSerial {
		return nil, errNotSerialSession
	}
	return session, nil
}

// serialPortOpen reports whether the session holds an open serial device. It
// does not require the terminal to have received output: a silent device is
// still open and still holds the port.
func serialPortOpen(session *Session) bool {
	return session != nil && session.term != nil && session.conn != nil &&
		session.phase == sshconn.PhaseConnected && session.term.shell != nil && !session.term.ended
}

// serialClosePlan says how serial_close can make the port stay closed. An open
// port is disconnected; a closed port with a reconnect waiting in the
// background only needs that retry stopped. A running command or transfer owns
// the port until it finishes; closing under it would leave the caller of that
// work with a half-done operation and no result.
func serialClosePlan(state *State, session *Session) (cancelRetry bool, err error) {
	if !state.canDisconnect(session) {
		if session.term != nil && session.reconnectPending {
			return true, nil
		}
		return false, errors.New("the serial port is not open")
	}
	t := session.term
	if t.exec != nil {
		return false, errors.New("a command is running in this serial terminal; wait for it to finish before closing the port")
	}
	if session.transferBusy() {
		return false, errors.New("a file transfer is using this serial terminal; finish or cancel it before closing the port")
	}
	return false, nil
}

// serialHostName names the target the tab's host settings would dial now.
func serialHostName(host Host) string {
	name := host.Address
	if settings := lineText(host.Line); settings != "" {
		name += " (" + settings + ")"
	}
	return name
}

// serialTargetName names the serial target a connection actually dialled.
func serialTargetName(host Host, conn Connection) string {
	if stream, ok := conn.(*streamConn); ok {
		if device, line, ok := stream.serialTarget(); ok {
			name := device
			if settings := lineText(line); settings != "" {
				name += " (" + settings + ")"
			}
			return name
		}
	}
	return serialHostName(host)
}

// serialActionSummary names what the approved action touches. Closing an open
// port shows the device the connection dialled, which a saved host edit does
// not change. Reopening and stopping a queued retry show the tab's current
// settings, because that is what the next dial will use.
func serialActionSummary(lang i18n.Language, name string, host Host, conn Connection, cancelRetry bool) string {
	if lang == i18n.Russian {
		switch {
		case cancelRetry:
			return "Прекратить попытки подключения к порту " + serialHostName(host) + ". Устройство останется свободным."
		case name == mcpSerialReopen:
			return "Снова открыть порт " + serialHostName(host) + " в прежней вкладке с текущими настройками"
		default:
			return "Закрыть порт " + serialTargetName(host, conn) + " и освободить устройство. Вкладка останется открытой."
		}
	}
	if cancelRetry {
		return "Stop reconnecting serial port " + serialHostName(host) + "; leave the device released"
	}
	if name == mcpSerialReopen {
		return "Reopen serial port " + serialHostName(host) + " in its original tab using its current settings"
	}
	return "Close serial port " + serialTargetName(host, conn) + " and release the device; the tab stays open"
}

// serialReopenResult reads the outcome of an MCP reopen attempt from the
// session. A failed attempt stops any automatic retry the user's reconnect
// policy queued: the caller was told the port stayed closed, so the app must
// not take the device again in the background once another program releases it.
func serialReopenResult(state *State, session *Session) (desktopSessionStatus, error) {
	if serialPortOpen(session) {
		return desktopSessionStatus{Status: "ready"}, nil
	}
	switch session.phase {
	case sshconn.PhaseFailed, sshconn.PhaseClosed:
		state.cancelReconnect(session)
		detail := session.err
		if detail == nil {
			detail = errors.New("the connection ended")
		}
		return desktopSessionStatus{}, fmt.Errorf("the serial port did not open: %w", detail)
	}
	return desktopSessionStatus{Status: "connecting"}, nil
}

// waitDesktopSerialReopen collects the dial started by serial_reopen. The
// window thread stays free between checks, and a newer connection status is
// applied here so the result does not depend on another wake-up or paint.
func waitDesktopSerialReopen(ctx context.Context, state *State, id uint32) (desktopSessionStatus, error) {
	deadline := time.NewTimer(serialReopenWait)
	defer deadline.Stop()
	for {
		status, err := aiCall(state, ctx, func() (desktopSessionStatus, error) {
			session, ok := state.sessionByIDPointer(id)
			if !ok {
				return desktopSessionStatus{}, errNoSession
			}
			if session.host.Protocol != protocolSerial {
				return desktopSessionStatus{}, errNotSerialSession
			}
			if session.conn != nil {
				if got := session.conn.Status(); got.Version != session.version {
					state.apply(session, got)
				}
			}
			return serialReopenResult(state, session)
		})
		if err != nil {
			return desktopSessionStatus{}, err
		}
		if status.Status != "connecting" {
			return status, nil
		}
		poll := time.NewTimer(serialReopenPoll)
		select {
		case <-ctx.Done():
			poll.Stop()
			return desktopSessionStatus{}, ctx.Err()
		case <-deadline.C:
			poll.Stop()
			return status, nil
		case <-poll.C:
		}
	}
}

// runDesktopSerialTool runs only on the desktop HTTP hub. Like the other
// desktop session tools it resolves the handle to one window, takes the
// approval from that window, and rechecks the target after approval.
func (hub *AIHub) runDesktopSerialTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	handle, err := decodeDesktopSerialArgs(raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	window, local, err := hub.resolve(ctx, handle)
	if err != nil || local == "" {
		return desktopHostFailure(errors.New("provide a complete desktop session_id from list_sessions"))
	}
	state := window.state

	// plan pins the exact connection and terminal the approval is about. A
	// different transport, tab, or saved serial settings means the target
	// changed while the user was reading the question; the call then stops.
	type serialPlan struct {
		id          uint32
		title       string
		language    i18n.Language
		host        Host
		conn        Connection
		term        *terminal
		cancelRetry bool
		reply       desktopSessionStatus
	}
	plan, err := aiCall(state, ctx, func() (serialPlan, error) {
		session, err := state.desktopSerialTarget(local)
		if err != nil {
			return serialPlan{}, err
		}
		p := serialPlan{language: state.language, id: session.ID, title: session.Title, host: session.host, conn: session.conn, term: session.term}
		if name == mcpSerialClose {
			cancelRetry, err := serialClosePlan(state, session)
			if err != nil {
				return serialPlan{}, err
			}
			p.cancelRetry = cancelRetry
			return p, nil
		}
		switch {
		case serialPortOpen(session):
			p.reply = desktopSessionStatus{Status: "ready"}
		case state.canReconnect(session):
			// Reopened below, after the approval.
		case session.phase == sshconn.PhaseConnecting:
			p.reply = desktopSessionStatus{Status: "connecting"}
		default:
			return serialPlan{}, errors.New("the serial session cannot be reopened in its current state")
		}
		return p, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if plan.reply.Status != "" {
		return plan.reply.result(handle)
	}

	summary := serialActionSummary(plan.language, name, plan.host, plan.conn, plan.cancelRetry)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.Exec, Session: handle, SessionLabel: plan.title,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}

	status, err := aiCall(state, ctx, func() (desktopSessionStatus, error) {
		session, err := state.desktopSerialTarget(local)
		if err != nil {
			return desktopSessionStatus{}, err
		}
		if session.ID != plan.id || session.conn != plan.conn || session.term != plan.term || !reflect.DeepEqual(session.host, plan.host) {
			return desktopSessionStatus{}, errors.New("the serial session changed during this request; list sessions and try again")
		}
		if name == mcpSerialClose {
			if plan.cancelRetry {
				// The port is already closed; stop the queued reconnect so it
				// cannot take the device back while it is released.
				state.cancelReconnect(session)
				state.invalidateWindow()
				if session.reconnectPending || serialPortOpen(session) {
					return desktopSessionStatus{}, errors.New("the serial reconnect was not stopped")
				}
				return desktopSessionStatus{Status: "closed"}, nil
			}
			if cancelRetry, err := serialClosePlan(state, session); err != nil {
				return desktopSessionStatus{}, err
			} else if cancelRetry {
				return desktopSessionStatus{}, errors.New("the serial session changed during this request; list sessions and try again")
			}
			// The same path the tab menu uses: close the transport and hand the
			// device back, while the terminal keeps the screen it showed.
			state.disconnect(session)
			state.invalidateWindow()
			if serialPortOpen(session) || session.term.shell != nil || !session.disconnected {
				return desktopSessionStatus{}, errors.New("the serial port was not closed")
			}
			return desktopSessionStatus{Status: "closed"}, nil
		}
		if serialPortOpen(session) {
			return desktopSessionStatus{Status: "ready"}, nil
		}
		if session.phase == sshconn.PhaseConnecting {
			return desktopSessionStatus{Status: "connecting"}, nil
		}
		if !state.canReconnect(session) {
			return desktopSessionStatus{}, errors.New("the serial session cannot be reopened in its current state")
		}
		// The tab's own reconnect path: dial session.host again in place and
		// keep the existing terminal screen.
		state.reconnect(session)
		state.invalidateWindow()
		return desktopSessionStatus{Status: "connecting"}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if name == mcpSerialClose || status.Status == "ready" {
		return status.result(handle)
	}
	final, err := waitDesktopSerialReopen(ctx, state, plan.id)
	if err != nil {
		return desktopHostFailure(err)
	}
	return final.result(handle)
}
