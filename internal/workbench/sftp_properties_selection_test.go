//go:build windows || darwin || linux

package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"testing"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// selectSFTPRows marks exactly the rows a test wants the file list to hold.
func selectSFTPRows(t testing.TB, folder *sftpFolder, names ...string) {
	t.Helper()
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	for index := range folder.rows {
		folder.rows[index].selected = wanted[folder.rows[index].entry.Name]
	}
}

func TestSelectionPropertiesCountAndSizeTheSelectedRows(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	session.host.System = sshconn.SystemUbuntu
	fake.exec = func(_ context.Context, command string, _ int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{Stdout: []byte("\x1e0 0 370a\n")}, nil
	}
	view := session.files
	selectSFTPRows(t, view.active(), "docs", "notes.txt")

	if ids := sftpMenuRowIDs(state.sftpMenuRows(session, view)); !ids[hitSFTPProperties] {
		t.Fatal("the file menu did not offer the properties of a multi-row selection")
	}
	state.sftpMenu = sftpMenu{open: true, session: session.ID}
	state.Click(hitSFTPProperties)
	if state.modal != modalFileProperties || !state.fileProperties.open {
		t.Fatalf("selection properties did not open: modal = %d", state.modal)
	}
	selection := state.fileProperties.selection
	if selection.items != 2 || selection.folders != 1 || selection.files != 1 {
		t.Fatalf("selection = %+v, want 2 items, 1 folder and 1 file", selection)
	}
	if got := state.sftpFilePropertiesRows(&state.fileProperties)[4].value; got != state.messages.SFTPWindow.CalculatingSize {
		t.Fatalf("the total before the server answered = %q", got)
	}
	waitSFTP(t, state, session, func(*sftpView) bool { return state.fileProperties.selection.total != "" })
	// notes.txt is 11 bytes and docs holds guide.md, whose 7 bytes the server
	// reports for this run.
	if want := formatBytes(18); state.fileProperties.selection.total != want {
		t.Fatalf("total = %q, want %q", state.fileProperties.selection.total, want)
	}
	rows := state.sftpFilePropertiesRows(&state.fileProperties)
	if len(rows) != 5 || rows[1].value != "2" || rows[2].value != "1" || rows[3].value != "1" ||
		rows[0].value != view.active().path {
		t.Fatalf("selection rows = %+v", rows)
	}
	_, texts := paintAt(state, panelWide)
	want := fmt.Sprintf(state.messages.SFTPWindow.PropertiesItemsFmt, 2)
	for _, text := range texts {
		if text == want {
			return
		}
	}
	t.Fatalf("the dialog never said %q: %v", want, texts)
}

func TestSelectionPropertiesKnowFilesWithoutAskingTheFolder(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	selectSFTPRows(t, view.active(), "report.txt", "Zeta.txt")
	state.sftpMenu = sftpMenu{open: true, session: session.ID}
	state.Click(hitSFTPProperties)
	selection := state.fileProperties.selection
	if selection.items != 2 || selection.folders != 0 || selection.files != 2 {
		t.Fatalf("selection = %+v, want two files", selection)
	}
	if want := formatBytes(13); selection.total != want {
		t.Fatalf("total = %q, want %q straight away", selection.total, want)
	}
}

func TestTransferWindowSelectionPropertiesDescribesItsSelection(t *testing.T) {
	state, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	// The menu describes the pane the press landed in, and a press in the
	// server's pane makes it the active one.
	w.activeLocal, w.view.local = false, false
	selectSFTPRows(t, w.folder(false), "docs", "notes.txt")
	rows := w.windowMenuRows()
	if ids := sftpMenuRowIDs(rows); !ids[sftpWindowMenuActions.At(sftpWindowActionIndex(hitSFTPProperties))] {
		t.Fatal("the transfer window's file menu did not offer the selection's properties")
	}
	w.fileAction(false, hitSFTPProperties)
	if !w.fileProperties.open || state.modal != modalNone {
		t.Fatalf("window properties = %+v, main modal = %d", w.fileProperties, state.modal)
	}
	if selection := w.fileProperties.selection; selection.items != 2 || selection.folders != 1 || selection.files != 1 {
		t.Fatalf("window selection = %+v", selection)
	}
	dualWait(t, state, w, view, func() bool { return w.fileProperties.selection.total != "" })
	if w.fileProperties.selection.total == state.messages.SFTPWindow.CalculatingSize {
		t.Fatal("the window's total never left the calculating state")
	}
}

func TestSelectionPropertiesSaysItCannotMeasureWithoutAServer(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	selectSFTPRows(t, view.active(), "docs", "notes.txt")
	// A window whose connection closed keeps its rows; the folders in them
	// can no longer be walked.
	view.openFiles = nil
	state.Click(hitSFTPProperties)
	if state.modal != modalFileProperties {
		t.Fatalf("selection properties did not open: modal = %d", state.modal)
	}
	if got, want := state.fileProperties.selection.total, state.messages.SFTPWindow.PropertiesUnknown; got != want {
		t.Fatalf("total = %q, want %q", got, want)
	}
}

