package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"

	"motty/internal/ai/gate"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

type desktopSFTPTestRemote struct {
	*workbenchSFTPRemote
	failPromotion atomic.Bool
}

func (r *desktopSFTPTestRemote) Rename(oldPath, newPath string) error {
	if r.failPromotion.Load() && strings.HasSuffix(oldPath, ".part") {
		return os.ErrPermission
	}
	return r.workbenchSFTPRemote.Rename(oldPath, newPath)
}
func (r *desktopSFTPTestRemote) PosixRename(oldPath, newPath string) error {
	return r.Rename(oldPath, newPath)
}

type revocableDesktopSFTPRemote struct {
	*workbenchSFTPRemote
	started, closed      chan struct{}
	startOnce, closeOnce sync.Once
}

func (r *revocableDesktopSFTPRemote) Lstat(name string) (os.FileInfo, error) {
	r.startOnce.Do(func() { close(r.started) })
	<-r.closed
	return nil, os.ErrClosed
}

func (r *revocableDesktopSFTPRemote) Close() error {
	r.closeOnce.Do(func() { close(r.closed) })
	return r.workbenchSFTPRemote.Close()
}

type revocableDesktopSFTPUploadRemote struct {
	*revocableDesktopSFTPRemote
	opened chan string
	stall  bool
}

func (r revocableDesktopSFTPUploadRemote) Lstat(name string) (os.FileInfo, error) {
	return r.workbenchSFTPRemote.Lstat(name)
}

func (r revocableDesktopSFTPUploadRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	f, err := r.workbenchSFTPRemote.OpenTransferFile(name, flags)
	if err != nil || flags == os.O_RDONLY {
		return f, err
	}
	select {
	case r.opened <- name:
	default:
	}
	if !r.stall {
		return f, nil
	}
	return &revocableDesktopSFTPFile{TransferFile: f, remote: r.revocableDesktopSFTPRemote}, nil
}

type revocableDesktopSFTPFile struct {
	sftpclient.TransferFile
	remote *revocableDesktopSFTPRemote
}

func (f *revocableDesktopSFTPFile) Write([]byte) (int, error) {
	r := f.remote
	r.startOnce.Do(func() { close(r.started) })
	<-r.closed
	return 0, os.ErrClosed
}

type desktopSFTPStalledConnection struct {
	Connection
	started chan struct{}
	resume  <-chan struct{}
}

