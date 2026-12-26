package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
)

// Desktop-only tools for the local proxy feature ("Use local proxy"). The
// tunnel borrows the connection of an authorized desktop SSH session, so it is
// offered by the HTTP server that has those sessions, not by the window-free
// server.
const (
	mcpLocalProxyStatus = "local_proxy_status"
	mcpLocalProxyStart  = "local_proxy_start"
	mcpLocalProxyStop   = "local_proxy_stop"
	mcpLocalProxyTest   = "local_proxy_test"
)

const (
	localProxyMCPStartWait    = 20 * time.Second
	localProxyMCPTestWait     = localProxyTestTime + time.Second
	localProxyMCPPollInterval = 20 * time.Millisecond
)

func isDesktopLocalProxyTool(name string) bool {
	switch name {
	case mcpLocalProxyStatus, mcpLocalProxyStart, mcpLocalProxyStop, mcpLocalProxyTest:
		return true
	}
	return false
}

func desktopLocalProxyTools() []tools.Spec {
	const sessionDescription = "Session id from list_sessions. Defaults to the active session."
	statusSchema := json.RawMessage(`{"type":"object","properties":{` +
		`"session":{"type":"string","maxLength":256,"description":"` + sessionDescription + `"}` +
		`},"additionalProperties":false}`)
	startSchema := json.RawMessage(`{"type":"object","properties":{` +
		`"session":{"type":"string","maxLength":256,"description":"` + sessionDescription + `"},` +
		`"port":{"type":"integer","minimum":1,"maximum":65535,"description":"Local HTTP proxy port on 127.0.0.1. Defaults to the configured or system proxy port."}` +
		`},"additionalProperties":false}`)
	return []tools.Spec{
		{
			Name: mcpLocalProxyStatus, Kind: tools.Read, Schema: statusSchema,
			Description: "Report the local proxy tunnel of an authorized desktop SSH session: status, local and remote ports, setup and restore commands, error and connection test result. Pass session from list_sessions, or omit it for the active session.",
		},
		{
			Name: mcpLocalProxyStart, Kind: tools.HostWrite, Schema: startSchema,
			Description: "Start the local proxy tunnel for an authorized desktop SSH session, exposing the local HTTP proxy on 127.0.0.1 to the SSH server's loopback. Waits briefly for the result and returns the remote port and setup command. Follows the HTTP MCP access level.",
		},
		{
			Name: mcpLocalProxyStop, Kind: tools.HostWrite, Schema: statusSchema,
			Description: "Stop the local proxy tunnel of an authorized desktop SSH session and return the restore command. Follows the HTTP MCP access level.",
		},
		{
			Name: mcpLocalProxyTest, Kind: tools.Read, Schema: statusSchema,
			Description: "Run the local proxy connection test through the tunnel of a connected authorized desktop SSH session and return its result. The tunnel must be connected first.",
		},
	}
}

type localProxyToolArgs struct {
	Session string
	Port    *uint16
}

func decodeLocalProxyToolArgs(name string, raw []byte) (localProxyToolArgs, error) {
	var args localProxyToolArgs
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return args, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return args, errors.New("invalid arguments: expected a JSON object")
	}
	for field, value := range fields {
		switch field {
		case "session":
			if string(value) == "null" || json.Unmarshal(value, &args.Session) != nil {
				return args, errors.New("session must be a string")
			}
			if len(args.Session) > tools.MaxSessionLen {
				return args, fmt.Errorf("session is longer than %d bytes", tools.MaxSessionLen)
			}
			if strings.ContainsFunc(args.Session, unicode.IsControl) {
				return args, errors.New("session contains a control character")
			}
		case "port":
			if name != mcpLocalProxyStart {
				return args, errors.New("unexpected argument for this local proxy tool: port")
			}
			var port int
			if string(value) == "null" || json.Unmarshal(value, &port) != nil {
				return args, errors.New("port must be an integer")
			}
			if port < 1 || port > 65535 {
				return args, errors.New("port must be between 1 and 65535")
			}
			value := uint16(port)
			args.Port = &value
		default:
			return args, errors.New("unexpected argument for this local proxy tool: " + field)
		}
	}
	return args, nil
}

type localProxyMCPPlan struct {
	handle         string
	language       i18n.Language
	sessionTitle   string
	sessionAddress string
	host           Host
	target         localProxyTarget
	connected      bool
	snapshot       localProxySnapshot
	port           uint16
	joinedExisting bool
}

