package workbench

import (
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"golang.org/x/crypto/ssh"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func TestSFTPOwnedTabRecoversAfterTerminalReconnect(t *testing.T) {
	for _, test := range []struct {
		name            string
		refused         bool
		sharingDisabled bool
	}{
		{name: "reuse the reconnected terminal"},
		{name: "server requires a separate transport", refused: true},
		{name: "connection sharing is off", sharingDisabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newSharingWorld(t)
			options.Invalidate = func() {}
			state := newTestState(t, options)
			t.Cleanup(state.Close)
			if test.sharingDisabled {
				state.shareConnections = shareConnectionsOff
			}
			host := state.hosts[0]
			const directory = "/home/test/docs"

			state.openHostSFTPWindow(host)
			workspace := state.sftpWorkspace
			tab := workspace.visibleTabOn(1)
			first := world.conns[0]
			first.sftp = &workbenchSFTPRemote{cwd: directory}
			first.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && tab.view.path == directory })

			state.openHostSession(host)
			terminal := world.conns[1]
			terminal.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			state.Wake()
			if len(world.shared) != 0 || !tab.connected() {
				t.Fatal("connecting the terminal disturbed an online file tab")
			}
			disconnectEstablished(first, state)
			disconnectEstablished(terminal, state)
			if tab.connected() {
				t.Fatal("file tab is still online after its connection dropped")
			}

			// The new file only exists in the next connection's view of the
			// original directory. Keeping stale rows or opening the home
			// directory instead cannot satisfy the check below.
			next := &workbenchSFTPRemote{
				cwd: "/home/test",
				entries: map[string][]os.FileInfo{
					directory: {workbenchFileInfo{name: "after-reconnect.txt"}},
				},
			}
			world.lentSFTP = next
			if test.refused {
				world.lentSFTPErr = &ssh.OpenChannelError{Reason: ssh.Prohibited}
			}
			state.reconnect(&state.sessions[0])
			world.conns[2].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			wantDials, wantShares := 3, 1
			if test.sharingDisabled {
				wantShares = 0
			}
			if test.refused || test.sharingDisabled {
				wantDials = 4
				waitSFTPWorkspace(t, state, func() bool { return len(world.conns) == 4 })
				world.conns[3].sftp = next
				world.conns[3].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
			}
			waitSFTPWorkspace(t, state, func() bool {
				return !tab.view.busy && len(tab.view.rows) == 1
			})
			if workspace.visibleTabOn(1) != tab || tab.view.path != directory ||
				tab.view.rows[0].entry.Name != "after-reconnect.txt" || workspace.refreshDisabled(1) {
				t.Fatal("the existing file tab did not restore its directory and refresh control")
			}
			if len(world.shared) != wantShares || len(world.conns) != wantDials {
				t.Fatalf("terminal reconnect total dials=%d leases=%d, want %d and %d", len(world.conns), len(world.shared), wantDials, wantShares)
			}
		})
	}
}

// A file session's own SSH transport uses TCP keepalive without InteractiveOnly,
// which would withhold the file transport itself. The saved host is unchanged,
// and an ordinary SSH host keeps sending keepalive@openssh.com.
func TestSFTPSessionUsesTCPKeepAliveWithoutInteractiveOnly(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	before := state.hosts[0]
	parsed, err := parseConnection("sftp://deploy:ticket@prod.example.com:22")
	if err != nil {
		t.Fatal(err)
	}
	state.connectParsed(parsed)
	if len(world.configs) != 1 {
		t.Fatalf("sftp session dialed %d connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.InteractiveOnly || config.DeviceConsole {
		t.Fatalf("sftp session config = %+v, want file transport available", config)
	}
	if config.KeepAlive.Interval <= 0 || !config.KeepAlive.UseTCP || !config.KeepAlive.SendIgnore || config.KeepAlive.CountMax == nil {
		t.Fatalf("sftp session keepalive = %+v, want TCP probes and idle SSH traffic", config.KeepAlive)
	}
	after := state.hosts[0]
	if after.tcpKeepAlive || after.InteractiveOnly != before.InteractiveOnly || after.ProbesRefused != before.ProbesRefused {
		t.Fatalf("sftp session changed the saved host: before %+v, after %+v", before, after)
	}

	world, options = newWorld(t)
	options.Invalidate = func() {}
	ordinary := newTestState(t, options)
	t.Cleanup(ordinary.Close)
	openHost(ordinary)
	if len(world.configs) != 1 {
		t.Fatalf("ordinary terminal dialed %d connections, want 1", len(world.configs))
	}
	if world.configs[0].KeepAlive.UseTCP || world.configs[0].KeepAlive.SendIgnore {
		t.Fatalf("ordinary SSH host keepalive = %+v, want SSH global requests", world.configs[0].KeepAlive)
	}
}

func TestSFTPlinkWithPasswordDoesNotBorrowConnectedSession(t *testing.T) {
	world, options := newSharingWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	conn := world.connectFirst(t, state)
	conn.shell(t).say("\x1b[0m")
	state.Wake()
	state.shareConnections = shareConnectionsOn
	host := state.sessions[0].host
	if host.ID == 0 {
		t.Fatal("connected terminal session has no saved host id")
	}

	parsed, err := parseConnection("sftp://deploy:ticket@prod.example.com:22")
	if err != nil {
		t.Fatal(err)
	}
	dialsBefore := len(world.conns)
	state.connectParsed(parsed)

	if len(world.conns) != dialsBefore+1 || len(world.shared) != 0 {
		t.Fatalf("sftp link with password dialed %d connections and borrowed %d, want %d dialed and none borrowed",
			len(world.conns)-dialsBefore, len(world.shared), 1)
	}
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("sftp workspace not initialized")
	}
	var tab *sftpPaneTab
	for _, candidate := range w.allTabs() {
		if candidate != nil && !candidate.isLocal() && candidate.hostID == host.ID && candidate.session.host.linkOrigin != 0 {
			tab = candidate
			break
		}
	}
	if tab == nil {
		t.Fatal("sftp link did not open a remote tab")
	}
	if !tab.ownsConnection || tab.session.host.linkPassword != "ticket" {
		t.Fatalf("sftp tab ownsConnection=%v linkPassword=%q, want its own ticket connection", tab.ownsConnection, tab.session.host.linkPassword)
	}
	firstOrigin := tab.session.host.linkOrigin

	second, err := parseConnection("sftp://deploy:ticket2@prod.example.com:22")
	if err != nil {
		t.Fatal(err)
	}
	state.connectParsed(second)
	if len(world.conns) != dialsBefore+2 || len(world.shared) != 0 {
		t.Fatalf("second sftp link dialed %d connections and borrowed %d, want %d dialed and none borrowed",
			len(world.conns)-dialsBefore-1, len(world.shared), 1)
	}
	for _, candidate := range state.sftpWorkspace.allTabs() {
		if candidate.session.host.linkPassword == "ticket2" && candidate.session.host.linkOrigin == firstOrigin {
			t.Fatal("second sftp link reused the first link's credential origin")
		}
	}
}

func TestSFTPlinkReconnectDoesNotBorrowAfterPasswordUsed(t *testing.T) {
	world, options := newSharingWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	world.connectFirst(t, state)
	state.Wake()
	state.shareConnections = shareConnectionsOn

	parsed, err := parseConnection("sftp://deploy:ticket@prod.example.com:22")
	if err != nil {
		t.Fatal(err)
	}
	state.connectParsed(parsed)
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("sftp workspace not initialized")
	}
	var tab *sftpPaneTab
	for _, candidate := range w.allTabs() {
		if candidate != nil && !candidate.isLocal() && candidate.session.host.linkOrigin != 0 {
			tab = candidate
			break
		}
	}
	if tab == nil {
		t.Fatal("sftp link did not open a remote tab")
	}
	// Answering the password prompt consumes the one-time password; the
	// origin stays, so a reconnect still authenticates on its own.
	tab.session.host.linkPassword = ""
	dialsBefore := len(world.conns)
	tab.dialOwned(false)
	if len(world.shared) != 0 {
		t.Fatalf("reconnect borrowed %d connections, want its own", len(world.shared))
	}
	if len(world.conns) != dialsBefore+1 {
		t.Fatalf("reconnect dialed %d connections, want %d", len(world.conns)-dialsBefore, 1)
	}
}

func TestLinkOpenDoesNotReuseAcrossStartupReuse(t *testing.T) {
	t.Run("link does not reuse the saved host's session", func(t *testing.T) {
		world, options := newSharingWorld(t)
		state := newTestState(t, options)
		t.Cleanup(state.Close)
		state.startupReuse = true
		world.connectFirst(t, state)

		parsed, err := parseConnection("ssh://deploy:ticket@prod.example.com:22")
		if err != nil {
			t.Fatal(err)
		}
		dialsBefore := len(world.conns)
		state.connectParsed(parsed)
		if len(world.conns) != dialsBefore+1 {
			t.Fatalf("ssh link with password dialed %d connections, want %d", len(world.conns)-dialsBefore, 1)
		}
		found := false
		for i := range state.sessions {
			if state.sessions[i].host.linkOrigin != 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("ssh link opened no session with a link origin")
		}
	})
	t.Run("saved host does not reuse the link's session", func(t *testing.T) {
		world, options := newSharingWorld(t)
		state := newTestState(t, options)
		t.Cleanup(state.Close)
		state.startupReuse = true

		parsed, err := parseConnection("ssh://deploy:ticket@prod.example.com:22")
		if err != nil {
			t.Fatal(err)
		}
		state.connectParsed(parsed)
		if len(world.conns) != 1 {
			t.Fatalf("ssh link dialed %d connections, want 1", len(world.conns))
		}
		var linkID uint32
		for i := range state.sessions {
			if state.sessions[i].host.linkOrigin != 0 {
				linkID = state.sessions[i].ID
			}
		}
		if linkID == 0 {
			t.Fatal("ssh link opened no session with a link origin")
		}
		opened := state.openHostSession(state.hosts[0])
		if opened == nil || opened.ID == linkID {
			t.Fatal("saved host reused the link's session")
		}
		if len(world.conns) != 2 {
			t.Fatalf("saved host dialed %d connections, want 1 more", len(world.conns)-1)
		}
	})
}

func TestPinnedSFTPTabFirstOpenCloseAllAndMemoryPersistence(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	hostA := Host{ID: 101, CatalogID: "h-a", Label: "prod-a", Protocol: protocolSSH, Address: "10.0.0.1", Port: 22, User: "root", Group: "prod"}
	hostB := Host{ID: 102, CatalogID: "h-b", Label: "prod-b", Protocol: protocolSSH, Address: "10.0.0.2", Port: 22, User: "root", Group: "prod"}
	state.hosts = append(state.hosts, hostA, hostB)
	// The pinned tab is hidden by default until the setting asks for it.
	state.sftpPinnedTab = true
	state.chrome.geometry.valid = false

	// 1. Pinned SFTP tab appears next to Home in top bar and opens first-open default:
	// Left = Local (with sub-tab strip visible), Right = Empty.
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	if _, ok := canvas.HitBounds(hitPinnedSFTP); !ok {
		t.Fatal("pinned SFTP tab hit missing from top bar")
	}

	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP {
		t.Fatalf("activeSection = %d, want sectionSFTP", state.activeSection)
	}
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("sftpWorkspace not initialized")
	}
	if w.panes[0].mode != sftpPaneTabs || len(w.panes[0].tabs) != 1 || !w.panes[0].tabs[0].isLocal() {
		t.Fatalf("first open left pane = mode %d tabs %d, want 1 local tab", w.panes[0].mode, len(w.panes[0].tabs))
	}
	if w.panes[1].mode != sftpPaneEmpty || len(w.panes[1].tabs) != 0 {
		t.Fatalf("first open right pane = mode %d tabs %d, want empty", w.panes[1].mode, len(w.panes[1].tabs))
	}

	// Single-tab sub-tab strip must be rendered on Left pane (including '+' add button).
	var sftpCanvas gfx.Canvas
	state.Paint(&sftpCanvas, gfx.Size{Width: 1280, Height: 800})
	if _, ok := sftpCanvas.HitBounds(sftpPaneSubtabHits[0].At(0)); !ok {
		t.Fatal("sub-tab strip should be visible even with a single tab")
	}
	if _, ok := sftpCanvas.HitBounds(sftpPaneSubtabAdd[0]); !ok {
		t.Fatal("sub-tab '+' button missing on left pane")
	}
	if _, ok := sftpCanvas.HitBounds(sftpPaneSelectHostBtn[1]); !ok {
		t.Fatal("right empty pane should show Select host button")
	}

	// 2. Closing the only local tab leaves both panes empty immediately, while
	// re-entering an empty workspace (including after restart) automatically
	// opens Local in the left pane again so transfers start ready.
	w.requestClosePaneTab(0, w.panes[0].tabs[0].id)
	if w.panes[0].mode != sftpPaneEmpty || w.panes[1].mode != sftpPaneEmpty {
		t.Fatalf("after closing all tabs: left=%d right=%d, want both empty", w.panes[0].mode, w.panes[1].mode)
	}
	state.save()

	restartedEmpty := newTestState(t, options)
	restartedEmpty.hosts = append(restartedEmpty.hosts, hostA, hostB)
	if restartedEmpty.sftpWorkspace == nil || restartedEmpty.sftpWorkspace.panes[0].mode != sftpPaneEmpty || restartedEmpty.sftpWorkspace.panes[1].mode != sftpPaneEmpty {
		t.Fatal("restored empty workspace should stay empty until entered")
	}
	restartedEmpty.openPinnedSFTPTab()
	if restartedEmpty.sftpWorkspace.panes[0].mode != sftpPaneTabs || len(restartedEmpty.sftpWorkspace.panes[0].tabs) != 1 || !restartedEmpty.sftpWorkspace.panes[0].tabs[0].isLocal() {
		t.Fatalf("re-entering empty workspace did not open Local on left: mode=%d tabs=%d",
			restartedEmpty.sftpWorkspace.panes[0].mode, len(restartedEmpty.sftpWorkspace.panes[0].tabs))
	}
	if restartedEmpty.sftpWorkspace.panes[1].mode != sftpPaneEmpty || len(restartedEmpty.sftpWorkspace.panes[1].tabs) != 0 {
		t.Fatalf("re-entering empty workspace right pane = mode %d tabs %d, want empty",
			restartedEmpty.sftpWorkspace.panes[1].mode, len(restartedEmpty.sftpWorkspace.panes[1].tabs))
	}

	// 3. Multi-tab layout memory: Local dir + remote hosts persist and restore with
	// background remote tabs staying pendingConnect until activated.
	customDir := t.TempDir()
	w.openLocalTab(0, customDir, false)
	w.openRemoteTabFromHost(0, hostA, "/var/www", false)
	w.openRemoteTabFromHost(1, hostB, "/etc/nginx", false)
	// Make Local the active tab on Left so hostA is a background remote tab.
	w.selectPaneTab(0, w.panes[0].tabs[0].id)
	w.ui.split.Ratio = 0.42
	state.save()

	restarted := newTestState(t, options)
	restarted.hosts = append(restarted.hosts, hostA, hostB)
	restarted.restoreSFTPWorkspace(state.savedSFTPWorkspace())
	rw := restarted.sftpWorkspace
	if rw == nil {
		t.Fatal("restored workspace is nil")
	}
	if len(rw.panes[0].tabs) != 2 || len(rw.panes[1].tabs) != 1 {
		t.Fatalf("restored tab counts = left %d right %d, want 2 and 1", len(rw.panes[0].tabs), len(rw.panes[1].tabs))
	}
	if rw.panes[0].tabs[0].initialPath != customDir {
		t.Fatalf("restored local path = %q, want %q", rw.panes[0].tabs[0].initialPath, customDir)
	}
	if !rw.panes[0].tabs[1].pendingConnect {
		t.Fatal("background remote tab should remain pendingConnect after restore")
	}
	if !rw.panes[1].tabs[0].pendingConnect {
		t.Fatal("remote tab should stay pendingConnect until SFTP tab is opened")
	}
	if rw.ui.split.Ratio < 0.41 || rw.ui.split.Ratio > 0.43 {
		t.Fatalf("restored split ratio = %v, want ~0.42", rw.ui.split.Ratio)
	}
}

