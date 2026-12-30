package workbench

import (
	"errors"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
)

func withBrowserPlatform(t *testing.T, enabled bool) {
	t.Helper()
	prev := browserPlatform
	browserPlatform = func() bool { return enabled }
	t.Cleanup(func() { browserPlatform = prev })
}

func TestNotesClipboardShortcutsYieldToEditableNoteInputs(t *testing.T) {
	for _, sidebar := range []bool{false, true} {
		name := "library"
		if sidebar {
			name = "sidebar"
		}
		t.Run(name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			openHost(state)
			session := &state.sessions[0]
			session.term.live = true
			session.term.shell = &fakeShell{done: make(chan struct{})}
			state.notes.list = []savedNote{{ID: "note-1", Title: "Title", Body: "hello world", Pinned: true}}
			if sidebar {
				state.setActiveSection(sectionTerminal)
				state.noteSidebarState().open = true
			} else {
				state.setActiveSection(sectionNotes)
			}
			n := state.noteContent()
			if sidebar {
				state.selectNoteSidebarContent(n, "note-1")
			} else {
				state.selectNote("note-1")
			}
			n.view.mode = noteSource
			n.view.searchOpen = true

			var copied int
			state.options.SetClipboardTextAsync = func(string, func(error)) error { copied++; return nil }
			state.options.ClipboardTextAsync = func(func(string, error)) error { copied++; return nil }

			chords := []keymap.Chord{
				{Modifiers: keymap.Primary, Char: 'c'},
				{Modifiers: keymap.Primary, Char: 'x'},
				{Modifiers: keymap.Primary, Char: 'v'},
			}
			for _, target := range []gfx.ID{hitNoteBody, hitNoteTitle, hitNoteTags, hitNoteSearch} {
				for _, chord := range chords {
					res := state.Shortcut(gfx.KeyEvent{Target: target, Modifiers: chord.Modifiers, Text: string(chord.Char)})
					if res.Handled {
						t.Fatalf("target %v chord %v was swallowed by Shortcut (want unhandled for browser clipboard)", target, chord)
					}
				}
			}
			if copied != 0 {
				t.Fatalf("note field clipboard shortcuts leaked to terminal clipboard (%d calls)", copied)
			}

			// Find and replace bar inputs yield too (once declared by Paint).
			n.editing.findOpen = true
			n.editing.replacing = true
			var canvas gfx.Canvas
			size := gfx.Size{Width: 1400, Height: 900}
			state.Resize(size)
			state.Paint(&canvas, size)
			for _, part := range []int{codeeditor.PartFind, codeeditor.PartReplacement} {
				target := n.editing.bar.Parts().At(part)
				if target.IsZero() {
					t.Fatalf("find bar part %d has zero ID", part)
				}
				for _, chord := range chords {
					res := state.Shortcut(gfx.KeyEvent{Target: target, Modifiers: chord.Modifiers, Text: string(chord.Char)})
					if res.Handled {
						t.Fatalf("find bar part %d chord %v was swallowed", part, chord)
					}
				}
			}
			n.editing.findOpen = false

			// Inline rename yields.
			n.view.inlineID = "note-1"
			for _, chord := range chords {
				if res := state.Shortcut(gfx.KeyEvent{Target: hitNoteInline, Modifiers: chord.Modifiers, Text: string(chord.Char)}); res.Handled {
					t.Fatalf("inline rename chord %v was swallowed", chord)
				}
			}
			n.view.inlineID = ""

			// Preview mode treats hitNoteBody as non-editable.
			n.view.mode = notePreview
			if state.notesTextInput(hitNoteBody) {
				t.Fatal("hitNoteBody reported editable while in preview mode")
			}

			// Non-input sidebar controls still block clipboard shortcuts from reaching the terminal.
			if sidebar {
				for _, chord := range chords {
					if res := state.Shortcut(gfx.KeyEvent{Target: hitNoteAdd, Modifiers: chord.Modifiers, Text: string(chord.Char)}); !res.Handled {
						t.Fatalf("non-input sidebar target chord %v leaked to terminal", chord)
					}
				}
			}
		})
	}
}

