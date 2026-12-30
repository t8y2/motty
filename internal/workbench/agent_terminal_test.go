package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/vault"
)

func testAgentDispatch(t *testing.T, world *agentWorld) (*agentBackend, func(context.Context, string, []byte) gate.Result) {
	t.Helper()
	saveAgentState(t, world, true)
	log, err := store.Open(world.options.AIDatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	if err := log.SetSetting(agentModeSetting, "allow-all"); err != nil {
		t.Fatal(err)
	}
	b := world.backend()
	b.auditLog = log
	if err := b.limitToHosts(world.options.HostSelectors); err != nil {
		t.Fatal(err)
	}
	return b, b.dispatch(gate.Gate{Backend: b}, log)
}

func TestAgentClientLimits(t *testing.T) {
	world := newAgentWorld(t)
	world.options.AccessLimit = "observe"
	world.options.AllowedTools = []string{"list_hosts"}
	world.options.HostSelectors = []string{"web"}
	world.options.AllowSudo = true
	world.options.AllowShell = true
	_, call := testAgentDispatch(t, world)
	ctx := context.Background()
	for _, name := range []string{"terminal_exec", "terminal_shell_open", "terminal_sudo_exec", "sftp_list", "host_query", "note_query"} {
		if !call(ctx, name, []byte("{}")).Denied {
			t.Fatal("permitted", name)
		}
	}
	list := serveAgent(t, world.options,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(list[2], `"name":"list_hosts"`) || strings.Count(list[2], `"name":`) != 1 {
		t.Fatalf("unexpected tools: %v", list)
	}
	if result := call(ctx, tools.NameListHosts, []byte("{}")); result.IsError || !strings.Contains(result.Text, "host_web") {
		t.Fatalf("allowed host listing failed: %s", result.Text)
	}
}

func TestListHostsIncludesAndFiltersByGroup(t *testing.T) {
	world := newAgentWorld(t)
	_, call := testAgentDispatch(t, world)
	saveAgentHosts(t, world, []savedHost{
		{ID: "host_root", Label: "root", Address: "127.0.0.1", Port: world.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_web", Label: "web", Group: "prod / web", Address: "127.0.0.1", Port: world.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
		{ID: "host_eu", Label: "eu", Group: "prod-eu", Address: "127.0.0.1", Port: world.server.port, User: "ops", savedTransport: savedTransport{Authentication: "password"}},
	}, []string{"host_root", "host_web", "host_eu"})
	ctx := context.Background()

	all := call(ctx, tools.NameListHosts, []byte(`{}`))
	if all.IsError || !strings.Contains(all.Text, `host_root: root `) || !strings.Contains(all.Text, `group=""`) || !strings.Contains(all.Text, `group="prod/web"`) || !strings.Contains(all.Text, `group="prod-eu"`) {
		t.Fatalf("unexpected list_hosts output: %+v", all)
	}

	ungrouped := call(ctx, tools.NameListHosts, []byte(`{"group":""}`))
	if ungrouped.IsError || !strings.Contains(ungrouped.Text, "host_root") || strings.Contains(ungrouped.Text, "host_web") || strings.Contains(ungrouped.Text, "host_eu") {
		t.Fatalf("unexpected ungrouped output: %+v", ungrouped)
	}

	prod := call(ctx, tools.NameListHosts, []byte(`{"group":"prod"}`))
	if prod.IsError || !strings.Contains(prod.Text, "host_web") || strings.Contains(prod.Text, "host_root") || strings.Contains(prod.Text, "host_eu") {
		t.Fatalf("unexpected prod group output: %+v", prod)
	}

	sessions := call(ctx, tools.NameListSessions, []byte(`{}`))
	if sessions.IsError || !strings.Contains(sessions.Text, `host_id="host_web" host_name="web" host_group="prod/web" saved_host=true`) ||
		!strings.Contains(sessions.Text, `host_id="host_root" host_name="root" host_group="" saved_host=true`) {
		t.Fatalf("list_sessions disagrees with list_hosts: %s", sessions.Text)
	}
}

func TestMCPStandardStdioTools(t *testing.T) {
	world := newAgentWorld(t)
	b, _ := testAgentDispatch(t, world)
	for _, mode := range []string{AgentModeReadOnly, AgentModeCommands, AgentModeAllowAll} {
		if err := b.auditLog.SetSetting(agentModeSetting, mode); err != nil {
			t.Fatal(err)
		}
		catalog := serveAgent(t, world.options, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)[2]
		for _, name := range []string{"terminal_sudo_exec", "terminal_shell_open", "terminal_shell_send", "host_query", "forward_list", "note_edit"} {
			if strings.Contains(catalog, `"name":"`+name+`"`) != (mode == AgentModeAllowAll) {
				t.Fatalf("unexpected availability of %s under %s", name, mode)
			}
		}
	}
}

func TestStandardTerminalToolsRespectAllowList(t *testing.T) {
	world := newAgentWorld(t)
	world.options.AllowedTools = []string{tools.NameListHosts}
	b, call := testAgentDispatch(t, world)
	ctx := context.Background()
	if result := call(ctx, tools.NameListHosts, []byte("{}")); result.IsError {
		t.Fatal(result.Text)
	}
	for _, name := range []string{tools.NameTerminalSudoExec, tools.NameTerminalShellOpen, tools.NameTerminalShellSend} {
		if !call(ctx, name, []byte("{}")).Denied {
			t.Fatalf("full access bypassed the tool list for %s", name)
		}
	}
	if _, err := b.ExecSudoCommand(ctx, tools.HostExecArgs{}); err != errAgentNotOffered {
		t.Fatalf("sudo reached a filtered backend: %v", err)
	}
	if _, err := b.ShellOpen(ctx, "host_web"); err != errAgentNotOffered {
		t.Fatalf("shell open reached a filtered backend: %v", err)
	}
	if err := b.ShellSend(ctx, "", nil); err != errAgentNotOffered {
		t.Fatalf("shell input reached a filtered backend: %v", err)
	}
}

func TestScopedTerminalToolsStayOptIn(t *testing.T) {
	for _, options := range []AgentOptions{
		{HostSelectors: []string{"host_web"}},
		{HostSelectors: []string{"host_web"}, httpClient: "ops"},
	} {
		world := newAgentWorld(t)
		world.options.HostSelectors = options.HostSelectors
		world.options.httpClient = options.httpClient
		b := world.backend()
		b.grantForTest(gate.ModeAllowAll)
		for _, name := range []string{tools.NameTerminalSudoExec, tools.NameTerminalShellOpen, tools.NameTerminalShellSend} {
			if b.currentAccess().allows(name) {
				t.Fatalf("client %q unexpectedly offered %s", options.httpClient, name)
			}
		}
	}
}

func TestAgentStartupPolicy(t *testing.T) {
	world := newAgentWorld(t)
	b, _ := testAgentDispatch(t, world)
	start := func(options AgentOptions) error {
		return ServeAgentMCP(context.Background(), strings.NewReader(""), io.Discard, options)
	}
	for _, name := range []string{"missing", tools.NameSFTPUpload, tools.NameTerminalExec} {
		options := world.options
		options.AllowedTools = []string{name}
		if name == tools.NameTerminalExec {
			options.AccessLimit = AgentModeReadOnly
		}
		if err := start(options); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("startup with %s: %v", name, err)
		}
	}
	for _, options := range []AgentOptions{{AllowSudo: true}, {SudoNoPassword: true}, {AccessLimit: "typo"}} {
		if options.validateAccess() == nil {
			t.Fatal("invalid client policy accepted")
		}
	}
	world.options.AllowedTools = []string{tools.NameSFTPUpload}
	roots, err := json.Marshal([]string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	withRoot := world.options
	withRoot.TransferRoots = []string{world.dir}
	if err := start(withRoot); err != nil {
		t.Fatalf("upload with explicit transfer root: %v", err)
	}
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(roots)); err != nil {
		t.Fatal(err)
	}
	if err := start(world.options); err != nil {
		t.Fatalf("upload with saved transfer root: %v", err)
	}
	if err := b.auditLog.SetSetting(agentModeSetting, AgentModeReadOnly); err != nil {
		t.Fatal(err)
	}
	if err := start(world.options); err == nil || !strings.Contains(err.Error(), tools.NameSFTPUpload) {
		t.Fatalf("upload in observe mode: %v", err)
	}
}

func TestAgentSudo(t *testing.T) {
	world := newAgentWorld(t)
	world.server.commandHandler = func(ch ssh.Channel, command string, closed <-chan struct{}) {
		defer ch.Close()
		if !strings.HasPrefix(command, "sudo -S ") || strings.Contains(command, world.server.password) {
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-password:")
		line, err := bufio.NewReader(ch).ReadString('\n')
		if err != nil || line != world.server.password+"\n" {
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-ready:diagnostic\n")
		io.WriteString(ch, "privileged\n"+line)
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{3}))
	}
	b, call := testAgentDispatch(t, world)
	ctx := context.Background()
	for _, args := range []string{`{"command":"id","password":"invalid"}`, `{"command":"id","session":"other"}`} {
		if !call(ctx, tools.NameTerminalSudoExec, []byte(args)).IsError {
			t.Fatal("invalid sudo call succeeded")
		}
	}
	result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`))
	var response gate.CommandResult
	if result.IsError || json.Unmarshal(result.Structured, &response) != nil || response.ExitCode == nil || *response.ExitCode != 3 || !strings.Contains(response.Stdout, "privileged") || !strings.Contains(response.Stderr, "diagnostic") {
		t.Fatalf("unexpected sudo result: %s", result.Text)
	}
	if strings.Contains(result.Text+string(result.Structured), world.server.password) {
		t.Fatal("password leaked in reply")
	}
	audit, err := b.auditLog.Audit(1)
	if err != nil || len(audit) != 1 || audit[0].Summary != "id" {
		t.Fatal("invalid sudo audit")
	}
	if err := b.auditLog.SetSetting(agentModeSetting, "ask"); err != nil {
		t.Fatal(err)
	}
	if !call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`)).Denied {
		t.Fatal("sudo survived downgrade")
	}
}