func TestSFTPWorkspaceTerminalEntryReuseAndNoDuplicateTopTabs(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)

	if state.activeSection != sectionSFTP {
		t.Fatalf("activeSection = %d, want sectionSFTP", state.activeSection)
	}
	if state.fileTabCount() != 0 {
		t.Fatalf("fileTabCount = %d, want 0 (no per-host SFTP tabs in top strip)", state.fileTabCount())
	}
	// Clicking File transfer again from the same terminal focuses the existing tab
	// rather than opening a duplicate sub-tab.
	state.setActiveSection(sectionTerminal)
	state.openSFTPWindow(source)
	if state.activeSection != sectionSFTP {
		t.Fatalf("activeSection = %d, want sectionSFTP", state.activeSection)
	}
	if len(w.panes[1].tabs) != 1 || w.activeTabOn(1) != remoteTab {
		t.Fatalf("reopening same terminal created duplicate tab: count=%d", len(w.panes[1].tabs))
	}
}

func TestSFTPWorkspaceDeleteRefreshesReturningFilesPanel(t *testing.T) {
	state, source, w, _, tab, _, _ := openSFTPWorkspaceFixture(t)
	panel := source.files
	panel.selectRow(sftpRowIndex(t, panel, "docs"), 0)
	tab.view.selectRow(sftpRowIndex(t, tab.view, "notes.txt"), 0)
	w.fileAction(1, hitSFTPDelete)
	w.click(hitSFTPDialogSubmit)
	waitSFTPWorkspace(t, state, func() bool { return !tab.view.deletingRemote() && !tab.view.hasEntry("notes.txt") })

	if !state.activateTopTab(0) {
		t.Fatal("could not return to the terminal")
	}
	waitSFTPWorkspace(t, state, func() bool { return len(panel.prefetching) == 0 })
	if panel.hasEntry("notes.txt") {
		t.Fatal("the terminal files panel still shows the file deleted in the transfer workspace")
	}
	if !panel.rows[sftpRowIndex(t, panel, "docs")].selected {
		t.Fatal("refreshing the files panel lost the selection")
	}
}

func TestSFTPPinnedTabReturnReadsPanelOnce(t *testing.T) {
	state, source, _, remote := openTestSFTP(t)
	panel := source.files
	state.sftpPinnedTab = true
	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP || panel.worker != nil {
		t.Fatal("the pinned transfer tab did not suspend the idle files panel")
	}
	before := remote.readCount(panel.path)
	if !state.activateTopTab(0) {
		t.Fatal("could not return to the terminal")
	}
	waitSFTPWorkspace(t, state, func() bool { return panel.worker != nil && len(panel.prefetching) == 0 })
	if reads := remote.readCount(panel.path) - before; reads != 1 {
		t.Fatalf("returning to the terminal listed %q %d times, want once", panel.path, reads)
	}
}

func TestSFTPConfirmCloseRefreshesFilesPanel(t *testing.T) {
	confirmClose := func(t *testing.T, state *State) {
		t.Helper()
		state.Click(hitPinnedSFTPClose)
		if state.modal != modalForm {
			t.Fatal("closing File transfer did not ask for confirmation")
		}
		state.Click(hitFormSubmit)
		if state.activeSection != sectionTerminal || state.modal != modalNone {
			t.Fatal("confirming close did not return to the terminal")
		}
	}

	t.Run("local", func(t *testing.T) {
		state, source, _, _ := openTestSFTP(t)
		dir := localFixture(t)
		panel := openLocalPane(t, state, source, dir)
		state.sftpPinnedTab = true
		state.Click(hitPinnedSFTP)
		if err := os.Remove(filepath.Join(dir, "report.txt")); err != nil {
			t.Fatal(err)
		}
		before := panel.localSeq
		confirmClose(t, state)
		if panel.localSeq != before+1 || panel.lfolder.hasEntry("report.txt") {
			t.Fatal("the local panel should refresh once after confirmation")
		}
	})

	for _, name := range []string{"live", "suspended"} {
		t.Run(name, func(t *testing.T) {
			state, source, _, remote := openTestSFTP(t)
			panel := source.files
			if name == "suspended" {
				state.sftpPinnedTab = true
				state.Click(hitPinnedSFTP)
			} else {
				state.openSFTPWindow(source)
				tab := state.sftpWorkspace.visibleTabOn(1)
				waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && tab.view.hasEntry("notes.txt") })
			}
			if (panel.worker == nil) != (name == "suspended") {
				t.Fatal("unexpected panel worker state before close")
			}
			if err := remote.Remove(path.Join(panel.path, "notes.txt")); err != nil {
				t.Fatal(err)
			}
			before := remote.readCount(panel.path)
			confirmClose(t, state)
			waitSFTPWorkspace(t, state, func() bool { return panel.worker != nil && len(panel.prefetching) == 0 })
			if reads := remote.readCount(panel.path) - before; reads != 1 || panel.hasEntry("notes.txt") {
				t.Fatalf("after confirmation: reads=%d, deleted file visible=%v", reads, panel.hasEntry("notes.txt"))
			}
		})
	}
}

func TestSFTPWorkspaceDismissUnsupportedPreview(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	const name = "movie.mp4"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	w.refresh(true)
	dualWait(t, state, w, view, func() bool { return sftpRowNameIndex(w.folder(true).rows, name) >= 0 })
	row := dualHit(t, view, dualRow(t, w, true, name))
	if err := view.DoubleClick(row.X+30, row.Y+row.Height/2); err != nil {
		t.Fatal(err)
	}
	dualWait(t, state, w, view, func() bool { return len(w.notices.items) == 1 })
	if !contains(view.Texts(), state.messages.FileWindow.Unsupported) {
		t.Fatalf("expected unsupported preview warning, got %+v", w.notices.items)
	}
	if err := view.ClickLabel("Close toast"); err != nil {
		t.Fatal(err)
	}
	if len(w.notices.items) != 0 || w.notices.queue.Len() != 0 {
		t.Fatal("clicking close left the preview warning in the SFTP tab")
	}
}

func TestSFTPWorkspaceNoticeExpiresWhileMainNoticeHasFocus(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openPinnedSFTPTabInMain()
	w := state.sftpWorkspace
	w.showWarningNotice("Preview", "Unsupported file")
	state.showActionInfo("Downloads", "Complete")
	var canvas gfx.Canvas
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, state.fileNotices.items[0].id, true)
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	later := time.Now().Add(time.Minute)
	if _, expired := state.fileNotices.queue.Expire(later); expired {
		t.Fatal("focused main window notice expired")
	}
	if _, expired := w.notices.queue.Expire(later); !expired {
		t.Fatal("focus on the main window notice paused the SFTP notice")
	}
}

func TestSFTPWorkspaceDetachedNoticeDismissal(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("could not open detached SFTP window")
		}
		w := state.sftpWorkspace
		state.showActionInfo("Downloads", "Complete")
		w.showWarningNotice("Preview", "Unsupported file")
		view, err := headless.Open(host.windows[0].config, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer view.Close()
		if _, ok := w.notices.queue.NextDeadline(); !ok {
			t.Fatal("detached notice has no expiry deadline")
		}
		if err := view.ClickLabel("Close toast"); err != nil {
			t.Fatal(err)
		}
		if len(w.notices.items) != 0 || len(state.fileNotices.items) != 1 {
			t.Fatal("closing the detached notice should leave only the main window notice")
		}
	})
}

func TestSFTPWorkspaceTransfersRouteToUnifiedTransferCenter(t *testing.T) {
	state, _, w, localTab, remoteTab, remote, localDir := openSFTPWorkspaceFixture(t)
	if err := os.WriteFile(filepath.Join(localDir, "upload.txt"), []byte("hello-ws"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, localDir)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && len(localTab.folder().rows) == 2
	})

	// Select upload.txt on Left (local) and trigger transfer to Right (remote).
	idx := rowIndexOnSide(t, w, 0, "upload.txt")
	localTab.folder().selectRow(idx, 0)
	w.markSideSelectionChanged(0)
	state.transfers.open = false

	rows := state.sftpMenuRows(&localTab.session, localTab.view)
	for i := range rows.count {
		if entry := rows.entry(i); entry.item.ID == hitSFTPMenuRefresh && entry.chord.Key == gfx.KeyF5 {
			t.Fatal("dual-pane menu advertises the transfer key as refresh")
		}
	}
	w.key(gfx.KeyEvent{Target: sftpWindowList[0], Key: gfx.KeyF5})
	if !state.transfers.open || !state.transfers.compact {
		t.Fatalf("expected upload to open compact Transfer Center card, got open=%t compact=%t",
			state.transfers.open, state.transfers.compact)
	}
	waitSFTPWorkspace(t, state, func() bool {
		return workspaceTransferCompleted(remoteTab.view, sftpclient.OperationUpload, "/home/test/upload.txt")
	})
	if got := string(remote.files["/home/test/upload.txt"]); got != "hello-ws" {
		t.Fatalf("uploaded content = %q, want hello-ws", got)
	}
}

func TestSFTPWorkspaceRemoteToRemoteAndSubtabDrop(t *testing.T) {
	state, sourceA, w, _, tabA, remoteA, _ := openSFTPWorkspaceFixture(t)

	// Open a second remote server B on the Left pane (multi-tab alongside Local).
	remoteB := &workbenchSFTPRemote{
		cwd:     "/srv/b",
		entries: map[string][]os.FileInfo{"/srv/b": {}},
		files:   map[string][]byte{},
	}
	fakeB := &fakeConn{sftp: remoteB}
	fakeB.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	hostB := Host{ID: 202, CatalogID: "h-b", Label: "server-b", Protocol: protocolSSH, Address: "10.0.0.22", Port: 22, User: "root"}
	state.hosts = append(state.hosts, hostB)
	state.options.Dial = func(sshconn.Config) Connection { return fakeB }

	tabB := w.openRemoteTabFromHost(0, hostB, "", false)
	waitSFTPWorkspace(t, state, func() bool {
		return tabB.view.worker != nil && !tabB.view.busy && tabB.folder().path == "/srv/b"
	})

	// Paint once so sub-tab header rects are laid out, then verify dragging from
	// Right (server A) directly onto Left's server-b sub-tab header works even
	// when Local is active on Left!
	w.selectPaneTab(0, w.panes[0].tabs[0].id) // activate Local on Left
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	if len(w.panes[0].subtabs) < 2 {
		t.Fatalf("left subtab rects = %d, want >= 2", len(w.panes[0].subtabs))
	}
	rectB := w.panes[0].subtabs[1].box.Rect()
	dstTab, dstSide, dstDir, ok := w.subtabDropTarget(rectB.X+rectB.Width/2, rectB.Y+rectB.Height/2, tabA.id)
	if !ok || dstTab != tabB || dstSide != 0 || dstDir != "/srv/b" {
		t.Fatalf("subtabDropTarget = tab %v side %d dir %q ok %t, want server-b /srv/b", dstTab, dstSide, dstDir, ok)
	}

	// Copy notes.txt from server A to server B via transferBetweenTabs (remote -> remote).
	_ = sourceA
	notesIdx := rowIndexOnSide(t, w, 1, "notes.txt")
	entry := tabA.folder().rows[notesIdx].entry
	state.transfers.open = false
	w.transferBetweenTabs(tabA, tabB, []sftpclient.Entry{entry}, tabA.folder().path, tabB.folder().path)

	if !state.transfers.open {
		t.Fatal("remote-to-remote copy should open unified Transfer Center")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return workspaceTransferCompleted(tabB.view, sftpclient.OperationRemoteCopy, "/srv/b")
	})
	if got := string(remoteB.files["/srv/b/notes.txt"]); got != string(remoteA.files["/home/test/notes.txt"]) {
		t.Fatalf("remote-to-remote copied content = %q, want %q", got, string(remoteA.files["/home/test/notes.txt"]))
	}
}

