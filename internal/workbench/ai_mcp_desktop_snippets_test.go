package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

type desktopSnippetMCP struct {
	t      *testing.T
	state  *State
	hub    *AIHub
	shells []*fakeShell
	host   Host
	other  Host
	path   string
}

func newDesktopSnippetMCP(t *testing.T, mode string) *desktopSnippetMCP {
	t.Helper()
	_, options := newWorld(t)
	options.Invalidate = func() {}
	path := filepath.Join(t.TempDir(), "ai.db")
	options.AIStorePath = path
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	host := state.hosts[0]
	other := state.hosts[1]
	if host.CatalogID == "" || other.CatalogID == "" || host.CatalogID == other.CatalogID {
		t.Fatal("sample hosts must have distinct catalog ids")
	}
	state.agentHosts = map[string]bool{host.CatalogID: true}
	endpoint := sshconn.Endpoint{Host: host.Address, Port: port22(host.Port), User: state.login(host)}
	var shells []*fakeShell
	for i := 0; i < 3; i++ {
		sh := &fakeShell{done: make(chan struct{})}
		shells = append(shells, sh)
		tr := newTerminal(80, 12)
		tr.shell, tr.live = sh, true
		tr.screen.Write([]byte("Opt> "))
		state.sessions = append(state.sessions, Session{
			ID: uint32(i + 1), Title: fmt.Sprintf("Tab %d", i+1), HostID: host.ID, host: host,
			endpoint: endpoint, dialedTarget: endpoint, role: sshconn.EndpointTarget,
			conn:  &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}},
			phase: sshconn.PhaseConnected, term: tr,
		})
	}
	state.activeSessionID = 3
	setDesktopMCPMode(t, path, mode)
	hub := NewAIHub(path)
	t.Cleanup(hub.Close)
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	if hub.Address() == "" || state.ai.mcpToken == "" {
		t.Fatal("desktop MCP did not start")
	}
	return &desktopSnippetMCP{t: t, state: state, hub: hub, shells: shells, host: host, other: other, path: path}
}

func (f *desktopSnippetMCP) handle(i int) string {
	f.t.Helper()
	return hubHandle(1, sessionHandle(f.state.sessions[i].ID))
}

func (f *desktopSnippetMCP) setSnippets(entries ...snippet) {
	f.t.Helper()
	f.state.snippets.list = append([]snippet(nil), entries...)
}

func (f *desktopSnippetMCP) typed(i int) string {
	f.t.Helper()
	return string(f.shells[i].typed())
}

func (f *desktopSnippetMCP) call(name, args string, answer ...bool) mcpHTTPTestResult {
	f.t.Helper()
	return f.callAtApproval(name, args, nil, answer...)
}

func (f *desktopSnippetMCP) callAtApproval(name, args string, atApproval func(), answer ...bool) mcpHTTPTestResult {
	f.t.Helper()
	if atApproval == nil {
		return mcpHTTPToolCall(f.t, f.state, f.hub.Address(), f.state.ai.mcpToken, name, args, answer...)
	}
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	type reply struct {
		result mcpHTTPTestResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		request, err := http.NewRequest(http.MethodPost, f.hub.Address(), strings.NewReader(body))
		if err != nil {
			done <- reply{err: err}
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+f.state.ai.mcpToken)
		client := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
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
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case response := <-done:
			if response.err != nil {
				f.t.Fatal(response.err)
			}
			if len(response.result.Content) == 0 {
				f.t.Fatal("MCP returned no tool result")
			}
			return response.result
		case <-ticker.C:
			f.state.Wake()
			if len(answer) > 0 && len(f.state.ai.approvals) > 0 {
				atApproval()
				f.state.aiAnswerApproval(answer[0])
				answer = answer[1:]
			}
		case <-deadline.C:
			f.t.Fatal("HTTP MCP call did not finish")
		}
	}
}

