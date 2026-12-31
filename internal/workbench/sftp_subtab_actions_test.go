package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func TestSFTPSubtabDoubleClickFollowsGeneralSetting(t *testing.T) {
	state, _, w, localTab, remoteTab, remote, localDir := openSFTPWorkspaceFixture(t)
	viewport := gfx.Size{Width: 1280, Height: 800}

	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)
		return &canvas
	}

	// Prepare nested local and remote folders to verify Duplicate preserves directory.
	nestedLocal := filepath.Join(localDir, "nested")
	if err := os.MkdirAll(nestedLocal, 0o755); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, nestedLocal)
	remote.mu.Lock()
	remote.entries["/srv/logs"] = []os.FileInfo{}
	remote.mu.Unlock()
	w.navigateTab(remoteTab, "/srv/logs")
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.folder().path == nestedLocal && remoteTab.folder().path == "/srv/logs" && !remoteTab.view.busy
	})

	// The terminal-copy default keeps SFTP sub-tabs on their rename behavior.
	state.tabDoubleClick = tabDoubleClickFromString("")
	paint()
	res := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2,
		Target: sftpPaneSubtabHits[0].At(0),
	})
	if !res.Handled || !w.subtabInlineEditing(localTab.id) || len(w.panes[0].tabs) != 1 {
		t.Fatalf("default SFTP double-click did not rename: %+v", res)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSFTPSubtabInline})

	// 1. tabDoubleClickRename: double-click opens in-place rename, Enter commits,
	// Escape cancels, outside click commits, blank restores default, persists.
	state.tabDoubleClick = tabDoubleClickRename
	paint()
	res = state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 2,
		Target:     sftpPaneSubtabHits[0].At(0),
	})
	if !res.Handled || res.Focus != hitSFTPSubtabInline || !w.subtabInlineEditing(localTab.id) {
		t.Fatalf("double-click rename did not start inline edit: res=%+v editing=%v", res, w.subtabInlineEditing(localTab.id))
	}
	if state.SFTPTabInput(app.TextInputContext{ID: hitSFTPSubtabInline}) == nil {
		t.Fatal("SFTPTabInput did not expose inline rename editor")
	}
	if _, ok := paint().HitBounds(hitSFTPSubtabInline); !ok {
		t.Fatal("hitSFTPSubtabInline not painted while renaming sub-tab")
	}
	// While inline rename is active, SFTP file-list shortcuts (e.g. Ctrl+A) must
	// stay with the text editor, and Ctrl+W must not close the sub-tab.
	if sr := state.Shortcut(gfx.KeyEvent{Text: "a", Modifiers: gfx.ModifierControl, Target: hitSFTPSubtabInline}); sr.Handled {
		t.Fatalf("Ctrl+A leaked into SFTP file list while inline-renaming sub-tab: %+v", sr)
	}
	state.Shortcut(gfx.KeyEvent{Text: "w", Modifiers: gfx.ModifierControl, Target: hitSFTPSubtabInline})
	if !w.subtabInlineEditing(localTab.id) || localTab.closed {
		t.Fatal("inline rename was disrupted by shortcut")
	}
	// Replace selection and commit with Enter.
	app.TextEvent{Kind: app.TextInsert, Text: "Downloads"}.Apply(&w.subtabInline.editor)
	keyRes := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPSubtabInline})
	if !keyRes.Handled || w.subtabInlineActive() {
		t.Fatalf("Enter did not commit inline rename: res=%+v active=%v", keyRes, w.subtabInlineActive())
	}
	if localTab.title() != "Downloads" || localTab.customTitle != "Downloads" {
		t.Fatalf("renamed local tab title = %q (custom=%q), want Downloads", localTab.title(), localTab.customTitle)
	}

	// Single-clicking a sub-tab focuses it so F2 immediately starts rename,
	// and Escape cancels without altering the title.
	clickRes := state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 1,
		Target:     sftpPaneSubtabHits[0].At(0),
	})
	if !clickRes.Handled || clickRes.Focus != sftpPaneSubtabHits[0].At(0) {
		t.Fatalf("single-click on sub-tab did not focus sub-tab hit: %+v", clickRes)
	}
	state.Pointer(gfx.PointerEvent{
		Kind:   gfx.PointerUp,
		Button: gfx.PointerButtonPrimary,
		Target: sftpPaneSubtabHits[0].At(0),
	})
	f2Res := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: sftpPaneSubtabHits[0].At(0)})
	if !f2Res.Handled || !w.subtabInlineEditing(localTab.id) {
		t.Fatalf("F2 did not start inline rename: res=%+v", f2Res)
	}
	app.TextEvent{Kind: app.TextInsert, Text: "Discarded"}.Apply(&w.subtabInline.editor)
	escRes := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSFTPSubtabInline})
	if !escRes.Handled || w.subtabInlineActive() || localTab.title() != "Downloads" {
		t.Fatalf("Escape did not cancel inline rename: res=%+v title=%q", escRes, localTab.title())
	}

	// Verify persistence round-trip preserves customTitle.
	snap := state.savedSFTPWorkspace()
	if snap == nil || len(snap.Panes[0].Tabs) != 1 || snap.Panes[0].Tabs[0].Title != "Downloads" {
		t.Fatalf("savedSFTPWorkspace did not persist customTitle: %+v", snap)
	}
	restored := newTestState(t, freshOptions(t))
	restored.restoreSFTPWorkspace(snap)
	if got := restored.sftpWorkspace.panes[0].tabs[0].title(); got != "Downloads" {
		t.Fatalf("restored sub-tab title = %q, want Downloads", got)
	}

	// Clearing the name and clicking outside commits and restores the default label.
	w.beginSubtabInline(0, localTab.id)
	w.subtabInline.editor = *text.NewEditor("")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1, Target: sftpWindowList[0]})
	if w.subtabInlineActive() || localTab.customTitle != "" || localTab.title() != localTab.defaultTitle() {
		t.Fatalf("clearing name did not restore default title: active=%v custom=%q title=%q", w.subtabInlineActive(), localTab.customTitle, localTab.title())
	}

	// 2. tabDoubleClickDuplicate: duplicates local and remote tabs in-place,
	// preserving their current directories.
	state.tabDoubleClick = tabDoubleClickDuplicate
	state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 2,
		Target:     sftpPaneSubtabHits[0].At(0),
	})
	if len(w.panes[0].tabs) != 2 {
		t.Fatalf("left pane tab count after duplicate = %d, want 2", len(w.panes[0].tabs))
	}
	dupLocal := w.panes[0].tabs[1]
	waitSFTPWorkspace(t, state, func() bool {
		return dupLocal.folder().path == nestedLocal
	})
	if dupLocal.folder().path != nestedLocal {
		t.Fatalf("duplicated local tab path = %q, want %q", dupLocal.folder().path, nestedLocal)
	}

	state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 2,
		Target:     sftpPaneSubtabHits[1].At(0),
	})
	if len(w.panes[1].tabs) != 2 {
		t.Fatalf("right pane tab count after duplicate = %d, want 2", len(w.panes[1].tabs))
	}
	dupRemote := w.panes[1].tabs[1]
	waitSFTPWorkspace(t, state, func() bool {
		return dupRemote.ready() && !dupRemote.view.busy && dupRemote.folder().path == "/srv/logs"
	})
	if dupRemote.folder().path != "/srv/logs" {
		t.Fatalf("duplicated remote tab path = %q, want /srv/logs", dupRemote.folder().path)
	}

	// 3. tabDoubleClickNone: does nothing and does not arm drag.
	state.tabDoubleClick = tabDoubleClickNone
	state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 2,
		Target:     sftpPaneSubtabHits[0].At(1),
	})
	if len(w.panes[0].tabs) != 2 || w.subtabDrag.armed || w.subtabInlineActive() {
		t.Fatalf("tabDoubleClickNone had side effects: tabs=%d armed=%v inline=%v", len(w.panes[0].tabs), w.subtabDrag.armed, w.subtabInlineActive())
	}

	// 4. tabDoubleClickClose: closes the double-clicked tab.
	state.tabDoubleClick = tabDoubleClickClose
	state.Pointer(gfx.PointerEvent{
		Kind:       gfx.PointerDown,
		Button:     gfx.PointerButtonPrimary,
		ClickCount: 2,
		Target:     sftpPaneSubtabHits[0].At(1),
	})
	if len(w.panes[0].tabs) != 1 || w.panes[0].tabs[0].id != localTab.id {
		t.Fatalf("tabDoubleClickClose left %d tabs, want 1", len(w.panes[0].tabs))
	}
}

