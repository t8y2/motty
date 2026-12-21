package workbench

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestSFTPDirectOverwriteGlobalSettingPersistsSyncsSearchesAndResets(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	if state.sftpDirectOverwrite {
		t.Fatal("sftpDirectOverwrite should default to false")
	}
	if !syncedSettings["sftp_direct_overwrite"] {
		t.Fatal("sftp_direct_overwrite is not registered in syncedSettings")
	}

	// Verify search index exposes the row with English and Chinese keywords.
	for _, tc := range []struct {
		lang  i18n.Language
		query string
	}{
		{i18n.English, "bastion"},
		{i18n.English, "inode"},
		{i18n.Chinese, "堡垒机"},
		{i18n.TraditionalChinese, "堡壘機"},
	} {
		state.setLanguage(tc.lang)
		found := false
		state.eachSettingsEntry(func(entry settingsEntry) {
			if entry.category == settingsFiles && entry.anchor == state.messages.Tools.FilesDirectOverwrite {
				haystack := strings.ToLower(entry.label + " " + entry.description + " " + entry.search)
				if strings.Contains(haystack, strings.ToLower(tc.query)) {
					found = true
				}
			}
		})
		if !found {
			t.Fatalf("settings search did not match %q for language %v", tc.query, tc.lang)
		}
	}

	// Toggle on via settings page click and verify restart persistence.
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsDirectOverwrite)
	if !state.sftpDirectOverwrite {
		t.Fatal("clicking hitSettingsDirectOverwrite did not enable sftpDirectOverwrite")
	}

	reopened := newTestState(t, options)
	if !reopened.sftpDirectOverwrite {
		t.Fatal("sftpDirectOverwrite did not survive restart")
	}

	// Restore defaults on Files must reset it back to false.
	reopened.restoreSettingsDefaults(settingsFiles, settingsTabNone)
	if reopened.sftpDirectOverwrite {
		t.Fatal("restoreSettingsDefaults did not reset sftpDirectOverwrite")
	}
	afterReset := newTestState(t, options)
	if afterReset.sftpDirectOverwrite {
		t.Fatal("reset sftpDirectOverwrite did not persist")
	}
}

func TestSFTPDirectOverwritePerHostRoundTripAndIncrementalSave(t *testing.T) {
	// Transport round-trip including bootTerminal sanitization.
	sshHost := Host{Protocol: protocolSSH, SFTPDirectOverwrite: true}
	var restored Host
	if !restored.applyTransport(sshHost.transport()) || !restored.SFTPDirectOverwrite {
		t.Fatalf("SSH host transport round-trip lost SFTPDirectOverwrite: %+v", restored)
	}
	moshHost := Host{Protocol: protocolSSH, Terminal: terminalMosh, SFTPDirectOverwrite: true}
	if moshHost.transport().SFTPDirectOverwrite {
		t.Fatal("mosh bootTerminal host should not serialize SFTPDirectOverwrite")
	}

	// sameSavedHost must detect changes to SFTPDirectOverwrite alone.
	left := savedHost{ID: "h1", Label: "cbh", Address: "10.0.0.1"}
	right := left
	right.SFTPDirectOverwrite = true
	if sameSavedHost(left, right) {
		t.Fatal("sameSavedHost treated differing SFTPDirectOverwrite as equal")
	}

	// Full incremental save & restart with only SFTPDirectOverwrite toggled via host edit dialog.
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)
	state.editor.label.Insert("CBH Bastion")
	state.editor.address.Insert("10.10.0.5")
	state.editor.user.Insert("ops")
	state.submitHostDialog()
	if len(state.hosts) != 1 || state.hosts[0].SFTPDirectOverwrite {
		t.Fatalf("initial host = %+v", state.hosts)
	}

	hostID := state.hosts[0].ID
	state.openEditHostID(hostID)
	if state.editor.sftpDirectOverwrite {
		t.Fatal("editor loaded unexpected sftpDirectOverwrite=true")
	}
	state.Click(hitDialogSFTPDirectOverwrite)
	if !state.editor.sftpDirectOverwrite {
		t.Fatal("clicking hitDialogSFTPDirectOverwrite did not toggle editor flag")
	}
	state.submitHostDialog()
	if !state.hosts[0].SFTPDirectOverwrite {
		t.Fatal("submitHostDialog did not save SFTPDirectOverwrite on host")
	}

	// Reopening the edit dialog must auto-expand Advanced because SFTPDirectOverwrite is set.
	state.openEditHostID(hostID)
	if !state.editor.sftpDirectOverwrite || !state.editor.advancedOpen {
		t.Fatalf("reopened edit host: sftpDirectOverwrite=%t advancedOpen=%t", state.editor.sftpDirectOverwrite, state.editor.advancedOpen)
	}
	state.closeModal()

	// Restart and confirm the incremental host record preserved SFTPDirectOverwrite.
	restarted := newTestState(t, options)
	if len(restarted.hosts) != 1 || !restarted.hosts[0].SFTPDirectOverwrite {
		t.Fatalf("restarted host did not keep SFTPDirectOverwrite: %+v", restarted.hosts)
	}
}

