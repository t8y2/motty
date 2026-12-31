package workbench

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/configstore"
	"motty/internal/vault"
)

func TestWebMCPAccessAndApprovals(t *testing.T) {
	world := newAgentWorld(t)
	// A desktop profile by itself must grant nothing to the Web service.
	saveAgentState(t, world, true)
	keys := vault.FileKeystore{Path: filepath.Join(world.dir, "vault.key")}
	// Use a fresh file vault, as in the image.
	secrets, err := vault.Open(filepath.Join(world.dir, "web-vault.json"), keys)
	if err != nil {
		t.Fatal(err)
	}
	if err = secrets.Set(hostSecretName("host_web", hostPasswordPart), "pw"); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(world.dir, "web-vault.json"), world.options.VaultPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	set := func(k, v string) {
		t.Helper()
		if err := db.SetSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	set("ai.mcp.token", mcp.GenerateToken())
	set("ai.mcp.enabled", "on")
	set("ai.mcp.mode", "allow-all")
	set(desktopTransferRootSetting, world.dir)
	config, err := configstore.Open(world.options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer config.Close()
	grants := configstore.WebGrants{Hosts: []string{"host_web"}}
	grant := func(on bool) error {
		change := &configstore.WebGrantsChange{After: grants}
		if !on {
			change.Before, change.After = change.After, change.Before
		}
		_, err := config.Commit(configstore.ChangeDocument{Grants: change}.Change())
		return err
	}
	prompts := make(chan gate.Request, 4)
	decisions := make(chan bool, 4)
	web := NewWebMCP(world.dir, db, func(ctx context.Context, r gate.Request) (bool, string, error) {
		prompts <- r
		select {
		case yes := <-decisions:
			return yes, "", nil
		case <-ctx.Done():
			return false, "", ctx.Err()
		}
	})
	defer web.Close()
	token := mcp.GenerateToken()
	call := func(method, params string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "https://relay.example/mcp", strings.NewReader(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		web.ServeHTTP(w, r)
		if w.Code != status {
			t.Errorf("%s: HTTP %d, want %d: %s", method, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	const list = `{"name":"list_hosts","arguments":{}}`
	const run = `{"name":"terminal_exec","arguments":{"command":"echo hello"}}`
	const write = `{"name":"terminal_exec","arguments":{"command":"touch /tmp/test-motty"}}`
	call("tools/list", "{}", 404)
	if ok, err := db.CompareAndSwapSetting(webTokenSetting, "", token); err != nil || !ok {
		t.Fatalf("enable: %v %v", ok, err)
	}
	if got := call("tools/call", list, 200); strings.Contains(got, "host_web") {
		t.Fatal("inherited desktop grant")
	}
	if err := grant(true); err != nil {
		t.Fatal(err)
	}
	if got := call("tools/call", list, 200); !strings.Contains(got, "host_web") {
		t.Fatal(got)
	}
	if got := call("tools/list", "{}", 200); strings.Contains(got, "terminal_exec") || strings.Contains(got, "settings_search") {
		t.Fatal("read-only scope escaped")
	}
	call("tools/call", run, 200)
	if len(world.server.ran()) > 0 {
		t.Fatal("read-only ran command")
	}
	set(webModeSetting, "ask")
	if got := call("tools/call", run, 200); !strings.Contains(got, `"exit_code":0`) {
		t.Fatal(got)
	}
	decisions <- false
	if got := call("tools/call", write, 200); !strings.Contains(got, "declined") {
		t.Fatal(got)
	}
	if req := <-prompts; !strings.Contains(req.SessionLabel, "ops@127.0.0.1") || req.Summary != "touch /tmp/test-motty" {
		t.Fatalf("wrong target %+v", req)
	}
	done := make(chan string, 1)
	go func() { done <- call("tools/call", write, 200) }()
	select {
	case <-prompts:
	case result := <-done:
		t.Fatal(result)
	case <-time.After(5 * time.Second):
		t.Fatal("missing approval")
	}
	if err := grant(false); err != nil {
		t.Fatal(err)
	}
	decisions <- true
	if got := <-done; !strings.Contains(got, `"isError":true`) {
		t.Fatal(got)
	}
	if slices.Contains(world.server.ran(), "touch /tmp/test-motty") {
		t.Fatal("ran a refused or revoked command")
	}
	if err := grant(true); err != nil {
		t.Fatal(err)
	}
	decisions <- true
	call("tools/call", write, 200)
	if !slices.Contains(world.server.ran(), "touch /tmp/test-motty") {
		t.Fatal("approved command was not sent")
	}
	const blocked = `{"name":"terminal_exec","arguments":{"command":"touch blocked-by-web-rule"}}`
	go func() { done <- call("tools/call", blocked, 200) }()
	select {
	case <-prompts:
	case result := <-done:
		t.Fatal(result)
	case <-time.After(5 * time.Second):
		t.Fatal("missing approval")
	}
	set(mcpCommandBlocklistSetting, "blocked-by-web-rule")
	decisions <- true
	if got := <-done; !strings.Contains(got, gate.ErrCommandBlocked.Error()) {
		t.Fatal(got)
	}
	set(webModeSetting, "allow-all")
	if got := call("tools/call", blocked, 200); !strings.Contains(got, gate.ErrCommandBlocked.Error()) {
		t.Fatal(got)
	}
	if slices.Contains(world.server.ran(), "touch blocked-by-web-rule") {
		t.Fatal("a blocked command reached SSH")
	}
	got := call("tools/list", "{}", 200)
	for _, name := range []string{"note_query", "host_edit", "settings_set", "sftp_upload", "terminal_shell_open", "terminal_sudo_exec"} {
		if strings.Contains(got, name) {
			t.Fatal("unexpected tool", name)
		}
	}
	if ok, err := db.CompareAndSwapSetting(webTokenSetting, token, mcp.GenerateToken()); err != nil || !ok {
		t.Fatalf("rotate: %v %v", ok, err)
	}
	call("tools/list", "{}", 401)
	set(webTokenSetting, "off")
	if ok, err := db.CompareAndSwapSetting(webTokenSetting, token, mcp.GenerateToken()); err != nil || ok {
		t.Fatalf("stale tab reset: %v %v", ok, err)
	}
	call("tools/list", "{}", 404)
	if ok, err := db.CompareAndSwapSetting(webTokenSetting, "off", token); err != nil || !ok {
		t.Fatalf("re-enable: %v %v", ok, err)
	}
	call("tools/list", "{}", 200)
}
