package workbench

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

type openedPaths struct {
	paths []string
	err   error
}

func externalEditSetup(t *testing.T) (*State, *Session, *workbenchSFTPRemote, *openedPaths) {
	t.Helper()
	state, session, _, remote := openTestSFTP(t)
	opened := &openedPaths{}
	state.options.OpenPath = func(path string) error {
		opened.paths = append(opened.paths, path)
		return opened.err
	}
	state.options.EditQuietPeriod = 5 * time.Millisecond
	return state, session, remote, opened
}

func startExternalEditOf(t *testing.T, state *State, session *Session, name string) *externalEdit {
	t.Helper()
	clickSFTPRow(t, state, session.files, name)
	state.Click(hitSFTPEditExternal)
	waitFor(t, state, func() bool { return len(state.edits.list) == 1 || session.files.errorText != "" })
	if len(state.edits.list) != 1 {
		t.Fatalf("no edit started: %q", session.files.errorText)
	}
	return &state.edits.list[0]
}

func remoteText(remote *workbenchSFTPRemote, name string) string {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return string(remote.files[name])
}

func TestExternalEditSelectedFiles(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(fmt.Sprintf("unreadable=%t", broken), func(t *testing.T) {
			state, session, remote, opened := externalEditSetup(t)
			view := session.files
			remote.mu.Lock()
			for _, name := range []string{"alpha.conf", "worker.conf"} {
				remote.entries[view.path] = append(remote.entries[view.path], workbenchFileInfo{name: name, mode: 0o644})
				remote.files[view.path+"/"+name] = []byte(name)
			}
			if broken {
				delete(remote.files, view.path+"/alpha.conf")
			}
			remote.mu.Unlock()
			state.listSFTP(view, view.path)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 4 })
			for i := range view.rows {
				view.rows[i].selected = !view.rows[i].entry.IsDir()
			}
			if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuEdit] {
				t.Fatal("Edit is missing for multiple remote files")
			}
			state.chooseSFTPMenu(hitSFTPMenuEdit)
			menu := state.sftpMenuRows(session, view)
			for _, row := range menu.entries[:menu.count] {
				if row.item.ID == hitSFTPMenuEdit && !row.item.Disabled {
					t.Fatal("Edit accepted another batch while the reader was busy")
				}
			}
			// Subsequent reads must still belong to the selection that was opened.
			for i := range view.rows {
				view.rows[i].selected = false
			}
			names := []string{"alpha.conf", "notes.txt", "worker.conf"}
			if broken {
				names = names[1:]
			}
			waitFor(t, state, func() bool { return len(opened.paths) == len(names) })
			for _, name := range names {
				edit := state.editForRemote(session.ID, "/home/test/"+name)
				if edit == nil {
					t.Fatalf("missing edit for %s", name)
				}
				if err := os.WriteFile(edit.local, []byte("saved "+name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, state, func() bool {
				for _, name := range names {
					if remoteText(remote, "/home/test/"+name) != "saved "+name {
						return false
					}
				}
				return true
			})
		})
	}
}