func TestSFTPDirectOverwritePropagatesLiveToSessionAndDocumentWorkers(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.replaceErr = map[string]error{
		"/home/test/notes.txt": errors.New("bastion: rename refused"),
	}
	remote.mu.Unlock()

	local := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(local, []byte("via-direct-host\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Open a remote file document worker before enabling direct overwrite.
	doc := &fileDocument{owner: state, location: "/home/test/notes.txt", view: session.files}
	doc.openRemoteWorker(session.files.acquireFiles())
	if state.fileWindows.documents == nil {
		state.fileWindows.documents = map[string]*fileDocument{}
	}
	state.fileWindows.documents["test-doc"] = doc
	t.Cleanup(func() {
		delete(state.fileWindows.documents, "test-doc")
		if doc.worker != nil {
			doc.worker.Close()
		}
	})

	// 1. Default off: upload fails because the bastion refuses rename.
	if !session.files.worker.Upload(local, "/home/test/notes.txt") {
		t.Fatal("failed to queue default upload")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(state.transfers.entries) == 1 && state.transfers.entries[0].snapshot.State == sftpclient.TransferFailed
	})

	// 2. Enable per-host SFTPDirectOverwrite via host edit save: existing open
	// session SFTP worker and document worker must update immediately without reconnect.
	state.openEditHostID(session.HostID)
	state.Click(hitDialogSFTPDirectOverwrite)
	state.submitHostDialog()
	if !session.host.SFTPDirectOverwrite {
		t.Fatal("replaceHost did not update open session host SFTPDirectOverwrite")
	}

	if !session.files.worker.Upload(local, "/home/test/notes.txt") {
		t.Fatal("failed to queue host-direct upload")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(state.transfers.entries) == 2 && state.transfers.entries[1].snapshot.State == sftpclient.TransferCompleted
	})
	remote.mu.Lock()
	got := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if got != "via-direct-host\n" {
		t.Fatalf("remote content after per-host direct upload = %q", got)
	}

	// Document SaveDocument through the already-open document worker must also succeed without rename.
	rev := sftpclient.Revision(sha256.Sum256([]byte("via-direct-host\n")))
	if !doc.worker.SaveDocument("/home/test/notes.txt", []byte("saved-via-doc-worker\n"), rev, sftpclient.MaxEditFileBytes) {
		t.Fatal("SaveDocument not queued")
	}
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		remote.mu.Lock()
		content := string(remote.files["/home/test/notes.txt"])
		remote.mu.Unlock()
		if content == "saved-via-doc-worker\n" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	remote.mu.Lock()
	got = string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if got != "saved-via-doc-worker\n" {
		t.Fatalf("remote content after document worker direct save = %q, want saved-via-doc-worker\\n", got)
	}

	// 3. Turn per-host off, enable global toggle: applySFTPSettings propagates to both workers.
	state.openEditHostID(session.HostID)
	state.Click(hitDialogSFTPDirectOverwrite)
	state.submitHostDialog()
	if session.host.SFTPDirectOverwrite {
		t.Fatal("host SFTPDirectOverwrite did not turn off")
	}

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsDirectOverwrite)

	if err := os.WriteFile(local, []byte("via-direct-global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !session.files.worker.Upload(local, "/home/test/notes.txt") {
		t.Fatal("failed to queue global-direct upload")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return len(state.transfers.entries) == 3 && state.transfers.entries[2].snapshot.State == sftpclient.TransferCompleted
	})
	remote.mu.Lock()
	got = string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if got != "via-direct-global\n" {
		t.Fatalf("remote content after global direct upload = %q", got)
	}
}

