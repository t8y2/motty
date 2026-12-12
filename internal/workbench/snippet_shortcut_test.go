package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func pressChord(state *State, chord keymap.Chord) gfx.EventResult {
	return state.Shortcut(gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string([]byte{chord.Char})})
}

// pressNamedKey delivers a named key through the window's OnKey handler, where
// a function key arrives in a real window (printable chords go to Shortcut).
func pressNamedKey(state *State, key gfx.Key) gfx.EventResult {
	return state.Key(gfx.KeyEvent{Key: key})
}

// openLegacySnippetsPage opens the retired Snippets page by section: the
// sidebar now points at Paths & Commands, but the shortcut editor these tests
// cover still lives on the page.
func openLegacySnippetsPage(state *State) {
	state.clearBroadcast()
	state.setActiveSection(sectionSnippets)
	state.save()
}

func TestASnippetShortcutSendsItFromTheTerminalAndIsKeptOnThisDevice(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: '1'}

	openLegacySnippetsPage(state)
	state.Click(hitSnippetAdd)
	typeInto(state, hitSnippetInlineName, "Restart nginx")
	typeInto(state, hitSnippetInlineCommand, "systemctl restart nginx")
	state.Click(hitSnippetInlineShortcut)
	if !state.snippets.inline.capturing {
		t.Fatal("the shortcut button did not start waiting for a chord")
	}
	pressChord(state, keymap.Chord{Char: 'r'})
	if !state.snippets.inline.capturing || state.snippets.inline.error != state.messages.Tools.SnippetShortcutInvalid {
		t.Fatalf("a bare character became a shortcut: capturing=%v error=%q", state.snippets.inline.capturing, state.snippets.inline.error)
	}
	taken := state.shortcuts.chords.Chord(shortcutFind)
	pressChord(state, taken)
	if !state.snippets.inline.capturing || state.snippets.inline.error == "" {
		t.Fatalf("a built-in chord was taken: capturing=%v error=%q", state.snippets.inline.capturing, state.snippets.inline.error)
	}
	pressChord(state, chord)
	if state.snippets.inline.capturing || state.snippets.inline.loadedSnap.Shortcut != chord || state.snippets.inline.error != "" {
		t.Fatalf("capturing=%v shortcut=%+v error=%q", state.snippets.inline.capturing, state.snippets.inline.loadedSnap.Shortcut, state.snippets.inline.error)
	}
	state.applyInlineSnippetEdits()
	state.flushInlineSnippetSave()
	if got := state.snippets.list[0].Shortcut; got != chord {
		t.Fatalf("saved shortcut = %+v", got)
	}

	// Away from the terminal the chord must not type into one that is out of sight.
	if got := pressChord(state, chord); got.Handled || shell.typed() != "" {
		t.Fatalf("snippets page: handled=%v, shell heard %q", got.Handled, shell.typed())
	}
	state.activeSection = sectionTerminal
	if got := pressChord(state, chord); !got.Handled || shell.typed() != "systemctl restart nginx\r" {
		t.Fatalf("handled=%v, shell heard %q", got.Handled, shell.typed())
	}
	held := gfx.KeyEvent{Modifiers: chord.Modifiers, Text: "1", Repeat: true}
	if got := state.Shortcut(held); !got.Handled || shell.typed() != "systemctl restart nginx\r" {
		t.Fatalf("a held key sent the snippet again: heard %q", shell.typed())
	}

	// A built-in shortcut cannot be moved onto it.
	state.openShortcutCapture(shortcutFind)
	pressChord(state, chord)
	if state.modal != modalShortcutCapture || state.shortcutError == "" || state.shortcuts.chords.Chord(shortcutFind) != taken {
		t.Fatalf("modal=%d error=%q find=%+v", state.modal, state.shortcutError, state.shortcuts.chords.Chord(shortcutFind))
	}
	state.clickShortcutCapture(hitShortcutCaptureCancel)

	if restarted := newTestState(t, options); len(restarted.snippets.list) != 1 || restarted.snippets.list[0].Shortcut != chord {
		t.Fatalf("restored snippets = %+v", restarted.snippets.list)
	}
	openLegacySnippetsPage(state)
	state.Click(hitSnippetInlineShortcutOff)
	if got := pressChord(state, chord); got.Handled {
		t.Fatal("a cleared shortcut still fired")
	}
	if restarted := newTestState(t, options); restarted.snippets.list[0].Shortcut.Valid() {
		t.Fatalf("a cleared shortcut came back: %+v", restarted.snippets.list[0])
	}
}

