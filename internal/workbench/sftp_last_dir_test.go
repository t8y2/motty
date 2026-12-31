package workbench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestSFTPLastDirectoriesPersistAndMergeAcrossWindows(t *testing.T) {
	options := freshOptions(t)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	options.WallNow = func() time.Time { return now }

	first := newTestState(t, options)
	hostA := Host{ID: 1, CatalogID: "host_alpha", Label: "alpha", Protocol: protocolSSH, Address: "10.0.0.1", Port: 22, User: "root"}
	hostB := Host{ID: 2, CatalogID: "host_beta", Label: "beta", Protocol: protocolSSH, Address: "10.0.0.2", Port: 22, User: "ops"}
	localA := t.TempDir()
	localB := t.TempDir()

	second := newTestState(t, options)

	first.rememberSFTPLastRemote(hostA, "root@10.0.0.1:22", "/srv/app")
	first.rememberSFTPLastLocal(hostA, "root@10.0.0.1:22", localA)

	now = now.Add(time.Minute)
	// Second window loaded before first saved; its save must preserve hostA too.
	second.rememberSFTPLastRemote(hostB, "ops@10.0.0.2:22", "/var/log")
	second.rememberSFTPLastLocal(hostB, "ops@10.0.0.2:22", localB)

	restarted := newTestState(t, options)
	if got := restarted.lastSFTPRemoteDir(hostA, "root@10.0.0.1:22"); got != "/srv/app" {
		t.Fatalf("hostA remote = %q, want /srv/app", got)
	}
	if got := restarted.lastSFTPLocalDir(hostA, "root@10.0.0.1:22"); !sameLocalFolder(got, localA) {
		t.Fatalf("hostA local = %q, want %q", got, localA)
	}
	if got := restarted.lastSFTPRemoteDir(hostB, "ops@10.0.0.2:22"); got != "/var/log" {
		t.Fatalf("hostB remote = %q, want /var/log", got)
	}
	if got := restarted.lastSFTPLocalDir(hostB, "ops@10.0.0.2:22"); !sameLocalFolder(got, localB) {
		t.Fatalf("hostB local = %q, want %q", got, localB)
	}
	// Endpoint change must not reuse the old server's remote folder.
	if got := restarted.lastSFTPRemoteDir(hostA, "admin@10.0.0.99:22"); got != "" {
		t.Fatalf("changed endpoint remote = %q, want empty", got)
	}
}

func TestDockedSFTPRemembersAndRestoresLastDirectories(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	localDir := t.TempDir()

	// Navigate to a non-default remote folder and a non-default local folder.
	state.listSFTP(session.files, "/home/test/docs")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/docs"
	})
	state.toggleSFTPPane(session.files)
	if err := state.navigateLocalDirectory(session.files, localDir); err != nil {
		t.Fatalf("navigateLocalDirectory: %v", err)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return sameLocalFolder(view.lfolder.path, localDir)
	})

	// Simulate a brand new connection (fresh session with no in-memory fileHistory).
	state.closeSFTP(session)
	session.fileHistory = [2]sftpSavedHistory{}

	state.openSFTP(session)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/docs"
	})
	state.toggleSFTPPane(session.files)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return sameLocalFolder(view.lfolder.path, localDir)
	})

	// When the remembered remote directory is gone, fall back to home (/home/test).
	remote.mu.Lock()
	if remote.missing == nil {
		remote.missing = map[string]bool{}
	}
	remote.missing["/home/test/docs"] = true
	remote.mu.Unlock()

	state.closeSFTP(session)
	session.fileHistory = [2]sftpSavedHistory{}

	state.openSFTP(session)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test"
	})
}

func TestSFTPWorkspaceRestoresLastRemoteAndLocalDirectories(t *testing.T) {
	state, source, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/srv/work"] = []os.FileInfo{
		workbenchFileInfo{name: "app.conf", mode: 0o644, size: 10},
	}
	remote.mu.Unlock()

	localWork := t.TempDir()
	state.rememberSFTPLastRemote(source.host, source.Address, "/srv/work")
	state.rememberSFTPLastLocal(source.host, source.Address, localWork)

	// Close docked panel so openSFTPWindow starts without an active panel path.
	state.closeSFTP(source)
	source.fileHistory = [2]sftpSavedHistory{}

	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		lt := w.testLocalTab()
		return rt != nil && rt.ready() && !rt.view.busy && rt.folder().path == "/srv/work" &&
			lt != nil && lt.folder() != nil && sameLocalFolder(lt.folder().path, localWork)
	})
}

