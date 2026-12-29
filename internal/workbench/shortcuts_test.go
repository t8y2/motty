package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/i18n"
	"motty/internal/shellkind"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func TestToolbarHintsFollowShortcutBindings(t *testing.T) {
	state, _, _, _ := liveSession(t)
	canvas, _ := paintedTexts(state)
	check := func(id gfx.ID, label, keys string) {
		t.Helper()
		hit, ok := hitByID(canvas, id)
		if !ok {
			t.Fatalf("missing toolbar button %q", label)
		}
		want := label
		if keys != "" {
			want += " (" + keys + ")"
		}
		if hit.Label != label || hit.Hint != want {
			t.Errorf("button label=%q hint=%q, want %q and %q", hit.Label, hit.Hint, label, want)
		}
	}
	check(hitHostsPanel, state.messages.HostsPanel.Toggle, state.shortcuts.labels[shortcutHostsPanel])
	check(hitPaneSplitVertical, state.messages.PaneSplitVertical, state.shortcuts.labels[shortcutPaneSplitVertical])
	check(hitSFTPOpen, state.messages.TipFiles, state.shortcuts.labels[shortcutSFTP])
	check(hitGitHub, state.messages.LabelGitHub, "")

	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 'x'}
	if _, ok := state.shortcuts.bind(shortcutHostsPanel, custom); !ok {
		t.Fatal("could not rebind the session manager")
	}
	state.moveToolbarDockTool(hitHostsPanel, toolbarDockLeftTop, gfx.ID{}, false)
	canvas, _ = paintedTexts(state)
	check(hitHostsPanel, state.messages.HostsPanel.Toggle, custom.Label())

	state.setLanguage(i18n.Chinese)
	canvas, _ = paintedTexts(state)
	check(hitHostsPanel, state.messages.HostsPanel.Toggle, custom.Label())

	state.shortcuts.unbind(shortcutHostsPanel)
	canvas, _ = paintedTexts(state)
	check(hitHostsPanel, state.messages.HostsPanel.Toggle, "")
}

func TestShortcutCaptureRejectsConflictsAndPersistsTypedBinding(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	showShortcutSettings(state)
	state.Click(hitShortcutRowList.At(int(shortcutFind - 1)))
	if state.modal != modalShortcutCapture || state.shortcutCapture != shortcutFind {
		t.Fatalf("shortcut row did not open capture: modal=%d action=%d", state.modal, state.shortcutCapture)
	}
	state.clickShortcutCapture(hitShortcutCaptureCancel)

	state.openShortcutCapture(shortcutFind)
	palette := state.shortcuts.chords.Chord(shortcutCommandPalette)
	result := state.Shortcut(gfx.KeyEvent{Modifiers: palette.Modifiers, Text: string([]byte{palette.Char})})
	if !result.Handled || !result.Repaint || state.modal != modalShortcutCapture || state.shortcutError == "" {
		t.Fatalf("conflict result=%+v modal=%d error=%q", result, state.modal, state.shortcutError)
	}
	if state.shortcuts.chords.Chord(shortcutFind) == palette {
		t.Fatal("conflicting shortcut replaced the find binding")
	}

	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 'x'}
	result = state.Shortcut(gfx.KeyEvent{Modifiers: custom.Modifiers, Text: "x"})
	if !result.Handled || state.modal != modalNone || state.shortcuts.chords.Chord(shortcutFind) != custom {
		t.Fatalf("custom result=%+v modal=%d chord=%+v", result, state.modal, state.shortcuts.chords.Chord(shortcutFind))
	}

	restored := newTestState(t, options)
	if restored.shortcuts.chords.Chord(shortcutFind) != custom || restored.activeSection != sectionSettings || restored.settingsCategory != settingsShortcuts {
		t.Fatalf("restored chord=%+v section=%d", restored.shortcuts.chords.Chord(shortcutFind), restored.activeSection)
	}
	if got := restored.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "f"}); got.Handled {
		t.Fatal("old find binding remained active")
	}
	if got := restored.Shortcut(gfx.KeyEvent{Modifiers: custom.Modifiers, Text: "x"}); !got.Handled {
		t.Fatal("custom find binding was not active")
	}
}

func TestShortcutCanBeDeletedAndStaysDeletedAcrossRestarts(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	showShortcutSettings(state)
	state.Click(hitShortcutRowList.At(int(shortcutFind - 1)))
	if state.modal != modalShortcutCapture || state.shortcutCapture != shortcutFind {
		t.Fatalf("shortcut row did not open capture: modal=%d action=%d", state.modal, state.shortcutCapture)
	}
	state.Click(hitShortcutCaptureDelete)
	if state.modal != modalNone || state.shortcutCapture != shortcutNone || state.shortcutError != "" {
		t.Fatalf("delete left modal=%d action=%d error=%q", state.modal, state.shortcutCapture, state.shortcutError)
	}
	if state.shortcuts.chords.Chord(shortcutFind).Valid() {
		t.Fatalf("the deleted shortcut is still bound: %+v", state.shortcuts.chords.Chord(shortcutFind))
	}
	if label := state.shortcuts.labels[shortcutFind]; label != "—" {
		t.Fatalf("the deleted shortcut reads %q, want —", label)
	}

	restored := newTestState(t, options)
	if restored.shortcuts.chords.Chord(shortcutFind).Valid() {
		t.Fatalf("the deleted shortcut came back: %+v", restored.shortcuts.chords.Chord(shortcutFind))
	}
	if got := restored.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "f"}); got.Handled {
		t.Fatal("the deleted find chord still runs")
	}
	if got, want := restored.shortcuts.chords.Chord(shortcutNewTab), defaultShortcuts().chords.Chord(shortcutNewTab); got != want {
		t.Fatalf("an untouched shortcut = %+v, want its default %+v", got, want)
	}
}

func TestDeleteOrBackspaceCanBeBoundAsShortcuts(t *testing.T) {
	for _, key := range []gfx.Key{gfx.KeyDelete, gfx.KeyBackspace} {
		state := newTestState(t, freshOptions(t))
		state.openShortcutCapture(shortcutFind)
		result := state.Key(gfx.KeyEvent{Key: key})
		if !result.Handled || state.modal != modalNone || state.shortcuts.chords.Chord(shortcutFind) != (keymap.Chord{Key: key}) {
			t.Fatalf("key %v result=%+v modal=%d chord=%+v", key, result, state.modal, state.shortcuts.chords.Chord(shortcutFind))
		}
	}
}

func TestFlexibleShortcutsCapturePersistAndKeepConflicts(t *testing.T) {
	for _, event := range []gfx.KeyEvent{
		{Text: "x"}, {Text: "J", Modifiers: gfx.ModifierShift},
		{Text: "j", Modifiers: gfx.ModifierAlt}, {Text: "/"}, {Text: "+"},
		{Text: ";", Modifiers: gfx.ModifierControl}, {Key: gfx.KeySpace},
		{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift}, {Key: gfx.KeyUp, Modifiers: gfx.ModifierAlt},
		{Key: gfx.KeyF1}, {Key: gfx.KeyF12}, {Key: gfx.KeyEscape, Modifiers: gfx.ModifierAlt},
	} {
		chord, ok := keymap.FromEvent(event)
		if !ok {
			t.Fatalf("event is not a chord: %+v", event)
		}
		t.Run(chordLabel(chord), func(t *testing.T) {
			options := freshOptions(t)
			state := newTestState(t, options)
			state.openShortcutCapture(shortcutCommandPalette)
			result := state.Key(event)
			if !result.Handled || state.modal != modalNone || state.shortcuts.chords.Chord(shortcutCommandPalette) != chord {
				t.Fatalf("capture result=%+v modal=%d chord=%+v", result, state.modal, state.shortcuts.chords.Chord(shortcutCommandPalette))
			}
			restored := newTestState(t, options)
			if restored.shortcuts.chords.Chord(shortcutCommandPalette) != chord {
				t.Fatalf("restored chord=%+v, want %+v", restored.shortcuts.chords.Chord(shortcutCommandPalette), chord)
			}
			restored.openShortcutCapture(shortcutFind)
			restored.Key(event)
			if restored.modal != modalShortcutCapture || restored.shortcutError == "" {
				t.Fatal("duplicate binding was accepted")
			}
			restored.clickShortcutCapture(hitShortcutCaptureCancel)
			if result := restored.Key(event); !result.Handled || restored.modal != modalCommandPalette {
				t.Fatalf("trigger result=%+v modal=%d", result, restored.modal)
			}
		})
	}
}

