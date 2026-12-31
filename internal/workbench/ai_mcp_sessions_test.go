package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
)

func TestDesktopMCPNestedPromptReadiness(t *testing.T) {
	w := newNestedExecWorld(t)
	before := w.shell.typed()
	check := func(want string) {
		t.Helper()
		got := desktopReconnectStatus(&w.state.sessions[0])
		if got.Status != "ready" || got.TerminalReady != want {
			t.Fatalf("nested shell: got %+v, want a live connection with terminal %s", got, want)
		}
	}
	// The child has no prompt markers. A prompt-shaped line is only
	// evidence that it can accept a command once output has settled.
	check(gate.TerminalBusy)
	w.tick(aiPromptQuiet)
	check(gate.TerminalReady)
	w.shell.say("echo next\r\nstreaming output\r\n")
	w.state.Wake()
	w.tick(aiPromptQuiet)
	check(gate.TerminalBusy)
	if w.shell.typed() != before {
		t.Fatal("checking the child shell sent input")
	}
}

func TestDesktopMCPBusySession(t *testing.T) {
	w := newIntegratedExecWorld(t, "ops$ ")
	state := w.state
	session := &state.sessions[0]
	hostID := session.savedCatalogID()
	state.agentHosts = map[string]bool{hostID: true}
	setDesktopMCPMode(t, state.options.AIStorePath, "allow-all")
	hub := NewAIHub(state.options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	call := func(name, args string) mcpHTTPTestResult {
		t.Helper()
		return mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, args)
	}
	handle := hubHandle(1, sessionHandle(session.ID))
	reconnect := fmt.Sprintf(`{"session_id":%q}`, handle)
	check := func(want string) {
		t.Helper()
		result := call(mcpSessionReconnect, reconnect)
		var got map[string]string
		if result.IsError || json.Unmarshal([]byte(result.Content[0].Text), &got) != nil ||
			got["session_id"] != handle || got["status"] != "ready" || got["terminal_ready"] != want {
			t.Errorf("live connection with terminal %s: %s", want, result.Content[0].Text)
		}
		list := call(tools.NameListSessions, `{}`)
		if list.IsError || !strings.Contains(list.Content[0].Text, "terminal_ready="+want) {
			t.Errorf("list_sessions with terminal %s: %s", want, list.Content[0].Text)
		}
	}
	check(gate.TerminalReady)
	w.term.integrated = false
	check(gate.TerminalUnconfirmed)
	w.term.integrated = true
	before, conn := w.shell.typed(), session.conn
	w.shell.say(folderSyncMarker(session, "C") + "streaming output\r\n")
	state.Wake()
	args := fmt.Sprintf(`{"session":%q,"command":"echo once","timeout_seconds":1}`, handle)
	result := call(tools.NameTerminalExec, args)
	if text := result.Content[0].Text; !result.IsError || !strings.Contains(text, "not sent") ||
		!strings.Contains(text, "list_sessions") || !strings.Contains(text, "terminal_open") {
		t.Errorf("missing busy recovery advice: %s", text)
	}
	check(gate.TerminalBusy)
	delete(state.agentHosts, hostID)
	if !call(mcpSessionReconnect, reconnect).IsError ||
		!call(mcpTerminalOpen, fmt.Sprintf(`{"host_id":%q}`, hostID)).IsError {
		t.Fatal("busy terminal bypassed host authorization")
	}
	state.agentHosts[hostID] = true
	w.finishToPrompt()
	check(gate.TerminalReady)
	if len(state.sessions) != 1 || state.sessions[0].conn != conn || w.shell.typed() != before {
		t.Fatal("busy handling opened or replaced a session, sent input or replayed the command")
	}

	// A running assistant command owns the terminal even before the shell
	// reports its command-start marker.
	if _, err := state.beginExec(tools.TerminalExecArgs{Command: "echo first"}); err != nil {
		t.Fatal(err)
	}
	defer w.term.finishExec(endUser)
	check(gate.TerminalBusy)
	if result := call(tools.NameTerminalExec, args); !result.IsError || !strings.Contains(result.Content[0].Text, "list_sessions") {
		t.Errorf("overlapping exec: %s", result.Content[0].Text)
	}
}