type deniedAgentKeystore struct{ vault.Keystore }

func (deniedAgentKeystore) LoadIfUnlocked(string, string) ([]byte, error) {
	return nil, vault.ErrKeystoreDenied
}

func TestAgentVaultFailureIsNotAMissingPassword(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*agentWorld)
		want    string
	}{
		{"denied", func(w *agentWorld) { w.options.Keystore = deniedAgentKeystore{w.keys} }, vault.ErrKeystoreDenied.Error()},
		{"unavailable", func(w *agentWorld) { w.keys.unavailable = true }, vault.ErrUnavailable.Error()},
		{"key missing", func(w *agentWorld) { w.keys.items = nil }, vault.ErrKeyLost.Error()},
		{"locked", func(w *agentWorld) { w.keys.locked = true }, "unlock them in Motty"},
		{"empty", func(w *agentWorld) { w.options.VaultPath += ".absent" }, "no password is saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := newAgentWorld(t)
			tc.prepare(world)
			// Even after an update, a locked or missing credential needs its
			// own remedy. Keep the denied case without a replacement watcher.
			if tc.name != "denied" {
				world.options.Reload.Changed = func() bool { return true }
			}
			_, call := testAgentDispatch(t, world)
			loads := world.keys.loadCount()
			result := call(context.Background(), tools.NameTerminalExec, []byte(`{"command":"echo hello"}`))
			if !result.IsError || !strings.Contains(result.Text, tc.want) || world.keys.loadCount() != loads {
				t.Fatalf("want %q without an unlock prompt, got %s", tc.want, result.Text)
			}
			if strings.Contains(result.Text, "restart") {
				t.Fatalf("unexpected restart advice: %s", result.Text)
			}
			if tc.name != "empty" && strings.Contains(result.Text, "no password is saved") {
				t.Fatal(result.Text)
			}
		})
	}
}