func (f *desktopSnippetMCP) text(result mcpHTTPTestResult) string {
	f.t.Helper()
	if len(result.Content) == 0 {
		f.t.Fatal("MCP returned no tool result")
	}
	return result.Content[0].Text
}

func (f *desktopSnippetMCP) roundTrip(name, args string, answer ...bool) (request, response, text string) {
	f.t.Helper()
	request = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	type reply struct {
		body []byte
		err  error
	}
	done := make(chan reply, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, f.hub.Address(), strings.NewReader(request))
		if err != nil {
			done <- reply{err: err}
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+f.state.ai.mcpToken)
		client := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := client.Do(req)
		if err != nil {
			done <- reply{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			done <- reply{err: err}
			return
		}
		if resp.StatusCode != http.StatusOK {
			done <- reply{err: fmt.Errorf("HTTP %d: %s", resp.StatusCode, body)}
			return
		}
		done <- reply{body: body}
	}()
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case got := <-done:
			if got.err != nil {
				f.t.Fatal(got.err)
			}
			response = string(got.body)
			var envelope struct {
				Result mcpHTTPTestResult `json:"result"`
			}
			if err := json.Unmarshal(got.body, &envelope); err != nil {
				f.t.Fatal(err)
			}
			if len(envelope.Result.Content) == 0 {
				f.t.Fatal("MCP returned no tool result")
			}
			text = envelope.Result.Content[0].Text
			if envelope.Result.IsError {
				f.t.Fatalf("MCP tool error: %s", text)
			}
			return request, response, text
		case <-ticker.C:
			f.state.Wake()
			if len(answer) > 0 && len(f.state.ai.approvals) > 0 {
				f.state.aiAnswerApproval(answer[0])
				answer = answer[1:]
			}
		case <-deadline.C:
			f.t.Fatal("HTTP MCP call did not finish")
		}
	}
}

