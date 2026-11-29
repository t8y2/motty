package workbench

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// aiSendKey is the key that sends a message from the assistant's message box.
// Enter has always sent, so a window that never chose one keeps it.
type aiSendKey uint8

const (
	aiSendOnEnter aiSendKey = iota
	aiSendOnControlEnter
)

func (key aiSendKey) String() string {
	switch key {
	case aiSendOnControlEnter:
		return "ctrl-enter"
	default:
		return "enter"
	}
}

func aiSendKeyFromString(value string) aiSendKey {
	switch strings.TrimSpace(value) {
	case "ctrl-enter":
		return aiSendOnControlEnter
	default:
		return aiSendOnEnter
	}
}

// sendsOnEnter reports whether the plain Enter key sends rather than making a
// line. With Ctrl+Enter chosen, a bare Enter belongs to the editor.
func (key aiSendKey) sendsOnEnter() bool { return key != aiSendOnControlEnter }

var settingsAISendKeyChoices = [...]aiSendKey{aiSendOnEnter, aiSendOnControlEnter}

// settingsAISendKeyLabel names the key the way shortcuts are named elsewhere:
// Cmd+Enter on macOS, Ctrl+Enter on other platforms.
func (state *State) settingsAISendKeyLabel(key aiSendKey) string {
	chord := keymap.Chord{Key: gfx.KeyEnter}
	if key == aiSendOnControlEnter {
		chord.Modifiers = keymap.Primary
	}
	return chord.Label()
}

// isSendChord reports Ctrl+Enter or Cmd+Enter with no other modifier. Both are
// read on every platform, as Ctrl/Cmd+J is.
func isSendChord(event gfx.KeyEvent) bool {
	return event.Key == gfx.KeyEnter && event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0 &&
		event.Modifiers&^(gfx.ModifierControl|gfx.ModifierMeta) == 0
}