func TestNotesAsyncClipboardPreviewAndCodeCopy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setActiveSection(sectionNotes)
	const source = "hello world\n\n```sh\necho ok\n```\n"
	state.notes.list = []savedNote{{ID: "note-1", Title: "Title", Body: source}}
	state.selectNote("note-1")
	n := &state.notes
	n.view.mode = notePreview
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	syncCalls := 0
	state.options.SetClipboardText = func(string) error { syncCalls++; return errors.New("sync unsupported") }
	var gotText string
	var finish func(error)
	state.options.SetClipboardTextAsync = func(value string, done func(error)) error {
		gotText, finish = value, done
		return nil
	}

	// Preview selection Ctrl+C uses async clipboard and reports browser denial cleanly.
	n.view.previewSelect.Select(ui.TextPoint{Offset: 0}, ui.TextPoint{Offset: 5})
	res := state.notePreviewShortcutContent(gfx.KeyEvent{Target: hitNotePreviewText, Modifiers: keymap.Primary, Text: "c"}, n)
	if !res.Handled || syncCalls != 0 || gotText != "hello" || finish == nil {
		t.Fatalf("preview copy: handled=%v syncCalls=%d got=%q finish=%v", res.Handled, syncCalls, gotText, finish != nil)
	}
	finish(errors.New("denied"))
	if n.error != "" {
		t.Fatalf("async web failure should use common notice, got n.error=%q", n.error)
	}

	// Code copy waits for async completion and ignores stale completion after source changes.
	var copyID gfx.ID
	for _, target := range n.view.codeActions.targets {
		copyID = hitNoteCodeCopies.At(target.token)
		break
	}
	if copyID.IsZero() {
		t.Fatal("expected a code-copy target for fenced block")
	}
	gotText, finish = "", nil
	if !state.clickNoteCodeCopy(copyID, n) {
		t.Fatal("clickNoteCodeCopy did not handle target")
	}
	if syncCalls != 0 || gotText != "echo ok\n" || finish == nil {
		t.Fatalf("code copy: syncCalls=%d got=%q finish=%v", syncCalls, gotText, finish != nil)
	}
	if !n.view.codeActions.copied.IsZero() {
		t.Fatal("code copy showed checkmark before async clipboard completed")
	}
	n.view.codeActions.source = "changed"
	finish(nil)
	if !n.view.codeActions.copied.IsZero() {
		t.Fatal("stale async code copy completion set checkmark after source changed")
	}

	// Fresh completion sets checkmark once async write succeeds.
	n.view.codeActions.source = source
	gotText, finish = "", nil
	state.clickNoteCodeCopy(copyID, n)
	finish(nil)
	if n.view.codeActions.copied != copyID {
		t.Fatalf("code copy checkmark = %v, want %v", n.view.codeActions.copied, copyID)
	}
}

