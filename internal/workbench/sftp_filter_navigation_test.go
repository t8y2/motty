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