func TestFlexibleShortcutsLeaveTextEditingAndEscCancellationAvailable(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openShortcutCapture(shortcutFind)
	before := state.shortcuts.chords.Chord(shortcutFind)
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if state.modal != modalNone || state.shortcuts.chords.Chord(shortcutFind) != before {
		t.Fatal("Escape did not cancel recording")
	}
	state.shortcuts.bind(shortcutCommandPalette, keymap.Chord{Char: 'x'})
	if result := state.Shortcut(gfx.KeyEvent{Target: hitSearch, Text: "x"}); result.Handled || state.modal != modalNone {
		t.Fatal("a plain shortcut stole input from the host search field")
	}
	if chord := (keymap.Chord{Char: 'x'}); validForSnippet(chord) {
		t.Fatal("a bare character became a snippet shortcut")
	}
}

func TestFlexibleShortcutLeavesEmbeddedFileFieldsEditable(t *testing.T) {
	state, _ := openLocal(t)
	state.openPinnedSFTPTab()
	manager := state.sftpWorkspace
	localTab := manager.visibleTabOn(0)
	state.shortcuts.bind(shortcutCommandPalette, keymap.Chord{Char: 'x'})
	localTab.folder().filterOpen = true
	for _, id := range []gfx.ID{sftpWindowPath[0], sftpWindowFilter[0]} {
		if !state.shortcutTextInput(id) {
			t.Fatalf("file field %v was not recognized as native input", id)
		}
		if result := state.Shortcut(gfx.KeyEvent{Text: "x", Target: id}); result.Handled || state.modal != modalNone {
			t.Fatalf("typing in file field %v ran a shortcut: %+v modal=%d", id, result, state.modal)
		}
	}
}

func TestNamedFindBindingFocusesRemoteSearch(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.modal = modalRemoteTools
	for _, chord := range []keymap.Chord{{Key: gfx.KeyF8}, {Modifiers: gfx.ModifierAlt, Char: 'j'}} {
		state.shortcuts.bind(shortcutFind, chord)
		event := gfx.KeyEvent{Key: chord.Key, Modifiers: chord.Modifiers}
		if chord.Char != 0 {
			event.Text = string(chord.Char)
		}
		if result := state.Key(event); !result.Handled || result.Focus != hitRemoteSearch {
			t.Fatalf("Find did not focus remote search: chord=%+v result=%+v", chord, result)
		}
	}
}

func TestSingleShortcutResetKeepsBindingsWhenItsDefaultIsTaken(t *testing.T) {
	for _, snippetOwner := range []bool{false, true} {
		state := newTestState(t, freshOptions(t))
		custom := keymap.Chord{Key: gfx.KeyF8}
		defaultFind := state.shortcuts.chords.Chord(shortcutFind)
		state.shortcuts.bind(shortcutFind, custom)
		owner := state.shortcutActionLabel(shortcutCompletion)
		if snippetOwner {
			owner = "Snippet"
			state.snippets.list = []snippet{{Name: owner, Command: "pwd", Shortcut: defaultFind}}
		} else {
			state.shortcuts.bind(shortcutCompletion, defaultFind)
		}
		before := state.shortcuts.chords.Clone()
		state.openShortcutCapture(shortcutFind)
		state.Click(hitShortcutCaptureReset)
		if state.modal != modalShortcutCapture || !strings.Contains(state.shortcutError, owner) || !state.shortcuts.chords.Equal(before) {
			t.Fatalf("reset changed a conflicting binding: modal=%d error=%q", state.modal, state.shortcutError)
		}
		if snippetOwner && state.snippets.list[0].Shortcut != defaultFind {
			t.Fatal("reset removed a snippet's binding")
		}
	}
}

func TestRestoreKeepsAnExplicitlyDeletedShortcutUnbound(t *testing.T) {
	primary := keymap.Primary
	restored := restoreShortcuts([]savedShortcut{
		{Action: "find", Key: ""},
		{Action: "copy", Key: "c", Modifiers: uint8(primary)},
	})
	if restored.chords.Chord(shortcutFind).Valid() {
		t.Fatalf("an explicitly deleted shortcut took its default back: %+v", restored.chords.Chord(shortcutFind))
	}
	if got, want := restored.chords.Chord(shortcutCopy), (keymap.Chord{Modifiers: primary, Char: 'c'}); got != want {
		t.Fatalf("saved copy shortcut = %+v, want %+v", got, want)
	}
	if got, want := restored.chords.Chord(shortcutNewTab), (keymap.Chord{Modifiers: primary, Char: 't'}); got != want {
		t.Fatalf("an action the file did not mention = %+v, want its default %+v", got, want)
	}
}

func TestShortcutFilesPathHasPrimaryLDefaultAndPersistsCustomBinding(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	wantDefault := keymap.Chord{Modifiers: keymap.Primary, Char: 'l'}
	if state.shortcuts.chords.Chord(shortcutFilesPath) != wantDefault {
		t.Fatalf("default files path shortcut=%+v, want %+v", state.shortcuts.chords.Chord(shortcutFilesPath), wantDefault)
	}
	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 'l'}
	if conflict, ok := state.shortcuts.bind(shortcutFilesPath, custom); !ok || conflict != shortcutNone {
		t.Fatalf("bind custom files path shortcut conflict=%v ok=%v", conflict, ok)
	}
	state.save()
	restored := newTestState(t, options)
	if restored.shortcuts.chords.Chord(shortcutFilesPath) != custom || shortcutActionFromString("files_path") != shortcutFilesPath {
		t.Fatalf("restored files path shortcut=%+v action=%v", restored.shortcuts.chords.Chord(shortcutFilesPath), shortcutActionFromString("files_path"))
	}
}

func TestShortcutFilesPathLeavesTerminalCtrlLAloneWithoutAVisibleFilePanel(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	shortcut := state.shortcuts.chords.Chord(shortcutFilesPath)
	event := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char)}
	if result := state.Shortcut(event); result.Handled {
		t.Fatalf("Ctrl/Cmd+L without Files was consumed: %+v", result)
	}

	state.Click(hitSFTPOpen)
	if result := state.Shortcut(event); result.Handled || session.files.sftpFolder.pathEditing {
		t.Fatalf("Ctrl/Cmd+L with terminal focused and visible Files result=%+v editing=%v", result, session.files.sftpFolder.pathEditing)
	}
	context, _ := state.deck.Context(state.deck.ActiveWorkspace())
	context.Open = false
	if err := state.deck.SetContext(state.deck.ActiveWorkspace(), context); err != nil {
		t.Fatal(err)
	}
	if session.files == nil {
		t.Fatal("test needs retained file state behind a hidden panel")
	}
	if result := state.Shortcut(event); result.Handled || session.files.sftpFolder.pathEditing {
		t.Fatalf("Ctrl/Cmd+L with hidden Files result=%+v editing=%v", result, session.files.sftpFolder.pathEditing)
	}
}