// localProxyMCPPlan describes a session's local proxy state on the window
// thread. A session that is authorized but not connected has a disconnected
// snapshot and connected=false.
func (state *State) localProxyMCPPlan(local string, windowID int) (localProxyMCPPlan, error) {
	session, host, err := state.desktopSessionTarget(local, "", false)
	if err != nil {
		return localProxyMCPPlan{}, err
	}
	plan := localProxyMCPPlan{
		handle:       hubHandle(windowID, sessionHandle(session.ID)),
		language:     state.language,
		sessionTitle: session.Title, sessionAddress: state.sessionAddress(session.host),
		host: host, snapshot: localProxySnapshot{Phase: localProxyDisconnected},
	}
	target, ok := state.localProxyTarget(session)
	if !ok {
		return plan, nil
	}
	plan.connected = true
	plan.target = target
	plan.snapshot = state.localProxyManager().Snapshot(target)
	return plan, nil
}

// localProxyMCPPort chooses the local HTTP proxy port to start with, refusing
// a different port while a tunnel is already connecting or connected.
func (state *State) localProxyMCPPort(snapshot localProxySnapshot, requested *uint16) (uint16, error) {
	active := snapshot.Phase == localProxyConnecting || snapshot.Phase == localProxyConnected
	if requested != nil {
		if active && snapshot.LocalPort != *requested {
			return 0, errors.New("the local proxy tunnel is active on another port; stop it before changing its port")
		}
		return *requested, nil
	}
	if snapshot.LocalPort != 0 {
		return snapshot.LocalPort, nil
	}
	port := state.localProxyPort
	if !state.localProxyPortSet {
		port = localProxySystemPort(state.lookupSystemProxy)
	}
	return port, nil
}

func localProxyMCPPhase(phase localProxyPhase) string {
	switch phase {
	case localProxyConnecting:
		return "connecting"
	case localProxyConnected:
		return "connected"
	case localProxyFailed:
		return "failed"
	default:
		return "disconnected"
	}
}

func localProxyMCPTestPhase(phase localProxyTestPhase) string {
	switch phase {
	case localProxyTestRunning:
		return "running"
	case localProxyTestSucceeded:
		return "succeeded"
	case localProxyTestFailed:
		return "failed"
	default:
		return "idle"
	}
}

type localProxyMCPView struct {
	SessionID      string `json:"session_id"`
	Status         string `json:"status"`
	LocalPort      uint16 `json:"local_port,omitempty"`
	RemotePort     uint16 `json:"remote_port,omitempty"`
	ServerProxyURL string `json:"server_proxy_url,omitempty"`
	SetupCommand   string `json:"setup_command,omitempty"`
	RestoreCommand string `json:"restore_command,omitempty"`
	Error          string `json:"error,omitempty"`
	TestStatus     string `json:"test_status"`
	TestError      string `json:"test_error,omitempty"`
}

func localProxyMCPViewOf(handle string, snapshot localProxySnapshot) localProxyMCPView {
	view := localProxyMCPView{
		SessionID: handle, Status: localProxyMCPPhase(snapshot.Phase),
		LocalPort: snapshot.LocalPort, RemotePort: snapshot.RemotePort,
		RestoreCommand: localProxyDisableCommand(),
		TestStatus:     localProxyMCPTestPhase(snapshot.TestPhase),
	}
	if snapshot.Err != nil {
		view.Error = snapshot.Err.Error()
	}
	if snapshot.TestErr != nil {
		view.TestError = snapshot.TestErr.Error()
	}
	if snapshot.Phase == localProxyConnected && snapshot.RemotePort != 0 {
		view.ServerProxyURL = fmt.Sprintf("http://127.0.0.1:%d", snapshot.RemotePort)
		view.SetupCommand = localProxyEnableCommand(snapshot.RemotePort)
	}
	return view
}

func waitLocalProxySnapshot(ctx context.Context, manager *localProxyManager, target localProxyTarget, done func(localProxySnapshot) bool, limit time.Duration) (localProxySnapshot, error) {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	snapshot := manager.Snapshot(target)
	if done(snapshot) {
		return snapshot, nil
	}
	ticker := time.NewTicker(localProxyMCPPollInterval) //appaudit:allow bounded wait for a local proxy start or test; stops when it settles or the request ends
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return manager.Snapshot(target), ctx.Err()
		case <-deadline.C:
			return manager.Snapshot(target), nil
		case <-ticker.C:
			snapshot = manager.Snapshot(target)
			if done(snapshot) {
				return snapshot, nil
			}
		}
	}
}

