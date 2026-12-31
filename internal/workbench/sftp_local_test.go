package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	layoutcore "motty/internal/workspace"
)

func localFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "photos"), 0o755)
	os.WriteFile(filepath.Join(dir, "photos", "a.jpg"), []byte("jpg"), 0o644)
	os.WriteFile(filepath.Join(dir, "report.txt"), []byte("local report"), 0o644)
	os.WriteFile(filepath.Join(dir, "Zeta.txt"), []byte("z"), 0o644)
	return dir
}

func openLocalPane(t *testing.T, state *State, session *Session, dir string) *sftpView {
	t.Helper()
	view := session.files
	view.lfolder.path = dir
	state.Click(hitSFTPPaneToggle)
	if !view.local || view.lfolder.path != dir {
		t.Fatalf("local %v path %q", view.local, view.lfolder.path)
	}
	return view
}

func clickSFTPLocalRow(t *testing.T, state *State, view *sftpView, name string) {
	t.Helper()
	for index := range view.lfolder.rows {
		if view.lfolder.rows[index].entry.Name == name {
			state.Click(hitSFTPEntryList.At(index - view.lfolder.first))
			return
		}
	}
	t.Fatalf("no local row %q", name)
}

func localManyFiles(t *testing.T, count int) string {
	t.Helper()
	dir := t.TempDir()
	for index := 0; index < count; index++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%05d.txt", index))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func waitLocalRows(t *testing.T, state *State, view *sftpView, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(view.lfolder.rows) != count && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if len(view.lfolder.rows) != count {
		t.Fatalf("local rows = %d, want %d (status %q)", len(view.lfolder.rows), count, view.status.text)
	}
}

func TestFollowLocalTerminalDirectoryLargeFolder(t *testing.T) {
	smallDir := localFixture(t)
	dir512 := localManyFiles(t, localListingInlineEntries)
	dir513 := localManyFiles(t, localListingInlineEntries+1)

	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.options.Invalidate = func() {}
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no local session opened")
	}
	if session.term != nil && session.term.shell != nil {
		// Stop the spawned shell so its startup prompt cannot race the test's synthetic follow reports.
		session.term.shell.Close()
		session.term.shell = nil
	}
	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly {
		t.Fatalf("expected localOnly files view, got %+v", view)
	}
	if err := state.listLocal(view, smallDir); err != nil {
		t.Fatal(err)
	}
	if !sameLocalFolder(view.lfolder.path, smallDir) {
		t.Fatalf("initial local path = %q, want %q", view.lfolder.path, smallDir)
	}

	// Boundary case: 512 entries loads inline, so following with a pending refresh succeeds.
	session.term.followPath = dir512
	session.term.sftpRefreshPending = true
	state.followTerminalDirectory(session)
	if !sameLocalFolder(view.lfolder.path, dir512) || len(view.lfolder.rows) != localListingInlineEntries {
		t.Fatalf("512-entry follow got path=%q rows=%d, want %q/%d", view.lfolder.path, len(view.lfolder.rows), dir512, localListingInlineEntries)
	}

	if err := state.listLocal(view, smallDir); err != nil {
		t.Fatal(err)
	}
	seqBefore := view.localSeq

	// 513 entries reads asynchronously; a pending refresh must not overwrite it.
	session.term.followPath = dir513
	session.term.sftpRefreshPending = true
	state.followTerminalDirectory(session)
	if view.localSeq != seqBefore+1 {
		t.Fatalf("localSeq = %d, want %d (a refresh superseded the async navigation)", view.localSeq, seqBefore+1)
	}
	if view.lfolder.navigation.id == 0 {
		t.Fatal("expected pending local navigation for 513-entry folder")
	}
	if state.canRefreshShownLocalFiles(session, view) {
		t.Fatal("canRefreshShownLocalFiles returned true while a local navigation was pending")
	}

	// Subsequent refresh triggers while the async listing is still pending must leave it intact.
	session.term.sftpRefreshPending = true
	state.followTerminalDirectory(session)
	state.refreshShownFiles(session)
	if view.localSeq != seqBefore+1 {
		t.Fatalf("localSeq = %d after concurrent refreshes, want %d", view.localSeq, seqBefore+1)
	}

	// Returning to the terminal page and reopening the panel are passive refreshes too.
	workspace := state.deck.ActiveWorkspace()
	context, ok := state.deck.Context(workspace)
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		t.Fatalf("files panel context = %+v, %v; want open SFTP context", context, ok)
	}
	state.refreshReturnedLocalFiles()
	if view.localSeq != seqBefore+1 {
		t.Fatalf("localSeq = %d after returning from another page, want %d", view.localSeq, seqBefore+1)
	}
	context.Open = false
	if err := state.deck.SetContext(workspace, context); err != nil {
		t.Fatal(err)
	}
	state.showFilesPanel(session)
	if view.localSeq != seqBefore+1 {
		t.Fatalf("localSeq = %d after reopening the panel, want %d", view.localSeq, seqBefore+1)
	}
	if view.lfolder.navigation.id == 0 {
		t.Fatal("reopening the panel dropped the pending local navigation")
	}

	waitLocalRows(t, state, view, localListingInlineEntries+1)
	if !sameLocalFolder(view.lfolder.path, dir513) {
		t.Fatalf("513-entry follow got path=%q, want %q", view.lfolder.path, dir513)
	}
	if view.lfolder.navigation.id != 0 {
		t.Fatalf("expected navigation cleared after listing landed, got %+v", view.lfolder.navigation)
	}
	if !state.canRefreshShownLocalFiles(session, view) {
		t.Fatal("canRefreshShownLocalFiles returned false after local navigation finished")
	}
}