func TestClearScreenShortcutEmptiesTheWindowAndKeepsThePromptLine(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	shell.say(strings.Repeat("old output\r\n", 200))
	shell.say("prompt$ ")
	state.Wake()
	screen := session.term.screen
	if screen.Scrollback() == 0 {
		t.Fatal("the test needs history to clear")
	}
	cols, rows := screen.Size()
	session.term.selection.selectRange(screen.PointAt(term.Position{}), screen.PointAt(term.Position{Row: rows - 1, Column: cols - 1}))

	shortcut := state.shortcuts.chords.Chord(shortcutClearScreen)
	want := keymap.Chord{Modifiers: keymap.Primary, Char: 'k'}
	if shortcut != want {
		t.Fatalf("default clear screen shortcut = %+v, want %+v", shortcut, want)
	}
	result := state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char)})
	if !result.Handled {
		t.Fatalf("the clear screen chord was not handled: %+v", result)
	}
	if screen.Scrollback() != 0 {
		t.Fatalf("scrollback = %d after the clear", screen.Scrollback())
	}
	if got := screen.RowText(0); !strings.Contains(got, "prompt$") {
		t.Fatalf("first row = %q, want the prompt line", got)
	}
	for row := 1; row < rows; row++ {
		if got := screen.RowText(row); got != "" {
			t.Fatalf("row %d = %q, want it cleared", row, got)
		}
	}
	if cursor := screen.Cursor(); cursor.Y != 0 {
		t.Fatalf("cursor = %+v, want it on the first row", cursor)
	}
	if session.term.selection.selected {
		t.Fatal("the selection outlived the rows it was pointing at")
	}
}

func TestClearScreenSendsCtrlLToPowerShell(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
	shell.say("PS C:\\> ")
	state.Wake()

	shortcut := state.shortcuts.chords.Chord(shortcutClearScreen)
	result := state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char)})
	if !result.Handled {
		t.Fatalf("the clear screen chord was not handled: %+v", result)
	}

	shell.mu.Lock()
	input := string(shell.input)
	shell.mu.Unlock()
	if !strings.Contains(input, "\x0c") {
		t.Fatalf("shell input = %q, want form feed (\\x0c) for PowerShell", input)
	}
}

func TestClearScreenSendsCtrlLAtAnIntegratedPowerShellPrompt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
	session.term.folderIntegrationSeen = true
	session.term.inputLine = true
	shell.say("PS C:\\> ")
	state.Wake()

	state.clearScreenShortcut(t)

	shell.mu.Lock()
	input := string(shell.input)
	shell.mu.Unlock()
	if !strings.Contains(input, "\x0c") {
		t.Fatalf("shell input = %q, want form feed (\\x0c) at a PowerShell prompt", input)
	}
}

func TestClearScreenDoesNotTypeCtrlLIntoAForegroundProgram(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
	session.term.folderIntegrationSeen = true
	session.term.inputLine = false
	shell.say("Password: ")
	state.Wake()

	state.clearScreenShortcut(t)

	shell.mu.Lock()
	input := string(shell.input)
	shell.mu.Unlock()
	if strings.Contains(input, "\x0c") {
		t.Fatalf("shell input = %q, want no form feed while a program reads input", input)
	}
}

func TestClearScreenLeavesOtherShellsAndTransfersAlone(t *testing.T) {
	for _, test := range []struct {
		name     string
		kind     shellkind.Kind
		transfer bool
	}{
		{name: "posix", kind: shellkind.POSIX},
		{name: "unknown", kind: shellkind.Unknown},
		{name: "transfer owns input", kind: shellkind.PowerShell, transfer: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			session.term.shell = kindShell{fakeShell: shell, kind: test.kind}
			session.term.transferHoldsInput = test.transfer
			shell.say("prompt$ ")
			state.Wake()

			state.clearScreenShortcut(t)

			shell.mu.Lock()
			input := string(shell.input)
			shell.mu.Unlock()
			if strings.Contains(input, "\x0c") {
				t.Fatalf("shell input = %q, want no form feed", input)
			}
		})
	}
}

// clearScreenShortcut runs the default clear-screen chord and fails when the
// terminal does not handle it.
func (state *State) clearScreenShortcut(t *testing.T) {
	t.Helper()
	shortcut := state.shortcuts.chords.Chord(shortcutClearScreen)
	result := state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: shortcut.Modifiers, Text: string(shortcut.Char)})
	if !result.Handled {
		t.Fatalf("the clear screen chord was not handled: %+v", result)
	}
}

func TestTheClearScreenShortcutIsCustomisableAndPersists(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'k'}
	if conflict, ok := state.shortcuts.bind(shortcutClearScreen, custom); !ok || conflict != shortcutNone {
		t.Fatalf("bind custom clear screen shortcut conflict=%v ok=%v", conflict, ok)
	}
	state.save()
	restored := newTestState(t, options)
	if restored.shortcuts.chords.Chord(shortcutClearScreen) != custom {
		t.Fatalf("restored clear screen shortcut = %+v, want %+v", restored.shortcuts.chords.Chord(shortcutClearScreen), custom)
	}
	if action := restored.shortcuts.actionFor(custom); action != shortcutClearScreen {
		t.Fatalf("the custom chord belongs to %v, want clear screen", action)
	}
}

func TestASavedShortcutOutranksADefaultAddedByALaterBuild(t *testing.T) {
	primary := keymap.Primary
	restored := restoreShortcuts([]savedShortcut{{Action: "copy", Key: "k", Modifiers: uint8(primary)}})
	if got, want := restored.chords.Chord(shortcutCopy), (keymap.Chord{Modifiers: primary, Char: 'k'}); got != want {
		t.Fatalf("saved copy shortcut = %+v, want %+v", got, want)
	}

	if restored.chords.Chord(shortcutClearScreen).Valid() {
		t.Fatalf("clear screen took the saved chord: %+v", restored.chords.Chord(shortcutClearScreen))
	}
	if action := restored.actionFor(keymap.Chord{Modifiers: primary, Char: 'k'}); action != shortcutCopy {
		t.Fatalf("primary+K belongs to %v, want copy", action)
	}
	if got, want := restored.chords.Chord(shortcutNewTab), (keymap.Chord{Modifiers: primary, Char: 't'}); got != want {
		t.Fatalf("an action the file did not mention = %+v, want its default %+v", got, want)
	}
}

// showShortcutSettings opens the Keyboard shortcuts category of the settings page.
func showShortcutSettings(state *State) {
	state.activeSection = sectionSettings
	state.settingsCategory = settingsShortcuts
}

