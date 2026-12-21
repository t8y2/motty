package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"

	"motty/internal/configstore"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

type shellProfileTestShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (s *shellProfileTestShell) Kind() shellkind.Kind {
	return s.kind
}

type shellProfileTestConn struct {
	*fakeConn
	mu          sync.Mutex
	shellKind   shellkind.Kind
	probePath   string
	probeKind   shellkind.Kind
	probeErr    error
	ptyLine     string
	ptyOK       bool
	uploadLine  string
	uploadErr   error
	reloadLine  string
	reloadErr   error
	uploadCalls [][][]byte
	reloadCalls [][][]byte
}

func newShellProfileTestConn(shellKind shellkind.Kind) *shellProfileTestConn {
	return &shellProfileTestConn{
		fakeConn: &fakeConn{
			status: sshconn.Status{
				Phase:         sshconn.PhaseConnected,
				ServerVersion: "SSH-2.0-OpenSSH_9.6p1",
			},
		},
		shellKind: shellKind,
		probePath: "/bin/bash",
		probeKind: shellkind.POSIX,
	}
}

func (c *shellProfileTestConn) OpenShell(config sshconn.ShellConfig) (Shell, error) {
	shell, err := c.fakeConn.OpenShell(config)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	kind := c.shellKind
	c.mu.Unlock()
	return &shellProfileTestShell{fakeShell: shell.(*fakeShell), kind: kind}, nil
}

func (c *shellProfileTestConn) ProbeShellResult(context.Context) (string, shellkind.Kind, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.probePath, c.probeKind, c.probeErr
}

func (c *shellProfileTestConn) UploadIntegration(_ context.Context, shellPath, token, _ string, userScripts [][]byte) (string, error) {
	c.mu.Lock()
	cloned := make([][]byte, len(userScripts))
	for i, s := range userScripts {
		cloned[i] = bytes.Clone(s)
	}
	c.uploadCalls = append(c.uploadCalls, cloned)
	if c.uploadErr != nil {
		err := c.uploadErr
		c.mu.Unlock()
		return "", err
	}
	if shellPath != "/bin/bash" && shellPath != "/bin/zsh" {
		c.mu.Unlock()
		return "", sshconn.ErrIntegrationUnsupported
	}
	line := c.uploadLine
	if line == "" {
		line = " : motty-" + token + "; printf '\\033]7777;motty-ready;" + token + "\\007'\n"
	}
	c.mu.Unlock()
	return line, nil
}

func (c *shellProfileTestConn) UploadUserRC(_ context.Context, shellPath, token string, userScripts [][]byte) (string, error) {
	c.mu.Lock()
	cloned := make([][]byte, len(userScripts))
	for i, s := range userScripts {
		cloned[i] = bytes.Clone(s)
	}
	c.reloadCalls = append(c.reloadCalls, cloned)
	if c.reloadErr != nil {
		err := c.reloadErr
		c.mu.Unlock()
		return "", err
	}
	if shellPath != "/bin/bash" && shellPath != "/bin/zsh" {
		c.mu.Unlock()
		return "", sshconn.ErrIntegrationUnsupported
	}
	line := c.reloadLine
	if line == "" {
		line = " : motty-" + token + "; printf '\\033]7777;motty-ready;" + token + "\\007'\n"
	}
	c.mu.Unlock()
	return line, nil
}

func (c *shellProfileTestConn) PtyShellIntegration(string, string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ptyLine, c.ptyOK
}

func (c *shellProfileTestConn) ProbeUserShell(context.Context, string) string {
	return "/bin/bash"
}

func (c *shellProfileTestConn) uploaded() [][][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][][]byte, len(c.uploadCalls))
	copy(out, c.uploadCalls)
	return out
}

func (c *shellProfileTestConn) reloaded() [][][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][][]byte, len(c.reloadCalls))
	copy(out, c.reloadCalls)
	return out
}

func writeTempShellRC(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func waitShellProbeResult(t *testing.T, state *State, session *Session) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state.advanceInjection(session, state.now())
		if session.term.injection.probed {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for shell probe")
}

func TestShellProfileCRUDValidationAndSettingsSearch(t *testing.T) {
	options := freshOptions(t)
	rcPath := writeTempShellRC(t, ".sshrc", []byte("alias ll='ls -la'\n"))
	options.OpenFiles = func(opts app.OpenFileOptions) ([]string, error) {
		if !opts.ShowHiddenFiles {
			t.Fatal("OpenFiles must set ShowHiddenFiles=true")
		}
		return []string{rcPath}, nil
	}

	state := newTestState(t, options)
	foundSearch := false
	state.eachSettingsEntry(func(entry settingsEntry) {
		if entry.category == settingsConnection && entry.label == state.messages.ShellProfiles.Group {
			foundSearch = true
		}
	})
	if !foundSearch {
		t.Fatal("ShellProfiles.Group missing from settings search")
	}

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 6000})
	if _, ok := hitByID(&canvas, hitShellProfileAdd); ok {
		t.Fatal("Connection settings page should not list inline hitShellProfileAdd")
	}
	if _, ok := hitByID(&canvas, hitSettingsShellProfilesManage); !ok {
		t.Fatal("Connection settings did not paint hitSettingsShellProfilesManage")
	}

	state.Click(hitSettingsShellProfilesManage)
	if state.modal != modalSettingsManage {
		t.Fatalf("Manage opened modal %v, want modalSettingsManage", state.modal)
	}
	var manageCanvas gfx.Canvas
	state.Paint(&manageCanvas, gfx.Size{Width: 1400, Height: 1200})
	if _, ok := hitByID(&manageCanvas, hitShellProfileAdd); !ok {
		t.Fatal("Manage dialog did not paint hitShellProfileAdd")
	}

	// Open Add dialog and verify validation guards.
	state.Click(hitShellProfileAdd)
	if state.modal != modalShellProfile {
		t.Fatalf("modal = %v, want modalShellProfile", state.modal)
	}
	state.Click(hitShellProfileSubmit)
	if state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorName {
		t.Fatalf("empty name error = %q", state.shellProfileForm.dialogError)
	}

	typeInto(state, hitShellProfileName, "Base")
	state.Click(hitShellProfileSubmit)
	if state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorEmpty {
		t.Fatalf("empty body error = %q", state.shellProfileForm.dialogError)
	}

	typeInto(state, hitShellProfileEnv, "BAD-KEY=1")
	state.Click(hitShellProfileSubmit)
	if state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorEnv {
		t.Fatalf("invalid env error = %q", state.shellProfileForm.dialogError)
	}

	state.shellProfileForm.env = text.Editor{}
	state.shellProfileForm.env.Insert("FOO=bar\nAPP_MODE=dev")
	state.shellProfileForm.script = text.Editor{}
	state.shellProfileForm.script.Insert("alias gs='git status'\n")
	state.Click(hitShellProfileSubmit)
	if state.modal != modalSettingsManage || len(state.shellProfiles) != 1 {
		t.Fatalf("modal=%v len=%d after valid inline save, want modalSettingsManage", state.modal, len(state.shellProfiles))
	}
	if !state.shellProfiles[0].confirmed {
		t.Fatal("locally created shell profile should be confirmed")
	}

	// Local-file profile with env only and no file path must be rejected.
	state.Click(hitShellProfileAdd)
	state.shellProfileForm.source = shellProfileLocalFile
	typeInto(state, hitShellProfileName, "MissingFile")
	state.shellProfileForm.env = text.Editor{}
	state.shellProfileForm.env.Insert("LOCAL_ONLY=1")
	state.Click(hitShellProfileSubmit)
	if state.modal != modalShellProfile || state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorFileNotRegular {
		t.Fatalf("local file without path = (modal=%v, err=%q), want ErrorFileNotRegular", state.modal, state.shellProfileForm.dialogError)
	}
	state.closeModal()

	// readLocalRCFile rejects directories and FIFOs without blocking.
	if _, err := readLocalRCFile(t.TempDir()); !errors.Is(err, errShellRCNotRegular) {
		t.Fatalf("readLocalRCFile(dir) err = %v, want errShellRCNotRegular", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := exec.LookPath("mkfifo"); err == nil {
			fifoPath := filepath.Join(t.TempDir(), "test.fifo")
			if err := exec.Command("mkfifo", fifoPath).Run(); err == nil {
				if _, err := readLocalRCFile(fifoPath); !errors.Is(err, errShellRCNotRegular) {
					t.Fatalf("readLocalRCFile(fifo) err = %v, want errShellRCNotRegular", err)
				}
			}
		}
	}

	// Add a second profile backed by a local file.
	state.Click(hitShellProfileAdd)
	state.shellProfileForm.source = shellProfileLocalFile
	typeInto(state, hitShellProfileName, "Dotfiles")
	state.Click(hitShellProfileFileChoose)
	if state.shellProfileForm.localPath != rcPath {
		t.Fatalf("localPath = %q, want %q", state.shellProfileForm.localPath, rcPath)
	}
	state.shellProfileForm.env = text.Editor{}
	state.shellProfileForm.env.Insert("LOCAL_FLAG=1")
	state.Click(hitShellProfileSubmit)
	if state.modal != modalSettingsManage || len(state.shellProfiles) != 2 {
		t.Fatalf("modal=%v len(shellProfiles)=%d, want modalSettingsManage and 2", state.modal, len(state.shellProfiles))
	}
	state.Click(hitSettingsManageDone)
	if state.modal != modalNone {
		t.Fatalf("Done left modal=%v, want modalNone", state.modal)
	}

	// Verify persistence across reload.
	restored := newTestState(t, options)
	if len(restored.shellProfiles) != 2 {
		t.Fatalf("restored len = %d, want 2", len(restored.shellProfiles))
	}
	if restored.shellProfileLocalFiles[restored.shellProfiles[1].ID] != rcPath {
		t.Fatalf("restored localPath = %q, want %q", restored.shellProfileLocalFiles[restored.shellProfiles[1].ID], rcPath)
	}
	if !restored.shellProfiles[0].confirmed || !restored.shellProfiles[1].confirmed {
		t.Fatal("restored locally approved profiles should remain confirmed")
	}

	// Delete confirmation scrubs host references and local file mapping.
	id0 := restored.shellProfiles[0].ID
	id1 := restored.shellProfiles[1].ID
	host := Host{
		Label: "Web", Address: "web.example.com", User: "ops", Port: 22,
		Protocol: protocolSSH, ShellProfiles: []string{id0, id1},
	}
	host.finish()
	restored.hosts = []Host{host}
	restored.save()

	restored.askDeleteShellProfile(0)
	if restored.modal != modalDeleteRule || restored.ruleDelete.kind != ruleDeleteShellProfile || restored.ruleDelete.uses != 1 {
		t.Fatalf("unexpected delete dialog state: %+v", restored.ruleDelete)
	}
	restored.Click(hitRuleDeleteConfirm)
	if len(restored.shellProfiles) != 1 || restored.shellProfiles[0].ID != id1 {
		t.Fatalf("remaining profiles after delete = %+v", restored.shellProfiles)
	}
	if !slices.Equal(restored.hosts[0].ShellProfiles, []string{id1}) {
		t.Fatalf("host ShellProfiles after delete = %v, want [%s]", restored.hosts[0].ShellProfiles, id1)
	}
}