func TestAgentVaultDeniedAfterReplacement(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Keystore = deniedAgentKeystore{world.keys}
	replaced := false
	world.options.Reload.Changed = func() bool { return replaced }
	_, call := testAgentDispatch(t, world)
	loads := world.keys.loadCount()
	for _, changed := range []bool{false, true} {
		replaced = changed
		result := call(context.Background(), tools.NameTerminalExec, []byte(`{"command":"echo hello"}`))
		if !result.IsError || !strings.Contains(result.Text, vault.ErrKeystoreDenied.Error()) {
			t.Fatalf("lost the original credential error: %s", result.Text)
		}
		if strings.Contains(result.Text, "restart") != changed {
			t.Fatalf("replacement=%t, unexpected recovery advice: %s", changed, result.Text)
		}
		if changed && (!strings.Contains(result.Text, "MCP client") || !strings.Contains(result.Text, "results")) {
			t.Fatalf("missing client-side restart or result retention guidance: %s", result.Text)
		}
	}
	if world.keys.loadCount() != loads || len(world.server.ran()) != 0 {
		t.Fatal("credential failure prompted for unlock or executed the command")
	}
}

func TestAgentReloadPinsHostIDs(t *testing.T) {
	world := newAgentWorld(t)
	world.options.HostSelectors = []string{"host_web"}
	world.options.Reload = AgentReload{Resume: "2025-03-26"}
	world.catalog.hosts[0].Label = "renamed"
	other := world.catalog.hosts[0]
	other.CatalogID, other.Label = "host_new", "web"
	world.catalog.hosts = append(world.catalog.hosts, other)
	world.catalog.agentHosts[other.CatalogID] = true
	for _, open := range []bool{true, false} {
		world.catalog.agentHosts["host_web"] = open
		b := world.backend()
		if err := b.limitToHosts(world.options.HostSelectors); err != nil {
			t.Fatal(err)
		}
		got := b.currentHosts()
		if open && (len(got) != 1 || got[0].CatalogID != "host_web") || !open && len(got) != 0 {
			t.Fatalf("initial host allowed=%t, got %+v", open, got)
		}
	}
	world.catalog.hosts = []Host{other}
	world.catalog.hosts[0].Label = "host_web"
	b := world.backend()
	if err := b.limitToHosts(world.options.HostSelectors); err != nil || len(b.currentHosts()) != 0 {
		t.Fatal("deleted ID resolved to the label of a different host")
	}
}

