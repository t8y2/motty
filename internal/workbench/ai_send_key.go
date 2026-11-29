package workbench

import "strings"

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

func (state *State) settingsAISendKeyLabel(key aiSendKey) string {
	m := state.messages.AISettings
	switch key {
	case aiSendOnControlEnter:
		return m.SendKeyControlEnter
	default:
		return m.SendKeyEnter
	}
}
