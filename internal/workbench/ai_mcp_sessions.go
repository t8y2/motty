package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

const (
	mcpSessionReconnect = "session_reconnect"
	mcpSessionClose     = "session_close"
)

func desktopSessionTools() []tools.Spec {
	const schema = `{"type":"object","properties":{"session_id":{"type":"string","minLength":1,"maxLength":64}},"required":["session_id"],"additionalProperties":false}`
	return []tools.Spec{
		{
			Name: mcpSessionReconnect, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Reconnect an authorized saved SSH session in its original desktop tab, without replaying tool calls. Pass session_id from list_sessions. A live or connecting session is left unchanged. Poll list_sessions for readiness; host key or authentication prompts still require the desktop.",
		},
		{
			Name: mcpSessionClose, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Close an unlocked desktop SSH session opened by terminal_open in this same initialized MCP client session. Pass the session_id returned by terminal_open. Manually opened and other clients' sessions cannot be closed.",
		},
	}
}

type desktopSessionTarget struct {
	id   uint32
	host Host
	conn Connection
	name string
}

func (state *State) desktopSessionTarget(local, owner string, closing bool) (*Session, Host, error) {
	session, err := state.aiSession(local)
	if err != nil {
		return nil, Host{}, err
	}
	if session.containerCommand != "" || !session.host.isSSH() || session.host.mosh() || session.host.et() {
		return nil, Host{}, errors.New("this action requires an authorized desktop SSH terminal")
	}
	host, err := state.desktopMCPHost(session.savedCatalogID())
	if err != nil {
		return nil, Host{}, err
	}
	if closing {
		if owner == "" || session.mcpOwner != owner {
			return nil, Host{}, errors.New("only this MCP client session's own terminal_open sessions can be closed")
		}
		tab, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if !ok || state.deck.Locked(tab) {
			return nil, Host{}, errors.New("the terminal is not in an unlocked desktop tab")
		}
	}
	return session, host, nil
}

func desktopSessionResult(handle, status string) gate.Result {
	data, _ := json.Marshal(map[string]string{"session_id": handle, "status": status})
	return gate.Result{Text: string(data), Structured: data}
}

func desktopReconnectStatus(session *Session) string {
	if aiSessionInfo(session).Ready {
		return "ready"
	}
	switch session.phase {
	case sshconn.PhaseHostKeyPrompt, sshconn.PhaseKeyPassphrasePrompt, sshconn.PhasePasswordPrompt:
		return "needs_attention"
	}
	return "connecting"
}

func (hub *AIHub) runDesktopSessionTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	var fields map[string]json.RawMessage
	var handle string
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 1 ||
		json.Unmarshal(fields["session_id"], &handle) != nil || handle == "" || len(handle) > 64 {
		return desktopHostFailure(errors.New("provide a session_id from list_sessions or terminal_open"))
	}
	window, local, err := hub.resolve(ctx, handle)
	if err != nil || local == "" {
		return desktopHostFailure(errors.New("provide a complete desktop session_id"))
	}
	state := window.state
	owner := gate.OutputOwner(ctx)
	closing := name == mcpSessionClose
	type planned struct {
		target desktopSessionTarget
		status string
	}
	plan, err := aiCall(state, ctx, func() (planned, error) {
		session, host, err := state.desktopSessionTarget(local, owner, closing)
		if err != nil {
			return planned{}, err
		}
		if !closing && !state.canReconnect(session) {
			return planned{status: desktopReconnectStatus(session)}, nil
		}
		return planned{target: desktopSessionTarget{session.ID, host, session.conn, session.Title}}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if plan.status != "" {
		return desktopSessionResult(handle, plan.status)
	}

	summary := "Reconnect this SSH terminal in its original tab"
	if closing {
		summary = "Close this MCP-opened SSH terminal and end its shell"
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.Exec, Session: handle, SessionLabel: plan.target.name,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	status, err := aiCall(state, ctx, func() (string, error) {
		session, host, err := state.desktopSessionTarget(local, owner, closing)
		if err != nil {
			return "", err
		}
		if session.ID != plan.target.id || session.conn != plan.target.conn || !reflect.DeepEqual(host, plan.target.host) {
			return "", errors.New("the terminal or saved host changed during this request; list sessions and try again")
		}
		if closing {
			state.closeSession(session.ID)
			if _, exists := state.sessionByIDPointer(plan.target.id); exists {
				return "", errors.New("the terminal was not closed")
			}
			state.invalidateWindow()
			return "closed", nil
		}
		if state.canReconnect(session) {
			// Use the current saved profile and the same desktop path as the
			// tab's reconnect action. The existing terminal screen survives.
			session.host = host
			state.reconnect(session)
			state.invalidateWindow()
		}
		return desktopReconnectStatus(session), nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopSessionResult(handle, status)
}
