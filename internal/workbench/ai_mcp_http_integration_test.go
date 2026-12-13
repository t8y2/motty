package workbench

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/text"

	"motty/internal/ai/gate"
	"motty/internal/sshconn"
)

// This exercises the settings actions, the actual hub and HTTP JSON-RPC gate,
// then the window's real backend. Only the remote shell/files are fixtures;
// commands are recorded, never passed to an operating-system shell.
func TestMCPHTTPConsentControlsRealToolCallsAndRevocation(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	conn := connect(t, state, world)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := conn.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	state.sessions[0].term.integrated = false
	var executions atomic.Int32
	marker := regexp.MustCompile(`GOPAI_ ([0-9a-f]{16})`)
	shell.onWrite = func(input []byte) {
		match := marker.FindSubmatch(input)
		if len(match) == 0 {
			return
		}
		executions.Add(1)
		shell.say(string(input) + "\r\nhttp-fixture-output\r\nGOPAI_" + string(match[1]) + "0\r\n")
	}
	remote := &workbenchSFTPRemote{
		cwd: "/tmp", entries: map[string][]os.FileInfo{"/tmp": {workbenchFileInfo{name: "mcp-test", mode: 0600}}},
		files: map[string][]byte{"/tmp/mcp-test": []byte("fixture")},
	}
	conn.sftp = remote
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	state.options.AISettingsChanged = func() {
		if err := hub.Reconfigure(); err != nil {
			t.Fatal(err)
		}
	}
	state.Click(hitAISetMCPEnabled)
	state.Wake()
	call := func(name, args string, wantError bool) {
		t.Helper()
		result := mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, args)
		if result.IsError != wantError {
			t.Fatalf("%s: error=%t, text=%s", name, result.IsError, result.Content[0].Text)
		}
	}
	checkUntouched := func() {
		t.Helper()
		remote.mu.Lock()
		_, exists := remote.files["/tmp/mcp-test"]
		remote.mu.Unlock()
		if executions.Load() != 0 || !exists {
			t.Fatal("an unconfirmed tool call reached the remote backend")
		}
	}
	allowAll := state.messages.AISettings.MCPModeAllowAll
	clickSettingsChoiceFirst(t, state, allowAll)
	call("terminal_exec", `{"command":"rm -rf /"}`, true)
	call("sftp_remove", `{"path":"/tmp/mcp-test"}`, true)
	checkUntouched()
	state.Click(hitAISetConfirmCancel)
	call("terminal_exec", `{"command":"touch /tmp/mcp-test"}`, true)
	checkUntouched()
	clickSettingsChoiceFirst(t, state, allowAll)
	state.Click(hitAISetConfirmAction)
	state.Wake()
	call("terminal_exec", `{"command":"rm -rf /"}`, false)
	call("sftp_remove", `{"path":"/tmp/mcp-test"}`, false)
	remote.mu.Lock()
	_, exists := remote.files["/tmp/mcp-test"]
	remote.mu.Unlock()
	if executions.Load() != 1 || exists || len(state.ai.approvals) != 0 {
		t.Fatal("confirmed access did not execute both tools without approval")
	}
	clickSettingsChoice(t, state, state.messages.AISettings.MCPModeObserve)
	state.Wake()
	call("terminal_exec", `{"command":"touch /tmp/revoked"}`, true)
	call("sftp_write", `{"path":"/tmp/revoked","content":"no"}`, true)
	call("sftp_remove", `{"path":"/tmp/revoked"}`, true)
	remote.mu.Lock()
	_, exists = remote.files["/tmp/revoked"]
	remote.mu.Unlock()
	if executions.Load() != 1 || exists {
		t.Fatal("revoked access still reached the backend")
	}
}