func snippetMCPHasTool(catalog []tools.Spec, name string) bool {
	for _, spec := range catalog {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func TestDesktopMCPSnippetListOmitsSecretsAndObserveExecute(t *testing.T) {
	f := newDesktopSnippetMCP(t, "observe")
	f.setSnippets(snippet{
		recordID: "listed", Name: "Listed", Group: "Ops",
		Command: "echo SECRET_COMMAND {{token:SECRET_DEFAULT}}",
		Note:    "SECRET_NOTE", Run: true, Lines: true,
		Shortcut: keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'k'},
	})
	req, resp, body := f.roundTrip(mcpSnippetList, `{}`)
	t.Logf("sample snippet_list request: %s", req)
	t.Logf("sample snippet_list response: %s", resp)
	for _, secret := range []string{"SECRET_COMMAND", "SECRET_NOTE", "SECRET_DEFAULT"} {
		if strings.Contains(body, secret) {
			t.Fatalf("list leaked %s: %s", secret, body)
		}
	}
	var listed struct {
		Status   string               `json:"status"`
		Snippets []desktopSnippetView `json:"snippets"`
	}
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Status != "ok" || len(listed.Snippets) != 1 {
		t.Fatalf("list: %+v", listed)
	}
	item := listed.Snippets[0]
	if item.ID != "listed" || item.Name != "Listed" || item.Group != "Ops" || !item.Run || !item.Lines || item.Background {
		t.Fatalf("view: %+v", item)
	}
	if len(item.VariableNames) != 1 || item.VariableNames[0] != "token" {
		t.Fatalf("variable names: %+v", item.VariableNames)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(raw["snippets"], &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		for key := range row {
			switch key {
			case "id", "name", "group", "bound_host", "run", "lines", "background", "variable_names":
			default:
				t.Fatalf("unexpected list key %q in %s", key, body)
			}
		}
	}

	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["listed"]}`, f.handle(0)))
	if !result.IsError || !strings.Contains(f.text(result), "read-only") {
		t.Fatalf("observe execute: %+v", result)
	}
	if f.typed(0) != "" {
		t.Fatalf("observe typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetAskDeclineAndApprove(t *testing.T) {
	f := newDesktopSnippetMCP(t, "ask")
	f.setSnippets(
		snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true},
		snippet{recordID: "snip-b", Name: "Bravo", Command: "echo B", Run: true},
	)
	args := fmt.Sprintf(`{"session_ids":[%q,%q],"snippet_ids":["snip-a","snip-b"]}`, f.handle(0), f.handle(1))

	result := f.call(mcpSnippetExecute, args, false)
	if !result.IsError || !strings.Contains(strings.ToLower(f.text(result)), "declined") {
		t.Fatalf("decline: %+v", result)
	}
	if f.typed(0) != "" || f.typed(1) != "" || f.typed(2) != "" {
		t.Fatalf("decline typed %q %q %q", f.typed(0), f.typed(1), f.typed(2))
	}

	req, resp, body := f.roundTrip(mcpSnippetExecute, args, true)
	t.Logf("sample snippet_execute request: %s", req)
	t.Logf("sample snippet_execute response: %s", resp)
	want := "echo A\recho B\r"
	if f.typed(0) != want || f.typed(1) != want {
		t.Fatalf("approve typed %q %q", f.typed(0), f.typed(1))
	}
	if f.typed(2) != "" {
		t.Fatalf("active tab typed %q", f.typed(2))
	}
	var out struct {
		Status  string                  `json:"status"`
		Results []desktopSnippetOutcome `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != "ok" || len(out.Results) != 4 {
		t.Fatalf("results: %+v", out)
	}
	for _, row := range out.Results {
		if row.Status != "sent" || row.At == "" {
			t.Fatalf("row: %+v", row)
		}
		if strings.Contains(row.Reason, "echo") {
			t.Fatalf("result leaked command: %+v", row)
		}
	}
}

func TestDesktopMCPSnippetInterval(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true},
		snippet{recordID: "snip-b", Name: "Bravo", Command: "echo B", Run: true},
	)
	var mu sync.Mutex
	var stamps [2][]time.Time
	for i := 0; i < 2; i++ {
		i := i
		f.shells[i].onWrite = func([]byte) {
			mu.Lock()
			stamps[i] = append(stamps[i], time.Now())
			mu.Unlock()
		}
	}
	args := fmt.Sprintf(
		`{"session_ids":[%q,%q],"snippet_ids":["snip-a","snip-b"],"interval_ms":50}`,
		f.handle(0), f.handle(1),
	)
	result := f.call(mcpSnippetExecute, args)
	if result.IsError {
		t.Fatal(f.text(result))
	}
	mu.Lock()
	defer mu.Unlock()
	for i := 0; i < 2; i++ {
		if len(stamps[i]) < 2 {
			t.Fatalf("session %d writes: %v", i, stamps[i])
		}
		gap := stamps[i][len(stamps[i])-1].Sub(stamps[i][0])
		if gap < 40*time.Millisecond {
			t.Fatalf("session %d gap %s", i, gap)
		}
	}
}