func TestSelectionPropertiesMarksAFolderItCouldNotRead(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	// An unknown server falls back to reading the tree over SFTP, which this
	// opener refuses: the file sizes still add up, but only partially.
	session.host.System = sshconn.SystemUnknown
	view := session.files
	view.openFiles = func() (sftpclient.Remote, error) { return nil, errors.New("no readable tree") }
	selectSFTPRows(t, view.active(), "docs", "notes.txt")
	state.Click(hitSFTPProperties)
	waitSFTP(t, state, session, func(*sftpView) bool { return state.fileProperties.selection.total != "" })
	want := fmt.Sprintf(state.messages.SFTPWindow.FolderSizePartialFmt, formatBytes(11))
	if got := state.fileProperties.selection.total; got != want {
		t.Fatalf("total = %q, want %q", got, want)
	}
}

func TestASelectionCountsALinkToAFolderAsAFile(t *testing.T) {
	folder := &sftpFolder{path: "/home/test"}
	folder.rows = []sftpRow{
		{entry: sftpclient.Entry{Name: "docs", Mode: os.ModeDir | 0o755}, selected: true},
		{entry: sftpclient.Entry{Name: "docs-link", Mode: os.ModeSymlink | 0o777, LinkDir: true, Size: 4}, selected: true},
		{entry: sftpclient.Entry{Name: "notes.txt", Mode: 0o644, Size: 11}, selected: true},
	}
	properties, ok := captureSFTPProperties(nil, folder, false)
	if !ok {
		t.Fatal("the selection was refused")
	}
	if got := properties.selection; got.items != 3 || got.folders != 1 || got.files != 2 {
		t.Fatalf("selection = %+v, want 3 items: 1 folder and 2 files", got)
	}
	// A link's own four bytes are not the size of what it names.
	if got := properties.selection.size; got != 11 {
		t.Fatalf("measured size = %d, want the 11 bytes of the regular file", got)
	}
}

func TestAPublishedSizeDoesNotRepeatItsOwnNote(t *testing.T) {
	var published []sftpSizeResult
	task := &sftpSizeTask{
		names: []string{"docs"}, partial: "%s (some folders were unreadable)",
		post:  func(fn func(*State)) bool { fn(nil); return true },
		apply: func(found map[string]sftpSizeResult) { published = append(published, found["docs"]) },
	}
	task.publish(0, sftpSizeResult{size: 7, text: "7 B (incomplete, 3 unreadable folders)", incomplete: true, textFinal: true})
	if got := published[0].text; got != "7 B (incomplete, 3 unreadable folders)" {
		t.Fatalf("walked text = %q, want its own note kept once", got)
	}
	task.publish(0, sftpSizeResult{size: 7, incomplete: true})
	if got := published[1].text; got != "7 B (some folders were unreadable)" {
		t.Fatalf("parsed text = %q, want the partial note added", got)
	}
	task.publish(0, sftpSizeResult{size: 9})
	if got := published[2].text; got != "9 B" {
		t.Fatalf("whole text = %q, want the plain size", got)
	}
}

func TestAWalkerThatCannotOpenItsTreeIsPartial(t *testing.T) {
	var published sftpSizeResult
	task := &sftpSizeTask{
		ctx: context.Background(), names: []string{"fallback"}, roots: []string{"/server/fallback"},
		partial: "%s (some folders were unreadable)",
		post:    func(fn func(*State)) bool { fn(nil); return true },
		apply:   func(found map[string]sftpSizeResult) { published = found["fallback"] },
		walker: &sftpSizeWalker{
			open: func() (sftpclient.Remote, error) { return nil, errors.New("no readable tree") },
			join: func(dir, name string) string { return path.Join(dir, name) }, incomplete: "%s (incomplete, %d)",
		},
	}
	task.run()
	if !published.incomplete || published.size != 0 || published.text != "no readable tree" {
		t.Fatalf("published = %+v, want the error marked as a partial size", published)
	}
}

func TestASelectionKeepsItsPartialMarkingAcrossResults(t *testing.T) {
	var selection sftpSelectionProperties
	// A folder that could not be read arrives before one that could: the short
	// total stays marked short, whichever order the walker delivers in.
	partial := selection.addSize(sftpSizeResult{size: -1, incomplete: true})
	partial = selection.addSize(sftpSizeResult{size: 11}) || partial
	if !partial {
		t.Fatal("a folder that could not be read was forgotten by the next result")
	}
	if selection.size != 11 {
		t.Fatalf("measured size = %d, want 11", selection.size)
	}
	if got := selection.addSize(sftpSizeResult{size: 5, incomplete: true}); !got {
		t.Fatal("a partly read folder was not reported as partial")
	}
	if selection.size != 16 {
		t.Fatalf("measured size = %d, want 16", selection.size)
	}
}
