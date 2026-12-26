//go:build darwin || linux || windows

package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func clickHitID(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, id)
	if !ok {
		t.Fatalf("hit %v is not painted", id)
	}
	x := hit.Bounds.X + hit.Bounds.Width/2
	y := hit.Bounds.Y + hit.Bounds.Height/2
	if err := view.Driver().Click(x, y); err != nil {
		t.Fatalf("click %v: %v", id, err)
	}
	if err := view.Rest(); err != nil {
		t.Fatalf("rest after click %v: %v", id, err)
	}
}

func TestLocalOwnershipPopulatedOnScan(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o640); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(file, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	listing := scanLocalListing(dir, items)
	if len(listing.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(listing.rows))
	}
	row := listing.rows[0]
	if runtime.GOOS == "windows" {
		if row.entry.HasOwner {
			t.Fatalf("HasOwner = true on windows, want false")
		}
		return
	}
	if !row.entry.HasOwner {
		t.Fatalf("HasOwner = false on %s, want true", runtime.GOOS)
	}
	if row.entry.UID != uint32(os.Getuid()) || row.entry.GID != uint32(os.Getgid()) {
		t.Fatalf("uid/gid = %d/%d, want %d/%d", row.entry.UID, row.entry.GID, os.Getuid(), os.Getgid())
	}
	if got := row.columnText(sftpColumnPermissions); got != "-rw-r-----" {
		t.Fatalf("permissions = %q, want -rw-r-----", got)
	}
	if row.columnText(sftpColumnOwner) == "" {
		t.Fatal("owner column text is empty")
	}
	if row.columnText(sftpColumnGroup) == "" {
		t.Fatal("group column text is empty")
	}
}

func TestSFTPSidebarDisplaySettingsPopover(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openSFTPColumnPreview(t, state)

	// Default order: name, permissions, owner, group, size, modified.
	wantOrder := [...]sftpColumnKey{
		sftpColumnName, sftpColumnPermissions, sftpColumnOwner, sftpColumnGroup, sftpColumnSize, sftpColumnModified,
	}
	for i, want := range wantOrder {
		if got := state.sftpColumns.entries[i].Key; got != want {
			t.Fatalf("default column[%d] = %v, want %v", i, got, want)
		}
	}

	// The saved defaults keep detail columns hidden so local panels stay compact;
	// remote panels fill them in automatically.
	if state.sftpColumns.detailsEnabled() {
		t.Fatal("saved default columns should not store detail columns")
	}
	if !state.sftpPanelColumns().detailsEnabled() {
		t.Fatal("remote sidebar should show automatic detail columns")
	}

	// Legacy untouched default string migrates to the new default order.
	if migrated := restoreSFTPColumnPreferences(legacyDefaultSFTPColumns); migrated != defaultSFTPColumnPreferences() {
		t.Fatalf("migrated legacy defaults = %q, want %q", migrated.String(), defaultSFTPColumnPreferences().String())
	}

	// Open display settings popover from the remote sidebar toolbar.
	clickHitID(t, view, hitSFTPDisplaySettings)
	if !session.files.active().displaySettingsOpen {
		t.Fatal("display settings popover did not open")
	}
	prevY := float32(-1)
	for _, key := range wantOrder {
		hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPDisplaySettingsChecks.At(int(key)))
		if !ok {
			t.Fatalf("checkbox for column %v is missing in popover", key)
		}
		if key == sftpColumnName && !hit.Disabled {
			t.Fatal("name column checkbox should be disabled")
		}
		if !hit.Checked {
			t.Fatalf("popover checkbox for column %v should be checked", key)
		}
		if hit.Bounds.Y <= prevY {
			t.Fatalf("popover checkbox for %v at y=%v is not below previous y=%v", key, hit.Bounds.Y, prevY)
		}
		prevY = hit.Bounds.Y
	}

	// Turning the automatic detail columns off records the choice and updates
	// the panel immediately.
	details := []sftpColumnKey{sftpColumnPermissions, sftpColumnOwner, sftpColumnGroup}
	for _, key := range details {
		clickHitID(t, view, hitSFTPDisplaySettingsChecks.At(int(key)))
		if state.sftpColumns.enabled(key) {
			t.Fatalf("column %v should be disabled after clicking checkbox", key)
		}
		if !state.sftpColumns.customized {
			t.Fatalf("disabling column %v should record a customized layout", key)
		}
	}

	// Turning them back on keeps the same explicit layout.
	for _, key := range details {
		clickHitID(t, view, hitSFTPDisplaySettingsChecks.At(int(key)))
		if !state.sftpColumns.enabled(key) {
			t.Fatalf("column %v should be enabled after clicking checkbox", key)
		}
	}

	// Pressing Escape closes the popover.
	if err := view.Driver().Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if session.files.active().displaySettingsOpen {
		t.Fatal("display settings popover did not close on Escape")
	}

	// Scroll the narrow sidebar header to the right and repaint so all three newly enabled columns are in view.
	session.files.active().scrollX = 400
	view.Driver().Paint()
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(key))); !ok {
			t.Fatalf("column header %v did not appear after enabling and scrolling right", key)
		}
	}

	// Switch to local browsing in the sidebar; the same button & enabled columns apply.
	localDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localDir, "local.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	session.files.local = true
	if err := state.listLocal(session.files, localDir); err != nil {
		t.Fatal(err)
	}
	session.files.active().scrollX = 400
	view.Driver().Paint()
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPDisplaySettings); !ok {
		t.Fatal("display settings button missing in local files sidebar")
	}
	for _, key := range []sftpColumnKey{sftpColumnPermissions, sftpColumnOwner, sftpColumnGroup} {
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(key))); !ok {
			t.Fatalf("column header %v missing in local files sidebar", key)
		}
	}

	// Open popover in local sidebar, reset to default, and verify optional columns hide again.
	clickHitID(t, view, hitSFTPDisplaySettings)
	clickHitID(t, view, hitSFTPDisplaySettingsReset)
	for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
		if state.sftpColumns.enabled(key) {
			t.Fatalf("column %v should be disabled after reset", key)
		}
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPColumnList.At(int(key))); ok {
			t.Fatalf("column header %v should be hidden after reset", key)
		}
	}
}