func TestEditingInTheSystemEditorSendsEverySaveBack(t *testing.T) {
	state, session, remote, opened := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	if len(opened.paths) != 1 || opened.paths[0] != edit.local || !strings.HasSuffix(edit.local, "notes.txt") {
		t.Fatalf("opened %v for %q", opened.paths, edit.local)
	}
	data, err := os.ReadFile(edit.local)
	if err != nil || string(data) != "hello world" {
		t.Fatalf("local copy %q, %v", data, err)
	}
	// Windows reports no Unix permission bits; its folders are private to the
	// profile that made them.
	if info, _ := os.Stat(edit.dir); info == nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the folder is not private: %v", info)
	}

	// Looking at an unchanged file sends nothing.
	time.Sleep(30 * time.Millisecond)
	state.Wake()
	if remoteText(remote, "/home/test/notes.txt") != "hello world" || session.files.status == fmt.Sprintf(state.messages.Tools.ExtEditSentFmt, "notes.txt") {
		t.Fatal("an untouched file was sent")
	}

	if err := os.WriteFile(edit.local, []byte("edited elsewhere\n中文\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "edited elsewhere\n中文\n" && !state.edits.list[0].saving
	})
	// The save reads the folder again; the message must outlast that reading,
	// not only the moment before it lands.
	waitFor(t, state, func() bool {
		return len(session.files.prefetching) == 0 && sftpRowSize(session.files, "notes.txt") == int64(len("edited elsewhere\n中文\n"))
	})
	if session.files.status != fmt.Sprintf(state.messages.Tools.ExtEditSentFmt, "notes.txt") {
		t.Fatalf("status %q", session.files.status)
	}
	if len(state.fileNotices.items) == 0 {
		t.Fatal("sending an edit back did not report success")
	}
	notice := state.fileNotices.items[len(state.fileNotices.items)-1]
	if notice.title != "notes.txt" || notice.detail != fmt.Sprintf(state.messages.Tools.ExtEditSentFmt, "notes.txt") || notice.kind != components.ToastSuccess {
		t.Fatalf("send notice = %+v", notice)
	}

	// A second save goes on the identity the first one left, with no conflict.
	if err := os.WriteFile(edit.local, []byte("second save\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return remoteText(remote, "/home/test/notes.txt") == "second save\n" })
	if state.modal != modalNone {
		t.Fatalf("modal %d", state.modal)
	}
}

// sftpRowSize is the size the list shows for name, or -1 when it shows no such row.
func sftpRowSize(view *sftpView, name string) int64 {
	for _, row := range view.rows {
		if row.entry.Name == name {
			return row.entry.Size
		}
	}
	return -1
}

func TestTheSentMessageOutlastsTheListingInFlightAndTheReadAfterIt(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	view := session.files
	const sent = "sent while the folder was being listed\n"
	// The listing below reads the folder as it was before the save; the read
	// the save asks for afterwards sees the new size.
	var reads atomic.Int32
	remote.mu.Lock()
	remote.onRead = func(dir string) {
		if dir != "/home/test" || reads.Add(1) != 2 {
			return
		}
		remote.mu.Lock()
		defer remote.mu.Unlock()
		entries := remote.entries[dir]
		for index, entry := range entries {
			if entry.Name() == "notes.txt" {
				info := entry.(workbenchFileInfo)
				info.size = int64(len(sent))
				entries[index] = info
			}
		}
		remote.files["/home/test/notes.txt"] = []byte(sent)
	}
	remote.mu.Unlock()
	state.listSFTP(view, "/home/test")
	if !view.busy || view.navigation.path != "/home/test" {
		t.Fatalf("listing did not start: busy=%t navigation=%q", view.busy, view.navigation.path)
	}
	// The send's answer arrives while that listing is in flight.
	edit.saving, edit.sending = true, edit.seenSum
	state.externalEditResult(session, view, sftpclient.Result{Operation: sftpclient.OperationSaveText, Path: "/home/test/notes.txt"})
	want := fmt.Sprintf(state.messages.Tools.ExtEditSentFmt, "notes.txt")
	if view.status != want || view.refreshAfterListing != "/home/test" {
		t.Fatalf("status %q, refresh after listing %q", view.status, view.refreshAfterListing)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.refreshAfterListing == "" && len(view.prefetching) == 0 && sftpRowSize(view, "notes.txt") == int64(len(sent))
	})
	if view.status != want {
		t.Fatalf("status %q after the folder was read again", view.status)
	}
}

func TestAFileThatChangedOnTheServerIsNotReplacedUnasked(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("someone else\n")
	remote.mu.Unlock()
	if err := os.WriteFile(edit.local, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return state.modal == modalForm })
	if state.form.title != state.messages.Tools.ExtEditConflictTitle || remoteText(remote, "/home/test/notes.txt") != "someone else\n" {
		t.Fatalf("form %q, remote %q", state.form.title, remoteText(remote, "/home/test/notes.txt"))
	}

	// Keeping: nothing is sent, and the next save asks again.
	state.Click(hitFormCancel)
	time.Sleep(30 * time.Millisecond)
	state.Wake()
	if state.modal != modalNone || remoteText(remote, "/home/test/notes.txt") != "someone else\n" {
		t.Fatalf("keeping: modal %d, remote %q", state.modal, remoteText(remote, "/home/test/notes.txt"))
	}
	if err := os.WriteFile(edit.local, []byte("mine again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return state.modal == modalForm })

	// Replacing: the server's file is read again for its identity, then sent over.
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return remoteText(remote, "/home/test/notes.txt") == "mine again\n" })
}