func TestAgentReloadPinsTransferRoots(t *testing.T) {
	world := newAgentWorld(t)
	link := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	world.options.TransferRoots = []string{link}
	b, _ := testAgentDispatch(t, world)
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	world.options.Reload.Resume = reloadState("2025-03-26", b.currentAccess().roots)
	resume := func() error {
		return ServeAgentMCP(context.Background(), strings.NewReader(""), io.Discard, world.options)
	}
	if err := resume(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := resume(); err == nil || !strings.Contains(err.Error(), "transfer directories changed") {
		t.Fatalf("resuming after the symlink changed: %v", err)
	}
}

func waitSavedRootChecks(t *testing.T, b *agentBackend) {
	t.Helper()
	for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
		b.accessMu.Lock()
		pending := max(len(b.savedRootChecks), b.savedRootChecksActive) + len(b.savedRootQueue)
		b.accessMu.Unlock()
		b.rootProbeMu.Lock()
		pending += max(len(b.rootProbes), b.rootProbesActive) + b.rootProbesTotal + len(b.rootProbesByPath) + b.rootProbesOrphaned
		b.rootProbeMu.Unlock()
		if pending == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d directory checks did not finish", pending)
		}
	}
}

func TestAgentReloadPinsSavedTransferRoots(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Reload.Supervised = true
	b, _ := testAgentDispatch(t, world)
	link := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	save := func(roots ...string) {
		t.Helper()
		data, err := json.Marshal(roots)
		if err != nil {
			t.Fatal(err)
		}
		if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(data)); err != nil {
			t.Fatal(err)
		}
		if err := b.refreshAccess(); err != nil {
			t.Fatal(err)
		}
		waitSavedRootChecks(t, b)
	}
	check := func(dir string, allowed bool) {
		t.Helper()
		got, err := b.transferPath(filepath.Join(dir, "file"), false, false)
		if (err == nil) != allowed {
			t.Fatalf("transfer under %s, allowed=%t: %q (%v)", dir, allowed, got, err)
		}
	}
	save(link)
	check(link, true)
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	check(link, false)
	if b.currentAccess().allows(tools.NameSFTPDownload) {
		t.Fatal("offline directory kept downloads enabled")
	}
	other, added := t.TempDir(), t.TempDir()
	other, err := filepath.EvalSymlinks(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	save(link, added)
	check(link, false)
	check(other, false)
	check(added, true)
	save(link)
	if b.currentAccess().allows(tools.NameSFTPUpload) {
		t.Fatal("retargeted directory kept transfers enabled")
	}
	// Only a removal followed by a fresh grant may authorize the new target.
	save()
	save(link)
	check(link, true)
	check(other, true)
}

