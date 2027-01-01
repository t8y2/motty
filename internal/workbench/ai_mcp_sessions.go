package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

const (
	mcpTerminalDuplicate = "terminal_duplicate"
	mcpSessionReconnect  = "session_reconnect"
	mcpSessionClose      = "session_close"
)

func desktopSessionTools() []tools.Spec {
	const schema = `{"type":"object","properties":{"session_id":{"type":"string","minLength":1,"maxLength":64}},"required":["session_id"],"additionalProperties":false}`
	return []tools.Spec{
		{
			Name: mcpTerminalDuplicate, Kind: tools.Exec,
			Description: "Open a visible, independent PTY on the exact authorized desktop SSH connection identified by session (full ID from list_sessions). Never opens a new connection or runs saved login steps. Use terminal_read on the returned session_id before sending menu input.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"session":{"type":"string","minLength":1,"maxLength":64}},"required":["session"],"additionalProperties":false}`),
		},
		{
			Name: mcpSessionReconnect, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Reconnect a disconnected, authorized saved SSH session in its original desktop tab, without replaying tool calls. Pass session_id from list_sessions. A live or connecting session is left unchanged. Status ready means connected. Check terminal_ready in list_sessions before running a command. Reconnecting cannot clear a busy terminal. Host key or authentication prompts still require the desktop.",
		},
		{
			Name: mcpSessionClose, Kind: tools.Exec, Schema: json.RawMessage(schema),
			Description: "Close an unlocked desktop SSH session opened by terminal_open or terminal_duplicate in this same initialized MCP client session. Pass the returned session_id. Manually opened and other clients' sessions cannot be closed.",
		},
	}
}

type desktopSessionTarget struct {
	id   uint32
	host Host
	conn Connection
	name string
}

func (state *State) savedPlainSSHHost(id string) bool {
	if id == "" {
		return false
	}
	for _, host := range state.hosts {
		if host.CatalogID == id && host.isSSH() && !host.mosh() && !host.et() {
			return true
		}
	}
	return false
}

func (state *State) desktopSessionTarget(local, owner string, closing bool) (*Session, Host, error) {
	session, err := state.aiSession(local)
	if err != nil {
		return nil, Host{}, err
	}
	if session.containerCommand != "" || !session.host.isSSH() || session.host.mosh() || session.host.et() {
		return nil, Host{}, errors.New("this action requires an authorized desktop SSH terminal")
	}
	id := session.savedCatalogID()
	host, err := state.desktopMCPHost(id)
	if err != nil {
		if state.savedPlainSSHHost(id) {
			return nil, Host{}, errors.New("this saved SSH host is not authorized for MCP agents; enable \"Allow MCP agents to connect to this host\" in the host's settings in Motty")
		}
		return nil, Host{}, err
	}
	if closing {
		if owner == "" || session.mcpOwner != owner {
			return nil, Host{}, errors.New("only this MCP client session's own desktop terminals can be closed")
		}
		tab, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if !ok || state.deck.Locked(tab) {
			return nil, Host{}, errors.New("the terminal is not in an unlocked desktop tab")
		}
	}
	return session, host, nil
}

// Report the same prompt check used by beginExec without changing the
// connection's readiness or choosing another session on the caller's behalf.
func desktopTerminalReady(t *terminal) string {
	switch {
	case t.exec != nil:
		return gate.TerminalBusy
	case t.shellKind() != shellkind.Console && t.execUnsettled && !t.execPromptReady():
		return gate.TerminalBusy
	case !t.integrated || t.shellKind() == shellkind.Console:
		return gate.TerminalUnconfirmed
	case t.execPromptReady():
		return gate.TerminalReady
	default:
		return gate.TerminalBusy
	}
}

type desktopSessionStatus struct {
	SessionID     string `json:"session_id"`
	Status        string `json:"status"`
	TerminalReady string `json:"terminal_ready,omitempty"`
}

func (s desktopSessionStatus) result(handle string) gate.Result {
	if s.SessionID == "" {
		s.SessionID = handle
	}
	data, _ := json.Marshal(s)
	return gate.Result{Text: string(data), Structured: data}
}

func desktopReconnectStatus(session *Session) desktopSessionStatus {
	if aiSessionInfo(session).Ready {
		return desktopSessionStatus{Status: "ready", TerminalReady: desktopTerminalReady(session.term)}
	}
	switch session.phase {
	case sshconn.PhaseHostKeyPrompt, sshconn.PhaseKeyPassphrasePrompt, sshconn.PhasePasswordPrompt:
		return desktopSessionStatus{Status: "needs_attention"}
	}
	return desktopSessionStatus{Status: "connecting"}
}