func TestAChordTwoSnippetsWantGoesToTheFirst(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: '2'}
	state.snippets.list = []snippet{{Name: "a", Command: "ls", Shortcut: chord}, {Name: "b", Command: "pwd"}}

	state.focusInlineSnippet(1)
	state.Click(hitSnippetInlineShortcut)
	pressChord(state, chord)
	if !state.snippets.inline.capturing || state.snippets.inline.error == "" || state.snippets.list[1].Shortcut.Valid() {
		t.Fatalf("a chord of snippet a was given to b: %+v", state.snippets.inline)
	}
}

// Alt+letter and Ctrl+letter are keys a terminal reads, but the editor binds
// them and says what the shell loses instead of refusing the chord (#2078).
func TestSnippetShortcutsTheTerminalReadsBindWithAWarning(t *testing.T) {
	for _, test := range []struct {
		name  string
		chord keymap.Chord
		label string
	}{
		{"alt letter", keymap.Chord{Modifiers: gfx.ModifierAlt, Char: 's'}, "Alt+S"},
		{"control letter", keymap.Chord{Modifiers: gfx.ModifierControl, Char: 'r'}, "Ctrl+R"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.snippets.list = []snippet{{Name: "a", Command: "ls"}}
			state.refreshSnippets()
			openLegacySnippetsPage(state)
			state.Click(hitSnippetInlineShortcut)
			pressChord(state, test.chord)
			if state.snippets.inline.capturing || state.snippets.inline.error != "" || state.snippets.inline.loadedSnap.Shortcut != test.chord {
				t.Fatalf("capturing=%v error=%q shortcut=%+v", state.snippets.inline.capturing, state.snippets.inline.error, state.snippets.inline.loadedSnap.Shortcut)
			}
			if got := state.snippets.inline.shortcutLbl; got != test.label {
				t.Fatalf("label = %q, want %q", got, test.label)
			}
			if got := state.snippets.inline.shortcutWarn; got != state.messages.Tools.SnippetShortcutWarn {
				t.Fatalf("warning = %q", got)
			}

			state.applyInlineSnippetEdits()
			state.flushInlineSnippetSave()
			if got := state.snippets.list[0].Shortcut; got != test.chord {
				t.Fatalf("saved shortcut = %+v", got)
			}
			restarted := newTestState(t, options)
			openLegacySnippetsPage(restarted)
			if restarted.snippets.list[0].Shortcut != test.chord || restarted.snippets.inline.shortcutWarn != restarted.messages.Tools.SnippetShortcutWarn {
				t.Fatalf("restored shortcut=%+v warning=%q", restarted.snippets.list[0].Shortcut, restarted.snippets.inline.shortcutWarn)
			}
		})
	}
}

// The chord the terminal would otherwise read sends the snippet once it is
// bound, which is what the warning tells the user they are trading away.
func TestAnAltLetterSnippetShortcutSendsFromTheTerminal(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)
	chord := keymap.Chord{Modifiers: gfx.ModifierAlt, Char: 's'}
	state.snippets.list = []snippet{{Name: "list", Command: "ls", Run: true, Shortcut: chord}}
	state.refreshSnippets()
	state.activeSection = sectionTerminal
	if got := pressChord(state, chord); !got.Handled || shell.typed() != "ls\r" {
		t.Fatalf("handled=%v, shell heard %q", got.Handled, shell.typed())
	}
}

