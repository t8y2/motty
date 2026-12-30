package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
)

// paintedRect is the rectangle of the hit an identity names in the last painted
// frame: where a test points the pointer at it.
func paintedRect(t *testing.T, view *headless.Session, id gfx.ID) gfx.Rect {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			return hit.Bounds
		}
	}
	t.Fatalf("%v is not painted", id)
	return gfx.Rect{}
}

// wholeOf is the selection that selects the editor's whole value.
func wholeOf(editor *text.Editor) text.Range {
	return text.Range{Start: 0, End: editor.RuneCount()}
}

// A form's path field selects the whole path when the dialog opens with the
// keyboard in it: the path is ready to be typed or pasted over.
func TestTheFormPathFieldSelectsItsPathWhenItTakesTheKeyboard(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshAgent = agentChoice{kind: agentKindCustom, path: "/run/user/1000/agent.sock"}
	state.openSSHAgentPathForm()
	if state.modal != modalForm || state.form.count != 1 {
		t.Fatalf("agent path form: modal=%v fields=%d, want one field", state.modal, state.form.count)
	}
	editor := &state.form.fields[0].editor

	view := openWorkbenchHeadless(t, state)
	whole := wholeOf(editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the path field the form focused selected %+v, want the whole path %+v", got, whole)
	}

	// The press in the field that already has the keyboard places the caret
	// where the user pressed, so the path can be edited in place.
	clickRectCenter(t, view, paintedRect(t, view, hitFormFieldList.At(0)))
	if got := editor.Selection(); got == whole || got.Start != got.End {
		t.Fatalf("a press in the focused path field selected %+v, want the caret it placed", got)
	}
}

// Typing over the selected path replaces it, and the form reads what the field
// took: the selection is the editor's, not a copy of it.
func TestTheFormPathFieldKeepsItsValue(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshAgent = agentChoice{kind: agentKindCustom, path: "/run/user/1000/agent.sock"}
	state.openSSHAgentPathForm()
	view := openWorkbenchHeadless(t, state)
	if err := view.Type("/tmp/agent.sock"); err != nil {
		t.Fatal(err)
	}
	if got := state.form.value(0); got != "/tmp/agent.sock" {
		t.Fatalf("typed value = %q, want the form to read what the field took", got)
	}
}

// Clicking a path field of a form selects the whole path: the press enters the
// field, and Viva selects there before the field paints.
func TestClickingAPathFieldSelectsTheWholePath(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure(state.sync)
	if state.form.count != 5 {
		t.Fatalf("sync form has %d fields, want 5", state.form.count)
	}
	// The path field is neither the form's first field nor focused: the click is
	// the press that enters it.
	editor := &state.form.fields[3].editor
	id := hitFormFieldList.At(3)
	whole := wholeOf(editor)
	if editor.RuneCount() == 0 {
		t.Fatal("the sync form's path field is empty")
	}

	view := openWorkbenchHeadless(t, state)
	target := paintedRect(t, view, id)
	clickRectCenter(t, view, target)
	if got := editor.Selection(); got != whole {
		t.Fatalf("clicking the path field selected %+v, want the whole path %+v", got, whole)
	}

	// A second press in the field that already has the keyboard keeps the caret
	// the engine placed where the user pressed.
	clickRectCenter(t, view, target)
	got := editor.Selection()
	if got == whole || got.Start != got.End {
		t.Fatalf("a second click selected %+v, want the caret it placed", got)
	}
}

// A press in a path field the dialog already focused places the caret instead
// of selecting the path again.
func TestClickingAFocusedPathFieldKeepsTheCaret(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshAgent = agentChoice{kind: agentKindCustom, path: "/run/user/1000/agent.sock"}
	state.openSSHAgentPathForm()
	editor := &state.form.fields[0].editor
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the form's opening focus selected %+v, want the whole path %+v", got, whole)
	}
	clickRectCenter(t, view, paintedRect(t, view, hitFormFieldList.At(0)))
	if got := editor.Selection(); got == whole || got.Start != got.End {
		t.Fatalf("clicking the focused path field selected %+v, want the caret the press placed", got)
	}
}

// Tabbing into a path field selects the whole path with no press at all.
func TestTabbingIntoAPathFieldSelectsThePath(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure(state.sync)
	editor := &state.form.fields[3].editor
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	// The form opens on its first field; Tab reaches the path field after the
	// controls before it.
	clickRectCenter(t, view, paintedRect(t, view, hitFormFieldList.At(0)))
	tabTo(t, view, hitFormFieldList.At(3))
	if got := editor.Selection(); got != whole {
		t.Fatalf("the path field Tab entered selected %+v, want the whole path %+v", got, whole)
	}
}

