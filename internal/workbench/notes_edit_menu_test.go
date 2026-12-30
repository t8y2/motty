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

// noteMenuClipboard stands in for the browser's pending readText promise.
type noteMenuClipboard struct{ read func(string, error) }

func (*noteMenuClipboard) ClipboardText() (string, error) {
	return "", errors.New("unexpected synchronous clipboard read")
}
func (*noteMenuClipboard) SetClipboardText(string) error    { return nil }
func (*noteMenuClipboard) SetPrimarySelection(string) error { return nil }
func (c *noteMenuClipboard) ClipboardTextAsync(done func(string, error)) error {
	c.read = done
	return nil
}
func (*noteMenuClipboard) SetClipboardTextAsync(_ string, done func(error)) error {
	done(nil)
	return nil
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
	clipboard := &noteMenuClipboard{}
	page := state.windowPage()
	host := ui.Host{
		Tree: Tree(), Clipboard: clipboard, TextInput: state.DocumentTabInput,
		OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut,
	}
	page.Attach(&host)
	driver, err := app.NewDriver(app.Config{
		Tree: host.Tree, Width: 1200, Height: 800, Paint: state.Paint, OnResize: state.Resize,
		TextInput: host.TextInput, OnPointer: host.OnPointer, OnKey: host.OnKey, OnShortcut: host.OnShortcut,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	clickMenu := func(target gfx.ID, label string) {
		t.Helper()
		hit := hitOf(t, driver, target)
		if err := driver.ClickButton(hit.Bounds.X+20, hit.Bounds.Y+12, gfx.PointerButtonSecondary); err != nil {
			t.Fatal(err)
		}
		clickSidebarHit(t, driver, sidebarMenuRow(t, driver, label))
	}
	clickMenu(hitNoteBody, state.messages.MenuSelectAll)
	if got := n.body.Selection(); got != (text.Range{End: n.body.RuneCount()}) {
		t.Fatalf("document tab selection after menu Select All = %v", got)
	}

	n.body.SetSelection(text.Range{End: 5})
	clickMenu(hitNoteBody, state.messages.MenuPaste)
	if clipboard.read == nil || state.noteTarget != nil {
		t.Fatal("expected the real menu click to start a pending read outside the note scope")
	}
	n.body.Paste("transient")
	n.body.Undo()
	n.body.SetSelection(text.Range{End: 5})
	clipboard.read("stale", nil)
	if got := n.body.String(); got != "hello tab" {
		t.Fatalf("old clipboard read modified a note after undo: %q", got)
	}

	clipboard.read = nil
	clickMenu(hitNoteBody, state.messages.MenuPaste)
	if clipboard.read == nil {
		t.Fatal("second paste did not start a clipboard read")
	}
	clipboard.read("hi", nil)
	if got := n.body.String(); got != "hi tab" {
		t.Fatalf("document tab body after ordinary paste = %q, want hi tab", got)
	}
}
