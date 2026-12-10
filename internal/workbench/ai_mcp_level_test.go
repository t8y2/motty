//go:build windows || darwin || linux

package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/tools"
)

// hubAnswer is what the HTTP MCP server answered one request.
type hubAnswer struct {
	status int
	body   string
}

// hubAskLater posts one request with the client's session and answers on the
// channel. It does not wake the window: the test does that while it waits, so
// only one goroutine ever runs the window thread.
func hubAskLater(t *testing.T, address, token, session, method, params string) <-chan hubAnswer {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	done := make(chan hubAnswer, 1)
	go func() {
		request, err := http.NewRequest(http.MethodPost, address, strings.NewReader(body))
		if err != nil {
			t.Error(err)
			done <- hubAnswer{}
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		if session != "" {
			request.Header.Set("Mcp-Session-Id", session)
		}
		response, err := (&http.Client{Timeout: time.Minute}).Do(request)
		if err != nil {
			t.Error(err)
			done <- hubAnswer{}
			return
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		done <- hubAnswer{response.StatusCode, string(data)}
	}()
	return done
}

// hubAwait wakes the window until the server has answered.
func hubAwait(t *testing.T, state *State, answered <-chan hubAnswer) hubAnswer {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case answer := <-answered:
			return answer
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the server did not answer")
		}
		state.Wake()
		time.Sleep(time.Millisecond)
	}
}

func hubAsk(t *testing.T, state *State, address, token, session, method, params string) hubAnswer {
	t.Helper()
	return hubAwait(t, state, hubAskLater(t, address, token, session, method, params))
}

// hubText is the text of a tool result and whether it is an error.
func hubText(t *testing.T, answer hubAnswer) (string, bool) {
	t.Helper()
	var reply struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(answer.body), &reply); err != nil || len(reply.Result.Content) == 0 {
		t.Fatalf("HTTP %d: %s", answer.status, answer.body)
	}
	return reply.Result.Content[0].Text, reply.Result.IsError
}