func TestExternalEditConflictWaitsForTheNextFileInTheBatch(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	view := session.files
	first, next := "/home/test/notes.txt", "/home/test/docs/guide.md"
	state.openNextExternalEdit(session, view, []string{first, next})
	// Deliver the first file and leave the second read pending in the UI.
	timer := time.NewTimer(waitBudget())
	defer timer.Stop()
	for state.editForRemote(session.ID, first) == nil {
		select {
		case result := <-view.worker.Results():
			state.externalEditResult(session, view, result)
		case <-timer.C:
			t.Fatal("the first file did not open")
		}
	}
	if !state.edits.opening.active || state.edits.opening.remote != next {
		t.Fatal("the second file should still be opening")
	}

	edit := state.editForRemote(session.ID, first)
	if err := os.WriteFile(edit.local, []byte("local changes"), 0600); err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.files[first] = []byte("remote changes")
	remote.mu.Unlock()
	edit.saving = true
	state.externalEditResult(session, view, sftpclient.Result{
		Operation: sftpclient.OperationSaveText, Path: first, Err: sftpclient.ErrRemoteChanged,
	})
	state.askExternalConflict()
	state.Click(hitFormSubmit)
	if state.modal != modalForm || state.form.dialogError == "" || !edit.conflicted || !edit.asking {
		t.Fatalf("Replace during the batch should keep the conflict visible with feedback: modal=%v, error=%q", state.modal, state.form.dialogError)
	}
	if got := remoteText(remote, first); got != "remote changes" {
		t.Fatalf("remote file changed while the reader was occupied: %q", got)
	}
	waitFor(t, state, func() bool { return state.editForRemote(session.ID, next) != nil })
	state.Click(hitFormSubmit)
	waitFor(t, state, func() bool { return remoteText(remote, first) == "local changes" })
}

func TestAFileTheSystemWouldRunIsNotOpenedAsAnEdit(t *testing.T) {
	state, session, _, opened := externalEditSetup(t)
	opened.err = fmt.Errorf("%w: notes.txt", app.ErrExecutablePath)
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPEditExternal)
	waitFor(t, state, func() bool { return session.files.errorText != "" })
	if session.files.errorText != state.messages.Tools.ExtEditRefused || len(state.edits.list) != 0 {
		t.Fatalf("error %q, %d edits", session.files.errorText, len(state.edits.list))
	}
	if len(opened.paths) != 1 {
		t.Fatalf("opened %v", opened.paths)
	}
	if _, err := os.Stat(opened.paths[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the temporary copy of a refused file stays: %v", err)
	}
}

func TestContentThatIsNotTextIsNotSentBack(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	if err := os.WriteFile(edit.local, []byte{0xff, 0xfe, 0x00, 'x'}, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return session.files.errorText != "" })
	if remoteText(remote, "/home/test/notes.txt") != "hello world" || !strings.Contains(session.files.errorText, "UTF-8") {
		t.Fatalf("remote %q, error %q", remoteText(remote, "/home/test/notes.txt"), session.files.errorText)
	}
}

func TestClosingTheSessionRemovesTheTemporaryCopyAndStopsLooking(t *testing.T) {
	state, session, _, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	dir := edit.dir
	watch := edit.watch
	if watch == nil {
		t.Fatal("nothing is watching the open edit")
	}
	state.closeSession(session.ID)
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the folder stays: %v", err)
	}
	if len(state.edits.list) != 0 {
		t.Fatalf("%d edits", len(state.edits.list))
	}
}

func TestAnEditOfTheSameFileIsNotOpenedTwice(t *testing.T) {
	state, session, _, opened := externalEditSetup(t)
	startExternalEditOf(t, state, session, "notes.txt")
	state.Click(hitSFTPEditExternal)
	waitFor(t, state, func() bool { return len(opened.paths) == 2 })
	if len(state.edits.list) != 1 || opened.paths[0] != opened.paths[1] {
		t.Fatalf("%d edits, opened %v", len(state.edits.list), opened.paths)
	}
}