// Shift+Insert and Ctrl+Insert are the Windows and Linux clipboard chords. They
// stand for Paste and Copy whatever those are bound to, and yield to an action
// the user binds to the same chord.
func TestClipboardInsertChordsAliasPasteAndCopy(t *testing.T) {
	shiftInsert := keymap.Chord{Modifiers: gfx.ModifierShift, Key: gfx.KeyInsert}
	ctrlInsert := keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyInsert}
	shortcuts := defaultShortcuts()
	if got := shortcuts.actionFor(shiftInsert); got != shortcutPaste {
		t.Fatalf("Shift+Insert = %v, want paste", got)
	}
	if got := shortcuts.actionFor(ctrlInsert); got != shortcutCopy {
		t.Fatalf("Ctrl+Insert = %v, want copy", got)
	}
	shortcuts.unbind(shortcutPaste)
	if got := shortcuts.actionFor(shiftInsert); got != shortcutPaste {
		t.Fatalf("Shift+Insert stopped pasting once Paste was unbound: %v", got)
	}

	if conflict, ok := shortcuts.bind(shortcutClearScreen, shiftInsert); !ok {
		t.Fatalf("binding Shift+Insert was refused by %v", conflict)
	}
	if got := shortcuts.actionFor(shiftInsert); got != shortcutClearScreen {
		t.Fatalf("explicit binding lost to the alias: %v", got)
	}
}

// The split defaults must be chords no other action holds, or one of the two
// would be shadowed by whichever the table happens to reach first. They must
// also have left the macOS menu bar's chord: Command+Alt+H is Hide Others, which
// a key equivalent never reaches the application for.
func TestSplitDefaultsAreUnclaimedAndOffTheMenuBarChord(t *testing.T) {
	shortcuts := defaultShortcuts()
	for _, action := range []shortcutAction{shortcutPaneSplitHorizontal, shortcutPaneSplitVertical} {
		chord := shortcuts.chords.Chord(action)
		if !chord.Valid() {
			t.Fatalf("%v has no default", action)
		}
		for other := shortcutAction(1); other < shortcutActionCount; other++ {
			if other != action && shortcuts.chords.Chord(other) == chord {
				t.Fatalf("%v and %v share %s", action, other, chordLabel(chord))
			}
		}
	}
	legacyHorizontal, _ := legacyPaneSplitChords()
	if shortcuts.chords.Chord(shortcutPaneSplitHorizontal) == legacyHorizontal {
		t.Fatalf("the split default is still %s", chordLabel(legacyHorizontal))
	}
}

// Migration moves the bindings still holding the split default an earlier build
// shipped, and only those: a chord the user chose, and a chord a snippet sends,
// keep their owner.
func TestOnlyUntouchedSplitDefaultsMigrate(t *testing.T) {
	legacyHorizontal, legacyVertical := legacyPaneSplitChords()
	horizontal, vertical := defaultPaneSplitChords()

	shortcuts := defaultShortcuts()
	if conflict, ok := shortcuts.bind(shortcutPaneSplitHorizontal, legacyHorizontal); !ok {
		t.Fatalf("saving the old split default was refused by %v", conflict)
	}
	if conflict, ok := shortcuts.bind(shortcutPaneSplitVertical, legacyVertical); !ok {
		t.Fatalf("saving the old split default was refused by %v", conflict)
	}
	shortcuts.migrateChangedDefaults(nil)
	if got := shortcuts.chords.Chord(shortcutPaneSplitHorizontal); got != horizontal {
		t.Fatalf("split right = %s, want the new default %s", chordLabel(got), chordLabel(horizontal))
	}
	if got := shortcuts.chords.Chord(shortcutPaneSplitVertical); got != vertical {
		t.Fatalf("split down = %s, want the new default %s", chordLabel(got), chordLabel(vertical))
	}

	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'x'}
	shortcuts = defaultShortcuts()
	if conflict, ok := shortcuts.bind(shortcutPaneSplitHorizontal, custom); !ok {
		t.Fatalf("binding a custom split chord was refused by %v", conflict)
	}
	shortcuts.migrateChangedDefaults(nil)
	if got := shortcuts.chords.Chord(shortcutPaneSplitHorizontal); got != custom {
		t.Fatalf("a custom split chord was migrated away to %s", chordLabel(got))
	}

	shortcuts = defaultShortcuts()
	if conflict, ok := shortcuts.bind(shortcutPaneSplitVertical, legacyVertical); !ok {
		t.Fatalf("saving the old split default was refused by %v", conflict)
	}
	shortcuts.migrateChangedDefaults(func(chord keymap.Chord) bool { return chord == vertical })
	if got := shortcuts.chords.Chord(shortcutPaneSplitVertical); got != legacyVertical {
		t.Fatalf("split down took a chord a snippet sends: %s", chordLabel(got))
	}
}

// A start reconciles a stale table once and records that it did, so a chord the
// user later sets back to the old default stays where they put it.
func TestSplitDefaultsMigrateOncePerDevice(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	legacyHorizontal, _ := legacyPaneSplitChords()
	primary := keymap.Primary
	saveReleaseState(t, options.StatePath, savedState{
		HostCatalogVersion: hostCatalogSchemaVersion,
		ShortcutVersion:    shortcutSchemaVersion,
		Shortcuts: []savedShortcut{{
			Action: shortcutPaneSplitHorizontal.String(), Key: string([]byte{legacyHorizontal.Char}), Modifiers: uint8(primary | gfx.ModifierAlt),
		}},
	})

	state := newTestState(t, options)
	horizontal, _ := defaultPaneSplitChords()
	if got := state.shortcuts.chords.Chord(shortcutPaneSplitHorizontal); got != horizontal {
		t.Fatalf("a stale split default survived the start: %s", chordLabel(got))
	}

	if conflict, ok := state.shortcuts.bind(shortcutPaneSplitHorizontal, legacyHorizontal); !ok {
		t.Fatalf("binding the old default back was refused by %v", conflict)
	}
	state.save()
	restarted := newTestState(t, options)
	if got := restarted.shortcuts.chords.Chord(shortcutPaneSplitHorizontal); got != legacyHorizontal {
		t.Fatalf("a chord the user set was migrated again to %s", chordLabel(got))
	}
}

func TestShiftInsertPastesIntoLiveTerminal(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.options.ClipboardText = func() (string, error) { return "echo hi", nil }
	event := gfx.KeyEvent{Target: terminalHit(state, 0), Key: gfx.KeyInsert, Modifiers: gfx.ModifierShift}
	if result := state.Key(event); !result.Handled {
		t.Fatal("Shift+Insert reached the terminal as a key instead of pasting")
	}
	if got := shell.typed(); !strings.Contains(got, "echo hi") || strings.Contains(got, "\x1b[2") {
		t.Fatalf("terminal received %q", got)
	}
}

func TestSettingsShortcutOpensSettings(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	chord := state.shortcuts.chords.Chord(shortcutSettings)
	if !chord.Valid() || chord != (keymap.Chord{Modifiers: keymap.Primary, Char: ','}) {
		t.Fatalf("settings shortcut default = %+v, want primary+,", chord)
	}
	result := state.Shortcut(gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string([]byte{chord.Char})})
	if !result.Handled || state.activeSection != sectionSettings {
		t.Fatalf("settings shortcut result = %+v, section = %d", result, state.activeSection)
	}
}

func TestSettingsShortcutInTerminalDoesNotSendKey(t *testing.T) {
	state, _, _, shell := liveSession(t)
	chord := state.shortcuts.chords.Chord(shortcutSettings)
	result := state.Shortcut(gfx.KeyEvent{
		Target:    state.activeTerminalFocusHit(),
		Modifiers: chord.Modifiers,
		Text:      string([]byte{chord.Char}),
	})
	if !result.Handled || state.activeSection != sectionSettings {
		t.Fatalf("terminal settings shortcut result = %+v, section = %d", result, state.activeSection)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("settings shortcut leaked into terminal shell: %q", got)
	}
}

