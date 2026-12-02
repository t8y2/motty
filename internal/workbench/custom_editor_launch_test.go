package workbench

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
)

// customEditorTestExecutable is a configured program the platform accepts:
// Windows names one by its .exe suffix, and a platform that runs no custom
// editor at all cannot test a launch, so those tests skip there.
func customEditorTestExecutable(t *testing.T) string {
	t.Helper()
	if !customEditorSupported() {
		t.Skip("this platform runs no custom executable editor")
	}
	return filepath.Join(t.TempDir(), "Editor"+customEditorExtension())
}

// blockingLauncher stands in for a platform launch that takes as long as the
// application on the other end feels like: it reports what it was asked to start,
// waits for the test to let it go, and reports that it is done, so a test can tell
// that the report of a failure arrived.
type blockingLauncher struct {
	launched chan [2]string
	release  chan struct{}
	done     chan struct{}
	err      error
}

func newBlockingLauncher(err error) *blockingLauncher {
	return &blockingLauncher{launched: make(chan [2]string, 4), release: make(chan struct{}), done: make(chan struct{}), err: err}
}

func (launcher *blockingLauncher) launch(executable, path string) error {
	launcher.launched <- [2]string{executable, path}
	<-launcher.release
	close(launcher.done)
	return launcher.err
}

func (launcher *blockingLauncher) finish(t *testing.T) {
	t.Helper()
	close(launcher.release)
	select {
	case <-launcher.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the launch never returned")
	}
}

// runWithin runs action and fails unless it returns before the deadline: an
// action that waits for another application holds a window thread, and a window
// thread that never comes back is the freeze the file manager was reported with.
func runWithin(t *testing.T, budget time.Duration, what string, action func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		action()
	}()
	select {
	case <-done:
	case <-time.After(budget):
		t.Fatalf("%s waited for the program it started", what)
	}
}

// handOverFolder asks the panel's More menu to open the folder in the configured
// executable, the way the menu row does.
func handOverFolder(t *testing.T, state *State, view *sftpView, session *Session) {
	t.Helper()
	runWithin(t, 2*time.Second, "opening the folder in the custom editor", func() {
		state.clickSFTPPanelHeaderAction(session, view, hitSFTPHeaderEditor)
	})
}

func TestCustomEditorFolderLaunchIsHandedOffWithoutWaiting(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openLocalPane(t, state, session, localFixture(t))
	executable := customEditorTestExecutable(t)
	state.defaultEditor, state.customEditorPath = editorCustom, executable
	launcher := newBlockingLauncher(nil)
	state.options.LaunchCustomEditor = launcher.launch

	handOverFolder(t, state, view, session)
	select {
	case got := <-launcher.launched:
		if got[0] != executable || got[1] != view.lfolder.path {
			t.Fatalf("launch = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the configured executable was never asked to open the folder")
	}

	// The window keeps painting and taking clicks while the other application is
	// still starting: nothing about the panel waits for it.
	if _, texts := paintedTexts(state); !contains(texts, "report.txt") {
		t.Fatal("the file list stopped painting while the editor was starting")
	}
	clickSFTPLocalRow(t, state, view, "Zeta.txt")
	if count, entry := selectedSFTP(view); count != 1 || entry.Name != "Zeta.txt" {
		t.Fatalf("the list did not take a click while the editor was starting: %d, %q", count, entry.Name)
	}

	launcher.finish(t)
	state.Wake()
	if len(state.fileNotices.items) != 0 {
		t.Fatalf("a started editor was reported as a failure: %+v", state.fileNotices.items)
	}
}

func TestCustomEditorLaunchFailureIsAToast(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openLocalPane(t, state, session, localFixture(t))
	state.defaultEditor, state.customEditorPath = editorCustom, customEditorTestExecutable(t)
	launcher := newBlockingLauncher(errors.New("no such application"))
	state.options.LaunchCustomEditor = launcher.launch

	handOverFolder(t, state, view, session)
	launcher.finish(t)
	waitFor(t, state, func() bool { return len(state.fileNotices.items) > 0 })
	notice := state.fileNotices.items[0]
	if notice.kind != components.ToastError || !strings.Contains(notice.detail, "no such application") {
		t.Fatalf("launch failure notice = %+v", notice)
	}
}

// Opening a file from the list with the custom editor is the same handoff: the
// press returns, and the failure, when there is one, arrives as a notice.
func TestCustomEditorFileOpenFromTheListDoesNotWait(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openLocalPane(t, state, session, localFixture(t))
	state.defaultEditor, state.customEditorPath = editorCustom, customEditorTestExecutable(t)
	launcher := newBlockingLauncher(errors.New("launch refused"))
	state.options.LaunchCustomEditor = launcher.launch
	clickSFTPLocalRow(t, state, view, "report.txt")

	runWithin(t, 2*time.Second, "opening a file in the custom editor", func() {
		state.Click(hitSFTPEditExternal)
	})
	launcher.finish(t)
	waitFor(t, state, func() bool { return len(state.fileNotices.items) > 0 })
	if notice := state.fileNotices.items[0]; notice.kind != components.ToastError || !strings.Contains(notice.detail, "launch refused") {
		t.Fatalf("launch failure notice = %+v", notice)
	}
}
