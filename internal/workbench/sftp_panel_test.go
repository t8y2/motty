package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func TestSFTPPanelSettingsPersistAndDoNotMoveExistingWorkspace(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	workspace := state.deck.ActiveWorkspace()
	before, _ := state.deck.Context(workspace)
	if state.sftpPanelAutoOpen || !state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the files panel must default to hidden, at the left beside its tool")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1100})
	if _, ok := hitByID(&canvas, hitSettingsPanelAutoOpen); !ok {
		t.Fatal("missing file panel setting", hitSettingsPanelAutoOpen)
	}
	state.Click(hitSettingsPanelAutoOpen)
	if current, _ := state.deck.Context(workspace); current != before {
		t.Fatal("editing defaults moved an existing workspace")
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !saved.SFTPPanelAutoOpen {
		t.Fatalf("panel settings were not saved: %+v, %v", saved, err)
	}
	restored := newTestState(t, state.options)
	context, _ := restored.deck.Context(restored.deck.ActiveWorkspace())
	if !restored.sftpPanelAutoOpen || !context.Open {
		t.Fatal("startup did not open the panel as the setting says")
	}
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English} {
		state.setLanguage(language)
		app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&state.settings.search)
		searchSettings(t, state, state.messages.Tools.FilesPanelAutoOpen)
		if state.settings.count == 0 || state.settings.results[0].category != settingsFiles {
			t.Fatal("panel setting is missing from search", state.messages.Tools.FilesPanelAutoOpen)
		}
	}
	// Moving the panel moves its tools, keeps its file view and worker, and is
	// what the next start shows.
	state.ActivatePane(session.ID)
	view, worker := session.files, session.files.worker
	state.flipPanelSide(sidePanelFiles)
	if state.panelOnLeft(sidePanelFiles) || session.files != view || session.files.worker != worker {
		t.Fatal("moving the panel recreated its file view or worker, or left it at the left")
	}
	if restored = newTestState(t, state.options); restored.panelOnLeft(sidePanelFiles) {
		t.Fatal("the next start docked the files panel back at the left")
	}
}

func TestSFTPPanelMovingDoesNotInterruptActiveTransfer(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	files := session.files
	files.worker.Close()
	gated := &centerGatedRemote{workbenchSFTPRemote: remote, gate: make(chan struct{}), opened: make(chan struct{}, 1)}
	files.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return gated, nil }, nil)
	defer files.worker.Close()
	worker := files.worker
	target := filepath.Join(t.TempDir(), "notes.txt")
	state.queueSFTPDownload(files, files.rows[1].entry, target)
	select {
	case <-gated.opened:
	case <-time.After(3 * time.Second):
		t.Fatal("download did not begin")
	}
	state.Click(hitTransfersClose)
	for range 4 {
		state.flipPanelSide(sidePanelFiles)
	}
	if session.files != files || files.worker != worker {
		t.Fatal("moving replaced an active worker")
	}
	if tasks := worker.Transfers(nil); len(tasks) != 1 || tasks[0].State != sftpclient.TransferRunning {
		t.Fatal("moving interrupted the active download", tasks)
	}
	gated.once.Do(func() { close(gated.gate) })
	waitTransfersDone(t, state, session, 1)
	if data, err := os.ReadFile(target); err != nil || string(data) != "hello world" {
		t.Fatal("download did not finish at its original destination", err)
	}
}

func TestSFTPPanelInitialDefaultsAreWorkspaceLocalAndNotReappliedOnReconnectOrSplit(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sftpPanelAutoOpen = true
	first := state.newHostSession(state.hosts[0])
	firstID := first.ID
	workspace := state.deck.ActiveWorkspace()
	context, _ := state.deck.Context(workspace)
	if !context.Open {
		t.Fatal("new workspace ignored defaults")
	}
	state.flipPanelSide(sidePanelFiles)
	state.Click(hitSFTPClose)
	want, _ := state.deck.Context(workspace)
	second := state.newHostSession(state.hosts[1])
	if context, _ = state.deck.Context(state.deck.ActiveWorkspace()); !context.Open || second.ID == firstID {
		t.Fatal("manual presentation leaked into the next workspace")
	}
	state.activateWorkspace(workspace)
	first, _ = state.sessionByIDPointer(firstID)
	state.startConnection(first, first.host)
	if context, _ = state.deck.Context(workspace); context != want {
		t.Fatal("reconnect reapplied defaults")
	}
	openHostInSplit(t, state, state.hosts[1].ID, layoutcore.Horizontal)
	if context, _ = state.deck.Context(workspace); context != want {
		t.Fatal("splitting reapplied defaults")
	}
	local := state.createHostSessionWithConnection(localHost("Local"), "local", &fakeConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnected}}, "", nil)
	if !local.isLocal() {
		t.Fatal("test did not open a local terminal")
	}
	if context, _ = state.deck.Context(state.deck.ActiveWorkspace()); !context.Open {
		t.Fatal("local files did not use the same defaults")
	}
	unsupported := state.hosts[0]
	unsupported.Protocol = protocolTelnet
	state.createHostSessionWithConnection(unsupported, unsupported.Address, &fakeConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}}, "", nil)
	if context, _ = state.deck.Context(state.deck.ActiveWorkspace()); context.Open {
		t.Fatal("non-file-capable protocol auto-opened a panel")
	}
}