func TestShellProfileCloudSyncAndLocalTrust(t *testing.T) {
	options := freshOptions(t)
	rcPath := writeTempShellRC(t, ".sshrc", []byte("alias fromfile='echo FILE_OK'\n"))
	state := newTestState(t, options)

	inline := shellProfile{
		ID: "sprof_inline01", Name: "SyncedInline", Source: shellProfileInline,
		Env: "SYNCED_VAR=yes", Script: "alias s1='echo S1'\n", confirmed: true,
	}
	local := shellProfile{
		ID: "sprof_local01", Name: "LocalDotfiles", Source: shellProfileLocalFile,
		Env: "LOCAL_VAR=yes", confirmed: true,
	}
	state.shellProfiles = []shellProfile{inline, local}
	state.shellProfileLocalFiles = map[string]string{local.ID: rcPath}
	state.save()

	entries, _, _, err := splitState(state.snapshot(), newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var syncedRecords []configstore.Entry
	for _, entry := range entries {
		if entry.Kind == "shell-profile" {
			if strings.Contains(string(entry.Payload), rcPath) {
				t.Fatalf("device-local path leaked into synced record: %s", entry.Payload)
			}
			syncedRecords = append(syncedRecords, entry)
		}
		if entry.Kind == kindSetting && (entry.ID == "shell_profile_approvals" || entry.ID == "shell_profile_local_files") {
			t.Fatalf("device-local map %q leaked into synced settings", entry.ID)
		}
	}
	if len(syncedRecords) != 2 {
		t.Fatalf("synced shell-profile records = %d, want 2", len(syncedRecords))
	}

	// Simulate another device receiving the synced records without local approvals or local files.
	deviceB := newTestState(t, freshOptions(t))
	for _, rec := range syncedRecords {
		if !deviceB.syncScope.allowsRecord(rec.Kind) {
			t.Fatalf("syncScope excluded %s", rec.Kind)
		}
	}
	savedB := state.snapshot()
	savedB.ShellProfileApprovals = nil
	savedB.ShellProfileLocalFiles = nil
	deviceB.restoreShared(savedB)
	if len(deviceB.shellProfiles) != 2 {
		t.Fatalf("deviceB shellProfiles = %d, want 2", len(deviceB.shellProfiles))
	}
	if deviceB.shellProfiles[0].confirmed || deviceB.shellProfiles[1].confirmed {
		t.Fatal("synced profiles on new device must start unconfirmed")
	}

	// Connect SSH host bound to the unconfirmed profile -> skipped with warning.
	conn := newShellProfileTestConn(shellkind.POSIX)
	deviceB.options.Dial = func(sshconn.Config) Connection { return conn }
	host := Host{
		ID: 1, CatalogID: "h_sync", Label: "ProdBox", Group: "core", Tags: "prod, api", Color: "#ff0000",
		Address: "prod.example.com", User: "ops", Port: 22, Protocol: protocolSSH,
		ShellProfiles: []string{inline.ID},
	}
	host.finish()
	deviceB.hosts = []Host{host}
	session := deviceB.newHostSession(host)
	deviceB.openShell(session)
	waitShellProbeResult(t, deviceB, session)

	if len(conn.uploaded()) != 1 || len(conn.uploaded()[0]) != 0 {
		t.Fatalf("unconfirmed profile should upload 0 user scripts, got %v", conn.uploaded())
	}
	if !strings.Contains(deviceB.status, inline.Name) {
		t.Fatalf("expected warning naming unconfirmed profile %q in status, got %q", inline.Name, deviceB.status)
	}

	// Review and trust via dialog on Device B -> runs on next session.
	deviceB.openShellProfileDialog(inline.ID)
	deviceB.Click(hitShellProfileSubmit)
	if !deviceB.shellProfiles[0].confirmed {
		t.Fatal("profile should be confirmed after trusting in dialog")
	}

	conn2 := newShellProfileTestConn(shellkind.POSIX)
	deviceB.options.Dial = func(sshconn.Config) Connection { return conn2 }
	session2 := deviceB.newHostSession(host)
	deviceB.openShell(session2)
	waitShellProbeResult(t, deviceB, session2)
	calls := conn2.uploaded()
	if len(calls) != 1 || len(calls[0]) != 2 {
		t.Fatalf("trusted profile should upload [context, profile], got %d calls", len(calls))
	}
	if !strings.Contains(string(calls[0][0]), "MOTTY_HOST_TAGS='prod,api'") || !strings.Contains(string(calls[0][1]), "export SYNCED_VAR='yes'") {
		t.Fatalf("unexpected uploaded payloads: ctx=%q prof=%q", calls[0][0], calls[0][1])
	}
}

func TestShellProfileHostContextEscapingAndLayering(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	p1 := shellProfile{ID: "sprof_1", Name: "First", Source: shellProfileInline, Env: "Z_VAR=last\nA_VAR=first", Script: "alias one='echo 1'", confirmed: true}
	p2 := shellProfile{ID: "sprof_2", Name: "Second", Source: shellProfileInline, Script: "alias two='echo 2'", confirmed: true}
	state.shellProfiles = []shellProfile{p1, p2}

	host := Host{
		Label: "prod 'db' $(rm -rf /)", Group: "ops/main", Tags: "prod, blue", Color: "#ef4444",
		Protocol: protocolSSH, ShellProfiles: []string{"sprof_2", "sprof_1", "sprof_2"},
	}
	snap := state.buildShellEnvSnapshot(host)
	scripts, warnings := assembleShellEnvScripts(snap)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if len(scripts) != 3 {
		t.Fatalf("len(scripts) = %d, want 3 (ctx + p2 + p1)", len(scripts))
	}
	ctx := string(scripts[0])
	if !strings.Contains(ctx, `MOTTY_HOST_LABEL='prod '\''db'\'' $(rm -rf /)'`) {
		t.Fatalf("unsafe label escaping: %s", ctx)
	}
	if !strings.Contains(ctx, `MOTTY_HOST_TAGS='prod,blue'`) {
		t.Fatalf("unexpected tags export: %s", ctx)
	}
	if !strings.Contains(string(scripts[1]), "alias two='echo 2'") {
		t.Fatalf("scripts[1] should be p2: %s", scripts[1])
	}
	if !strings.Contains(string(scripts[2]), "export A_VAR='first'\nexport Z_VAR='last'\n") {
		t.Fatalf("scripts[2] should have sorted env exports: %s", scripts[2])
	}

	// Combined payload over 128 KiB is rejected cleanly.
	pBig := shellProfile{ID: "sprof_big", Name: "Huge", Source: shellProfileInline, Script: strings.Repeat("x", sshconn.MaxUserRCSize-10), confirmed: true}
	state.shellProfiles = append(state.shellProfiles, pBig)
	host.ShellProfiles = []string{"sprof_1", "sprof_big"}
	scripts, warnings = assembleShellEnvScripts(state.buildShellEnvSnapshot(host))
	if scripts != nil || len(warnings) == 0 || !strings.Contains(warnings[0], state.messages.ShellProfiles.WarnCombinedTooLarge) {
		t.Fatalf("oversize combined = (%v, %v), want WarnCombinedTooLarge", scripts, warnings)
	}
}

func TestHostEditorAndBatchEditShellProfiles(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	p1 := shellProfile{ID: "sprof_a", Name: "Alpha", Source: shellProfileInline, Script: "alias a=1", confirmed: true}
	p2 := shellProfile{ID: "sprof_b", Name: "Beta", Source: shellProfileInline, Script: "alias b=2", confirmed: true}
	state.shellProfiles = []shellProfile{p1, p2}

	state.openHostDialog()
	typeInto(state, hitDialogLabel, "App1")
	typeInto(state, hitDialogAddress, "app1.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.ensureHostShellProfilePicker()
	state.editor.shellProfiles.SetValues([]string{p2.ID, p1.ID})
	state.Click(hitDialogSubmit)
	if len(state.hosts) != 1 || !slices.Equal(state.hosts[0].ShellProfiles, []string{p2.ID, p1.ID}) {
		t.Fatalf("saved host ShellProfiles = %v, want [%s %s]", state.hosts, p2.ID, p1.ID)
	}

	// Reopening the host opens Advanced automatically and renders the picker.
	state.openEditHostID(state.hosts[0].ID)
	if !state.editor.advancedOpen {
		t.Fatal("advancedOpen should be true when host has ShellProfiles")
	}
	var dlgCanvas gfx.Canvas
	state.Paint(&dlgCanvas, gfx.Size{Width: 1400, Height: 1200})
	state.closeModal()

	// Add a second SSH host and a Mosh host, then test batch edit.
	state.openHostDialog()
	typeInto(state, hitDialogLabel, "App2")
	typeInto(state, hitDialogAddress, "app2.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.Click(hitDialogSubmit)

	state.openHostDialog()
	state.editor.setProtocol(protocolSSH)
	state.editor.terminal = terminalMosh
	typeInto(state, hitDialogLabel, "MoshBox")
	typeInto(state, hitDialogAddress, "mosh.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.Click(hitDialogSubmit)

	if len(state.hosts) != 3 {
		t.Fatalf("hosts count = %d, want 3", len(state.hosts))
	}
	state.openHostsPanelBatchEdit([]uint32{state.hosts[0].ID, state.hosts[1].ID, state.hosts[2].ID})
	state.form.selectedFields[batchShellProfiles] = true
	state.hostBatch.shellProfiles.SetValues([]string{p1.ID})
	state.Click(hitFormSubmit)
	if !slices.Equal(state.hosts[1].ShellProfiles, []string{p1.ID}) {
		t.Fatalf("App2 batch ShellProfiles = %v, want [%s]", state.hosts[1].ShellProfiles, p1.ID)
	}
	if len(state.hosts[2].ShellProfiles) != 0 {
		t.Fatalf("MoshBox should reject batch ShellProfiles, got %v", state.hosts[2].ShellProfiles)
	}

	// Interactive-only SSH host also rejects batch ShellProfiles.
	state.openHostDialog()
	typeInto(state, hitDialogLabel, "InteractiveOnlyBox")
	typeInto(state, hitDialogAddress, "io.example.com")
	typeInto(state, hitDialogUser, "ops")
	state.editor.interactiveOnly = true
	state.Click(hitDialogSubmit)
	if len(state.hosts) != 4 {
		t.Fatalf("hosts count = %d, want 4", len(state.hosts))
	}
	state.openHostsPanelBatchEdit([]uint32{state.hosts[3].ID})
	state.form.selectedFields[batchShellProfiles] = true
	state.hostBatch.shellProfiles.SetValues([]string{p1.ID})
	state.Click(hitFormSubmit)
	if len(state.hosts[3].ShellProfiles) != 0 {
		t.Fatalf("InteractiveOnlyBox should reject batch ShellProfiles, got %v", state.hosts[3].ShellProfiles)
	}
}

func TestShellEnvHotReloadIdleBusyUnintegratedAndAll(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	p := shellProfile{ID: "sprof_hot", Name: "Hot", Source: shellProfileInline, Script: "alias h='echo H1'", confirmed: true}
	state.shellProfiles = []shellProfile{p}

	host := Host{
		ID: 1, CatalogID: "h_hot", Label: "HotBox", Tags: "prod",
		Address: "hot.example.com", User: "ops", Port: 22, Protocol: protocolSSH,
		ShellProfiles: []string{p.ID},
	}
	host.finish()
	state.hosts = []Host{host}

	// Session 1: integrated and idle at prompt.
	conn1 := newShellProfileTestConn(shellkind.POSIX)
	state.options.Dial = func(sshconn.Config) Connection { return conn1 }
	s1 := state.newHostSession(host)
	state.openShell(s1)
	waitShellProbeResult(t, state, s1)
	s1.term.integrated = true
	s1.term.commandReporting = true
	s1.term.promptStarted = true
	s1.term.promptReady = true
	s1.term.promptDirty = false
	s1.term.screen.Write([]byte("ops@hot:~$ "))
	s1.term.injection.phase = injectionDone
	initialUploads := len(conn1.uploaded())

	// Update host tags and trigger hot reload on s1.
	updatedHost := host
	updatedHost.Tags = "canary"
	updatedHost.finish()
	state.replaceHost(0, host, updatedHost)

	if res := state.reloadSessionShellEnv(s1, true); res != shellEnvReloadStarted {
		t.Fatalf("reloadSessionShellEnv(s1) = %v, want started", res)
	}
	waitShellProbeResult(t, state, s1)
	if len(conn1.uploaded()) != initialUploads {
		t.Fatalf("integrated hot reload must not call UploadIntegration")
	}
	reloads := conn1.reloaded()
	if len(reloads) != 1 || !strings.Contains(string(reloads[0][0]), "MOTTY_HOST_TAGS='canary'") {
		t.Fatalf("UploadUserRC calls = %v", reloads)
	}
	// Simulate shell printing ready marker + redrawn prompt (133;A ... 133;B).
	state.applyOutput(s1, sshconn.IntegrationReadyMarker(s1.term.folderToken))
	if !s1.term.injection.awaitPrompt {
		t.Fatal("awaitPrompt should hold until redrawn OSC 133;B arrives")
	}
	state.applyOutput(s1, []byte("\x1b]133;A;motty="+s1.term.folderToken+"\x07ops@hot:~$ \x1b]133;B;motty="+s1.term.folderToken+"\x07"))
	if state.status != state.messages.ShellProfiles.ReloadDone || !s1.term.integrated || s1.term.injection.awaitPrompt {
		t.Fatalf("post-reload status=%q integrated=%v awaitPrompt=%v", state.status, s1.term.integrated, s1.term.injection.awaitPrompt)
	}

	// Verify command palette and terminal right-click menu offer hot reload actions.
	state.activeSessionID = s1.ID
	state.openCommandPalette()
	hasReloadCurrent, hasReloadAll := false, false
	for _, entry := range state.commandPalette.entries {
		if entry.target == hitReloadShellEnv {
			hasReloadCurrent = true
		}
		if entry.target == hitReloadAllShellEnv {
			hasReloadAll = true
		}
	}
	if !hasReloadCurrent || !hasReloadAll {
		t.Fatalf("command palette missing reload actions: current=%v all=%v", hasReloadCurrent, hasReloadAll)
	}
	state.closeCommandPalette()

	// Busy checks: AltScreen, promptDirty, exec != nil must skip with no UploadUserRC call.
	s1.term.promptDirty = true
	if res := state.reloadSessionShellEnv(s1, true); res != shellEnvReloadBusy || state.status != state.messages.ShellProfiles.ReloadSkippedBusy {
		t.Fatalf("dirty prompt reload = (%v, %q)", res, state.status)
	}
	s1.term.promptDirty = false
	s1.term.screen.Write([]byte("\x1b[?1049h"))
	if res := state.reloadSessionShellEnv(s1, true); res != shellEnvReloadBusy {
		t.Fatalf("altscreen reload = %v, want busy", res)
	}
	s1.term.screen.Write([]byte("\x1b[?1049l"))
	if len(conn1.reloaded()) != 1 {
		t.Fatalf("busy reloads should not call UploadUserRC, got %d", len(conn1.reloaded()))
	}

	// Failed UploadUserRC preserves existing integration state.
	conn1.mu.Lock()
	conn1.reloadErr = sshconn.ErrCommandRefused
	conn1.mu.Unlock()
	if res := state.reloadSessionShellEnv(s1, true); res != shellEnvReloadStarted {
		t.Fatalf("reload with failing conn = %v, want started", res)
	}
	waitShellProbeResult(t, state, s1)
	if !s1.term.integrated {
		t.Fatal("failed hot reload must preserve existing t.integrated=true")
	}
	conn1.mu.Lock()
	conn1.reloadErr = nil
	conn1.mu.Unlock()

	// Session 2: unintegrated SSH session showing a POSIX prompt -> uses UploadIntegration.
	conn2 := newShellProfileTestConn(shellkind.POSIX)
	state.options.Dial = func(sshconn.Config) Connection { return conn2 }
	s2 := state.newHostSession(updatedHost)
	state.openShell(s2)
	waitShellProbeResult(t, state, s2)
	s2.term.integrated = false
	s2.term.injection.phase = injectionFailed
	s2.term.promptDirty = false
	s2.term.screen.Write([]byte("ops@hot:~$ "))
	beforeUploads2 := len(conn2.uploaded())
	if res := state.reloadSessionShellEnv(s2, true); res != shellEnvReloadStarted {
		t.Fatalf("unintegrated idle reload = %v, want started", res)
	}
	waitShellProbeResult(t, state, s2)
	if len(conn2.uploaded()) != beforeUploads2+1 || len(conn2.reloaded()) != 0 {
		t.Fatalf("unintegrated hot reload should use UploadIntegration, uploaded=%d reloaded=%d", len(conn2.uploaded()), len(conn2.reloaded()))
	}
	state.applyOutput(s2, sshconn.IntegrationReadyMarker(s2.term.folderToken))
	state.applyOutput(s2, []byte("\x1b]133;A;motty="+s2.term.folderToken+"\x07ops@hot:~$ \x1b]133;B;motty="+s2.term.folderToken+"\x07"))
	if !s2.term.integrated || s2.term.injection.awaitPrompt {
		t.Fatalf("unintegrated hot reload should promote t.integrated=true and clear awaitPrompt, got integrated=%v awaitPrompt=%v", s2.term.integrated, s2.term.injection.awaitPrompt)
	}

	// Reload All: s1 idle, s2 dirty -> 1 reloaded, 1 skipped busy.
	s1.term.promptDirty = false
	s1.term.promptReady = true
	s2.term.promptDirty = true
	state.reloadAllShellEnvs()
	wantSummary := fmt.Sprintf(state.messages.ShellProfiles.ReloadAllSummaryFmt, 1, 1)
	if state.status != wantSummary {
		t.Fatalf("ReloadAll status = %q, want %q", state.status, wantSummary)
	}
	waitShellProbeResult(t, state, s1)
	if len(conn1.reloaded()) != 3 { // 1 success + 1 failed + 1 from reloadAll
		t.Fatalf("s1 reload calls = %d, want 3", len(conn1.reloaded()))
	}
}

func TestShellEnvHotReloadEdgeCases(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	var now time.Duration
	state.options.Now = func() time.Duration { return now }
	p := shellProfile{ID: "sprof_edge", Name: "Edge", Source: shellProfileInline, Script: "export E=1", confirmed: true}
	state.shellProfiles = []shellProfile{p}
	host := Host{ID: 1, CatalogID: "h_edge", Label: "Edge", Address: "edge.example.com", User: "ops", Port: 22, Protocol: protocolSSH, ShellProfiles: []string{p.ID}}
	host.finish()
	state.hosts = []Host{host}
	conn := newShellProfileTestConn(shellkind.POSIX)
	state.options.Dial = func(sshconn.Config) Connection { return conn }
	s := state.newHostSession(host)
	state.openShell(s)
	waitShellProbeResult(t, state, s)
	s.term.integrated = true
	s.term.commandReporting = true
	s.term.promptStarted, s.term.promptReady, s.term.promptDirty = true, true, false
	s.term.screen.Write([]byte("ops@edge:~$ "))
	s.term.injection.phase = injectionDone
	token := s.term.folderToken

	// A pending login-command subshell, active transfer, pending login command, or
	// prompt-only integrated shell without a POSIX prompt makes the session busy.
	s.term.injection.subshell = subshellInjection{pending: true, armedAt: now}
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadBusy || !s.term.injection.subshell.pending {
		t.Fatalf("reload with pending subshell = %v pending=%v, want busy and kept", res, s.term.injection.subshell.pending)
	}
	s.term.injection.subshell = subshellInjection{}

	s.transfer.phase = transferRunning
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadBusy {
		t.Fatalf("reload during transfer = %v, want busy", res)
	}
	s.transfer.phase = transferNone

	s.term.login.line = "whoami"
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadBusy {
		t.Fatalf("reload during login command = %v, want busy", res)
	}
	s.term.login.line = ""

	// An active line-by-line paste queue (prompt-wait or timed) makes the session busy.
	for _, waitForPrompt := range []bool{true, false} {
		s.term.pasteQueue = terminalPasteQueue{
			active:       true,
			token:        token,
			lines:        []string{"echo 1", "echo 2"},
			pasteOptions: pasteOptions{submitLast: true, waitForPrompt: waitForPrompt},
			next:         1,
		}
		if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadBusy || state.status != state.messages.ShellProfiles.ReloadSkippedBusy {
			t.Fatalf("reload during paste queue (waitForPrompt=%v) = (%v, %q), want busy", waitForPrompt, res, state.status)
		}
		if !s.term.pasteQueue.active {
			t.Fatalf("paste queue (waitForPrompt=%v) was cleared by busy reload", waitForPrompt)
		}
	}
	s.term.pasteQueue = terminalPasteQueue{}
	if len(conn.reloaded()) != 0 {
		t.Fatalf("busy reloads should not call UploadUserRC, got %d", len(conn.reloaded()))
	}

	s.term.commandReporting = false
	s.term.screen.Write([]byte("\r\nrunning foreground job"))
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadBusy {
		t.Fatalf("reload on prompt-only shell without POSIX prompt = %v, want busy", res)
	}
	s.term.screen.Write([]byte("\r\nops@edge:~$ "))
	s.term.commandReporting = true

	// The shell could not read the uploaded files: reports failure, restores state
	// immediately without freezing input on awaitPrompt, and cleans up via RunCommand.
	conn.mu.Lock()
	conn.reloadLine = " : motty-" + token + "; fc -p 2>/dev/null\n_motty_d='/tmp/motty-shell.FAILTEST'; if [ -r \"$_motty_d/load\" ]; then . \"$_motty_d/load\"; else _motty_rc_fail=1; fi; command rm -rf -- '/tmp/motty-shell.FAILTEST' 2>/dev/null; printf '\\033]7777;motty-ready;" + token + "\\007'\n"
	conn.mu.Unlock()
	conn.fakeConn.mu.Lock()
	conn.fakeConn.runCommand = func(_ context.Context, _ string, _ int) ([]byte, error) { return nil, nil }
	conn.fakeConn.mu.Unlock()
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadStarted {
		t.Fatalf("reload = %v, want started", res)
	}
	waitShellProbeResult(t, state, s)
	state.applyOutput(s, append(sshconn.IntegrationRCFailMarker(token), sshconn.IntegrationReadyMarker(token)...))
	if state.status != state.messages.ShellProfiles.ReloadFailed {
		t.Fatalf("status after rc-fail marker = %q, want ReloadFailed", state.status)
	}
	if s.term.injection.awaitPrompt || !s.term.integrated {
		t.Fatalf("rc-fail must clear awaitPrompt and keep integrated=true, got awaitPrompt=%v integrated=%v", s.term.injection.awaitPrompt, s.term.integrated)
	}
	cleanupSeen := false
	cleanupDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(cleanupDeadline) {
		conn.fakeConn.mu.Lock()
		cleanupSeen = slices.Contains(conn.fakeConn.commandCalls, "command rm -rf -- '/tmp/motty-shell.FAILTEST'")
		conn.fakeConn.mu.Unlock()
		if cleanupSeen {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !cleanupSeen {
		t.Fatalf("rc-fail did not trigger RunCommand cleanup for leftover directory")
	}
	conn.mu.Lock()
	conn.reloadLine = ""
	conn.mu.Unlock()

	// Unintegrated session whose UploadIntegration hits rc-fail must stay unintegrated.
	connU := newShellProfileTestConn(shellkind.POSIX)
	state.options.Dial = func(sshconn.Config) Connection { return connU }
	sU := state.newHostSession(host)
	state.openShell(sU)
	waitShellProbeResult(t, state, sU)
	sU.term.integrated = false
	sU.term.injection.phase = injectionFailed
	sU.term.promptDirty = false
	sU.term.screen.Write([]byte("ops@edge:~$ "))
	if res := state.reloadSessionShellEnv(sU, true); res != shellEnvReloadStarted {
		t.Fatalf("unintegrated reload = %v, want started", res)
	}
	waitShellProbeResult(t, state, sU)
	state.applyOutput(sU, append(sshconn.IntegrationRCFailMarker(sU.term.folderToken), sshconn.IntegrationReadyMarker(sU.term.folderToken)...))
	if sU.term.integrated || sU.term.injection.awaitPrompt {
		t.Fatalf("unintegrated rc-fail must stay unintegrated with awaitPrompt=false, got integrated=%v awaitPrompt=%v", sU.term.integrated, sU.term.injection.awaitPrompt)
	}

	// A reload that times out sets ReloadFailed status, keeps looking for its late echo, and hides it.
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadStarted {
		t.Fatalf("second reload = %v, want started", res)
	}
	waitShellProbeResult(t, state, s)
	if s.term.injection.phase != injectionSuppressing {
		t.Fatalf("phase after probe = %v, want suppressing", s.term.injection.phase)
	}
	now += injectionTimeout
	state.advanceInjection(s, now)
	if s.term.injection.phase != injectionFailed || !s.term.integrated || len(s.term.injection.echoTag) == 0 || state.status != state.messages.ShellProfiles.ReloadFailed {
		t.Fatalf("timed-out reload: phase=%v integrated=%v echoTag=%q status=%q", s.term.injection.phase, s.term.integrated, s.term.injection.echoTag, state.status)
	}
	state.applyOutput(s, []byte(" : motty-"+token+"; HIDDEN_RELOAD_OUTPUT\r\n"))
	state.applyOutput(s, sshconn.IntegrationReadyMarker(token))
	if text := string(s.term.screen.AppendRetainedText(nil)); strings.Contains(text, "HIDDEN_RELOAD_OUTPUT") {
		t.Fatalf("late reload echo reached the screen: %q", text)
	}
	if !s.term.integrated {
		t.Fatal("late reload echo must leave the shell integrated")
	}

	// Timed-out unintegrated reload (directoryOnly -> UploadIntegration) promotes integrated=true on late echo.
	connLate := newShellProfileTestConn(shellkind.POSIX)
	connLate.mu.Lock()
	connLate.probePath = "/bin/zsh"
	connLate.mu.Unlock()
	state.options.Dial = func(sshconn.Config) Connection { return connLate }
	sLate := state.newHostSession(host)
	state.openShell(sLate)
	waitShellProbeResult(t, state, sLate)
	sLate.term.integrated = false
	sLate.term.injection.phase = injectionFailed
	sLate.term.injection.probe = shellProbe{kind: shellkind.POSIX, directoryOnly: true}
	sLate.term.promptDirty = false
	sLate.term.screen.Write([]byte("ops@edge:~$ "))
	if res := state.reloadSessionShellEnv(sLate, true); res != shellEnvReloadStarted {
		t.Fatalf("late unintegrated reload = %v, want started", res)
	}
	waitShellProbeResult(t, state, sLate)
	now += injectionTimeout
	state.advanceInjection(sLate, now)
	if sLate.term.integrated || sLate.term.injection.lateProbe.path != "/bin/zsh" {
		t.Fatalf("timed-out unintegrated reload: integrated=%v lateProbe=%+v", sLate.term.integrated, sLate.term.injection.lateProbe)
	}
	lateTok := sLate.term.folderToken
	state.applyOutput(sLate, []byte(" : motty-"+lateTok+"; LATE_UNINT"))
	state.applyOutput(sLate, sshconn.IntegrationReadyMarker(lateTok))
	if !sLate.term.integrated || sLate.term.injection.probe.path != "/bin/zsh" {
		t.Fatalf("late echo from unintegrated reload must promote integrated=true and preserve path, got integrated=%v probe=%+v", sLate.term.integrated, sLate.term.injection.probe)
	}

	// Disabling shell integration globally or per host disables hot reload and injection.
	state.shellIntegrationOff = true
	if state.canReloadShellEnv(s) || state.wantsShellEnvInjection(s) {
		t.Fatal("global shellIntegrationOff must disable shell env reload and injection")
	}
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadUnavailable {
		t.Fatalf("reload with shellIntegrationOff = %v, want unavailable", res)
	}
	state.shellIntegrationOff = false

	disabledHost := host
	disabledHost.NoShellIntegration = true
	state.hosts[0] = disabledHost
	if state.canReloadShellEnv(s) || state.wantsShellEnvInjection(s) {
		t.Fatal("host NoShellIntegration must disable shell env reload and injection")
	}
	if res := state.reloadSessionShellEnv(s, true); res != shellEnvReloadUnavailable {
		t.Fatalf("reload with host NoShellIntegration = %v, want unavailable", res)
	}
	state.hosts[0] = host

	// wantsShellEnvInjection reads updated host from state.hosts even if session.host is stale.
	staleHost := host
	staleHost.ShellProfiles = nil
	sSync := state.newHostSession(staleHost)
	if !state.wantsShellEnvInjection(sSync) {
		t.Fatal("wantsShellEnvInjection should reflect updated state.hosts via sessionEffectiveHost")
	}
}

func TestShellEnvSubshellInjectionUploadsProfiles(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	p := shellProfile{ID: "sprof_sub", Name: "Sub", Source: shellProfileInline, Script: "export SUB=1", confirmed: true}
	state.shellProfiles = []shellProfile{p}
	host := Host{ID: 1, CatalogID: "h_sub", Label: "Sub", Address: "sub.example.com", User: "ops", Port: 22, Protocol: protocolSSH, ShellProfiles: []string{p.ID}}
	host.finish()
	state.hosts = []Host{host}
	conn := newShellProfileTestConn(shellkind.POSIX)
	state.options.Dial = func(sshconn.Config) Connection { return conn }
	s := state.newHostSession(host)
	state.openShell(s)
	waitShellProbeResult(t, state, s)
	before := len(conn.uploaded())
	state.startSubshellInjection(s, subshellInjection{targetUser: "root", explicitShell: "/bin/bash"})
	waitShellProbeResult(t, state, s)
	uploads := conn.uploaded()
	if len(uploads) != before+1 || len(uploads[before]) != 2 || !strings.Contains(string(uploads[before][1]), "export SUB=1") {
		t.Fatalf("subshell upload scripts = %q, want context + profile", uploads[len(uploads)-1])
	}
}

func TestShellEnvFailureWarning(t *testing.T) {
	m := newTestState(t, freshOptions(t)).messages.ShellProfiles
	for _, tc := range []struct {
		err  error
		kind shellkind.Kind
		want string
	}{
		{sshconn.ErrIntegrationUnsupported, shellkind.POSIX, m.WarnUnsupportedShell},
		{nil, shellkind.Fish, m.WarnUnsupportedShell},
		{context.DeadlineExceeded, shellkind.POSIX, m.WarnUploadFailed},
		{nil, shellkind.Unknown, m.WarnUploadFailed},
	} {
		if got := shellEnvFailureWarning(m, tc.err, tc.kind); got != tc.want {
			t.Errorf("shellEnvFailureWarning(%v, %v) = %q, want %q", tc.err, tc.kind, got, tc.want)
		}
	}
}

func TestHostCatalogCarriesShellProfiles(t *testing.T) {
	source := newTestState(t, freshOptions(t))
	p := shellProfile{ID: "sprof_cat", Name: "Cat", Source: shellProfileInline, Script: "export CAT=1", confirmed: true}
	source.shellProfiles = []shellProfile{p}
	host := Host{ID: 1, CatalogID: "h_cat", Label: "Cat", Address: "cat.example.com", User: "ops", Port: 22, Protocol: protocolSSH, ShellProfiles: []string{p.ID}}
	host.finish()
	source.hosts = []Host{host}

	encrypted, err := source.buildHostCatalogDocument(source.hosts, true)
	if err != nil {
		t.Fatal(err)
	}
	if encrypted.Version != hostCatalogShellProfileVersion {
		t.Fatalf("encrypted export version = %d, want %d", encrypted.Version, hostCatalogShellProfileVersion)
	}
	if len(encrypted.ShellProfiles) != 1 || encrypted.ShellProfiles[0].Script != "export CAT=1" {
		t.Fatalf("encrypted export shell profiles = %+v", encrypted.ShellProfiles)
	}
	rawEncrypted, err := json.Marshal(encrypted)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseHostCatalogDocument(rawEncrypted)
	if err != nil || len(parsed.ShellProfiles) != 1 {
		t.Fatalf("parseHostCatalogDocument(v%d) = (%d profiles, %v)", encrypted.Version, len(parsed.ShellProfiles), err)
	}
	tooNew := encrypted
	tooNew.Version = hostCatalogShellProfileVersion + 1
	rawTooNew, err := json.Marshal(tooNew)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseHostCatalogDocument(rawTooNew); !errors.Is(err, errHostCatalogTooNew) {
		t.Fatalf("parseHostCatalogDocument(v%d) err = %v, want errHostCatalogTooNew", tooNew.Version, err)
	}
	hostNoProfile := host
	hostNoProfile.ShellProfiles = nil
	encryptedNoProfile, err := source.buildHostCatalogDocument([]Host{hostNoProfile}, true)
	if err != nil {
		t.Fatal(err)
	}
	if encryptedNoProfile.Version != hostCatalogSchemaVersion {
		t.Fatalf("encrypted export without shell profiles version = %d, want %d", encryptedNoProfile.Version, hostCatalogSchemaVersion)
	}
	target := newTestState(t, freshOptions(t))
	if added, _, err := target.applyHostCatalogWithSecrets(encrypted); err != nil || added != 1 {
		t.Fatalf("import = (%d, %v)", added, err)
	}
	imported, ok := target.shellProfileByID(p.ID)
	if !ok || imported.confirmed || !slices.Equal(target.hosts[len(target.hosts)-1].ShellProfiles, []string{p.ID}) {
		t.Fatalf("imported profile=%+v ok=%v host profiles=%v", imported, ok, target.hosts[len(target.hosts)-1].ShellProfiles)
	}

	plain, err := source.buildHostCatalogDocument(source.hosts, false)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Version != hostCatalogSchemaVersion {
		t.Fatalf("plain export version = %d, want %d", plain.Version, hostCatalogSchemaVersion)
	}
	fresh := newTestState(t, freshOptions(t))
	if added, _ := fresh.applyHostCatalog(plain); added != 1 {
		t.Fatalf("plain import added %d", added)
	}
	if got := fresh.hosts[len(fresh.hosts)-1].ShellProfiles; got != nil {
		t.Fatalf("plain import kept binding to a missing profile: %v", got)
	}
}

func TestShellProfileChooseFileButtonOpensPickerOnce(t *testing.T) {
	rcPath := writeTempShellRC(t, "env.sh", []byte("export DEMO=1\n"))
	options := freshOptions(t)
	openCalls := 0
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		openCalls++
		return []string{rcPath}, nil
	}

	state := newTestState(t, options)
	state.openShellProfileDialog("")
	state.shellProfileForm.source = shellProfileLocalFile

	driver := modalEventDriver(t, state)
	clickLabel := func(label string) {
		t.Helper()
		for _, hit := range driver.Snapshot().Hits {
			if hit.Label == label && !hit.IsLabel && hit.Bounds.Width > 0 {
				if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("button %q not found in snapshot hits", label)
	}

	m := state.messages.ShellProfiles
	clickLabel(m.ChooseFile)
	if openCalls != 1 {
		t.Fatalf("openCalls = %d, want 1", openCalls)
	}
	if state.shellProfileForm.localPath != rcPath {
		t.Fatalf("localPath = %q, want %q", state.shellProfileForm.localPath, rcPath)
	}

	clickLabel(m.ClearFile)
	if state.shellProfileForm.localPath != "" {
		t.Fatalf("localPath after clear = %q, want empty", state.shellProfileForm.localPath)
	}
	if openCalls != 1 {
		t.Fatalf("openCalls after clear = %d, want 1", openCalls)
	}
}

func TestShellProfileDialogTextAreasScrollWithWheel(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openShellProfileDialog("")
	var envLines, scriptLines strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&envLines, "VAR_%02d=val_%02d\n", i, i)
	}
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&scriptLines, "line-%02d\n", i)
	}
	state.shellProfileForm.env.Insert(envLines.String())
	state.shellProfileForm.env.MoveTo(0, false)
	state.shellProfileForm.script.Insert(scriptLines.String())
	state.shellProfileForm.script.MoveTo(0, false)

	driver := modalEventDriver(t, state)
	findHit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == id && hit.Bounds.Width > 0 {
				return hit
			}
		}
		t.Fatalf("hit %v not found in snapshot hits", id)
		return gfx.Hit{}
	}
	hasText := func(substr string) bool {
		for _, txt := range driver.Snapshot().Texts {
			if strings.Contains(txt.Value, substr) {
				return true
			}
		}
		return false
	}

	if !hasText("VAR_01=val_01") || hasText("VAR_20=val_20") {
		t.Fatalf("expected env top line visible and bottom line hidden before scroll")
	}
	envHit := findHit(hitShellProfileEnv)
	if err := driver.Scroll(gfx.ScrollEvent{
		X: envHit.Bounds.X + envHit.Bounds.Width/2, Y: envHit.Bounds.Y + envHit.Bounds.Height/2,
		DeltaY: 600, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if hasText("VAR_01=val_01") || !hasText("VAR_20=val_20") {
		t.Fatalf("expected env textarea to scroll down to VAR_20=val_20 on wheel")
	}

	if !hasText("line-01") || hasText("line-40") {
		t.Fatalf("expected script top line visible and line-40 hidden before scroll")
	}
	scriptHit := findHit(hitShellProfileScript)
	if err := driver.Scroll(gfx.ScrollEvent{
		X: scriptHit.Bounds.X + scriptHit.Bounds.Width/2, Y: scriptHit.Bounds.Y + scriptHit.Bounds.Height/2,
		DeltaY: 900, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if hasText("line-01") || !hasText("line-40") {
		t.Fatalf("expected script textarea to scroll down to line-40 on wheel")
	}
}

func TestShellProfilePickerDropdownScrollsWithoutScrollingForm(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	for i := 1; i <= 12; i++ {
		state.shellProfiles = append(state.shellProfiles, shellProfile{
			ID:        fmt.Sprintf("sprof_%02d", i),
			Name:      fmt.Sprintf("Profile %02d", i),
			Source:    shellProfileInline,
			Script:    fmt.Sprintf("export P=%d\n", i),
			confirmed: true,
		})
	}
	host := Host{ID: 1, CatalogID: "h_pick", Label: "PickBox", Address: "pick.example.com", User: "ops", Port: 22, Protocol: protocolSSH}
	host.finish()
	state.hosts = []Host{host}

	state.openHostDialog()
	state.editor.advancedOpen = true
	driver := modalEventDriverSize(t, state, 1400, 700)
	if state.editor.form.maxOffset <= 0 || state.editor.form.pageScroll == nil {
		t.Fatalf("expected host form scrollable, maxOffset=%v pageScroll=%v", state.editor.form.maxOffset, state.editor.form.pageScroll != nil)
	}

	// Scroll host form down until the shell profiles field enters the viewport while keeping room below.
	for step := float32(100); step <= state.editor.form.maxOffset; step += 80 {
		state.editor.form.pageScroll.ScrollTo(step)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		foundHelp := false
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == hitDialogShellProfileHelp && hit.Bounds.Width > 0 {
				foundHelp = true
				break
			}
		}
		if foundHelp {
			break
		}
	}
	if state.editor.form.offset >= state.editor.form.maxOffset {
		state.editor.form.pageScroll.ScrollTo(max(0, state.editor.form.maxOffset-40))
	}
	state.editor.shellProfiles.Open = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	var optHit gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID.Scope() == hitDialogShellProfileOptions && !hit.IsLabel && hit.Bounds.Width > 0 {
			optHit = hit
			break
		}
	}
	if optHit.ID.IsZero() {
		t.Fatal("hitDialogShellProfileOptions not found in host dialog snapshot hits")
	}
	beforeForm := state.editor.form.offset
	beforePopup := state.editor.shellProfiles.ScrollArea().Offset
	if err := driver.Scroll(gfx.ScrollEvent{
		X: optHit.Bounds.X + optHit.Bounds.Width/2, Y: optHit.Bounds.Y + optHit.Bounds.Height/2,
		DeltaY: 64, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if state.editor.shellProfiles.ScrollArea().Offset <= beforePopup {
		t.Fatalf("host dialog dropdown did not scroll: before=%v after=%v", beforePopup, state.editor.shellProfiles.ScrollArea().Offset)
	}
	if state.editor.form.offset != beforeForm {
		t.Fatalf("host form scrolled while dropdown open: before=%v after=%v", beforeForm, state.editor.form.offset)
	}
	state.closeModal()

	// Batch edit dialog: open dropdown and verify wheel scrolls its options list.
	state.openHostsPanelBatchEdit([]uint32{host.ID})
	state.form.selectedFields[batchShellProfiles] = true
	state.form.batch.shellProfiles.Open = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	var batchOptHit gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID.Scope() == hitBatchShellProfileOptions && !hit.IsLabel && hit.Bounds.Width > 0 {
			batchOptHit = hit
			break
		}
	}
	if batchOptHit.ID.IsZero() {
		t.Fatal("hitBatchShellProfileOptions not found in batch dialog snapshot hits")
	}
	beforeBatchPopup := state.form.batch.shellProfiles.ScrollArea().Offset
	if err := driver.Scroll(gfx.ScrollEvent{
		X: batchOptHit.Bounds.X + batchOptHit.Bounds.Width/2, Y: batchOptHit.Bounds.Y + batchOptHit.Bounds.Height/2,
		DeltaY: 64, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if state.form.batch.shellProfiles.ScrollArea().Offset <= beforeBatchPopup {
		t.Fatalf("batch dialog dropdown did not scroll: before=%v after=%v", beforeBatchPopup, state.form.batch.shellProfiles.ScrollArea().Offset)
	}
}

func TestShellProfileStartInjectionFallbackWarningDistinguishesUploadErrorFromRefusal(t *testing.T) {
	p := shellProfile{ID: "sprof_warn", Name: "WarnProfile", Source: shellProfileInline, Script: "alias w=1", confirmed: true}
	host := Host{
		ID: 1, CatalogID: "h_warn", Label: "WarnBox",
		Address: "warn.example.com", User: "ops", Port: 22, Protocol: protocolSSH,
		ShellProfiles: []string{p.ID},
	}
	host.finish()

	cases := []struct {
		name      string
		probePath string
		probeKind shellkind.Kind
		probeErr  error
		uploadErr error
		wantWarn  func(*State) string
	}{
		{
			name:      "upload timeout",
			probePath: "/bin/bash",
			probeKind: shellkind.POSIX,
			uploadErr: context.DeadlineExceeded,
			wantWarn:  func(s *State) string { return s.messages.ShellProfiles.WarnUploadFailed },
		},
		{
			name:      "command refused",
			probeKind: shellkind.Unknown,
			probeErr:  sshconn.ErrCommandRefused,
			wantWarn:  func(s *State) string { return s.messages.ShellProfiles.WarnUnavailable },
		},
		{
			name:      "probe timeout",
			probeKind: shellkind.Unknown,
			probeErr:  context.DeadlineExceeded,
			wantWarn:  func(s *State) string { return s.messages.ShellProfiles.WarnUploadFailed },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.shellProfiles = []shellProfile{p}
			state.hosts = []Host{host}

			conn := newShellProfileTestConn(shellkind.POSIX)
			conn.probePath = tc.probePath
			conn.probeKind = tc.probeKind
			conn.probeErr = tc.probeErr
			conn.uploadErr = tc.uploadErr
			conn.ptyLine = " : motty-fallback\n"
			conn.ptyOK = true
			state.options.Dial = func(sshconn.Config) Connection { return conn }

			session := state.newHostSession(host)
			state.openShell(session)
			waitShellProbeResult(t, state, session)

			probe := session.term.injection.probe
			if !probe.directoryOnly {
				t.Fatalf("probe.directoryOnly = false, want true")
			}
			want := tc.wantWarn(state)
			if probe.shellEnvWarn != want {
				t.Fatalf("shellEnvWarn = %q, want %q", probe.shellEnvWarn, want)
			}
		})
	}
}

func TestShellProfileExact128KiBFileAndEnvBudgetConsistency(t *testing.T) {
	exactBytes := bytes.Repeat([]byte("a"), sshconn.MaxUserRCSize)
	rcPath := writeTempShellRC(t, "exact128k.sh", exactBytes)

	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return []string{rcPath}, nil
	}
	state := newTestState(t, options)

	// Exact 128 KiB local file with no env saves and assembles cleanly within upload budget.
	state.openShellProfileDialog("")
	state.shellProfileForm.source = shellProfileLocalFile
	typeInto(state, hitShellProfileName, "Exact128K")
	state.Click(hitShellProfileFileChoose)
	if state.shellProfileForm.localPath != rcPath {
		t.Fatalf("localPath = %q, want %q", state.shellProfileForm.localPath, rcPath)
	}
	state.Click(hitShellProfileSubmit)
	if state.modal != modalNone || len(state.shellProfiles) != 1 {
		t.Fatalf("modal=%v len=%d err=%q, want saved", state.modal, len(state.shellProfiles), state.shellProfileForm.dialogError)
	}

	host := Host{
		ID: 1, CatalogID: "h_128k", Label: "ExactBox", Group: "prod", Tags: "blue", Color: "#3b82f6",
		Address: "exact.example.com", User: "ops", Port: 22, Protocol: protocolSSH,
		ShellProfiles: []string{state.shellProfiles[0].ID},
	}
	host.finish()
	scripts, warnings := assembleShellEnvScripts(state.buildShellEnvSnapshot(host))
	if len(warnings) != 0 || len(scripts) != 2 {
		t.Fatalf("assemble = (len=%d, warnings=%v), want 2 scripts and no warnings", len(scripts), warnings)
	}
	totalUpload := len(scripts[0]) + len(scripts[1])
	if totalUpload > sshconn.MaxUserRCUploadSize {
		t.Fatalf("totalUpload = %d, exceeds MaxUserRCUploadSize %d", totalUpload, sshconn.MaxUserRCUploadSize)
	}

	// Single profile whose Env export + Script exceeds 128 KiB must be rejected on save.
	state.openShellProfileDialog("")
	typeInto(state, hitShellProfileName, "OverBudgetInline")
	state.shellProfileForm.env.Insert("A=123456")
	state.shellProfileForm.script.Insert(strings.Repeat("x", sshconn.MaxUserRCSize-5))
	state.Click(hitShellProfileSubmit)
	if state.modal != modalShellProfile || state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorTooLarge {
		t.Fatalf("oversize inline (modal=%v, err=%q), want ErrorTooLarge", state.modal, state.shellProfileForm.dialogError)
	}
	state.closeModal()

	// Local 128 KiB file combined with Env export must also be rejected on save.
	state.openShellProfileDialog("")
	state.shellProfileForm.source = shellProfileLocalFile
	typeInto(state, hitShellProfileName, "OverBudgetFile")
	state.Click(hitShellProfileFileChoose)
	state.shellProfileForm.env.Insert("EXTRA=1")
	state.Click(hitShellProfileSubmit)
	if state.modal != modalShellProfile || state.shellProfileForm.dialogError != state.messages.ShellProfiles.ErrorTooLarge {
		t.Fatalf("oversize local file+env (modal=%v, err=%q), want ErrorTooLarge", state.modal, state.shellProfileForm.dialogError)
	}
}

func TestHostDialogShellProfilesTabRing(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	p := shellProfile{ID: "sprof_tab", Name: "TabProfile", Source: shellProfileInline, Script: "export T=1", confirmed: true}
	state.shellProfiles = []shellProfile{p}
	host := Host{
		ID: 1, CatalogID: "h_tab", Label: "TabBox", Address: "tab.example.com", User: "ops", Port: 22,
		Protocol: protocolSSH, ShellProfiles: []string{p.ID},
	}
	host.finish()
	state.hosts = []Host{host}
	state.selectedHostID = host.ID

	state.openEditHostID(host.ID)
	state.editor.advancedOpen = true
	driver := modalEventDriverSize(t, state, 1400, 700)
	if state.editor.form.maxOffset <= 0 || state.editor.form.offset != 0 {
		t.Fatalf("expected scrollable host form at offset 0, offset=%v maxOffset=%v", state.editor.form.offset, state.editor.form.maxOffset)
	}

	stopIndex := func(id gfx.ID) int {
		f := &state.editor.form
		for i := 0; i < f.count; i++ {
			if f.stops[i].id == id {
				return i
			}
		}
		return -1
	}
	setEnvIdx := stopIndex(hitDialogSetEnv)
	pickerIdx := stopIndex(hitDialogShellProfiles)
	if setEnvIdx < 0 || pickerIdx != setEnvIdx+1 {
		t.Fatalf("expected hitDialogShellProfiles immediately after hitDialogSetEnv, setEnv=%d picker=%d", setEnvIdx, pickerIdx)
	}

	// Confirm Tab from hitDialogSetEnv scrolls Shell profiles into view and hands
	// focus to the picker's inner RoleCombobox hit.
	var setEnvHit gfx.Hit
	var foundSetEnv bool
	for step := float32(0); step <= state.editor.form.maxOffset; step += 80 {
		state.editor.form.pageScroll.ScrollTo(step)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == hitDialogSetEnv && !hit.IsLabel && !hit.Offscreen && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 {
				setEnvHit, foundSetEnv = hit, true
				break
			}
		}
		if foundSetEnv {
			break
		}
	}
	if !foundSetEnv {
		t.Fatal("hitDialogSetEnv not found after scrolling host dialog")
	}
	if err := driver.Click(setEnvHit.Bounds.X+setEnvHit.Bounds.Width/2, setEnvHit.Bounds.Y+setEnvHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	focusedAfterClick := driver.Snapshot().Focused
	if focusedAfterClick != hitDialogSetEnv {
		t.Fatalf("focus after clicking SetEnv = %v, want %v", focusedAfterClick, hitDialogSetEnv)
	}
	beforeTabOffset := state.editor.form.offset
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	focusedAfterTab := driver.Snapshot().Focused
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	pickerRect := state.editor.form.algoBody.shellProfiles.Rect()
	var comboHit gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleCombobox &&
			hit.Bounds.X >= pickerRect.X && hit.Bounds.Y >= pickerRect.Y &&
			hit.Bounds.X < pickerRect.X+pickerRect.Width && hit.Bounds.Y < pickerRect.Y+pickerRect.Height {
			comboHit = hit
			break
		}
	}
	if state.editor.form.offset <= beforeTabOffset {
		t.Fatalf("expected Tab to scroll Shell profiles into view, offset before=%v after=%v", beforeTabOffset, state.editor.form.offset)
	}
	if comboHit.ID.IsZero() {
		t.Fatalf("RoleCombobox hit not found inside shellProfiles rect %+v", pickerRect)
	}
	if got := driver.Snapshot().Focused; got != comboHit.ID {
		t.Fatalf("focus after Tab from SetEnv = %v, want picker combobox %v (focusAfterTab=%v)", got, comboHit.ID, focusedAfterTab)
	}
	// Confirm pressing Tab again moves focus away from the picker (not trapped).
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got == comboHit.ID {
		t.Fatalf("Tab trapped focus inside picker combobox %v", comboHit.ID)
	}
	// Verify Shift+Tab/Tab still navigates back when starting from offset 0 (clipped below viewport).
	state.editor.form.pageScroll.ScrollTo(0)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	res := state.hostFormKey(gfx.KeyEvent{Key: gfx.KeyTab, Target: hitDialogSetEnv})
	if !res.Handled || res.Focus != hitDialogShellProfiles || state.editor.form.offset <= 0 {
		t.Fatalf("hostFormKey(Tab from SetEnv at offset 0) = %+v offset=%v, want Handled Focus=%v offset>0", res, state.editor.form.offset, hitDialogShellProfiles)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	hasChipStop := false
	f := &state.editor.form
	for i := 0; i < f.count; i++ {
		if f.stops[i].id.Scope() == hitDialogShellProfileRemoves {
			hasChipStop = true
			break
		}
	}
	if !hasChipStop {
		t.Fatal("expected chip remove button hitDialogShellProfileRemoves in host form tab ring")
	}

	// Disabling the picker removes both the picker and its remove chips from the tab ring.
	state.editor.interactiveOnly = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if stopIndex(hitDialogShellProfiles) >= 0 {
		t.Fatal("disabled Shell profiles picker must not appear in host form tab ring")
	}
	for i := 0; i < state.editor.form.count; i++ {
		if state.editor.form.stops[i].id.Scope() == hitDialogShellProfileRemoves {
			t.Fatal("disabled Shell profiles remove chip must not appear in host form tab ring")
		}
	}
}
