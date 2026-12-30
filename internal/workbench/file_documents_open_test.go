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

// A preview limit of 1024 MB equals the open-as-copy bound, but a preview
// window over its own limit must still show the preview's localized message,
// not the copy's raw error.
func TestFilePreviewOverOpenCopyBoundStaysLocalized(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	for index := range view.rows {
		view.rows[index].selected = false
	}
	state.filePreviewMB = 1024
	state.fileNotices.items = nil
	remote.mu.Lock()
	remote.files["/home/test/huge.txt"] = []byte("placeholder")
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "huge.txt", size: 1<<30 + 1, mode: 0o644, when: time.Unix(1_700_000_000, 0)})
	remote.mu.Unlock()
	state.openFileWindow(view, "/home/test/huge.txt", false)
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if len(state.fileNotices.items) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(state.fileNotices.items) == 0 {
		t.Fatal("preview over its limit did not notify")
	}
	notice := state.fileNotices.items[len(state.fileNotices.items)-1]
	want := "huge.txt: " + previewLimitMessage(state.messages, state.filePreviewMB)
	if notice.detail != want {
		t.Fatalf("preview notice = %q, want %q", notice.detail, want)
	}
}