func TestMergeSFTPLastDirectoriesKeepsConcurrentDirectoryUpdates(t *testing.T) {
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	localOld, localNew := t.TempDir(), t.TempDir()
	uploadNew := t.TempDir()
	previous := map[string]savedSFTPLastDir{
		"host_alpha": {
			Remote:        "/srv/remote-new",
			Local:         localOld,
			Upload:        uploadNew,
			UploadUpdated: base.Add(3 * time.Minute),
			Endpoint:      "root@10.0.0.1:22",
			Updated:       base.Add(time.Minute),
			RemoteUpdated: base.Add(time.Minute),
			LocalUpdated:  base,
		},
	}
	next := map[string]savedSFTPLastDir{
		"host_alpha": {
			Remote:        "/srv/remote-old",
			Local:         localNew,
			Endpoint:      "root@10.0.0.1:22",
			Updated:       base.Add(2 * time.Minute),
			RemoteUpdated: base,
			LocalUpdated:  base.Add(2 * time.Minute),
		},
	}
	currentJSON, err := json.Marshal(map[string]any{"sftp_last_directories": previous})
	if err != nil {
		t.Fatal(err)
	}
	nextJSON, err := json.Marshal(map[string]any{"sftp_last_directories": next})
	if err != nil {
		t.Fatal(err)
	}
	mergedJSON, err := mergeSFTPLastDirectories(currentJSON, nextJSON)
	if err != nil {
		t.Fatal(err)
	}
	var merged struct {
		Dirs map[string]savedSFTPLastDir `json:"sftp_last_directories"`
	}
	if err := json.Unmarshal(mergedJSON, &merged); err != nil {
		t.Fatal(err)
	}
	got := merged.Dirs["host_alpha"]
	if got.Remote != "/srv/remote-new" || !got.RemoteUpdated.Equal(base.Add(time.Minute)) {
		t.Fatalf("merged remote = %q at %v, want /srv/remote-new at %v", got.Remote, got.RemoteUpdated, base.Add(time.Minute))
	}
	if !sameLocalFolder(got.Local, localNew) || !got.LocalUpdated.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("merged local = %q at %v, want %q at %v", got.Local, got.LocalUpdated, localNew, base.Add(2*time.Minute))
	}
	if !sameLocalFolder(got.Upload, uploadNew) {
		t.Fatalf("merged upload = %q, want %q", got.Upload, uploadNew)
	}
	if !got.Updated.Equal(base.Add(3 * time.Minute)) {
		t.Fatalf("merged recency = %v, want %v", got.Updated, base.Add(3*time.Minute))
	}
}

func TestSFTPLastDirectoryReuseRefreshesRecencyBeforeEviction(t *testing.T) {
	options := freshOptions(t)
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	now := base
	options.WallNow = func() time.Time { return now }
	state := newTestState(t, options)

	reusedKey := "old@host:22"
	state.sftpLastDirs = make(map[string]savedSFTPLastDir, maxSFTPLastDirectories)
	for i := 0; i < maxSFTPLastDirectories; i++ {
		key := fmt.Sprintf("host-%03d", i)
		at := base.Add(time.Duration(i) * time.Second)
		entry := savedSFTPLastDir{
			Remote:        fmt.Sprintf("/srv/%d", i),
			Endpoint:      "root@host:22",
			Updated:       at,
			RemoteUpdated: at,
		}
		if i == 0 {
			key = reusedKey
			entry.Endpoint = reusedKey
		}
		state.sftpLastDirs[key] = entry
	}
	now = base.Add(24 * time.Hour)
	reusedHost := Host{Protocol: protocolSSH}
	// Remembering the same folder refreshes its timestamp instead of returning
	// early and leaving the host to be evicted first.
	state.rememberSFTPLastRemote(reusedHost, reusedKey, "/srv/0")
	entry := state.sftpLastDirs[reusedKey]
	if !entry.RemoteUpdated.Equal(now) || !entry.Updated.Equal(now) {
		t.Fatalf("reused entry timestamp = %v / %v, want %v", entry.RemoteUpdated, entry.Updated, now)
	}
	now = now.Add(time.Second)
	state.rememberSFTPLastRemote(Host{Protocol: protocolSSH}, "new@host:22", "/srv/new")
	if _, ok := state.sftpLastDirs[reusedKey]; !ok {
		t.Fatal("reused host was evicted instead of the unvisited oldest host")
	}
	if _, ok := state.sftpLastDirs["host-001"]; ok {
		t.Fatal("the unvisited oldest host should have been evicted")
	}
	if len(state.sftpLastDirs) != maxSFTPLastDirectories {
		t.Fatalf("entry count = %d, want %d", len(state.sftpLastDirs), maxSFTPLastDirectories)
	}

	restarted := newTestState(t, options)
	got, ok := restarted.sftpLastDirs[reusedKey]
	if !ok || !got.RemoteUpdated.Equal(base.Add(24*time.Hour)) {
		t.Fatalf("persisted reused entry = %+v, want remote updated %v", got, base.Add(24*time.Hour))
	}
}

func TestSFTPLastDirectoriesRestoreDoesNotRecordOrSave(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	host := session.host
	if host.ID == 0 {
		t.Fatal("fixture session has no saved host id")
	}
	hostKey := sftpLastDirKey(host, session.Address)
	if hostKey == "" {
		t.Fatal("fixture host has no last-directory key")
	}
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	previousLocal := t.TempDir()
	state.sftpLastDirs = map[string]savedSFTPLastDir{
		hostKey: {
			Remote:        "/home/test",
			Local:         previousLocal,
			Endpoint:      session.Address,
			Updated:       base,
			RemoteUpdated: base,
			LocalUpdated:  base,
		},
	}
	state.save()
	saved := state.snapshot()
	workspaceLocal := t.TempDir()
	saved.SFTPWorkspace = &savedSFTPWorkspace{
		Initialized: true,
		SplitRatio:  0.5,
		Panes: [2]savedSFTPWorkspacePane{
			// Remote on side 0 and local on side 1: the local listing records
			// its folder against the visible remote server synchronously.
			{Tabs: []savedSFTPPaneTab{{Kind: "remote", HostID: host.ID, Path: "/home/test/docs"}}},
			{Tabs: []savedSFTPPaneTab{{Kind: "local", Path: workspaceLocal}}},
		},
	}
	before, err := os.ReadFile(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	state.closeSFTP(session)
	state.restore(saved)
	after, err := os.ReadFile(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("restoring the workspace saved state before the rest of the profile was restored")
	}
	entry := state.sftpLastDirs[hostKey]
	if !sameLocalFolder(entry.Local, previousLocal) || !entry.LocalUpdated.Equal(base) {
		t.Fatalf("restored workspace overwrote remembered local directory: %+v", entry)
	}
}