func TestSFTPSubtabMiddleClickLockAndBatchClose(t *testing.T) {
	state, _, w, localA, remoteTab, _, localDir := openSFTPWorkspaceFixture(t)
	localB := w.openLocalTab(0, localDir, false)
	localC := w.openLocalTab(0, localDir, false)
	localD := w.openLocalTab(0, localDir, false)
	if len(w.panes[0].tabs) != 4 {
		t.Fatalf("initial left tabs = %d, want 4", len(w.panes[0].tabs))
	}

	// Lock localB and verify persistence.
	w.toggleSubtabLocked(0, localB.id)
	if !localB.locked {
		t.Fatal("toggleSubtabLocked did not lock localB")
	}
	snap := state.savedSFTPWorkspace()
	if !snap.Panes[0].Tabs[1].Locked {
		t.Fatal("savedSFTPWorkspace did not persist locked flag")
	}
	restored := newTestState(t, freshOptions(t))
	restored.restoreSFTPWorkspace(snap)
	if !restored.sftpWorkspace.panes[0].tabs[1].locked {
		t.Fatal("restoreSFTPWorkspace did not restore locked flag")
	}

	// Middle-clicking a locked tab asks for confirmation instead of closing.
	state.Pointer(gfx.PointerEvent{
		Kind:   gfx.PointerDown,
		Button: gfx.PointerButtonMiddle,
		Target: sftpPaneSubtabHits[0].At(1),
	})
	if !w.closeConfirm || len(w.panes[0].tabs) != 4 {
		t.Fatalf("middle-clicking locked tab did not prompt: confirm=%v tabs=%d", w.closeConfirm, len(w.panes[0].tabs))
	}
	if w.closeConfirmTitleText() != state.messages.SFTPWindow.CloseLockedPaneTabTitle {
		t.Fatalf("locked confirm title = %q, want %q", w.closeConfirmTitleText(), state.messages.SFTPWindow.CloseLockedPaneTabTitle)
	}
	w.click(hitSFTPWindowCloseCancel)
	if w.closeConfirm || len(w.panes[0].tabs) != 4 {
		t.Fatalf("canceling locked close failed: confirm=%v tabs=%d", w.closeConfirm, len(w.panes[0].tabs))
	}

	// Middle-clicking an unlocked tab in the overflow menu closes it directly.
	state.Pointer(gfx.PointerEvent{
		Kind:   gfx.PointerDown,
		Button: gfx.PointerButtonMiddle,
		Target: sftpPaneSubtabMenuHits[0].At(3), // localD
	})
	if len(w.panes[0].tabs) != 3 || !localD.closed {
		t.Fatalf("middle-click on overflow menu did not close localD: tabs=%d closed=%v", len(w.panes[0].tabs), localD.closed)
	}

	// Batch "Close tabs to the right" of localA skips locked localB and prompts
	// once when unlocked localC has active work.
	localC.view.extracting = true
	w.requestCloseSubtabBatch(0, localA.id, true)
	if !w.closeConfirm || len(w.panes[0].tabs) != 3 {
		t.Fatalf("batch close with active work did not prompt: confirm=%v tabs=%d", w.closeConfirm, len(w.panes[0].tabs))
	}
	w.click(hitSFTPWindowCloseConfirm)
	if w.closeConfirm || len(w.panes[0].tabs) != 2 || localB.closed || !localC.closed {
		t.Fatalf("confirming batch close right failed: confirm=%v tabs=%d localB.closed=%v localC.closed=%v",
			w.closeConfirm, len(w.panes[0].tabs), localB.closed, localC.closed)
	}

	// Batch "Close other tabs" from localB closes unlocked localA (no active work).
	w.requestCloseSubtabBatch(0, localB.id, false)
	if w.closeConfirm || len(w.panes[0].tabs) != 1 || w.panes[0].tabs[0].id != localB.id || !localA.closed {
		t.Fatalf("batch close others failed: confirm=%v tabs=%d localA.closed=%v", w.closeConfirm, len(w.panes[0].tabs), localA.closed)
	}

	// Unlock localB, turn off default top-bar visibility, close remaining tabs
	// via middle-click, and verify the top-bar File transfer tab hides.
	state.sftpPinnedTab = false
	w.toggleSubtabLocked(0, localB.id)
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: sftpPaneSubtabHits[0].At(0)})
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, Target: sftpPaneSubtabHits[1].At(0)})
	if !remoteTab.closed || state.pinnedSFTPCount() != 0 || state.pinnedSFTPTabVisible() || state.activeSection != sectionTerminal {
		t.Fatalf("closing all tabs did not hide top-bar tab: count=%d visible=%v section=%v",
			state.pinnedSFTPCount(), state.pinnedSFTPTabVisible(), state.activeSection)
	}
}

