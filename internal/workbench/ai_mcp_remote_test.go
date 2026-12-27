package workbench

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
)

func TestAllowRemoteMasterSettingDefaultsOffAndReadsOn(t *testing.T) {
	if settings := decodeAISettings(nil); settings.allowRemoteMaster {
		t.Fatal("remote desktop master-token access must default to off")
	}
	if settings := decodeAISettings(map[string]string{"ai.mcp.allow_remote_master": "on"}); !settings.allowRemoteMaster {
		t.Fatal("remote desktop master-token setting was not read")
	}
	if settings := decodeAISettings(map[string]string{"ai.mcp.remote_host": "192.168.1.10"}); settings.mcpRemoteHost != "192.168.1.10" {
		t.Fatalf("remote host setting = %q", settings.mcpRemoteHost)
	}
	if settings := decodeAISettings(map[string]string{"ai.mcp.remote_host": "127.0.0.1"}); settings.mcpRemoteHost != "" {
		t.Fatalf("loopback should not be accepted as a remote host choice: %q", settings.mcpRemoteHost)
	}
}

func TestAIMCPConfigUsesRemoteMasterOnlyWhenEnabled(t *testing.T) {
	state := &State{}
	state.ai.settings.mcpEnabled = true
	state.ai.mcpAddr = "127.0.0.1:17890"
	state.ai.mcpRemoteAddr = "192.168.1.10:17890"
	state.ai.mcpToken = mcp.GenerateToken()
	if got := state.aiMCPConfigURL(); got != state.aiMCPURL() || !state.aiMCPConfigReady() {
		t.Fatalf("default config URL = %q, local %q, ready %v; want local and ready", got, state.aiMCPURL(), state.aiMCPConfigReady())
	}
	if got := state.aiMCPConfigPreviewURL(); got != state.aiMCPRemoteURL() || state.aiMCPConfigPreviewCopyReady() {
		t.Fatalf("default remote preview = %q, copy-ready %v; want selected remote URL and a named-token template", got, state.aiMCPConfigPreviewCopyReady())
	}
	state.ai.settings.allowRemoteMaster = true
	if got := state.aiMCPConfigURL(); got != state.aiMCPRemoteURL() || !state.aiMCPConfigReady() {
		t.Fatalf("enabled config URL = %q, remote %q, ready %v; want remote and ready", got, state.aiMCPRemoteURL(), state.aiMCPConfigReady())
	}
	if !state.aiMCPConfigPreviewCopyReady() {
		t.Fatal("enabled remote master access should use the selected address with the master-token configuration")
	}

	state.ai.mcpAddr = ""
	state.ai.settings.allowRemoteMaster = false
	if state.aiMCPConfigReady() {
		t.Fatal("remote endpoint without an available local master endpoint must not be exported while the setting is off")
	}
	if !state.aiMCPConfigPreviewReady() || state.aiMCPConfigPreviewURL() != state.aiMCPRemoteURL() {
		t.Fatalf("remote endpoint preview = %q, ready %v; want a remote named-client preview", state.aiMCPConfigPreviewURL(), state.aiMCPConfigPreviewReady())
	}
	state.ai.settings.allowRemoteMaster = true
	if !state.aiMCPConfigReady() || state.aiMCPConfigURL() != state.aiMCPRemoteURL() {
		t.Fatal("enabled remote master access should allow the remote endpoint configuration")
	}
	state.ai.settings.allowRemoteMaster = false
	state.ai.mcpAddr = "127.0.0.1:17890"
	state.ai.mcpRemoteAddr = "127.0.0.1:17890"
	if !state.aiMCPConfigPreviewCopyReady() {
		t.Fatal("loopback fallback should keep the local master-token configuration available")
	}
}