func TestSettingsShortcutCanBeReboundAndPersisted(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierAlt, Char: 's'}
	if conflict, ok := state.shortcuts.bind(shortcutSettings, custom); !ok {
		t.Fatalf("binding custom shortcut failed, conflict with %v", conflict)
	}
	state.save()

	restored := newTestState(t, options)
	if got := restored.shortcuts.chords.Chord(shortcutSettings); got != custom {
		t.Fatalf("restored settings shortcut = %+v, want %+v", got, custom)
	}
	result := restored.Shortcut(gfx.KeyEvent{Modifiers: custom.Modifiers, Text: string([]byte{custom.Char})})
	if !result.Handled || restored.activeSection != sectionSettings {
		t.Fatalf("custom settings shortcut result = %+v, section = %d", result, restored.activeSection)
	}
}

func TestSelectAllShortcutMenuRebindAndNonInterference(t *testing.T) {
	state, _, _, shell := liveSession(t)
	copied := ""
	state.options.SetClipboardText = func(text string) error {
		copied = text
		return nil
	}
	state.terminalCopyOnSelect = true
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	var out strings.Builder
	for i := 1; i <= 100; i++ {
		out.WriteString("row-")
		if i == 1 {
			out.WriteString("first")
		} else if i == 100 {
			out.WriteString("last")
		} else {
			out.WriteString("mid")
		}
		out.WriteString("\r\n")
	}
	shell.say(out.String())
	state.Wake()

	def := state.shortcuts.chords.Chord(shortcutSelectAll)
	if !def.Valid() || def != defaultSelectAllChord() {
		t.Fatalf("default Select All chord = %+v, want %+v", def, defaultSelectAllChord())
	}
	if got := shortcutSelectAll.String(); got != "select_all" {
		t.Fatalf("shortcutSelectAll.String() = %q", got)
	}
	if label := state.shortcutActionLabel(shortcutSelectAll); label != state.messages.ShortcutSelectAll {
		t.Fatalf("label = %q, want %q", label, state.messages.ShortcutSelectAll)
	}

	press := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: def.Modifiers, Text: string([]byte{def.Char})}
	res := state.Shortcut(press)
	if !res.Handled || !session.term.selection.selected {
		t.Fatalf("Select All shortcut failed: res=%+v selected=%v", res, session.term.selection.selected)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("Select All leaked input to shell: %q", got)
	}
	selected := session.term.selection.text(session.term.screen)
	if copied != selected || session.term.selection.copied != selected {
		t.Fatalf("Select All did not copy the selection: clipboard=%q internal=%q want=%q", copied, session.term.selection.copied, selected)
	}
	if !strings.Contains(selected, "row-first") || !strings.Contains(selected, "row-last") {
		t.Fatalf("selected text missing scrollback/live bounds: %q", selected)
	}
	rel := press
	rel.Release = true
	if relRes := state.Shortcut(rel); !relRes.Handled {
		t.Fatalf("consumed Select All release should be Handled: %+v", relRes)
	}

	session.term.selection.clear()
	state.setAIPanelVisibility(true)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	aiPress := press
	aiPress.Target = hitAIInput
	if got := state.Shortcut(aiPress); got.Handled || session.term.selection.selected {
		t.Fatalf("Select All intercepted text input %v: %+v selected=%v", hitAIInput, got, session.term.selection.selected)
	}
	aiRel := aiPress
	aiRel.Release = true
	if got := state.Shortcut(aiRel); got.Handled {
		t.Fatalf("Select All swallowed text input release: %+v", got)
	}
	state.setAIPanelVisibility(false)

	sftpPress := press
	sftpPress.Target = hitSFTPEntryList.At(0)
	if got := state.Shortcut(sftpPress); got.Handled || session.term.selection.selected {
		t.Fatalf("Select All intercepted SFTP list: %+v selected=%v", got, session.term.selection.selected)
	}
	sftpRel := sftpPress
	sftpRel.Release = true
	if got := state.Shortcut(sftpRel); got.Handled {
		t.Fatalf("Select All swallowed SFTP list release: %+v", got)
	}

	state.activeSection = sectionSettings
	if got := state.Shortcut(press); got.Handled || session.term.selection.selected {
		t.Fatalf("Select All ran outside terminal section: %+v", got)
	}
	state.activeSection = sectionTerminal

	custom := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'a'}
	if conflict, ok := state.shortcuts.bind(shortcutSelectAll, custom); !ok {
		t.Fatalf("rebinding Select All failed cleanly, conflict with %v", conflict)
	}

	session.term.selection.clear()
	editMenu := state.MenuBar()[1].Items
	var foundMenu bool
	for _, entry := range editMenu {
		if entry.Title == state.messages.ShortcutSelectAll {
			foundMenu = true
			if entry.Disabled || entry.Shortcut != custom {
				t.Fatalf("menu item = %+v, want enabled with %+v", entry, custom)
			}
			entry.OnSelect()
		}
	}
	if !foundMenu || !session.term.selection.selected {
		t.Fatalf("menu Select All missing or did not select: found=%v selected=%v", foundMenu, session.term.selection.selected)
	}
	if copied != session.term.selection.text(session.term.screen) || session.term.selection.copied != copied {
		t.Fatalf("menu bar Select All did not copy the selection: clipboard=%q internal=%q", copied, session.term.selection.copied)
	}

	session.term.selection.clear()
	customPress := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: custom.Modifiers, Text: string([]byte{custom.Char})}
	if got := state.Shortcut(customPress); !got.Handled || !session.term.selection.selected {
		t.Fatalf("custom Select All failed: %+v selected=%v", got, session.term.selection.selected)
	}
	session.term.selection.clear()
	state.shortcuts.unbind(shortcutSelectAll)
	if got := state.Shortcut(customPress); got.Handled || session.term.selection.selected {
		t.Fatalf("unbound Select All still fired: %+v", got)
	}

	persistOpts := freshOptions(t)
	saving := newTestState(t, persistOpts)
	if conflict, ok := saving.shortcuts.bind(shortcutSelectAll, custom); !ok {
		t.Fatalf("persisting custom Select All failed, conflict with %v", conflict)
	}
	saving.save()

	restored := newTestState(t, persistOpts)
	if got := restored.shortcuts.chords.Chord(shortcutSelectAll); got != custom {
		t.Fatalf("restored Select All chord = %+v, want %+v", got, custom)
	}
	foundRestoredMenu := false
	for _, entry := range restored.MenuBar()[1].Items {
		if entry.Title == restored.messages.ShortcutSelectAll {
			foundRestoredMenu = true
			if !entry.Disabled {
				t.Fatalf("session-less menu Select All should be disabled: %+v", entry)
			}
		}
	}
	if !foundRestoredMenu {
		t.Fatal("session-less MenuBar missing Select All entry")
	}

	session.term.selection.clear()
	tabFocus := hitTabList.At(int(state.deck.ActiveWorkspace()))
	state.shortcuts.bind(shortcutSelectAll, def)
	if got := state.Shortcut(gfx.KeyEvent{Target: tabFocus, Modifiers: def.Modifiers, Text: string([]byte{def.Char})}); !got.Handled || !session.term.selection.selected {
		t.Fatalf("Select All from tab focus failed: %+v selected=%v", got, session.term.selection.selected)
	}

	deskState, deskSession := fileDesktopState(t, newFileDesktop(), false, Options{})
	foundDeskMenu := false
	for _, entry := range deskState.MenuBar()[1].Items {
		if entry.Title == deskState.messages.ShortcutSelectAll {
			foundDeskMenu = true
			if !entry.Disabled {
				t.Fatalf("desktop session should disable menu Select All: %+v", entry)
			}
		}
	}
	if !foundDeskMenu {
		t.Fatal("desktop session MenuBar missing Select All entry")
	}
	deskState.toggleCapture(deskSession.desk)
	deskDef := deskState.shortcuts.chords.Chord(shortcutSelectAll)
	deskPress := gfx.KeyEvent{Target: deskState.activeTerminalFocusHit(), Modifiers: deskDef.Modifiers, Text: string([]byte{deskDef.Char})}
	if got := deskState.Shortcut(deskPress); got.Handled {
		t.Fatalf("Select All ran on released desktop press: %+v", got)
	}
	deskRel := deskPress
	deskRel.Release = true
	if got := deskState.Shortcut(deskRel); got.Handled {
		t.Fatalf("Select All swallowed released desktop key release: %+v", got)
	}
}