func TestNotesWebEditMenuCopyCutPasteAndStaleGuards(t *testing.T) {
	withBrowserPlatform(t, true)
	state := newTestState(t, testOptions(t))
	state.setActiveSection(sectionNotes)
	state.notes.list = []savedNote{
		{ID: "note-1", Title: "Title", Body: "hello world"},
		{ID: "note-2", Title: "Other", Body: "other"},
	}
	state.selectNote("note-1")
	n := &state.notes
	n.view.mode = noteSource
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	var writeVal string
	var writeDone func(error)
	state.options.SetClipboardTextAsync = func(value string, done func(error)) error {
		writeVal, writeDone = value, done
		return nil
	}
	var readDone func(string, error)
	state.options.ClipboardTextAsync = func(done func(string, error)) error {
		readDone = done
		return nil
	}

	// Right-click on body opens menu and preserves selection.
	n.body.SetSelection(text.Range{Start: 0, End: 5})
	res, handled := state.noteEditMenuPointer(n, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNoteBody, X: 400, Y: 200,
	})
	if !handled || !res.Handled || !n.view.editMenu.open || n.view.editMenu.target != hitNoteBody {
		t.Fatalf("body right-click failed: handled=%v res=%+v menu=%+v", handled, res, n.view.editMenu)
	}
	snapshot := n.view.editMenu
	n.view.editMenu.open = false

	// Cut must not delete before async write succeeds, and keeps text if denied.
	state.chooseNoteEditMenu(n, snapshot, hitNoteEditMenuCut)
	if writeVal != "hello" || n.body.String() != "hello world" || writeDone == nil {
		t.Fatalf("cut before ack: writeVal=%q body=%q", writeVal, n.body.String())
	}
	writeDone(errors.New("denied"))
	if n.body.String() != "hello world" {
		t.Fatalf("denied cut mutated body to %q", n.body.String())
	}

	// Cut ignores completion if the text changed while clipboard write was pending.
	writeVal, writeDone = "", nil
	state.chooseNoteEditMenu(n, snapshot, hitNoteEditMenuCut)
	n.body.Insert("!")
	writeDone(nil)
	if n.body.String() != "hello world!" && n.body.String() != "! world" {
		t.Fatalf("unexpected body after edited cut: %q", n.body.String())
	}
	if n.body.String() == " world" {
		t.Fatal("stale cut deleted text after editor changed")
	}

	// Reset and verify Cut deletes on matching async success.
	n.body = text.Editor{}
	n.body.Insert("hello world")
	n.body.SetSelection(text.Range{Start: 0, End: 5})
	writeVal, writeDone = "", nil
	state.chooseNoteEditMenu(n, snapshot, hitNoteEditMenuCut)
	writeDone(nil)
	if n.body.String() != " world" {
		t.Fatalf("body after successful cut = %q, want %q", n.body.String(), " world")
	}

	// Paste folds newlines on single-line fields and ignores stale completion after note switch.
	n.title.SetSelection(text.Range{Start: 0, End: n.title.RuneCount()})
	state.chooseNoteEditMenu(n, noteEditMenu{
		open: true, revision: n.view.editMenu.revision, target: hitNoteTitle, noteID: "note-1", draft: n.noteDraft, returnFocus: hitNoteTitle,
	}, hitNoteEditMenuPaste)
	if readDone == nil {
		t.Fatal("title paste did not start ClipboardTextAsync")
	}
	readDone("line 1\nline 2", nil)
	if got := n.title.String(); got != "line 1 line 2" {
		t.Fatalf("title paste = %q, want single-line folded text", got)
	}

	// Paste discards stale completion if selection changes while clipboard read is pending.
	n.title.SetSelection(text.Range{Start: 0, End: 4})
	readDone = nil
	state.chooseNoteEditMenu(n, noteEditMenu{
		open: true, revision: n.view.editMenu.revision, target: hitNoteTitle, noteID: "note-1", draft: n.noteDraft, returnFocus: hitNoteTitle,
	}, hitNoteEditMenuPaste)
	if readDone == nil {
		t.Fatal("title paste did not start ClipboardTextAsync for selection guard")
	}
	n.title.SetSelection(text.Range{Start: 7, End: n.title.RuneCount()})
	readDone("WRONG", nil)
	if got := n.title.String(); got != "line 1 line 2" {
		t.Fatalf("stale paste overwrote new selection: %q", got)
	}

	// Paste discards stale completion if a newer edit menu opens while clipboard read is pending.
	readDone = nil
	state.chooseNoteEditMenu(n, snapshot, hitNoteEditMenuPaste)
	if _, ok := state.noteEditMenuPointer(n, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNoteBody, X: 400, Y: 200,
	}); !ok {
		t.Fatal("failed to open newer body edit menu")
	}
	n.view.editMenu.open = false
	readDone("STALE REVISION", nil)
	if got := n.body.String(); got != " world" {
		t.Fatalf("stale revision paste mutated body: %q", got)
	}
	snapshot.revision = n.view.editMenu.revision

	readDone = nil
	state.chooseNoteEditMenu(n, snapshot, hitNoteEditMenuPaste)
	state.selectNote("note-2")
	readDone("SHOULD NOT PASTE", nil)
	if got := n.body.String(); got != "other" {
		t.Fatalf("stale paste leaked into note-2: %q", got)
	}

	// Preview right-click preserves selection and supports Copy and Select All.
	state.selectNote("note-1")
	n.view.mode = notePreview
	state.Paint(&canvas, size)
	n.view.previewSelect.Select(ui.TextPoint{Offset: 0}, ui.TextPoint{Offset: 5})
	if res, ok := state.noteEditMenuPointer(n, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNotePreviewText, X: 400, Y: 200,
	}); !ok || !res.Handled || !n.view.editMenu.preview {
		t.Fatalf("preview right-click failed: ok=%v res=%+v menu=%+v", ok, res, n.view.editMenu)
	}
	if sel := n.rendered.SelectedText(n.view.previewSelect.In(0)); sel != "world" {
		t.Fatalf("preview selection after right-click = %q, want %q", sel, "world")
	}
	state.Paint(&canvas, size)
	if !n.view.editMenu.open {
		t.Fatal("preview edit menu closed unexpectedly on paint")
	}

	// Tag popup picker accepts right-click edit menu while popup stays open.
	n.view.editMenu.open = false
	n.view.popup = "tags"
	if res, ok := state.noteEditMenuPointer(n, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNotePicker, X: 300, Y: 120,
	}); !ok || !res.Handled || !n.view.editMenu.open || n.view.editMenu.target != hitNotePicker {
		t.Fatalf("picker right-click failed: ok=%v res=%+v menu=%+v", ok, res, n.view.editMenu)
	}
	n.view.editMenu.open = false
	n.view.popup = ""

	// Desktop builds do not open the custom web edit menu (avoiding duplicate native menus).
	withBrowserPlatform(t, false)
	n.view.editMenu.open = false
	n.view.mode = noteSource
	if _, ok := state.noteEditMenuPointer(n, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNoteBody, X: 400, Y: 200,
	}); ok {
		t.Fatal("noteEditMenuPointer intercepted secondary click on desktop build")
	}

	// Confirm the web build exposes the same notes input resolver without error.
	_ = state.NotesInput(app.TextInputContext{ID: hitNoteBody})
}

