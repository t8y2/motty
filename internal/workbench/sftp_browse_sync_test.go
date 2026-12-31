package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func openDeepSFTPWorkspaceFixture(t *testing.T, remoteDirs map[string][]os.FileInfo, startRemote string) (*State, *sftpWindow, *sftpPaneTab, *sftpPaneTab, *workbenchSFTPRemote, string) {
	t.Helper()
	state, _, w, localTab, remoteTab, remote, _ := openSFTPWorkspaceFixture(t)
	remote.mu.Lock()
	for dir, entries := range remoteDirs {
		remote.entries[dir] = entries
	}
	remote.mu.Unlock()
	w.navigateTab(remoteTab, startRemote)
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && remoteTab.folder().path == startRemote
	})
	return state, w, localTab, remoteTab, remote, t.TempDir()
}

func TestSFTPBrowseSyncClimbAboveDifferentRootsAndBackRestoresOriginalPair(t *testing.T) {
	now := time.Now()
	remoteDirs := map[string][]os.FileInfo{
		"/":                {workbenchFileInfo{name: "srv", mode: os.ModeDir | 0o755, when: now}},
		"/srv":             {workbenchFileInfo{name: "web", mode: os.ModeDir | 0o755, when: now}, workbenchFileInfo{name: "logs", mode: os.ModeDir | 0o755, when: now}},
		"/srv/logs":        {},
		"/srv/web":         {workbenchFileInfo{name: "app", mode: os.ModeDir | 0o755, when: now}, workbenchFileInfo{name: "other", mode: os.ModeDir | 0o755, when: now}},
		"/srv/web/other":   {},
		"/srv/web/project": {},
		"/srv/web/app":     {workbenchFileInfo{name: "sub", mode: os.ModeDir | 0o755, when: now}},
		"/srv/web/app/sub": {},
	}
	state, w, localTab, remoteTab, _, base := openDeepSFTPWorkspaceFixture(t, remoteDirs, "/srv/web/app")

	// Intentionally pair completely different path component names:
	// local <base>/tmp/clients/project <-> remote /srv/web/app.
	// <base>/tmp/web/app does not exist, so mistaking the rebased ancestor for
	// the pairing would fail or prompt to create it.
	localTmp := filepath.Join(base, "tmp")
	localClients := filepath.Join(localTmp, "clients")
	localProject := filepath.Join(localClients, "project")
	localSub := filepath.Join(localProject, "sub")
	localLogs := filepath.Join(localTmp, "logs")
	localOther := filepath.Join(localClients, "other")
	for _, dir := range []string{localSub, localLogs, localOther} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.navigateTab(localTab, localProject)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localProject
	})

	w.toggleBrowseSync()
	origRoots := [2]string{localProject, "/srv/web/app"}
	if !w.browse.enabled || w.browse.roots != origRoots {
		t.Fatalf("initial browse sync = enabled:%t roots:%v", w.browse.enabled, w.browse.roots)
	}

	// Climb two levels from remote breadcrumbs (/srv/web/app -> /srv).
	remoteCrumbs := remoteTab.folder().crumbs
	if got := remoteCrumbs[len(remoteCrumbs)-3].path; got != "/srv" {
		t.Fatalf("two-levels-up crumb = %q, want /srv", got)
	}
	w.click(sftpWindowBreadcrumbs[1].At(len(remoteCrumbs) - 3))
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv" && localTab.folder().path == localTmp
	})
	if !w.browse.enabled {
		t.Fatalf("browse sync paused when climbing two levels; notices=%+v", w.notices.items)
	}
	if w.browse.roots != origRoots {
		t.Fatalf("original roots overwritten after climb: got %v, want %v", w.browse.roots, origRoots)
	}
	if w.browse.climbed != [2]string{localTmp, "/srv"} {
		t.Fatalf("climbed roots = %v, want [%q /srv]", w.browse.climbed, localTmp)
	}

	// Pressing Back from the remote pane must restore the original pair
	// (/srv/web/app <-> <base>/tmp/clients/project), never <base>/tmp/web/app.
	if !state.navigateSFTPHistory(remoteTab.view, false, -1) {
		t.Fatal("remote Back navigation did not start")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web/app" && localTab.folder().path == localProject
	})
	if !w.browse.enabled || w.browse.roots != origRoots || w.browse.climbed != [2]string{} {
		t.Fatalf("after Back: enabled=%t roots=%v climbed=%v", w.browse.enabled, w.browse.roots, w.browse.climbed)
	}
	if localTab.view.dialog != sftpDialogNone {
		t.Fatalf("unexpected dialog %v after Back", localTab.view.dialog)
	}

	// Pressing Forward climbs back to /srv <-> <base>/tmp cleanly.
	if !state.navigateSFTPHistory(remoteTab.view, false, 1) {
		t.Fatal("remote Forward navigation did not start")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv" && localTab.folder().path == localTmp
	})

	// Descending into the intermediate ancestor (/srv/web) follows the original
	// spine (<base>/tmp/clients), not <base>/tmp/web.
	w.navigateTab(remoteTab, "/srv/web")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web" && localTab.folder().path == localClients
	})
	if !w.browse.enabled || w.browse.roots != origRoots {
		t.Fatalf("after intermediate ancestor: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
	}

	// Entering a sibling under /srv/web maps under <base>/tmp/clients/other.
	w.navigateTab(remoteTab, "/srv/web/other")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web/other" && localTab.folder().path == localOther
	})

	// Climbing two levels from /srv/web/other to /srv and entering /srv/logs
	// still preserves the original pairing when navigating back to /srv/web/app/sub.
	w.navigateTab(remoteTab, "/srv")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv" && localTab.folder().path == localTmp
	})
	w.navigateTab(localTab, localLogs)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localLogs && remoteTab.folder().path == "/srv/logs"
	})
	w.navigateTab(remoteTab, "/srv/web/app/sub")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web/app/sub" && localTab.folder().path == localSub
	})
	if !w.browse.enabled || w.browse.roots != origRoots || w.browse.climbed != [2]string{} {
		t.Fatalf("after returning under original roots: enabled=%t roots=%v climbed=%v", w.browse.enabled, w.browse.roots, w.browse.climbed)
	}

	// The sibling named "project" would alias the original local root. Let
	// remote navigation proceed independently, with no local read or prompt.
	w.navigateTab(remoteTab, "/srv/web")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web" && localTab.folder().path == localClients
	})
	w.navigateTab(remoteTab, "/srv/web/project")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/srv/web/project"
	})
	if w.browse.enabled || localTab.folder().path != localClients || localTab.view.dialog != sftpDialogNone {
		t.Fatalf("ambiguous sibling: synced=%t local=%q dialog=%v", w.browse.enabled, localTab.folder().path, localTab.view.dialog)
	}
}