// A table saved before the Assistant gave Control+Shift+A to Select All still
// holds the old Assistant chord and no Select All. Migration moves the
// Assistant to its new default and gives Select All its own, without two
// actions ever sharing a chord; a chord the user picked stays.
func TestMigrationGivesSelectAllTheChordTheAssistantLeaves(t *testing.T) {
	shortcuts := defaultShortcuts()
	shortcuts.unbind(shortcutSelectAll)
	shortcuts.unbind(shortcutAssistant)
	if conflict, ok := shortcuts.bind(shortcutAssistant, legacyAssistantChord()); !ok {
		t.Fatalf("saving the old Assistant default was refused by %v", conflict)
	}
	shortcuts.migrateChangedDefaults(nil)
	if got, want := shortcuts.chords.Chord(shortcutAssistant), assistantChord(); got != want {
		t.Fatalf("Assistant = %s, want %s", chordLabel(got), chordLabel(want))
	}
	if got, want := shortcuts.chords.Chord(shortcutSelectAll), selectAllChord(); got != want {
		t.Fatalf("Select All = %s, want %s", chordLabel(got), chordLabel(want))
	}
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		chord := shortcuts.chords.Chord(action)
		if !chord.Valid() {
			continue
		}
		for other := action + 1; other < shortcutActionCount; other++ {
			if shortcuts.chords.Chord(other) == chord {
				t.Fatalf("%v and %v share %s", action, other, chordLabel(chord))
			}
		}
	}

	custom := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'x'}
	shortcuts = defaultShortcuts()
	if conflict, ok := shortcuts.bind(shortcutAssistant, custom); !ok {
		t.Fatalf("binding a custom Assistant chord was refused by %v", conflict)
	}
	shortcuts.migrateChangedDefaults(nil)
	if got := shortcuts.chords.Chord(shortcutAssistant); got != custom {
		t.Fatalf("a custom Assistant chord was migrated away to %s", chordLabel(got))
	}
}

func TestWordWrapShortcut(t *testing.T) {
	state, _, _, shell := liveSession(t)
	action := shortcutActionFromString("word_wrap")
	if action == shortcutNone || state.shortcutActionLabel(action) != state.messages.Tools.MenuWordWrap {
		t.Fatal("word wrap missing from shortcut settings")
	}
	if state.shortcuts.chords.Chord(action).Valid() {
		t.Fatal("word wrap should leave existing terminal chords alone by default")
	}
	chord := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'k'}
	if conflict, ok := state.shortcuts.bind(action, chord); !ok {
		t.Fatalf("could not bind word wrap: %v", conflict)
	}
	restored := restoreShortcuts(state.snapshot().Shortcuts)
	if restored.actionFor(chord) != action {
		t.Fatal("word wrap binding lost on restore")
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	event := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: chord.Modifiers, Text: string(chord.Char)}
	if !state.Shortcut(event).Handled || !state.terminalWordWrapOff || !session.term.unwrapped.enabled {
		t.Fatal("shortcut did not disable word wrap")
	}
	event.Repeat = true
	state.Shortcut(event)
	if !state.terminalWordWrapOff {
		t.Fatal("holding the shortcut toggled wrapping twice")
	}
	event.Repeat = false
	if !state.Shortcut(event).Handled || state.terminalWordWrapOff || session.term.unwrapped.enabled {
		t.Fatal("shortcut did not restore word wrap")
	}
	shell.say("\x1b[?1049h")
	state.Wake()
	if state.Shortcut(event).Handled || state.terminalWordWrapOff {
		t.Fatal("shortcut took over the alternate screen")
	}
	event.Release = true
	if state.Shortcut(event).Handled {
		t.Fatal("shortcut consumed the alternate screen's key release")
	}
}

func TestWordWrapShortcutResetRestoresUnboundDefault(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.openShortcutCapture(shortcutWordWrap)
	state.Key(gfx.KeyEvent{Key: gfx.KeyF8})
	if !state.shortcuts.chords.Chord(shortcutWordWrap).Valid() {
		t.Fatal("could not assign word wrap")
	}
	state.openShortcutCapture(shortcutWordWrap)
	state.Click(hitShortcutCaptureReset)
	if state.modal != modalNone || state.shortcutError != "" || state.shortcuts.chords.Chord(shortcutWordWrap).Valid() {
		t.Fatalf("reset did not clear word wrap: %q", state.shortcutError)
	}
	if newTestState(t, options).shortcuts.chords.Chord(shortcutWordWrap).Valid() {
		t.Fatal("word wrap binding returned after restart")
	}
}