// An MCP command runs in the user's interactive shell, so one that fails under
// set -e takes the shell with it (issue #1873). The agent must hear that the
// session ended and with what status, not that the command came back to a
// prompt it can type at again.
func TestMCPHTTPExecReportsTheShellExitingUnderTheCommand(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	conn := connect(t, state, world)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	shell := conn.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	state.sessions[0].term.integrated = false
	shell.onWrite = func(input []byte) {
		shell.say(string(input) + "\r\n--- FAIL: TestSnapshot (0.03s)\r\nFAIL\r\n")
		shell.end(&exitStatus{code: 1})
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	state.options.AISettingsChanged = func() {
		if err := hub.Reconfigure(); err != nil {
			t.Fatal(err)
		}
	}
	state.Click(hitAISetMCPEnabled)
	state.Wake()
	clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAllowAll)
	state.Click(hitAISetConfirmAction)
	state.Wake()

	result := mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, "terminal_exec", `{"command":"set -e; go test ./..."}`)
	text := result.Content[0].Text
	if !result.IsError || !strings.Contains(text, "FAIL") || !strings.Contains(text, "exited with status 1") ||
		strings.Contains(text, "returned to the prompt") {
		t.Fatalf("error=%t, text=%s", result.IsError, text)
	}
	if screen := screenText(state, 0); !strings.Contains(screen, state.reconnectHint()) {
		t.Fatalf("the terminal does not say the session ended:\n%s", screen)
	}
}

type mcpHTTPTestResult struct {
	IsError bool `json:"isError"`
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
}

func mcpHTTPToolCall(t *testing.T, state *State, address, token, name, args string, answer ...bool) mcpHTTPTestResult {
	t.Helper()
	return mcpHTTPToolCallOwned(t, state, address, token, "", name, args, answer...)
}

func mcpHTTPToolCallOwned(t *testing.T, state *State, address, token, owner, name, args string, answer ...bool) mcpHTTPTestResult {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	type reply struct {
		result mcpHTTPTestResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		request, err := http.NewRequest(http.MethodPost, address, strings.NewReader(body))
		if err != nil {
			done <- reply{err: err}
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		if owner != "" {
			request.Header.Set("Mcp-Session-Id", owner)
		}
		// Each call is its own tool call: a pooled connection from before a
		// settings change would reach the server this test just restarted and
		// fail with EOF.
		client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Do(request)
		if err != nil {
			done <- reply{err: err}
			return
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			done <- reply{err: err}
			return
		}
		var out struct {
			Result mcpHTTPTestResult `json:"result"`
			Error  json.RawMessage   `json:"error"`
		}
		err = json.Unmarshal(data, &out)
		if err == nil && (response.StatusCode != http.StatusOK || len(out.Error) != 0) {
			err = fmt.Errorf("HTTP %d: %s", response.StatusCode, data)
		}
		done <- reply{result: out.Result, err: err}
	}()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case response := <-done:
			if response.err != nil {
				t.Fatal(response.err)
			}
			if len(response.result.Content) == 0 {
				t.Fatal("MCP returned no tool result")
			}
			return response.result
		case <-ticker.C:
			state.Wake()
			if len(answer) > 0 && len(state.ai.approvals) > 0 {
				state.aiAnswerApproval(answer[0])
				answer = answer[1:]
			}
		case <-deadline.C:
			t.Fatal("HTTP MCP call did not finish")
		}
	}
}

