package workbench

import (
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// A filter narrows the folder it was typed in. Entering a folder it matched,
// with the double-click a person uses, shows all of that folder's entries; the
// field stays open and empty, and the local side behaves the same (#1827).
func TestSFTPFilterIsClearedWhenAnotherFolderIsShown(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.Click(hitSFTPFilterToggle)
	replaceSFTPFilter(t, state, session, false, "doc")
	if len(view.rows) != 1 || view.rows[0].entry.Name != "docs" {
		t.Fatalf("filtered rows = %v", rowNames(view.rows))
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2,
		Target: contextID(hitSFTPEntryList.At(0 - view.first)),
	})
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	if query := view.sftpFolder.filterEditor.String(); query != "" || !view.sftpFolder.filterOpen {
		t.Fatalf("the folder entered shows query %q, field open %v", query, view.sftpFolder.filterOpen)
	}
	if len(view.rows) != len(view.allRows) || len(view.rows) == 0 {
		t.Fatalf("the folder entered shows %d of %d entries", len(view.rows), len(view.allRows))
	}

	dir := localFixture(t)
	openLocalPane(t, state, session, dir)
	state.Click(hitSFTPFilterToggle)
	replaceSFTPFilter(t, state, session, true, "photo")
	if len(view.lfolder.rows) != 1 {
		t.Fatalf("local filtered rows = %v", rowNames(view.lfolder.rows))
	}
	if err := state.navigateLocalDirectory(view, filepath.Join(dir, "photos")); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return view.lfolder.path == filepath.Join(dir, "photos") })
	if query := view.lfolder.filterEditor.String(); query != "" || len(view.lfolder.rows) != len(view.lfolder.allRows) {
		t.Fatalf("the local folder entered shows query %q and %d of %d entries", query, len(view.lfolder.rows), len(view.lfolder.allRows))
	}
}

// The press after an opening double click is a new single click: the third press
// of a triple click on a folder selects what is then under the pointer instead
// of opening it.
func TestSFTPTripleClickEntersTheFolderAndOnlySelectsWhatIsUnderIt(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	docs := sftpRowIndex(t, view, "docs")
	if docs != 0 {
		t.Fatalf("docs is row %d; the third press needs to land on the first row of the folder", docs)
	}
	press := func(clicks int) {
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: contextID(hitSFTPEntryList.At(docs - view.first)),
		})
	}
	press(1)
	press(2)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	press(3)
	if view.busy || view.editPath != "" {
		t.Fatalf("the third press opened the file under the pointer: busy %v, operation %v", view.busy, view.operation)
	}
	if len(view.rows) == 0 || !view.rows[0].selected {
		t.Fatal("the third press did not select the row under the pointer")
	}
}