func TestSFTPSubtabContextMenuActions(t *testing.T) {
	state, source, w, localTab, remoteTab, _, _ := openSFTPWorkspaceFixture(t)

	var copied string
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}

	// Attach a saved host record to remoteTab so Edit Host is offered.
	savedHost := Host{ID: 515, CatalogID: "ctx-515", Label: "prod-api", Protocol: protocolSSH, Address: "10.0.5.15", Port: 22, User: "ops"}
	state.hosts = append(state.hosts, savedHost)
	remoteTab.hostID = savedHost.ID
	remoteTab.session.HostID = savedHost.ID
	remoteTab.session.host = savedHost
	remoteTab.session.Title = savedHost.Label

	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty SFTP Subtab Context Menu", Width: 1280, Height: 800, Tree: Tree(),
		Invalidator: &invalidator,
		Paint:       state.Paint, OnWake: state.Wake, OnPointer: state.Pointer,
		OnKey: state.Key, OnShortcut: state.Shortcut,
		OnScroll: state.Scroll, OnFileDrop: state.FileDrop, TextInput: state.SFTPTabInput,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	state.options.Invalidate = invalidator.Invalidate

	pump := func() {
		t.Helper()
		invalidator.Invalidate()
		if err := view.Driver().Pump(); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	pump()

	// Right-click local sub-tab: opens menu with local actions and without remote-only items.
	localHit, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpPaneSubtabHits[0].At(0))
	if !ok {
		t.Fatal("local sub-tab hit missing")
	}
	if err := view.Driver().Press(localHit.Bounds.X+localHit.Bounds.Width/2, localHit.Bounds.Y+localHit.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Release(localHit.Bounds.X+localHit.Bounds.Width/2, localHit.Bounds.Y+localHit.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	pump()
	if !w.subtabContextMenu.open || w.subtabContextMenu.tabID != localTab.id {
		t.Fatalf("right-click on local sub-tab did not open context menu: menu=%+v", w.subtabContextMenu)
	}
	if _, ok := snapshotMenuHit(view, state.messages.SFTPWindow.CopyCurrentPath); !ok {
		t.Fatal("local sub-tab context menu missing Copy Current Path")
	}
	if _, ok := snapshotMenuHit(view, state.messages.SFTPWindow.OpenInTerminal); ok {
		t.Fatal("local sub-tab context menu unexpectedly offered Open in Terminal")
	}

	// Click the painted Copy Current Path menu item through Viva's real pointer pipeline.
	dualClickMenuLabel(t, view, state.messages.SFTPWindow.CopyCurrentPath)
	pump()
	if w.subtabContextMenu.open || copied != localTab.currentDirectory() {
		t.Fatalf("copy path failed: open=%v copied=%q want=%q", w.subtabContextMenu.open, copied, localTab.currentDirectory())
	}

	// Move local tab to opposite (right) pane via painted context menu item.
	w.openSubtabContextMenu(0, localTab.id, gfx.Point{X: 120, Y: 60})
	pump()
	dualClickMenuLabel(t, view, state.messages.SFTPWindow.MovePaneTabRight)
	pump()
	if len(w.panes[0].tabs) != 0 || len(w.panes[1].tabs) != 2 {
		t.Fatalf("move to other pane failed: left=%d right=%d", len(w.panes[0].tabs), len(w.panes[1].tabs))
	}

	// Right-click remote sub-tab: offers remote actions (Open in Terminal, Copy Host, Edit Host).
	w.openSubtabContextMenu(1, remoteTab.id, gfx.Point{X: 700, Y: 60})
	pump()
	for _, label := range []string{
		state.messages.SFTPWindow.OpenInTerminal,
		state.messages.CopyHostAddress,
		state.messages.CopyConnectionName,
		state.messages.EditHostTitle,
	} {
		if _, ok := snapshotMenuHit(view, label); !ok {
			t.Fatalf("remote sub-tab context menu missing item %q", label)
		}
	}

	// Copy host address.
	dualClickMenuLabel(t, view, state.messages.CopyHostAddress)
	pump()
	if copied != "10.0.5.15" {
		t.Fatalf("copied host address = %q, want 10.0.5.15", copied)
	}

	// Open in terminal jumps back to the live source terminal workspace.
	w.openSubtabContextMenu(1, remoteTab.id, gfx.Point{X: 700, Y: 60})
	pump()
	dualClickMenuLabel(t, view, state.messages.SFTPWindow.OpenInTerminal)
	pump()
	if state.activeSection != sectionTerminal || state.activeSessionID != source.ID {
		t.Fatalf("open in terminal did not switch to source session: section=%v activeSession=%d want=%d",
			state.activeSection, state.activeSessionID, source.ID)
	}

	// Pending remote tab offers Connect action in context menu.
	state.setActiveSection(sectionSFTP)
	dialed := 0
	state.options.Dial = func(sshconn.Config) Connection {
		dialed++
		return &fakeConn{}
	}
	pendingTab := w.newRemotePaneTab(0, Session{ID: 999, HostID: savedHost.ID, Title: savedHost.Label, host: savedHost, phase: sshconn.PhaseClosed}, true, 0, "/tmp")
	pendingTab.pendingConnect = true
	pendingTab.view.busy = false
	w.panes[0].tabs = []*sftpPaneTab{pendingTab}
	w.panes[0].activeTabID = pendingTab.id
	w.panes[0].mode = sftpPaneTabs
	w.openSubtabContextMenu(0, pendingTab.id, gfx.Point{X: 120, Y: 60})
	pump()
	if _, ok := snapshotMenuHit(view, state.messages.SFTPWindow.ConnectNow); !ok {
		t.Fatal("pending remote sub-tab context menu missing Connect action")
	}
	dualClickMenuLabel(t, view, state.messages.SFTPWindow.ConnectNow)
	pump()
	if pendingTab.pendingConnect || dialed != 1 {
		t.Fatalf("Connect action did not dial pending tab: pending=%v dialed=%d", pendingTab.pendingConnect, dialed)
	}

	// Edit host opens the host edit dialog.
	w.openSubtabContextMenu(1, remoteTab.id, gfx.Point{X: 700, Y: 60})
	pump()
	dualClickMenuLabel(t, view, state.messages.EditHostTitle)
	pump()
	if state.modal == modalNone {
		t.Fatal("Edit host from sub-tab context menu did not open host modal")
	}
}

func TestSFTPSubtabReviewRegressions(t *testing.T) {
	t.Run("CloseConfirmBlocksCtrlWAndOwnsEscape", func(t *testing.T) {
		state, _, w, localA, _, _, localDir := openSFTPWorkspaceFixture(t)
		localB := w.openLocalTab(0, localDir, false)
		localC := w.openLocalTab(0, localDir, false)
		localB.view.extracting = true
		w.selectPaneTab(0, localA.id)

		// Open batch close confirmation from localC (targets: localA + busy localB).
		w.requestCloseSubtabBatch(0, localC.id, false)
		if !w.closeConfirm || w.closeConfirmDesc == "" {
			t.Fatal("expected batch close confirmation dialog")
		}
		origDesc := w.closeConfirmDesc

		// Ctrl+W while closeConfirm is open must not close localA or overwrite batch confirm.
		state.Shortcut(gfx.KeyEvent{Text: "w", Modifiers: gfx.ModifierControl, Target: sftpWindowList[0]})
		if !w.closeConfirm || w.closeConfirmDesc != origDesc || localA.closed || localB.closed {
			t.Fatalf("Ctrl+W bypassed closeConfirm: confirm=%v desc=%q localA.closed=%v localB.closed=%v",
				w.closeConfirm, w.closeConfirmDesc, localA.closed, localB.closed)
		}

		// Confirming closes the full batch (both localA and localB).
		w.click(hitSFTPWindowCloseConfirm)
		if w.closeConfirm || !localA.closed || !localB.closed || len(w.panes[0].tabs) != 1 || w.panes[0].tabs[0].id != localC.id {
			t.Fatalf("batch confirm did not close full batch: confirm=%v localA=%v localB=%v remaining=%d",
				w.closeConfirm, localA.closed, localB.closed, len(w.panes[0].tabs))
		}

		// confirmSFTPWindows clears active inline rename / context menu and Escape
		// immediately dismisses the dialog on the first press without committing draft.
		localD := w.openLocalTab(0, localDir, false)
		localD.view.extracting = true
		w.beginSubtabInline(0, localC.id)
		app.TextEvent{Kind: app.TextInsert, Text: "Uncommitted"}.Apply(&w.subtabInline.editor)
		if !state.confirmSFTPWindows(func() {}) {
			t.Fatal("confirmSFTPWindows did not open confirmation for busy tab")
		}
		if w.subtabInlineActive() || w.subtabContextMenu.open {
			t.Fatalf("confirmSFTPWindows left transient UI alive: inline=%v menu=%v", w.subtabInlineActive(), w.subtabContextMenu.open)
		}
		// Clicking dialog cancel via pointer must not commit the discarded inline draft.
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitSFTPWindowCloseCancel})
		if localC.customTitle != "" {
			t.Fatalf("stale inline draft was committed on dialog pointer: customTitle=%q", localC.customTitle)
		}
		// Escape dismisses closeConfirm on the first keystroke.
		escRes := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSFTPWindowCloseCancel})
		if !escRes.Handled || w.closeConfirm {
			t.Fatalf("first Escape did not dismiss closeConfirm: res=%+v confirm=%v", escRes, w.closeConfirm)
		}
	})

	t.Run("RenameBackgroundPendingTabDoesNotActivateOrConnect", func(t *testing.T) {
		state, _, w, localTab, _, _, _ := openSFTPWorkspaceFixture(t)
		dialed := 0
		state.options.Dial = func(sshconn.Config) Connection {
			dialed++
			return &fakeConn{}
		}
		host := Host{ID: 616, CatalogID: "bg-616", Label: "staging-db", Protocol: protocolSSH, Address: "10.0.6.16", Port: 22, User: "root"}
		pending := w.newRemotePaneTab(0, Session{ID: 9616, HostID: host.ID, Title: host.Label, host: host, phase: sshconn.PhaseClosed}, true, 0, "/var/log")
		pending.pendingConnect = true
		pending.view.busy = false
		w.panes[0].tabs = append(w.panes[0].tabs, pending)
		w.panes[0].activeTabID = localTab.id
		w.panes[0].mode = sftpPaneTabs

		// Start inline rename on background pending tab via context menu action.
		w.openSubtabContextMenu(0, pending.id, gfx.Point{X: 200, Y: 60})
		w.click(hitSFTPSubtabMenuRename)
		if !w.subtabInlineEditing(pending.id) {
			t.Fatal("rename did not start on background pending tab")
		}
		if w.panes[0].activeTabID != localTab.id || !pending.pendingConnect || dialed != 0 {
			t.Fatalf("renaming background pending tab activated or connected it: active=%d pending=%v dialed=%d",
				w.panes[0].activeTabID, pending.pendingConnect, dialed)
		}

		// Commit rename: still stays background and unconnected.
		app.TextEvent{Kind: app.TextInsert, Text: "Staging Logs"}.Apply(&w.subtabInline.editor)
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPSubtabInline})
		if pending.title() != "Staging Logs" || w.panes[0].activeTabID != localTab.id || !pending.pendingConnect || dialed != 0 {
			t.Fatalf("committing background rename had unintended side effects: title=%q active=%d pending=%v dialed=%d",
				pending.title(), w.panes[0].activeTabID, pending.pendingConnect, dialed)
		}
	})

	t.Run("DragReorderAndCrossPaneMoveUpdateFocusForF2", func(t *testing.T) {
		state, _, w, localA, _, _, localDir := openSFTPWorkspaceFixture(t)
		localB := w.openLocalTab(0, localDir, false)
		viewport := gfx.Size{Width: 1280, Height: 800}
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)

		boundsA, okA := canvas.HitBounds(sftpPaneSubtabHits[0].At(0))
		boundsB, okB := canvas.HitBounds(sftpPaneSubtabHits[0].At(1))
		if !okA || !okB {
			t.Fatalf("missing sub-tab bounds: okA=%v okB=%v", okA, okB)
		}

		// Drag localA (index 0) past localB (index 1) within pane 0.
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
			X: boundsA.X + boundsA.Width/2, Y: boundsA.Y + boundsA.Height/2,
			Target: sftpPaneSubtabHits[0].At(0),
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: boundsB.X + boundsB.Width, Y: boundsB.Y + boundsB.Height/2,
		})
		upRes := state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: boundsB.X + boundsB.Width, Y: boundsB.Y + boundsB.Height/2,
		})
		if w.panes[0].tabs[0].id != localB.id || w.panes[0].tabs[1].id != localA.id {
			t.Fatalf("same-pane reorder did not swap localA and localB")
		}
		if upRes.Focus != sftpPaneSubtabHits[0].At(1) {
			t.Fatalf("same-pane drag release focus = %v, want index 1 (%v)", upRes.Focus, sftpPaneSubtabHits[0].At(1))
		}
		f2Res := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: upRes.Focus})
		if !f2Res.Handled || !w.subtabInlineEditing(localA.id) {
			t.Fatalf("F2 after reorder renamed wrong tab: res=%+v editingTabID=%d want=%d", f2Res, w.subtabInline.tabID, localA.id)
		}
		w.cancelSubtabInline()

		// Now drag localA across to pane 1 and verify focus follows to pane 1's new index.
		state.Paint(&canvas, viewport)
		boundsA2, _ := canvas.HitBounds(sftpPaneSubtabHits[0].At(1))
		rightRect := w.paneScreenRect(1)
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
			X: boundsA2.X + boundsA2.Width/2, Y: boundsA2.Y + boundsA2.Height/2,
			Target: sftpPaneSubtabHits[0].At(1),
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: rightRect.X + rightRect.Width/2, Y: rightRect.Y + 12,
		})
		crossUp := state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: rightRect.X + rightRect.Width/2, Y: rightRect.Y + 12,
		})
		wantCrossHit := w.subtabHitFor(localA.id)
		if crossUp.Focus != wantCrossHit || wantCrossHit.IsZero() {
			t.Fatalf("cross-pane drag release focus = %v, want %v", crossUp.Focus, wantCrossHit)
		}
		f2Cross := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: crossUp.Focus})
		if !f2Cross.Handled || !w.subtabInlineEditing(localA.id) {
			t.Fatalf("F2 after cross-pane move renamed wrong tab: res=%+v editingTabID=%d want=%d", f2Cross, w.subtabInline.tabID, localA.id)
		}
	})

	t.Run("OpenInTerminalTargetsExactSplitPane", func(t *testing.T) {
		state, sourceA, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		ws, paneA, ok := state.deck.PaneForSession(layoutcore.SessionID(sourceA.ID))
		if !ok {
			t.Fatal("sourceA missing from workspace deck")
		}
		// Add a second live session in a split pane of the same workspace while keeping paneA active.
		hostB := Host{ID: 717, CatalogID: "split-717", Label: "split-b", Protocol: protocolSSH, Address: "10.0.7.17", Port: 22, User: "ops"}
		sessionB := Session{
			ID:      state.nextSessionID,
			HostID:  hostB.ID,
			Title:   hostB.Label,
			Address: state.sessionAddress(hostB),
			host:    hostB,
			conn:    &fakeConn{},
			phase:   sshconn.PhaseConnected,
		}
		state.nextSessionID++
		state.sessions = append(state.sessions, sessionB)
		paneB, err := state.deck.Split(ws, paneA, layoutcore.Horizontal)
		if err != nil {
			t.Fatalf("failed to split workspace pane: %v", err)
		}
		if err := state.deck.Bind(ws, paneB, layoutcore.SessionID(sessionB.ID)); err != nil {
			t.Fatalf("failed to bind sessionB to split pane: %v", err)
		}
		state.activatePane(ws, paneA)
		state.setActiveSection(sectionSFTP)

		liveB, _ := state.sessionByIDPointer(sessionB.ID)
		tabB := w.openRemoteTabFromSessionAt(1, liveB, "/opt", true, false, false)
		w.openSubtabInTerminal(tabB)
		if state.activeSection != sectionTerminal || state.deck.ActivePane(ws) != paneB || state.activeSessionID != sessionB.ID {
			t.Fatalf("openSubtabInTerminal targeted wrong pane: section=%v activePane=%v want=%v activeSession=%d want=%d",
				state.activeSection, state.deck.ActivePane(ws), paneB, state.activeSessionID, sessionB.ID)
		}
	})

	t.Run("LeaveSFTPSectionClearsTransientUIAndBatchCloseDoesNotWakePending", func(t *testing.T) {
		state, _, w, localA, _, _, localDir := openSFTPWorkspaceFixture(t)
		w.openSubtabContextMenu(0, localA.id, gfx.Point{X: 100, Y: 60})
		state.setActiveSection(sectionTerminal)
		if w.subtabContextMenu.open {
			t.Fatal("subtabContextMenu survived section switch")
		}
		state.setActiveSection(sectionSFTP)
		w.beginSubtabInline(0, localA.id)
		app.TextEvent{Kind: app.TextInsert, Text: "SavedOnLeave"}.Apply(&w.subtabInline.editor)
		state.setActiveSection(sectionTerminal)
		if w.subtabInlineActive() || localA.title() != "SavedOnLeave" {
			t.Fatalf("leaving SFTP section did not settle inline rename: active=%v title=%q", w.subtabInlineActive(), localA.title())
		}

		// Batch close with active localA + pendingConnect tab + anchor localC must not dial pendingTab.
		state.setActiveSection(sectionSFTP)
		dialed := 0
		state.options.Dial = func(sshconn.Config) Connection {
			dialed++
			return &fakeConn{}
		}
		host := Host{ID: 818, CatalogID: "batch-818", Label: "batch-pending", Protocol: protocolSSH, Address: "10.0.8.18", Port: 22, User: "root"}
		pendingTarget := w.newRemotePaneTab(0, Session{ID: 9818, HostID: host.ID, Title: host.Label, host: host, phase: sshconn.PhaseClosed}, true, 0, "/tmp")
		pendingTarget.pendingConnect = true
		pendingTarget.view.busy = false
		w.panes[0].tabs = append(w.panes[0].tabs, pendingTarget)
		anchor := w.openLocalTab(0, localDir, false)
		w.panes[0].activeTabID = localA.id

		w.requestCloseSubtabBatch(0, anchor.id, false)
		if dialed != 0 || !localA.closed || !pendingTarget.closed || len(w.panes[0].tabs) != 1 || w.panes[0].tabs[0].id != anchor.id {
			t.Fatalf("batch close woke pending target or failed: dialed=%d localA=%v pending=%v remaining=%d",
				dialed, localA.closed, pendingTarget.closed, len(w.panes[0].tabs))
		}
	})

	t.Run("LinkOriginTabKeepsCredentialOriginOnDuplicateAndContextMenu", func(t *testing.T) {
		state, source, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
		savedHost := Host{
			ID: 919, CatalogID: "link-saved-919", Label: "saved-prod",
			Protocol: protocolSSH, Address: "10.0.9.19", Port: 22, User: "ops",
		}
		state.hosts = append(state.hosts, savedHost)
		// Attach savedHost to the live origin-0 terminal session so an origin-0
		// lookup would borrow it if linkOrigin were lost.
		source.HostID = savedHost.ID
		source.host = savedHost

		linkHost := savedHost
		linkHost.Label = "onetime-link"
		linkHost.linkPassword = "link-only-password"
		linkHost.linkOrigin = 42

		var dialedConfigs []sshconn.Config
		state.options.Dial = func(cfg sshconn.Config) Connection {
			dialedConfigs = append(dialedConfigs, cfg)
			return &fakeConn{}
		}

		linkTab := w.newRemotePaneTab(1, Session{
			ID: 9919, HostID: savedHost.ID, Title: linkHost.Label, host: linkHost,
			phase: sshconn.PhaseConnected,
		}, true, 0, "/srv/link")
		linkTab.view.busy = false
		w.panes[1].tabs = append(w.panes[1].tabs, linkTab)
		w.panes[1].activeTabID = linkTab.id

		// Context menu must NOT show Edit Host for a link-origin tab (no dead no-op item).
		w.openSubtabContextMenu(1, linkTab.id, gfx.Point{X: 700, Y: 60})
		var menuCanvas gfx.Canvas
		state.Paint(&menuCanvas, gfx.Size{Width: 1280, Height: 800})
		if _, ok := hitByLabelRole(&menuCanvas, state.messages.EditHostTitle, gfx.RoleMenuItem); ok {
			t.Fatal("link-origin sub-tab context menu unexpectedly showed Edit Host")
		}
		w.closeSubtabContextMenu()

		// Duplicating must NOT borrow origin-0 session and MUST dial with the link's own credentials/origin.
		dup := w.duplicatePaneTab(1, linkTab.id)
		if dup == nil {
			t.Fatal("duplicatePaneTab returned nil for link-origin tab")
		}
		if !dup.ownsConnection || dup.sourceSessionID != 0 || dup.session.host.linkOrigin != 42 || dup.session.host.linkPassword != "link-only-password" {
			t.Fatalf("duplicated link-origin tab lost isolation: owns=%v sourceSession=%d linkOrigin=%d linkPassword=%q",
				dup.ownsConnection, dup.sourceSessionID, dup.session.host.linkOrigin, dup.session.host.linkPassword)
		}
		if len(dialedConfigs) != 1 {
			t.Fatalf("duplicated link-origin tab dialed %d times, want 1", len(dialedConfigs))
		}
	})

	t.Run("DragCancelViaPointerExitAndSecondaryButtonUpdatesFocus", func(t *testing.T) {
		state, _, w, localA, _, _, localDir := openSFTPWorkspaceFixture(t)
		localB := w.openLocalTab(0, localDir, false)
		viewport := gfx.Size{Width: 1280, Height: 800}
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)

		boundsA, _ := canvas.HitBounds(sftpPaneSubtabHits[0].At(0))
		boundsB, _ := canvas.HitBounds(sftpPaneSubtabHits[0].At(1))

		// Live-reorder localA past localB, then cancel drag via PointerExit without capture.
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
			X: boundsA.X + boundsA.Width/2, Y: boundsA.Y + boundsA.Height/2,
			Target: sftpPaneSubtabHits[0].At(0),
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: boundsB.X + boundsB.Width, Y: boundsB.Y + boundsB.Height/2,
		})
		exitRes := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerExit, Captured: false})
		if w.panes[0].tabs[1].id != localA.id || exitRes.Focus != sftpPaneSubtabHits[0].At(1) {
			t.Fatalf("PointerExit drag cancel left stale focus: tab1=%d want=%d focus=%v",
				w.panes[0].tabs[1].id, localA.id, exitRes.Focus)
		}
		if f2Res := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: exitRes.Focus}); !f2Res.Handled || !w.subtabInlineEditing(localA.id) {
			t.Fatalf("F2 after PointerExit cancel renamed wrong tab: res=%+v editing=%d want=%d", f2Res, w.subtabInline.tabID, localA.id)
		}
		w.cancelSubtabInline()

		// Live-reorder localA back to index 0, then cancel via secondary button press.
		state.Paint(&canvas, viewport)
		boundsB0, _ := canvas.HitBounds(sftpPaneSubtabHits[0].At(0))
		boundsA1, _ := canvas.HitBounds(sftpPaneSubtabHits[0].At(1))
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
			X: boundsA1.X + boundsA1.Width/2, Y: boundsA1.Y + boundsA1.Height/2,
			Target: sftpPaneSubtabHits[0].At(1),
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: boundsB0.X, Y: boundsB0.Y + boundsB0.Height/2,
		})
		secRes := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary})
		if w.panes[0].tabs[0].id != localA.id || secRes.Focus != sftpPaneSubtabHits[0].At(0) {
			t.Fatalf("secondary-button drag cancel left stale focus: tab0=%d want=%d focus=%v (localB=%d)",
				w.panes[0].tabs[0].id, localA.id, secRes.Focus, localB.id)
		}
		if f2Res := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: secRes.Focus}); !f2Res.Handled || !w.subtabInlineEditing(localA.id) {
			t.Fatalf("F2 after secondary-button cancel renamed wrong tab: res=%+v editing=%d want=%d", f2Res, w.subtabInline.tabID, localA.id)
		}
	})
}

