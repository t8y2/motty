package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

// pathFocusCanvas is the surface a test paints a field over: who the pointer
// rests on, who is pressed down and who holds the keyboard.
func pathFocusCanvas(hovered, pressed, focused gfx.ID) *gfx.Canvas {
	var canvas gfx.Canvas
	canvas.SetInteraction(hovered, pressed, focused, !focused.IsZero())
	return &canvas
}

func TestPathFieldFocusSelectsThePathOnce(t *testing.T) {
	editor := text.NewEditor("/home/test/notes")
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	field := gfx.Item(7)
	var focus pathFieldFocus

	// Tab into the field: the whole path is selected at once.
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("first focus selected %+v, want %+v", got, whole)
	}

	// A press in the field that already has the keyboard keeps the caret the
	// engine placed where the user pressed.
	inside := text.Range{Start: 6, End: 6}
	editor.SetSelection(inside)
	focus.track(pathFocusCanvas(gfx.ID{}, field, field), field, editor)
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != inside {
		t.Fatalf("a press inside the focused field moved the selection to %+v, want %+v", got, inside)
	}

	// A paint that finds the keyboard elsewhere leaves the text alone, and the
	// next focus selects the path again.
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, gfx.ID{}), field, editor)
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("focusing the field again selected %+v, want %+v", got, whole)
	}

	// A field that is forgotten selects again when it takes the keyboard next.
	editor.SetSelection(text.Range{Start: 2, End: 3})
	focus.forget()
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("a forgotten field focused again selected %+v, want %+v", got, whole)
	}

	// A field with no editor is left alone.
	focus.forget()
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, field), field, nil)
}

// TestAClickOnAPathFieldSelectsItAfterThePress places the caret a click places:
// the entry paint selects the path, the press moves the caret where the pointer
// pressed, and the paint after the press selects the path again.
func TestAClickOnAPathFieldSelectsItAfterThePress(t *testing.T) {
	editor := text.NewEditor("/srv/app")
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	field := gfx.Item(9)
	var focus pathFieldFocus

	// The press enters the field and the keyboard arrives with it.
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the entry paint selected %+v, want %+v", got, whole)
	}

	// The press places its caret where the pointer pressed.
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	editor.SetSelection(text.Range{Start: 7, End: 7})
	focus.track(pathFocusCanvas(field, field, field), field, editor)

	// The release: the paint after the press selects the whole path again.
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the paint after the press selected %+v, want the whole path %+v", got, whole)
	}

	// A second press in the field keeps the caret it places, so the user can
	// edit inside the path.
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	editor.SetSelection(text.Range{Start: 3, End: 3})
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != (text.Range{Start: 3, End: 3}) {
		t.Fatalf("a second press selected %+v, want the caret it placed %+v", got, text.Range{Start: 3, End: 3})
	}

	// A press that drags a selection of its own keeps it.
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, gfx.ID{}), field, editor)
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	dragged := text.Range{Start: 1, End: 4}
	editor.SetSelection(dragged)
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != dragged {
		t.Fatalf("a drag selected %+v, want the range the user dragged %+v", got, dragged)
	}
}

// TestAPathFieldTabbedIntoUnderThePointerKeepsTheNextPressCaret checks a field
// Tab enters while the pointer rests on it: the click that follows is the user
// placing the caret, not the press that entered the field.
func TestAPathFieldTabbedIntoUnderThePointerKeepsTheNextPressCaret(t *testing.T) {
	editor := text.NewEditor("/srv/app")
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	field := gfx.Item(5)
	var focus pathFieldFocus

	// Tab, with the pointer resting on the field and pressing nothing.
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the field Tab entered selected %+v, want %+v", got, whole)
	}

	// The click that follows places its caret, and the paints after it keep it.
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	pressed := text.Range{Start: 4, End: 4}
	editor.SetSelection(pressed)
	focus.track(pathFocusCanvas(field, field, field), field, editor)
	focus.track(pathFocusCanvas(field, gfx.ID{}, field), field, editor)
	if got := editor.Selection(); got != pressed {
		t.Fatalf("the click placed %+v but the selection became %+v", pressed, got)
	}
}