func TestSFTPWorkspaceMultiHostSamePathExternalEditIsolation(t *testing.T) {
	state, _, w, _, tabA, remoteA, _ := openSFTPWorkspaceFixture(t)
	remoteA.files["/etc/app.conf"] = []byte("server=A\n")
	remoteA.entries["/etc"] = []os.FileInfo{
		workbenchFileInfo{name: "app.conf", size: int64(len("server=A\n")), mode: 0o644},
	}

	// Create Server B with the EXACT SAME path /etc/app.conf on Left pane.
	remoteB := &workbenchSFTPRemote{
		cwd:   "/etc",
		files: map[string][]byte{"/etc/app.conf": []byte("server=B\n")},
		entries: map[string][]os.FileInfo{
			"/etc": {workbenchFileInfo{name: "app.conf", size: int64(len("server=B\n")), mode: 0o644}},
		},
	}
	fakeB := &fakeConn{sftp: remoteB}
	fakeB.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	hostB := Host{ID: 303, CatalogID: "h-c", Label: "server-b", Protocol: protocolSSH, Address: "10.0.0.33", Port: 22, User: "root"}
	state.hosts = append(state.hosts, hostB)
	state.options.Dial = func(sshconn.Config) Connection { return fakeB }

	tabB := w.openRemoteTabFromHost(0, hostB, "", false)
	w.navigateTab(tabA, "/etc")
	waitSFTPWorkspace(t, state, func() bool {
		return !tabA.view.busy && tabA.folder().path == "/etc" && tabB.view.worker != nil && !tabB.view.busy && tabB.folder().path == "/etc"
	})

	state.options.OpenPath = func(string) error { return nil }
	// Start external edit on Server A (/etc/app.conf).
	tabA.folder().selectRow(0, 0)
	state.startExternalEdit(&tabA.session, tabA.view)
	waitSFTPWorkspace(t, state, func() bool {
		return state.editForRemoteView(tabA.view, tabA.session.ID, "/etc/app.conf") != nil
	})

	// Start external edit on Server B (/etc/app.conf) — same remote path, different host!
	tabB.folder().selectRow(0, 0)
	state.startExternalEdit(&tabB.session, tabB.view)
	waitSFTPWorkspace(t, state, func() bool {
		return state.editForRemoteView(tabB.view, tabB.session.ID, "/etc/app.conf") != nil
	})
	editA := state.editForRemoteView(tabA.view, tabA.session.ID, "/etc/app.conf")
	editB := state.editForRemoteView(tabB.view, tabB.session.ID, "/etc/app.conf")
	if editA.id == editB.id {
		t.Fatal("same remote path on two different servers collided into one externalEdit")
	}

	// Switch Left pane back to Local tab — background editB must NOT be dropped!
	w.selectPaneTab(0, w.panes[0].tabs[0].id)
	if state.editByID(editB.id) == nil {
		t.Fatal("switching sub-tab dropped background external edit")
	}

	// The editor writes its local copy before the upload. Otherwise a recheck
	// after the save can send the original file back.
	save := func(edit *externalEdit, data []byte) {
		t.Helper()
		if err := os.WriteFile(edit.local, data, 0o600); err != nil {
			t.Fatal(err)
		}
		state.sendExternalEdit(edit, data)
	}
	// Save modified content for editB — must write ONLY to remoteB, never remoteA!
	save(editB, []byte("server=B-updated\n"))
	waitSFTPWorkspace(t, state, func() bool {
		remoteB.mu.Lock()
		ok := !editB.saving && bytes.Equal(remoteB.files["/etc/app.conf"], []byte("server=B-updated\n"))
		remoteB.mu.Unlock()
		return ok
	})
	remoteA.mu.Lock()
	gotA := string(remoteA.files["/etc/app.conf"])
	remoteA.mu.Unlock()
	if gotA != "server=A\n" {
		t.Fatalf("Server A file was overwritten by Server B edit: got %q", gotA)
	}

	// Closing tabB while editB is active must ask for confirmation, not silently drop it.
	w.requestClosePaneTab(0, tabB.id)
	if !w.closeConfirm || w.closingTab != tabB {
		t.Fatal("closing a sub-tab with active external edit must request confirmation")
	}
	// Cancel confirmation, then save editA — must write ONLY to remoteA.
	w.click(hitSFTPWindowCloseCancel)
	save(editA, []byte("server=A-updated\n"))
	waitSFTPWorkspace(t, state, func() bool {
		remoteA.mu.Lock()
		ok := !editA.saving && bytes.Equal(remoteA.files["/etc/app.conf"], []byte("server=A-updated\n"))
		remoteA.mu.Unlock()
		return ok
	})
	remoteB.mu.Lock()
	gotB := string(remoteB.files["/etc/app.conf"])
	remoteB.mu.Unlock()
	if gotB != "server=B-updated\n" {
		t.Fatalf("Server B file changed unexpectedly: got %q", gotB)
	}
}