func TestSFTPBrowseSyncBreadcrumbUpTwoLevelsFromLocalPane(t *testing.T) {
	now := time.Now()
	remoteDirs := map[string][]os.FileInfo{
		"/":                       {workbenchFileInfo{name: "ssd", mode: os.ModeDir | 0o755, when: now}},
		"/ssd":                    {workbenchFileInfo{name: "tomcat", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat":             {workbenchFileInfo{name: "webapps", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat/webapps":     {workbenchFileInfo{name: "app", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat/webapps/app": {},
	}
	state, w, localTab, remoteTab, _, base := openDeepSFTPWorkspaceFixture(t, remoteDirs, "/ssd/tomcat/webapps/app")
	localRoot := filepath.Join(base, "work", "svc", "site", "dist")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, localRoot)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localRoot
	})

	w.toggleBrowseSync()
	origRoots := [2]string{localRoot, "/ssd/tomcat/webapps/app"}

	// Click two levels up in the local breadcrumb bar (<base>/work/svc).
	localCrumbs := localTab.folder().crumbs
	localSvc := filepath.Join(base, "work", "svc")
	if got := localCrumbs[len(localCrumbs)-3].path; got != localSvc {
		t.Fatalf("local two-levels-up crumb = %q, want %q", got, localSvc)
	}
	w.click(sftpWindowBreadcrumbs[0].At(len(localCrumbs) - 3))
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localSvc && remoteTab.folder().path == "/ssd/tomcat"
	})
	if !w.browse.enabled || w.browse.roots != origRoots {
		t.Fatalf("after local two-level climb: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
	}

	// Pressing Back on local restores both original paths.
	if !state.navigateSFTPHistory(localTab.view, true, -1) {
		t.Fatal("local Back navigation did not start")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localRoot && remoteTab.folder().path == "/ssd/tomcat/webapps/app"
	})
	if !w.browse.enabled || w.browse.roots != origRoots {
		t.Fatalf("after local Back: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
	}
}