func TestAgentReloadRetargetedSavedRoot(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Reload.Supervised = true
	b, _ := testAgentDispatch(t, world)
	original, other, healthy := t.TempDir(), t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(original, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	data, _ := json.Marshal([]string{link, healthy})
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(data)); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	pin := b.savedRootPins[link]
	if pin == "" {
		t.Fatal("missing original binding")
	}
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	check := func(backend *agentBackend, path string, allowed bool) {
		t.Helper()
		_, err := backend.transferPath(filepath.Join(path, "file"), false, false)
		if (err == nil) != allowed {
			t.Fatalf("transfer under %q allowed=%t: %v", path, allowed, err)
		}
	}
	// Even before a new listing, a transfer must check the current symlink.
	check(b, link, false)
	check(b, b.currentAccess().roots[0].resolved, false)
	check(b, healthy, true)
	world.options.Reload.Restoring = true
	world.options.Reload.SavedRoots = b.savedRootPins
	replacement := world.backend()
	replacement.auditLog = b.auditLog
	if err := replacement.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	list := replacement.agentConfig().OnToolsList
	list()
	waitSavedRootChecks(t, replacement)
	if replacement.savedRootPins[link] != pin || len(replacement.currentAccess().roots) != 1 {
		t.Fatal("restore lost the original binding or disabled the unrelated folder")
	}
	check(replacement, link, false)
	check(replacement, other, false)
	check(replacement, healthy, true)
	if err := os.Rename(link+".old", link); err != nil {
		t.Fatal(err)
	}
	list()
	waitSavedRootChecks(t, replacement)
	check(replacement, link, true)
}

func TestAgentReloadBlockedMount(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Reload.Supervised = true
	b, call := testAgentDispatch(t, world)
	dir := t.TempDir()
	data, _ := json.Marshal([]string{dir})
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(data)); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	list := b.agentConfig().OnToolsList
	started, release := make(chan struct{}, 2), make(chan struct{})
	defer func() {
		close(release)
		waitSavedRootChecks(t, b)
		if len(b.currentAccess().roots) != 0 || len(b.savedRootPins) != 0 || b.currentAccess().writes() {
			t.Error("a stale probe restored revoked access")
		}
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		root, err := validateTransferRoot(path)
		started <- struct{}{}
		<-release
		return root, err
	}
	listed := make(chan struct{})
	go func() {
		list()
		close(listed)
	}()
	select {
	case <-started:
	case <-time.After(waitBudget()):
		t.Fatal("directory check did not start")
	}
	done := make(chan error, 1)
	go func() {
		<-listed
		list()
		list()
		if result := call(t.Context(), tools.NameListHosts, []byte("{}")); result.IsError || !strings.Contains(result.Text, "host_web") {
			done <- fmt.Errorf("unrelated call failed: %s", result.Text)
			return
		}
		if err := b.auditLog.SetSetting(agentTransferRootsSetting, ""); err != nil {
			done <- err
			return
		}
		if err := b.auditLog.SetSetting(agentModeSetting, AgentModeReadOnly); err != nil {
			done <- err
			return
		}
		list()
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitBudget()):
		t.Fatal("blocked mount held up tools/list, list_hosts or permission revocation")
	}
	if len(started) != 0 || b.currentAccess().writes() || len(b.currentAccess().roots) != 0 {
		t.Fatal("duplicate probe or delayed permission revocation")
	}
}