// Command is the platform's app modifier: its chord is not sent to the
// terminal, so the editor gives no terminal warning for it.
func TestACommandSnippetShortcutWarnsNothing(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "a", Command: "ls"}}
	state.refreshSnippets()
	openLegacySnippetsPage(state)
	state.Click(hitSnippetInlineShortcut)
	chord := keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 's'}
	pressChord(state, chord)
	if state.snippets.inline.capturing || state.snippets.inline.error != "" || state.snippets.inline.loadedSnap.Shortcut != chord {
		t.Fatalf("capturing=%v error=%q shortcut=%+v", state.snippets.inline.capturing, state.snippets.inline.error, state.snippets.inline.loadedSnap.Shortcut)
	}
	if got := state.snippets.inline.shortcutWarn; got != "" {
		t.Fatalf("warning = %q, want none", got)
	}
}

// A bare character would replace typing in the terminal, so it stays invalid.
func TestABareCharacterNeverBecomesASnippetShortcut(t *testing.T) {
	for _, chord := range []keymap.Chord{{Char: 's'}, {Modifiers: gfx.ModifierShift, Char: 's'}} {
		if validForSnippet(chord) {
			t.Fatalf("%+v was accepted", chord)
		}
	}
	if !validForSnippet(keymap.Chord{Modifiers: gfx.ModifierAlt, Char: 's'}) {
		t.Fatal("Alt+S was refused")
	}
}

// A function key carries no text, so it can be a snippet shortcut on its own,
// unlike a bare character (#2833). It arrives as a named key through OnKey, so
// the editor records it there, warns that the terminal loses it, and keeps it
// across a restart by name rather than by character.
func TestAFunctionKeySnippetShortcutSendsFromTheTerminalAndIsKept(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)
	chord := keymap.Chord{Key: gfx.KeyF5}

	openLegacySnippetsPage(state)
	state.Click(hitSnippetAdd)
	typeInto(state, hitSnippetInlineName, "Run tests")
	typeInto(state, hitSnippetInlineCommand, "go test ./...")
	state.Click(hitSnippetInlineShortcut)
	if !state.snippets.inline.capturing {
		t.Fatal("the shortcut button did not start waiting for a chord")
	}
	if got := pressNamedKey(state, gfx.KeyF5); !got.Handled {
		t.Fatal("the function key was not taken while recording")
	}
	if state.snippets.inline.capturing || state.snippets.inline.loadedSnap.Shortcut != chord || state.snippets.inline.error != "" {
		t.Fatalf("capturing=%v shortcut=%+v error=%q", state.snippets.inline.capturing, state.snippets.inline.loadedSnap.Shortcut, state.snippets.inline.error)
	}
	if got := state.snippets.inline.shortcutLbl; got != "F5" {
		t.Fatalf("label = %q, want F5", got)
	}
	// The terminal reads a bare function key, so the editor says it takes it.
	if got := state.snippets.inline.shortcutWarn; got != state.messages.Tools.SnippetShortcutWarn {
		t.Fatalf("warning = %q", got)
	}
	state.applyInlineSnippetEdits()
	state.flushInlineSnippetSave()
	if got := state.snippets.list[0].Shortcut; got != chord {
		t.Fatalf("saved shortcut = %+v", got)
	}

	// Away from the terminal the chord must not type into one that is out of sight.
	state.activeSection = sectionSnippets
	if got := pressNamedKey(state, gfx.KeyF5); got.Handled || shell.typed() != "" {
		t.Fatalf("snippets page: handled=%v, shell heard %q", got.Handled, shell.typed())
	}
	state.activeSection = sectionTerminal
	if got := pressNamedKey(state, gfx.KeyF5); !got.Handled || shell.typed() != "go test ./...\r" {
		t.Fatalf("handled=%v, shell heard %q", got.Handled, shell.typed())
	}
	// A held function key must not send the snippet again.
	held := gfx.KeyEvent{Key: gfx.KeyF5, Repeat: true}
	if got := state.Key(held); !got.Handled {
		t.Fatal("a held function key was not handled")
	}
	if shell.typed() != "go test ./...\r" {
		t.Fatalf("a held function key sent the snippet again: heard %q", shell.typed())
	}

	// The shortcut survives a restart: its key name is stored, not a character.
	restarted := newTestState(t, options)
	if len(restarted.snippets.list) != 1 || restarted.snippets.list[0].Shortcut != chord {
		t.Fatalf("restored snippets = %+v", restarted.snippets.list)
	}
}