// TestPathFieldFocusKeepsOneFieldOfABoxEntered checks the memory a box with two
// path fields needs: the field the keyboard is in is entered once, while the
// other field of the same paint must not take the memory away from it.
func TestPathFieldFocusKeepsOneFieldOfABoxEntered(t *testing.T) {
	local, server := text.NewEditor("/home/me"), text.NewEditor("/srv/app")
	whole := text.Range{Start: 0, End: server.RuneCount()}
	localID, serverID := gfx.Item(3), gfx.Item(4)
	var focus pathFieldFocus

	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, serverID), localID, local)
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, serverID), serverID, server)
	if got := server.Selection(); got != whole {
		t.Fatalf("the entered field selected %+v, want %+v", got, whole)
	}
	// A paint that keeps the keyboard in the second field keeps the caret the
	// user moved inside it.
	inside := text.Range{Start: 2, End: 2}
	server.SetSelection(inside)
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, serverID), localID, local)
	focus.track(pathFocusCanvas(gfx.ID{}, gfx.ID{}, serverID), serverID, server)
	if got := server.Selection(); got != inside {
		t.Fatalf("a paint that keeps the keyboard in the second field moved the selection to %+v, want %+v", got, inside)
	}
}

// paintedFormPath is the form the path tests open: the custom SSH agent's
// socket, the one field a form dialog opens on.
func paintedFormPath(t *testing.T, state *State) *text.Editor {
	t.Helper()
	state.openSSHAgentPathForm()
	if state.modal != modalForm || state.form.count != 1 {
		t.Fatalf("agent path form: modal=%v fields=%d, want one field", state.modal, state.form.count)
	}
	return &state.form.fields[0].editor
}

// paintForm paints the workbench as the runtime paints it for that pointer and
// keyboard state.
func paintForm(state *State, hovered, pressed, focused gfx.ID) {
	var canvas gfx.Canvas
	canvas.SetInteraction(hovered, pressed, focused, !focused.IsZero())
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.RunAfterPaint()
}

func TestTheFormPathFieldSelectsItsPathWhenItTakesTheKeyboard(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshAgent = agentChoice{kind: agentKindCustom, path: "/run/user/1000/agent.sock"}
	editor := paintedFormPath(t, state)
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	id := hitFormFieldList.At(0)

	paintForm(state, gfx.ID{}, gfx.ID{}, id)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the focused path field selected %+v, want the whole path %+v", got, whole)
	}

	// A second focus, with the keyboard having been here already, leaves the
	// caret the user placed.
	inside := text.Range{Start: 5, End: 5}
	editor.SetSelection(inside)
	paintForm(state, gfx.ID{}, gfx.ID{}, id)
	if got := editor.Selection(); got != inside {
		t.Fatalf("a paint that keeps the keyboard in the field moved the selection to %+v, want %+v", got, inside)
	}

	// Leaving the field and coming back selects the path again.
	paintForm(state, gfx.ID{}, gfx.ID{}, gfx.ID{})
	paintForm(state, gfx.ID{}, gfx.ID{}, id)
	if got := editor.Selection(); got != whole {
		t.Fatalf("the path field focused again selected %+v, want %+v", got, whole)
	}
}

func TestTheFormPathFieldKeepsItsValue(t *testing.T) {
	state := newTestState(t, testOptions(t))
	editor := paintedFormPath(t, state)
	paintForm(state, gfx.ID{}, gfx.ID{}, hitFormFieldList.At(0))
	// Typing over the selection replaces the path, as a paste does.
	editor.Insert("/tmp/agent.sock")
	if got := state.form.value(0); got != "/tmp/agent.sock" {
		t.Fatalf("typed value = %q, want the form to read what the field took", got)
	}
}

