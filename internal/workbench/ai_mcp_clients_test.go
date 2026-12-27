package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func TestHTTPAgentClients(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	w.server.commandHandler = func(ch ssh.Channel, cmd string, _ <-chan struct{}) {
		defer ch.Close()
		if strings.HasPrefix(cmd, "sudo -S ") {
			io.WriteString(ch.Stderr(), "motty-sudo-ready:")
			io.WriteString(ch, "sudo-ok\n")
		}
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	}
	w.server.shellHandler = func(ch ssh.Channel) {
		reader := bufio.NewReader(ch)
		for i := 1; ; i++ {
			line, err := reader.ReadString('\r')
			if err != nil {
				return
			}
			fmt.Fprintf(ch, "%d %s\n", i, strings.TrimSuffix(line, "\r"))
		}
	}
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	set := func(key, value string) {
		t.Helper()
		if err := db.SetSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	set("ai.mcp.enabled", "on")
	set("ai.mcp.mode", AgentModeAllowAll)
	set(agentModeSetting, AgentModeReadOnly)
	hub := NewAIHub(w.options.AIDatabasePath)
	defer hub.Close()
	state := newTestState(t, Options{StatePath: w.options.StatePath, KnownHostsPath: w.options.KnownHostsPath, AIStorePath: w.options.AIDatabasePath, Keystore: w.keys})
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	issue := func(name string, opts AgentOptions) string {
		t.Helper()
		token, err := ConfigureHTTPClient(opts, name, false)
		if err != nil {
			t.Fatal(err)
		}
		record, _, err := db.Setting(httpClientPrefix + name)
		if err != nil || strings.Contains(record, token) {
			t.Fatal("client token was not stored as a verifier")
		}
		return token
	}
	ops := w.options
	ops.HostSelectors = []string{"web"}
	ops.AllowShell = true
	ops.SudoNoPassword = true
	ops.AccessLimit = AgentModeAllowAll
	if _, err := ConfigureHTTPClient(w.options, "unscoped", false); err == nil {
		t.Fatal("granted HTTP access without --host")
	}
	opsToken := issue("ops", ops)
	read := w.options
	read.HostSelectors = []string{"host_web"}
	read.AllowedTools = []string{tools.NameListHosts}
	readToken := issue("monitor", read)
	// The final reconfiguration restarts the server on the same address.
	// Keep the next POST from reusing a connection to the previous server.
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	request := func(token, sid, method, params string, want int) (string, string) {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
		req, err := http.NewRequest(http.MethodPost, hub.Address(), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("HTTP %d: %s (%v)", resp.StatusCode, data, err)
		}
		return resp.Header.Get("Mcp-Session-Id"), string(data)
	}
	init := `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"same-name","version":"1"}}`
	sid, _ := request(opsToken, "", "initialize", init, 200)
	if sid == "" {
		t.Fatal("no MCP session")
	}
	request(readToken, sid, "tools/list", "{}", 404)
	request(hub.token, sid, "tools/list", "{}", 404)
	request(opsToken+"x", "", "tools/list", "{}", 401)
	_, list := request(readToken, "", "tools/list", "{}", 200)
	if !strings.Contains(list, "list_hosts") || strings.Contains(list, "terminal_") {
		t.Fatalf("unexpected read tools: %s", list)
	}
	_, denied := request(readToken, "", "tools/call", `{"name":"terminal_sudo_exec","arguments":{"command":"id"}}`, 200)
	if !strings.Contains(denied, `"error"`) && !strings.Contains(denied, `"isError":true`) {
		t.Fatal("unlisted tool accepted")
	}
	_, list = request(hub.token, "", "tools/list", "{}", 200)
	for _, name := range []string{"terminal_sudo_exec", "terminal_shell_open", "terminal_shell_send", "terminal_send", "terminal_poll", "terminal_stop"} {
		if strings.Count(list, `"name":"`+name+`"`) != 1 {
			t.Fatalf("desktop catalog must contain %s once", name)
		}
	}
	call := func(name, args string) string {
		t.Helper()
		_, out := request(opsToken, sid, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args), 200)
		if strings.Contains(out, `"isError":true`) || strings.Contains(out, `"error":{`) {
			t.Fatal(out)
		}
		return out
	}
	if !strings.Contains(call("terminal_sudo_exec", `{"command":"id"}`), "sudo-ok") {
		t.Fatal("sudo failed")
	}
	open := func() string {
		t.Helper()
		var reply struct {
			Result struct {
				Structured struct {
					ID string `json:"job_id"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(call("terminal_shell_open", "{}")), &reply); err != nil || reply.Result.Structured.ID == "" {
			t.Fatal("missing shell ID")
		}
		return reply.Result.Structured.ID
	}
	// The main token uses the same saved hosts without issuing a client token.
	namedToken, namedSession := opsToken, sid
	opsToken = hub.token
	sid, _ = request(opsToken, "", "initialize", init, 200)
	if !strings.Contains(call("terminal_sudo_exec", `{"session":"host_web","command":"id"}`), "sudo-ok") {
		t.Fatal("desktop sudo failed")
	}
	id := open()
	other, _ := request(opsToken, "", "initialize", init, 200)
	poll := fmt.Sprintf(`{"name":"terminal_poll","arguments":{"job_id":%q}}`, id)
	for _, owner := range []struct{ token, sid string }{{opsToken, other}, {namedToken, namedSession}} {
		_, denied := request(owner.token, owner.sid, "tools/call", poll, 200)
		if !strings.Contains(denied, `"isError":true`) {
			t.Fatal("another client read the desktop shell")
		}
	}
	call("terminal_shell_send", fmt.Sprintf(`{"job_id":%q,"data":"desktop","enter":true}`, id))
	desktopJob := fmt.Sprintf(`{"job_id":%q}`, id)
	until := time.Now().Add(2 * time.Second)
	for !strings.Contains(call("terminal_poll", desktopJob), "1 desktop") {
		if time.Now().After(until) {
			t.Fatal("desktop shell output missing")
		}
		time.Sleep(time.Millisecond)
	}
	call("terminal_stop", desktopJob)
	revokedID := open()
	revoked := hub.clients.active[desktopHTTPClient].backend.findJob(revokedID)
	saveAgentState(t, w, false)
	_, denied = request(opsToken, sid, "tools/call", `{"name":"terminal_sudo_exec","arguments":{"session":"host_web","command":"id"}}`, 200)
	if !strings.Contains(denied, `"isError":true`) {
		t.Fatal("desktop sudo accepted a revoked host")
	}
	select {
	case <-revoked.done:
	case <-time.After(time.Second):
		t.Fatal("desktop shell survived host revocation")
	}
	saveAgentState(t, w, true)
	desktopID := open()
	desktopSession := sid
	opsToken, sid = namedToken, namedSession
	id = open()
	for _, word := range []string{"one", "two"} {
		call("terminal_shell_send", fmt.Sprintf(`{"job_id":%q,"data":%q,"enter":true}`, id, word))
	}
	job := fmt.Sprintf(`{"job_id":%q}`, id)
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(call("terminal_poll", job), "2 two") {
		if time.Now().After(deadline) {
			t.Fatal("no second shell response")
		}
		time.Sleep(time.Millisecond)
	}
	// The independent stdio service uses its own access level while HTTP is active.
	stdio := serveAgent(t, w.options, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(stdio[2], "list_hosts") || strings.Contains(stdio[2], "terminal_shell_open") {
		t.Fatal("unexpected stdio tools")
	}
	var out strings.Builder
	if err := mcp.Bridge(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`+"\n"), &out, hub.Address(), opsToken, client); err != nil || !strings.Contains(out.String(), "terminal_shell_open") {
		t.Fatalf("bridge: %v %s", err, out.String())
	}
	call("terminal_stop", job)
	id = open()
	active := hub.clients.active["ops"].backend.findJob(id)
	desktopActive := hub.clients.active[desktopHTTPClient].backend.findJob(desktopID)
	set("ai.mcp.mode", AgentModeReadOnly)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-desktopActive.done:
	case <-time.After(time.Second):
		t.Fatal("desktop shell survived downgrade")
	}
	_, list = request(hub.token, desktopSession, "tools/list", "{}", 200)
	if strings.Contains(list, "terminal_shell_open") || strings.Contains(list, "terminal_sudo_exec") {
		t.Fatal("desktop tools still visible after downgrade")
	}
	_, list = request(opsToken, sid, "tools/list", "{}", 200)
	if strings.Contains(list, "terminal_shell_open") {
		t.Fatal("shell visible after downgrade")
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("shell survived access downgrade")
	}
	set("ai.mcp.mode", AgentModeAllowAll)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	id = open()
	active = hub.clients.active["ops"].backend.findJob(id)
	if _, err := ConfigureHTTPClient(w.options, "ops", true); err != nil {
		t.Fatal(err)
	}
	request(opsToken, sid, "tools/list", "{}", 401)
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("shell survived revocation")
	}
	request(readToken, "", "tools/list", "{}", 200)
	opsToken = issue("ops", ops)
	sid, _ = request(opsToken, "", "initialize", init, 200)
	id = open()
	active = hub.clients.active["ops"].backend.findJob(id)
	hub.Remove(state)
	request(opsToken, sid, "tools/list", "{}", 503)
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("shell survived the last window closing")
	}
	hub.Add(state, nil)
	request(opsToken, sid, "tools/list", "{}", 404)
	replacement := issue("monitor", read)
	request(readToken, "", "tools/list", "{}", 401)
	request(replacement, "", "tools/list", "{}", 200)
	set("ai.mcp.token", mcp.GenerateToken())
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	request(replacement, "", "tools/list", "{}", 401)
}

