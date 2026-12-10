package workbench

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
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

func TestSFTPSidebarDefaultSortFoldersFirstCaseInsensitive(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/home/test"] = []os.FileInfo{
		workbenchFileInfo{name: "README.md", size: 10, mode: 0o644},
		workbenchFileInfo{name: "a.txt", size: 2, mode: 0o644},
		workbenchFileInfo{name: "Zebra", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "readme.md", size: 12, mode: 0o644},
		workbenchFileInfo{name: "alpha", mode: os.ModeDir | 0o755},
		workbenchFileInfo{name: "B.txt", size: 5, mode: 0o644},
		workbenchFileInfo{name: "Beta", mode: os.ModeDir | 0o755},
	}
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 7 })

	view := session.files
	if view.sortOrder != (sftpWindowSort{column: int(sftpColumnName)}) {
		t.Fatalf("sidebar default sortOrder = %+v, want name ascending", view.sortOrder)
	}
	got := make([]string, len(view.rows))
	for i, row := range view.rows {
		got[i] = row.entry.Name
	}
	want := []string{"alpha", "Beta", "Zebra", "a.txt", "B.txt", "README.md", "readme.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("sidebar default sort = %v, want %v", got, want)
	}

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	wantHeader := state.messages.SFTPWindow.Name + " ↑"
	foundArrow := false
	for _, text := range canvas.Texts() {
		if text.Value == wantHeader {
			foundArrow = true
			break
		}
	}
	if !foundArrow {
		t.Fatalf("sidebar default header did not show ascending arrow %q", wantHeader)
	}

	// Clicking the Name header once toggles directly to descending.
	state.Click(hitSFTPColumnList.At(int(sftpColumnName)))
	if !view.sortOrder.descending || view.sortOrder.column != int(sftpColumnName) {
		t.Fatalf("first click on Name header = %+v, want name descending", view.sortOrder)
	}
	for i, row := range view.rows {
		got[i] = row.entry.Name
	}
	wantDesc := []string{"Zebra", "Beta", "alpha", "readme.md", "README.md", "B.txt", "a.txt"}
	if !slices.Equal(got, wantDesc) {
		t.Fatalf("sidebar descending sort = %v, want %v", got, wantDesc)
	}
}