func TestClickingAPathFieldSelectsTheWholePath(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sync.url, state.sync.user, state.sync.path = "https://dav.example.com/dav", "alice", "/motty-backup"
	state.openSyncConfigure()
	if state.form.count != 5 {
		t.Fatalf("sync form has %d fields, want 5", state.form.count)
	}
	// The path field is neither the form's first field nor focused: the click is
	// the press that enters it.
	editor := &state.form.fields[3].editor
	id := hitFormFieldList.At(3)
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	if editor.RuneCount() == 0 {
		t.Fatal("the sync form's path field is empty")
	}

	view := openWorkbenchHeadless(t, state)
	target, found := gfx.Rect{}, false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			target, found = hit.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("the sync path field %v is not painted", id)
	}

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

func TestClickingAFocusedPathFieldKeepsTheCaret(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshAgent = agentChoice{kind: agentKindCustom, path: "/run/user/1000/agent.sock"}
	editor := paintedFormPath(t, state)
	id := hitFormFieldList.At(0)
	whole := text.Range{Start: 0, End: editor.RuneCount()}

	view := openWorkbenchHeadless(t, state)
	target, found := gfx.Rect{}, false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == id {
			target, found = hit.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("the agent path field %v is not painted", id)
	}
	// The form opens with its first field focused: the click places a caret
	// inside the path the user pressed on.
	clickRectCenter(t, view, target)
	if got := editor.Selection(); got == whole || got.Start != got.End {
		t.Fatalf("clicking the focused path field selected %+v, want the caret the press placed", got)
	}
}

func TestClickingTheFilePathBoxSelectsTheWholePath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := openWorkbenchHeadless(t, state)
	folder := session.files.active()
	if folder.path == "" {
		t.Fatal("the file panel shows no folder")
	}

	// The box shows the folders of the path as links; a press on it opens the
	// path field with the keyboard in it, and the whole path selected (#3549).
	target, found := gfx.Rect{}, false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitSFTPPathEdit {
			target, found = hit.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("the path box %v is not painted", hitSFTPPathEdit)
	}
	clickRectCenter(t, view, target)

	editor := folder.pathInput()
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	if got := editor.Selection(); got != whole {
		t.Fatalf("the opened path field selected %+v, want the whole path %+v", got, whole)
	}

	// A press in the field that already has the keyboard keeps the caret the
	// engine places where the user pressed.
	editor.SetSelection(text.Range{Start: 4, End: 4})
	field, found := gfx.Rect{}, false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitSFTPPath {
			field, found = hit.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("the path field %v is not painted", hitSFTPPath)
	}
	clickRectCenter(t, view, field)
	if got := editor.Selection(); got != (text.Range{Start: 4, End: 4}) {
		t.Fatalf("a press inside the focused path field selected %+v, want the caret %+v", got, text.Range{Start: 4, End: 4})
	}
}

func TestTheMoveDialogSelectsItsDestinationPath(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPMove)
	if view.dialog != sftpDialogMove {
		t.Fatalf("move click opened dialog %v, want the move dialog", view.dialog)
	}
	paintForm(state, gfx.ID{}, gfx.ID{}, hitSFTPDialogField)
	editor := &view.dialogEditor
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	if got := editor.Selection(); got != whole {
		t.Fatalf("the move dialog's destination selected %+v, want the whole path %+v", got, whole)
	}
}

func TestTheHostFormSelectsItsSharedFolderPath(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	state.editor.sharedFolder.Insert("/Users/me/Share")
	paintForm(state, gfx.ID{}, gfx.ID{}, hitDialogSharedFolder)
	editor := &state.editor.sharedFolder
	whole := text.Range{Start: 0, End: editor.RuneCount()}
	if got := editor.Selection(); got != whole {
		t.Fatalf("the shared folder field selected %+v, want the whole folder %+v", got, whole)
	}
}