func TestResettingShortcutsUnbindsSnippetsTheyNowCollideWith(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	defaultPalette := state.shortcuts.chords.Chord(shortcutCommandPalette)
	moved := keymap.Chord{Modifiers: defaultPalette.Modifiers | gfx.ModifierAlt, Char: 'p'}
	if _, ok := state.shortcuts.bind(shortcutCommandPalette, moved); !ok {
		t.Fatal("could not move the command palette")
	}
	state.snippets.list = []snippet{{Name: "a", Command: "ls", Shortcut: defaultPalette}}
	state.save()
	if restarted := newTestState(t, options); restarted.snippets.list[0].Shortcut != defaultPalette {
		t.Fatalf("a free chord was not kept: %+v", restarted.snippets.list[0])
	}
	state.Click(hitShortcutReset)
	if state.snippets.list[0].Shortcut.Valid() {
		t.Fatalf("snippet kept a chord the palette now uses: %+v", state.snippets.list[0])
	}
}

func TestSnippetsPageSteadyPaintDoesNotAllocate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.snippets.list = []snippet{
		{Name: "Restart nginx", Command: "systemctl restart nginx", Run: true, Shortcut: keymap.Chord{Modifiers: gfx.ModifierAlt, Char: 's'}},
		{Name: "Disk", Command: "df -h"},
	}
	state.refreshSnippets()
	state.activeSection = sectionSnippets
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	allocations := testing.AllocsPerRun(100, func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	})
	if allocations != 0 {
		t.Fatalf("snippets page paint allocations = %v", allocations)
	}
}

func TestASnippetWithoutAShortcutIsSentFromItsPage(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "list all", Command: "ls --all", Run: true}}
	state.refreshSnippets()

	// With no terminal open there is nothing to send to, and the page stays.
	openLegacySnippetsPage(state)
	state.Click(hitSnippetSend)
	if state.activeSection != sectionSnippets || state.status != state.messages.Tools.StatusSnippetNoTerminal {
		t.Fatalf("section=%d status=%q", state.activeSection, state.status)
	}

	state.Click(hitHosts)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)
	openLegacySnippetsPage(state)
	state.Click(hitSnippetSend)
	if state.activeSection != sectionTerminal || shell.typed() != "ls --all\r" {
		t.Fatalf("button: section=%d, shell heard %q", state.activeSection, shell.typed())
	}
	if title := state.sessions[0].Title; !strings.Contains(state.status, title) {
		t.Fatalf("status %q does not name the terminal %q", state.status, title)
	}

	openLegacySnippetsPage(state)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if got := doubleClick(state, state.snippets.tree.RowID(0)); !got.Handled || state.activeSection != sectionTerminal || shell.typed() != "ls --all\rls --all\r" {
		t.Fatalf("double click: handled=%v section=%d, shell heard %q", got.Handled, state.activeSection, shell.typed())
	}
}