func (hub *AIHub) runDesktopSessionTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	duplicate := name == mcpTerminalDuplicate
	field := "session_id"
	if duplicate {
		field = "session"
	}
	var fields map[string]json.RawMessage
	var handle string
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 1 ||
		json.Unmarshal(fields[field], &handle) != nil || handle == "" || len(handle) > 64 {
		return desktopHostFailure(errors.New("provide " + field + " from list_sessions"))
	}
	window, local, err := hub.resolve(ctx, handle)
	if err != nil || local == "" {
		return desktopHostFailure(errors.New("provide a complete desktop session_id"))
	}
	state := window.state
	owner := gate.OutputOwner(ctx)
	closing := name == mcpSessionClose
	resolve := func() (*Session, Host, error) {
		session, host, err := state.desktopSessionTarget(local, owner, closing)
		if err == nil && duplicate {
			if err := state.desktopLiveSSH(session, host); err != nil {
				return nil, Host{}, err
			}
			if reason := duplicateSSHRestriction(state, session); reason != "" {
				return nil, Host{}, errors.New(reason)
			}
		}
		return session, host, err
	}
	type planned struct {
		target   desktopSessionTarget
		language i18n.Language
		reply    desktopSessionStatus
	}
	plan, err := aiCall(state, ctx, func() (planned, error) {
		session, host, err := resolve()
		if err != nil {
			return planned{}, err
		}
		if name == mcpSessionReconnect && !state.canReconnect(session) {
			return planned{reply: desktopReconnectStatus(session)}, nil
		}
		return planned{language: state.language, target: desktopSessionTarget{session.ID, host, session.conn, session.Title}}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if plan.reply.Status != "" {
		return plan.reply.result(handle)
	}

	summary := "Reconnect this SSH terminal in its original tab"
	if duplicate {
		summary = "Open a new terminal on this authenticated SSH connection without running login steps"
	} else if closing {
		summary = "Close this MCP-opened SSH terminal and end its shell"
	}
	if plan.language == i18n.Russian {
		summary = "Переподключить этот терминал SSH в прежней вкладке"
		if duplicate {
			summary = "Открыть новый терминал через действующее подключение SSH без выполнения шагов входа"
		} else if closing {
			summary = "Закрыть терминал SSH, открытый через MCP, и завершить его оболочку"
		}
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: tools.Exec, Session: handle, SessionLabel: plan.target.name,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	var opened chan error
	var request *mcpDuplicateRequest
	if duplicate {
		opened = make(chan error, 1)
		request = &mcpDuplicateRequest{result: opened}
	}
	status, err := aiCall(state, ctx, func() (desktopSessionStatus, error) {
		session, host, err := resolve()
		if err != nil {
			return desktopSessionStatus{}, err
		}
		if session.ID != plan.target.id || session.conn != plan.target.conn || !reflect.DeepEqual(host, plan.target.host) {
			return desktopSessionStatus{}, errors.New("the terminal or saved host changed during this request; list sessions and try again")
		}
		if duplicate {
			return window.duplicateSSH(session, owner, request)
		}
		if closing {
			state.closeSession(session.ID)
			if _, exists := state.sessionByIDPointer(plan.target.id); exists {
				return desktopSessionStatus{}, errors.New("the terminal was not closed")
			}
			state.invalidateWindow()
			return desktopSessionStatus{Status: "closed"}, nil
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
	if duplicate && err == nil {
		// The workbench applies its shared shell timeout. Wait off the UI
		// thread for PTY and shell acceptance, even if the menu stays silent.
		select {
		case err = <-opened:
			if err == nil && callEnded(ctx) {
				err = context.Canceled
			}
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if duplicate && (err == nil || callEnded(ctx)) {
		accepted := err == nil
		state.aiPost(func(s *State) { request.settle(s, accepted) })
	}
	if err != nil {
		return desktopHostFailure(err)
	}
	return status.result(handle)
}

// The UI thread owns this request. Keep it on the tab until the caller
// accepts the result or cancels, even if the shell opens in the meantime.
type mcpDuplicateRequest struct {
	id     uint32
	result chan<- error
}

// Closing a tab or window can follow an already reported SSH result.
func (r *mcpDuplicateRequest) report(err error) {
	if r != nil && r.result != nil {
		r.result <- err
		r.result = nil
	}
}

func (r *mcpDuplicateRequest) settle(state *State, accepted bool) {
	session, ok := state.sessionByIDPointer(r.id)
	if !ok || session.mcpDuplicate != r {
		return
	}
	if !accepted {
		closeFailedDuplicate(state, session, false)
		return
	}
	session.mcpDuplicate = nil
	session.duplicateReturnWorkspace = 0
}

func (window *hubWindow) duplicateSSH(session *Session, owner string, request *mcpDuplicateRequest) (desktopSessionStatus, error) {
	state := window.state
	if state.desktopTerminalPending() {
		return desktopSessionStatus{}, errors.New("a desktop terminal action is already pending")
	}
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return desktopSessionStatus{}, errNoSession
	}
	copied := copySessionToTab(state, workspace, session, true, request)
	if copied == nil {
		return desktopSessionStatus{}, errors.New("could not share the source SSH connection")
	}
	request.id = copied.ID
	copied.mcpOwner = owner
	state.invalidateWindow()
	return desktopSessionStatus{SessionID: hubHandle(window.id, sessionHandle(copied.ID)), Status: "opened"}, nil
}