// tabTo presses Tab until the keyboard is in the control id names, and fails
// when the tab ring does not reach it.
func tabTo(t *testing.T, view *headless.Session, id gfx.ID) {
	t.Helper()
	for range 40 {
		if view.Snapshot().Focused == id {
			return
		}
		if err := view.Keys("tab"); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("Tab never reached %v; focus is %v", id, view.Snapshot().Focused)
}

// The path field Tab enters under the resting pointer keeps the caret of the
// press that follows: that press is the user placing the caret, not the one
// that entered the field under the pointer.
func TestAPathFieldTabbedIntoUnderThePointerKeepsTheNextPressCaret(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure(state.sync)
	editor := &state.form.fields[3].editor
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	clickRectCenter(t, view, paintedRect(t, view, hitFormFieldList.At(0)))
	path := paintedRect(t, view, hitFormFieldList.At(3))
	if err := view.Move(path.X+path.Width/2, path.Y+path.Height/2); err != nil {
		t.Fatal(err)
	}
	tabTo(t, view, hitFormFieldList.At(3))
	if got := editor.Selection(); got != whole {
		t.Fatalf("the field Tab entered under the pointer selected %+v, want the whole path %+v", got, whole)
	}
	clickRectCenter(t, view, path)
	if got := editor.Selection(); got == whole || got.Start != got.End {
		t.Fatalf("the press under the pointer selected %+v, want the caret it placed", got)
	}
}

// A drag of a press in the path field is the user's own range: it replaces the
// whole-path selection of the press that entered the field.
func TestDraggingInsideAPathFieldKeepsTheUsersRange(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure(state.sync)
	editor := &state.form.fields[3].editor
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	path := paintedRect(t, view, hitFormFieldList.At(3))
	from, to := path.X+path.Width*0.3, path.X+path.Width*0.8
	if err := view.Press(from, path.Y+path.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := editor.Selection(); got != whole {
		t.Fatalf("the entering press selected %+v, want the whole path %+v", got, whole)
	}
	if err := view.Move(to, path.Y+path.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(to, path.Y+path.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := editor.Selection(); got == whole || got.Start == got.End {
		t.Fatalf("the drag selected %+v, want the range the user dragged", got)
	}
}

// A double click in the path field takes the word under the pointer instead of
// the whole path the field selected when it took the keyboard.
func TestDoubleClickingAPathFieldTakesItsWord(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure(state.sync)
	editor := &state.form.fields[3].editor
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	path := paintedRect(t, view, hitFormFieldList.At(3))
	clickRectCenter(t, view, path)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the entering press selected %+v, want the whole path %+v", got, whole)
	}
	if err := view.DoubleClick(path.X+path.Width/2, path.Y+path.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := editor.Selection(); got == whole || got.Start == got.End {
		t.Fatalf("the double click selected %+v, want the word it took", got)
	}
}

// The file panel's address box is a path field: a press on the breadcrumbs opens
// it with the whole path selected, and a press in the open field places the
// caret.
func TestClickingTheFilePathBoxSelectsTheWholePath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openWorkbenchHeadless(t, state)
	folder := session.files.active()
	if folder.path == "" {
		t.Fatal("the file panel shows no folder")
	}

	clickRectCenter(t, view, paintedRect(t, view, hitSFTPPathEdit))
	editor := folder.pathInput()
	whole := wholeOf(editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the opened path field selected %+v, want the whole path %+v", got, whole)
	}

	// Later presses in the box are the platform editor's (the box paints with
	// PlatformEditing), as they were before the selection moved into Viva; the
	// headed tests of a self-painted path field cover the caret press.
}

// The move dialog's destination field is a path: it opens with the whole
// destination selected.
func TestTheMoveDialogSelectsItsDestinationPath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	files := session.files
	clickSFTPRow(t, state, files, "notes.txt")
	state.Click(hitSFTPMove)
	if files.dialog != sftpDialogMove {
		t.Fatalf("move click opened dialog %v, want the move dialog", files.dialog)
	}
	editor := &files.dialogEditor
	whole := wholeOf(editor)

	openWorkbenchHeadless(t, state)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the move dialog's destination selected %+v, want the whole path %+v", got, whole)
	}
}

// The host form's shared folder field is a path: clicking it selects the whole
// folder.
func TestTheHostFormSelectsItsSharedFolderPath(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	state.editor.sharedFolder.Insert("/Users/me/Share")
	editor := &state.editor.sharedFolder
	whole := wholeOf(editor)

	view := openWorkbenchHeadless(t, state)
	// The RDP shared folder sits below the dialog's view, so the tab ring brings
	// it into view; entering it selects the whole folder.
	tabTo(t, view, hitDialogSharedFolder)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the shared folder field selected %+v, want the whole folder %+v", got, whole)
	}
}
