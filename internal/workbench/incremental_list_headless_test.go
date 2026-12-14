//go:build darwin || windows || linux

package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestRetainedFolderPickerObservesSameSizeListingAndUnmounts(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	sftpPickerFixtureRemote(t, remote)
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPMove)
	state.Click(hitSFTPFolderBrowse)
	waitSFTPPicker(t, state, session, "/home/test")
	driver := sftpPathFocusDriver(t, state)

	repaint := func() {
		t.Helper()
		state.options.Invalidate()
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	for range 4 {
		repaint()
	}
	// The dialog enters with a transition, and what a transition poses is not
	// copied: let it end first.
	if err := driver.Advance(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	// Move the focus out of the list: a focused Memo intentionally declares.
	if err := driver.Key(gfx.KeyTab, 0); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		repaint()
	}
	calls := 0
	label := view.picker.list.Label
	view.picker.list.Label = func(i int) string {
		calls++
		return label(i)
	}
	for range 3 {
		repaint()
	}
	if calls != 0 {
		t.Fatal("the settled destination list kept declaring its row labels")
	}
	// A second accepted result with the same count must invalidate the list,
	// even if its underlying slice was reused.
	entries := append([]sftpclient.Entry(nil), view.picker.rows...)
	entries[0].Name = "aaa-new-folder"
	if !state.acceptSFTPFolderPickerResult(view, sftpclient.Result{
		Operation: sftpclient.OperationList, ListID: view.picker.listID, Entries: entries,
	}) {
		t.Fatal("the picker did not accept its directory result")
	}
	repaint()
	id := view.picker.rowsScope.At(0)
	if hit := hitOf(t, driver, id); hit.Label != "aaa-new-folder" {
		t.Fatalf("same-size listing kept the old row label %q", hit.Label)
	}
	list := &view.picker.list
	state.Click(hitSFTPDialogCancel)
	repaint()
	if first, last := list.Visible(); first != 0 || last != -1 || list.HasFocus() {
		t.Fatal("canceling the destination browser kept its list live")
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id {
			t.Fatal("the canceled browser kept a clickable folder row")
		}
	}
}