func TestWordWrapLeavesSuperChordToAlternateScreen(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[?1049h\x1b[=3u")
	state.Wake()
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'k'}
	send := func() string {
		shell.input = nil
		for _, release := range []bool{false, true} {
			key(state, 0, gfx.KeyEvent{Text: "k", Modifiers: chord.Modifiers, Release: release})
		}
		return string(shell.input)
	}
	want := send()
	if want == "" {
		t.Fatal("unbound Super chord did not reach the program")
	}
	if _, ok := state.shortcuts.bind(shortcutWordWrap, chord); !ok {
		t.Fatal("could not bind word wrap")
	}
	if got := send(); got != want {
		t.Fatalf("word wrap changed the program's input from %q to %q", want, got)
	}
}

func TestDisconnectShortcutSettings(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	action := shortcutActionFromString("disconnect")
	if action != shortcutDisconnect || state.shortcutActionLabel(action) != state.messages.MenuDisconnect {
		t.Fatal("disconnect missing from shortcut settings")
	}
	if !shortcutInTerminalOnly(action) || state.shortcuts.chords.Chord(action).Valid() {
		t.Fatal("disconnect should be available in terminal-only windows and unbound by default")
	}
	// Resetting an unbound-by-default action after a conflict error clears the error and closes the dialog.
	state.openShortcutCapture(action)
	closeChord := state.shortcuts.chords.Chord(shortcutCloseTab)
	state.Shortcut(gfx.KeyEvent{Modifiers: closeChord.Modifiers, Text: string(closeChord.Char)})
	if state.modal != modalShortcutCapture || state.shortcutError == "" {
		t.Fatalf("expected conflict error while capturing disconnect, got modal=%v err=%q", state.modal, state.shortcutError)
	}
	state.Click(hitShortcutCaptureReset)
	if state.modal != modalNone || state.shortcutError != "" || state.shortcuts.chords.Chord(action).Valid() {
		t.Fatalf("reset on unbound disconnect did not close dialog: modal=%v err=%q", state.modal, state.shortcutError)
	}

	state.openShortcutCapture(action)
	state.Key(gfx.KeyEvent{Key: gfx.KeyF8})
	restored := newTestState(t, options)
	if got := restored.shortcuts.actionFor(keymap.Chord{Key: gfx.KeyF8}); got != action {
		t.Fatalf("F8 after restart = %v, want disconnect", got)
	}
	restored.openShortcutCapture(action)
	restored.Click(hitShortcutCaptureReset)
	if restored.modal != modalNone || restored.shortcutError != "" || restored.shortcuts.chords.Chord(action).Valid() {
		t.Fatalf("reset did not clear disconnect: %q", restored.shortcutError)
	}
	if newTestState(t, options).shortcuts.chords.Chord(action).Valid() {
		t.Fatal("disconnect binding returned after restart")
	}
}

func bindDisconnectShortcut(t *testing.T, state *State) gfx.KeyEvent {
	t.Helper()
	chord := keymap.Chord{Key: gfx.KeyF8}
	if conflict, ok := state.shortcuts.bind(shortcutDisconnect, chord); !ok {
		t.Fatalf("could not bind disconnect: %v", conflict)
	}
	return gfx.KeyEvent{Key: chord.Key, Target: state.activeTerminalFocusHit()}
}

func checkDisconnectYields(t *testing.T, state *State, event gfx.KeyEvent) {
	t.Helper()
	for _, release := range []bool{false, true} {
		event.Release = release
		if state.shortcutBound(event) || state.Shortcut(event).Handled || state.modal != modalNone {
			t.Fatalf("disconnect intercepted target %v via Shortcut (release=%v, modal=%v)", event.Target, release, state.modal)
		}
		if event.Text == "" {
			if _, handled := state.keyShortcut(event); handled || state.modal != modalNone {
				t.Fatalf("disconnect intercepted target %v via keyShortcut (release=%v, modal=%v)", event.Target, release, state.modal)
			}
		}
	}
}

func TestDisconnectShortcutKeepsTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	workspace, id := state.deck.ActiveWorkspace(), state.activeSessionID
	event := bindDisconnectShortcut(t, state)
	// Named key F8 travels through State.Key (keyShortcut) in real windows.
	if !state.shortcutBound(event) || !state.Key(event).Handled || state.modal != modalSessionLink ||
		!state.sessionLink.disconnect || state.sessionLink.session != id {
		t.Fatalf("disconnect dialog (F8 via Key) = modal %v link %+v", state.modal, state.sessionLink)
	}
	event.Release = true
	if !state.Key(event).Handled {
		t.Fatal("disconnect let the release through the confirmation dialog")
	}
	state.Click(hitSessionLinkCancel)
	event.Release, event.Repeat = false, true
	state.Key(event)
	if state.modal != modalNone || !state.canDisconnect(&state.sessions[0]) {
		t.Fatal("holding the shortcut after cancel reopened the dialog or disconnected the session")
	}
	// Also verify printable chord routing via State.Shortcut.
	printable := keymap.Chord{Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'x'}
	if conflict, ok := state.shortcuts.bind(shortcutDisconnect, printable); !ok {
		t.Fatalf("could not bind printable disconnect chord: %v", conflict)
	}
	printableEvent := gfx.KeyEvent{Modifiers: printable.Modifiers, Text: string(printable.Char), Target: state.activeTerminalFocusHit()}
	if !state.shortcutBound(printableEvent) || !state.Shortcut(printableEvent).Handled || state.modal != modalSessionLink ||
		!state.sessionLink.disconnect || state.sessionLink.session != id {
		t.Fatalf("disconnect dialog (printable via Shortcut) = modal %v link %+v", state.modal, state.sessionLink)
	}
	state.Click(hitSessionLinkConfirm)
	session, ok := state.sessionByIDPointer(id)
	if state.modal != modalNone || !ok || !session.disconnected || !session.term.ended {
		t.Fatal("confirm did not disconnect the session in place")
	}
	if _, ok := state.workspaceTab(workspace); !ok || state.deck.ActiveWorkspace() != workspace || state.activeSessionID != id {
		t.Fatal("disconnect closed or switched the tab")
	}
	checkDisconnectYields(t, state, printableEvent)
	// Re-bind F8 and confirm named key also yields after disconnect.
	event = bindDisconnectShortcut(t, state)
	checkDisconnectYields(t, state, event)
}

func TestDisconnectShortcutPreservesDocumentSave(t *testing.T) {
	state, _, _, _ := liveSession(t)
	chord := keymap.Chord{Modifiers: keymap.Primary, Char: 's'}
	if conflict, ok := state.shortcuts.bind(shortcutDisconnect, chord); !ok {
		t.Fatalf("could not bind disconnect: %v", conflict)
	}
	event := gfx.KeyEvent{Modifiers: chord.Modifiers, Text: "s", Target: state.activeTerminalFocusHit()}
	if !state.Shortcut(event).Handled || state.modal != modalSessionLink || !state.sessionLink.disconnect {
		t.Fatal("the terminal did not offer to disconnect")
	}
	state.Click(hitSessionLinkCancel)

	doc := &fileDocument{owner: state, cacheKey: "doc-1", name: "notes.txt", ready: true}
	doc.editor.Insert("edited")
	state.openDocumentInMainTab(doc)
	event.Target = hitDocumentInput
	if state.shortcutBound(event) || !state.Shortcut(event).Handled || doc.confirm != "save" || state.modal != modalNone {
		t.Fatalf("expected the document save prompt, got confirm=%q modal=%v", doc.confirm, state.modal)
	}
}

func TestDisconnectShortcutTargetsPane(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	event := bindDisconnectShortcut(t, state)
	first, second := &state.sessions[0], &state.sessions[1]
	if state.activeSessionID != second.ID {
		t.Fatal("expected the second pane to be active")
	}
	event.Target = tree.MountID(paneMount(first), terminalTestHit(state, first))
	if !state.shortcutBound(event) || !state.Key(event).Handled || state.modal != modalSessionLink ||
		!state.sessionLink.disconnect || state.sessionLink.session != first.ID {
		t.Fatalf("disconnect targeted the wrong pane: %+v", state.sessionLink)
	}
	state.Click(hitSessionLinkConfirm)
	if !first.disconnected || !first.term.ended || !state.canDisconnect(second) {
		t.Fatal("disconnect did not end just the targeted pane's connection")
	}
}