func TestAIMCPRemoteMasterSettingConfirmsAndPersists(t *testing.T) {
	dir := t.TempDir()
	state := newTestState(t, Options{
		StatePath: filepath.Join(dir, "config.db"), KnownHostsPath: filepath.Join(dir, "known_hosts"),
		AIStorePath: filepath.Join(dir, "ai.db"),
	})
	state.activeSection = sectionSettings
	state.selectSettingsCategory(settingsMCP)
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	db := state.ai.store
	setting := func() (string, bool) {
		t.Helper()
		value, ok, err := db.Setting("ai.mcp.allow_remote_master")
		if err != nil {
			t.Fatal(err)
		}
		return value, ok
	}
	if state.ai.settings.allowRemoteMaster {
		t.Fatal("remote master-token access should be disabled by default")
	}
	if _, exists := setting(); exists {
		t.Fatal("default-off setting should not need a database record")
	}

	state.aiSettingsClick(hitAISetMCPRemoteMaster)
	if state.ai.cfg.dialog != aiDialogMCPRemoteMaster {
		t.Fatalf("opening the remote master switch set dialog %v, want confirmation", state.ai.cfg.dialog)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	var texts []string
	for _, painted := range canvas.Texts() {
		texts = append(texts, painted.Value)
	}
	messages := state.messages.AISettings
	if !contains(texts, messages.MCPRemoteMasterTitle) || !contains(texts, messages.MCPRemoteMasterConfirm) {
		t.Fatalf("remote master confirmation did not paint its title and action: %q", texts)
	}
	state.aiSettingsClick(hitAISetConfirmCancel)
	if state.ai.settings.allowRemoteMaster || state.ai.cfg.dialog != aiDialogNone {
		t.Fatal("canceling remote master confirmation changed the setting")
	}
	if _, exists := setting(); exists {
		t.Fatal("canceling remote master confirmation wrote the setting")
	}

	state.aiSettingsClick(hitAISetMCPRemoteMaster)
	state.aiSettingsClick(hitAISetConfirmAction)
	if !state.ai.settings.allowRemoteMaster {
		t.Fatal("confirming remote master access did not update live settings")
	}
	if value, exists := setting(); !exists || value != "on" {
		t.Fatalf("persisted setting = %q, exists %v; want on", value, exists)
	}

	state.aiSettingsClick(hitAISetMCPRemoteMaster)
	if state.ai.settings.allowRemoteMaster {
		t.Fatal("turning remote master access off did not update live settings")
	}
	if value, exists := setting(); !exists || value != "off" {
		t.Fatalf("persisted setting = %q, exists %v; want off", value, exists)
	}
}

func TestMCPRemoteHostAndLocalEndpointURL(t *testing.T) {
	// Local endpoint keeps wildcard binds on loopback so master-token clients work,
	// and returns "" for explicit non-loopback single-NIC IPs that cannot accept the master token.
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("0.0.0.0"), Port: 17890}); got != "http://127.0.0.1:17890/mcp" {
		t.Fatalf("0.0.0.0 local URL = %q, want http://127.0.0.1:17890/mcp", got)
	}
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("::"), Port: 17890}); got != "http://[::1]:17890/mcp" {
		t.Fatalf(":: local URL = %q, want http://[::1]:17890/mcp", got)
	}
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 17890}); got != "http://127.0.0.1:17890/mcp" {
		t.Fatalf("127.0.0.1 local URL = %q, want http://127.0.0.1:17890/mcp", got)
	}
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("::1"), Port: 17890}); got != "http://[::1]:17890/mcp" {
		t.Fatalf("::1 local URL = %q, want http://[::1]:17890/mcp", got)
	}
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("192.168.50.12"), Port: 17890}); got != "" {
		t.Fatalf("specific non-loopback local URL = %q, want empty", got)
	}
	if got := mcpLocalEndpointURL(&net.TCPAddr{IP: net.ParseIP("fd00::12"), Port: 17890}); got != "" {
		t.Fatalf("specific non-loopback IPv6 local URL = %q, want empty", got)
	}
	if got := mcpRemoteEndpointURL(&net.TCPAddr{IP: net.ParseIP("192.168.50.12"), Port: 17890}, ""); got != "http://192.168.50.12:17890/mcp" {
		t.Fatalf("specific non-loopback remote URL = %q, want http://192.168.50.12:17890/mcp", got)
	}

	// Remote host resolves 0.0.0.0 to LAN IPv4 (fallback 127.0.0.1).
	got := mcpRemoteHost(net.ParseIP("0.0.0.0"), "", func() []net.IP {
		return []net.IP{
			net.ParseIP("127.0.0.1"),
			net.ParseIP("169.254.1.2"),
			net.ParseIP("fe80::1"),
			net.ParseIP("192.168.50.12"),
		}
	})
	if got != "192.168.50.12" {
		t.Fatalf("got %q, want 192.168.50.12", got)
	}
	choices := mcpRemoteHostChoices(net.ParseIP("0.0.0.0"), func() []net.IP {
		return []net.IP{
			net.ParseIP("10.0.0.12"), net.ParseIP("192.168.50.12"),
			net.ParseIP("169.254.1.2"), net.ParseIP("fe80::1"),
			net.ParseIP("192.168.50.12"), net.ParseIP("2001:db8::12"),
		}
	})
	if !slices.Equal(choices, []string{"10.0.0.12", "192.168.50.12"}) {
		t.Fatalf("IPv4 wildcard choices = %v, want all distinct non-link-local IPv4 addresses", choices)
	}
	if selected := mcpRemoteHost(net.ParseIP("0.0.0.0"), "192.168.50.12", func() []net.IP {
		t.Fatal("a valid saved address should not enumerate interfaces again")
		return nil
	}); selected != "192.168.50.12" {
		t.Fatalf("selected remote IPv4 = %q", selected)
	}
	if fb4 := mcpRemoteHost(net.ParseIP("0.0.0.0"), "", func() []net.IP {
		return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("169.254.10.20")}
	}); fb4 != "127.0.0.1" {
		t.Fatalf("0.0.0.0 fallback got %q, want 127.0.0.1", fb4)
	}

	// IPv6 wildcard :: prefers LAN IPv4, then non-loopback IPv6, then ::1 (never 127.0.0.1).
	if v6 := mcpRemoteHost(net.ParseIP("::"), "", func() []net.IP {
		return []net.IP{net.ParseIP("fe80::1"), net.ParseIP("2001:db8::9"), net.ParseIP("fd00::42")}
	}); v6 != "fd00::42" {
		t.Fatalf(":: IPv6-only got %q, want fd00::42", v6)
	}
	if choices := mcpRemoteHostChoices(net.ParseIP("::"), func() []net.IP {
		return []net.IP{net.ParseIP("10.0.0.12"), net.ParseIP("fd00::42"), net.ParseIP("fe80::1")}
	}); !slices.Equal(choices, []string{"10.0.0.12", "fd00::42"}) {
		t.Fatalf("IPv6 wildcard choices = %v, want all routable interface families", choices)
	}
	if fb6 := mcpRemoteHost(net.ParseIP("::"), "", func() []net.IP {
		return []net.IP{net.ParseIP("::1"), net.ParseIP("fe80::1")}
	}); fb6 != "::1" {
		t.Fatalf(":: fallback got %q, want ::1", fb6)
	}

	// Explicit IP returns itself.
	if explicit := mcpRemoteHost(net.ParseIP("127.0.0.1"), "", func() []net.IP {
		return []net.IP{net.ParseIP("192.168.50.12")}
	}); explicit != "127.0.0.1" {
		t.Fatalf("explicit got %q, want 127.0.0.1", explicit)
	}

}