func jobID(t *testing.T, answer hubAnswer) string {
	t.Helper()
	var reply struct {
		Result struct {
			Structured struct {
				ID string `json:"job_id"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(answer.body), &reply); err != nil || reply.Result.Structured.ID == "" {
		t.Fatalf("no job id in HTTP %d: %s", answer.status, answer.body)
	}
	return reply.Result.Structured.ID
}

// setHubLevel changes the saved access level the way the settings page does.
func setHubLevel(t *testing.T, state *State, hub *AIHub, mode string) {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", mode); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
}

// shellThatApproves answers each typed command at once with its completion
// marker, so an approved command succeeds without anything being run. The
// channel receives what was typed.
func shellThatApproves(t *testing.T, shell *fakeShell) <-chan string {
	t.Helper()
	typed := make(chan string, 8)
	marker := regexp.MustCompile(`GOPAI_ ([0-9a-f]{16})`)
	shell.onWrite = func(input []byte) {
		if match := marker.FindSubmatch(input); len(match) > 0 {
			typed <- string(input)
			shell.say(string(input) + "\r\napproved-output\r\nGOPAI_" + string(match[1]) + "0\r\n")
		}
	}
	return typed
}

// printedLine reports whether the shell printed text as a line of its own. The
// typed command names the same word, so a substring would not tell them apart.
func printedLine(screen, line string) bool {
	for _, row := range strings.Split(screen, "\n") {
		if strings.TrimSpace(row) == line {
			return true
		}
	}
	return false
}

// pumpForCommand wakes the window until a command reaches a point. How fast a
// shell starts is not what these tests check, and a PowerShell starting cold
// on a CI runner takes many seconds before its first echo, so it waits as long
// as the test itself may run.
func pumpForCommand(t *testing.T, state *State, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	if testDeadline, ok := t.Deadline(); ok {
		deadline = testDeadline.Add(-30 * time.Second)
	}
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

// A client keeps its session when the access level changes on the settings
// page (#2583). The level is read for every call, so a change needs no restart;
// the restart it used to cause answered every client's next call with 404.
func TestMCPClientKeepsItsSessionWhenTheAccessLevelChanges(t *testing.T) {
	for _, change := range []struct {
		name, from string
		to         gate.Mode
	}{
		{"observe to full access", "observe", gate.ModeAllowAll},
		{"full access to ask", "allow-all", gate.ModeAsk},
		{"ask to observe", "ask", gate.ModeObserve},
	} {
		t.Run(change.name, func(t *testing.T) {
			world := newSettingsWorld(t, newLister())
			state, db := world.state, world.db(t)
			if err := db.SetSetting("ai.mcp.mode", change.from); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			state.selectSettingsCategory(settingsMCP)
			hub := NewAIHub(state.options.AIStorePath)
			t.Cleanup(hub.Close)
			hub.Add(state, nil)
			state.options.AISettingsChanged = func() {
				if err := hub.Reconfigure(); err != nil {
					t.Fatal(err)
				}
			}
			state.Click(hitAISetMCPEnabled)
			token := settingValue(t, db, "ai.mcp.token")
			client := newJobClient(t, state, hub.Address(), token)

			label := state.messages.AISettings.MCPModeAllowAll
			if change.to == gate.ModeAsk {
				label = state.messages.AISettings.MCPModeAsk
			} else if change.to == gate.ModeObserve {
				label = state.messages.AISettings.MCPModeObserve
			}
			// Full access is asked for, not written: the confirmation stores it.
			if change.to == gate.ModeAllowAll {
				clickSettingsChoiceFirst(t, state, label)
				state.Click(hitAISetConfirmAction)
			} else {
				clickSettingsChoice(t, state, label)
			}
			if _, failed := client.call("list_sessions", nil); failed {
				t.Fatal("the call failed on the session the client kept")
			}
			list, _, status := pagedRPC(t, state, hub.Address(), token, client.id, "tools/list", nil)
			if status != http.StatusOK {
				t.Fatalf("tools/list: HTTP %d", status)
			}
			offered := false
			for _, tool := range list["result"].(map[string]any)["tools"].([]any) {
				offered = offered || tool.(map[string]any)["name"] == tools.NameNoteEdit
			}
			if want := state.ai.settings.mcpMode == gate.ModeAllowAll; offered != want || hub.gate().Mode != state.ai.settings.mcpMode {
				t.Fatalf("the server serves another level than the page: note_edit offered=%t, page=%v, server=%v",
					offered, state.ai.settings.mcpMode, hub.gate().Mode)
			}
		})
	}
}

// Raising the level leaves a call that is already waiting for the user alone:
// its question stays in the panel, and approving it still runs the command.
// The restart a change used to cause answered such a call as cancelled.
func TestMCPRaisingTheLevelLeavesACallWaitingForTheUserAlone(t *testing.T) {
	var typed <-chan string
	state, hub, address, token := hubFixtureWith(t, "ask", func(_ *State, shell *fakeShell) { typed = shellThatApproves(t, shell) })
	client := newJobClient(t, state, address, token)
	params := `{"name":"terminal_exec","arguments":{"command":"touch made-by-agent"}}`
	waiting := hubAskLater(t, address, token, client.id, "tools/call", params)
	pumpUntil(t, state, "the question to reach the window", func() bool { return len(state.ai.approvals) == 1 })
	setHubLevel(t, state, hub, "allow-all")
	for turns := 0; turns < 20; turns++ {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	select {
	case answer := <-waiting:
		t.Fatalf("the call ended when the level was raised: HTTP %d %s", answer.status, answer.body)
	default:
	}
	if len(state.ai.approvals) != 1 {
		t.Fatal("raising the level withdrew the question")
	}
	state.aiAnswerApproval(true)
	text, failed := hubText(t, hubAwait(t, state, waiting))
	if failed || !strings.Contains(text, "approved-output") || !strings.Contains(text, "exit status 0") {
		t.Fatalf("the approved call = %q (error %t)", text, failed)
	}
	if len(typed) != 1 {
		t.Fatal("the approved command was not typed exactly once")
	}
}

// endedByLowering reports whether a call the lower level ended came back as an
// error that says so. Whether the server or the tool notices the end first
// decides between its two wordings.
func endedByLowering(t *testing.T, answer hubAnswer) {
	t.Helper()
	text, failed := hubText(t, answer)
	if failed && (strings.Contains(text, "cancelled") || strings.Contains(text, "canceled") || strings.Contains(text, "timed out")) {
		return
	}
	t.Fatalf("the call the lower level ended = %q (error %t)", text, failed)
}

// Lowering the level ends what the higher level let through. The restart it
// replaced did that for a call, however low the new level, and only for a
// call: a background command was left running in a terminal that a read-only
// client could no longer stop it from.
func TestMCPLoweringTheLevelEndsWhatTheHigherLevelLetThrough(t *testing.T) {
	t.Run("a command waiting for the user", func(t *testing.T) {
		var typed <-chan string
		state, hub, address, token := hubFixtureWith(t, "ask", func(_ *State, shell *fakeShell) { typed = shellThatApproves(t, shell) })
		client := newJobClient(t, state, address, token)
		params := `{"name":"terminal_exec","arguments":{"command":"touch made-by-agent"}}`
		waiting := hubAskLater(t, address, token, client.id, "tools/call", params)
		pumpUntil(t, state, "the question to reach the window", func() bool { return len(state.ai.approvals) == 1 })
		setHubLevel(t, state, hub, "observe")
		endedByLowering(t, hubAwait(t, state, waiting))
		pumpUntil(t, state, "the question to leave the panel", func() bool { return len(state.ai.approvals) == 0 })
		if len(typed) != 0 {
			t.Fatal("a command the user never approved was typed")
		}
	})
	for _, tool := range []string{"terminal_exec", "terminal_start"} {
		t.Run("a running "+tool+" command", func(t *testing.T) {
			state, hub, address, token := hubFixtureWith(t, "ask", func(state *State, shell *fakeShell) { shellThatStreams(t, state, shell) })
			client := newJobClient(t, state, address, token)
			screen := func() string { return state.sessions[0].term.screen.Text() }
			params := `{"name":"` + tool + `","arguments":{"command":"` + jobCommands.waiting + `"}}`
			// A background command answers at once with its job id; the other
			// answers when it ends.
			var id string
			var running <-chan hubAnswer
			if tool == "terminal_start" {
				id = jobID(t, hubAsk(t, state, address, token, client.id, "tools/call", params))
				if status, failed := client.call("terminal_poll", map[string]any{"job_id": id}); failed || status["state"] != "running" {
					t.Fatalf("the job did not start: %v", status)
				}
			} else {
				running = hubAskLater(t, address, token, client.id, "tools/call", params)
			}
			pumpForCommand(t, state, "the command to start", func() bool { return strings.Contains(screen(), "WAITING") })
			setHubLevel(t, state, hub, "observe")
			if running != nil {
				endedByLowering(t, hubAwait(t, state, running))
			}
			pumpForCommand(t, state, "the interrupt to reach the shell", func() bool { return strings.Contains(screen(), "^C") })
			if printedLine(screen(), "NEVER") {
				t.Fatal("the command ran to its end after the level was lowered")
			}
			if tool == "terminal_start" {
				if status, failed := client.call("terminal_poll", map[string]any{"job_id": id}); failed || status["state"] != "cancelled" {
					t.Fatalf("the job after the level was lowered: %v", status)
				}
			}
		})
	}
}

// A background command another MCP server started, as the local CLI backends
// run one of their own, is not the HTTP service's to stop.
func TestMCPLoweringTheLevelLeavesAnotherServersCommandsAlone(t *testing.T) {
	state, hub, _, _ := hubFixtureWith(t, "ask", func(state *State, shell *fakeShell) { shellThatStreams(t, state, shell) })
	screen := func() string { return state.sessions[0].term.screen.Text() }
	const owner = "another-mcp-server-session"
	var job gate.JobStatus
	state.aiPost(func(s *State) {
		job, _ = s.startJob(owner, tools.TerminalExecArgs{Command: jobCommands.waiting}, nil)
	})
	pumpForCommand(t, state, "the command to start", func() bool { return strings.Contains(screen(), "WAITING") })
	setHubLevel(t, state, hub, "observe")
	for turns := 0; turns < 20; turns++ {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if strings.Contains(screen(), "^C") {
		t.Fatal("lowering the HTTP level interrupted another server's command")
	}
	var running bool
	state.aiPost(func(s *State) {
		other, err := s.job(owner, job.ID)
		running = err == nil && other.state == gate.JobRunning
	})
	state.Wake()
	if !running {
		t.Fatal("the other server's job was stopped or dropped")
	}
	state.aiPost(func(s *State) { _, _, _ = s.stopJob(owner, job.ID) })
	pumpForCommand(t, state, "the stopped command's interrupt", func() bool { return strings.Contains(screen(), "^C") })
}

// A new token still replaces the server: a client that kept the old one is
// refused, whatever session it presents.
func TestMCPANewTokenEndsTheClientsSessions(t *testing.T) {
	// Listing sessions and rotating the token need no shell, so the fixture
	// stays cross-platform.
	state, hub, address, token := hubFixtureWith(t, "ask", func(_ *State, _ *fakeShell) {})
	session := newJobClient(t, state, address, token).id
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.token", mcp.GenerateToken()); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	params := `{"name":"list_sessions","arguments":{}}`
	if answer := hubAsk(t, state, address, token, session, "tools/call", params); answer.status != http.StatusUnauthorized {
		t.Fatalf("the old token is still accepted: HTTP %d %s", answer.status, answer.body)
	}
}
