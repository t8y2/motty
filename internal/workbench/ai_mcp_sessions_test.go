package workbench

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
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