// Asking for a file again reads it again: the copy made earlier is only what the
// server had then. The copy being replaced is not a save, so nothing goes back.
func TestOpeningAnIdleEditAgainBringsItUpToDate(t *testing.T) {
	state, session, remote, opened := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	local := edit.local
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("changed on the server\n")
	remote.mu.Unlock()

	state.Click(hitSFTPEditExternal)
	waitFor(t, state, func() bool { return len(opened.paths) == 2 })
	if len(state.edits.list) != 1 || opened.paths[1] != local {
		t.Fatalf("%d edits, opened %v", len(state.edits.list), opened.paths)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "changed on the server\n" {
		t.Fatalf("the copy was not refreshed: %q, %v", data, err)
	}
	time.Sleep(30 * time.Millisecond)
	state.Wake()
	if state.modal != modalNone || state.edits.list[0].saving || state.edits.list[0].dirty ||
		remoteText(remote, "/home/test/notes.txt") != "changed on the server\n" {
		t.Fatalf("refreshing was taken for a save: modal %d, remote %q", state.modal, remoteText(remote, "/home/test/notes.txt"))
	}

	// The refreshed copy is the base of the next save.
	if err := os.WriteFile(local, []byte("after refresh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return remoteText(remote, "/home/test/notes.txt") == "after refresh\n" })
	if state.modal != modalNone {
		t.Fatalf("modal %d", state.modal)
	}
}

// A copy the user deleted must not leave the file unopenable: asking again
// downloads it again instead of handing the editor a path that is gone.
func TestOpeningAnEditWhoseCopyWasDeletedDownloadsItAgain(t *testing.T) {
	state, session, remote, opened := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	if err := os.Remove(edit.local); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	state.Wake()

	state.Click(hitSFTPEditExternal)
	waitFor(t, state, func() bool { return len(opened.paths) == 2 || session.files.errorText != "" })
	if session.files.errorText != "" || len(state.edits.list) != 1 {
		t.Fatalf("error %q, %d edits", session.files.errorText, len(state.edits.list))
	}
	local := state.edits.list[0].local
	if opened.paths[1] != local {
		t.Fatalf("opened %v, edit at %q", opened.paths, local)
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "hello world" {
		t.Fatalf("downloaded copy %q, %v", data, err)
	}
	if err := os.WriteFile(local, []byte("saved again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return remoteText(remote, "/home/test/notes.txt") == "saved again\n" })
}

func TestLocalNamesKeepTheExtensionAndDropTheDangerousCharacters(t *testing.T) {
	for remote, want := range map[string]string{
		"/etc/nginx/nginx.conf": "nginx.conf",
		"/tmp/ok name.sh":       "ok name.sh",
	} {
		if got := safeLocalName(remote); got != want {
			t.Errorf("%q -> %q, want %q", remote, got, want)
		}
	}
	// A name that had to change keeps its extension last and a digest of the
	// original, so a:b and a*b cannot land on one local name.
	dangerous := safeLocalName("/tmp/a:b*c?.txt")
	if strings.ContainsAny(dangerous, `<>:"/\|?*`) || !strings.HasSuffix(dangerous, ".txt") || !strings.Contains(dangerous, "~") {
		t.Errorf("dangerous name = %q", dangerous)
	}
	if safeLocalName("/tmp/a:b.txt") == safeLocalName("/tmp/a*b.txt") {
		t.Error("distinct remote names share one local name")
	}
	if got := safeLocalName("/tmp/.."); !strings.HasPrefix(got, "file") {
		t.Errorf("parent name -> %q", got)
	}
}

// The system editor's copy is the only thing a save touches, so a save that did
// not reach the server must be said out loud and must not be replaced by asking
// for the file again: what the editor showed would then quietly become stale.
func TestASaveThatCannotBeSentIsReportedAndItsCopyIsKept(t *testing.T) {
	state, session, remote, opened := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	refuseReplacing(t, remote, "/home/test/notes.txt")
	if err := os.WriteFile(edit.local, []byte("not sent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		return !state.edits.list[0].saving && session.files.errorText != ""
	})
	if got := remoteText(remote, "/home/test/notes.txt"); got != "hello world" {
		t.Fatalf("the server was changed by a failed save: %q", got)
	}
	if !strings.Contains(session.files.errorText, "notes.txt") {
		t.Fatalf("the failure did not name the file: %q", session.files.errorText)
	}
	if len(state.fileNotices.items) == 0 {
		t.Fatal("a save that did not reach the server said nothing")
	}
	notice := state.fileNotices.items[len(state.fileNotices.items)-1]
	if notice.detail != session.files.errorText || notice.kind != components.ToastError {
		t.Fatalf("failure notice = %+v, panel said %q", notice, session.files.errorText)
	}

	// Asking for the file again warns that the copy here is ahead of the
	// server, and still opens that copy: the editor has the user's text.
	state.Click(hitSFTPEditExternal)
	want := fmt.Sprintf(state.messages.Tools.ExtEditUnsentFmt, "notes.txt")
	if session.files.errorText != want {
		t.Fatalf("reopening an unsent copy said %q, want %q", session.files.errorText, want)
	}
	if len(opened.paths) != 2 || opened.paths[1] != edit.local {
		t.Fatalf("reopened %v", opened.paths)
	}

	// Once a save does reach the server the copy is no longer unsent.
	allowReplacing(remote)
	if err := os.WriteFile(edit.local, []byte("second save\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "second save\n" && !state.edits.list[0].saving
	})
	if externalEditHeldLocally(&state.edits.list[0]) {
		t.Fatal("a save that reached the server left the copy ahead of it")
	}
	state.Click(hitSFTPEditExternal)
	if session.files.errorText != "" {
		t.Fatalf("a copy the server has was still warned about: %q", session.files.errorText)
	}
}

// A connection that ends with the save in flight publishes no answer, so the
// edit would wait for it forever and every later save would be skipped.
func TestASaveWhoseWorkerEndedIsSentAgain(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	edit.saving, edit.worker = true, deadSFTPWorker()
	if err := os.WriteFile(edit.local, []byte("sent after the worker ended\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		e := &state.edits.list[0]
		return remoteText(remote, "/home/test/notes.txt") == "sent after the worker ended\n" && !e.saving && e.worker == nil
	})
	if externalEditHeldLocally(&state.edits.list[0]) {
		t.Fatal("the retried send left the copy ahead of the server")
	}
}

// A read whose worker died is answered nowhere either; without dropping it no
// later edit of the run could start.
func TestAnOpenWhoseWorkerEndedDoesNotBlockTheNextOne(t *testing.T) {
	state, session, _, _ := externalEditSetup(t)
	state.edits.opening.active = true
	state.edits.opening.session = session.ID
	state.edits.opening.remote = "/home/test/notes.txt"
	state.edits.opening.worker = deadSFTPWorker()
	startExternalEditOf(t, state, session, "notes.txt")
	if len(state.edits.list) != 1 {
		t.Fatalf("%d edits", len(state.edits.list))
	}
}

// A file the user kept over a conflict is still only in the local copy, and
// asking for it again says so instead of passing that copy off as the server's.
func TestKeepingTheLocalVersionLeavesTheCopyAheadOfTheServer(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("someone else\n")
	remote.mu.Unlock()
	if err := os.WriteFile(edit.local, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return state.modal == modalForm })
	state.Click(hitFormCancel)
	if !externalEditHeldLocally(&state.edits.list[0]) {
		t.Fatal("keeping the local version left the copy looking like the server's")
	}
	if got := remoteText(remote, "/home/test/notes.txt"); got != "someone else\n" {
		t.Fatalf("keeping the local version wrote the server: %q", got)
	}
	state.Click(hitSFTPEditExternal)
	want := fmt.Sprintf(state.messages.Tools.ExtEditUnsentFmt, "notes.txt")
	if session.files.errorText != want {
		t.Fatalf("reopening the kept copy said %q, want %q", session.files.errorText, want)
	}
}

func deadSFTPWorker() *sftpclient.Worker {
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		return nil, errors.New("gone")
	}, func() {})
	worker.Close()
	<-worker.Done()
	return worker
}

// refuseReplacing makes the server refuse every write onto one file, the way a
// full disk or a filesystem that rejects the temporary sibling does, so the save
// has to give up instead of falling back to writing the file itself.
func refuseReplacing(t *testing.T, remote *workbenchSFTPRemote, remotePath string) {
	t.Helper()
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.replaceErr == nil {
		remote.replaceErr = map[string]error{}
	}
	remote.replaceErr[remotePath] = errors.New("no space left on device")
}

func allowReplacing(remote *workbenchSFTPRemote) {
	remote.mu.Lock()
	remote.replaceErr = nil
	remote.mu.Unlock()
}

func TestEditingSameSizeAndTimestampSendsSaveBack(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	info, err := os.Stat(edit.local)
	if err != nil {
		t.Fatal(err)
	}
	originalTime := info.ModTime()

	// Replace "hello world" (11 bytes) with "HELLO WORLD" (11 bytes, same size)
	// and restore original timestamp to simulate filesystem timestamp granularity.
	if err := os.WriteFile(edit.local, []byte("HELLO WORLD"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(edit.local, originalTime, originalTime)

	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "HELLO WORLD" && !state.edits.list[0].saving
	})
}

func TestRevertingWhileAnExternalSaveIsInFlightStillSendsTheRevert(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	remote.mu.Lock()
	locked := true
	defer func() {
		if locked {
			remote.mu.Unlock()
		}
	}()
	if err := os.WriteFile(edit.local, []byte("pending change"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return edit.saving })
	if err := os.WriteFile(edit.local, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	original := sha256.Sum256([]byte("hello world"))
	waitFor(t, state, func() bool { return edit.seenSum == original && edit.dirty })
	remote.mu.Unlock()
	locked = false
	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "hello world" && !edit.saving && edit.synced == original
	})
}

func TestExternalEditRetriesAFailedSaveWithoutAnotherEdit(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	refuseReplacing(t, remote, "/home/test/notes.txt")
	if err := os.WriteFile(edit.local, []byte("retry this save"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return !edit.saving && edit.retryWait > 0 })
	allowReplacing(remote)
	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "retry this save" && !edit.saving
	})
}