func TestSFTPWorkspaceSettingsHideRemovedOpenModeAndWindowOrder(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	// Legacy config values should load without error and not be written back.
	state.restoreSFTPSettings(savedState{SFTPWindowOrder: "remote-left", SFTPOpenMode: "window"})
	state.save()
	saved, _, err := loadState(state.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.SFTPOpenMode != "" || saved.SFTPWindowOrder != "" {
		t.Fatalf("legacy fields should not be written: open_mode=%q window_order=%q", saved.SFTPOpenMode, saved.SFTPWindowOrder)
	}
	// Host picker filtering matches name, address, group, and connected status.
	host1 := Host{ID: 1, Label: "aliyun-prod", Protocol: protocolSSH, Address: "123.56.130.12", Port: 22, User: "root", Group: "prod"}
	host2 := Host{ID: 2, Label: "staging-box", Protocol: protocolSSH, Address: "192.168.1.64", Port: 22, User: "user", Group: "staging"}
	if !state.sftpHostFilterMatch(host1, "aliyun", sftpPickerGroupAll) {
		t.Fatal("expected query match on label")
	}
	if state.sftpHostFilterMatch(host2, "aliyun", sftpPickerGroupAll) {
		t.Fatal("unexpected query match")
	}
	if !state.sftpHostFilterMatch(host2, "", "staging") || state.sftpHostFilterMatch(host1, "", "staging") {
		t.Fatal("group filter did not filter accurately")
	}
	if state.sftpHostFilterMatch(host1, "", sftpPickerGroupConn) {
		t.Fatal("unconnected host matched Connected group filter")
	}
	if display, detail := state.sftpPickerHostAddress(host1); display != "SSH root@123.56.130.12:22" || detail != display {
		t.Fatalf("host picker address = %q / %q, want protocol-prefixed address", display, detail)
	}
	state.hostPrivacy.enabled = true
	if display, detail := state.sftpPickerHostAddress(host1); display != "••••••" || detail != "" {
		t.Fatalf("private host picker address = %q / %q", display, detail)
	}
	state.hostPrivacy.enabled = false
	_ = strings.TrimSpace("")
}

func TestSFTPWorkspaceLocalToLocalCopy(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	w := state.ensureSFTPWorkspace()
	state.sftpWorkspaceInitialized = true
	dirA := t.TempDir()
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "copy-me.txt"), []byte("local-copy-ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	tabL := w.openLocalTab(0, dirA, false)
	tabR := w.openLocalTab(1, dirB, false)
	waitSFTPWorkspace(t, state, func() bool {
		return tabL.pendingLocal == "" && len(tabL.folder().rows) == 1 && tabR.pendingLocal == ""
	})
	tabL.folder().selectRow(0, 0)
	w.markSideSelectionChanged(0)
	w.queueSelectionFromSide(0)
	waitSFTPWorkspace(t, state, func() bool {
		_, err := os.Stat(filepath.Join(dirB, "copy-me.txt"))
		return err == nil && !tabR.view.localBusy
	})
	data, err := os.ReadFile(filepath.Join(dirB, "copy-me.txt"))
	if err != nil || string(data) != "local-copy-ok" {
		t.Fatalf("local-to-local copy = %q, err=%v", string(data), err)
	}
	_ = path.Clean("/")
}

func TestSFTPWorkspaceVisualReviewScreenshots(t *testing.T) {
	outDir := os.Getenv("MOTTY_SFTP_WORKSPACE_SCREENSHOT_DIR")
	if outDir == "" {
		t.Skip("set MOTTY_SFTP_WORKSPACE_SCREENSHOT_DIR to capture visual review screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	state, source, _, remote := openTestSFTP(t)
	state.setLanguage(i18n.Chinese)
	state.setAppearance(appearanceDark)
	source.Title = "阿里云"
	source.host.Label = "阿里云"
	source.host.Address = "123.56.130.12"
	source.host.Group = "生产环境"
	source.host.Color = "#b58900"
	source.host.System = sshconn.SystemUbuntu
	source.host.Tags = "核心, 华北2"
	source.host.Notes = "主站 Nginx 与 API 网关节点"
	source.host.notesTip = source.host.Notes
	source.Address = "root@123.56.130.12:22"
	for i := range state.hosts {
		if state.hosts[i].ID == source.host.ID {
			state.hosts[i] = source.host
		}
	}

	extraHosts := []Host{
		{ID: 202, CatalogID: "prod-b", Label: "生产节点-B", Protocol: protocolSSH, Address: "10.10.0.21", Port: 22, User: "deploy", Group: "生产环境", Color: "#268bd2", System: sshconn.SystemDebian, Tags: "部署, 容器", Notes: "业务发布与镜像同步节点", notesTip: "业务发布与镜像同步节点"},
		{ID: 203, CatalogID: "test-c", Label: "测试环境", Protocol: protocolSSH, Address: "192.168.1.64", Port: 22, User: "ubuntu", Group: "测试环境", Color: "#2aa198", System: sshconn.SystemAlpine},
		{ID: 204, CatalogID: "hk-gw", Label: "香港网关-01", Protocol: protocolSSH, Address: "47.242.18.90", Port: 22, User: "root", Group: "网关", Color: "#d33682", System: sshconn.SystemCentOS},
		{ID: 205, CatalogID: "db-01", Label: "主数据库-PG", Protocol: protocolSSH, Address: "10.10.1.15", Port: 22, User: "postgres", Group: "数据库", Color: "#df302a", System: sshconn.SystemUbuntu},
		{ID: 206, CatalogID: "db-02", Label: "备库节点-02", Protocol: protocolSSH, Address: "10.10.1.16", Port: 22, User: "postgres", Group: "数据库", Color: "#859900", System: sshconn.SystemUbuntu},
		{ID: 207, CatalogID: "redis-1", Label: "Redis缓存集群", Protocol: protocolSSH, Address: "10.10.2.8", Port: 22, User: "ops", Group: "中间件", System: sshconn.SystemDebian},
		{ID: 208, CatalogID: "k8s-m1", Label: "K8s-Master-1", Protocol: protocolSSH, Address: "10.10.3.10", Port: 22, User: "root", Group: "集群", Color: "#268bd2", System: sshconn.SystemUbuntu},
		{ID: 209, CatalogID: "k8s-w1", Label: "K8s-Worker-1", Protocol: protocolSSH, Address: "10.10.3.11", Port: 22, User: "root", Group: "集群", System: sshconn.SystemUbuntu},
		{ID: 210, CatalogID: "k8s-w2", Label: "K8s-Worker-2", Protocol: protocolSSH, Address: "10.10.3.12", Port: 22, User: "root", Group: "集群", System: sshconn.SystemAlpine},
		{ID: 211, CatalogID: "ci-box", Label: "CI构建机", Protocol: protocolSSH, Address: "192.168.10.50", Port: 22, User: "runner", Group: "测试环境", System: sshconn.SystemLinux},
		{ID: 212, CatalogID: "log-es", Label: "日志检索-ES", Protocol: protocolSSH, Address: "10.10.4.20", Port: 22, User: "elastic", Group: "中间件", Color: "#b58900", System: sshconn.SystemCentOS},
	}
	hostB := extraHosts[0]
	state.hosts = append(state.hosts, extraHosts...)

	remoteB := &workbenchSFTPRemote{
		cwd: "/srv/deploy",
		entries: map[string][]os.FileInfo{
			"/srv/deploy": {
				workbenchFileInfo{name: "releases", mode: os.ModeDir | 0o755},
				workbenchFileInfo{name: "shared", mode: os.ModeDir | 0o755},
				workbenchFileInfo{name: "api-server", mode: 0o755, size: 18420992},
				workbenchFileInfo{name: "prod.yaml", mode: 0o640, size: 2890},
			},
		},
		files: map[string][]byte{},
	}
	fakeB := &fakeConn{sftp: remoteB}
	fakeB.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.options.Dial = func(sshconn.Config) Connection { return fakeB }
	state.selectedHostID = hostB.ID
	state.Click(hitConnect)
	state.Wake()

	localDir := t.TempDir()
	for _, folder := range []string{"configs", "deployments", "backups", "scripts"} {
		_ = os.Mkdir(filepath.Join(localDir, folder), 0o755)
	}
	for _, file := range []struct {
		name string
		body string
	}{
		{"docker-compose.yml", strings.Repeat("services:\n  api:\n    image: nginx:alpine\n", 40)},
		{"release-v2.4.tar.gz", strings.Repeat("archive-bytes", 2200)},
		{"nginx.conf", strings.Repeat("server { listen 80; }\n", 80)},
		{"README.md", "# Motty SFTP Workspace\n"},
		{"deploy.sh", "#!/bin/sh\necho deploy\n"},
		{"app.env", "ENV=production\nPORT=8080\n"},
	} {
		_ = os.WriteFile(filepath.Join(localDir, file.name), []byte(file.body), 0o644)
	}

	remote.mu.Lock()
	remote.entries["/root"] = []os.FileInfo{
		workbenchFileInfo{name: ".ssh", mode: os.ModeDir | 0o700},
		workbenchFileInfo{name: "apps", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "logs", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: ".bashrc", mode: 0o644, size: 3526},
		workbenchFileInfo{name: "nginx-1.27-alpine.tar", mode: 0o644, size: 49680384},
		workbenchFileInfo{name: "server.yaml", mode: 0o644, size: 4120},
		workbenchFileInfo{name: "start.sh", mode: 0o755, size: 842},
	}
	remote.mu.Unlock()

	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty SFTP Visual Review", Width: 1280, Height: 800, Tree: Tree(),
		Invalidator: &invalidator,
		Paint:       state.Paint, OnWake: state.Wake, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll,
		OnFileDrop: state.FileDrop, TextInput: state.SFTPTabInput,
	}), nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	state.options.Invalidate = invalidator.Invalidate

	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	dualWait(t, state, w, view, func() bool {
		return !w.testRemoteView().busy && w.testLocalTab().pendingLocal == ""
	})
	w.navigate(true, localDir)
	w.navigate(false, "/root")
	dualWait(t, state, w, view, func() bool {
		return !w.testLocalView().localBusy && w.testLocalTab().pendingLocal == "" &&
			!w.testRemoteView().busy && w.testRemoteView().path == "/root" &&
			len(w.testLocalTab().folder().rows) >= 10 && len(w.testRemoteTab().folder().rows) >= 7
	})

	for i, row := range w.testLocalTab().folder().rows {
		if row.entry.Name == "docker-compose.yml" {
			w.testLocalTab().folder().selectRow(i, 0)
			w.markSideSelectionChanged(0)
			break
		}
	}

	snap := func(name string) {
		t.Helper()
		w.invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(outDir, name)); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Dark theme, horizontal Chrome-style active SFTP tab + Local/Remote dual pane
	snap("01_dark_horizontal_active.png")
	activeSFTPY := float32(-1)
	for _, txt := range view.Snapshot().Texts {
		if txt.Value == state.messages.SFTPWindow.TabTitle {
			activeSFTPY = txt.Bounds.Y
			break
		}
	}

	// 2. Light theme, horizontal Chrome-style active SFTP tab + Local/Remote dual pane
	state.setAppearance(appearanceLight)
	snap("02_light_horizontal_active.png")

	// 3. Dark theme, horizontal tabs with SFTP inactive (on Hosts page)
	state.setAppearance(appearanceDark)
	state.setActiveSection(sectionHosts)
	snap("03_dark_horizontal_inactive.png")
	inactiveSFTPY := float32(-1)
	for _, txt := range view.Snapshot().Texts {
		if txt.Value == state.messages.SFTPWindow.TabTitle {
			inactiveSFTPY = txt.Bounds.Y
			break
		}
	}
	if activeSFTPY < 0 || inactiveSFTPY < 0 || activeSFTPY-inactiveSFTPY > 1 || inactiveSFTPY-activeSFTPY > 1 {
		t.Fatalf("SFTP tab text shifted vertically between active (%.2f) and inactive (%.2f)", activeSFTPY, inactiveSFTPY)
	}

	// 4. Dark theme, vertical tab mode (unified Chrome-style SFTP tab)
	state.setTabOrientation(tabsVertical)
	state.setActiveSection(sectionSFTP)
	snap("04_dark_vertical_tabs.png")

	// Prepare root entries for directory tree expansion scenarios (5 & 10).
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{
		workbenchFileInfo{name: "bin", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "etc", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "root", mode: os.ModeDir | 0o700},
		workbenchFileInfo{name: "srv", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "usr", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "var", mode: os.ModeDir | 0o755},
	}
	remote.mu.Unlock()

	// 5. Light theme, vertical tab mode + expanded Directory Tree
	state.setAppearance(appearanceLight)
	w.toggleDirectoryTree(1)
	dualWait(t, state, w, view, func() bool {
		return len(w.testRemoteTab().directoryTree.visible) >= 6
	})
	snap("05_light_vertical_tabs_with_tree.png")

	// 10. Dark theme, horizontal tabs + expanded Directory Tree + draggable splitter check
	state.setAppearance(appearanceDark)
	state.setTabOrientation(tabsHorizontal)
	snap("10_dark_directory_tree_split.png")
	treeBounds := w.testRemoteTab().directoryTree.bounds
	if treeBounds.Width <= 0 || treeBounds.Width > 220 {
		t.Fatalf("directory tree grew unexpectedly wide: width=%.1f", treeBounds.Width)
	}
	nameColHit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[1].At(int(sftpColumnName)))
	if !ok || nameColHit.Bounds.X < treeBounds.X+treeBounds.Width-2 {
		t.Fatalf("Name column header misaligned over directory tree: header=%+v tree=%+v", nameColHit.Bounds, treeBounds)
	}
	splitHit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowTreeSplit[1])
	if !ok {
		t.Fatal("missing draggable directory tree splitter hit")
	}
	beforeTreeW := treeBounds.Width
	sx, sy := splitHit.Bounds.X+splitHit.Bounds.Width/2, splitHit.Bounds.Y+splitHit.Bounds.Height/2
	if err := view.Driver().Press(sx, sy, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(sx+60, sy); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(sx+60, sy, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	afterTreeW := w.testRemoteTab().directoryTree.bounds.Width
	if afterTreeW < beforeTreeW+40 {
		t.Fatalf("dragging directory tree splitter did not widen tree: %.1f -> %.1f", beforeTreeW, afterTreeW)
	}
	w.toggleDirectoryTree(1)

	// 6. Dark theme, horizontal tabs, multi-tab Server-to-Server (Remote <-> Remote)
	tabLRemote := w.openRemoteTabFromHost(0, source.host, "/root", false)
	tabRRemoteB := w.openRemoteTabFromHost(1, hostB, "/srv/deploy", false)
	dualWait(t, state, w, view, func() bool {
		return tabLRemote.ready() && !tabLRemote.view.busy && len(tabLRemote.folder().rows) >= 5 &&
			tabRRemoteB.ready() && !tabRRemoteB.view.busy && len(tabRRemoteB.folder().rows) >= 4
	})
	tabRRemoteB.view.sudo = true
	snap("06_dark_multi_tab_remote_to_remote.png")

	// 7. Dark theme, Hovering a remote sub-tab reveals its rich session-style tooltip
	if len(w.panes[0].subtabs) >= 2 && w.panes[0].subtabs[1].box.Valid() {
		subRect := w.panes[0].subtabs[1].box.Rect()
		if err := view.Driver().Move(subRect.X+subRect.Width/2, subRect.Y+subRect.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Driver().Advance(time.Second); err != nil {
			t.Fatal(err)
		}
		snap("07_dark_subtab_hover_tooltip.png")
		_ = view.Driver().Move(1, 1)
	}

	// 8. Dark theme, Many sub-tabs overflow on both sides: hover right dropdown
	// arrow to show the compact vertical sub-tab popover list.
	for _, h := range extraHosts[1:7] {
		tL := w.newRemotePaneTab(0, Session{ID: h.ID, HostID: h.ID, Title: h.Label, Address: state.sessionAddress(h), host: h, phase: sshconn.PhaseConnected}, false, 0, "/var/log")
		tL.pendingConnect = true
		w.panes[0].tabs = append(w.panes[0].tabs, tL)
	}
	for _, h := range extraHosts[5:10] {
		tR := w.newRemotePaneTab(1, Session{ID: h.ID, HostID: h.ID, Title: h.Label, Address: state.sessionAddress(h), host: h, phase: sshconn.PhaseConnected}, false, 0, "/etc/nginx")
		tR.pendingConnect = true
		w.panes[1].tabs = append(w.panes[1].tabs, tR)
	}
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if trigger, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpPaneSubtabOverflow[1]); ok {
		if err := view.Driver().Move(trigger.Bounds.X+trigger.Bounds.Width/2, trigger.Bounds.Y+trigger.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	snap("08_dark_many_subtabs_overflow.png")
	lastIdx := len(w.panes[1].tabs) - 1
	wantFrontID := w.panes[1].tabs[lastIdx].id
	w.click(sftpPaneSubtabMenuHits[1].At(lastIdx))
	if w.panes[1].tabs[0].id != wantFrontID || w.panes[1].activeTabID != wantFrontID || w.panes[1].subtabScroll != 0 {
		t.Fatalf("clicking overflow popover item did not promote to front: front=%d active=%d scroll=%v want=%d",
			w.panes[1].tabs[0].id, w.panes[1].activeTabID, w.panes[1].subtabScroll, wantFrontID)
	}
	_ = view.Driver().Move(1, 1)
	w.closeSubtabMenus()

	// 9. Dark theme, Empty left pane + Compact 2-column mini-card Host Picker right pane
	for len(w.panes[0].tabs) > 0 {
		w.requestClosePaneTab(0, w.panes[0].tabs[0].id)
	}
	w.openPaneHostPicker(1)
	snap("09_dark_empty_and_picker.png")
	_ = time.Second
}

func TestSFTPWorkspaceSameServerSelfCopyAndOutOfOrderTreeAndSearchCleanup(t *testing.T) {
	// 1. Same-server same-directory remote-to-remote copy is cleanly rejected.
	state, source, w, _, rightTab, _, _ := openSFTPWorkspaceFixture(t)
	leftSame := w.openRemoteTabFromHost(0, source.host, rightTab.folder().path, false)
	waitSFTPWorkspace(t, state, func() bool {
		return leftSame.ready() && !leftSame.view.busy && leftSame.folder().path == rightTab.folder().path
	})
	idx := rowIndexOnSide(t, w, 0, "notes.txt")
	beforeTransfers := len(state.transfers.entries)
	w.transferBetweenTabs(leftSame, rightTab, []sftpclient.Entry{leftSame.folder().rows[idx].entry}, leftSame.folder().path, rightTab.folder().path)
	if len(state.transfers.entries) != beforeTransfers {
		t.Fatalf("same-server same-dir copy should be rejected, queued %d transfers", len(state.transfers.entries)-beforeTransfers)
	}

	// 2. Out-of-order remote directory tree result does not overwrite newer requestID.
	tree := &rightTab.directoryTree
	tree.enabled = true
	node := &sftpTreeNode{path: "/home/test", requestID: sftpDirectoryTreeRequestBit | 2, loading: true}
	tree.nodes = map[string]*sftpTreeNode{directoryTreePathKey(false, "/home/test"): node}
	tree.requests = map[uint64]string{
		sftpDirectoryTreeRequestBit | 1: "/home/test",
		sftpDirectoryTreeRequestBit | 2: "/home/test",
	}
	stale := sftpclient.Result{
		Operation: sftpclient.OperationList,
		ListID:    sftpDirectoryTreeRequestBit | 1,
		Path:      "/home/test",
		Entries:   []sftpclient.Entry{{Name: "stale-dir", Mode: os.ModeDir | 0o755}},
	}
	if !w.acceptDirectoryTreeResultForView(rightTab.view, stale) {
		t.Fatal("stale tree result was not consumed")
	}
	if len(node.children) != 0 || !node.loading {
		t.Fatalf("stale out-of-order tree result mutated node: children=%d loading=%v", len(node.children), node.loading)
	}

	// 3. Settings search index no longer surfaces removed OpenMode or WindowOrder rows.
	state.eachSettingsEntry(func(item settingsEntry) {
		switch item.label {
		case "Pane order", "Open file transfers in", "文件传输位置", "文件传输打开方式":
			t.Fatalf("removed setting still present in settings search: %q", item.label)
		}
	})
}

func TestSFTPWorkspaceSubtabDragReorderAndCrossPaneMove(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	// Add a second local tab on Left pane so Left has [tab0, tab1].
	tab0 := w.panes[0].tabs[0]
	tab1 := w.openLocalTab(0, t.TempDir(), false)
	w.selectPaneTab(0, tab0.id)
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(w.panes[0].subtabs) < 2 {
		t.Fatalf("expected >= 2 subtabs on left pane, got %d", len(w.panes[0].subtabs))
	}
	r0 := w.panes[0].subtabs[0].box.Rect()
	r1 := w.panes[0].subtabs[1].box.Rect()

	// 1. Same-pane drag: drag tab0 past tab1's right side -> order becomes [tab1, tab0].
	if err := view.Driver().Press(r0.X+r0.Width/2, r0.Y+r0.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(r1.X+r1.Width-4, r1.Y+r1.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(r1.X+r1.Width-4, r1.Y+r1.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if w.panes[0].tabs[0].id != tab1.id || w.panes[0].tabs[1].id != tab0.id {
		t.Fatalf("same-pane subtab drag did not reorder: got [%d, %d], want [%d, %d]",
			w.panes[0].tabs[0].id, w.panes[0].tabs[1].id, tab1.id, tab0.id)
	}

	// 2. Cross-pane drag: drag tab0 (now at index 1 on Left) onto Right sub-tab strip.
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	rDrag := w.panes[0].subtabs[1].box.Rect()
	rDstStrip := w.panes[1].subtabStrip.Rect()
	if err := view.Driver().Press(rDrag.X+rDrag.Width/2, rDrag.Y+rDrag.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(rDstStrip.X+rDstStrip.Width/2, rDstStrip.Y+rDstStrip.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(rDstStrip.X+rDstStrip.Width/2, rDstStrip.Y+rDstStrip.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(w.panes[0].tabs) != 1 || len(w.panes[1].tabs) != 2 || w.panes[1].activeTabID != tab0.id {
		t.Fatalf("cross-pane subtab drag failed: left=%d right=%d rightActive=%d want=%d",
			len(w.panes[0].tabs), len(w.panes[1].tabs), w.panes[1].activeTabID, tab0.id)
	}

	// 3. Cross-pane drag onto an EMPTY right pane (0 tabs on right).
	for len(w.panes[1].tabs) > 0 {
		w.requestClosePaneTab(1, w.panes[1].tabs[0].id)
	}
	w.invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if w.panes[1].mode != sftpPaneEmpty {
		t.Fatalf("expected right pane empty, got mode=%v", w.panes[1].mode)
	}
	rLeftOnly := w.panes[0].subtabs[0].box.Rect()
	emptyRight := w.paneScreenRect(1)
	if err := view.Driver().Press(rLeftOnly.X+rLeftOnly.Width/2, rLeftOnly.Y+rLeftOnly.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Move(emptyRight.X+emptyRight.Width/2, emptyRight.Y+16); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !w.subtabDrag.active || w.subtabDrag.crossSide != 1 {
		t.Fatalf("dragging over empty right pane did not arm cross-pane target: active=%v crossSide=%d", w.subtabDrag.active, w.subtabDrag.crossSide)
	}
	if outDir := os.Getenv("MOTTY_SFTP_WORKSPACE_SCREENSHOT_DIR"); outDir != "" {
		_ = view.Screenshot(filepath.Join(outDir, "11_dark_cross_pane_drag_empty.png"))
	}
	if err := view.Driver().Release(emptyRight.X+emptyRight.Width/2, emptyRight.Y+16, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(w.panes[0].tabs) != 0 || w.panes[0].mode != sftpPaneEmpty || len(w.panes[1].tabs) != 1 || w.panes[1].mode != sftpPaneTabs || w.panes[1].activeTabID != tab1.id {
		t.Fatalf("dropping onto empty right pane failed: left=(%d,%v) right=(%d,%v,active=%d)",
			len(w.panes[0].tabs), w.panes[0].mode, len(w.panes[1].tabs), w.panes[1].mode, w.panes[1].activeTabID)
	}
}

// TestSFTPWorkspaceAuditRegressions covers every blocking/important finding
// from the PR #3131 audit: Ctrl+Tab cycling in horizontal & vertical modes
// while keeping Ctrl+1..9 scoped to session tabs (B2/1A), device-local-only
// persistence of sftp_workspace (B3), retired tab SSH connection release after
// a document fails/closes (I1), #3123 startup folder support on borrowed tabs
// (I2), local-to-local copy context cancellation (I3/2A), privacy masking on
// pendingConnect/connecting screens (I4), and windowBarGeometry cache key
// invalidation when pinnedSFTPCount changes (Nit 4).
func TestSFTPWorkspaceAuditRegressions(t *testing.T) {
	// B2 (1A): Ctrl+Tab reaches pinned SFTP in both horizontal and vertical modes,
	// while topTabCount / activateTopTab (Ctrl+1..9) remain scoped to session tabs.
	t.Run("CtrlTabCyclesPinnedSFTPInBothOrientations", func(t *testing.T) {
		state, _, _, _ := openTestSFTP(t)
		// The pinned tab is hidden by default; show it for this Ctrl+Tab test.
		state.sftpPinnedTab = true
		state.chrome.geometry.valid = false
		// Horizontal mode: 1 workspace + pinned SFTP = 2 stops.
		state.setTabOrientation(tabsHorizontal)
		state.setActiveSection(sectionTerminal)
		if !state.cycleWindowTabs(1) || state.activeSection != sectionSFTP {
			t.Fatalf("horizontal Ctrl+Tab did not reach pinned SFTP: section=%v", state.activeSection)
		}
		if !state.cycleWindowTabs(1) || state.activeSection != sectionTerminal {
			t.Fatalf("horizontal Ctrl+Tab did not wrap back to terminal: section=%v", state.activeSection)
		}
		// Ctrl+1 activates the 1st session tab, never pinned SFTP.
		state.setActiveSection(sectionSFTP)
		if !state.activateTopTab(0) || state.activeSection != sectionTerminal {
			t.Fatalf("Ctrl+1 did not jump to 1st session tab: section=%v", state.activeSection)
		}

		// Vertical grouped mode: Ctrl+Tab reaches pinned SFTP and wraps cleanly.
		state.setTabOrientation(tabsVertical)
		state.setVerticalTabsGrouping(true)
		state.setActiveSection(sectionTerminal)
		if !state.cycleWindowTabs(1) || state.activeSection != sectionSFTP {
			t.Fatalf("vertical grouped Ctrl+Tab did not reach pinned SFTP: section=%v", state.activeSection)
		}
		if !state.cycleWindowTabs(-1) || state.activeSection != sectionTerminal {
			t.Fatalf("vertical grouped Ctrl+Shift+Tab did not return to terminal: section=%v", state.activeSection)
		}
		// From Hosts page (current < 0): Ctrl+Tab lands on pinned SFTP and
		// Ctrl+Shift+Tab lands on the last tab in both orientations.
		for _, orient := range []tabOrientation{tabsHorizontal, tabsVertical} {
			state.setTabOrientation(orient)
			state.setActiveSection(sectionHosts)
			if !state.cycleWindowTabs(1) || state.activeSection != sectionSFTP {
				t.Fatalf("orient=%v Hosts Ctrl+Tab expected pinned SFTP, got %v", orient, state.activeSection)
			}
			state.setActiveSection(sectionHosts)
			if !state.cycleWindowTabs(-1) || state.activeSection != sectionTerminal {
				t.Fatalf("orient=%v Hosts Ctrl+Shift+Tab expected last tab (terminal), got %v", orient, state.activeSection)
			}
		}
	})

	// B3: sftp_workspace writes ONLY to device-local state, never to synced
	// entries, and restoreShared never overwrites live workspace tabs.
	t.Run("SFTPWorkspaceIsDeviceLocalOnly", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		entries, localBytes, _, err := splitState(state.snapshot(), &configBase{}, configDefaults{})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(localBytes), `"sftp_workspace"`) {
			t.Fatal("sftp_workspace missing from device-local state")
		}
		for _, entry := range entries {
			if entry.ID == "sftp_workspace" || strings.Contains(string(entry.Payload), `"sftp_workspace"`) {
				t.Fatalf("sftp_workspace leaked into synced record %s/%s", entry.Kind, entry.ID)
			}
		}
		beforeCount := w.totalTabCount()
		shared := state.snapshot()
		shared.SFTPWorkspace = nil
		state.restoreShared(shared)
		if state.sftpWorkspace.totalTabCount() != beforeCount {
			t.Fatalf("restoreShared mutated live SFTP workspace: %d -> %d", beforeCount, state.sftpWorkspace.totalTabCount())
		}
	})

	// I1: Closing a remote tab while a fileDocument references it retires the tab;
	// when the document is later deleted (e.g. read failure) and
	// releaseClosedSFTPConnections runs, the SSH connection is canceled & released.
	t.Run("RetiredTabReleasesConnectionAfterDocumentCleared", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		remoteOwned := &workbenchSFTPRemote{
			cwd:     "/srv/owned",
			entries: map[string][]os.FileInfo{"/srv/owned": {}},
			files:   map[string][]byte{},
		}
		ownedConn := &fakeConn{sftp: remoteOwned}
		ownedConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
		host := Host{ID: 901, CatalogID: "owned-h", Label: "owned", Protocol: protocolSSH, Address: "10.0.0.9", Port: 22, User: "root"}
		state.hosts = append(state.hosts, host)
		state.options.Dial = func(sshconn.Config) Connection { return ownedConn }

		tab := w.openRemoteTabFromHost(0, host, "", false)
		waitSFTPWorkspace(t, state, func() bool { return tab.ready() && !tab.view.busy })
		doc := &fileDocument{owner: state, originTab: tab, view: tab.view, cacheKey: "owned:/srv/owned/a.txt"}
		if state.fileWindows.documents == nil {
			state.fileWindows.documents = map[string]*fileDocument{}
		}
		state.fileWindows.documents[doc.cacheKey] = doc

		// Close the tab while the document is still open: tab moves to w.retired
		// and keeps ownsConnection until the document goes away.
		w.removePaneTab(tab, false)
		if !tab.ownsConnection || len(w.retired) != 1 {
			t.Fatalf("expected retired tab holding connection: owns=%v retired=%d", tab.ownsConnection, len(w.retired))
		}
		// Simulate read failure deleting the document directly without dispose.
		delete(state.fileWindows.documents, doc.cacheKey)
		state.releaseClosedSFTPConnections()
		if tab.ownsConnection || len(w.retired) != 0 {
			t.Fatalf("retired tab leaked connection after document removal: owns=%v retired=%d", tab.ownsConnection, len(w.retired))
		}
		ownedConn.mu.Lock()
		canceled := ownedConn.canceled
		ownedConn.mu.Unlock()
		if canceled == 0 {
			t.Fatalf("owned SSH connection was not canceled: canceled=%d", canceled)
		}
	})

	// I2 (#3123): Borrowed terminal remote tab honors hostStartupFolders.
	t.Run("BorrowedTabHonorsConfiguredStartupFolders", func(t *testing.T) {
		state, source, _, remote := openTestSFTP(t)
		remote.mu.Lock()
		remote.entries["/srv/start"] = []os.FileInfo{
			workbenchFileInfo{name: "boot.conf", mode: 0o644, size: 12},
		}
		remote.mu.Unlock()
		localStart := t.TempDir()
		source.host.Transfer = transferSFTP
		source.host.SFTPLocalStart = localStart
		source.host.SFTPRemoteStart = "/srv/start"

		state.openSFTPWindow(source)
		w := state.sftpWorkspace
		waitSFTPWorkspace(t, state, func() bool {
			rt := w.testRemoteTab()
			lt := w.testLocalTab()
			return rt != nil && rt.ready() && !rt.view.busy && rt.folder().path == "/srv/start" &&
				lt != nil && lt.folder() != nil && sameLocalFolder(lt.folder().path, localStart)
		})
	})

	// I3 (2A): Closing a destination tab cancels an in-flight local copy via context.
	t.Run("LocalToLocalCopyRespectsContextCancel", func(t *testing.T) {
		srcDir := t.TempDir()
		dstDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(srcDir, "a.bin"), bytes.Repeat([]byte("x"), 65536), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := copyLocalTree(ctx, filepath.Join(srcDir, "a.bin"), filepath.Join(dstDir, "a.bin"))
		if err == nil {
			t.Fatal("canceled context did not abort copyLocalTree")
		}
		if _, statErr := os.Stat(filepath.Join(dstDir, "a.bin")); !os.IsNotExist(statErr) {
			t.Fatal("canceled copy left partial output file")
		}
	})

	// I4: Privacy mode masks raw addresses on pendingConnect and connecting panes.
	t.Run("PrivacyModeMasksPendingAndConnectingAddresses", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		state.hostPrivacy.enabled = true
		secretAddr := "admin@198.51.100.77:2222"
		pendingTab := w.newRemotePaneTab(0, Session{
			HostID: 777, Title: "secret-box", Address: secretAddr,
			host: Host{ID: 777, Label: "secret-box", Address: "198.51.100.77", Port: 2222, User: "admin", Protocol: protocolSSH},
		}, true, 0, "/")
		pendingTab.pendingConnect = true
		w.panes[0].tabs = append(w.panes[0].tabs, pendingTab)
		w.panes[0].activeTabID = pendingTab.id
		w.panes[0].mode = sftpPaneTabs

		connectingTab := w.newRemotePaneTab(1, Session{
			HostID: 778, Title: "dial-box", Address: "ops@203.0.113.88:22",
			host: Host{ID: 778, Label: "dial-box", Address: "203.0.113.88", Port: 22, User: "ops", Protocol: protocolSSH},
		}, true, 0, "/")
		connectingTab.view.worker = nil
		connectingTab.pendingConnect = false
		w.panes[1].tabs = append(w.panes[1].tabs, connectingTab)
		w.panes[1].activeTabID = connectingTab.id
		w.panes[1].mode = sftpPaneTabs

		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		for _, txt := range canvas.Texts() {
			if strings.Contains(txt.Value, "198.51.100.77") || strings.Contains(txt.Value, "203.0.113.88") {
				t.Fatalf("privacy mode leaked raw host address: %q", txt.Value)
			}
		}
	})

	// Nit 4: windowBarGeometry cache key invalidates when pinnedSFTPCount changes.
	t.Run("WindowBarGeometryReprobesOnPinnedSFTPCountChange", func(t *testing.T) {
		state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
		first := state.chrome.geometry
		for range 10 {
			w.openLocalTab(0, t.TempDir(), false)
		}
		var canvas2 gfx.Canvas
		state.Paint(&canvas2, gfx.Size{Width: 1280, Height: 800})
		second := state.chrome.geometry
		if second.pinnedSFTPCount == first.pinnedSFTPCount || second.area.X <= first.area.X {
			t.Fatalf("barGeometry did not re-probe on single->double digit count change: count %d->%d area.X %.1f->%.1f",
				first.pinnedSFTPCount, second.pinnedSFTPCount, first.area.X, second.area.X)
		}
	})

	// Hardening: Restored remote workspace path is preserved even when the host
	// has SFTPRemoteStart configured, and re-running restoreSFTPWorkspace closes
	// previous tabs without leaking workers.
	t.Run("RestoredPathBeatsStartupFolderAndReRestoreClosesOldTabs", func(t *testing.T) {
		state, _, w, _, _, remote, _ := openSFTPWorkspaceFixture(t)
		remote.mu.Lock()
		remote.entries["/srv/start"] = []os.FileInfo{workbenchFileInfo{name: "start.txt", mode: 0o644, size: 5}}
		remote.entries["/etc/nginx"] = []os.FileInfo{workbenchFileInfo{name: "nginx.conf", mode: 0o644, size: 9}}
		remote.mu.Unlock()
		hostID := state.hosts[0].ID
		state.hosts[0].Transfer = transferSFTP
		state.hosts[0].SFTPRemoteStart = "/srv/start"
		state.sessions[0].host.Transfer = transferSFTP
		state.sessions[0].host.SFTPRemoteStart = "/srv/start"

		saved := &savedSFTPWorkspace{
			Initialized: true,
			SplitRatio:  0.5,
			Panes: [2]savedSFTPWorkspacePane{
				{Tabs: []savedSFTPPaneTab{{Kind: "local", Path: t.TempDir()}}},
				{Tabs: []savedSFTPPaneTab{{Kind: "remote", HostID: hostID, Path: "/etc/nginx"}}},
			},
		}
		state.restoreSFTPWorkspace(saved)
		rt := w.panes[1].tabs[0]
		if !rt.restoredPath || !rt.pendingConnect {
			t.Fatalf("expected restoredPath=true pendingConnect=true, got %v/%v", rt.restoredPath, rt.pendingConnect)
		}
		w.connectPendingTab(rt, false)
		waitSFTPWorkspace(t, state, func() bool {
			return rt.ready() && !rt.view.busy && rt.folder().path == "/etc/nginx"
		})
	})

	// Hardening: Concurrent local-to-local copies on the same tab are tracked
	// independently and all canceled when the tab closes.
	t.Run("ConcurrentLocalCopiesAllCanceledOnTabClose", func(t *testing.T) {
		_, _, w, localTab, _, _, _ := openSFTPWorkspaceFixture(t)
		ctx1, cancel1 := context.WithCancel(context.Background())
		ctx2, cancel2 := context.WithCancel(context.Background())
		localTab.localCopies = map[uint64]context.CancelFunc{1: cancel1, 2: cancel2}
		w.removePaneTab(localTab, false)
		if ctx1.Err() == nil || ctx2.Err() == nil {
			t.Fatalf("tab close did not cancel all concurrent local copies: err1=%v err2=%v", ctx1.Err(), ctx2.Err())
		}
	})

	// Borrowed remote tabs must keep their terminal's connection alive while an
	// open remote document still reads from the tab, even after the tab closes
	// and its terminal shell has ended.
	t.Run("BorrowedTabRetiresWithOpenDocument", func(t *testing.T) {
		state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
		fake, ok := source.conn.(*fakeConn)
		if !ok {
			t.Fatalf("source connection = %T, want *fakeConn", source.conn)
		}
		if remoteTab.ownsConnection || remoteTab.sourceSessionID != source.ID {
			t.Fatalf("fixture remote tab owns=%v source=%d, want borrowed from %d", remoteTab.ownsConnection, remoteTab.sourceSessionID, source.ID)
		}
		state.closeSFTP(source)
		if source.files != nil {
			t.Fatal("docked file panel should be closed before the shell ends")
		}
		source.keptAfterShell = true
		doc := &fileDocument{owner: state, originTab: remoteTab, view: remoteTab.view, cacheKey: "borrowed-retired-doc"}
		if state.fileWindows.documents == nil {
			state.fileWindows.documents = map[string]*fileDocument{}
		}
		state.fileWindows.documents[doc.cacheKey] = doc

		w.removePaneTab(remoteTab, false)
		if remoteTab.ownsConnection || remoteTab.sourceSessionID != source.ID {
			t.Fatalf("closed borrowed tab released source too early: owns=%v source=%d", remoteTab.ownsConnection, remoteTab.sourceSessionID)
		}
		if len(w.retired) != 1 || w.retired[0] != remoteTab {
			t.Fatalf("retired tabs = %d, want closed borrowed tab", len(w.retired))
		}
		if !state.fileWindowInUse(source) {
			t.Fatal("retired borrowed tab with an open document was not reported as using its source")
		}
		state.releaseKeptConnection(source)
		fake.mu.Lock()
		canceled := fake.canceled
		fake.mu.Unlock()
		if canceled != 0 {
			t.Fatalf("source connection canceled while the retired tab still held an open document: canceled=%d", canceled)
		}

		delete(state.fileWindows.documents, doc.cacheKey)
		state.releaseClosedSFTPConnections()
		if remoteTab.sourceSessionID != 0 || len(w.retired) != 0 {
			t.Fatalf("retired borrowed tab not released after document closed: source=%d retired=%d", remoteTab.sourceSessionID, len(w.retired))
		}
		fake.mu.Lock()
		canceled = fake.canceled
		fake.mu.Unlock()
		if canceled == 0 {
			t.Fatal("source connection was not canceled after the open document closed")
		}
	})

	// Ctrl+Tab entering the pinned SFTP tab must connect a restored active remote
	// tab instead of merely changing activeSection.
	t.Run("CtrlTabConnectsPendingRestoredTab", func(t *testing.T) {
		state, _, _, _ := openTestSFTP(t)
		host := Host{ID: 919, CatalogID: "resume-h", Label: "resume", Protocol: protocolSSH, Address: "10.0.0.19", Port: 22, User: "root"}
		state.hosts = append(state.hosts, host)
		state.restoreSFTPWorkspace(&savedSFTPWorkspace{
			Initialized: true,
			SplitRatio:  0.5,
			Panes: [2]savedSFTPWorkspacePane{
				{Tabs: []savedSFTPPaneTab{{Kind: "local", Path: t.TempDir()}}},
				{Tabs: []savedSFTPPaneTab{{Kind: "remote", HostID: host.ID, Path: "/srv/resume"}}},
			},
		})
		w := state.sftpWorkspace
		if w == nil {
			t.Fatal("sftpWorkspace not created")
		}
		remoteTab := w.visibleTabOn(1)
		if remoteTab == nil || !remoteTab.pendingConnect {
			t.Fatalf("restored remote tab = %+v, want pendingConnect", remoteTab)
		}
		dialed := 0
		state.options.Dial = func(sshconn.Config) Connection {
			dialed++
			return &fakeConn{}
		}
		state.sftpPinnedTab = true
		state.chrome.geometry.valid = false
		state.setTabOrientation(tabsHorizontal)
		state.setActiveSection(sectionTerminal)
		if !state.cycleWindowTabs(1) || state.activeSection != sectionSFTP {
			t.Fatalf("Ctrl+Tab did not enter pinned SFTP: active=%v", state.activeSection)
		}
		if remoteTab.pendingConnect {
			t.Fatal("Ctrl+Tab left the restored active remote tab pendingConnect")
		}
		if dialed != 1 || remoteTab.session.conn == nil {
			t.Fatalf("Ctrl+Tab did not connect the restored remote tab: dialed=%d conn=%v", dialed, remoteTab.session.conn != nil)
		}
	})
}

// TestSFTPWorkspaceDragBadgeStaysOverDropTarget covers dragging a file onto
// the opposite pane: the drop hint must not replace the badge that names what
// is being dragged.
func TestSFTPWorkspaceDragBadgeStaysOverDropTarget(t *testing.T) {
	state, _, w, localTab, _, _, localDir := openSFTPWorkspaceFixture(t)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	remoteList := w.ui.list[1]
	if remoteList.Width <= 0 || remoteList.Height <= 0 {
		t.Fatalf("remote list rect = %+v, want laid out", remoteList)
	}
	entry := localTab.folder().rows[rowIndexOnSide(t, w, 0, "local.yml")].entry
	w.drag = sftpWindowDrag{
		active: true, fromLocal: true, fromSide: 0, fromTabID: localTab.id,
		sourceDir: localDir, entries: []sftpclient.Entry{entry},
	}
	point := gfx.Point{X: remoteList.X + remoteList.Width/2, Y: remoteList.Y + remoteList.Height/2}
	w.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, X: point.X, Y: point.Y, Viewport: size})
	if w.drag.target.kind != sftpDragPeer || w.drag.target.peer != w || w.drag.target.side != 1 {
		t.Fatalf("drag target = %+v, want the remote pane", w.drag.target)
	}

	var painted gfx.Canvas
	state.Paint(&painted, size)
	texts := painted.Texts()
	hint, badge := -1, -1
	for index, txt := range texts {
		if txt.Value == state.messages.SFTPWindow.DropUploadHint {
			hint = index
		}
		if txt.Value == "local.yml" && txt.Layer == tooltipLayer {
			badge = index
		}
	}
	if hint < 0 {
		t.Fatal("the drop target hint was not painted")
	}
	if badge < 0 {
		t.Fatal("the dragged file badge was not painted over the drop target")
	}
	if texts[badge].Layer <= texts[hint].Layer {
		t.Fatalf("badge layer = %d, drop hint layer = %d; want the badge above the hint", texts[badge].Layer, texts[hint].Layer)
	}
}

// TestSFTPWorkspaceCrossWindowDragDrop covers dragging files between the pinned
// SFTP workspaces of two windows in the same process group.
func TestSFTPWorkspaceCrossWindowDragDrop(t *testing.T) {
	group := NewGroup()
	stateA, _, wA, localTabA, tabA, _, localDirA := openSFTPWorkspaceFixture(t)
	stateB, _, wB, localTabB, tabB, remoteB, localDirB := openSFTPWorkspaceFixture(t)
	stateA.options.Group = group
	stateB.options.Group = group
	group.join(stateA)
	group.join(stateB)

	frameA := gfx.Rect{Width: 1280, Height: 800}
	frameB := gfx.Rect{X: 1400, Y: 120, Width: 1280, Height: 800}
	stateA.SetWindow(func() (gfx.Rect, bool) { return frameA, true }, func() bool { return true })
	stateB.SetWindow(func() (gfx.Rect, bool) { return frameB, true }, func() bool { return true })

	// Both windows point at the same server, so a remote-to-remote drop runs
	// the direct cp on B's connection instead of relaying through this computer.
	fakeB, ok := tabB.session.conn.(*fakeConn)
	if !ok {
		t.Fatalf("B's file connection = %T, want *fakeConn", tabB.session.conn)
	}
	fakeB.mu.Lock()
	fakeB.exec = func(_ context.Context, command string, _ int) (sshconn.ExecResult, error) {
		if strings.Contains(command, "cp -pPR --") {
			remoteB.mu.Lock()
			remoteB.entries["/srv/drop"] = append(remoteB.entries["/srv/drop"], workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
			remoteB.files["/srv/drop/notes.txt"] = []byte("hello world")
			remoteB.mu.Unlock()
		}
		return sshconn.ExecResult{ExitCode: 0}, nil
	}
	fakeB.mu.Unlock()

	remoteB.mu.Lock()
	remoteB.entries["/srv/drop"] = []os.FileInfo{}
	remoteB.mu.Unlock()
	wB.navigateTab(tabB, "/srv/drop")
	waitSFTPWorkspace(t, stateB, func() bool {
		return tabB.ready() && !tabB.view.busy && tabB.folder().path == "/srv/drop" &&
			localTabB.folder().path != "" && localTabB.pendingLocal == ""
	})
	var canvasB gfx.Canvas
	stateB.Paint(&canvasB, gfx.Size{Width: frameB.Width, Height: frameB.Height})
	remoteList := wB.ui.list[1]
	if remoteList.Width <= 0 || remoteList.Height <= 0 {
		t.Fatalf("remote list rect = %+v, want laid out", remoteList)
	}
	remotePoint := gfx.Point{X: frameB.X + remoteList.X + remoteList.Width/2, Y: frameB.Y + remoteList.Y + remoteList.Height/2}

	// Remote -> remote across windows on one server: dragging notes.txt from
	// A's remote tab onto B's visible remote list queues the direct copy in
	// B's workspace.
	notesIdx := rowIndexOnSide(t, wA, 1, "notes.txt")
	notesEntry := tabA.folder().rows[notesIdx].entry
	wA.drag = sftpWindowDrag{
		active: true, fromLocal: false, fromSide: 1, fromTabID: tabA.id,
		sourceDir: tabA.folder().path, entries: []sftpclient.Entry{notesEntry},
	}
	wA.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, ScreenX: remotePoint.X, ScreenY: remotePoint.Y, X: -1, Y: -1, Viewport: gfx.Size{Width: frameA.Width, Height: frameA.Height}})
	if wA.drag.target.kind != sftpDragPeer || wA.drag.target.peer != wB || wA.drag.target.side != 1 || wA.drag.target.dir != "/srv/drop" {
		t.Fatalf("cross-window remote drag target = %+v, want peer B side 1 /srv/drop", wA.drag.target)
	}
	if !wB.foreign.active || wB.foreign.side != 1 || wB.foreign.target != "/srv/drop" || wB.foreign.tabID != 0 {
		t.Fatalf("foreign highlight = %+v, want B remote list /srv/drop", wB.foreign)
	}
	var canvasDrop gfx.Canvas
	stateB.Paint(&canvasDrop, gfx.Size{Width: frameB.Width, Height: frameB.Height})
	wA.dropFileDrag()
	wA.cancelDrag()
	if wB.foreign.active {
		t.Fatal("foreign highlight remained active after drag ended")
	}
	waitSFTPWorkspace(t, stateB, func() bool {
		return workspaceTransferCompleted(tabB.view, sftpclient.OperationDirectCopy, "/srv/drop")
	})
	fakeB.mu.Lock()
	execCalls := strings.Join(fakeB.commandCalls, "\n")
	fakeB.mu.Unlock()
	if !strings.Contains(execCalls, "cp -pPR --") {
		t.Fatalf("cross-window same-server copy did not run the remote cp: %q", execCalls)
	}
	if got := string(remoteB.files["/srv/drop/notes.txt"]); got != "hello world" {
		t.Fatalf("cross-window remote copy = %q, want hello world", got)
	}
	waitSFTPWorkspace(t, stateB, func() bool {
		return tabB.ready() && !tabB.view.busy && !wB.sideBusy(1) && !wB.anyModalOpen()
	})

	// Local -> remote across windows: A's local file uploads into B's remote tab.
	localEntry := localTabA.folder().rows[rowIndexOnSide(t, wA, 0, "local.yml")].entry
	wA.drag = sftpWindowDrag{
		active: true, fromLocal: true, fromSide: 0, fromTabID: localTabA.id,
		sourceDir: localDirA, entries: []sftpclient.Entry{localEntry},
	}
	wA.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, ScreenX: remotePoint.X, ScreenY: remotePoint.Y, X: -1, Y: -1, Viewport: gfx.Size{Width: frameA.Width, Height: frameA.Height}})
	if wA.drag.target.kind != sftpDragPeer || wA.drag.target.peer != wB || wA.drag.target.side != 1 || wA.drag.target.dir != "/srv/drop" {
		t.Fatalf("cross-window upload target = %+v, want peer B side 1 /srv/drop", wA.drag.target)
	}
	wA.dropFileDrag()
	wA.cancelDrag()
	waitSFTPWorkspace(t, stateB, func() bool {
		return workspaceTransferCompleted(tabB.view, sftpclient.OperationUpload, "/srv/drop/local.yml")
	})
	if got := string(remoteB.files["/srv/drop/local.yml"]); got != "name: local\n" {
		t.Fatalf("cross-window upload = %q, want name: local", got)
	}

	// Remote -> local across windows queues the download on A's worker and lets
	// B's local tab refresh once the file lands.
	localList := wB.ui.list[0]
	if localList.Width <= 0 || localList.Height <= 0 {
		t.Fatalf("local list rect = %+v, want laid out", localList)
	}
	localPoint := gfx.Point{X: frameB.X + localList.X + localList.Width/2, Y: frameB.Y + localList.Y + localList.Height/2}
	if drop, ok := stateA.workspaceDropTargetAt(localPoint, wA); !ok || drop.side != 0 || drop.window != wB {
		t.Fatalf("remote -> local cross-window target = %+v ok=%t, want B side 0", drop, ok)
	}
	wA.drag = sftpWindowDrag{
		active: true, fromLocal: false, fromSide: 1, fromTabID: tabA.id,
		sourceDir: tabA.folder().path, entries: []sftpclient.Entry{notesEntry},
	}
	wA.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, ScreenX: localPoint.X, ScreenY: localPoint.Y, X: -1, Y: -1, Viewport: gfx.Size{Width: frameA.Width, Height: frameA.Height}})
	if wA.drag.target.kind != sftpDragPeer || wA.drag.target.peer != wB || wA.drag.target.side != 0 || !wA.drag.target.local || wA.drag.target.dir != localDirB {
		t.Fatalf("cross-window download target = %+v, want peer B local %q", wA.drag.target, localDirB)
	}
	wA.dropFileDrag()
	wA.cancelDrag()
	dstPath := filepath.Join(localDirB, "notes.txt")
	hasLocalNotes := func() bool {
		folder := localTabB.folder()
		if folder == nil {
			return false
		}
		for _, row := range folder.rows {
			if row.entry.Name == "notes.txt" {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(4 * time.Second)
	downloaded := false
	for time.Now().Before(deadline) {
		stateA.Wake()
		stateB.Wake()
		data, err := os.ReadFile(dstPath)
		if err == nil && string(data) == "hello world" && hasLocalNotes() {
			downloaded = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !downloaded {
		t.Fatalf("cross-window download did not land and refresh B's local tab: rows=%d", len(localTabB.folder().rows))
	}

	// A background sub-tab header in another window's workspace resolves to that
	// tab and highlights its header instead of the foreground file list.
	oldLocal := localTabB
	wB.openLocalTab(0, t.TempDir(), false)
	var canvasHeader gfx.Canvas
	stateB.Paint(&canvasHeader, gfx.Size{Width: frameB.Width, Height: frameB.Height})
	var headerRect gfx.Rect
	for _, item := range wB.panes[0].subtabs {
		if item.tabID == oldLocal.id && item.box.Valid() {
			headerRect = item.box.Rect()
			break
		}
	}
	if headerRect.Width <= 0 || headerRect.Height <= 0 {
		t.Fatalf("background local sub-tab header for %d not laid out", oldLocal.id)
	}
	headerPoint := gfx.Point{X: frameB.X + headerRect.X + headerRect.Width/2, Y: frameB.Y + headerRect.Y + headerRect.Height/2}
	drop, ok := stateA.workspaceDropTargetAt(headerPoint, wA)
	if !ok || drop.window != wB || drop.side != 0 || drop.tabID != oldLocal.id || drop.target != localDirB {
		t.Fatalf("background sub-tab target = %+v ok=%t, want tab %d %q", drop, ok, oldLocal.id, localDirB)
	}
	wA.drag = sftpWindowDrag{
		active: true, fromLocal: true, fromSide: 0, fromTabID: localTabA.id,
		sourceDir: localDirA, entries: []sftpclient.Entry{localEntry},
	}
	wA.trackFileDrag(gfx.PointerEvent{Kind: gfx.PointerMove, ScreenX: headerPoint.X, ScreenY: headerPoint.Y, X: -1, Y: -1, Viewport: gfx.Size{Width: frameA.Width, Height: frameA.Height}})
	if wA.drag.target.kind != sftpDragPeer || wA.drag.target.peer != wB || wA.drag.target.subtabID != oldLocal.id {
		t.Fatalf("background sub-tab drag target = %+v, want B tab %d", wA.drag.target, oldLocal.id)
	}
	if !wB.foreign.active || wB.foreign.tabID != oldLocal.id || wB.foreign.side != 0 {
		t.Fatalf("background sub-tab highlight = %+v, want tab %d side 0", wB.foreign, oldLocal.id)
	}
	var canvasHighlight gfx.Canvas
	stateB.Paint(&canvasHighlight, gfx.Size{Width: frameB.Width, Height: frameB.Height})
	wA.cancelDrag()
	if wB.foreign.active {
		t.Fatal("background sub-tab highlight remained active after drag ended")
	}
}

// TestSFTPPinnedTabDefaultVisibilitySetting verifies the Settings -> Files ->
// Dual-pane file transfer toggle controlling whether the top-bar File transfer
// tab is shown by default. Off is the default, and turning it off hides the tab
// immediately even while sub-tabs are open.
func TestSFTPPinnedTabDefaultVisibilitySetting(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	viewport := gfx.Size{Width: 1280, Height: 800}

	paintBar := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)
		return &canvas
	}

	// Default OFF: top bar hides the pinned SFTP tab with 0 sub-tabs.
	if state.sftpPinnedTab {
		t.Fatal("sftpPinnedTab = true by default, want false")
	}
	if state.pinnedSFTPCount() != 0 {
		t.Fatalf("initial pinnedSFTPCount = %d, want 0", state.pinnedSFTPCount())
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP visible by default, want hidden")
	}

	// Open Settings -> Files and toggle "Show file transfer tab by default" ON.
	state.openSettings()
	state.settingsCategory = settingsFiles
	var settingsCanvas gfx.Canvas
	state.Paint(&settingsCanvas, viewport)
	if _, ok := settingsCanvas.HitBounds(hitSettingsPinnedSFTPTab); !ok {
		t.Fatal("hitSettingsPinnedSFTPTab missing from Files settings page")
	}
	state.Click(hitSettingsPinnedSFTPTab)
	if !state.sftpPinnedTab {
		t.Fatal("clicking hitSettingsPinnedSFTPTab did not enable default visibility")
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); !ok {
		t.Fatal("hitPinnedSFTP did not appear immediately after enabling default visibility")
	}

	// Persistence round-trip preserves sftp_pinned_tab.
	snap := state.snapshot()
	if !snap.SFTPPinnedTab {
		t.Fatal("snapshot did not record SFTPPinnedTab=true")
	}
	restored := newTestState(t, freshOptions(t))
	restored.restoreSFTPSettings(snap)
	if !restored.sftpPinnedTab || !restored.pinnedSFTPTabVisible() {
		t.Fatalf("restored sftpPinnedTab=%v visible=%v, want true/true", restored.sftpPinnedTab, restored.pinnedSFTPTabVisible())
	}

	// Opening SFTP while default visibility is ON keeps the tab visible with
	// sub-tabs, and turning default visibility OFF hides it immediately even
	// though sub-tabs remain open and leaves the SFTP section.
	state.closeSettingsTab()
	state.openSFTPWindow(source)
	if state.pinnedSFTPCount() == 0 {
		t.Fatal("openSFTPWindow did not create any SFTP sub-tabs")
	}
	state.openSettings()
	state.settingsCategory = settingsFiles
	state.Paint(&settingsCanvas, viewport)
	state.Click(hitSettingsPinnedSFTPTab)
	if state.sftpPinnedTab {
		t.Fatal("clicking hitSettingsPinnedSFTPTab did not disable default visibility")
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP still visible after turning the setting off with open sub-tabs")
	}
	state.closeSettingsTab()
	if state.activeSection == sectionSFTP {
		t.Fatal("turning the setting off left the SFTP section active while its tab was hidden")
	}

	// Entering via an active terminal session reveals the top-bar tab again.
	state.openSFTPWindow(source)
	if state.activeSection != sectionSFTP {
		t.Fatalf("activeSection after openSFTPWindow = %v, want sectionSFTP", state.activeSection)
	}
	if state.pinnedSFTPCount() == 0 {
		t.Fatal("openSFTPWindow did not create any SFTP sub-tabs")
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); !ok {
		t.Fatal("hitPinnedSFTP did not reappear after opening SFTP from session")
	}

	// Closing every inner sub-tab hides the top-bar tab again and returns to the
	// active terminal workspace.
	w := state.sftpWorkspace
	for _, tab := range w.allTabs() {
		w.removePaneTab(tab, true)
	}
	if state.pinnedSFTPCount() != 0 {
		t.Fatalf("pinnedSFTPCount after closing all tabs = %d, want 0", state.pinnedSFTPCount())
	}
	if state.activeSection != sectionTerminal {
		t.Fatalf("activeSection after closing all SFTP tabs = %v, want sectionTerminal", state.activeSection)
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP stayed visible after closing all SFTP sub-tabs")
	}

	// With the setting OFF and zero sub-tabs the tab is hidden in both
	// orientations, skipped by Ctrl+Tab, and unreachable via hitPinnedSFTP.
	for _, orient := range []tabOrientation{tabsHorizontal, tabsVertical} {
		state.setTabOrientation(orient)
		if _, ok := paintBar().HitBounds(hitPinnedSFTP); ok {
			t.Fatalf("orientation %v: hitPinnedSFTP still visible while off with 0 sub-tabs", orient)
		}
	}
	state.setTabOrientation(tabsHorizontal)
	state.setActiveSection(sectionTerminal)
	if state.cycleWindowTabs(1) && state.activeSection == sectionSFTP {
		t.Fatal("cycleWindowTabs entered hidden SFTP tab with 0 sub-tabs")
	}
	state.Click(hitPinnedSFTP)
	if state.activeSection == sectionSFTP {
		t.Fatal("clicking hitPinnedSFTP opened hidden SFTP tab with 0 sub-tabs")
	}
	state.openCommandPalette()
	foundPaletteSFTP := false
	for _, entry := range state.commandPalette.entries {
		if entry.target == hitCommandPaletteSFTP {
			foundPaletteSFTP = true
		}
	}
	if !foundPaletteSFTP {
		t.Fatal("command palette did not offer hitCommandPaletteSFTP while top-bar tab was hidden")
	}
	state.closeCommandPalette()

	// Entering via a host card right-click (even with no open terminal tabs)
	// opens Local on the left alongside the remote host on the right and reveals
	// the tab; closing all sub-tabs returns to Hosts and hides the tab again.
	hostOnly := newTestState(t, freshOptions(t))
	hostOnly.sftpWorkspaceInitialized = true
	hostOnly.options.Dial = func(sshconn.Config) Connection { return &fakeConn{} }
	host := Host{ID: 777, CatalogID: "h-777", Label: "web-01", Protocol: protocolSSH, Address: "10.0.0.77", Port: 22, User: "root"}
	hostOnly.hosts = append(hostOnly.hosts, host)
	hostOnly.openHostSFTPWindow(host)
	if hostOnly.activeSection != sectionSFTP || hostOnly.pinnedSFTPCount() != 2 || !hostOnly.pinnedSFTPTabVisible() {
		t.Fatalf("after openHostSFTPWindow: section=%v count=%d visible=%v", hostOnly.activeSection, hostOnly.pinnedSFTPCount(), hostOnly.pinnedSFTPTabVisible())
	}
	if len(hostOnly.sftpWorkspace.panes[0].tabs) != 1 || !hostOnly.sftpWorkspace.panes[0].tabs[0].isLocal() ||
		len(hostOnly.sftpWorkspace.panes[1].tabs) != 1 || hostOnly.sftpWorkspace.panes[1].tabs[0].hostID != host.ID {
		t.Fatalf("expected Local on left + host %d on right, got left=%d right=%d",
			host.ID, len(hostOnly.sftpWorkspace.panes[0].tabs), len(hostOnly.sftpWorkspace.panes[1].tabs))
	}
	for _, tab := range hostOnly.sftpWorkspace.allTabs() {
		hostOnly.sftpWorkspace.removePaneTab(tab, true)
	}
	if hostOnly.activeSection != sectionHosts {
		t.Fatalf("activeSection after closing last tab with no terminals = %v, want sectionHosts", hostOnly.activeSection)
	}
	if hostOnly.pinnedSFTPTabVisible() {
		t.Fatal("pinnedSFTPTabVisible stayed true after closing last tab from host entry")
	}

	// Opening from the command palette with no active SSH session seeds a local
	// tab so the top-bar tab appears, and closing it hides the tab again.
	hostOnly.Click(hitCommandPaletteSFTP)
	if hostOnly.activeSection != sectionSFTP || hostOnly.pinnedSFTPCount() != 1 || !hostOnly.pinnedSFTPTabVisible() {
		t.Fatalf("after hitCommandPaletteSFTP: section=%v count=%d visible=%v", hostOnly.activeSection, hostOnly.pinnedSFTPCount(), hostOnly.pinnedSFTPTabVisible())
	}
	for _, tab := range hostOnly.sftpWorkspace.allTabs() {
		hostOnly.sftpWorkspace.removePaneTab(tab, true)
	}
	if hostOnly.activeSection != sectionHosts || hostOnly.pinnedSFTPTabVisible() {
		t.Fatalf("after closing command-palette SFTP tab: section=%v visible=%v", hostOnly.activeSection, hostOnly.pinnedSFTPTabVisible())
	}

	// Restore defaults in Files settings returns the hidden-by-default state.
	state.openSFTPWindow(source)
	state.sftpPinnedTab = true
	state.restoreSettingsDefaults(settingsFiles, settingsTabNone)
	if state.sftpPinnedTab {
		t.Fatal("restoreSettingsDefaults(settingsFiles) did not reset sftpPinnedTab")
	}
	if _, ok := paintBar().HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP stayed visible after restoring Files defaults")
	}
}

// TestSFTPPinnedTabCloseButtonAndConfirmation verifies that hovering the
// top-bar File transfer tab replaces its count badge with a close button,
// whether the tab is active or not and whether default visibility is on or off.
// Clicking it asks for confirmation before closing all sub-tabs and hiding the
// tab.
func TestSFTPPinnedTabCloseButtonAndConfirmation(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	viewport := gfx.Size{Width: 1280, Height: 800}

	paintWithHover := func(hovered gfx.ID) *gfx.Canvas {
		var canvas gfx.Canvas
		canvas.SetInteraction(hovered, gfx.ID{}, gfx.ID{}, false)
		state.Paint(&canvas, viewport)
		return &canvas
	}

	// Open SFTP from session so there are 2 sub-tabs (Local + Remote).
	state.openSFTPWindow(source)
	if state.pinnedSFTPCount() < 2 {
		t.Fatalf("pinnedSFTPCount = %d, want >= 2", state.pinnedSFTPCount())
	}

	// Active tab: the close button appears only on hover, for the tab and for
	// the close icon itself.
	if _, ok := paintWithHover(gfx.ID{}).HitBounds(hitPinnedSFTPClose); ok {
		t.Fatal("hitPinnedSFTPClose appeared without hover")
	}
	if _, ok := paintWithHover(hitPinnedSFTP).HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose missing when hovering the active tab")
	}
	if _, ok := paintWithHover(hitPinnedSFTPClose).HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose disappeared when hovering the close icon itself")
	}
	// Hover must not change the tab's layout.
	rest, _ := paintWithHover(gfx.ID{}).HitBounds(hitPinnedSFTP)
	hovered, _ := paintWithHover(hitPinnedSFTP).HitBounds(hitPinnedSFTP)
	if rest != hovered {
		t.Fatalf("hovering the tab changed its bounds from %v to %v", rest, hovered)
	}

	// Default visibility ON: hovering still offers the close button.
	state.sftpPinnedTab = true
	state.chrome.geometry.valid = false
	if _, ok := paintWithHover(gfx.ID{}).HitBounds(hitPinnedSFTPClose); ok {
		t.Fatal("hitPinnedSFTPClose appeared without hover while default visibility is ON")
	}
	if _, ok := paintWithHover(hitPinnedSFTP).HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose missing on hover while default visibility is ON")
	}

	// Turn default visibility back off; the tab stays revealed by entry.
	state.sftpPinnedTab = false
	state.chrome.geometry.valid = false

	// Inactive tab (sectionTerminal): hover still offers the close button.
	state.setActiveSection(sectionTerminal)
	if _, ok := paintWithHover(gfx.ID{}).HitBounds(hitPinnedSFTPClose); ok {
		t.Fatal("hitPinnedSFTPClose appeared on the inactive tab without hover")
	}
	if _, ok := paintWithHover(hitPinnedSFTP).HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose missing when hovering the inactive tab")
	}
	if _, ok := paintWithHover(hitPinnedSFTPClose).HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose disappeared when hovering the close icon on the inactive tab")
	}

	// Switch back to SFTP and click the close icon: opens danger confirmation
	// dialog without closing any tabs yet.
	state.setActiveSection(sectionSFTP)
	beforeCount := state.pinnedSFTPCount()
	state.Click(hitPinnedSFTPClose)
	if state.modal != modalForm || !state.form.danger {
		t.Fatalf("modal=%v danger=%v, want modalForm with danger=true", state.modal, state.form.danger)
	}
	if state.pinnedSFTPCount() != beforeCount {
		t.Fatalf("sub-tabs closed before confirmation: count=%d, want %d", state.pinnedSFTPCount(), beforeCount)
	}

	// Canceling keeps all sub-tabs intact.
	state.Click(hitFormCancel)
	if state.modal != modalNone {
		t.Fatalf("modal after cancel = %v, want modalNone", state.modal)
	}
	if state.pinnedSFTPCount() != beforeCount || state.activeSection != sectionSFTP {
		t.Fatalf("cancel altered workspace: count=%d section=%v", state.pinnedSFTPCount(), state.activeSection)
	}

	// Confirming closes all sub-tabs, hides the top-bar tab, and leaves sectionSFTP.
	state.Click(hitPinnedSFTPClose)
	state.Click(hitFormSubmit)
	if state.modal != modalNone {
		t.Fatalf("modal after confirm = %v, want modalNone", state.modal)
	}
	if state.pinnedSFTPCount() != 0 {
		t.Fatalf("pinnedSFTPCount after confirm = %d, want 0", state.pinnedSFTPCount())
	}
	if state.pinnedSFTPTabVisible() {
		t.Fatal("pinnedSFTPTabVisible remained true after closing all tabs")
	}
	if state.activeSection != sectionTerminal {
		t.Fatalf("activeSection after closing all tabs = %v, want sectionTerminal", state.activeSection)
	}
	if _, ok := paintWithHover(gfx.ID{}).HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP still painted after closing all tabs")
	}
}