func TestAgentReloadDoesNotGrantInitiallyMissingRoot(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Reload.Supervised = true
	b, _ := testAgentDispatch(t, world)
	root := filepath.Join(t.TempDir(), "missing")
	data, err := json.Marshal([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(data)); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	world.options.Reload.Restoring = true
	world.options.Reload.SavedRoots = b.savedRootPins
	replacement := world.backend()
	replacement.auditLog = b.auditLog
	for _, backend := range []*agentBackend{b, replacement} {
		if err := backend.refreshAccess(); err != nil {
			t.Fatal(err)
		}
		if len(backend.currentAccess().roots) != 0 || !backend.currentAccess().allows(tools.NameListHosts) {
			t.Fatal("an unverified directory should stay disabled without blocking other tools")
		}
	}
}

func TestAgentReloadToolLimits(t *testing.T) {
	world := newAgentWorld(t)
	world.options.Reload = AgentReload{Supervised: true, Restoring: true}
	world.options.AllowedTools = []string{tools.NameTerminalExec, tools.NameSFTPUpload}
	b, _ := testAgentDispatch(t, world)
	if err := b.auditLog.SetSetting(agentModeSetting, AgentModeReadOnly); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	if err := b.validateTools(); err != nil {
		t.Fatal(err)
	}
	if catalog := b.currentAccess().catalog; catalog == nil || len(catalog) != 0 {
		t.Fatalf("expected an explicitly empty tool catalog, got %v", catalog)
	}
	// Only mutable settings can make a tool temporarily unavailable.
	for _, name := range []string{"missing", tools.NameTerminalRead, tools.NameTerminalExec} {
		world.options.AccessLimit = AgentModeReadOnly
		world.options.AllowedTools = []string{name}
		limited := world.backend()
		limited.auditLog = b.auditLog
		if err := limited.refreshAccess(); err != nil {
			t.Fatal(err)
		}
		if err := limited.validateTools(); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("restore accepted an invalid tool or exceeded --access for %q: %v", name, err)
		}
	}
}

func TestAgentReloadWaitsForRetainedWork(t *testing.T) {
	b := newAgentWorld(t).backend()
	if !b.canReload() {
		t.Fatal("idle server cannot reload")
	}
	b.jobs = map[string]*agentJob{"shell": {interactive: true, state: gate.JobRunning, cancel: func() {}}}
	if b.canReload() {
		t.Fatal("reload interrupted a shell")
	}
	b.jobs["shell"].state = gate.JobCompleted
	if b.canReload() {
		t.Fatal("reload discarded pollable output")
	}
	delete(b.jobs, "shell")
	task := &agentTransfer{}
	b.transfers = []*agentTransfer{task}
	if b.canReload() {
		t.Fatal("reload interrupted a transfer")
	}
	task.done, task.finished = true, time.Now()
	if b.canReload() {
		t.Fatal("reload discarded a transfer result")
	}
	task.finished = time.Now().Add(-agentJobTTL)
	if !b.canReload() {
		t.Fatal("finished transfer blocked reload indefinitely")
	}
}

