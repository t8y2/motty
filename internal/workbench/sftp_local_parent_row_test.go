package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestLocalSFTPPanelParentRowNavigates(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	base := t.TempDir()
	parent := filepath.Join(base, "folder")
	child := filepath.Join(parent, "photos")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "a.jpg"), []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, child)
	waitLocalRows(t, state, view, 1)

	paintParentRow := func() (gfx.Hit, bool) {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		return hitByID(&canvas, hitSFTPParentRow)
	}
	row, ok := paintParentRow()
	if !ok || row.Disabled || row.Label != state.messages.SFTPUp {
		t.Fatalf("expected an enabled parent navigation row in the local panel, got %+v (found %v)", row, ok)
	}

	press := func(clicks int) {
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: hitSFTPParentRow,
		})
	}
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 1,
		Target: sftpListRowID(t, &view.lfolder, 0),
	})
	if count, _ := selectedSFTP(view); count != 1 {
		t.Fatalf("expected the local file to be selected first, got %d", count)
	}
	press(1)
	if view.lfolder.path != child {
		t.Fatalf("a single click on the parent row navigated to %q", view.lfolder.path)
	}
	if count, _ := selectedSFTP(view); count != 0 {
		t.Fatalf("a single click on the parent row must clear the local selection, got %d", count)
	}

	press(2)
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.lfolder.path == parent && len(v.lfolder.rows) == 1 })
	if count, selected := selectedSFTP(view); count != 1 || selected.Name != "photos" {
		t.Fatalf("parent navigation did not reveal the local folder just left: %d, %q", count, selected.Name)
	}
	if result, handled := state.sftpKey(gfx.KeyEvent{Target: hitSFTPParentRow, Key: gfx.KeyEnter}); !handled || !result.Handled {
		t.Fatal("Enter did not activate the local parent row")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.lfolder.path == base && len(v.lfolder.rows) == 1 })
}

func TestLocalSidebarParentDirectory(t *testing.T) {
	base := t.TempDir()
	child := filepath.Join(base, "photos")
	view := &sftpView{local: true}
	view.lfolder.path = child
	if parent := view.sidebarParentDirectory(); parent != base {
		t.Fatalf("local parent = %q, want %q", parent, base)
	}
	root := filepath.VolumeName(base) + string(filepath.Separator)
	view.lfolder.path = root
	if parent := view.sidebarParentDirectory(); parent != "" {
		t.Fatalf("local volume root %q has parent %q", root, parent)
	}
	view.lfolder.path = ""
	if parent := view.sidebarParentDirectory(); parent != "" {
		t.Fatalf("empty local path has parent %q", parent)
	}
	view.local = false
	view.path = "/"
	if parent := view.sidebarParentDirectory(); parent != "" {
		t.Fatalf("remote root has parent %q", parent)
	}
	view.path = "/home/test"
	if parent := view.sidebarParentDirectory(); parent != "/home" {
		t.Fatalf("remote parent = %q", parent)
	}
}