func TestSFTPToolbarButtonTogglesPanel(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	workspace := state.deck.ActiveWorkspace()
	context, ok := state.deck.Context(workspace)
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		t.Fatal("openTestSFTP did not leave the panel open")
	}

	// Clicking hitSFTPOpen while open toggles it closed.
	state.Click(hitSFTPOpen)
	context, ok = state.deck.Context(workspace)
	if !ok || context.Open {
		t.Fatalf("clicking hitSFTPOpen while open did not close the panel: %+v", context)
	}

	// Clicking hitSFTPOpen while closed toggles it open.
	state.Click(hitSFTPOpen)
	context, ok = state.deck.Context(workspace)
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		t.Fatalf("clicking hitSFTPOpen while closed did not reopen the panel: %+v", context)
	}
	if session.files == nil {
		t.Fatal("reopening the panel did not restore session.files")
	}
}

// Showing a folder from the terminal menu opens the panel, and a panel that is
// already up keeps the view the navigation runs on instead of toggling shut.
func TestShowInFilesKeepsAnOpenPanelOpen(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })
	state.showInFiles(session, "/home/test/docs/guide.md", sftpReveal{})
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	if context, _ := state.deck.Context(state.deck.ActiveWorkspace()); !context.Open || context.Kind != layoutcore.ContextSFTP {
		t.Fatalf("showing a folder closed the panel: %+v", context)
	}
}

func TestSFTPPanelDirectoryTreeToggleUpdatesEverySession(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	other := Session{ID: 9999, files: &sftpView{owner: state}}
	state.sessions = append(state.sessions, other)
	state.toggleSFTPDirectoryTree(session.files)
	for _, view := range []*sftpView{session.files, other.files} {
		if !view.directoryTree[0].enabled || !view.directoryTree[1].enabled {
			t.Fatal("the shared tree toggle did not enable every session")
		}
	}
	state.toggleSFTPDirectoryTree(session.files)
	for _, view := range []*sftpView{session.files, other.files} {
		if view.directoryTree[0].enabled || view.directoryTree[1].enabled {
			t.Fatal("the shared tree toggle did not disable every session")
		}
	}
}

func TestSFTPPanelRemembersResizedWidthAcrossWorkspacesAndRestores(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	divider, ok := hitByID(&canvas, hitContextDivider)
	if !ok {
		t.Fatal("context divider is missing")
	}
	pressX := divider.Bounds.X + divider.Bounds.Width/2
	// The divider follows the pointer from where it was pressed.
	dragX := pressX + 420 - state.panelExtent(sidePanelFiles, size)
	y := divider.Bounds.Y + divider.Bounds.Height/2
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, X: pressX, Y: y, Viewport: size})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, Captured: true, X: dragX, Y: y, Viewport: size})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Target: hitContextDivider, Captured: true, X: dragX, Y: y, Viewport: size})

	if state.sftpPanelWidth < 419 || state.sftpPanelWidth > 421 {
		t.Fatalf("state.sftpPanelWidth = %v, want ~420", state.sftpPanelWidth)
	}

	// Toggling the panel closed and open again in the same workspace remembers the width.
	state.Click(hitSFTPOpen)
	state.Click(hitSFTPOpen)
	context, _ := state.deck.Context(state.deck.ActiveWorkspace())
	if context.Width < 419 || context.Width > 421 {
		t.Fatalf("reopened panel width = %v, want ~420", context.Width)
	}

	// Opening a new workspace remembers the adjusted width.
	second := state.newHostSession(state.hosts[1])
	secondWorkspace := state.deck.ActiveWorkspace()
	secondContext, _ := state.deck.Context(secondWorkspace)
	if secondContext.Width < 419 || secondContext.Width > 421 {
		t.Fatalf("new workspace panel width = %v, want ~420 (session %v)", secondContext.Width, second.ID)
	}

	// Restoring the app remembers the adjusted width.
	restored := newTestState(t, state.options)
	if restored.sftpPanelWidth < 419 || restored.sftpPanelWidth > 421 {
		t.Fatalf("restored.sftpPanelWidth = %v, want ~420", restored.sftpPanelWidth)
	}
	third := restored.newHostSession(restored.hosts[0])
	thirdContext, _ := restored.deck.Context(restored.deck.ActiveWorkspace())
	if thirdContext.Width < 419 || thirdContext.Width > 421 {
		t.Fatalf("restored new workspace panel width = %v, want ~420 (session %v)", thirdContext.Width, third.ID)
	}
	_ = session
}