func TestAIHubListenZeroReplacesDisplayURLAndReconfigures(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.listen_host", "0.0.0.0"); err != nil {
		t.Fatal(err)
	}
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
	addr := hub.Address()
	if !strings.HasPrefix(addr, "http://127.0.0.1:") || !strings.HasSuffix(addr, mcp.Path) {
		t.Fatalf("master-token local URL on 0.0.0.0 must stay loopback, got %q", addr)
	}
	remoteAddr := hub.RemoteAddress()
	if remoteAddr == "" || strings.Contains(remoteAddr, "0.0.0.0") || strings.Contains(remoteAddr, "[::]") {
		t.Fatalf("remote URL must not expose unspecified IP: %q", remoteAddr)
	}
	remoteChoices := mcpRemoteHostChoices(net.ParseIP("0.0.0.0"), localInterfaceIPs)
	if len(remoteChoices) > 0 {
		selected := remoteChoices[len(remoteChoices)-1]
		firstServer := hub.server
		if err := db.SetSetting("ai.mcp.remote_host", selected); err != nil {
			t.Fatal(err)
		}
		if err := hub.Reconfigure(); err != nil {
			t.Fatal(err)
		}
		if hub.server != firstServer {
			t.Fatal("changing the advertised remote IP restarted the MCP listener")
		}
		want := mcpRemoteEndpointURL(&net.TCPAddr{IP: net.ParseIP("0.0.0.0"), Port: hub.port}, selected)
		if got := hub.RemoteAddress(); got != want {
			t.Fatalf("selected remote address = %q, want %q", got, want)
		}
	}

	// End-to-end: connecting directly to hub.Address() with the master token returns 200.
	pingBody := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	req, err := http.NewRequest(http.MethodPost, addr, strings.NewReader(pingBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+hub.token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local master-token call to %s returned %d, want 200", addr, resp.StatusCode)
	}

	// Non-loopback RemoteAddr with master token returns 403; with named --all-hosts token returns 200.
	opts := w.options
	opts.AllHosts = true
	opts.AccessLimit = AgentModeAllowAll
	namedToken, err := ConfigureHTTPClient(opts, "lanclient", false)
	if err != nil {
		t.Fatal(err)
	}
	sendRemote := func(token string) int {
		r := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:17890"+mcp.Path, strings.NewReader(pingBody))
		r.Host = "192.168.1.10:17890"
		r.RemoteAddr = "192.168.1.50:54321"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		hub.server.Handler().ServeHTTP(rec, r)
		return rec.Code
	}
	if code := sendRemote(hub.token); code != http.StatusForbidden {
		t.Fatalf("remote master-token call returned %d, want 403", code)
	}
	if err := db.SetSetting("ai.mcp.allow_remote_master", "on"); err != nil {
		t.Fatal(err)
	}
	firstServer := hub.server
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.server != firstServer {
		t.Fatal("changing remote master-token policy replaced the HTTP server")
	}
	if code := func() int {
		r := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:17890"+mcp.Path, strings.NewReader(pingBody))
		r.Host = "192.168.1.10:17890"
		r.RemoteAddr = "192.168.1.50:54321"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+hub.token)
		rec := httptest.NewRecorder()
		hub.server.Handler().ServeHTTP(rec, r)
		return rec.Code
	}(); code != http.StatusOK {
		t.Fatalf("remote master-token call after enabling returned %d, want 200", code)
	}
	localRequest := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890"+mcp.Path, strings.NewReader(pingBody))
	localRequest.Host = "127.0.0.1:17890"
	localRequest.RemoteAddr = "127.0.0.1:54321"
	localRequest.Header.Set("Content-Type", "application/json")
	localRequest.Header.Set("Authorization", "Bearer "+hub.token)
	localResponse := httptest.NewRecorder()
	hub.server.Handler().ServeHTTP(localResponse, localRequest)
	if localResponse.Code != http.StatusOK {
		t.Fatalf("loopback master-token call after enabling returned %d, want 200", localResponse.Code)
	}
	if code := sendRemote(namedToken); code != http.StatusOK {
		t.Fatalf("remote named-token call returned %d, want 200", code)
	}

	// Calling Reconfigure with unchanged settings keeps the running server.
	firstServer = hub.server
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.server != firstServer {
		t.Fatal("Reconfigure restarted server even though listen_host did not change")
	}
	if err := db.SetSetting("ai.mcp.allow_remote_master", "off"); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.server != firstServer {
		t.Fatal("disabling remote master access replaced the HTTP server")
	}
	if code := sendRemote(hub.token); code != http.StatusForbidden {
		t.Fatalf("remote master-token call after disabling returned %d, want 403", code)
	}
	localAfterDisable := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:17890"+mcp.Path, strings.NewReader(pingBody))
	localAfterDisable.Host = "127.0.0.1:17890"
	localAfterDisable.RemoteAddr = "127.0.0.1:54321"
	localAfterDisable.Header.Set("Content-Type", "application/json")
	localAfterDisable.Header.Set("Authorization", "Bearer "+hub.token)
	localAfterDisableResponse := httptest.NewRecorder()
	hub.server.Handler().ServeHTTP(localAfterDisableResponse, localAfterDisable)
	if localAfterDisableResponse.Code != http.StatusOK {
		t.Fatalf("loopback master-token call after disabling returned %d, want 200", localAfterDisableResponse.Code)
	}
	// Changing listen_host back to loopback restarts the server and clears RemoteAddress.
	if err := db.SetSetting("ai.mcp.listen_host", ""); err != nil {
		t.Fatal(err)
	}
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.server == firstServer {
		t.Fatal("Reconfigure did not restart server when listen_host changed")
	}
	if !strings.HasPrefix(hub.Address(), "http://127.0.0.1:") {
		t.Fatalf("loopback listen_host expected 127.0.0.1 address, got %q", hub.Address())
	}
	if hub.RemoteAddress() != "" {
		t.Fatalf("loopback listen_host should have empty RemoteAddress, got %q", hub.RemoteAddress())
	}
}

