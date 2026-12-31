package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The file window opens only once the file has been read, so until then the
// panel says it is opening it; the note goes away whether the read worked or
// not (#3614).
func TestOpeningAFileShowsItIsLoading(t *testing.T) {
	dir := testProfileDir(t)
	state := newTestState(t, Options{
		StatePath:      filepath.Join(dir, "state.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
	})
	_, session := addConnectedTestSession(t, state, 301, "local", "127.0.0.1")
	view := &sftpView{local: true, localOnly: true}
	session.files = view

	file := filepath.Join(t.TempDir(), "big.log")
	if err := os.WriteFile(file, []byte("hello motty"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, location := range []string{file, filepath.Join(t.TempDir(), "missing.log")} {
		name := filepath.Base(location)
		state.openFileWindow(view, location, true)
		if !strings.Contains(view.status.text, name) {
			t.Fatalf("panel status while %s loads = %q", name, view.status.text)
		}
		deadline := time.Now().Add(5 * time.Second)
		for view.status.text != "" && time.Now().Before(deadline) {
			state.pumpFileWindows()
			time.Sleep(5 * time.Millisecond)
		}
		if view.status.text != "" {
			t.Fatalf("panel still says %q after %s answered", view.status.text, name)
		}
	}
	if doc := state.documentTabs; len(doc) != 1 || doc[0].name != "big.log" {
		t.Fatalf("document tabs = %d, want the readable file only", len(doc))
	}

	// Cancel stops the open: the panel stops loading and no window follows.
	other := filepath.Join(t.TempDir(), "other.log")
	if err := os.WriteFile(other, []byte("later"), 0o644); err != nil {
		t.Fatal(err)
	}
	state.openFileWindow(view, other, true)
	if !state.sftpOpeningDocument(view) {
		t.Fatal("panel does not show the file loading")
	}
	state.cancelSFTPDocumentOpen(view)
	time.Sleep(50 * time.Millisecond)
	state.pumpFileWindows()
	if state.sftpOpeningDocument(view) || view.status.text != "" || len(state.documentTabs) != 1 {
		t.Fatalf("after cancel: loading=%v status=%q tabs=%d", state.sftpOpeningDocument(view), view.status.text, len(state.documentTabs))
	}
}