func TestDesktopMCPEndedSessionRecoveryHints(t *testing.T) {
	w := newIntegratedExecWorld(t, "ops$ ")
	state := w.state
	session := &state.sessions[0]
	hostID := session.savedCatalogID()
	state.agentHosts = map[string]bool{hostID: true}
	setDesktopMCPMode(t, state.options.AIStorePath, "allow-all")
	hub := NewAIHub(state.options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	call := func(name, args string) mcpHTTPTestResult {
		t.Helper()
		return mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, args)
	}
	handle := hubHandle(1, sessionHandle(session.ID))
	execArgs := fmt.Sprintf(`{"session":%q,"command":"rm /ro","timeout_seconds":2}`, handle)
	reconnectArgs := fmt.Sprintf(`{"session_id":%q}`, handle)

	// Run a command whose shell exits with status 1 mid-command (as with set -e
	// after a failing rm). Automatic reconnect stays off; desktop MCP tells the
	// agent why the shell ended and points at session_reconnect.
	midDone := make(chan gate.Result, 1)
	go func() {
		ctx := gate.WithOutputOwner(context.Background(), "client-1")
		midDone <- hub.dispatch(ctx, tools.NameTerminalExec, []byte(execArgs))
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if session.term.exec != nil && session.term.exec.sent {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if session.term.exec == nil || !session.term.exec.sent {
		t.Fatal("mid-command exec did not send")
	}
	w.shell.say("rm: cannot remove /var/www/app: Read-only file system\r\n")
	w.shell.end(&exitStatus{code: 1})
	var midRes gate.Result
	for {
		state.Wake()
		select {
		case midRes = <-midDone:
			goto gotMid
		default:
			time.Sleep(time.Millisecond)
		}
	}
gotMid:
	if !midRes.IsError || !strings.Contains(midRes.Text, "status 1") ||
		!strings.Contains(midRes.Text, "bash -c") ||
		!strings.Contains(midRes.Text, "session_reconnect") ||
		!strings.Contains(string(midRes.Structured), `"session_ended":true`) {
		t.Fatalf("mid-command shell exit = %+v, want exit status 1 and session_reconnect guidance", midRes)
	}
	if !session.term.ended || !state.canReconnect(session) || session.reconnectPending {
		t.Fatalf("expected ended reconnectable session without auto-reconnect: ended=%v canReconnect=%v pending=%v", session.term.ended, state.canReconnect(session), session.reconnectPending)
	}

	// Authorized host: subsequent exec, start and send guide the agent to session_reconnect.
	dispatch := func(tool, raw string) gate.Result {
		t.Helper()
		done := make(chan gate.Result, 1)
		go func() {
			ctx := gate.WithOutputOwner(context.Background(), "client-1")
			done <- hub.dispatch(ctx, tool, []byte(raw))
		}()
		for {
			state.Wake()
			select {
			case res := <-done:
				return res
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}
	for _, tc := range []struct {
		tool string
		args string
	}{
		{tools.NameTerminalExec, execArgs},
		{tools.NameTerminalStart, fmt.Sprintf(`{"session":%q,"command":"rm /ro"}`, handle)},
		{tools.NameTerminalSend, fmt.Sprintf(`{"session":%q,"enter":true}`, handle)},
	} {
		res := dispatch(tc.tool, tc.args)
		if !res.IsError || !strings.Contains(res.Text, "session_reconnect") || !strings.Contains(res.Text, "terminal_open") {
			t.Errorf("%s on ended authorized session = %+v, want session_reconnect guidance", tc.tool, res)
		}
	}

	// Unauthorized saved host: session_reconnect remains refused, and both tools
	// point to the host authorization setting instead of a vague host-ID error.
	delete(state.agentHosts, hostID)
	refused := call(mcpSessionReconnect, reconnectArgs)
	if !refused.IsError || !strings.Contains(refused.Content[0].Text, "Allow MCP agents to connect to this host") {
		t.Errorf("unauthorized session_reconnect = %+v, want host authorization guidance", refused)
	}
	execUnauth := call(tools.NameTerminalExec, execArgs)
	if !execUnauth.IsError || !strings.Contains(execUnauth.Content[0].Text, "Allow MCP agents to connect to this host") {
		t.Errorf("exec on ended unauthorized session = %+v, want host authorization guidance", execUnauth)
	}

	// Re-authorizing lets session_reconnect dial again.
	state.agentHosts[hostID] = true
	reconn := call(mcpSessionReconnect, reconnectArgs)
	if reconn.IsError {
		t.Fatalf("authorized session_reconnect failed: %+v", reconn)
	}
	// While the session is connecting (not reconnectable), errNoShell must not
	// tell the agent that the session has ended.
	session.term.ended = false
	session.term.shell = nil
	session.phase = sshconn.PhaseConnecting
	connecting := call(tools.NameTerminalExec, execArgs)
	if !connecting.IsError || strings.Contains(connecting.Content[0].Text, "session_reconnect") {
		t.Errorf("exec while connecting = %+v, must not claim session ended", connecting)
	}
}

func TestDesktopMCPUnintegratedUnsettledTerminalReportsBusy(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	session := &state.sessions[0]
	term := session.term
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	term.integrated = false
	term.folderIntegrationSeen = false
	term.commandReporting = false
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false
	shell.say("VSG-XXXX:/> ")
	state.Wake()

	if got := desktopTerminalReady(term); got != gate.TerminalUnconfirmed {
		t.Fatalf("idle unintegrated terminal_ready = %q, want %q", got, gate.TerminalUnconfirmed)
	}

	first, err := state.beginExec(tools.TerminalExecArgs{Command: "?"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want sent", first, err)
	}
	if res, err := awaitAIExec(t, state, first, time.Millisecond, nil); err != nil || !res.TimedOut {
		t.Fatalf("first wait = %+v, %v; want timeout", res, err)
	}
	if !term.execUnsettled {
		t.Fatal("timeout did not mark unintegrated shell unsettled")
	}

	shell.say("\r\nVSG-XXXX:/> ")
	state.Wake()
	now += aiPromptQuiet + 100*time.Millisecond
	if got := desktopTerminalReady(term); got != gate.TerminalBusy {
		t.Fatalf("unsettled unintegrated terminal_ready = %q, want %q", got, gate.TerminalBusy)
	}
	if got := desktopReconnectStatus(session); got.Status != "ready" || got.TerminalReady != gate.TerminalBusy {
		t.Fatalf("reconnect status = %+v, want ready connection with terminal_ready=%q", got, gate.TerminalBusy)
	}

	// Once a recognized clean shell prompt settles quietly, terminal_ready
	// leaves busy and returns to unconfirmed because there are no OSC 133 markers.
	shell.say("\r\nroot@host:~# ")
	state.Wake()
	now += aiPromptQuiet + 100*time.Millisecond
	if got := desktopTerminalReady(term); got != gate.TerminalUnconfirmed {
		t.Fatalf("settled familiar prompt terminal_ready = %q, want %q", got, gate.TerminalUnconfirmed)
	}
}

func TestJobTerminalStateUnintegratedUnsettledReportsBusy(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	term.integrated = false
	term.folderIntegrationSeen = false
	term.commandReporting = false
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false
	shell.say("VSG-XXXX:/> ")
	state.Wake()

	// Keep the result of a successful job while a later command uses the same terminal.
	zshEchoShell(shell)
	first, err := state.startJob("client-1", tools.TerminalExecArgs{Command: "echo ok"}, nil)
	if err != nil {
		t.Fatalf("start first job: %v", err)
	}
	completed, err := state.job("client-1", first.ID)
	if err != nil {
		t.Fatalf("first job lookup: %v", err)
	}
	state.Wake()
	shell.onWrite = nil
	if got := completed.status(0, 1024); got.State != gate.JobCompleted || got.Terminal != gate.TerminalReady {
		t.Fatalf("first job status = %+v, want completed job and ready terminal", got)
	}

	started, err := state.startJob("client-1", tools.TerminalExecArgs{Command: "?"}, nil)
	if err != nil {
		t.Fatalf("startJob: %v", err)
	}
	job, err := state.job("client-1", started.ID)
	if err != nil {
		t.Fatalf("job lookup: %v", err)
	}
	stopped, _, err := state.stopJob("client-1", started.ID)
	if err != nil || !stopped.Interrupted {
		t.Fatalf("stopJob = %+v, %v; want interrupted", stopped, err)
	}
	shell.say("\r\nVSG-XXXX:/> ")
	state.Wake()
	now += aiPromptQuiet + 100*time.Millisecond
	if got := job.status(0, 1024).Terminal; got != gate.TerminalBusy {
		t.Fatalf("stopped unintegrated job terminal_ready = %q, want %q", got, gate.TerminalBusy)
	}
	if got := completed.status(0, 1024); got.State != gate.JobCompleted || got.Terminal != gate.TerminalBusy {
		t.Fatalf("first job status = %+v, want completed job and busy terminal", got)
	}
	shell.say("\r\nroot@host:~# ")
	state.Wake()
	now += aiPromptQuiet + 100*time.Millisecond
	if got := job.status(0, 1024).Terminal; got != gate.TerminalUnconfirmed {
		t.Fatalf("settled familiar prompt job terminal_ready = %q, want %q", got, gate.TerminalUnconfirmed)
	}
	if got := completed.status(0, 1024); got.State != gate.JobCompleted || got.Terminal != gate.TerminalReady {
		t.Fatalf("first job status = %+v, want completed job and ready terminal after prompt recovery", got)
	}
}
