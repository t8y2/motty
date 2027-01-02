package workbench

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

const editCopyLabel = "Edit a local copy…"

func requireEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = entry.Name()
		}
		t.Fatalf("temporary copy files remain: %v", names)
	}
}

func editCopyAction(t *testing.T, rows menuRows) gfx.ID {
	t.Helper()
	for i := range rows.count {
		item := rows.entry(i).item
		if item.Label == editCopyLabel && !item.Disabled {
			return item.ID
		}
	}
	t.Fatal("no enabled Edit a local copy action for a single remote file")
	return gfx.ID{}
}

func TestSFTPEditCopyKeepsLocalChangesAndRemoteAppends(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	const source = "/home/test/notes.txt"
	destination := filepath.Join(t.TempDir(), "saved.txt")
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	state.options.WallNow = func() time.Time { return time.Date(2026, 12, 20, 16, 35, 20, 0, time.Local) }
	state.options.SaveFile = func(opts app.SaveFileOptions) (string, error) {
		if !strings.Contains(opts.Title, "new filename") {
			t.Errorf("save dialog does not request a new filename: %q", opts.Title)
		}
		if opts.SuggestedName != "notes_20261220_163520.txt" || opts.DefaultExtension != "txt" {
			t.Errorf("suggested name = %q, extension = %q", opts.SuggestedName, opts.DefaultExtension)
		}
		return destination, nil
	}
	var opened string
	state.options.OpenPath = func(path string) error { opened = path; return nil }
	state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view)))
	waitSFTP(t, state, session, func(v *sftpView) bool { return opened != "" || v.errorText != "" })
	if opened != destination || !strings.Contains(view.status.text, destination) || len(state.edits.list) != 0 {
		t.Fatalf("opened %q, status %q, error %q, watched edits %d", opened, view.status.text, view.errorText, len(state.edits.list))
	}
	if data, err := os.ReadFile(opened); err != nil || string(data) != "hello world" {
		t.Fatalf("initial copy = %q, %v", data, err)
	}
	requireEmptyDir(t, tempDir)
	for _, body := range []string{"first", "second"} {
		remote.mu.Lock()
		remote.files[source] = append(remote.files[source], '\n')
		remote.mu.Unlock()
		if err := os.WriteFile(opened, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		state.Wake()
	}
	state.dropExternalEdits(0)
	if data, err := os.ReadFile(destination); err != nil || string(data) != "second" {
		t.Fatalf("retained copy = %q, %v", data, err)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := string(remote.files[source]); got != "hello world\n\n" {
		t.Fatalf("remote file = %q", got)
	}
}

func TestSFTPEditCopyReopensLatestWithoutChangingEarlierCopy(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	dir := t.TempDir()
	state.options.WallNow = func() time.Time { return time.Date(2026, 12, 20, 16, 35, 20, 0, time.Local) }
	state.options.SaveFile = func(opts app.SaveFileOptions) (string, error) {
		return filepath.Join(dir, opts.SuggestedName), nil
	}
	var opened string
	state.options.OpenPath = func(path string) error { opened = path; return nil }
	save := func() string {
		t.Helper()
		opened = ""
		state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view)))
		waitSFTP(t, state, session, func(v *sftpView) bool { return opened != "" || v.errorText != "" })
		if opened == "" || len(state.edits.list) != 0 {
			t.Fatalf("opened %q, error %q, synchronized copies %d", opened, view.errorText, len(state.edits.list))
		}
		return opened
	}
	first := save()
	if err := os.WriteFile(first, []byte("local notes"), 0600); err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("new server contents")
	remote.mu.Unlock()
	second := save()
	if first == second {
		t.Fatal("reused a local snapshot")
	}
	for file, want := range map[string]string{first: "local notes", second: "new server contents"} {
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatalf("read %s: %q, %v, want %q", file, got, err, want)
		}
	}
}