func TestSFTPDetachedWorkspaceClearsTransientUI(t *testing.T) {
	t.Run("dock clears inline rename and context menu", func(t *testing.T) {
		state, _, w, localTab, _, _, _ := openSFTPWorkspaceFixture(t)
		w.detached = true
		if !w.beginSubtabInline(0, localTab.id) {
			t.Fatal("beginSubtabInline failed")
		}
		if !w.subtabInlineActive() || !w.localListBlocked() {
			t.Fatalf("expected active inline rename to block list: active=%v blocked=%v", w.subtabInlineActive(), w.localListBlocked())
		}
		state.dockSFTPWorkspaceToMain(false)
		if w.subtabInlineActive() || w.localListBlocked() {
			t.Fatalf("docking left inline rename active: active=%v blocked=%v", w.subtabInlineActive(), w.localListBlocked())
		}

		w.detached = true
		w.openSubtabContextMenu(0, localTab.id, gfx.Point{X: 120, Y: 60})
		if !w.subtabContextMenu.open {
			t.Fatal("openSubtabContextMenu did not open menu")
		}
		state.dockSFTPWorkspaceToMain(false)
		if w.subtabContextMenu.open {
			t.Fatal("docking left sub-tab context menu open")
		}
	})

	t.Run("detached close request clears transient UI before confirmation", func(t *testing.T) {
		_, _, w, localA, _, _, localDir := openSFTPWorkspaceFixture(t)
		localB := w.openLocalTab(0, localDir, false)
		localB.view.extracting = true
		w.detached = true
		if !w.beginSubtabInline(0, localA.id) {
			t.Fatal("beginSubtabInline failed")
		}
		w.closeConfirmTitle = "stale title"
		w.closeConfirmDesc = "stale description"
		w.closeConfirmAction = "stale action"

		allowCalled := false
		w.requestDetachedClose(func() { allowCalled = true })
		if !w.closeConfirm || allowCalled {
			t.Fatalf("close request did not wait for confirmation: confirm=%v allow=%v", w.closeConfirm, allowCalled)
		}
		if w.subtabInlineActive() {
			t.Fatal("detached close confirmation left inline rename active")
		}
		if w.closeConfirmTitle != "" || w.closeConfirmDesc != "" || w.closeConfirmAction != "" {
			t.Fatalf("detached close confirmation kept stale copy: title=%q desc=%q action=%q",
				w.closeConfirmTitle, w.closeConfirmDesc, w.closeConfirmAction)
		}

		w.click(hitSFTPWindowCloseCancel)
		if w.closeConfirm || w.subtabInlineActive() || w.localListBlocked() {
			t.Fatalf("canceling detached close left transient UI behind: confirm=%v inline=%v blocked=%v",
				w.closeConfirm, w.subtabInlineActive(), w.localListBlocked())
		}
	})

	t.Run("host window close clears transient UI", func(t *testing.T) {
		_, _, w, localTab, _, _, _ := openSFTPWorkspaceFixture(t)
		w.detached = true
		if !w.beginSubtabInline(0, localTab.id) {
			t.Fatal("beginSubtabInline failed")
		}
		w.subtabContextMenu = sftpSubtabContextMenu{open: true, side: 0, tabID: localTab.id, at: gfx.Point{X: 120, Y: 60}}
		w.onDetachedClosed()
		if w.detached || w.subtabInlineActive() || w.subtabContextMenu.open {
			t.Fatalf("onDetachedClosed left transient state: detached=%v inline=%v menu=%v",
				w.detached, w.subtabInlineActive(), w.subtabContextMenu.open)
		}
	})
}