func TestMCPHTTPUpdatesHostAndOpensFreshTerminal(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	original := state.hosts[0]
	other := state.hosts[1]
	state.agentHosts = map[string]bool{original.CatalogID: true}
	old := state.newHostSession(original)
	oldID := old.ID
	state.startupReuse = true

	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	const token = "fixture-token-for-desktop-tests"
	if err := hub.start(token, gate.ModeObserve, 0, 0); err != nil {
		t.Fatal(err)
	}
	edit := fmt.Sprintf(`{"host_id":%q,"label":"Fresh test","username":"b64>>synthetic"}`, original.CatalogID)
	open := fmt.Sprintf(`{"host_id":%q}`, original.CatalogID)
	closed := fmt.Sprintf(`{"host_id":%q}`, other.CatalogID)
	call := func(name, args string, wantError bool, answer ...bool) string {
		t.Helper()
		result := mcpHTTPToolCall(t, state, hub.Address(), token, name, args, answer...)
		if result.IsError != wantError {
			t.Fatalf("%s: error=%v, response: %s", name, result.IsError, result.Content[0].Text)
		}
		if strings.Contains(result.Content[0].Text, "synthetic") {
			t.Fatal("an MCP response exposed the login ticket")
		}
		return result.Content[0].Text
	}
	call("host_update", edit, true)
	call("terminal_open", open, true)
	if err := hub.setLevel(gate.ModeAsk); err != nil {
		t.Fatal(err)
	}
	call("terminal_open", closed, true)
	call("terminal_open", open, true, false)
	if len(state.sessions) != 1 {
		t.Fatal("declined terminal open created a session")
	}
	call("host_update", edit, true, false)
	if state.hosts[0].User != original.User {
		t.Fatal("denied edit changed the catalog")
	}
	call("host_update", edit, false, true)
	if state.hosts[0].User != "b64>>synthetic" || state.hosts[0].Label != "Fresh test" {
		t.Fatal("edit did not update the live catalog")
	}
	saved, _, err := loadState(options.StatePath)
	if err != nil || saved.Hosts[0].User != "b64>>synthetic" {
		t.Fatal("edit did not persist the new login")
	}
	call("list_hosts", `{}`, false)
	opened := call("terminal_open", open, false, true)
	if len(world.configs) != 2 || world.configs[0].User != original.User ||
		world.configs[1].User != "b64>>synthetic" || !world.configs[1].PrimaryShell {
		t.Fatal("new tab did not make a fresh interactive connection with the new login")
	}
	if len(state.sessions) != 2 || state.sessions[0].ID != oldID || state.sessions[1].ID == oldID {
		t.Fatal("new tab reused or replaced the existing session")
	}
	sessions := call("list_sessions", `{}`, false)
	var result struct {
		ID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(opened), &result); err != nil || result.ID == "" || !strings.Contains(sessions, result.ID) {
		t.Fatalf("terminal_open did not return a usable session handle: %s", opened)
	}
	if err := hub.setLevel(gate.ModeAllowAll); err != nil {
		t.Fatal(err)
	}
	call("host_update", fmt.Sprintf(`{"host_id":%q,"username":"not-authorized"}`, other.CatalogID), true)
	call("terminal_open", closed, true)
	edit = fmt.Sprintf(`{"host_id":%q,"username":"full-access-user"}`, original.CatalogID)
	call("host_update", edit, false)
	call("terminal_open", open, false)
	if len(state.ai.approvals) != 0 || len(world.configs) != 3 || len(state.sessions) != 3 ||
		state.hosts[0].User != "full-access-user" || world.configs[2].User != "full-access-user" ||
		!world.configs[2].PrimaryShell || state.hosts[1].User != other.User {
		t.Fatal("full access did not update and open only the authorized host without approval")
	}
}

func TestMCPHTTPHostUpdateConcurrentEdits(t *testing.T) {
	for _, test := range []struct {
		name string
		run  func(t *testing.T, mcp, editor *State, call func(user, label string) mcpHTTPTestResult)
	}{
		{"stale dialog after refresh", testMCPHostUpdateStaleDialog},
		{"competing storage write", testMCPHostUpdateStorageConflict},
		{"same value in stale window", testMCPHostUpdateStaleNoOp},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := windowsOnOneStorePaths(t)
			mcp, world := openWindowIn(t, path, 1)
			// The hub selects this window, not the editor.
			conn := connect(t, mcp, world)
			conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			mcp.Wake()
			conn.shell(t).say("\x1b[0m")
			mcp.Wake()
			editor, _ := openWindowIn(t, path, 2)
			mcp.setAgentAccess(mcp.hosts[0], true)
			hub := NewAIHub(filepath.Join(filepath.Dir(path), "ai.db"))
			t.Cleanup(hub.Close)
			hub.Add(mcp, nil)
			hub.Add(editor, nil)
			const token = "fixture-token-for-concurrent-host-edit"
			if err := hub.start(token, gate.ModeAllowAll, 0, 0); err != nil {
				t.Fatal(err)
			}
			id := mcp.hosts[0].CatalogID
			test.run(t, mcp, editor, func(user, label string) mcpHTTPTestResult {
				t.Helper()
				args := fmt.Sprintf(`{"host_id":%q,"label":%q,"username":%q}`, id, label, user)
				return mcpHTTPToolCall(t, mcp, hub.Address(), token, "host_update", args)
			})
		})
	}
}