func (hub *AIHub) runDesktopLocalProxyTool(ctx context.Context, name string, raw []byte) gate.Result {
	a, err := decodeLocalProxyToolArgs(name, raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	window, local, err := hub.resolve(ctx, a.Session)
	if err != nil {
		return desktopHostFailure(err)
	}
	if a.Session != "" && local == "" {
		return desktopHostFailure(errors.New("provide a complete session id from list_sessions"))
	}
	state := window.state
	switch name {
	case mcpLocalProxyStatus:
		plan, err := aiCall(state, ctx, func() (localProxyMCPPlan, error) {
			return state.localProxyMCPPlan(local, window.id)
		})
		if err != nil {
			return desktopHostFailure(err)
		}
		return desktopForwardResult(localProxyMCPViewOf(plan.handle, plan.snapshot))
	case mcpLocalProxyStart:
		return hub.runDesktopLocalProxyStart(ctx, state, window, local, a)
	case mcpLocalProxyStop:
		return hub.runDesktopLocalProxyStop(ctx, state, window, local, a)
	case mcpLocalProxyTest:
		return hub.runDesktopLocalProxyTest(ctx, state, window, local)
	}
	return desktopHostFailure(errors.New("unknown local proxy tool " + name))
}

func (hub *AIHub) runDesktopLocalProxyStart(ctx context.Context, state *State, window *hubWindow, local string, a localProxyToolArgs) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	plan, err := aiCall(state, ctx, func() (localProxyMCPPlan, error) {
		plan, err := state.localProxyMCPPlan(local, window.id)
		if err != nil {
			return plan, err
		}
		if !plan.connected {
			return plan, errors.New("the session is not connected to its SSH server")
		}
		plan.port, err = state.localProxyMCPPort(plan.snapshot, a.Port)
		return plan, err
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	desktopSetApprover(&access, window, state)
	format := "Start the local proxy tunnel\nSession: %s (%s)\nServer: %s (%s:%d)\nLocal HTTP proxy: 127.0.0.1:%d exposed on the server's loopback"
	if plan.language == i18n.Russian {
		format = "Запустить туннель локального прокси\nСеанс: %s (%s)\nСервер: %s (%s:%d)\nЛокальный HTTP-прокси 127.0.0.1:%d станет доступен на петлевом интерфейсе сервера"
	}
	summary := fmt.Sprintf(format,
		plan.sessionTitle, plan.sessionAddress, plan.host.Label, mcpDisplayAddress(plan.host.Address), plan.host.Port, plan.port)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: mcpLocalProxyStart, Kind: tools.HostWrite, SessionLabel: plan.sessionTitle,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	if plan.snapshot.Phase == localProxyConnecting || plan.snapshot.Phase == localProxyConnected {
		// Another tab or the desktop already owns this tunnel: a canceled call
		// must not stop it.
		plan.joinedExisting = true
	}
	type started struct {
		handle   string
		snapshot localProxySnapshot
	}
	begun, err := aiCall(state, ctx, func() (started, error) {
		session, _, err := state.desktopSessionTarget(local, "", false)
		if err != nil {
			return started{}, err
		}
		target, ok := state.localProxyTarget(session)
		if !ok || target != plan.target {
			return started{}, errors.New("the session changed or disconnected during this request; try again")
		}
		manager := state.localProxyManager()
		current := manager.Snapshot(target)
		if (current.Phase == localProxyConnecting || current.Phase == localProxyConnected) && current.LocalPort != plan.port {
			return started{}, errors.New("the local proxy tunnel is active on another port; stop it before changing its port")
		}
		subscription, snapshot := manager.Start(target, session.conn, plan.port, session.localProxy)
		session.localProxy = subscription
		state.joinLocalProxyUsers(target)
		state.invalidateWindow()
		return started{handle: hubHandle(window.id, sessionHandle(session.ID)), snapshot: snapshot}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	final, waitErr := waitLocalProxySnapshot(ctx, state.localProxyManager(), plan.target,
		func(s localProxySnapshot) bool { return s.Phase != localProxyConnecting }, localProxyMCPStartWait)
	if waitErr != nil {
		if !plan.joinedExisting {
			state.localProxyManager().Stop(plan.target)
		}
		return desktopHostFailure(waitErr)
	}
	view := localProxyMCPViewOf(begun.handle, final)
	if final.Phase == localProxyDisconnected && view.Error == "" {
		view.Error = "the local proxy tunnel stopped before connecting"
	}
	result := desktopForwardResult(view)
	if final.Phase == localProxyFailed || final.Phase == localProxyDisconnected {
		result.IsError = true
	}
	return result
}

func (hub *AIHub) runDesktopLocalProxyStop(ctx context.Context, state *State, window *hubWindow, local string, a localProxyToolArgs) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return desktopForwardReadOnly()
	}
	plan, err := aiCall(state, ctx, func() (localProxyMCPPlan, error) {
		return state.localProxyMCPPlan(local, window.id)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	if !plan.connected || plan.snapshot.Phase == localProxyDisconnected {
		return desktopForwardResult(localProxyMCPViewOf(plan.handle, plan.snapshot))
	}
	desktopSetApprover(&access, window, state)
	format := "Stop the local proxy tunnel\nSession: %s (%s)\nServer: %s (%s:%d)"
	if plan.language == i18n.Russian {
		format = "Остановить туннель локального прокси\nСеанс: %s (%s)\nСервер: %s (%s:%d)"
	}
	summary := fmt.Sprintf(format,
		plan.sessionTitle, plan.sessionAddress, plan.host.Label, mcpDisplayAddress(plan.host.Address), plan.host.Port)
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: mcpLocalProxyStop, Kind: tools.HostWrite, SessionLabel: plan.sessionTitle,
		Summary: summary, Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	type stopped struct {
		handle   string
		snapshot localProxySnapshot
	}
	final, err := aiCall(state, ctx, func() (stopped, error) {
		session, _, err := state.desktopSessionTarget(local, "", false)
		if err != nil {
			return stopped{}, err
		}
		handle := hubHandle(window.id, sessionHandle(session.ID))
		target, ok := state.localProxyTarget(session)
		if !ok {
			return stopped{handle: handle, snapshot: localProxySnapshot{Phase: localProxyDisconnected}}, nil
		}
		if target != plan.target {
			return stopped{}, errors.New("the session changed or disconnected during this request; try again")
		}
		manager := state.localProxyManager()
		current := manager.Snapshot(target)
		if current.Phase != localProxyDisconnected {
			manager.Stop(target)
		}
		state.invalidateWindow()
		return stopped{handle: handle, snapshot: manager.Snapshot(target)}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	return desktopForwardResult(localProxyMCPViewOf(final.handle, final.snapshot))
}

func (hub *AIHub) runDesktopLocalProxyTest(ctx context.Context, state *State, window *hubWindow, local string) gate.Result {
	type testPlan struct {
		handle  string
		target  localProxyTarget
		manager *localProxyManager
	}
	plan, err := aiCall(state, ctx, func() (testPlan, error) {
		session, _, err := state.desktopSessionTarget(local, "", false)
		if err != nil {
			return testPlan{}, err
		}
		target, ok := state.localProxyTarget(session)
		if !ok {
			return testPlan{}, errors.New("the session is not connected to its SSH server")
		}
		manager := state.localProxyManager()
		snapshot := manager.Snapshot(target)
		if snapshot.Phase != localProxyConnected {
			return testPlan{}, errors.New("the local proxy tunnel is not connected")
		}
		manager.Test(target)
		return testPlan{
			handle: hubHandle(window.id, sessionHandle(session.ID)),
			target: target, manager: manager,
		}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	final, waitErr := waitLocalProxySnapshot(ctx, plan.manager, plan.target,
		func(s localProxySnapshot) bool {
			return s.TestPhase != localProxyTestRunning || s.Phase != localProxyConnected
		}, localProxyMCPTestWait)
	if waitErr != nil {
		return desktopHostFailure(waitErr)
	}
	result := desktopForwardResult(localProxyMCPViewOf(plan.handle, final))
	if final.TestPhase == localProxyTestFailed || final.Phase != localProxyConnected {
		result.IsError = true
	}
	return result
}