func TestHTTPAgentClientAllHostsDynamicPermissions(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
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

	// Both --all-hosts and --host must be rejected.
	both := w.options
	both.AllHosts = true
	both.HostSelectors = []string{"web"}
	if _, err := ConfigureHTTPClient(both, "bad", false); err == nil {
		t.Fatal("accepted both --all-hosts and --host")
	}
	// Neither --all-hosts nor --host must be rejected.
	if _, err := ConfigureHTTPClient(w.options, "bad", false); err == nil {
		t.Fatal("accepted neither --all-hosts nor --host")
	}

	opts := w.options
	opts.AllHosts = true
	opts.AccessLimit = AgentModeAllowAll
	opts.AllowShell = true
	opts.AllowSudo = true
	token, err := ConfigureHTTPClient(opts, "remote", false)
	if err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	call := func(method, params string) string {
		t.Helper()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
		req, err := http.NewRequest(http.MethodPost, hub.Address(), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTP %d: %s (%v)", resp.StatusCode, data, err)
		}
		return string(data)
	}

	// Named --all-hosts client gets SSH host tools, not local notes/catalog/forwards.
	toolList := call("tools/list", "{}")
	for _, want := range []string{tools.NameListHosts, tools.NameTerminalExec, tools.NameTerminalShellOpen, tools.NameTerminalSudoExec} {
		if !strings.Contains(toolList, `"name":"`+want+`"`) {
			t.Fatalf("missing expected tool %s: %s", want, toolList)
		}
	}
	for _, forbidden := range []string{tools.NameNoteQuery, tools.NameHostQuery, tools.NameForwardList} {
		if strings.Contains(toolList, `"name":"`+forbidden+`"`) {
			t.Fatalf("unexpected non-host tool %s exposed to named client", forbidden)
		}
	}

	// Initially sees host_web.
	listed := call("tools/call", `{"name":"list_hosts","arguments":{}}`)
	if !strings.Contains(listed, "host_web") {
		t.Fatalf("initial list_hosts missing host_web: %s", listed)
	}

	// Adding a second authorized host in config.db becomes visible automatically.
	saveAgentHosts(t, w, []savedHost{
		{ID: "host_web", Label: "web", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_db", Label: "db", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
	}, []string{"host_web", "host_db"})
	listed = call("tools/call", `{"name":"list_hosts","arguments":{}}`)
	if !strings.Contains(listed, "host_web") || !strings.Contains(listed, "host_db") {
		t.Fatalf("updated list_hosts did not pick up host_db: %s", listed)
	}

	// Revoking host_web takes effect immediately while host_db remains visible.
	saveAgentHosts(t, w, []savedHost{
		{ID: "host_web", Label: "web", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_db", Label: "db", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
	}, []string{"host_db"})
	listed = call("tools/call", `{"name":"list_hosts","arguments":{}}`)
	if strings.Contains(listed, "host_web") || !strings.Contains(listed, "host_db") {
		t.Fatalf("revocation did not take effect: %s", listed)
	}
}

func TestAgentExecAndResourcesConcurrentReconnectRaceFree(t *testing.T) {
	w := newAgentWorld(t)
	w.server.commandHandler = func(ch ssh.Channel, cmd string, _ <-chan struct{}) {
		defer ch.Close()
		_, _ = io.WriteString(ch, "ok\n")
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	}
	b, _ := testAgentDispatch(t, w)
	ctx := context.Background()

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Concurrently drop server-side SSH connections to force entry.conn reconnects.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
				w.server.mu.Lock()
				conns := append([]*ssh.ServerConn(nil), w.server.conns...)
				w.server.mu.Unlock()
				for _, c := range conns {
					_ = c.Close()
				}
			}
		}
	}()

	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				if id%2 == 0 {
					_, _ = b.Exec(ctx, tools.TerminalExecArgs{Session: "host_web", Command: "echo hi", TimeoutSeconds: 2})
				} else {
					callCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
					_, _ = b.Resources(callCtx, tools.HostResourcesArgs{Sessions: []string{"host_web"}})
					cancel()
				}
			}
		}(i)
	}

	time.Sleep(150 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestAgentSFTPBusinessErrorPreservesSharedChannel(t *testing.T) {
	w := newAgentWorld(t)
	b, _ := testAgentDispatch(t, w)
	if err := b.auditLog.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	existing := filepath.Join(w.server.root, "hello.txt")
	if err := os.WriteFile(existing, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}

	// First SFTP read opens the shared entry.remote.
	content, _, err := b.ReadFile(ctx, tools.SFTPReadArgs{Session: "host_web", Path: existing, MaxBytes: 1024})
	if err != nil || content != "hello world" {
		t.Fatalf("initial ReadFile: %q %v", content, err)
	}

	b.mu.Lock()
	entry := b.entries["host_web"]
	b.mu.Unlock()
	if entry == nil {
		t.Fatal("missing host_web entry")
	}
	entry.mu.Lock()
	initialRemote := entry.remote
	entry.mu.Unlock()
	if initialRemote == nil {
		t.Fatal("expected open SFTP remote")
	}

	// Ordinary SFTP errors (missing file/dir) must NOT drop or close entry.remote.
	missing := filepath.Join(w.server.root, "does-not-exist.txt")
	if _, _, err := b.ReadFile(ctx, tools.SFTPReadArgs{Session: "host_web", Path: missing, MaxBytes: 1024}); err == nil {
		t.Fatal("expected error reading missing file")
	}
	if _, err := b.ListDir(ctx, tools.SFTPListArgs{Session: "host_web", Path: missing}); err == nil {
		t.Fatal("expected error listing missing dir")
	}
	if err := b.Remove(ctx, tools.SFTPRemoveArgs{Session: "host_web", Path: missing}); err == nil || errors.Is(err, errAgentNotOffered) {
		t.Fatalf("expected SFTP error removing missing file, got %v", err)
	}

	entry.mu.Lock()
	afterBusinessErr := entry.remote
	entry.mu.Unlock()
	if afterBusinessErr != initialRemote {
		t.Fatal("ordinary SFTP errors dropped the shared SFTP remote")
	}

	// Concurrent readers and missing-file errors on the same host do not disrupt each other.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if i%2 == 0 {
					got, _, err := b.ReadFile(ctx, tools.SFTPReadArgs{Session: "host_web", Path: existing, MaxBytes: 1024})
					if err != nil || got != "hello world" {
						errCh <- fmt.Errorf("concurrent read failed: %q %v", got, err)
						return
					}
				} else {
					_, _, _ = b.ReadFile(ctx, tools.SFTPReadArgs{Session: "host_web", Path: missing, MaxBytes: 1024})
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	entry.mu.Lock()
	afterConcurrent := entry.remote
	entry.mu.Unlock()
	if afterConcurrent != initialRemote {
		t.Fatal("concurrent SFTP errors replaced the shared remote")
	}

	// Transport failure DOES drop the dead remote so a later call recovers cleanly.
	w.server.mu.Lock()
	conns := append([]*ssh.ServerConn(nil), w.server.conns...)
	w.server.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	// Wait briefly for the client side to observe the closed SSH transport.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn := entry.connection()
		if conn == nil || conn.Status().Phase != sshconn.PhaseConnected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _, err := b.ReadFile(ctx, tools.SFTPReadArgs{Session: "host_web", Path: existing, MaxBytes: 1024})
	if err != nil || got != "hello world" {
		t.Fatalf("ReadFile did not recover after transport close: %q %v", got, err)
	}
}

func TestAgentInteractiveShellIdleTimeoutFreesSlot(t *testing.T) {
	w := newAgentWorld(t)
	w.server.shellHandler = func(ch ssh.Channel) {
		reader := bufio.NewReader(ch)
		for {
			line, err := reader.ReadString('\r')
			if err != nil {
				return
			}
			_, _ = fmt.Fprintf(ch, "echo:%s\n", strings.TrimSuffix(line, "\r"))
		}
	}
	b, _ := testAgentDispatch(t, w)
	if err := b.auditLog.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	b.shellIdleTimeout = 100 * time.Millisecond
	ctx := gate.WithOutputOwner(context.Background(), "owner-a")

	// Open a shell and keep it alive past one idle interval using input & polling.
	status, err := b.ShellOpen(ctx, "host_web")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		time.Sleep(50 * time.Millisecond)
		if err := b.ShellSend(ctx, status.ID, []byte("ping\r")); err != nil {
			t.Fatalf("active shell closed prematurely: %v", err)
		}
		polled, err := b.JobPoll(ctx, tools.TerminalPollArgs{JobID: status.ID, MaxBytes: 1024})
		if err != nil || polled.State != gate.JobRunning {
			t.Fatalf("active shell state = %+v, err = %v", polled, err)
		}
	}

	// Stop touching the shell and verify it auto-closes on idle timeout.
	job := b.findJob(status.ID)
	select {
	case <-job.done:
	case <-time.After(2 * time.Second):
		t.Fatal("idle interactive shell did not close after timeout")
	}
	polled, err := b.JobPoll(ctx, tools.TerminalPollArgs{JobID: status.ID, MaxBytes: 4096})
	if err != nil || polled.State != gate.JobInterrupted || !strings.Contains(polled.Data, "idle timeout") {
		t.Fatalf("unexpected post-timeout status: %+v (%v)", polled, err)
	}

	// Exhaust all 8 running shell slots, let them idle-expire, then verify a new shell succeeds.
	jobs := make([]*agentJob, 0, agentMaxRunningJobs)
	for i := 0; i < agentMaxRunningJobs; i++ {
		st, err := b.ShellOpen(ctx, "host_web")
		if err != nil {
			t.Fatalf("shell %d open: %v", i, err)
		}
		jobs = append(jobs, b.findJob(st.ID))
	}
	if _, err := b.ShellOpen(ctx, "host_web"); !errors.Is(err, errAgentTooManyJobs) {
		t.Fatalf("expected errAgentTooManyJobs when 8 shells running, got %v", err)
	}
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-time.After(2 * time.Second):
			t.Fatal("batch idle shell did not expire")
		}
	}
	st, err := b.ShellOpen(ctx, "host_web")
	if err != nil {
		t.Fatalf("shell open after idle reclamation failed: %v", err)
	}
	_, _ = b.JobStop(ctx, tools.TerminalStopArgs{JobID: st.ID})
}