func testMCPHostUpdateStaleDialog(t *testing.T, mcp, editor *State, call func(string, string) mcpHTTPTestResult) {
	editor.openEditHostID(editor.hosts[0].ID)
	*editor.editor.field(fieldLabel) = text.Editor{}
	editor.editor.label.Insert("Desktop draft")
	if r := call("mcp-login", "MCP label"); r.IsError {
		t.Fatalf("initial MCP update failed: %s", r.Content[0].Text)
	}
	// Let the catalog reload as it would after another window saves. The open
	// editor still holds its original form values.
	if err := editor.refreshShared(); err != nil {
		t.Fatal(err)
	}
	if editor.hosts[0].User != "mcp-login" || editor.editor.value(fieldUser) == "mcp-login" {
		t.Fatal("test did not leave a stale form over a refreshed catalog")
	}
	editor.submitHostDialog()
	if editor.dialogError == "" || editor.modal != modalNewHost || editor.editor.value(fieldLabel) != "Desktop draft" {
		t.Fatalf("stale form was not rejected and preserved: modal=%v error=%q", editor.modal, editor.dialogError)
	}
	assertMCPHostStored(t, mcp, "mcp-login", "MCP label")
}

func testMCPHostUpdateStorageConflict(t *testing.T, mcp, editor *State, call func(string, string) mcpHTTPTestResult) {
	saveCompetingHostEdit(t, editor)
	if r := call("mcp-login", "MCP label"); !r.IsError || !strings.Contains(r.Content[0].Text, "conflict") {
		t.Fatalf("MCP did not report the storage conflict: %+v", r)
	}
	assertMCPHostStored(t, mcp, "other-login", "Other label")
	if mcp.hosts[0].User != "other-login" || mcp.hosts[0].Label != "Other label" {
		t.Fatal("MCP did not reload the committed host on conflict")
	}
}

func testMCPHostUpdateStaleNoOp(t *testing.T, mcp, editor *State, call func(string, string) mcpHTTPTestResult) {
	before := mcp.hosts[0]
	saveCompetingHostEdit(t, editor)
	// A request that looks like a no-op in the stale window must not claim its
	// values are saved when the store holds a different host.
	if r := call(before.User, before.Label); !r.IsError || !strings.Contains(r.Content[0].Text, "conflict") {
		t.Fatalf("MCP reported success from a stale snapshot: %+v", r)
	}
	assertMCPHostStored(t, mcp, "other-login", "Other label")
}

func saveCompetingHostEdit(t *testing.T, editor *State) {
	t.Helper()
	editor.hosts[0].User, editor.hosts[0].Label = "other-login", "Other label"
	if err := editor.saveWithResult(); err != nil {
		t.Fatal(err)
	}
}

func assertMCPHostStored(t *testing.T, state *State, user, label string) {
	t.Helper()
	saved, _, err := loadState(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range saved.Hosts {
		if host.ID == state.hosts[0].CatalogID {
			if host.User != user || host.Label != label {
				t.Fatalf("saved host has (%q, %q), want (%q, %q)", host.User, host.Label, user, label)
			}
			return
		}
	}
	t.Fatal("saved host not found")
}