func TestSFTPDetachedCloseDiscardsOnlyIdleUnlockedTabs(t *testing.T) {
	state, _, w, local, remote, _, _ := openSFTPWorkspaceFixture(t)
	w.detached = true
	cfg := w.detachedConfig(1100, 720, nil)
	allowed := 0
	closeWindow := func() { cfg.OnCloseRequest(func() { allowed++ }) }
	expectQuestion := func() {
		t.Helper()
		closeWindow()
		if !w.closeConfirm || allowed != 0 {
			t.Fatal("window closed without confirming")
		}
		w.click(hitSFTPWindowCloseCancel)
		if w.totalTabCount() != 2 || allowed != 0 {
			t.Fatal("cancel did not keep both tabs")
		}
	}

	state.keepWindows = keepWindowsAsk
	expectQuestion()
	state.keepWindows = keepWindowsNever
	remote.locked = true
	expectQuestion()
	remote.locked = false
	local.view.extracting = true
	expectQuestion()
	local.view.extracting = false
	local.view.localBusy = true
	expectQuestion()
	local.view.localBusy = false
	remote.view.deleteTotal = 2
	expectQuestion()
	remote.view.deleteTotal = 0
	closeWindow()
	if allowed != 1 || w.closeConfirm || w.totalTabCount() != 0 {
		t.Fatalf("idle close: allowed=%d confirm=%v tabs=%d", allowed, w.closeConfirm, w.totalTabCount())
	}
}
