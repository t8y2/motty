package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func localFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "photos"), 0o755)
	os.WriteFile(filepath.Join(dir, "photos", "a.jpg"), []byte("jpg"), 0o644)
	os.WriteFile(filepath.Join(dir, "report.txt"), []byte("local report"), 0o644)
	os.WriteFile(filepath.Join(dir, "Zeta.txt"), []byte("z"), 0o644)
	return dir
}

func openLocalPane(t *testing.T, state *State, session *Session, dir string) *sftpView {
	t.Helper()
	view := session.files
	view.lfolder.path = dir
	state.Click(hitSFTPPaneToggle)
	if !view.local || view.lfolder.path != dir {
		t.Fatalf("local %v path %q", view.local, view.lfolder.path)
	}
	return view
}

func clickSFTPLocalRow(t *testing.T, state *State, view *sftpView, name string) {
	t.Helper()
	for index := range view.lfolder.rows {
		if view.lfolder.rows[index].entry.Name == name {
			state.Click(hitSFTPEntryList.At(index - view.lfolder.first))
			return
		}
	}
	t.Fatalf("no local row %q", name)
}

func localManyFiles(t *testing.T, count int) string {
	t.Helper()
	dir := t.TempDir()
	for index := 0; index < count; index++ {
		name := filepath.Join(dir, fmt.Sprintf("file-%05d.txt", index))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func waitLocalRows(t *testing.T, state *State, view *sftpView, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(view.lfolder.rows) != count && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if len(view.lfolder.rows) != count {
		t.Fatalf("local rows = %d, want %d (status %q)", len(view.lfolder.rows), count, view.status)
	}
}
