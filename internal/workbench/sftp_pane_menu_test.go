//go:build windows || darwin || linux

package workbench

import (
	"testing"
)

// TestSFTPPaneMoreMenuOpensUnderItsButton pins the same anchor contract for the
// pane's More menu: a page control anchors its menu from the box it is laid out
// at, not from a rectangle read before layout.
func TestSFTPPaneMoreMenuOpensUnderItsButton(t *testing.T) {
	_, w, _, host, _ := dualSFTPFixture(t, 1)
	view := host.windows[0].view
	more := dualHit(t, view, sftpWindowMore[0])
	if err := view.Click(more.X+more.Width/2, more.Y+more.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	view.Rest()
	if !w.folder(true).headerMenuOpen {
		t.Fatal("More did not open its menu")
	}
	row, ok := snapshotMenuHit(view, w.headerMenuRowLabel(0, sftpWindowHistoryBack[0]))
	if !ok {
		t.Fatal("the More menu did not paint its first row")
	}
	// The menu is wider than the room right of the button, so the page clamps it
	// inside the viewport horizontally; only the side relative to the button is
	// stable across fonts and path lengths.
	if row.Bounds.Y < more.Y+more.Height {
		t.Fatalf("More's first row at y=%g is above the button's bottom %g", row.Bounds.Y, more.Y+more.Height)
	}
}