// TestSFTPPinnedTabCloseWhenShownByDefault verifies closing the tab while
// "Show file transfer tab by default" is on: an empty tab hides without a
// dialog, a tab with sub-tabs confirms first, entering the workspace reveals
// it again, toggling the setting reveals it again, and a restart restores the
// default visibility.
func TestSFTPPinnedTabCloseWhenShownByDefault(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	viewport := gfx.Size{Width: 1280, Height: 800}

	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)
		return &canvas
	}

	state.sftpPinnedTab = true
	state.setActiveSection(sectionHosts)
	state.chrome.geometry.valid = false
	if !state.pinnedSFTPTabVisible() || state.pinnedSFTPCount() != 0 {
		t.Fatalf("default-shown empty tab: visible=%v count=%d, want true/0", state.pinnedSFTPTabVisible(), state.pinnedSFTPCount())
	}
	// The close button appears on hover even with no sub-tabs.
	var hoverCanvas gfx.Canvas
	hoverCanvas.SetInteraction(hitPinnedSFTP, gfx.ID{}, gfx.ID{}, false)
	state.Paint(&hoverCanvas, viewport)
	if _, ok := hoverCanvas.HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose missing on hover over the default-shown empty tab")
	}

	// Closing an empty tab hides it without a confirmation dialog.
	state.Click(hitPinnedSFTPClose)
	if state.modal != modalNone {
		t.Fatalf("modal after closing empty tab = %v, want modalNone", state.modal)
	}
	if state.pinnedSFTPTabVisible() {
		t.Fatal("empty default-shown tab stayed visible after clicking close")
	}
	if _, ok := paint().HitBounds(hitPinnedSFTP); ok {
		t.Fatal("hitPinnedSFTP still painted after closing the empty default-shown tab")
	}

	// Entering the workspace again reveals the dismissed tab.
	state.openSFTPWindow(source)
	if state.activeSection != sectionSFTP || !state.pinnedSFTPTabVisible() {
		t.Fatalf("after re-entry: section=%v visible=%v, want sectionSFTP/true", state.activeSection, state.pinnedSFTPTabVisible())
	}
	if state.pinnedSFTPCount() == 0 {
		t.Fatal("openSFTPWindow did not create any SFTP sub-tabs")
	}
	hoverCanvas = gfx.Canvas{}
	hoverCanvas.SetInteraction(hitPinnedSFTP, gfx.ID{}, gfx.ID{}, false)
	state.Paint(&hoverCanvas, viewport)
	if _, ok := hoverCanvas.HitBounds(hitPinnedSFTPClose); !ok {
		t.Fatal("hitPinnedSFTPClose missing on hover after re-entry")
	}

	// Closing with sub-tabs asks first, then hides the tab while the setting
	// stays on.
	state.Click(hitPinnedSFTPClose)
	if state.modal != modalForm || !state.form.danger {
		t.Fatalf("modal=%v danger=%v, want modalForm with danger=true", state.modal, state.form.danger)
	}
	state.Click(hitFormSubmit)
	if state.modal != modalNone || state.pinnedSFTPCount() != 0 {
		t.Fatalf("after confirm: modal=%v count=%d, want modalNone/0", state.modal, state.pinnedSFTPCount())
	}
	if state.pinnedSFTPTabVisible() {
		t.Fatal("default-shown tab stayed visible after confirming close")
	}
	if !state.sftpPinnedTab {
		t.Fatal("closing the tab changed the Show file transfer tab by default setting")
	}

	// A fresh launch restores the default-shown tab.
	restored := newTestState(t, freshOptions(t))
	restored.restoreSFTPSettings(state.snapshot())
	if !restored.sftpPinnedTab || !restored.pinnedSFTPTabVisible() {
		t.Fatalf("restored sftpPinnedTab=%v visible=%v, want true/true", restored.sftpPinnedTab, restored.pinnedSFTPTabVisible())
	}

	// Toggling the setting off then on also brings the dismissed tab back.
	state.openSFTPWindow(source)
	state.Click(hitPinnedSFTPClose)
	state.Click(hitFormSubmit)
	state.openSettings()
	state.settingsCategory = settingsFiles
	if _, ok := paint().HitBounds(hitSettingsPinnedSFTPTab); !ok {
		t.Fatal("hitSettingsPinnedSFTPTab missing from Files settings page")
	}
	state.Click(hitSettingsPinnedSFTPTab)
	state.Click(hitSettingsPinnedSFTPTab)
	if !state.sftpPinnedTab || !state.pinnedSFTPTabVisible() {
		t.Fatalf("after toggling back on: setting=%v visible=%v, want true/true", state.sftpPinnedTab, state.pinnedSFTPTabVisible())
	}
}
