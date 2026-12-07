package workbench

import (
	"os"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func TestSFTPDefaultSortPersistence(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	for _, invalid := range []int{-1, 7} {
		state.restoreSFTPSettings(savedState{SFTPDefaultSort: invalid})
		if state.sftpDefaultSort != 0 {
			t.Fatalf("invalid preference %d did not fall back to name", invalid)
		}
	}
	state.sftpDefaultSort = 3
	state.save()
	restored := newTestState(t, options)
	window := restored.newSFTPWindow(&Session{})
	defer delete(restored.sftpWindows, window.session.ID)
	want := sftpWindowSort{column: int(sftpColumnModified), descending: true}
	if window.ui.sort != [2]sftpWindowSort{want, want} {
		t.Fatalf("pane defaults = %v", window.ui.sort)
	}
}

func TestSFTPDefaultSortOrders(t *testing.T) {
	early, late := time.Unix(1, 0), time.Unix(2, 0)
	entries := []sftpclient.Entry{
		{Name: "z", Mode: os.ModeDir}, {Name: "d", Mode: os.ModeDir, Size: 100},
		{Name: "a", CreatedTime: late, ModTime: early, Size: 2},
		{Name: "b", CreatedTime: early, ModTime: late, Size: 1},
		{Name: "c", ModTime: time.Unix(3, 0), Size: 3},
	}
	for index, want := range []string{"dzabc", "dzabc", "dzbac", "zdcba", "dzabc", "dzbac", "zdcab"} {
		folder := sftpFolder{}
		for _, entry := range entries {
			folder.rows = append(folder.rows, sftpRow{entry: entry, sortName: entry.Name})
		}
		folder.sortRows(sftpDefaultOrders[index])
		var got strings.Builder
		for _, row := range folder.rows {
			got.WriteString(row.entry.Name)
		}
		if got.String() != want {
			t.Errorf("order %d: got %s, want %s", index, got.String(), want)
		}
	}
}
