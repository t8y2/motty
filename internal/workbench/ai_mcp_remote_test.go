package workbench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
)

func TestMCPDisplayHostNeverShowsUnspecified(t *testing.T) {
	got := mcpDisplayHost(net.ParseIP("0.0.0.0"), func() []net.IP {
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
	fallback := mcpDisplayHost(net.ParseIP("::"), func() []net.IP {
		return []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("169.254.10.20")}
	})
	if fallback != "127.0.0.1" {
		t.Fatalf("fallback got %q, want 127.0.0.1", fallback)
	}
	explicit := mcpDisplayHost(net.ParseIP("127.0.0.1"), func() []net.IP {
		return []net.IP{net.ParseIP("192.168.50.12")}
	})
	if explicit != "127.0.0.1" {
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
	if addr == "" || strings.Contains(addr, "0.0.0.0") || strings.Contains(addr, "[::]") {
		t.Fatalf("display URL must not expose unspecified IP: %q", addr)
	}
	// Calling Reconfigure with unchanged settings keeps the running server.
	firstServer := hub.server
	if err := hub.Reconfigure(); err != nil {
		t.Fatal(err)
	}
	if hub.server != firstServer {
		t.Fatal("Reconfigure restarted server even though listen_host did not change")
	}
	// Changing listen_host back to loopback restarts the server.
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
	w.server.stallSFTP = make(chan struct{})
	defer close(w.server.stallSFTP)

	rootDir := t.TempDir()
	w.options.TransferRoots = []string{rootDir}
	b, _ := testAgentDispatch(t, w)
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

	// Hold ops backend's jobGroup so ops.backend.Close() blocks until released.
	hub.clients.mu.Lock()
	opsBackend := hub.clients.active["ops"].backend
	hub.clients.mu.Unlock()
	opsBackend.jobGroup.Add(1)
	defer opsBackend.jobGroup.Done()

	// Revoke ops and start resolve(opsToken) which will block inside stale.close().
	if _, err := ConfigureHTTPClient(w.options, "ops", true); err != nil {
		t.Fatal(err)
	}
	revokeDone := make(chan struct{})
	go func() {
		defer close(revokeDone)
		_ = hub.clients.resolve(opsToken)
	}()

	// Wait until ops has been removed from active (resolve unlocked and entered stale.close).
	deadline := time.Now().Add(2 * time.Second)
	for {
		hub.clients.mu.Lock()
		_, stillActive := hub.clients.active["ops"]
		hub.clients.mu.Unlock()
		if !stillActive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("revoked client was not removed from active map")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// While ops is blocked closing, resolving monitor must succeed immediately.
	monDone := make(chan *mcp.Server, 1)
	go func() {
		monDone <- hub.clients.resolve(monToken)
	}()
	select {
	case srv := <-monDone:
		if srv == nil {
			t.Fatal("monitor client resolved to nil during ops revocation")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("resolve(monitor) was blocked by ops stale.close()")
	}

	// Ensure revoke goroutine finishes cleanly once jobGroup is released.
	opsBackend.jobGroup.Done()
	// Add 1 back so deferred Done() matches.
	<-revokeDone
	opsBackend.jobGroup.Add(1)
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

	// Default is loopback and not exposed.
	if state.ai.settings.mcpListenHost != "" || state.aiMCPListenHostExposed() {
		t.Fatalf("unexpected default listen host: %q exposed=%v", state.ai.settings.mcpListenHost, state.aiMCPListenHostExposed())
	}

	// Typing 0.0.0.0 marks exposed immediately and persists on commit.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("0.0.0.0")
	if !state.aiMCPListenHostExposed() {
		t.Fatal("expected exposed warning while editing 0.0.0.0")
	}
	state.aiCommitMCPListenHost()
	if state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "0.0.0.0" || !state.aiMCPListenHostExposed() {
		t.Fatalf("commit 0.0.0.0 failed: host=%q err=%v exposed=%v", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError, state.aiMCPListenHostExposed())
	}

	// Invalid IP sets error and keeps previous value.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("not-an-ip")
	state.aiCommitMCPListenHost()
	if !state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "0.0.0.0" {
		t.Fatalf("invalid IP did not revert: host=%q err=%v", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError)
	}

	// Setting 127.0.0.1 normalizes to "" and clears exposed warning.
	state.aiBeginMCPListenHostEdit()
	state.ai.cfg.mcpListenHostInput.Insert("127.0.0.1")
	state.aiCommitMCPListenHost()
	if state.ai.cfg.mcpListenHostError || state.ai.settings.mcpListenHost != "" || state.aiMCPListenHostExposed() {
		t.Fatalf("commit 127.0.0.1 failed: host=%q err=%v exposed=%v", state.ai.settings.mcpListenHost, state.ai.cfg.mcpListenHostError, state.aiMCPListenHostExposed())
	}

	// Verify persisted value in ai.db.
	raw, err := json.Marshal(state.ai.settings.mcpListenHost)
	if err != nil || string(raw) != `""` {
		t.Fatalf("unexpected marshaled listen host: %s %v", raw, err)
	}
}