func TestSFTPBrowseSyncStopsWhenCounterpartCannotClimbAsFar(t *testing.T) {
	now := time.Now()
	remoteDirs := map[string][]os.FileInfo{
		"/":  {workbenchFileInfo{name: "c", mode: os.ModeDir | 0o755, when: now}},
		"/c": {},
	}
	state, w, localTab, remoteTab, _, base := openDeepSFTPWorkspaceFixture(t, remoteDirs, "/c")
	localA := filepath.Join(base, "a")
	localB := filepath.Join(localA, "b")
	localC := filepath.Join(localB, "c")
	if err := os.MkdirAll(localC, 0o755); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, localC)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localC
	})

	w.toggleBrowseSync()
	// Climbing 1 level reaches "/" on the remote side and stays synced.
	w.navigateTab(localTab, localB)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localB && remoteTab.folder().path == "/"
	})
	if !w.browse.enabled || w.browse.roots != [2]string{localC, "/c"} || w.browse.climbed != [2]string{localB, "/"} {
		t.Fatalf("climbing 1 level to remote root failed: enabled=%t roots=%v climbed=%v", w.browse.enabled, w.browse.roots, w.browse.climbed)
	}

	// Climbing another level has no parent above "/" on the remote side: sync must pause conservatively.
	w.notices.items = nil
	w.navigateTab(localTab, localA)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localA
	})
	if w.browse.enabled || w.browse.climbed != [2]string{} {
		t.Fatalf("browse sync did not pause cleanly: enabled=%t climbed=%v", w.browse.enabled, w.browse.climbed)
	}
	if remoteTab.folder().path != "/" {
		t.Fatalf("remote path = %q, want /", remoteTab.folder().path)
	}
	if len(w.notices.items) == 0 || w.notices.items[0].detail != state.messages.SFTPWindow.BrowseOutside {
		t.Fatalf("expected BrowseOutside notice, got %+v", w.notices.items)
	}
}

type failingPathRemote struct {
	*workbenchSFTPRemote
	failPath string
	err      error
}

func (r *failingPathRemote) ReadDir(p string) ([]os.FileInfo, error) {
	if p == r.failPath {
		return nil, r.err
	}
	return r.workbenchSFTPRemote.ReadDir(p)
}

func TestSFTPBrowseSyncFailedAncestorReadKeepsPreviousRoots(t *testing.T) {
	now := time.Now()
	remoteDirs := map[string][]os.FileInfo{
		"/":            {workbenchFileInfo{name: "srv", mode: os.ModeDir | 0o755, when: now}},
		"/srv":         {workbenchFileInfo{name: "web", mode: os.ModeDir | 0o755, when: now}},
		"/srv/web":     {workbenchFileInfo{name: "app", mode: os.ModeDir | 0o755, when: now}},
		"/srv/web/app": {},
	}
	state, w, localTab, remoteTab, remote, base := openDeepSFTPWorkspaceFixture(t, remoteDirs, "/srv/web/app")
	denied := &failingPathRemote{workbenchSFTPRemote: remote, failPath: "/srv", err: errors.New("permission denied")}
	remoteTab.view.worker.Close()
	remoteTab.view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return denied, nil }, w.wakeMain)

	localSrv := filepath.Join(base, "localroot")
	localApp := filepath.Join(localSrv, "clients", "project")
	if err := os.MkdirAll(localApp, 0o755); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, localApp)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localApp
	})

	w.toggleBrowseSync()
	initialRoots := w.browse.roots
	// Climb two levels from local side; remote /srv fails with permission denied.
	w.navigateTab(localTab, localSrv)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localSrv
	})
	if w.browse.enabled {
		t.Fatal("browse sync stayed enabled after counterpart ancestor listing failed")
	}
	if w.browse.roots != initialRoots || w.browse.climbed != [2]string{} {
		t.Fatalf("roots/climbed changed on failed ancestor sync: roots=%v climbed=%v", w.browse.roots, w.browse.climbed)
	}
	if remoteTab.folder().path != "/srv/web/app" {
		t.Fatalf("remote path changed despite permission error: %q", remoteTab.folder().path)
	}
}

