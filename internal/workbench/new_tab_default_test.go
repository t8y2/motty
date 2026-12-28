package workbench

import (
	"testing"

	"motty/internal/localshell"

	"github.com/vivaui/viva/gfx"
)

func TestNewTabOnlyLocalTerminal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.hosts = nil
	state.hostDataChanged()
	shells := []localshell.Choice{{Name: "sh", Path: "sh", Default: true}, {Name: "bash", Path: "bash"}}
	setupLocalShellMenu(state, shells[:1], nil)
	state.Click(hitNewTab)
	if state.modal != modalNone || len(state.sessions) != 1 || !state.sessions[0].isLocal() {
		t.Fatal("the only terminal should open without a picker")
	}
	setupLocalShellMenu(state, shells, nil)
	state.Click(hitVerticalTabsNew)
	if state.modal != modalCommandPalette || !state.commandPalette.connect || len(state.sessions) != 1 {
		t.Fatal("multiple shells should still offer a choice")
	}
}

func TestNewTabPickerSearchFocus(t *testing.T) {
	for _, method := range []string{"search", "row", "click"} {
		t.Run(method, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.newTabHostID = state.hosts[0].CatalogID
			state.openCommandPalette()
			setCommandPaletteQuery(state, "choose a connection")
			row := state.commandPalette.rowID(0)
			switch method {
			case "search":
				state.Key(gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter})
			case "row":
				state.Key(gfx.KeyEvent{Target: row, Key: gfx.KeyEnter})
			case "click":
				state.Click(row)
			}
			if state.modal != modalCommandPalette || !state.commandPalette.connect {
				t.Fatal("expected the connection picker")
			}
			var canvas gfx.Canvas
			size := gfx.Size{Width: 1400, Height: 900}
			state.Paint(&canvas, size)
			if got := canvas.TakeFocusOnce(); got != hitCommandPaletteSearch {
				t.Fatalf("picker focus = %v, want search", got)
			}
			canvas.Reset()
			state.Paint(&canvas, size)
			if canvas.FocusOnce() == hitCommandPaletteSearch {
				t.Fatal("a later paint must not reclaim search focus")
			}
		})
	}
}

func TestNewTabKeyboardPickerBypassesDefaultHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.newTabHostID = state.hosts[0].CatalogID
	press := func(action shortcutAction) gfx.EventResult {
		chord := state.shortcuts.chords.Chord(action)
		return state.Shortcut(gfx.KeyEvent{Modifiers: chord.Modifiers, Text: string(chord.Char)})
	}
	if result := press(shortcutNewTab); !result.Handled || len(state.sessions) != 1 || state.sessions[0].host.CatalogID != state.newTabHostID {
		t.Fatal("New Tab should still open the default host")
	}
	if result := press(shortcutCommandPalette); !result.Handled || result.Focus != hitCommandPaletteSearch {
		t.Fatal("the palette shortcut did not focus search")
	}
	setCommandPaletteQuery(state, "choose a connection")
	enter := gfx.KeyEvent{Target: hitCommandPaletteSearch, Key: gfx.KeyEnter}
	if result := state.Key(enter); !result.Handled || state.modal != modalCommandPalette || !state.commandPalette.connect || len(state.sessions) != 1 {
		t.Fatal("the command should open the picker without connecting")
	}
	other := state.hosts[1]
	setCommandPaletteQuery(state, other.Label)
	state.Key(enter)
	if state.modal != modalNone || len(state.sessions) != 2 || state.sessions[1].host.CatalogID != other.CatalogID || state.newTabHostID != state.hosts[0].CatalogID {
		t.Fatal("choosing another connection should not change the default")
	}
}

func TestNewTabDefaultHost(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.label.Insert("Default")
	state.editor.address.Insert("192.0.2.87")
	state.editor.user.Insert("tester")
	state.Click(hitDialogNewTabDefault)
	state.Click(hitDialogSubmit)
	host := state.hosts[len(state.hosts)-1]
	if state.modal != modalNone || host.Label != "Default" || state.newTabHostID != host.CatalogID {
		t.Fatalf("saving default host: %s", state.dialogError)
	}

	state = newTestState(t, options)
	state.Click(hitVerticalTabsNew)
	if state.modal != modalNone || len(state.sessions) != 1 || state.sessions[0].host.CatalogID != host.CatalogID {
		t.Fatal("new tab did not connect to the saved default after restart")
	}
	if want := state.activeTerminalFocusHit(); want.IsZero() || state.pendingFocus != want {
		t.Fatalf("default host focus = %v, want %v", state.pendingFocus, want)
	}
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitNewTab})
	if state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatal("secondary press should still open the picker")
	}
	state.closeCommandPalette()
	other := state.hosts[0]
	state.openEditHostID(other.ID)
	state.Click(hitDialogNewTabDefault)
	state.Click(hitDialogSubmit)
	if state.newTabHostID != other.CatalogID {
		t.Fatalf("replacing default host: %s", state.dialogError)
	}
	state.openEditHostID(other.ID)
	canvas, _ := paintedTexts(state)
	if check, ok := hitByID(canvas, hitDialogNewTabDefault); !ok || !check.Checked {
		t.Fatal("editing the default should show a checked box")
	}
	state.Click(hitDialogNewTabDefault)
	state.Click(hitDialogSubmit)
	state.Click(hitNewTab)
	if state.newTabHostID != "" || state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatal("clearing the default should restore the picker")
	}
}
