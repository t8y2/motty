//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestRemoteSFTPPanelParentRowNavigates(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	files := session.files
	state.navigateSFTPDirectory(files, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	preview, err := headless.Open(app.Config{
		Width: 1400, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer preview.Close()
	if err := preview.Rest(); err != nil {
		t.Fatal(err)
	}
	hits := preview.Snapshot().Hits
	list, ok := hitByIDSnapshot(hits, hitSFTPListBackground)
	if !ok {
		t.Fatal("file list is missing")
	}
	parent, found := hitByIDSnapshot(hits, hitSFTPParentRow)
	if !found || parent.Disabled || parent.Label != state.messages.SFTPUp ||
		parent.Bounds.Y+parent.Bounds.Height != list.Bounds.Y {
		t.Fatal("expected an enabled parent navigation row directly above the files")
	}
	header := state.chrome.sftpPanel.listHeader.Rect()
	if gap := parent.Bounds.Y - header.Y - header.Height; gap != sftpMarqueeGutter {
		t.Fatalf("parent row starts %v below the header, want %v like a normal first row", gap, sftpMarqueeGutter)
	}
	first, ok := hitByIDSnapshot(hits, files.listRowsScope.At(0))
	if !ok || first.Bounds.Y != parent.Bounds.Y+parent.Bounds.Height || first.Bounds.Height != parent.Bounds.Height {
		t.Fatalf("parent and first file must use the same spacing as ordinary rows: parent=%+v first=%+v", parent.Bounds, first.Bounds)
	}
	if len(files.rows) != 1 || files.rows[0].entry.Name != "guide.md" {
		t.Fatal("parent navigation was added to the actual files")
	}
	if err := preview.Click(first.Bounds.X+first.Bounds.Width/2, first.Bounds.Y+first.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if selectedSFTPCount(files) != 1 {
		t.Fatal("expected the ordinary file to be selected")
	}
	x, y := parent.Bounds.X+parent.Bounds.Width/2, parent.Bounds.Y+parent.Bounds.Height/2
	before := files.navigationID
	if err := preview.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if files.navigationID != before || files.path != "/home/test/docs" {
		t.Fatal("a single click must not navigate to the parent")
	}
	parent, found = hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPParentRow)
	if !found || !parent.Selected || selectedSFTPCount(files) != 0 {
		t.Fatal("a single click must highlight only the parent row, without selecting a file")
	}
	if err := preview.Click(first.Bounds.X+first.Bounds.Width/2, first.Bounds.Y+first.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	parent, found = hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPParentRow)
	if !found || parent.Selected || selectedSFTPCount(files) != 1 {
		t.Fatal("clicking a file must remove the parent row highlight")
	}
	if err := preview.DoubleClick(x, y); err != nil {
		t.Fatal(err)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	if count, selected := selectedSFTP(files); count != 1 || selected.Name != "docs" {
		t.Fatalf("parent navigation did not reveal the directory just left: %d, %q", count, selected.Name)
	}
	if result, handled := state.sftpKey(gfx.KeyEvent{Target: hitSFTPParentRow, Key: gfx.KeyEnter}); !handled || !result.Handled {
		t.Fatal("Enter did not activate the parent row")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home" })
	hasParentRow := func() bool {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		_, ok := hitByID(&canvas, hitSFTPParentRow)
		return ok
	}
	if !hasParentRow() || len(files.rows) != 0 {
		t.Fatal("an empty folder below root must still have parent navigation")
	}

	state.navigateSFTPDirectory(files, "/")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/" })
	if hasParentRow() {
		t.Fatal("root must not have a parent row")
	}
}
