package workbench

import (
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