// openTwoDockedPanels opens two terminal tabs to the same host, each with its
// files panel showing the server's /home/test folder.
func openTwoDockedPanels(t *testing.T) (*State, *Session, *Session, layoutcore.WorkspaceID, *workbenchSFTPRemote) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	remote := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {
				workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_000, 0)},
				workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_100, 0)},
			},
		},
		files: map[string][]byte{"/home/test/notes.txt": []byte("hello world")},
	}
	var ids []uint32
	var first layoutcore.WorkspaceID
	for range 2 {
		session := state.newHostSession(state.hosts[0])
		if session == nil {
			t.Fatal("the tab was not created")
		}
		fake := world.conns[len(world.conns)-1]
		fake.mu.Lock()
		fake.sftp = remote
		fake.mu.Unlock()
		fake.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseConnected
			status.ServerVersion = "SSH-2.0-Test"
			status.Method = "password"
		})
		state.Wake()
		if len(ids) == 0 {
			first = state.deck.ActiveWorkspace()
		}
		ids = append(ids, session.ID)
		state.Click(hitSFTPOpen)
		waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 2 })
	}
	firstSession, ok := state.sessionByIDPointer(ids[0])
	if !ok {
		t.Fatal("the first tab lost its session")
	}
	secondSession, ok := state.sessionByIDPointer(ids[1])
	if !ok {
		t.Fatal("the second tab lost its session")
	}
	if firstSession.ID == secondSession.ID || state.activeSessionID != secondSession.ID {
		t.Fatal("the second tab did not come to the front")
	}
	t.Cleanup(func() {
		state.closeSFTP(firstSession)
		state.closeSFTP(secondSession)
	})
	return state, firstSession, secondSession, first, remote
}

// A terminal tab keeps its own files panel while another tab is in front. When
// it comes back, the rows it kept may name files the server deleted meanwhile;
// like window activation, the returning panel reads its folder again without
// moving the user's selection.
func TestSwitchingTerminalTabsRereadsTheReturningFilesPanel(t *testing.T) {
	state, first, second, firstWorkspace, remote := openTwoDockedPanels(t)
	view := first.files
	view.selectRow(0, 0)
	selected := view.rows[0].entry.Name

	remote.mu.Lock()
	remote.entries["/home/test"] = remote.entries["/home/test"][1:]
	remote.mu.Unlock()

	if state.activeSessionID != second.ID {
		t.Fatal("the second tab is not in front")
	}
	if !state.activateWorkspace(firstWorkspace) {
		t.Fatal("the first tab could not be activated")
	}
	waitSFTP(t, state, first, func(view *sftpView) bool { return !view.busy && len(view.rows) == 1 })
	if got := view.rows[0].entry.Name; got != selected {
		t.Fatalf("the returning tab shows %q, want %q", got, selected)
	}
	if !view.rows[0].selected {
		t.Fatal("rereading the folder lost the user's selection")
	}

	// A tab that is already in front has nothing newer to read.
	before := remote.readCount("/home/test")
	state.activateWorkspace(firstWorkspace)
	for range 4 {
		state.Wake()
	}
	if got := remote.readCount("/home/test"); got != before {
		t.Fatalf("activating the front tab reread the folder %d more times", got-before)
	}
}

// The rows under an open dialog belong to that dialog: switching back to the
// tab must not replace them while it is up.
func TestSwitchingToATerminalLeavesAnOpenFilesDialogInCharge(t *testing.T) {
	state, first, _, firstWorkspace, remote := openTwoDockedPanels(t)
	first.files.dialog = sftpDialogDelete
	before := remote.readCount("/home/test")
	if !state.activateWorkspace(firstWorkspace) {
		t.Fatal("the first tab could not be activated")
	}
	for range 4 {
		state.Wake()
	}
	if got := remote.readCount("/home/test"); got != before {
		t.Fatalf("a tab switch reread the folder under an open dialog: %d -> %d", before, got)
	}
	if len(first.files.rows) != 2 {
		t.Fatalf("a tab switch replaced the rows under an open dialog: %d rows", len(first.files.rows))
	}
}

// The panel can show this computer's files instead of the server's. Returning
// to the tab reads that side again too.
func TestSwitchingTerminalTabsRereadsTheLocalSideOfAPanel(t *testing.T) {
	state, first, _, firstWorkspace, _ := openTwoDockedPanels(t)
	view := first.files
	directory := t.TempDir()
	view.local = true
	view.lfolder.path = directory
	state.listLocal(view, directory)
	if len(view.lfolder.rows) != 0 {
		t.Fatalf("the local folder started with %d rows", len(view.lfolder.rows))
	}
	if err := os.WriteFile(filepath.Join(directory, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !state.activateWorkspace(firstWorkspace) {
		t.Fatal("the first tab could not be activated")
	}
	deadline := time.Now().Add(4 * time.Second)
	for len(view.lfolder.rows) == 0 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if len(view.lfolder.rows) != 1 || view.lfolder.rows[0].entry.Name != "new.txt" {
		t.Fatalf("the returning tab kept a stale local folder: %+v", view.lfolder.rows)
	}
}
