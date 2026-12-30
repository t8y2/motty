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

func TestSFTPBrowseSyncBreadcrumbUpTwoLevelsKeepsSyncAndRebasesRoots(t *testing.T) {
	now := time.Now()
	remoteDirs := map[string][]os.FileInfo{
		"/":                           {workbenchFileInfo{name: "ssd", mode: os.ModeDir | 0o755, when: now}},
		"/ssd":                        {workbenchFileInfo{name: "tomcat", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat":                 {workbenchFileInfo{name: "webapps", mode: os.ModeDir | 0o755, when: now}, workbenchFileInfo{name: "logs", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat/logs":            {},
		"/ssd/tomcat/webapps":         {workbenchFileInfo{name: "app", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat/webapps/app":     {workbenchFileInfo{name: "sub", mode: os.ModeDir | 0o755, when: now}},
		"/ssd/tomcat/webapps/app/sub": {},
	}
	state, w, localTab, remoteTab, _, base := openDeepSFTPWorkspaceFixture(t, remoteDirs, "/ssd/tomcat/webapps/app")

	localTomcat := filepath.Join(base, "ssd", "tomcat")
	localWebapps := filepath.Join(localTomcat, "webapps")
	localApp := filepath.Join(localWebapps, "app")
	localSub := filepath.Join(localApp, "sub")
	localLogs := filepath.Join(localTomcat, "logs")
	for _, dir := range []string{localSub, localLogs} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.navigateTab(localTab, localApp)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localApp
	})

	// Enable sync at .../webapps/app <-> /ssd/tomcat/webapps/app, then enter one child level.
	w.toggleBrowseSync()
	if !w.browse.enabled || w.browse.roots != [2]string{localApp, "/ssd/tomcat/webapps/app"} {
		t.Fatalf("initial browse sync = enabled:%t roots:%v", w.browse.enabled, w.browse.roots)
	}
	w.navigateTab(remoteTab, "/ssd/tomcat/webapps/app/sub")
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localSub && remoteTab.folder().path == "/ssd/tomcat/webapps/app/sub"
	})

	// Clicking one level up (back to the paired root) stays synced without rebasing.
	remoteCrumbs := remoteTab.folder().crumbs
	w.click(sftpWindowBreadcrumbs[1].At(len(remoteCrumbs) - 2))
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/ssd/tomcat/webapps/app" && localTab.folder().path == localApp
	})
	if !w.browse.enabled || w.browse.roots != [2]string{localApp, "/ssd/tomcat/webapps/app"} {
		t.Fatalf("after one level up: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
	}

	// Clicking two levels up in breadcrumbs (from .../webapps/app to .../tomcat)
	// climbs above the initial roots on both sides and rebases the paired roots.
	remoteCrumbs = remoteTab.folder().crumbs
	if got := remoteCrumbs[len(remoteCrumbs)-3].path; got != "/ssd/tomcat" {
		t.Fatalf("two-levels-up crumb = %q, want /ssd/tomcat", got)
	}
	w.click(sftpWindowBreadcrumbs[1].At(len(remoteCrumbs) - 3))
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && remoteTab.folder().path == "/ssd/tomcat"
	})
	if !w.browse.enabled {
		t.Fatalf("browse sync paused when clicking two levels up; notices=%+v", w.notices.items)
	}
	if localTab.folder().path != localTomcat {
		t.Fatalf("local path = %q, want %q", localTab.folder().path, localTomcat)
	}
	if w.browse.roots != [2]string{localTomcat, "/ssd/tomcat"} {
		t.Fatalf("rebased roots = %v, want [%q /ssd/tomcat]", w.browse.roots, localTomcat)
	}

	// Entering a sibling directory under the rebased ancestor stays synced.
	w.navigateTab(localTab, localLogs)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localLogs && remoteTab.folder().path == "/ssd/tomcat/logs"
	})
	if !w.browse.enabled {
		t.Fatal("browse sync disabled when entering sibling folder under rebased roots")
	}

	// Clicking two levels up from the local pane's breadcrumbs also stays synced.
	localCrumbs := localTab.folder().crumbs
	localSSD := filepath.Join(base, "ssd")
	if got := localCrumbs[len(localCrumbs)-3].path; got != localSSD {
		t.Fatalf("local two-levels-up crumb = %q, want %q", got, localSSD)
	}
	w.click(sftpWindowBreadcrumbs[0].At(len(localCrumbs) - 3))
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localSSD && remoteTab.folder().path == "/ssd"
	})
	if !w.browse.enabled || w.browse.roots != [2]string{localSSD, "/ssd"} {
		t.Fatalf("after local two levels up: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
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
	if !w.browse.enabled || w.browse.roots != [2]string{localB, "/"} {
		t.Fatalf("climbing 1 level to remote root failed: enabled=%t roots=%v", w.browse.enabled, w.browse.roots)
	}

	// Climbing another level has no parent above "/" on the remote side: sync must pause conservatively.
	w.notices.items = nil
	w.navigateTab(localTab, localA)
	waitSFTPWorkspace(t, state, func() bool {
		return w.browse.pending == nil && !w.navigationBusy() && localTab.folder().path == localA
	})
	if w.browse.enabled {
		t.Fatal("browse sync stayed enabled even though counterpart could not climb above /")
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

	localSrv := filepath.Join(base, "srv")
	localApp := filepath.Join(localSrv, "web", "app")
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
	if w.browse.roots != initialRoots {
		t.Fatalf("roots changed on failed ancestor sync: got %v, want %v", w.browse.roots, initialRoots)
	}
	if remoteTab.folder().path != "/srv/web/app" {
		t.Fatalf("remote path changed despite permission error: %q", remoteTab.folder().path)
	}
}

func TestBrowseDestinationTabsRejectsCrossBranchAndUnsafeMappings(t *testing.T) {
	base := t.TempDir()
	localRoot := filepath.Join(base, "ssd", "tomcat", "webapps")
	remoteRoot := "/ssd/tomcat/webapps"
	localTab := &sftpPaneTab{kind: sftpPaneLocal, view: &sftpView{local: true}}
	remoteTab := &sftpPaneTab{kind: sftpPaneRemote, view: &sftpView{}}
	otherRemoteTab := &sftpPaneTab{kind: sftpPaneRemote, view: &sftpView{}}

	// Descendant and root mappings do not rebase.
	if got, rebase, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{localRoot, remoteRoot}, filepath.Join(localRoot, "app")); !ok || rebase || got != "/ssd/tomcat/webapps/app" {
		t.Fatalf("descendant mapping = (%q, rebase=%t, ok=%t)", got, rebase, ok)
	}
	// Remote <-> Remote climbing two levels succeeds and marks rebase.
	if got, rebase, ok := browseDestinationTabs(remoteTab, otherRemoteTab, 0, [2]string{"/ssd/tomcat/webapps", "/data/tomcat/webapps"}, "/ssd"); !ok || !rebase || got != "/data" {
		t.Fatalf("remote-to-remote ancestor mapping = (%q, rebase=%t, ok=%t)", got, rebase, ok)
	}
	// Sibling directory (neither descendant nor ancestor) must be rejected.
	if got, rebase, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{localRoot, remoteRoot}, filepath.Join(base, "ssd", "nginx")); ok || rebase || got != "" {
		t.Fatalf("sibling directory unexpectedly mapped: (%q, rebase=%t, ok=%t)", got, rebase, ok)
	}
	if got, rebase, ok := browseDestinationTabs(remoteTab, localTab, 1, [2]string{localRoot, remoteRoot}, "/ssd/tomcat/webapps-other"); ok || rebase || got != "" {
		t.Fatalf("prefix sibling unexpectedly mapped: (%q, rebase=%t, ok=%t)", got, rebase, ok)
	}
	// Counterpart shallower than climb depth must be rejected.
	if got, rebase, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{localRoot, "/only"}, filepath.Join(base, "ssd")); ok || rebase || got != "" {
		t.Fatalf("over-deep ancestor climb unexpectedly mapped: (%q, rebase=%t, ok=%t)", got, rebase, ok)
	}
	if runtime.GOOS == "windows" {
		if _, _, ok := browseDestinationTabs(localTab, remoteTab, 0, [2]string{`C:\ssd\tomcat`, "/ssd/tomcat"}, `D:\ssd`); ok {
			t.Fatal("cross-volume Windows ancestor unexpectedly mapped")
		}
		if _, _, ok := browseDestinationTabs(remoteTab, localTab, 1, [2]string{`C:\ssd\tomcat`, "/ssd/tomcat"}, "/ssd/tomcat/CON"); ok {
			t.Fatal("unsafe Windows device name unexpectedly mapped")
		}
	}
}