func TestHTTPAgentClientResolverReportsTemporaryUnavailable(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	set := func(key, value string) {
		t.Helper()
		if err := db.SetSetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	set("ai.mcp.enabled", "on")
	set("ai.mcp.mode", AgentModeAllowAll)
	hub := NewAIHub(w.options.AIDatabasePath)
	defer hub.Close()
	state := newTestState(t, Options{
		StatePath: w.options.StatePath, KnownHostsPath: w.options.KnownHostsPath,
		AIStorePath: w.options.AIDatabasePath, Keystore: w.keys,
	})
	hub.Add(state, nil)
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}

	options := w.options
	options.AllHosts = true
	options.AccessLimit = AgentModeReadOnly
	token, err := ConfigureHTTPClient(options, "resolver", false)
	if err != nil {
		t.Fatal(err)
	}
	resolution := hub.clients.resolveClient(token)
	if !resolution.Valid || resolution.Unavailable || resolution.Server == nil {
		t.Fatalf("available client resolution = %#v", resolution)
	}
	if resolution := hub.clients.resolveClient(token + "x"); resolution.Valid {
		t.Fatalf("invalid client token resolved as %#v", resolution)
	}

	state.appProtection = &applicationProtection{}
	state.appProtection.locked.Store(true)
	resolution = hub.clients.resolveClient(token)
	if !resolution.Valid || !resolution.Unavailable || resolution.Server != nil {
		t.Fatalf("locked application resolution = %#v", resolution)
	}
	state.appProtection.locked.Store(false)

	hub.Remove(state)
	resolution = hub.clients.resolveClient(token)
	if !resolution.Valid || !resolution.Unavailable || resolution.Server != nil {
		t.Fatalf("client without a window resolution = %#v", resolution)
	}

	if _, err := ConfigureHTTPClient(options, "resolver", true); err != nil {
		t.Fatal(err)
	}
	if resolution := hub.clients.resolveClient(token); resolution.Valid {
		t.Fatalf("revoked client resolved as %#v", resolution)
	}
}