func TestSFTPWorkspaceDisplaySettingsPopover(t *testing.T) {
	state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
	view := openSFTPColumnPreview(t, state)

	for side := range 2 {
		if _, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowDisplaySettings[side]); !ok {
			t.Fatalf("display settings button missing on workspace side %d", side)
		}
		wantDetails := side == 1
		if got := w.ui.panes[side].columns.detailsEnabled(); got != wantDetails {
			t.Fatalf("side %d detail columns = %t, want %t", side, got, wantDetails)
		}
		for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
			if got := w.ui.panes[side].columns.enabled(key); got != wantDetails {
				t.Fatalf("side %d column %v enabled = %t, want %t", side, key, got, wantDetails)
			}
		}
	}

	// Open popover on left (local) pane and enable permissions, owner, group.
	clickHitID(t, view, sftpWindowDisplaySettings[0])
	if !w.ui.displaySettingsOpen[0] || w.ui.displaySettingsOpen[1] {
		t.Fatalf("displaySettingsOpen = %v, want [true false]", w.ui.displaySettingsOpen)
	}
	for _, key := range []sftpColumnKey{sftpColumnPermissions, sftpColumnOwner, sftpColumnGroup} {
		clickHitID(t, view, hitSFTPDisplaySettingsChecks.At(int(key)))
	}

	// Both local (0) and remote (1) panes immediately show the enabled columns.
	for side := range 2 {
		for _, key := range []sftpColumnKey{sftpColumnPermissions, sftpColumnOwner, sftpColumnGroup} {
			if !w.ui.panes[side].columns.enabled(key) {
				t.Fatalf("side %d column %v missing after enabling", side, key)
			}
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[side].At(int(key))); !ok {
				t.Fatalf("side %d header missing column %v after enabling", side, key)
			}
		}
	}

	// Reset restores the saved defaults: the local pane hides detail columns
	// again while the remote pane refills them automatically.
	clickHitID(t, view, hitSFTPDisplaySettingsReset)
	for side := range 2 {
		wantDetails := side == 1
		for _, key := range []sftpColumnKey{sftpColumnOwner, sftpColumnGroup, sftpColumnPermissions} {
			if got := w.ui.panes[side].columns.enabled(key); got != wantDetails {
				t.Fatalf("side %d column %v after reset enabled = %t, want %t", side, key, got, wantDetails)
			}
			if _, ok := hitByIDSnapshot(view.Snapshot().Hits, sftpWindowSortHits[side].At(int(key))); ok != wantDetails {
				t.Fatalf("side %d header for %v after reset visible = %t, want %t", side, key, ok, wantDetails)
			}
		}
	}

	// clearTransientUI dismisses the open display settings popover (e.g. when leaving SFTP section or detaching).
	w.clearTransientUI()
	if w.displaySettingsOpen() {
		t.Fatal("clearTransientUI did not close display settings popover")
	}
}