func TestSFTPDirectOverwriteReloadSettingsAndRefreshSharedPropagateLive(t *testing.T) {
	second, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.replaceErr = map[string]error{
		"/home/test/notes.txt": errors.New("bastion: rename refused"),
	}
	remote.mu.Unlock()

	// Open a second window ("first") against the same state store.
	firstOptions := second.options
	firstOptions.Group = nil
	first := newTestState(t, firstOptions)

	doc := &fileDocument{owner: second, location: "/home/test/notes.txt", view: session.files}
	doc.openRemoteWorker(session.files.acquireFiles())
	if second.fileWindows.documents == nil {
		second.fileWindows.documents = map[string]*fileDocument{}
	}
	second.fileWindows.documents["reload-doc"] = doc
	t.Cleanup(func() {
		delete(second.fileWindows.documents, "reload-doc")
		if doc.worker != nil {
			doc.worker.Close()
		}
	})

	// 1. Toggle global setting in window 1, reload in window 2: live workers must switch to direct overwrite.
	first.Click(hitSettings)
	first.selectSettingsCategory(settingsFiles)
	first.Click(hitSettingsDirectOverwrite)
	if err := second.reloadSettings(); err != nil {
		t.Fatalf("reloadSettings: %v", err)
	}
	if !second.sftpDirectOverwrite {
		t.Fatal("reloadSettings did not update second.sftpDirectOverwrite")
	}

	local := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(local, []byte("reloaded-global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !session.files.worker.Upload(local, "/home/test/notes.txt") {
		t.Fatal("failed to queue upload after reloadSettings")
	}
	waitSFTP(t, second, session, func(v *sftpView) bool {
		return len(second.transfers.entries) == 1 && second.transfers.entries[0].snapshot.State == sftpclient.TransferCompleted
	})

	// Document worker must also have been updated by reloadSettings.
	rev := sftpclient.Revision(sha256.Sum256([]byte("reloaded-global\n")))
	if !doc.worker.SaveDocument("/home/test/notes.txt", []byte("reloaded-doc\n"), rev, sftpclient.MaxEditFileBytes) {
		t.Fatal("SaveDocument not queued after reloadSettings")
	}
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		remote.mu.Lock()
		got := string(remote.files["/home/test/notes.txt"])
		remote.mu.Unlock()
		if got == "reloaded-doc\n" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	remote.mu.Lock()
	gotDoc := string(remote.files["/home/test/notes.txt"])
	remote.mu.Unlock()
	if gotDoc != "reloaded-doc\n" {
		t.Fatalf("document worker did not pick up reloadSettings direct overwrite: got %q", gotDoc)
	}

	// 2. Turn global off and per-host on in window 1, then refreshShared in window 2.
	first.Click(hitSettingsDirectOverwrite)
	first.openEditHostID(first.hosts[0].ID)
	first.Click(hitDialogSFTPDirectOverwrite)
	first.submitHostDialog()
	if err := second.refreshShared(); err != nil {
		t.Fatalf("refreshShared: %v", err)
	}
	if second.sftpDirectOverwrite || !session.host.SFTPDirectOverwrite {
		t.Fatalf("after refreshShared: global=%t session.host=%t, want false/true", second.sftpDirectOverwrite, session.host.SFTPDirectOverwrite)
	}
	if err := os.WriteFile(local, []byte("refreshed-host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !session.files.worker.Upload(local, "/home/test/notes.txt") {
		t.Fatal("failed to queue upload after refreshShared")
	}
	waitSFTP(t, second, session, func(v *sftpView) bool {
		return len(second.transfers.entries) == 2 && second.transfers.entries[1].snapshot.State == sftpclient.TransferCompleted
	})
}

func TestSFTPDirectOverwriteAgentBackendReflectsRuntimeGlobalToggle(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)
	state.editor.label.Insert("Agent Bastion")
	state.editor.address.Insert("10.30.0.5")
	state.editor.user.Insert("ops")
	state.submitHostDialog()

	catalog, err := readAgentCatalog(state.options.StatePath)
	if err != nil {
		t.Fatalf("readAgentCatalog: %v", err)
	}
	backend := newAgentBackend(catalog, AgentOptions{StatePath: state.options.StatePath}.withDefaults())
	t.Cleanup(func() { backend.Close() })

	host := state.hosts[0]
	if backend.view.Load().sftpDirectOverwriteFor(host) {
		t.Fatal("agentBackend should start with sftpDirectOverwrite=false")
	}

	// Toggle global setting at runtime in the desktop state without recreating agentBackend.
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsDirectOverwrite)
	if !state.hostCatalog.sftpDirectOverwrite {
		t.Fatal("state.hostCatalog.sftpDirectOverwrite not updated by settings toggle")
	}

	// RefreshPermissions (used on every MCP tool call) and refreshCatalog (used on StartTransfer)
	// must pick up the new global setting immediately.
	if err := backend.RefreshPermissions(context.Background()); err != nil {
		t.Fatalf("RefreshPermissions: %v", err)
	}
	if !backend.view.Load().sftpDirectOverwriteFor(host) {
		t.Fatal("agentBackend did not pick up runtime global sftp_direct_overwrite=true")
	}

	// Toggle global off again and verify refreshCatalog reflects false.
	state.Click(hitSettingsDirectOverwrite)
	backend.refreshMu.Lock()
	backend.refreshCatalog()
	backend.refreshMu.Unlock()
	if backend.view.Load().sftpDirectOverwriteFor(host) {
		t.Fatal("agentBackend kept stale sftp_direct_overwrite=true after toggling off")
	}
}