func TestNotesWebEditMenuViewScopeAndFindCut(t *testing.T) {
	withBrowserPlatform(t, true)
	state := newTestState(t, testOptions(t))
	state.setActiveSection(sectionNotes)
	state.notes.list = []savedNote{{ID: "note-1", Title: "Title", Body: "alpha beta alpha"}}
	state.selectNote("note-1")
	n := &state.notes
	n.view.mode = noteSource
	n.view.searchOpen = true

	var readDone func(string, error)
	state.options.ClipboardTextAsync = func(done func(string, error)) error {
		readDone = done
		return nil
	}
	var writeDone func(error)
	state.options.SetClipboardTextAsync = func(_ string, done func(error)) error {
		writeDone = done
		return nil
	}

	// Library search paste ignores completion once search is closed.
	searchMenu := noteEditMenu{open: true, revision: n.view.editMenu.revision, target: hitNoteSearch, returnFocus: hitNoteSearch}
	state.chooseNoteEditMenu(n, searchMenu, hitNoteEditMenuPaste)
	n.view.searchOpen = false
	readDone("stale", nil)
	if got := n.query.String(); got != "" {
		t.Fatalf("closed search accepted stale paste: %q", got)
	}

	// Library search paste ignores completion after switching to terminal sidebar.
	n.view.searchOpen = true
	readDone = nil
	state.chooseNoteEditMenu(n, searchMenu, hitNoteEditMenuPaste)
	state.setActiveSection(sectionTerminal)
	state.noteSidebarState().open = true
	readDone("stale-sidebar", nil)
	if got := n.query.String(); got != "" {
		t.Fatalf("library search accepted paste after switching to sidebar: %q", got)
	}
	if got := state.noteSidebarState().content.query.String(); got != "" {
		t.Fatalf("sidebar search received library paste: %q", got)
	}

	// Sidebar search box is always rendered, even when searchOpen is false.
	sideContent := &state.noteSidebarState().content
	if !state.noteEditMenuTargetValid(sideContent, noteEditMenu{
		open: true, target: hitNoteSearch, sidebar: true, workspace: state.deck.ActiveWorkspace(),
	}) {
		t.Fatal("sidebar search box rejected when searchOpen is false")
	}

	// Inactive note window view rejects edit menu completion.
	inactive := &notesUI{windowView: true, selected: "note-1"}
	inactive.view.searchOpen = true
	if state.noteEditMenuTargetValid(inactive, noteEditMenu{open: true, target: hitNoteSearch}) {
		t.Fatal("inactive windowView note accepted edit menu target")
	}

	// Back in library, Cut in the find bar refreshes and seeks the shortened query.
	state.noteSidebarState().open = false
	state.setActiveSection(sectionNotes)
	n.editing.findOpen = true
	n.editing.find.Query = text.Editor{}
	n.editing.find.Query.Insert("alpha!")
	n.editing.notice = "no match"
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.Paint(&canvas, size)
	findTarget := n.editing.bar.Parts().At(codeeditor.PartFind)
	if findTarget.IsZero() {
		t.Fatal("expected non-zero PartFind ID after Paint")
	}
	n.editing.find.Query.SetSelection(text.Range{Start: 5, End: 6})
	writeDone = nil
	state.chooseNoteEditMenu(n, noteEditMenu{
		open: true, revision: n.view.editMenu.revision, target: findTarget, findBar: true, findPart: codeeditor.PartFind, findOpen: true,
		noteID: "note-1", draft: n.noteDraft, returnFocus: findTarget,
	}, hitNoteEditMenuCut)
	if writeDone == nil {
		t.Fatal("find bar cut did not start async clipboard write")
	}
	writeDone(nil)
	if got := n.editing.find.Query.String(); got != "alpha" {
		t.Fatalf("find query after cut = %q, want %q", got, "alpha")
	}
	if n.editing.notice != "" {
		t.Fatalf("find notice after cut = %q, want empty", n.editing.notice)
	}
	if got := editorSelectedText(&n.body); got != "alpha" {
		t.Fatalf("body selection after find bar cut = %q, want %q", got, "alpha")
	}
}

