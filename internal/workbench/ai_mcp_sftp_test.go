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
}

func (c desktopSFTPStalledConnection) openDesktopSFTP(ctx context.Context) (sftpclient.Remote, error) {
	close(c.started)
	<-ctx.Done()
	return nil, ctx.Err()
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

func waitDesktopSFTPCanceled(t *testing.T, hub *AIHub) {
	t.Helper()
	hub.mu.Lock()
	task := hub.fileTasks[len(hub.fileTasks)-1]
	hub.mu.Unlock()
	for deadline := time.Now().Add(time.Second); ; {
		task.mu.Lock()
		done, state := task.done, task.value.State
		task.mu.Unlock()
		if done {
			if state != "canceled" {
				t.Fatalf("revoked task state = %q", state)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("revoked task retained its slot")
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
	state.agentHosts = map[string]bool{"test-sftp-host": true}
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
	wait := func(name, local, remote, want string, replace bool, answer ...bool) {
		t.Helper()
		arguments := args(local, remote)
		if replace {
			arguments["existing"] = "replace"
		}
		result := call(name, arguments, answer...)
		if result.IsError {
			t.Fatalf("%s returned %s", name, result.Content[0].Text)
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
					t.Fatalf("%s: want %s, got %+v", name, want, task)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("transfer did not settle: %+v", task)
	}
	wait("sftp_upload", src, "/bundle.zip", "completed", false, true)
	clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAllowAll)
	state.Click(hitAISetConfirmAction)
	state.Wake()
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
			waitDesktopSFTPCanceled(t, hub)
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

	t.Run("revoke host during upload write", func(t *testing.T) {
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
		state.applyAgentHostMode(agentHostModeNone)
		waitDesktopSFTPCanceled(t, hub)
		if _, err := blocked.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("revoked upload promoted its destination: %v", err)
		}
		select {
		case <-conn.shell(t).Done():
			t.Fatal("revocation closed the SSH shell")
		default:
		}
		oldStage := <-blocked.opened
		state.applyAgentHostMode(agentHostModeAll)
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

	t.Run("revoke host during transfer", func(t *testing.T) {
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
		state.applyAgentHostMode(agentHostModeNone)
		if state.agentHosts["test-sftp-host"] {
			t.Fatal("host grant was not removed")
		}
		select {
		case <-blocked.closed:
		case <-time.After(time.Second):
			t.Fatal("revocation left the active SFTP connection open")
		}
		waitDesktopSFTPCanceled(t, hub)
		if _, err := os.Stat(blockedDst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("revoked download left a destination: %v", err)
		}
		if r := call("transfer_status", map[string]string{"transfer_id": value.ID}); !r.IsError {
			t.Fatal("revoked task status is still visible")
		}
	})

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