func TestBrowseDestinationTabsPreservesRootsAndRejectsUnsafeMappings(t *testing.T) {
	base := t.TempDir()
	localTmp := filepath.Join(base, "tmp")
	localClients := filepath.Join(localTmp, "clients")
	localProject := filepath.Join(localClients, "project")
	roots := [2]string{localProject, "/srv/web/app"}
	climbed := [2]string{localTmp, "/srv"}
	localTab := &sftpPaneTab{kind: sftpPaneLocal, view: &sftpView{local: true}}
	remoteTab := &sftpPaneTab{kind: sftpPaneRemote, view: &sftpView{}}
	otherRemoteTab := &sftpPaneTab{kind: sftpPaneRemote, view: &sftpView{}}

	// Returning to original roots clears climbed and restores original pairing.
	if got, nextClimbed, ok := browseDestinationTabs(remoteTab, localTab, 1, roots, climbed, "/srv/web/app"); !ok || nextClimbed != [2]string{} || got != localProject {
		t.Fatalf("return to original root = (%q, climbed=%v, ok=%t)", got, nextClimbed, ok)
	}
	// Jumping under an intermediate ancestor (/srv/web/other) while climbed at /srv
	// maps along the deepest paired spine ancestor (/srv/web <-> <base>/tmp/clients).
	if got, nextClimbed, ok := browseDestinationTabs(remoteTab, localTab, 1, roots, climbed, "/srv/web/other"); !ok || nextClimbed != climbed || got != filepath.Join(localClients, "other") {
		t.Fatalf("intermediate spine sibling = (%q, climbed=%v, ok=%t)", got, nextClimbed, ok)
	}
	for _, tt := range []struct {
		name, destination string
		side              int
	}{
		{"remote into original local root", "/srv/web/project", 1},
		{"local into original remote root", filepath.Join(localClients, "app"), 0},
		{"remote into intermediate local subtree", "/srv/clients/other", 1},
		{"local into intermediate remote subtree", filepath.Join(localTmp, "web", "other"), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tabs := [2]*sftpPaneTab{localTab, remoteTab}
			if got, next, ok := browseDestinationTabs(tabs[tt.side], tabs[1-tt.side], tt.side, roots, climbed, tt.destination); ok || got != "" || next != [2]string{} {
				t.Fatalf("ambiguous mapping = (%q, climbed=%v, ok=%t)", got, next, ok)
			}
		})
	}
	// Remote <-> Remote climbing two levels with distinct component names.
	if got, nextClimbed, ok := browseDestinationTabs(remoteTab, otherRemoteTab, 0, [2]string{"/srv/web/app", "/data/clients/project"}, [2]string{}, "/srv"); !ok || nextClimbed != [2]string{"/srv", "/data"} || got != "/data" {
		t.Fatalf("remote-to-remote ancestor mapping = (%q, climbed=%v, ok=%t)", got, nextClimbed, ok)
	}
	// Without climbing first, sibling directories must still be rejected.
	if got, nextClimbed, ok := browseDestinationTabs(localTab, remoteTab, 0, roots, [2]string{}, filepath.Join(localTmp, "logs")); ok || nextClimbed != [2]string{} || got != "" {
		t.Fatalf("sibling directory unexpectedly mapped without climb: (%q, climbed=%v, ok=%t)", got, nextClimbed, ok)
	}
	if got, nextClimbed, ok := browseDestinationTabs(remoteTab, localTab, 1, roots, [2]string{}, "/srv/web/app-other"); ok || nextClimbed != [2]string{} || got != "" {
		t.Fatalf("prefix sibling unexpectedly mapped: (%q, climbed=%v, ok=%t)", got, nextClimbed, ok)
	}
	// Counterpart shallower than climb depth must be rejected.
	if got, _, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{localProject, "/only"}, [2]string{}, localTmp); ok || got != "" {
		t.Fatalf("over-deep ancestor climb unexpectedly mapped: (%q, ok=%t)", got, ok)
	}
	if runtime.GOOS == "windows" {
		if _, _, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{`C:\ssd\tomcat`, "/ssd/tomcat"}, [2]string{}, `D:\ssd`); ok {
			t.Fatal("cross-volume Windows ancestor unexpectedly mapped")
		}
		if _, _, ok := browseDestinationTabs(remoteTab, localTab, 1, [2]string{`C:\ssd\tomcat`, "/ssd/tomcat"}, [2]string{}, "/srv/web/app/CON"); ok {
			t.Fatal("unsafe Windows device name unexpectedly mapped")
		}
	}
}
