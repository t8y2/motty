//go:build !darwin

package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

// defaultPaneSplitChords are the split bindings this platform ships: Control
// with Shift, because Control+Alt belongs to the window managers of GNOME and
// KDE (workspace switching, terminal launch), and a chord there is taken by the
// desktop before Motty ever sees it. Control+Shift+D and Control+Shift+E are
// clear of Motty's other defaults.
func defaultPaneSplitChords() (horizontal, vertical keymap.Chord) {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'd'},
		keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'e'}
}

// defaultBroadcastChord is the broadcast-input binding this platform ships:
// Control with Shift for the reason the split chords use it, and clear of
// Motty's other defaults. Control+Alt+I would never leave GNOME and KDE.
// defaultBroadcastAllChord adds Alt to it for the broadcast to all tabs.
func defaultBroadcastAllChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift | gfx.ModifierAlt, Char: 'i'}
}

func defaultBroadcastChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'i'}
}

// defaultSelectAllChord is Control+Shift+A, the Select All of Windows Terminal
// and GNOME Terminal: the plain Control+A belongs to the shell. The Assistant,
// which held it before, moved to defaultAssistantChord.
func defaultSelectAllChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'a'}
}

// defaultAssistantChord keeps the letter and swaps Control for Alt, as the
// Duplicate Terminal default does with Alt+Shift+T.
func defaultAssistantChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierAlt | gfx.ModifierShift, Char: 'a'}
}

// defaultQuickConnectChord is Control+Shift+Q: the letter says quick, and the
// chord is clear of Motty's other defaults and of the Control+Shift chords the
// terminals use (split D/E, broadcast I, select all A).
func defaultQuickConnectChord() keymap.Chord {
	return keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'q'}
}