func TestAgentSudoAfterLogin(t *testing.T) {
	world := newAgentWorld(t)
	world.options.HostSelectors = []string{"host_web"}
	world.options.AllowSudo = true
	b, call := testAgentDispatch(t, world)
	ctx := context.Background()
	if result := call(ctx, tools.NameTerminalExec, []byte(`{"command":"echo hello"}`)); result.IsError {
		t.Fatal(result.Text)
	}
	check := func(want string) {
		t.Helper()
		loads := world.keys.loadCount()
		result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`))
		if !result.IsError || !strings.Contains(result.Text, want) || world.keys.loadCount() != loads {
			t.Fatalf("expected %q without prompting, got %s", want, result.Text)
		}
	}
	world.keys.locked = true
	check("unlock them in Motty")
	before := world.keys.unlockedLoadCount()
	b.grantForTest(gate.ModeObserve)
	if _, err := b.execSudo(ctx, world.catalog.hosts[0], nil, "id"); err != errAgentLowered {
		t.Fatalf("sudo after downgrade: %v", err)
	}
	if world.keys.unlockedLoadCount() != before {
		t.Fatal("read the vault after downgrade")
	}
	// Dispatch reloads the stored full-access mode before the next call.
	world.keys.locked = false
	secrets, err := vault.Open(world.options.VaultPath, world.keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.LegacyForTests("old master"); err != nil {
		t.Fatal(err)
	}
	check("master password")
	for _, command := range world.server.ran() {
		if strings.HasPrefix(command, "sudo ") {
			t.Fatal("ran sudo after vault or permission failure")
		}
	}
}

func TestAgentSudoShortPassword(t *testing.T) {
	world := newAgentWorld(t)
	world.options.HostSelectors = []string{"host_web"}
	world.options.AllowSudo = true
	world.server.commandHandler = func(ch ssh.Channel, command string, _ <-chan struct{}) {
		defer ch.Close()
		if command == "echo hello" {
			ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-password:")
		line, err := bufio.NewReader(ch).ReadString('\n')
		if err != nil || line != "a\n" {
			return
		}
		if strings.Contains(command, "fail-start") {
			io.WriteString(ch.Stderr(), "a\r\naccess denied\n")
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-ready:data\na\n")
		io.WriteString(ch, "alpha\na\r\nbeta\n")
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	}
	_, call := testAgentDispatch(t, world)
	ctx := context.Background()
	if result := call(ctx, tools.NameTerminalExec, []byte(`{"command":"echo hello"}`)); result.IsError {
		t.Fatal(result.Text)
	}
	world.savePassword("a")
	result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`))
	var response gate.CommandResult
	if result.IsError || json.Unmarshal(result.Structured, &response) != nil || response.Stdout != "alpha\n[redacted]\r\nbeta\n" || response.Stderr != "data\n[redacted]\n" {
		t.Fatalf("unexpected echo handling: %q", result.Text)
	}
	failed := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"fail-start"}`))
	if !failed.IsError || !strings.Contains(failed.Text, "[redacted]\r\naccess denied") {
		t.Fatalf("unexpected startup error: %q", failed.Text)
	}
}

func TestAgentPasswordlessSudo(t *testing.T) {
	world := newAgentWorld(t)
	world.options.HostSelectors = []string{"host_web"}
	world.options.SudoNoPassword = true
	world.server.commandHandler = func(ch ssh.Channel, command string, closed <-chan struct{}) {
		defer ch.Close()
		if strings.Contains(command, "prompt-test") {
			io.WriteString(ch.Stderr(), "motty-sudo-password:")
			if data, _ := io.ReadAll(ch); len(data) != 0 {
				t.Error("password sent in passwordless mode")
			}
			return
		}
		io.WriteString(ch.Stderr(), "motty-sudo-ready:")
		io.WriteString(ch, "ok")
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	}
	_, call := testAgentDispatch(t, world)
	ctx := context.Background()
	if result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"id"}`)); result.IsError || !strings.Contains(result.Text, "ok") {
		t.Fatal(result.Text)
	}
	if result := call(ctx, tools.NameTerminalSudoExec, []byte(`{"command":"prompt-test"}`)); !result.IsError || !strings.Contains(result.Text, "requires a password") {
		t.Fatal(result.Text)
	}
}