func (c desktopSFTPStalledConnection) openDesktopSFTP(ctx context.Context) (sftpclient.Remote, error) {
	close(c.started)
	select {
	case <-c.resume:
		return c.Connection.OpenSFTP()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func waitDesktopSFTPStarted(t *testing.T, state *State, started <-chan struct{}) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		state.Wake()
		select {
		case <-started:
			return
		case <-deadline:
			t.Fatal("SFTP task did not reach the expected stage")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func waitDesktopSFTPState(t *testing.T, state *State, hub *AIHub, want string) {
	t.Helper()
	hub.mu.Lock()
	task := hub.fileTasks[len(hub.fileTasks)-1]
	hub.mu.Unlock()
	for deadline := time.Now().Add(time.Second); ; {
		state.Wake()
		task.mu.Lock()
		done, taskState := task.done, task.value.State
		task.mu.Unlock()
		if done {
			if taskState != want {
				t.Fatalf("task state = %q, want %q", taskState, want)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("task retained its slot")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMCPHTTPBinarySFTP(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MOTTY_HTTP_MCP_TRANSFER_ROOT", root)
	world, options := newWorld(t)
	options.Invalidate = func() {}
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return root, nil }
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	conn := connect(t, state, world)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	conn.shell(t).say("\x1b[0m")
	state.Wake()
	state.sessions[0].host.CatalogID = "test-sftp-host"
	if state.sessions[0].HostID == 0 {
		state.sessions[0].HostID = 1
	}
	state.hosts = append(state.hosts, state.sessions[0].host)
	state.agentHosts = map[string]bool{}
	remote := &desktopSFTPTestRemote{workbenchSFTPRemote: &workbenchSFTPRemote{
		cwd: "/", files: map[string][]byte{}, entries: map[string][]os.FileInfo{"/": {}},
	}}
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
	call := func(name string, a any, answer ...bool) mcpHTTPTestResult {
		t.Helper()
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return mcpHTTPToolCall(t, state, hub.Address(), state.ai.mcpToken, name, string(raw), answer...)
	}
	args := func(local, remote string) map[string]string {
		return map[string]string{"session": hubHandle(1, sessionHandle(state.sessions[0].ID)), "local_path": local, "remote_path": remote}
	}
	src, dst := filepath.Join(root, "source.zip"), filepath.Join(root, "roundtrip.zip")
	original := []byte{0, 255, 128, 13, 10, 0, 42}
	if err := os.WriteFile(src, original, 0600); err != nil {
		t.Fatal(err)
	}
	for _, spec := range hub.catalog(gate.ModeObserve) {
		if spec.Name == "sftp_upload" || spec.Name == "sftp_download" {
			t.Fatal("Observe offers a transfer tool")
		}
	}
	clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAsk)
	hasUpload := func() bool {
		for _, spec := range hub.catalog(gate.ModeAsk) {
			if spec.Name == "sftp_upload" {
				return true
			}
		}
		return false
	}
	if hasUpload() {
		t.Fatal("old environment variable alone opened access")
	}
	endpoint, token := hub.Address(), state.ai.mcpToken
	state.Click(hitAISetMCPTransferChoose)
	state.Wake()
	if state.ai.settings.mcpTransferRoot != root || !hasUpload() {
		t.Fatalf("directory picker did not enable transfers: %q, %v", state.ai.settings.mcpTransferRoot, hasUpload())
	}
	if hub.Address() != endpoint || state.ai.mcpToken != token {
		t.Fatal("the HTTP server endpoint changed")
	}
	if r := call("sftp_upload", args(src, "/bundle.zip"), false); !r.IsError || !strings.Contains(strings.ToLower(r.Content[0].Text), "declined") {
		t.Fatalf("Ask did not reject after approval: %+v", r)
	}
	// Poll a queued transfer so tests can start several before waiting for them.
	waitForTransfer := func(t *testing.T, result mcpHTTPTestResult, want string) {
		t.Helper()
		if result.IsError {
			t.Fatal(result.Content[0].Text)
		}
		var task gate.Transfer
		if err := json.Unmarshal([]byte(result.Content[0].Text), &task); err != nil || task.ID == "" {
			t.Fatalf("bad task: %s (%v)", result.Content[0].Text, err)
		}
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
			result = call("transfer_status", map[string]string{"transfer_id": task.ID})
			if result.IsError {
				t.Fatalf("status: %s", result.Content[0].Text)
			}
			if err := json.Unmarshal([]byte(result.Content[0].Text), &task); err != nil {
				t.Fatal(err)
			}
			switch task.State {
			case "completed", "failed", "canceled":
				if task.State != want {
					t.Fatalf("%s: want %s, got %+v", task.Direction, want, task)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("transfer did not settle: %+v", task)
	}
	wait := func(name, local, remote, want string, replace bool, answer ...bool) {
		t.Helper()
		arguments := args(local, remote)
		if replace {
			arguments["existing"] = "replace"
		}
		waitForTransfer(t, call(name, arguments, answer...), want)
	}
	wait("sftp_upload", src, "/bundle.zip", "completed", false, true)
	clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAllowAll)
	state.Click(hitAISetConfirmAction)
	state.Wake()
	s := &state.sessions[0]
	for name, flag := range map[string]*bool{
		"host interactive only":   &s.host.InteractiveOnly,
		"host device console":     &s.host.DeviceConsole,
		"dialed interactive only": &s.interactiveOnly,
		"dialed device console":   &s.deviceConsole,
	} {
		*flag = true
		r := call("sftp_download", args(dst, "/bundle.zip"))
		*flag = false
		if !r.IsError {
			t.Fatalf("accepted SFTP with %s", name)
		}
	}
	s.containerCommand = "docker exec -it web bash"
	if r := call("sftp_download", args(dst, "/bundle.zip")); !r.IsError {
		t.Fatal("accepted SFTP for a container shell")
	}
	s.containerCommand = ""
	s.commandSeesHostFiles = false
	if r := call("sftp_download", args(filepath.Join(root, "..", "outside.zip"), "/bundle.zip")); !r.IsError {
		t.Fatal("accepted path outside transfer root")
	}

	wait("sftp_download", dst, "/bundle.zip", "completed", false)
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("round trip bytes = %v (%v)", got, err)
	}
	wait("sftp_download", dst, "/bundle.zip", "failed", false)
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, original) {
		t.Fatalf("existing download was modified: %v", got)
	}
	wait("sftp_upload", src, "/bundle.zip", "failed", false)
	replacement := []byte{55, 0, 255, 13, 10}
	if err := os.WriteFile(src, replacement, 0600); err != nil {
		t.Fatal(err)
	}
	wait("sftp_upload", src, "/bundle.zip", "completed", true)
	wait("sftp_download", dst, "/bundle.zip", "completed", true)
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, replacement) {
		t.Fatalf("replacement bytes = %v (%v)", got, err)
	}
	remote.failPromotion.Store(true)
	if err := os.WriteFile(src, original, 0600); err != nil {
		t.Fatal(err)
	}
	wait("sftp_upload", src, "/bundle.zip", "failed", true)
	remote.mu.Lock()
	preserved := bytes.Equal(remote.files["/bundle.zip"], replacement)
	remote.mu.Unlock()
	if !preserved {
		t.Fatal("failed replacement modified the remote destination")
	}

	conn.mu.Lock()
	conn.sftpErr = errors.New("fixture: SFTP unavailable")
	conn.mu.Unlock()
	wait("sftp_upload", src, "/not-uploaded.zip", "failed", false)
	conn.mu.Lock()
	scpOpens := conn.scpOpens
	conn.mu.Unlock()
	if scpOpens != 0 {
		t.Fatal("transfer fell back to SCP")
	}
	for _, revoke := range []string{"directory", "level"} {
		t.Run("revoke "+revoke+" during startup", func(t *testing.T) {
			stalled := desktopSFTPStalledConnection{Connection: conn, started: make(chan struct{})}
			state.sessions[0].conn = stalled
			defer func() { state.sessions[0].conn = conn }()
			if r := call("sftp_upload", args(src, "/never-started.zip")); r.IsError {
				t.Fatal(r.Content[0].Text)
			}
			waitDesktopSFTPStarted(t, state, stalled.started)
			switch revoke {
			case "directory":
				state.Click(hitAISetMCPTransferClear)
			case "level":
				clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeObserve)
			}
			state.Wake()
			waitDesktopSFTPState(t, state, hub, "canceled")
			select {
			case <-conn.shell(t).Done():
				t.Fatal("revocation closed the SSH shell")
			default:
			}
			switch revoke {
			case "directory":
				state.Click(hitAISetMCPTransferChoose)
			case "level":
				clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAllowAll)
				state.Click(hitAISetConfirmAction)
			}
			state.Wake()
		})
	}

	remote.failPromotion.Store(false)
	t.Run("revoke directory during upload write", func(t *testing.T) {
		blocked := revocableDesktopSFTPUploadRemote{
			revocableDesktopSFTPRemote: &revocableDesktopSFTPRemote{
				workbenchSFTPRemote: remote.workbenchSFTPRemote,
				started:             make(chan struct{}), closed: make(chan struct{}),
			},
			opened: make(chan string, 1), stall: true,
		}
		t.Cleanup(func() { _ = blocked.Close() })
		conn.mu.Lock()
		conn.sftp, conn.sftpErr = blocked, nil
		conn.mu.Unlock()
		const target = "/blocked-upload.zip"
		if r := call("sftp_upload", args(src, target)); r.IsError {
			t.Fatal(r.Content[0].Text)
		}
		waitDesktopSFTPStarted(t, state, blocked.started)
		state.Click(hitAISetMCPTransferClear)
		state.Wake()
		waitDesktopSFTPState(t, state, hub, "canceled")
		if _, err := blocked.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("revoked upload promoted its destination: %v", err)
		}
		select {
		case <-conn.shell(t).Done():
			t.Fatal("revocation closed the SSH shell")
		default:
		}
		oldStage := <-blocked.opened
		state.Click(hitAISetMCPTransferChoose)
		state.Wake()
		retry := blocked
		retry.stall = false
		conn.mu.Lock()
		conn.sftp = retry
		conn.mu.Unlock()
		wait("sftp_upload", src, target, "completed", false)
		select {
		case stage := <-blocked.opened:
			if stage == oldStage {
				t.Fatal("new upload reused the canceled upload's staging path")
			}
		default:
			t.Fatal("new upload did not open a staging file")
		}
	})

	t.Run("revoke directory during upload write with direct overwrite enabled", func(t *testing.T) {
		prevGlobal := state.sftpDirectOverwrite
		session, ok := state.sessionByIDPointer(state.activeSessionID)
		if !ok {
			t.Fatal("active session missing")
		}
		prevHost := session.host.SFTPDirectOverwrite
		state.sftpDirectOverwrite = true
		session.host.SFTPDirectOverwrite = true
		t.Cleanup(func() {
			state.sftpDirectOverwrite = prevGlobal
			session.host.SFTPDirectOverwrite = prevHost
		})

		blocked := revocableDesktopSFTPUploadRemote{
			revocableDesktopSFTPRemote: &revocableDesktopSFTPRemote{
				workbenchSFTPRemote: remote.workbenchSFTPRemote,
				started:             make(chan struct{}), closed: make(chan struct{}),
			},
			opened: make(chan string, 1), stall: true,
		}
		t.Cleanup(func() { _ = blocked.Close() })
		const target = "/direct-isolated-target.zip"
		remote.mu.Lock()
		remote.files[target] = []byte("keep-before-revocation")
		remote.entries["/"] = append(remote.entries["/"], workbenchFileInfo{name: "direct-isolated-target.zip", size: 22, mode: 0o644, when: time.Unix(1_700_000_000, 0)})
		remote.mu.Unlock()
		conn.mu.Lock()
		conn.sftp, conn.sftpErr = blocked, nil
		conn.mu.Unlock()

		replaceArgs := args(src, target)
		replaceArgs["existing"] = "replace"
		if r := call("sftp_upload", replaceArgs); r.IsError {
			t.Fatal(r.Content[0].Text)
		}
		waitDesktopSFTPStarted(t, state, blocked.started)
		state.Click(hitAISetMCPTransferClear)
		state.Wake()
		waitDesktopSFTPState(t, state, hub, "canceled")

		remote.mu.Lock()
		got := string(remote.files[target])
		remote.mu.Unlock()
		if got != "keep-before-revocation" {
			t.Fatalf("revoked upload modified destination under direct overwrite: got %q", got)
		}
		oldStage := <-blocked.opened
		if oldStage == target || !strings.Contains(oldStage, ".motty.") {
			t.Fatalf("isolated upload bypassed staging under direct overwrite: opened %q", oldStage)
		}

		state.Click(hitAISetMCPTransferChoose)
		state.Wake()
		retry := blocked
		retry.stall = false
		conn.mu.Lock()
		conn.sftp = retry
		conn.mu.Unlock()
		wait("sftp_upload", src, target, "completed", true)
		select {
		case stage := <-blocked.opened:
			if stage == oldStage || stage == target {
				t.Fatalf("retry upload reused canceled stage or bypassed staging: stage=%q oldStage=%q", stage, oldStage)
			}
		default:
			t.Fatal("retry upload did not open an isolated staging file")
		}
	})

	t.Run("revoke directory during transfer", func(t *testing.T) {
		blocked := &revocableDesktopSFTPRemote{workbenchSFTPRemote: remote.workbenchSFTPRemote,
			started: make(chan struct{}), closed: make(chan struct{})}
		t.Cleanup(func() { _ = blocked.Close() })
		conn.mu.Lock()
		conn.sftp, conn.sftpErr = blocked, nil
		conn.mu.Unlock()
		blockedDst := filepath.Join(root, "canceled.zip")
		r := call("sftp_download", args(blockedDst, "/bundle.zip"))
		if r.IsError {
			t.Fatal(r.Content[0].Text)
		}
		var value gate.Transfer
		if err := json.Unmarshal([]byte(r.Content[0].Text), &value); err != nil {
			t.Fatal(err)
		}
		waitDesktopSFTPStarted(t, state, blocked.started)
		state.Click(hitAISetMCPTransferClear)
		state.Wake()
		if state.ai.settings.mcpTransferRoot != "" {
			t.Fatal("transfer directory was not removed")
		}
		select {
		case <-blocked.closed:
		case <-time.After(time.Second):
			t.Fatal("revocation left the active SFTP connection open")
		}
		waitDesktopSFTPState(t, state, hub, "canceled")
		if _, err := os.Stat(blockedDst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("revoked download left a destination: %v", err)
		}
		state.Click(hitAISetMCPTransferChoose)
		state.Wake()
		if r := call("transfer_status", map[string]string{"transfer_id": value.ID}); !r.IsError {
			t.Fatal("revoked task status is still visible")
		}
	})

	conn.mu.Lock()
	conn.sftp, conn.sftpErr = remote, nil
	conn.mu.Unlock()
	for _, name := range []string{"sftp_upload", "sftp_download"} {
		t.Run(name+" after closing proactive host access", func(t *testing.T) {
			state.applyAgentHostMode(agentHostModeAll)
			resume := make(chan struct{})
			stalled := desktopSFTPStalledConnection{Connection: conn, started: make(chan struct{}), resume: resume}
			state.sessions[0].conn = stalled
			defer func() { state.sessions[0].conn = conn }()
			local, target := src, "/existing-session.zip"
			if name == "sftp_download" {
				local, target = filepath.Join(root, "existing-session.zip"), "/bundle.zip"
			}
			r := call(name, args(local, target))
			if r.IsError {
				t.Fatal(r.Content[0].Text)
			}
			var value gate.Transfer
			if err := json.Unmarshal([]byte(r.Content[0].Text), &value); err != nil {
				t.Fatal(err)
			}
			waitDesktopSFTPStarted(t, state, stalled.started)
			state.applyAgentHostMode(agentHostModeNone)
			if state.agentHosts["test-sftp-host"] {
				t.Fatal("host grant was not removed")
			}
			close(resume)
			waitDesktopSFTPState(t, state, hub, "completed")
			if r := call("transfer_status", map[string]string{"transfer_id": value.ID}); r.IsError {
				t.Fatal(r.Content[0].Text)
			}
		})
	}

	t.Run("remote path conflicts across ad hoc sessions", func(t *testing.T) {
		state.startupReuse = false
		resume := make(chan struct{})
		// Open a fresh tab and hold its upload until the competing requests have arrived.
		upload := func(address string) mcpHTTPTestResult {
			t.Helper()
			state.connectParsed(connection{target: target{host: address, port: 22}})
			session := &state.sessions[len(state.sessions)-1]
			c := session.conn.(*fakeConn)
			c.sftp = &workbenchSFTPRemote{cwd: "/", files: map[string][]byte{}, entries: map[string][]os.FileInfo{"/": {}}}
			c.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			state.Wake()
			c.shell(t).say("\x1b[0m")
			state.Wake()
			stalled := desktopSFTPStalledConnection{Connection: c, started: make(chan struct{}), resume: resume}
			session.conn = stalled
			a := args(src, "/shared.zip")
			a["session"] = hubHandle(1, sessionHandle(session.ID))
			r := call("sftp_upload", a)
			if !r.IsError {
				waitDesktopSFTPStarted(t, state, stalled.started)
			}
			return r
		}
		first := upload("one.example.com")
		if r := upload("one.example.com"); !r.IsError || !strings.Contains(r.Content[0].Text, "overlapping path") {
			t.Fatalf("same host: %s", r.Content[0].Text)
		}
		second := upload("two.example.com")
		close(resume)
		waitForTransfer(t, first, "completed")
		waitForTransfer(t, second, "completed")
	})

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	hub.mu.Lock()
	previous := hub.fileScope
	hub.mu.Unlock()
	state.Click(hitAISetMCPTransferClear)
	state.Wake()
	if state.ai.settings.mcpTransferRoot != "" || hasUpload() || previous.ctx.Err() == nil {
		t.Fatal("removing the directory did not revoke the transfer grant")
	}
	if hub.Address() != endpoint || state.ai.mcpToken != token {
		t.Fatal("removing the grant restarted the HTTP server")
	}
}