func TestAgentTransfersIsolatedByOutputOwner(t *testing.T) {
	w := newAgentWorld(t)
	w.server.stallSFTP = make(chan struct{}, 1)

	rootDir := t.TempDir()
	w.options.TransferRoots = []string{rootDir}
	b, _ := testAgentDispatch(t, w)
	if err := b.auditLog.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}

	fileA := filepath.Join(rootDir, "a.txt")
	fileB := filepath.Join(rootDir, "b.txt")
	if err := os.WriteFile(fileA, []byte("from-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("from-b"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Empty owner is rejected on StartTransfer and cannot list or cancel transfers.
	if _, err := b.StartTransfer(context.Background(), tools.TransferArgs{
		Session: "host_web", LocalPath: fileA, RemotePath: filepath.Join(w.server.root, "no-owner.txt"),
	}, true); !errors.Is(err, errAgentNoTransferOwner) {
		t.Fatalf("empty owner StartTransfer: got %v, want errAgentNoTransferOwner", err)
	}

	ctxA := gate.WithOutputOwner(context.Background(), "session-a")
	ctxB := gate.WithOutputOwner(context.Background(), "session-b")

	txA, err := b.StartTransfer(ctxA, tools.TransferArgs{
		Session: "host_web", LocalPath: fileA, RemotePath: filepath.Join(w.server.root, "a.txt"),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	txB, err := b.StartTransfer(ctxB, tools.TransferArgs{
		Session: "host_web", LocalPath: fileB, RemotePath: filepath.Join(w.server.root, "b.txt"),
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	if emptyList, err := b.Transfers(context.Background(), ""); err != nil || len(emptyList) != 0 {
		t.Fatalf("empty owner saw transfers: %+v (%v)", emptyList, err)
	}
	if _, err := b.CancelTransfer(context.Background(), txA.ID); err == nil {
		t.Fatal("empty owner canceled owner A's transfer")
	}

	// Owner B cannot see Owner A's transfer in listing or by ID.
	listB, err := b.Transfers(ctxB, "")
	if err != nil || len(listB) != 1 || listB[0].ID != txB.ID {
		t.Fatalf("owner B saw unexpected transfers: %+v (%v)", listB, err)
	}
	if _, err := b.Transfers(ctxB, txA.ID); err == nil {
		t.Fatal("owner B queried owner A's transfer by ID")
	}

	// Owner B cannot cancel Owner A's transfer.
	if _, err := b.CancelTransfer(ctxB, txA.ID); err == nil {
		t.Fatal("owner B canceled owner A's transfer")
	}

	// Owner A still sees and can cancel its own transfer.
	listA, err := b.Transfers(ctxA, txA.ID)
	if err != nil || len(listA) != 1 || listA[0].CancelRequested {
		t.Fatalf("owner A's transfer was unexpectedly altered: %+v (%v)", listA, err)
	}
	canceled, err := b.CancelTransfer(ctxA, txA.ID)
	if err != nil || !canceled.CancelRequested {
		t.Fatalf("owner A failed to cancel its own transfer: %+v (%v)", canceled, err)
	}
	_, _ = b.CancelTransfer(ctxB, txB.ID)
}

func TestAgentAllHostsRevokedHostHidesTransferHistory(t *testing.T) {
	w := newAgentWorld(t)
	w.server.stallSFTP = make(chan struct{}, 1)

	rootDir := t.TempDir()
	w.options.TransferRoots = []string{rootDir}
	w.options.AllHosts = true
	w.options.httpClient = "remote"
	b, _ := testAgentDispatch(t, w)
	if err := b.auditLog.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}

	filePath := filepath.Join(rootDir, "secret.txt")
	if err := os.WriteFile(filePath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := gate.WithOutputOwner(context.Background(), "sess-all")
	tx, err := b.StartTransfer(ctx, tools.TransferArgs{
		Session: "host_web", LocalPath: filePath, RemotePath: filepath.Join(w.server.root, "secret.txt"),
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	// While authorized, transfer history is visible.
	before, err := b.Transfers(ctx, "")
	if err != nil || len(before) != 1 || before[0].ID != tx.ID {
		t.Fatalf("expected transfer visible before revocation: %+v (%v)", before, err)
	}

	// Revoke host_web and refresh permissions.
	saveAgentState(t, w, false)
	if err := b.RefreshPermissions(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Revoked host's transfer history (and its paths) must no longer be visible.
	after, err := b.Transfers(ctx, "")
	if err != nil || len(after) != 0 {
		t.Fatalf("revoked host transfer still visible in listing: %+v (%v)", after, err)
	}
	if _, err := b.Transfers(ctx, tx.ID); err == nil {
		t.Fatal("revoked host transfer still queryable by ID")
	}
	if _, err := b.CancelTransfer(ctx, tx.ID); err == nil {
		t.Fatal("revoked host transfer still cancelable by ID")
	}
}

func TestHTTPClientResolveRevocationDoesNotBlockOtherClients(t *testing.T) {
	w := newAgentWorld(t)
	saveAgentState(t, w, true)
	db, err := store.Open(w.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.SetSetting("ai.mcp.enabled", "on"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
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

	opsOpts := w.options
	opsOpts.AllHosts = true
	opsOpts.AccessLimit = AgentModeAllowAll
	opsToken, err := ConfigureHTTPClient(opsOpts, "ops", false)
	if err != nil {
		t.Fatal(err)
	}
	monOpts := w.options
	monOpts.AllHosts = true
	monOpts.AccessLimit = AgentModeReadOnly
	monToken, err := ConfigureHTTPClient(monOpts, "monitor", false)
	if err != nil {
		t.Fatal(err)
	}

	// Warm both clients.
	if hub.clients.resolve(opsToken) == nil || hub.clients.resolve(monToken) == nil {
		t.Fatal("failed to resolve initial clients")
	}

	// Keep ops closing until the lookups and disconnect have returned.
	// The settings watcher can cancel transferCtx on its own, so signal
	// from close itself. The deferred hub.Close joins it after release.
	closing, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	clients := hub.clients
	clients.mu.Lock()
	ops := clients.active["ops"]
	stopWatch := ops.stopWatch
	ops.stopWatch = func() {
		stopWatch()
		close(closing)
		<-release
	}
	monBackend := clients.active["monitor"].backend
	clients.mu.Unlock()

	// Revoke ops: resolve(opsToken) itself must return immediately without blocking on stale.close().
	if _, err := ConfigureHTTPClient(w.options, "ops", true); err != nil {
		t.Fatal(err)
	}
	resolve := func(token, blocked string) *mcp.Server {
		t.Helper()
		done := make(chan *mcp.Server, 1)
		go func() { done <- clients.resolve(token) }()
		select {
		case srv := <-done:
			return srv
		case <-time.After(500 * time.Millisecond):
			t.Fatal(blocked)
			return nil
		}
	}
	if resolve(opsToken, "resolve(ops) blocked synchronously on stale.close()") != nil {
		t.Fatal("revoked ops client unexpectedly resolved to non-nil server")
	}

	select {
	case <-closing:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("revoked ops client did not start closing")
	}

	// While ops is still closing asynchronously, resolving monitor must also succeed immediately.
	if resolve(monToken, "resolve(monitor) was blocked by ops stale.close()") == nil {
		t.Fatal("monitor client resolved to nil during ops revocation")
	}

	// Disconnect closes the active monitor synchronously, but must release
	// the registry lock first and must not wait for the detached ops client.
	monBackend.jobGroup.Add(1)
	releaseMonitor := sync.OnceFunc(monBackend.jobGroup.Done)
	defer releaseMonitor()
	disconnected := make(chan struct{})
	go func() {
		hub.disconnectHTTPClients()
		close(disconnected)
	}()
	select {
	case <-monBackend.transferCtx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("disconnect did not start closing monitor")
	}
	if resolve(opsToken, "disconnect blocked lookups while closing monitor") != nil {
		t.Fatal("revoked ops client resolved during disconnect")
	}
	releaseMonitor()
	select {
	case <-disconnected:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("disconnect waited for the revoked ops client")
	}
}

func TestAIMCPListenHostSettingsEditAndWarning(t *testing.T) {
	dir := t.TempDir()
	aiPath := filepath.Join(dir, "ai.db")
	state := newTestState(t, Options{
		StatePath: filepath.Join(dir, "config.db"), KnownHostsPath: filepath.Join(dir, "known_hosts"),
		AIStorePath: aiPath,
	})
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	readDB := func() string {
		t.Helper()
		db, err := store.Open(aiPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		v, _, err := db.Setting("ai.mcp.listen_host")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// Default is loopback and not exposed.
	if state.ai.settings.mcpListenHost != "" || state.aiMCPListenHostExposed() || state.aiMCPListenHostWarning() != "" {
		t.Fatalf("unexpected default listen host: %q exposed=%v", state.ai.settings.mcpListenHost, state.aiMCPListenHostExposed())
	}

	// Typing 0.0.0.0 marks exposed immediately and persists to ai.db on commit.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("0.0.0.0")
	if !state.aiMCPListenHostExposed() {
		t.Fatal("expected exposed warning while editing 0.0.0.0")
	}
	state.aiCommitMCPListenHost()
	if state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "0.0.0.0" || !state.aiMCPListenHostExposed() {
		t.Fatalf("commit 0.0.0.0 failed: host=%q err=%v exposed=%v", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError, state.aiMCPListenHostExposed())
	}
	if got := readDB(); got != "0.0.0.0" {
		t.Fatalf("ai.db ai.mcp.listen_host = %q, want 0.0.0.0", got)
	}

	// When running on 0.0.0.0, warning includes the remote named-client URL separately.
	state.ai.settings.mcpEnabled = true
	state.ai.mcpAddr = "127.0.0.1:17890"
	state.ai.mcpRemoteAddr = "192.168.1.10:17890"
	state.ai.mcpToken = mcp.GenerateToken()
	warning := state.aiMCPListenHostWarning()
	if !strings.Contains(warning, "http://192.168.1.10:17890/mcp") {
		t.Fatalf("0.0.0.0 warning missing separate remote URL: %q", warning)
	}
	if !strings.Contains(warning, state.messages.AISettings.MCPRemoteNamedTokenNote) {
		t.Fatalf("0.0.0.0 warning should require named tokens while master access is off: %q", warning)
	}
	state.ai.settings.allowRemoteMaster = true
	warning = state.aiMCPListenHostWarning()
	if !strings.Contains(warning, state.messages.AISettings.MCPRemoteMasterWarning) {
		t.Fatalf("remote master access warning is not shown persistently: %q", warning)
	}
	state.ai.settings.allowRemoteMaster = false

	// Binding a specific non-loopback single-NIC IP adds the specific-IP warning note.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("192.168.1.10")
	state.aiCommitMCPListenHost()
	if got := readDB(); got != "192.168.1.10" {
		t.Fatalf("ai.db ai.mcp.listen_host = %q, want 192.168.1.10", got)
	}
	if wText := state.aiMCPListenHostWarning(); !strings.Contains(wText, state.messages.AISettings.MCPListenHostSpecificIPNote) {
		t.Fatalf("specific-NIC warning missing note: %q", wText)
	}

	// Invalid IP sets error and keeps previous persisted value.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("not-an-ip")
	state.aiCommitMCPListenHost()
	if !state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "192.168.1.10" || readDB() != "192.168.1.10" {
		t.Fatalf("invalid IP did not revert: host=%q err=%v db=%q", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError, readDB())
	}

	// Setting 127.0.0.1 normalizes to "" in memory and in ai.db, clearing exposed warning.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("127.0.0.1")
	state.aiCommitMCPListenHost()
	if state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "" || state.aiMCPListenHostExposed() {
		t.Fatalf("commit 127.0.0.1 failed: host=%q err=%v exposed=%v", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError, state.aiMCPListenHostExposed())
	}
	if got := readDB(); got != "" {
		t.Fatalf("ai.db ai.mcp.listen_host after reset = %q, want empty", got)
	}
}

func TestAIMCPTemplateCopyOnSpecificBindAndMasterCopyOnWildcard(t *testing.T) {
	dir := t.TempDir()
	aiPath := filepath.Join(dir, "ai.db")
	var clipboard string
	state := newTestState(t, Options{
		StatePath: filepath.Join(dir, "config.db"), KnownHostsPath: filepath.Join(dir, "known_hosts"),
		AIStorePath:      aiPath,
		SetClipboardText: func(value string) error { clipboard = value; return nil },
	})
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	state.activeSection = sectionSettings
	state.selectSettingsCategory(settingsMCP)
	if !state.aiPut("ai.mcp.enabled", "on") {
		t.Fatal("failed to enable MCP in ai.db")
	}
	state.ai.cfg.mcpClient = aiMCPCursor // has serverPath so CopyEntry is active
	token := mcp.GenerateToken()
	state.ai.mcpToken = token

	// Specific non-loopback single-NIC IP: mcpAddr is "", mcpRemoteAddr is set.
	state.ai.settings.mcpListenHost = "192.168.1.10"
	state.ai.mcpAddr = ""
	state.ai.mcpRemoteAddr = "192.168.1.10:17890"
	if !state.aiMCPReady() {
		t.Fatal("service should report ready on specific non-loopback bind")
	}
	if state.aiMCPLocalReady() {
		t.Fatal("local master-token endpoint must not report ready on specific non-loopback bind")
	}
	if got := state.aiMCPRemoteURL(); got != "http://192.168.1.10:17890/mcp" {
		t.Fatalf("remote URL = %q", got)
	}
	state.ai.settings.mcpEnabled = true
	state.ai.mcpToken = token
	if !state.aiMCPConfigPreviewReady() || state.aiMCPConfigReady() {
		t.Fatalf("specific-IP bind should show a preview but not enable desktop-token copying (preview=%v copy=%v)", state.aiMCPConfigPreviewReady(), state.aiMCPConfigReady())
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3600})
	var masterToken, createClient gfx.Hit
	for _, hit := range canvas.Hits() {
		switch hit.ID {
		case hitAISetMCPCopyToken:
			masterToken = hit
		case hitAISetMCPCreateClientToken:
			createClient = hit
		}
	}
	if masterToken.ID.IsZero() || !masterToken.Disabled || createClient.ID.IsZero() || createClient.Disabled {
		t.Fatalf("remote bind token actions: master=%+v create client=%+v", masterToken, createClient)
	}
	preview := aiMCPConfig(aiMCPOpenCode, state.aiMCPConfigPreviewURL(), "NAMED_CLIENT_TOKEN", false)
	if !strings.Contains(preview, "http://192.168.1.10:17890/mcp") || !strings.Contains(preview, "NAMED_CLIENT_TOKEN") || strings.Contains(preview, token) {
		t.Fatalf("specific-IP preview should show the remote endpoint and named-token placeholder: %s", preview)
	}
	if warning := state.aiMCPListenHostWarning(); !strings.Contains(warning, state.messages.AISettings.MCPListenHostSpecificIPNote) ||
		!strings.Contains(warning, "http://192.168.1.10:17890/mcp") {
		t.Fatalf("specific-NIC warning missing note or remote URL: %q", warning)
	}
	for _, test := range []struct {
		id   gfx.ID
		want string
	}{
		{id: hitAISetMCPCopy, want: "NAMED_CLIENT_TOKEN"},
		{id: hitAISetMCPCopyEntry, want: "NAMED_CLIENT_TOKEN"},
		{id: hitAISetMCPCopyURL, want: "http://192.168.1.10:17890/mcp"},
	} {
		clipboard = ""
		state.aiSettingsClick(test.id)
		if !strings.Contains(clipboard, test.want) || strings.Contains(clipboard, token) {
			t.Fatalf("click %v copied %q, want a safe template or the remote URL", test.id, clipboard)
		}
	}
	clipboard = ""
	state.aiSettingsClick(hitAISetMCPCopyToken)
	if clipboard != "" {
		t.Fatalf("remote-only bind copied desktop master token %q", clipboard)
	}
	state.aiSettingsClick(hitAISetMCPCreateClientToken)
	if state.ai.cfg.dialog != aiDialogHTTPClient {
		t.Fatal("remote client-token action did not open the named-client grant form")
	}
	var clientDialog gfx.Canvas
	state.Paint(&clientDialog, gfx.Size{Width: 1400, Height: 1800})
	state.aiCloseDialog()
	// Reset Token remains functional when bound to a specific non-loopback IP.
	state.aiSettingsClick(hitAISetMCPReset)
	if !state.ai.cfg.tokenReset || state.ai.mcpToken != "" {
		t.Fatalf("reset token failed on specific non-loopback bind: tokenReset=%v token=%q", state.ai.cfg.tokenReset, state.ai.mcpToken)
	}

	// A wildcard listener advertises the selected interface to remote clients.
	state.ai.settings.mcpListenHost = "0.0.0.0"
	state.ai.mcpAddr = "127.0.0.1:17890"
	state.ai.mcpRemoteAddr = "192.168.1.10:17890"
	selectedRemote := "192.168.1.10"
	if choices := state.aiMCPRemoteHostChoices(); len(choices) > 1 {
		selectedRemote = choices[0]
		state.ai.settings.mcpRemoteHost = selectedRemote
		state.ai.mcpRemoteAddr = selectedRemote + ":17890"
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3600})
		if _, ok := hitByID(&canvas, hitAISetMCPRemoteHost); !ok {
			t.Fatal("0.0.0.0 settings did not show the remote IP selector")
		}
	}
	state.ai.mcpToken = token
	if !state.aiMCPLocalReady() {
		t.Fatal("0.0.0.0 bind should keep local master-token endpoint ready")
	}
	remoteURL := "http://" + selectedRemote + ":17890/mcp"
	clipboard = ""
	state.aiSettingsClick(hitAISetMCPCopy)
	if !strings.Contains(clipboard, remoteURL) || !strings.Contains(clipboard, "NAMED_CLIENT_TOKEN") || strings.Contains(clipboard, token) {
		t.Fatalf("0.0.0.0 copy produced unexpected config: %q", clipboard)
	}
	clipboard = ""
	state.aiSettingsClick(hitAISetMCPCopyEntry)
	if !strings.Contains(clipboard, remoteURL) || !strings.Contains(clipboard, "NAMED_CLIENT_TOKEN") || strings.Contains(clipboard, token) {
		t.Fatalf("0.0.0.0 copy entry produced unexpected config: %q", clipboard)
	}
	clipboard = ""
	state.aiSettingsClick(hitAISetMCPCopyURL)
	if clipboard != remoteURL {
		t.Fatalf("0.0.0.0 copy URL = %q, want %s", clipboard, remoteURL)
	}
	state.ai.settings.allowRemoteMaster = true
	clipboard = ""
	state.aiSettingsClick(hitAISetMCPCopy)
	if !strings.Contains(clipboard, remoteURL) || !strings.Contains(clipboard, "Bearer "+token) {
		t.Fatalf("enabled remote master config = %q, want selected URL and master token", clipboard)
	}
}

func TestAgentAllHostsActivityExcludesRevokedHostAndMixedSummaries(t *testing.T) {
	w := newAgentWorld(t)
	w.options.AllHosts = true
	w.options.httpClient = "remote"
	b, _ := testAgentDispatch(t, w)
	if err := b.auditLog.SetSetting("ai.mcp.mode", AgentModeAllowAll); err != nil {
		t.Fatal(err)
	}
	hosts := []savedHost{
		{ID: "host_a", Label: "alpha", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_b", Label: "beta", Address: "127.0.0.1", Port: w.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
	}
	saveAgentHosts(t, w, hosts, []string{"host_a", "host_b"})
	if err := b.RefreshPermissions(context.Background()); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for _, entry := range []store.AuditEntry{
		{At: now.Add(-3 * time.Second), HostID: "host_a", HostLabel: "alpha", Tool: tools.NameTerminalExec, Summary: "only-alpha", Outcome: store.AuditOK},
		{At: now.Add(-2 * time.Second), HostID: "host_b", HostLabel: "beta", Tool: tools.NameTerminalExec, Summary: "only-beta", Outcome: store.AuditOK},
		{At: now.Add(-1 * time.Second), HostID: "host_a,host_b", HostLabel: "alpha, beta", Tool: tools.NameHostResources, Summary: "mixed-alpha-beta", Outcome: store.AuditOK},
	} {
		if err := b.auditLog.RecordAudit(entry); err != nil {
			t.Fatal(err)
		}
	}

	// Before revoking host_b, querying host_a sees both only-alpha and mixed-alpha-beta.
	before, err := b.Activity(context.Background(), tools.HostActivityArgs{Session: "host_a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 {
		t.Fatalf("before revocation expected 2 entries for host_a, got %+v", before)
	}

	// Revoke host_b and refresh live permissions.
	saveAgentHosts(t, w, hosts, []string{"host_a"})
	if err := b.RefreshPermissions(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Querying host_a explicitly and querying all hosts must both exclude host_b and mixed "host_a,host_b" summaries.
	for name, args := range map[string]tools.HostActivityArgs{
		"session_a": {Session: "host_a"},
		"all_hosts": {},
	} {
		entries, err := b.Activity(context.Background(), args)
		if err != nil {
			t.Fatalf("%s: Activity returned error: %v", name, err)
		}
		if len(entries) != 1 || entries[0].Summary != "only-alpha" {
			t.Fatalf("%s: expected only [only-alpha] after revoking host_b, got %+v", name, entries)
		}
	}
}
