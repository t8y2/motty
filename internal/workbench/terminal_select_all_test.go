package workbench

import (
	"errors"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func TestTerminalSelectAllRespectsCopyOnSelect(t *testing.T) {
	for _, entry := range []string{"shortcut", "context-menu", "menu-bar"} {
		for _, copyOnSelect := range []bool{false, true} {
			name := entry + "/disabled"
			if copyOnSelect {
				name = entry + "/enabled"
			}
			t.Run(name, func(t *testing.T) {
				state, _, _, shell := liveSession(t)
				session, _ := state.sessionByIDPointer(state.activeSessionID)
				shell.say("selected output")
				state.Wake()
				state.terminalCopyOnSelect = copyOnSelect
				clipboard := "earlier clipboard"
				writes := 0
				state.options.SetClipboardText = func(value string) error {
					clipboard = value
					writes++
					return nil
				}
				state.options.ClipboardText = func() (string, error) { return clipboard, nil }
				chord := state.shortcuts.chords.Chord(shortcutSelectAll)
				press := gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: chord.Modifiers, Text: string(chord.Char)}
				switch entry {
				case "shortcut":
					if result := state.Shortcut(press); !result.Handled || !result.Repaint {
						t.Fatalf("Select All shortcut = %+v", result)
					}
				case "context-menu":
					state.openTerminalMenu(session)
					chooseMenu(t, state, hitTerminalMenuSelectAll)
				case "menu-bar":
					if result := state.runMenuAction(shortcutSelectAll); !result.Handled || !result.Repaint {
						t.Fatalf("Select All menu bar action = %+v", result)
					}
				}
				if !session.term.selection.selected {
					t.Fatal("Select All did not retain the selection")
				}
				if !copyOnSelect {
					if writes != 0 || clipboard != "earlier clipboard" || session.term.selection.copied != "" {
						t.Fatalf("disabled copy-on-select wrote clipboard: writes=%d clipboard=%q copied=%q", writes, clipboard, session.term.selection.copied)
					}
					return
				}
				want := session.term.selection.text(session.term.screen)
				if writes != 1 || clipboard != want || session.term.selection.copied != want {
					t.Fatalf("copy-on-select writes=%d clipboard=%q copied=%q, want %q", writes, clipboard, session.term.selection.copied, want)
				}

				// A held shortcut and its release must not overwrite text copied later.
				clipboard = "copied elsewhere"
				if entry == "shortcut" {
					press.Repeat = true
					if result := state.Shortcut(press); !result.Handled {
						t.Fatalf("Select All repeat = %+v", result)
					}
					press.Repeat, press.Release = false, true
					if result := state.Shortcut(press); !result.Handled {
						t.Fatalf("Select All release = %+v", result)
					}
				}
				// Right-click paste must use the current clipboard without copying the
				// already-copied selection over it.
				state.terminalRightClickPaste = true
				rightClick(state, session, 400, 300)
				if writes != 1 || clipboard != "copied elsewhere" || shell.typed() != "copied elsewhere" {
					t.Fatalf("right-click overwrote clipboard: writes=%d clipboard=%q input=%q", writes, clipboard, shell.typed())
				}
			})
		}
	}
}

func TestTerminalSelectAllKeepsSelectionWhenCopyFails(t *testing.T) {
	for _, entry := range []string{"shortcut", "context-menu", "menu-bar"} {
		t.Run(entry, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			shell.say("selected output")
			state.Wake()
			state.terminalCopyOnSelect = true
			clipboard := "earlier clipboard"
			copyErr := errors.New("clipboard unavailable")
			state.options.SetClipboardText = func(value string) error {
				if copyErr != nil {
					return copyErr
				}
				clipboard = value
				return nil
			}
			selectAll := func() {
				switch entry {
				case "shortcut":
					chord := state.shortcuts.chords.Chord(shortcutSelectAll)
					if result := state.Shortcut(gfx.KeyEvent{Target: state.activeTerminalFocusHit(), Modifiers: chord.Modifiers, Text: string(chord.Char)}); !result.Handled || !result.Repaint {
						t.Fatalf("Select All shortcut = %+v", result)
					}
				case "context-menu":
					state.openTerminalMenu(session)
					chooseMenu(t, state, hitTerminalMenuSelectAll)
				case "menu-bar":
					if result := state.runMenuAction(shortcutSelectAll); !result.Handled || !result.Repaint {
						t.Fatalf("Select All menu bar action = %+v", result)
					}
				}
			}
			selectAll()
			if !session.term.selection.selected || session.term.selection.copied != "" || clipboard != "earlier clipboard" || state.status != state.messages.ActionFeedback.ClipboardFailed {
				t.Fatalf("failed copy lost selection or hid error: selected=%v copied=%q clipboard=%q status=%q", session.term.selection.selected, session.term.selection.copied, clipboard, state.status)
			}
			if len(state.fileNotices.items) != 1 {
				t.Fatalf("failed copy notices = %+v, want one visible error notice", state.fileNotices.items)
			}
			if notice := state.fileNotices.items[0]; notice.title != state.messages.MenuCopy || notice.detail != state.messages.ActionFeedback.ClipboardFailed || notice.kind != components.ToastError {
				t.Fatalf("failed copy notice = %+v", notice)
			}
			copyErr = nil
			selectAll()
			want := session.term.selection.text(session.term.screen)
			if clipboard != want || session.term.selection.copied != want {
				t.Fatalf("retry did not copy selection: clipboard=%q copied=%q want=%q", clipboard, session.term.selection.copied, want)
			}
			if got := shell.typed(); got != "" {
				t.Fatalf("Select All sent terminal input: %q", got)
			}
		})
	}
}
