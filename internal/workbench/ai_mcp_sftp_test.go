package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/sshconn"
)

func TestMCPHTTPBinarySFTP(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MOTTY_HTTP_MCP_TRANSFER_ROOT", root)
	world, options := newWorld(t)
	options.Invalidate = func() {}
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
	remote := &workbenchSFTPRemote{
		cwd: "/", files: map[string][]byte{}, entries: map[string][]os.FileInfo{"/": {}},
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
	if r := call("sftp_upload", args(src, "/bundle.zip"), false); !r.IsError || !strings.Contains(strings.ToLower(r.Content[0].Text), "declined") {
		t.Fatalf("Ask did not reject after approval: %+v", r)
	}
	wait := func(name, local, remote, want string, answer ...bool) {
		t.Helper()
		result := call(name, args(local, remote), answer...)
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
	wait("sftp_upload", src, "/bundle.zip", "completed", true)
	clickSettingsChoiceFirst(t, state, state.messages.AISettings.MCPModeAllowAll)
	state.Click(hitAISetConfirmAction)
	state.Wake()
	if r := call("sftp_download", args(filepath.Join(root, "..", "outside.zip"), "/bundle.zip")); !r.IsError {
		t.Fatal("accepted path outside transfer root")
	}

	wait("sftp_download", dst, "/bundle.zip", "completed")
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("round trip bytes = %v (%v)", got, err)
	}
	wait("sftp_download", dst, "/bundle.zip", "failed")
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, original) {
		t.Fatalf("existing download was modified: %v", got)
	}
	wait("sftp_upload", src, "/bundle.zip", "failed")
	conn.mu.Lock()
	conn.sftpErr = errors.New("fixture: SFTP unavailable")
	conn.mu.Unlock()
	wait("sftp_upload", src, "/not-uploaded.zip", "failed")
	conn.mu.Lock()
	defer conn.mu.Unlock()
	if conn.scpOpens != 0 {
		t.Fatal("transfer fell back to SCP")
	}
}