// A snippet sent from its page takes the page away and shows the terminal. The
// terminal must get the keyboard in the same move: the user came from a page
// whose button kept it, and no click lands on the terminal in between (#1160).
func TestSendingASnippetFromThePageReturnsTheKeyboardToTheTerminal(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "list all", Command: "ls --all", Run: true}}
	state.refreshSnippets()
	world.connectFirst(t, state)
	want := state.activeTerminalFocusHit()
	if want.IsZero() {
		t.Fatal("no terminal focus target")
	}

	openLegacySnippetsPage(state)
	state.Click(hitSnippetSend)
	if state.activeSection != sectionTerminal {
		t.Fatalf("section = %d, want the terminal", state.activeSection)
	}
	if state.pendingFocus != want {
		t.Fatalf("pending focus = %v, want the terminal %v", state.pendingFocus, want)
	}
	canvas, _ := paintAt(state, gfx.Size{Width: 1200, Height: 800})
	if got := canvas.FocusOnce(); got != want {
		t.Fatalf("paint asked for focus %v, want the terminal %v", got, want)
	}
	if !state.pendingFocus.IsZero() {
		t.Fatal("the focus request was not consumed")
	}
}

func TestRightClickingASnippetRowOpensItsMenu(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "a", Command: "echo a"}, {Name: "b", Command: "echo b", Run: true}}
	state.refreshSnippets()
	state.Click(hitHosts)
	world.connectFirst(t, state)
	shell := world.conns[0].shell(t)

	openLegacySnippetsPage(state)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	secondary := gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: state.snippets.tree.RowID(1)}
	if got := pointer(state, secondary); !got.Handled || !state.snippetMenu.open || state.snippetMenu.index != 1 || state.snippets.selected != 1 {
		t.Fatalf("handled=%v menu=%+v selected=%d", got.Handled, state.snippetMenu, state.snippets.selected)
	}
	chooseMenu(t, state, hitSnippetMenuSend)
	if state.snippetMenu.open || state.activeSection != sectionTerminal || shell.typed() != "echo b\r" {
		t.Fatalf("menu open=%v section=%d, shell heard %q", state.snippetMenu.open, state.activeSection, shell.typed())
	}

	openLegacySnippetsPage(state)
	var rowCanvas gfx.Canvas
	state.Paint(&rowCanvas, gfx.Size{Width: 1400, Height: 900})
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: state.snippets.tree.RowID(0)})
	chooseMenu(t, state, hitSnippetMenuDelete)
	if state.modal != modalSnippetDelete || len(state.snippets.list) != 2 {
		t.Fatalf("the menu delete opened modal %d with %d snippets", state.modal, len(state.snippets.list))
	}
	state.Click(hitSnippetDeleteCancel)
	if state.modal != modalNone || len(state.snippets.list) != 2 {
		t.Fatalf("cancel left modal %d with %d snippets", state.modal, len(state.snippets.list))
	}
	state.Click(hitSnippetRemove)
	state.Click(hitSnippetDeleteConfirm)
	if len(state.snippets.list) != 1 || state.snippets.list[0].Name != "b" {
		t.Fatalf("snippets after delete: %+v", state.snippets.list)
	}
}

func TestSendingASnippetFromThePageAsksWhichTerminalWhenThereAreSeveral(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{Name: "list", Command: "ls", Run: true}}
	state.refreshSnippets()
	first := world.connectFirst(t, state)
	state.Click(hitPaneSplitHorizontal)
	firstShell, splitShell := first.shell(t), world.shared[0].shell(t)
	firstID := state.sessions[0].ID
	if state.activeSessionID == firstID {
		t.Fatalf("the split should be the active session")
	}

	openLegacySnippetsPage(state)
	state.Click(hitSnippetSend)
	if !state.snippetMenu.open || !state.snippetMenu.pick || firstShell.typed() != "" || splitShell.typed() != "" {
		t.Fatalf("menu=%+v, first heard %q, split heard %q: nothing is sent before a terminal is chosen", state.snippetMenu, firstShell.typed(), splitShell.typed())
	}
	clickPageMenuRow(t, state, state.sessions[0].Title)
	if firstShell.typed() != "ls\r" || splitShell.typed() != "" {
		t.Fatalf("first heard %q, split heard %q", firstShell.typed(), splitShell.typed())
	}
	if state.activeSection != sectionTerminal || state.activeSessionID != firstID {
		t.Fatalf("section=%d active=%d, want the chosen terminal shown", state.activeSection, state.activeSessionID)
	}
}