func TestAnUncertainSaveDoesNotLoseARevertedLocalCopy(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("save completed without a reply")
	remote.mu.Unlock()
	edit.saving = true
	edit.sending = sha256.Sum256([]byte("save completed without a reply"))
	state.externalEditResult(session, session.files, sftpclient.Result{
		Operation: sftpclient.OperationSaveText,
		Path:      "/home/test/notes.txt",
		Err:       errors.New("connection interrupted before the reply"),
	})
	waitFor(t, state, func() bool { return state.modal == modalForm })
	if got := remoteText(remote, "/home/test/notes.txt"); got != "save completed without a reply" {
		t.Fatalf("an uncertain save silently replaced the server: %q", got)
	}
	local, err := os.ReadFile(edit.local)
	if err != nil || string(local) != "hello world" {
		t.Fatalf("the local version was lost: %q, %v", local, err)
	}
}

func TestKeepingARevertedCopyStillReportsTheServerConflict(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte("changed by another user")
	remote.mu.Unlock()
	if err := os.WriteFile(edit.local, []byte("my change"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return state.modal == modalForm })
	if err := os.WriteFile(edit.local, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Click(hitFormCancel)
	if !externalEditHeldLocally(edit) {
		t.Fatal("the kept local version was mistaken for the changed server version")
	}
	if got := remoteText(remote, "/home/test/notes.txt"); got != "changed by another user" {
		t.Fatalf("keeping a local copy changed the server: %q", got)
	}
}

// An open edit the editor leaves alone costs nothing: no wake is asked for and
// no read runs until the folder reports a write, and one write asks for the read
// and the quiet-period look that sends it, no more.
func TestAnUntouchedExternalEditSchedulesNothing(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	var mu sync.Mutex
	var asked []time.Duration
	state.options.PostAfter = func(d time.Duration, fn func()) func() {
		mu.Lock()
		asked = append(asked, d)
		mu.Unlock()
		return func() {}
	}
	edit := startExternalEditOf(t, state, session, "notes.txt")
	settle := func() int {
		for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline); {
			state.Wake()
			time.Sleep(5 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}
	// A platform may report the copy's own creation once, just after the watch
	// opens; reading it finds nothing new. What must not happen is a wake that
	// comes back on its own.
	opened := settle()
	if idle := settle(); idle != opened || edit.looking || !edit.lookAt.IsZero() {
		t.Fatalf("an untouched edit kept asking for wakes: %d then %d, looking=%v lookAt=%v", opened, idle, edit.looking, edit.lookAt)
	}
	if err := os.WriteFile(edit.local, []byte("written once"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		return remoteText(remote, "/home/test/notes.txt") == "written once" && !state.edits.list[0].saving
	})
}

func TestOversizedExternalEditIsReportedAndCanBeCorrected(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	edit := startExternalEditOf(t, state, session, "notes.txt")
	if err := os.WriteFile(edit.local, []byte(strings.Repeat("x", sftpclient.MaxEditFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return edit.badFile && session.files.errorText != "" })
	if got := remoteText(remote, "/home/test/notes.txt"); got != "hello world" {
		t.Fatalf("oversized edit changed the server: %q", got)
	}
	if err := os.WriteFile(edit.local, []byte("fixed"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return remoteText(remote, "/home/test/notes.txt") == "fixed" })
}

// A spreadsheet is not text, and often passes the text limit too. It still opens
// in the system's editor, and what the editor saves reaches the server unchanged,
// byte for byte (issue #1031).
func TestAFileThatIsNotTextOpensAndSavesBackAsBytes(t *testing.T) {
	state, session, remote, opened := externalEditSetup(t)
	original := append([]byte("PK\x03\x04\x00\xff\xfe"), make([]byte, sftpclient.MaxEditFileBytes+10)...)
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = original
	remote.mu.Unlock()

	edit := startExternalEditOf(t, state, session, "notes.txt")
	if !edit.binary || len(opened.paths) != 1 {
		t.Fatalf("binary %v, opened %v, error %q", edit.binary, opened.paths, session.files.errorText)
	}
	if data, err := os.ReadFile(edit.local); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("local copy differs from the server's bytes: %d bytes, %v", len(data), err)
	}

	saved := append([]byte("PK\x03\x04\x00\x80"), make([]byte, 4096)...)
	if err := os.WriteFile(edit.local, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return bytes.Equal(remote.files["/home/test/notes.txt"], saved) && !state.edits.list[0].saving
	})
	if session.files.status != fmt.Sprintf(state.messages.Tools.ExtEditSentFmt, "notes.txt") {
		t.Fatalf("status %q", session.files.status)
	}

	// The next save goes on the identity the first one left, with no conflict.
	again := append([]byte{0, 1, 2}, saved...)
	if err := os.WriteFile(edit.local, again, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return bytes.Equal(remote.files["/home/test/notes.txt"], again)
	})
	if state.modal != modalNone {
		t.Fatalf("modal %d", state.modal)
	}
}