func TestSFTPEditCopyCancelCollisionAndLaunchFailure(t *testing.T) {
	state, _, w, _, tab, remote, dir := openSFTPWorkspaceFixture(t)
	// The worker publishes its result before notifying the window. Let that
	// notification finish before the fixture tears the window down.
	worker := tab.view.worker
	t.Cleanup(func() {
		worker.Close()
		<-worker.Done()
	})
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	w.setActiveSide(1)
	tab.folder().selectRow(rowIndexOnSide(t, w, 1, "notes.txt"), 0)
	choose := func() { w.clickFileMenuAction(editCopyAction(t, w.windowMenuRows())) }
	launches := 0
	state.options.OpenPath = func(string) error { launches++; return errors.New("launch failed") }
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return "", app.ErrCanceled }
	choose()
	waitSFTPWorkspace(t, state, func() bool { return tab.view.status.text == state.messages.SFTPCanceled })
	requireEmptyDir(t, tempDir)
	dst := filepath.Join(dir, "local.yml")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return dst, nil }
	choose()
	waitSFTPWorkspace(t, state, func() bool { return tab.view.errorText != "" })
	if b, err := os.ReadFile(dst); err != nil || string(b) != "name: local\n" || launches != 0 || !strings.Contains(tab.view.errorText, dst) {
		t.Fatalf("collision = %q, %v, launches %d", b, err, launches)
	}
	if !strings.Contains(tab.view.errorText, "left unchanged") || !strings.Contains(tab.view.errorText, "new filename") {
		t.Errorf("unclear collision message: %q", tab.view.errorText)
	}
	requireEmptyDir(t, tempDir)
	dst = filepath.Join(dir, "copy.txt")
	choose()
	waitSFTPWorkspace(t, state, func() bool { return launches != 0 })
	if b, err := os.ReadFile(dst); err != nil || string(b) != "hello world" || !strings.Contains(tab.view.errorText, dst) || len(state.edits.list) != 0 {
		t.Fatalf("launch failure lost copy or path: %q, %v, %q", b, err, tab.view.errorText)
	}
	requireEmptyDir(t, tempDir)
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := string(remote.files["/home/test/notes.txt"]); got != "hello world" {
		t.Fatalf("remote file = %q", got)
	}
}

func TestSFTPEditCopyIsSeparateFromAnExistingSyncedEdit(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	var opened []string
	state.options.OpenPath = func(name string) error {
		opened = append(opened, name)
		return nil
	}
	state.chooseSFTPMenu(hitSFTPMenuEdit)
	waitSFTP(t, state, session, func(*sftpView) bool { return len(state.edits.list) == 1 })
	defer state.dropExternalEdits(0)
	original := state.edits.list[0].local
	dst := filepath.Join(filepath.Dir(original), "another.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return dst, nil }
	choose := func() { state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view))) }
	choose()
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.errorText != "" })
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) || len(opened) != 1 {
		t.Fatalf("copy in a temporary editing folder: %v, opens %v", err, opened)
	}
	dst = filepath.Join(t.TempDir(), "notes.txt")
	choose()
	waitSFTP(t, state, session, func(*sftpView) bool { return len(opened) == 2 })
	if opened[1] != dst || len(state.edits.list) != 1 || state.edits.list[0].local != original {
		t.Fatalf("copy reused or replaced the synchronized edit: %v", opened)
	}
}

func TestSFTPEditCopyRequiresOneRegularRemoteFile(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	absent := func() {
		t.Helper()
		rows := state.sftpMenuRows(session, view)
		for i := range rows.count {
			if rows.entry(i).item.Label == editCopyLabel {
				t.Fatal("unexpected edit copy action")
			}
		}
	}
	clickSFTPRow(t, state, view, "docs")
	absent()
	clickSFTPRow(t, state, view, "notes.txt")
	absent()
	view.lfolder.rows = []*sftpRow{view.rows[sftpRowIndex(t, view, "notes.txt")]}
	view.local = true
	absent()
}