func TestSFTPDirectOverwriteHostFormAdvancedRowsFitAndScroll(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitAddHost)
	state.editor.advancedOpen = true

	// 1. Tall viewport: every switch row and the trailing IdleKeepAlive row must fit
	// strictly inside the reserved advanced slot without clipping or overlap.
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 2400})

	advRect := state.editor.form.body.advanced.Rect()
	// The column measures its children in normal flow. The dialog estimate
	// may include trailing space, but must cover all measured rows.
	if advRect.Height <= 0 || advRect.Height > state.advancedSectionHeight() {
		t.Fatalf("measured advanced height = %v, dialog budget = %v", advRect.Height, state.advancedSectionHeight())
	}
	advBottom := advRect.Y + advRect.Height
	checkOrder := []gfx.ID{
		hitDialogForwardX11,
		hitDialogAgentForward,
		hitDialogShareTabs,
		hitDialogNoHistory,
		hitDialogNoShellIntegration,
		hitDialogSFTPDirectOverwrite,
		hitDialogAutoRecord,
		hitDialogInteractiveOnly,
		hitDialogDeviceConsole,
		hitDialogIdentitiesOnly,
		hitDialogAgentAccess,
	}
	prevBottom := float32(-1)
	for _, id := range checkOrder {
		hit, ok := hitByID(&canvas, id)
		if !ok {
			t.Fatalf("expected host form checkbox %v to be painted", id)
		}
		if prevBottom >= 0 && hit.Bounds.Y < prevBottom {
			t.Fatalf("checkbox %v overlaps previous row: y=%v < prevBottom=%v", id, hit.Bounds.Y, prevBottom)
		}
		if hit.Bounds.Y+hit.Bounds.Height > advBottom+0.5 {
			t.Fatalf("checkbox %v overflows advanced slot: bottom=%v > advBottom=%v", id, hit.Bounds.Y+hit.Bounds.Height, advBottom)
		}
		prevBottom = hit.Bounds.Y + hit.Bounds.Height
	}
	idleBox := state.editor.form.idleIntervalBox.Rect()
	if idleBox.Height <= 0 {
		t.Fatal("trailing idle keepalive control was not laid out")
	}
	if idleBox.Y < prevBottom {
		t.Fatalf("idle keepalive row overlaps agent switch: y=%v < prevBottom=%v", idleBox.Y, prevBottom)
	}
	if idleBox.Y+idleBox.Height > advBottom+0.5 {
		t.Fatalf("trailing idle keepalive row is clipped by advanced slot: bottom=%v > advBottom=%v", idleBox.Y+idleBox.Height, advBottom)
	}

	// 2. Short viewport (headless): scrolling down must bring both SFTPDirectOverwrite
	// and the trailing IdleKeepAlive control cleanly into the dialog viewport.
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1280, Height: 640, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	viewport := state.editor.form.viewport
	seenDirect, seenIdle := false, false
	for range 30 {
		snap := view.Snapshot()
		if hit, ok := hitByIDSnapshot(snap.Hits, hitDialogSFTPDirectOverwrite); ok && !hit.Offscreen &&
			hit.Bounds.Y >= viewport.Y && hit.Bounds.Y+hit.Bounds.Height <= viewport.Y+viewport.Height+0.5 {
			seenDirect = true
		}
		if box := state.editor.form.idleIntervalBox.Rect(); box.Height > 0 &&
			box.Y >= viewport.Y && box.Y+box.Height <= viewport.Y+viewport.Height+0.5 {
			for _, hit := range snap.Hits {
				if hit.Label == state.messages.Tools.IdleKeepAliveField && !hit.Offscreen {
					seenIdle = true
					break
				}
			}
		}
		if seenDirect && seenIdle {
			break
		}
		if err := view.Driver().Scroll(gfx.ScrollEvent{
			X: viewport.X + viewport.Width/2, Y: viewport.Y + viewport.Height/2, DeltaY: 220, Precise: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if !seenDirect || !seenIdle {
		t.Fatalf("short viewport scroll did not reveal all rows: seenDirect=%t seenIdle=%t", seenDirect, seenIdle)
	}
}