func TestABinaryFileThatChangedOnTheServerIsNotReplacedUnasked(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte{0xff, 0x00, 0x01}
	remote.mu.Unlock()
	edit := startExternalEditOf(t, state, session, "notes.txt")
	someone := []byte{0xfe, 0x00, 0x02}
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = someone
	remote.mu.Unlock()
	if err := os.WriteFile(edit.local, []byte{0xff, 0x00, 0x03}, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return state.modal == modalForm })
	if state.form.title != state.messages.Tools.ExtEditConflictTitle {
		t.Fatalf("form %q", state.form.title)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if !bytes.Equal(remote.files["/home/test/notes.txt"], someone) {
		t.Fatalf("the server's file was replaced: %v", remote.files["/home/test/notes.txt"])
	}
}

func TestABinaryEditPastTheLimitIsReportedAndNotSent(t *testing.T) {
	state, session, remote, _ := externalEditSetup(t)
	remote.mu.Lock()
	remote.files["/home/test/notes.txt"] = []byte{0xff, 0x00, 0x01}
	remote.mu.Unlock()
	edit := startExternalEditOf(t, state, session, "notes.txt")
	if err := os.WriteFile(edit.local, make([]byte, sftpclient.MaxExternalEditBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, state, func() bool { return edit.badFile && session.files.errorText != "" })
	if session.files.errorText != fmt.Sprintf(state.messages.Tools.ExtEditTooLargeFmt, "notes.txt") {
		t.Fatalf("error %q", session.files.errorText)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if !bytes.Equal(remote.files["/home/test/notes.txt"], []byte{0xff, 0x00, 0x01}) {
		t.Fatal("an oversized file changed the server")
	}
}