func TestDisconnectShortcutTabFocus(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	event := bindDisconnectShortcut(t, state)
	workspace := state.deck.ActiveWorkspace()
	first, second := &state.sessions[0], &state.sessions[1]
	_, firstPane, ok := state.deck.PaneForSession(layoutcore.SessionID(first.ID))
	if !ok {
		t.Fatal("missing first pane")
	}
	_, secondPane, ok := state.deck.PaneForSession(layoutcore.SessionID(second.ID))
	if !ok {
		t.Fatal("missing second pane")
	}

	// Active window tab targets the active session.
	event.Target = hitTabList.At(int(workspace))
	if !state.Key(event).Handled || state.modal != modalSessionLink || state.sessionLink.session != second.ID {
		t.Fatalf("active tab focus did not target active session: %+v", state.sessionLink)
	}
	state.Click(hitSessionLinkCancel)

	// Roaming focus onto an inactive window tab yields instead of disconnecting the active tab.
	otherWorkspace, _ := openNamedTestTab(t, state, "other")
	state.activateWorkspace(workspace)
	event.Target = hitTabList.At(int(otherWorkspace))
	checkDisconnectYields(t, state, event)

	// Focus tabs resolve the focused pane by PaneID, including non-active panes.
	for _, tc := range []struct {
		pane layoutcore.PaneID
		want uint32
	}{
		{firstPane, first.ID},
		{secondPane, second.ID},
	} {
		event.Target = hitWorkspaceFocusTab.At(int(tc.pane))
		if !state.Key(event).Handled || state.modal != modalSessionLink || state.sessionLink.session != tc.want {
			t.Fatalf("focus tab for pane %v targeted %+v, want session %d", tc.pane, state.sessionLink, tc.want)
		}
		state.Click(hitSessionLinkCancel)
	}

	// Tabbed workspace pane tabs resolve by strip position rather than activeSessionID.
	if state.managedWorkspaceLayouts == nil {
		state.managedWorkspaceLayouts = map[layoutcore.WorkspaceID]layoutcore.LayoutSpec{}
	}
	state.managedWorkspaceLayouts[workspace] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	order := []layoutcore.PaneID{firstPane, secondPane}
	if err := state.deck.SetLayout(workspace, order, state.managedWorkspaceLayouts[workspace]); err != nil {
		t.Fatalf("SetLayout(tabs): %v", err)
	}
	state.workspaceViewRevision = 0
	for pos, want := range []uint32{first.ID, second.ID} {
		event.Target = hitWorkspacePaneTabs.At(pos)
		if !state.Key(event).Handled || state.modal != modalSessionLink || state.sessionLink.session != want {
			t.Fatalf("pane tab %d targeted %+v, want session %d", pos, state.sessionLink, want)
		}
		state.Click(hitSessionLinkCancel)
	}

	event.Target = hitHostsPanel
	checkDisconnectYields(t, state, event)
	if !state.executeShortcut(shortcutDisconnect).Handled || state.modal != modalSessionLink || state.sessionLink.session != second.ID {
		t.Fatal("disconnect without a focus target did not use the active session")
	}
}

func TestDisconnectShortcutYieldsOutsideSession(t *testing.T) {
	state, _, _, _ := liveSession(t)
	event := bindDisconnectShortcut(t, state)
	state.activeSection = sectionHosts
	checkDisconnectYields(t, state, event)
	state.activeSection = sectionTerminal

	// Opening a context menu (e.g. right-clicking another tab) must not fall through to the active session.
	liveWorkspace := state.deck.ActiveWorkspace()
	other, _ := openNamedTestTab(t, state, "other")
	state.activateWorkspace(liveWorkspace)
	state.tabMenu = tabMenu{open: true, workspace: other}
	zeroTarget := event
	zeroTarget.Target = gfx.ID{}
	checkDisconnectYields(t, state, zeroTarget)
	state.tabMenu.open = false

	state.setAIPanelVisibility(true)
	paintedTexts(state)
	if !state.shortcutTextInput(hitAIInput) {
		t.Fatal("assistant input is not active")
	}
	input := event
	input.Target = hitAIInput
	checkDisconnectYields(t, state, input)
	state.setAIPanelVisibility(false)

	state.activateWorkspace(other)
	checkDisconnectYields(t, state, event)
}

func TestDisconnectShortcutDesktopCapture(t *testing.T) {
	state, session := fileDesktopState(t, newFileDesktop(), false, Options{})
	event := bindDisconnectShortcut(t, state)
	// Captured desktop yields on terminal hit, zero target, active tab hit, and focus tab hit.
	checkDisconnectYields(t, state, event)
	zeroTarget := event
	zeroTarget.Target = gfx.ID{}
	checkDisconnectYields(t, state, zeroTarget)
	if state.executeShortcut(shortcutDisconnect).Handled || state.modal != modalNone {
		t.Fatal("executeShortcut disconnected a captured remote desktop")
	}
	tabTarget := event
	tabTarget.Target = hitTabList.At(int(state.deck.ActiveWorkspace()))
	checkDisconnectYields(t, state, tabTarget)
	focusTarget := event
	focusTarget.Target = hitWorkspaceFocusTab.At(int(state.deck.ActivePane(state.deck.ActiveWorkspace())))
	checkDisconnectYields(t, state, focusTarget)

	// Binding the escape chord itself must still let Ctrl+Alt+G release keyboard capture.
	escapeChord := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Char: 'g'}
	if conflict, ok := state.shortcuts.bind(shortcutDisconnect, escapeChord); !ok {
		t.Fatalf("could not bind Ctrl+Alt+G: %v", conflict)
	}
	escapeEvent := gfx.KeyEvent{Modifiers: escapeChord.Modifiers, Text: "g", Target: event.Target}
	if !state.Shortcut(escapeEvent).Handled || !session.desk.released || state.modal != modalNone {
		t.Fatalf("Ctrl+Alt+G did not release capture cleanly: released=%v modal=%v", session.desk.released, state.modal)
	}

	// Re-bind F8: once released, disconnect opens the confirmation dialog.
	event = bindDisconnectShortcut(t, state)
	if !session.desk.released || !state.shortcutBound(event) || !state.Key(event).Handled ||
		state.modal != modalSessionLink || !state.sessionLink.disconnect || state.sessionLink.session != session.ID {
		t.Fatalf("released desktop disconnect dialog = modal %v link %+v", state.modal, state.sessionLink)
	}
	state.Click(hitSessionLinkCancel)

	// A read-only desktop never captures keyboard input, so disconnect works directly.
	session.desk.released = false
	session.desk.readOnly = true
	if !state.shortcutBound(event) || !state.Key(event).Handled ||
		state.modal != modalSessionLink || !state.sessionLink.disconnect || state.sessionLink.session != session.ID {
		t.Fatalf("read-only desktop disconnect dialog = modal %v link %+v", state.modal, state.sessionLink)
	}
}

func TestDisconnectShortcutLeavesSuperChordWhenUnavailable(t *testing.T) {
	state, _, _, shell := liveSession(t)
	shell.say("\x1b[=3u")
	state.Wake()
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'k'}
	if conflict, ok := state.shortcuts.bind(shortcutDisconnect, chord); !ok {
		t.Fatalf("could not bind disconnect to Super chord: %v", conflict)
	}
	// With terminal shortcut priority enabled, a live terminal keeps the Super chord.
	state.terminalShortcutPriority = true
	event := gfx.KeyEvent{Modifiers: chord.Modifiers, Text: "k", Target: state.activeTerminalFocusHit()}
	if state.shortcutBound(event) || state.Shortcut(event).Handled || state.modal != modalNone {
		t.Fatal("disconnect intercepted Super chord while terminal shortcut priority was enabled")
	}
	state.terminalShortcutPriority = false
	state.disconnect(&state.sessions[0])
	if state.shortcutBound(event) || state.Shortcut(event).Handled || state.modal != modalNone {
		t.Fatal("disconnect intercepted Super chord on an already disconnected session")
	}
}

func TestDisconnectShortcutMenuHints(t *testing.T) {
	state, _, _, _ := liveSession(t)
	check := func(id gfx.ID, bound bool) {
		t.Helper()
		canvas, _ := paintedTexts(state)
		row, ok := hitByID(canvas, id)
		if !ok || treePaintsText(canvas, row.Bounds, "F8") != bound {
			t.Fatalf("disconnect row %v present=%v, want F8 shown=%v", id, ok, bound)
		}
	}
	for _, bound := range []bool{false, true} {
		if bound {
			bindDisconnectShortcut(t, state)
		}
		state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
		check(hitTabMenuDisconnect, bound)
		state.tabMenu.open = false
		state.openTerminalMenu(&state.sessions[0])
		check(hitTerminalMenuDisconnect, bound)
		state.terminalMenu.open = false
	}
}
