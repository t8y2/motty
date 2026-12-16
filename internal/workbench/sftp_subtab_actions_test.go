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

	// 1. tabDoubleClickRename: double-click opens in-place rename, Enter commits,
	// Escape cancels, outside click commits, blank restores default, persists.
	state.tabDoubleClick = tabDoubleClickRename
	paint()
	res := state.Pointer(gfx.PointerEvent{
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
	if w.closeConfirmTitleText() != state.messages.CloseLockedTabTitle {
		t.Fatalf("locked confirm title = %q, want %q", w.closeConfirmTitleText(), state.messages.CloseLockedTabTitle)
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
		w.invalidate()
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