func TestNotesWebEditMenuClickInDocumentTab(t *testing.T) {
	withBrowserPlatform(t, true)
	state := newTestState(t, testOptions(t))
	state.notes.list = []savedNote{{ID: "doc-1", Title: "Tab Note", Body: "hello tab"}}
	state.setActiveSection(sectionTerminal)
	state.openNoteWindow("doc-1")
	doc := state.activeDocumentTabWindow()
	if doc == nil || doc.note == nil {
		t.Fatal("expected active note document tab")
	}
	n := &doc.note.content
	n.view.mode = noteSource
	if state.noteTarget != nil || state.notesVisible() {
		t.Fatalf("precondition failed: expected notesVisible()=false outside withNoteView, got noteTarget=%v notesVisible=%v", state.noteTarget, state.notesVisible())
	}

	var readDone func(string, error)
	state.options.ClipboardTextAsync = func(done func(string, error)) error {
		readDone = done
		return nil
	}

	size := gfx.Size{Width: 1200, Height: 800}
	driver := desktopNotesDriver(t, state, size)

	// Open the edit menu inside the document tab, paint to declare the menu items,
	// then click the real menu row after withNoteView has returned.
	n.body.SetSelection(text.Range{Start: 0, End: 5})
	bodyHit := hitOf(t, driver, hitNoteBody)
	if err := driver.ClickButton(bodyHit.Bounds.X+20, bodyHit.Bounds.Y+12, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !n.view.editMenu.open {
		t.Fatal("document tab edit menu did not open on secondary click")
	}
	selectAllRow := sidebarMenuRow(t, driver, state.messages.MenuSelectAll)
	clickSidebarHit(t, driver, selectAllRow)
	if state.noteTarget != nil {
		t.Fatalf("expected noteTarget to be nil after menu click, got %v", state.noteTarget)
	}
	if got := editorSelectedText(&n.body); got != "hello tab" {
		t.Fatalf("document tab selection after menu Select All = %q, want %q", got, "hello tab")
	}

	// Open again and click Paste; resolve async clipboard while noteTarget is nil.
	n.body.SetSelection(text.Range{Start: 0, End: 5})
	bodyHit = hitOf(t, driver, hitNoteBody)
	if err := driver.ClickButton(bodyHit.Bounds.X+20, bodyHit.Bounds.Y+12, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !n.view.editMenu.open {
		t.Fatal("document tab second edit menu did not open")
	}
	pasteRow := sidebarMenuRow(t, driver, state.messages.MenuPaste)
	clickSidebarHit(t, driver, pasteRow)
	if readDone == nil {
		t.Fatal("document tab Paste click did not start ClipboardTextAsync")
	}
	readDone("hi", nil)
	if got := n.body.String(); got != "hi tab" {
		t.Fatalf("document tab body after menu Paste = %q, want %q", got, "hi tab")
	}
}