func TestLeavingSnippetsWhileRecordingShortcutRestoresButtonLabel(t *testing.T) {
	t.Run("saved snippet without shortcut", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		state.snippets.list = []snippet{{Name: "List", Command: "ls"}}
		state.refreshSnippets()

		openLegacySnippetsPage(state)
		state.Click(hitSnippetInlineShortcut)
		if !state.snippets.inline.capturing || state.snippets.inline.shortcutLbl != state.messages.Tools.SnippetShortcutRecording {
			t.Fatalf("before leave: capturing=%v label=%q", state.snippets.inline.capturing, state.snippets.inline.shortcutLbl)
		}

		state.Click(hitHosts)
		openLegacySnippetsPage(state)
		if state.snippets.inline.capturing {
			t.Fatal("capturing stayed true after leaving and returning to Snippets")
		}
		if got, want := state.snippets.inline.shortcutLbl, state.messages.Tools.SnippetShortcutNone; got != want {
			t.Fatalf("shortcut label = %q, want %q", got, want)
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		hit, ok := hitByID(&canvas, hitSnippetInlineShortcut)
		if !ok {
			t.Fatal("shortcut button was not painted")
		}
		if hit.Label != state.messages.Tools.SnippetShortcutNone {
			t.Fatalf("painted shortcut button label = %q, want %q", hit.Label, state.messages.Tools.SnippetShortcutNone)
		}
	})

	t.Run("saved snippet with terminal-warning shortcut", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)
		chord := keymap.Chord{Modifiers: gfx.ModifierAlt, Char: 's'}
		state.snippets.list = []snippet{{Name: "List", Command: "ls", Shortcut: chord}}
		state.refreshSnippets()

		openLegacySnippetsPage(state)
		state.Click(hitSnippetInlineShortcut)
		if !state.snippets.inline.capturing || state.snippets.inline.shortcutLbl != state.messages.Tools.SnippetShortcutRecording {
			t.Fatalf("before leave: capturing=%v label=%q", state.snippets.inline.capturing, state.snippets.inline.shortcutLbl)
		}

		state.Click(hitKeychain)
		openLegacySnippetsPage(state)
		if state.snippets.inline.capturing {
			t.Fatal("capturing stayed true after leaving and returning to Snippets")
		}
		if got, want := state.snippets.inline.shortcutLbl, chordLabel(chord); got != want {
			t.Fatalf("shortcut label = %q, want %q", got, want)
		}
		if got, want := state.snippets.inline.shortcutWarn, state.messages.Tools.SnippetShortcutWarn; got != want {
			t.Fatalf("shortcut warning = %q, want %q", got, want)
		}
	})

	t.Run("draft snippet", func(t *testing.T) {
		_, options := newWorld(t)
		state := newTestState(t, options)

		openLegacySnippetsPage(state)
		state.Click(hitSnippetAdd)
		typeInto(state, hitSnippetInlineName, "Draft")
		state.Click(hitSnippetInlineShortcut)
		if !state.snippets.inline.capturing || state.snippets.inline.shortcutLbl != state.messages.Tools.SnippetShortcutRecording {
			t.Fatalf("before leave: capturing=%v label=%q", state.snippets.inline.capturing, state.snippets.inline.shortcutLbl)
		}

		state.Click(hitHosts)
		openLegacySnippetsPage(state)
		if !state.snippets.inline.draft {
			t.Fatal("draft state was lost after leaving and returning")
		}
		if state.snippets.inline.capturing {
			t.Fatal("capturing stayed true on draft after leaving and returning")
		}
		if got, want := state.snippets.inline.shortcutLbl, state.messages.Tools.SnippetShortcutNone; got != want {
			t.Fatalf("draft shortcut label = %q, want %q", got, want)
		}
	})
}
