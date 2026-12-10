//go:build darwin

package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// defaultPaneSplitChords are the split bindings this platform ships: the chords
// Warp, iTerm2 and the macOS terminals use, so a split is where a terminal user
// expects it. Command+D and Shift+Command+D are clear of both Motty's other
// defaults and the menu bar Viva installs.
func defaultPaneSplitChords() (horizontal, vertical keymap.Chord) {
	return keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 'd'},
		keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'd'}
}

// defaultBroadcastChord is the broadcast-input binding this platform ships.
// Command+Option+I is clear of Motty's other defaults and of the menu bar.
// defaultBroadcastAllChord adds Shift to it for the broadcast to all tabs.
func defaultBroadcastAllChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierAlt | gfx.ModifierShift, Char: 'i'}
}

func defaultBroadcastChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierAlt, Char: 'i'}
}

func defaultSelectAllChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierMeta, Char: 'a'}
}

func defaultAssistantChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'a'}
}

// defaultQuickConnectChord is Command+Shift+O. Command+Shift+Q is the system's
// Log Out and never reaches an application, so the default takes O for open
// instead, which is clear of Motty's defaults and the menu bar.
func defaultQuickConnectChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierMeta | gfx.ModifierShift, Char: 'o'}
}