func TestAgentShellOpenFailure(t *testing.T) {
	world := newAgentWorld(t)
	world.options.AllowShell = true
	b, call := testAgentDispatch(t, world)
	ctx := gate.WithOutputOwner(context.Background(), "client")
	// The test server refuses PTY requests until it has a shell handler.
	result := call(ctx, tools.NameTerminalShellOpen, []byte("{}"))
	if !result.IsError || !strings.Contains(result.Text, "request pty") {
		t.Fatalf("expected failed PTY request, got %s", result.Text)
	}
	b.mu.Lock()
	jobs, entry := len(b.jobs), b.entries["host_web"]
	b.mu.Unlock()
	if jobs != 0 || entry == nil {
		t.Fatalf("jobs=%d, host retained=%t", jobs, entry != nil)
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.active != 0 {
		t.Fatalf("failed shell retained %d uses", entry.active)
	}
}

func TestAgentPersistentShell(t *testing.T) {
	world := newAgentWorld(t)
	world.server.shellHandler = func(ch ssh.Channel) {
		reader := bufio.NewReader(ch)
		for i := 1; ; i++ {
			line, err := reader.ReadString('\r')
			if err != nil {
				return
			}
			fmt.Fprintf(ch, "line %d: %s\n", i, strings.TrimSuffix(line, "\r"))
		}
	}
	b, call := testAgentDispatch(t, world)
	ctx := gate.WithOutputOwner(context.Background(), "first")
	other := gate.WithOutputOwner(context.Background(), "second")
	open := func() string {
		result := call(ctx, tools.NameTerminalShellOpen, []byte("{}"))
		var job struct {
			ID string `json:"job_id"`
		}
		if result.IsError || json.Unmarshal(result.Structured, &job) != nil || job.ID == "" {
			t.Fatalf("open: %s", result.Text)
		}
		return job.ID
	}
	id := open()
	job := []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	input := []byte(fmt.Sprintf(`{"job_id":%q,"data":"hello","enter":true}`, id))
	if !call(other, tools.NameTerminalShellSend, input).IsError || !call(other, tools.NameTerminalPoll, job).IsError || !call(other, tools.NameTerminalStop, job).IsError {
		t.Fatal("shell shared between clients")
	}
	for i := 0; i < 2; i++ {
		if result := call(ctx, tools.NameTerminalShellSend, input); result.IsError {
			t.Fatal(result.Text)
		}
	}
	audit, err := b.auditLog.Audit(1)
	if err != nil || len(audit) != 1 || audit[0].HostID != "host_web" || !strings.Contains(audit[0].Summary, id) ||
		!strings.Contains(audit[0].Summary, "5 bytes") || !strings.Contains(audit[0].Summary, "enter=true") || strings.Contains(audit[0].Summary, "hello") {
		t.Fatalf("unexpected input audit: %v, %v", audit, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		result := call(ctx, tools.NameTerminalPoll, job)
		if strings.Contains(result.Text, "line 2: hello") {
			break
		}
		if result.IsError || time.Now().After(deadline) {
			t.Fatal(result.Text)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if call(ctx, tools.NameTerminalStop, job).IsError || !call(ctx, tools.NameTerminalShellSend, input).IsError {
		t.Fatal("shell not stopped")
	}
	id = open()
	active := b.findJob(id)
	job = []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	if err := b.auditLog.SetSetting(agentModeSetting, "ask"); err != nil {
		t.Fatal(err)
	}
	if !call(ctx, tools.NameTerminalShellOpen, []byte("{}")).Denied {
		t.Fatal("shell survived downgrade")
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("job still running")
	}
	if !call(ctx, tools.NameTerminalPoll, job).IsError {
		t.Fatal("shell output readable after access downgrade")
	}
	if err := b.auditLog.SetSetting(agentModeSetting, "allow-all"); err != nil {
		t.Fatal(err)
	}
	id = open()
	active = b.findJob(id)
	saveAgentState(t, world, false)
	job = []byte(fmt.Sprintf(`{"job_id":%q}`, id))
	if !call(ctx, tools.NameTerminalPoll, job).IsError {
		t.Fatal("shell output readable after host revocation")
	}
	select {
	case <-active.done:
	case <-time.After(time.Second):
		t.Fatal("shell still running on a revoked host")
	}
}