func TestDesktopMCPSnippetBoundHostMismatch(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	before := len(f.state.sessions)
	f.setSnippets(snippet{
		recordID: "bound", Name: "Bound", Command: "echo bound", Run: true,
		BoundHost: f.other.CatalogID,
	})
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["bound"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if !strings.Contains(body, `"status":"skipped"`) || !strings.Contains(body, "bound") {
		t.Fatalf("bound skip: %s", body)
	}
	if f.typed(0) != "" {
		t.Fatalf("typed %q", f.typed(0))
	}
	if len(f.state.sessions) != before {
		t.Fatalf("opened a tab: %d -> %d", before, len(f.state.sessions))
	}
}

func TestDesktopMCPSnippetBoundHostInAnotherWindow(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	bound := snippet{
		recordID: "bound", Name: "Bound", Command: "echo bound", Run: true,
		BoundHost: f.other.CatalogID,
	}
	f.setSnippets(bound)
	// The other window's session has the same local handle as one in this
	// window, which is connected to a different host.
	session := desktopSnippetSessionPlan{
		handle: hubHandle(2, sessionHandle(f.state.sessions[0].ID)),
		local:  sessionHandle(f.state.sessions[0].ID),
		window: &hubWindow{id: 2, state: &State{}}, id: f.state.sessions[0].ID,
		catalogID: f.other.CatalogID,
	}
	pair := desktopSnippetPair{session: session, entry: bound, command: bound.Command}
	if command, reason := desktopSnippetApprovedCommand(f.state, pair, nil); command != bound.Command || reason != "" {
		t.Fatalf("approved command = %q, reason %q", command, reason)
	}
	if reason := desktopSnippetUnapprovedReason(f.state, session, bound, nil); reason != mcpSnippetChangedReason {
		t.Fatalf("unapproved reason = %q", reason)
	}
}

func TestDesktopMCPSnippetBackgroundAndTemplateSkip(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "bg", Name: "BG", Command: "echo bg", Run: true, Background: true},
		snippet{recordID: "tmpl", Name: "Tmpl", Command: "{{if .Ready}}echo templated{{end}}", Run: true},
	)
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["bg","tmpl"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if !strings.Contains(body, "background snippet") || !strings.Contains(body, "Go template") {
		t.Fatalf("skip reasons: %s", body)
	}
	if f.typed(0) != "" {
		t.Fatalf("typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetVariables(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "need", Name: "Need", Command: "echo {{needme}}", Run: true},
		snippet{recordID: "token", Name: "Token", Command: "echo {{token}}", Run: true},
	)
	missing := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["need"]}`, f.handle(0)))
	if missing.IsError {
		t.Fatal(f.text(missing))
	}
	if body := f.text(missing); !strings.Contains(body, `"status":"skipped"`) || !strings.Contains(body, "required variable") {
		t.Fatalf("missing var: %s", body)
	}
	if f.typed(0) != "" {
		t.Fatalf("typed %q", f.typed(0))
	}

	secret := "SUPER_SECRET_VALUE"
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["token"],"variables":{"token":%q}}`, f.handle(0), secret))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if strings.Contains(body, secret) || strings.Contains(body, "echo") {
		t.Fatalf("result leaked value: %s", body)
	}
	if f.typed(0) != "echo "+secret+"\r" {
		t.Fatalf("typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetBlocklist(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "bad", Name: "Bad", Command: "echo blocked-command", Run: true},
		snippet{recordID: "ok", Name: "OK", Command: "echo ok", Run: true},
	)
	db, err := store.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting(mcpCommandBlocklistSetting, "blocked-command"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := f.hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	f.state.Wake()
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["bad","ok"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if !strings.Contains(body, `"status":"blocked"`) || !strings.Contains(body, `"status":"sent"`) {
		t.Fatalf("blocklist: %s", body)
	}
	if f.typed(0) != "echo ok\r" {
		t.Fatalf("typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetInvalidSessions(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true})
	before := f.typed(2)
	cases := []string{
		`{"snippet_ids":["snip-a"]}`,
		`{"session_ids":[],"snippet_ids":["snip-a"]}`,
		`{"session_ids":[""],"snippet_ids":["snip-a"]}`,
		`{"session_ids":["1"],"snippet_ids":["snip-a"]}`,
		fmt.Sprintf(`{"session_ids":[%q,%q],"snippet_ids":["snip-a"]}`, f.handle(0), f.handle(0)),
	}
	for _, args := range cases {
		result := f.call(mcpSnippetExecute, args)
		if !result.IsError {
			t.Fatalf("expected error for %s: %s", args, f.text(result))
		}
		if f.typed(0) != "" || f.typed(1) != "" || f.typed(2) != before {
			t.Fatalf("fallback typed after %s: %q %q %q", args, f.typed(0), f.typed(1), f.typed(2))
		}
	}
}

func TestDesktopMCPSnippetSkipsEditedCommand(t *testing.T) {
	f := newDesktopSnippetMCP(t, "ask")
	f.setSnippets(snippet{recordID: "snip-a", Name: "Alpha", Command: "echo approved", Run: true})
	args := fmt.Sprintf(`{"session_ids":[%q],"snippet_ids":["snip-a"]}`, f.handle(0))
	result := f.callAtApproval(mcpSnippetExecute, args, func() {
		f.state.snippets.list[0].Command = "echo unapproved"
	}, true)
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if strings.Contains(body, "unapproved") || strings.Contains(body, "echo") {
		t.Fatalf("result leaked command: %s", body)
	}
	if !strings.Contains(body, `"status":"skipped"`) || !strings.Contains(body, mcpSnippetChangedReason) {
		t.Fatalf("edit skip: %s", body)
	}
	if f.typed(0) != "" || f.typed(1) != "" || f.typed(2) != "" {
		t.Fatalf("typed unapproved command %q %q %q", f.typed(0), f.typed(1), f.typed(2))
	}
}

func TestDesktopMCPSnippetSkipsEditDuringInterval(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true},
		snippet{recordID: "snip-b", Name: "Bravo", Command: "echo B", Run: true},
	)
	f.shells[0].onWrite = func(p []byte) {
		if strings.Contains(string(p), "echo A") {
			f.state.snippets.list[1].Command = "echo edited"
		}
	}
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["snip-a","snip-b"],"interval_ms":40}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	if strings.Contains(body, "edited") || strings.Contains(body, "echo") {
		t.Fatalf("result leaked command: %s", body)
	}
	if !strings.Contains(body, `"status":"sent"`) || !strings.Contains(body, `"status":"skipped"`) ||
		!strings.Contains(body, mcpSnippetChangedReason) {
		t.Fatalf("interval edit: %s", body)
	}
	if f.typed(0) != "echo A\r" {
		t.Fatalf("typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetDoesNotSendNewlyEnabledSnippet(t *testing.T) {
	f := newDesktopSnippetMCP(t, "ask")
	f.setSnippets(
		snippet{recordID: "ok", Name: "OK", Command: "echo ok", Run: true},
		snippet{recordID: "later", Name: "Later", Command: "echo later", Run: true, Background: true},
	)
	args := fmt.Sprintf(`{"session_ids":[%q],"snippet_ids":["ok","later"]}`, f.handle(0))
	result := f.callAtApproval(mcpSnippetExecute, args, func() {
		f.state.snippets.list[1].Background = false
	}, true)
	if result.IsError {
		t.Fatal(f.text(result))
	}
	body := f.text(result)
	var out struct {
		Results []desktopSnippetOutcome `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 2 {
		t.Fatalf("results: %s", body)
	}
	byID := map[string]desktopSnippetOutcome{}
	for _, row := range out.Results {
		byID[row.SnippetID] = row
	}
	if byID["ok"].Status != "sent" || byID["later"].Status != "skipped" || byID["later"].Reason != mcpSnippetChangedReason {
		t.Fatalf("newly enabled skip: %s", body)
	}
	if strings.Contains(body, "echo") {
		t.Fatalf("result leaked command: %s", body)
	}
	if f.typed(0) != "echo ok\r" {
		t.Fatalf("typed %q", f.typed(0))
	}
}

func TestDesktopMCPSnippetDoesNotBroadcast(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	workspaceID, panes := createEmptyWorkspace(t, f.state, 2)
	if err := f.state.deck.Bind(workspaceID, panes[0], layoutcore.SessionID(f.state.sessions[0].ID)); err != nil {
		t.Fatal(err)
	}
	if err := f.state.deck.Bind(workspaceID, panes[1], layoutcore.SessionID(f.state.sessions[1].ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := f.state.deck.PaneForSession(layoutcore.SessionID(f.state.sessions[0].ID)); !ok {
		t.Fatal("named session is not in a pane")
	}
	f.state.broadcastAll = true
	if !f.state.broadcasting(f.state.sessions[0].ID) {
		t.Fatal("named session is not in the window broadcast")
	}
	f.setSnippets(snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true})
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["snip-a"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	if f.typed(0) != "echo A\r" {
		t.Fatalf("named session typed %q; result %s", f.typed(0), f.text(result))
	}
	if f.typed(1) != "" {
		t.Fatalf("snippet followed broadcast into the sibling pane: %q", f.typed(1))
	}
	if f.typed(2) != "" {
		t.Fatalf("snippet typed into an unlisted session: %q", f.typed(2))
	}
	if !f.state.typed(&f.state.sessions[0], []byte("z")) || f.typed(1) != "z" {
		t.Fatalf("window broadcast was not active: sibling typed %q", f.typed(1))
	}
}

func TestDesktopMCPSnippetCatalog(t *testing.T) {
	f := newDesktopSnippetMCP(t, "observe")
	for _, mode := range []gate.Mode{gate.ModeObserve, gate.ModeAsk, gate.ModeAllowAll} {
		catalog := f.hub.catalog(mode)
		if !snippetMCPHasTool(catalog, mcpSnippetList) || !snippetMCPHasTool(catalog, mcpSnippetExecute) {
			t.Fatalf("%v desktop catalog missing snippet tools", mode)
		}
	}
	for _, spec := range tools.All() {
		if spec.Name == mcpSnippetList || spec.Name == mcpSnippetExecute {
			t.Fatalf("tools.All includes %s", spec.Name)
		}
	}
	headless := tools.Headless(tools.HeadlessOptions{
		Commands: true, WriteFiles: true, LocalFiles: true, Sudo: true, Shell: true,
		Notes: true, NoteWrites: true, Hosts: true, Forwards: true,
	})
	if snippetMCPHasTool(headless, mcpSnippetList) || snippetMCPHasTool(headless, mcpSnippetExecute) {
		t.Fatal("window-free catalog includes desktop snippet tools")
	}
}

func (f *desktopSnippetMCP) callWithWake(ctx context.Context, name, args string, onWake func()) (mcpHTTPTestResult, error) {
	f.t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	type reply struct {
		result mcpHTTPTestResult
		err    error
	}
	done := make(chan reply, 1)
	go func() {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.hub.Address(), strings.NewReader(body))
		if err != nil {
			done <- reply{err: err}
			return
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+f.state.ai.mcpToken)
		client := http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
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
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case response := <-done:
			return response.result, response.err
		case <-ticker.C:
			f.state.Wake()
			if onWake != nil {
				onWake()
			}
		case <-deadline.C:
			f.t.Fatal("HTTP MCP call did not finish")
		}
	}
}

func decodeDesktopSnippetOutcomes(t *testing.T, body string) []desktopSnippetOutcome {
	t.Helper()
	var out struct {
		Status  string                  `json:"status"`
		Results []desktopSnippetOutcome `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("unmarshal %s: %v", body, err)
	}
	if out.Status != "ok" {
		t.Fatalf("status = %q in %s", out.Status, body)
	}
	return out.Results
}

func TestDesktopMCPSnippetStopsWhenUserTypesAfterFirstItem(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{"partial input", "user"},
		{"submitted command", "ls\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDesktopSnippetMCP(t, "allow-all")
			f.setSnippets(
				snippet{recordID: "snip-a", Name: "Alpha", Command: "echo A", Run: true},
				snippet{recordID: "snip-b", Name: "Bravo", Command: "echo B", Run: true},
				snippet{recordID: "snip-c", Name: "Charlie", Command: "echo C", Run: true},
			)
			var typedUser bool
			args := fmt.Sprintf(
				`{"session_ids":[%q,%q],"snippet_ids":["snip-a","snip-b","snip-c"],"interval_ms":60}`,
				f.handle(0), f.handle(1),
			)
			result, err := f.callWithWake(t.Context(), mcpSnippetExecute, args, func() {
				if !typedUser && f.typed(0) == "echo A\r" {
					typedUser = true
					if !f.state.typed(&f.state.sessions[0], []byte(tc.input)) {
						t.Error("failed to simulate user typing")
					}
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError {
				t.Fatal(f.text(result))
			}
			if !typedUser {
				t.Fatal("user typing was never injected")
			}
			want0 := "echo A\r" + tc.input
			if got := f.typed(0); got != want0 {
				t.Fatalf("session 0 typed %q, want %q", got, want0)
			}
			if got := f.typed(1); got != "echo A\recho B\recho C\r" {
				t.Fatalf("session 1 typed %q, want full batch", got)
			}
			outcomes := decodeDesktopSnippetOutcomes(t, f.text(result))
			if len(outcomes) != 6 {
				t.Fatalf("outcomes = %+v", outcomes)
			}
			if outcomes[0].Status != "sent" {
				t.Fatalf("session 0 item 0 = %+v, want sent", outcomes[0])
			}
			for _, row := range outcomes[1:3] {
				if row.Status != "failed" || row.Reason != errDesktopUserTakeover.Error() {
					t.Fatalf("session 0 remaining item = %+v, want failed takeover", row)
				}
			}
			for _, row := range outcomes[3:6] {
				if row.Status != "sent" {
					t.Fatalf("session 1 item = %+v, want sent", row)
				}
			}
		})
	}
}

func TestDesktopMCPSnippetAllowsOwnLeftoverPendingText(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "part-1", Name: "Part 1", Command: "echo part1", Run: false},
		snippet{recordID: "part-2", Name: "Part 2", Command: " part2", Run: true},
	)
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["part-1","part-2"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	outcomes := decodeDesktopSnippetOutcomes(t, f.text(result))
	if len(outcomes) != 2 || outcomes[0].Status != "sent" || outcomes[1].Status != "sent" {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	if got := f.typed(0); got != "echo part1 part2\r" {
		t.Fatalf("typed = %q, want %q", got, "echo part1 part2\r")
	}
}

func TestDesktopMCPSnippetMultiLineThenNextItemInOrder(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "multi", Name: "Multi", Command: "echo L1\necho L2\necho L3", Run: true, Lines: true},
		snippet{recordID: "after", Name: "After", Command: "echo AFTER", Run: true},
	)
	var mu sync.Mutex
	var writes []string
	f.shells[0].onWrite = func(p []byte) {
		mu.Lock()
		writes = append(writes, string(p))
		mu.Unlock()
	}
	// Default interval (interval_ms omitted / 0).
	result := f.call(mcpSnippetExecute, fmt.Sprintf(
		`{"session_ids":[%q],"snippet_ids":["multi","after"]}`, f.handle(0)))
	if result.IsError {
		t.Fatal(f.text(result))
	}
	outcomes := decodeDesktopSnippetOutcomes(t, f.text(result))
	if len(outcomes) != 2 || outcomes[0].Status != "sent" || outcomes[1].Status != "sent" {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	want := "echo L1\recho L2\recho L3\recho AFTER\r"
	if got := f.typed(0); got != want {
		t.Fatalf("typed = %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(writes, "|"); got != "echo L1\r|echo L2\r|echo L3\r|echo AFTER\r" {
		t.Fatalf("write order = %q", got)
	}
}

func TestDesktopMCPSnippetMultiLineQueueFailureOrCancelReportsFailed(t *testing.T) {
	cases := []struct {
		name      string
		wantTyped string
		setup     func(t *testing.T, f *desktopSnippetMCP) func()
	}{
		{
			name:      "fails after first line",
			wantTyped: "echo L1\r",
			setup: func(_ *testing.T, f *desktopSnippetMCP) func() {
				f.shells[0].onWrite = func(p []byte) {
					if strings.Contains(string(p), "echo L1") {
						f.shells[0].refuse = true
					}
				}
				return nil
			},
		},
		{
			name:      "cancelled after first line",
			wantTyped: "echo L1\r",
			setup: func(_ *testing.T, f *desktopSnippetMCP) func() {
				cancelled := false
				return func() {
					if !cancelled && f.state.sessions[0].term.pasteQueue.active {
						cancelled = true
						f.state.cancelPasteQueue(f.state.sessions[0].term)
					}
				}
			},
		},
		{
			name:      "user takes over midway",
			wantTyped: "echo L1\ru",
			setup: func(t *testing.T, f *desktopSnippetMCP) func() {
				typed := false
				return func() {
					if !typed && f.state.sessions[0].term.pasteQueue.active {
						typed = true
						if !f.state.typed(&f.state.sessions[0], []byte("u")) {
							t.Error("failed to inject user key")
						}
					}
				}
			},
		},
		{
			name:      "session closes midway",
			wantTyped: "echo L1\r",
			setup: func(_ *testing.T, f *desktopSnippetMCP) func() {
				closed := false
				return func() {
					if !closed && len(f.state.sessions) > 0 && f.state.sessions[0].term.pasteQueue.active {
						closed = true
						f.state.closeSession(f.state.sessions[0].ID)
					}
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDesktopSnippetMCP(t, "allow-all")
			f.setSnippets(
				snippet{recordID: "multi", Name: "Multi", Command: "echo L1\necho L2\necho L3", Run: true, Lines: true},
				snippet{recordID: "after", Name: "After", Command: "echo AFTER", Run: true},
			)
			onWake := tc.setup(t, f)
			args := fmt.Sprintf(`{"session_ids":[%q],"snippet_ids":["multi","after"]}`, f.handle(0))
			result, err := f.callWithWake(t.Context(), mcpSnippetExecute, args, onWake)
			if err != nil {
				t.Fatal(err)
			}
			if result.IsError {
				t.Fatal(f.text(result))
			}
			outcomes := decodeDesktopSnippetOutcomes(t, f.text(result))
			if len(outcomes) != 2 {
				t.Fatalf("outcomes = %+v", outcomes)
			}
			for i, row := range outcomes {
				if row.Status != "failed" || row.Reason == "" {
					t.Fatalf("item %d = %+v, want failed with reason", i, row)
				}
			}
			if got := f.typed(0); got != tc.wantTyped {
				t.Fatalf("typed = %q, want %q", got, tc.wantTyped)
			}
		})
	}
}

func TestDesktopMCPSnippetMultiLineContextCancelStopsPasteQueue(t *testing.T) {
	f := newDesktopSnippetMCP(t, "allow-all")
	f.setSnippets(
		snippet{recordID: "multi", Name: "Multi", Command: "echo L1\necho L2", Run: true, Lines: true},
		snippet{recordID: "after", Name: "After", Command: "echo AFTER", Run: true},
	)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	args := fmt.Sprintf(`{"session_ids":[%q],"snippet_ids":["multi","after"]}`, f.handle(0))
	cancelled := false
	_, err := f.callWithWake(ctx, mcpSnippetExecute, args, func() {
		if !cancelled && f.state.sessions[0].term.pasteQueue.active {
			cancelled = true
			cancel()
		}
	})
	if err == nil {
		t.Fatal("expected HTTP call to stop on context cancellation")
	}
	if !cancelled {
		t.Fatal("paste queue never became active before cancel")
	}
	deadline := time.Now().Add(time.Second)
	for f.state.sessions[0].term.pasteQueue.active && time.Now().Before(deadline) {
		f.state.Wake()
		time.Sleep(time.Millisecond)
	}
	if f.state.sessions[0].term.pasteQueue.active {
		t.Fatal("paste queue remained active after context cancellation")
	}
	if got := f.typed(0); got != "echo L1\r" {
		t.Fatalf("typed after cancel = %q, want %q", got, "echo L1\r")
	}
}