// A copy is never sent back, so it may exceed the 32 MiB an external edit
// reads: a 40 MiB file opens, and one past the open-as-copy bound is refused
// with the copy's own message, not the external edit's.
func TestSFTPEditCopyOverTheOpenLimitNamesTheCopy(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	source := "/home/test/notes.txt"

	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	remote.mu.Lock()
	remote.files[source] = bytes.Repeat([]byte("x"), 40<<20)
	remote.mu.Unlock()
	destination := filepath.Join(t.TempDir(), "copy.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return destination, nil }
	var opened string
	state.options.OpenPath = func(path string) error { opened = path; return nil }
	state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view)))
	waitSFTP(t, state, session, func(v *sftpView) bool { return opened != "" || v.errorText != "" })
	if opened == "" || view.errorText != "" {
		t.Fatalf("40 MiB copy: opened %q, error %q", opened, view.errorText)
	}
	if info, err := os.Stat(destination); err != nil || info.Size() != 40<<20 {
		t.Fatalf("40 MiB copy size = %v, %v", info, err)
	}
	requireEmptyDir(t, tempDir)

	remote.mu.Lock()
	remote.files[source] = nil
	delete(remote.files, source)
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "huge.bin", size: 1<<30 + 1, mode: 0o644, when: time.Unix(1_700_000_000, 0)},
	)
	remote.mu.Unlock()
	state.listSFTP(view, "/home/test")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 3 })
	clickSFTPRow(t, state, view, "huge.bin")
	state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view)))
	waitSFTP(t, state, session, func(v *sftpView) bool { return v.errorText != "" })
	if !strings.Contains(view.errorText, "huge.bin") || !strings.Contains(view.errorText, "1 GiB") {
		t.Fatalf("over-limit copy error = %q, want the copy's own 1 GiB message", view.errorText)
	}
	if strings.Contains(view.errorText, "32 MiB") {
		t.Fatalf("over-limit copy error = %q, mentions the external edit limit", view.errorText)
	}
	requireEmptyDir(t, tempDir)
}

// gatedCopyOpenRemote holds a copy's file open until the test releases it, so
// cancellation can happen while the read is waiting on the server.
type gatedCopyOpenRemote struct {
	*workbenchSFTPRemote
	opened  chan struct{}
	release chan struct{}
	once    sync.Once
}

func (remote *gatedCopyOpenRemote) Open(name string) (io.ReadCloser, error) {
	remote.once.Do(func() { close(remote.opened) })
	<-remote.release
	return remote.workbenchSFTPRemote.Open(name)
}

// Canceling an open copy is not a failed copy: the panel shows its localized
// canceled status and no error text.
func TestSFTPEditCopyCancelIsNotAnError(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	gated := &gatedCopyOpenRemote{workbenchSFTPRemote: remote, opened: make(chan struct{}), release: make(chan struct{})}
	released := false
	release := func() {
		if !released {
			released = true
			close(gated.release)
		}
	}
	t.Cleanup(release)
	view.worker.Close()
	view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return gated, nil }, nil)
	tempDir := t.TempDir()
	t.Setenv("TMPDIR", tempDir)
	state.chooseSFTPMenu(editCopyAction(t, state.sftpMenuRows(session, view)))
	select {
	case <-gated.opened:
	case <-time.After(waitBudget()):
		t.Fatal("copy did not start reading")
	}
	state.cancelSFTPOperation(view)
	release()
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && (v.status.text == state.messages.SFTPCanceled || v.errorText != "")
	})
	if view.errorText != "" {
		t.Fatalf("canceled copy error = %q, want none", view.errorText)
	}
	if view.status.text != state.messages.SFTPCanceled {
		t.Fatalf("canceled copy status = %q, want %q", view.status.text, state.messages.SFTPCanceled)
	}
	if view.editCopyTemp != "" {
		t.Fatalf("canceled copy kept temporary path %q", view.editCopyTemp)
	}
	requireEmptyDir(t, tempDir)
}