func TestFollowLocalTerminalDirectoryReturningToShownFolder(t *testing.T) {
	smallDir := localFixture(t)
	dir513 := localManyFiles(t, localListingInlineEntries+1)

	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.options.Invalidate = func() {}
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no local session opened")
	}
	if session.term != nil && session.term.shell != nil {
		session.term.shell.Close()
		session.term.shell = nil
	}
	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly {
		t.Fatalf("expected localOnly files view, got %+v", view)
	}
	if err := state.listLocal(view, smallDir); err != nil {
		t.Fatal(err)
	}
	if len(view.lfolder.rows) != 3 || !sameLocalFolder(view.lfolder.path, smallDir) {
		t.Fatalf("initial listing = %q with %d rows, want %q with 3", view.lfolder.path, len(view.lfolder.rows), smallDir)
	}

	// The terminal enters a large folder whose listing scans asynchronously,
	// then returns to the folder on show before the scan lands.
	session.term.followPath = dir513
	state.followTerminalDirectory(session)
	if view.lfolder.navigation.id == 0 || !sameLocalFolder(view.lfolder.path, smallDir) {
		t.Fatalf("pending large follow: path=%q navigation=%+v", view.lfolder.path, view.lfolder.navigation)
	}
	seqPending := view.localSeq

	session.term.followPath = smallDir
	state.followTerminalDirectory(session)
	if view.localSeq == seqPending {
		t.Fatal("returning to the shown folder left the pending navigation in place")
	}
	if view.lfolder.navigation.id != 0 && !sameLocalFolder(view.lfolder.navigation.path, smallDir) {
		t.Fatalf("pending navigation still targets %q", view.lfolder.navigation.path)
	}

	// Give the superseded scan time to deliver its answer; it must not land.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		state.Wake()
		if !sameLocalFolder(view.lfolder.path, smallDir) || len(view.lfolder.rows) != 3 {
			t.Fatalf("stale listing landed: path=%q rows=%d", view.lfolder.path, len(view.lfolder.rows))
		}
		time.Sleep(2 * time.Millisecond)
	}
	if view.lfolder.navigation.id != 0 {
		t.Fatalf("navigation did not settle on the shown folder: %+v", view.lfolder.navigation)
	}
}
