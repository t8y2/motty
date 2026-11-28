package workbench

import (
	"os"

	"github.com/vivaui/viva/gfx"
)

// sftpNameTone is what a row's name says about the entry besides its name. The
// listing already carries the mode, so the panel reads the tone off it instead
// of asking the server again.
type sftpNameTone uint8

const (
	sftpNamePlain sftpNameTone = iota
	sftpNameExecutable
	sftpNameUnreadable
)

// sftpNameToneFor is the tone a mode gives a row's name. A file the user can
// run is the one thing a plain name does not say, and a file nobody may read is
// the other: a file manager that told them apart by icon alone would need one
// icon per permission.
//
// A folder keeps the plain tone whatever its mode says. Every folder carries an
// execute bit, so the executable rule would color all of them, and what a folder
// the user cannot read does to a click is the panel's to explain when it is
// opened. A link keeps it too: its mode is the link's, not its target's.
func sftpNameToneFor(mode os.FileMode) sftpNameTone {
	if mode.IsDir() || mode&os.ModeSymlink != 0 {
		return sftpNamePlain
	}
	perm := mode.Perm()
	if perm&0o111 != 0 {
		// An execute-only mode (0111) has no read bit either. It is colored for
		// what it is first of all, a program the user can run.
		return sftpNameExecutable
	}
	if perm&0o444 == 0 {
		return sftpNameUnreadable
	}
	return sftpNamePlain
}

// sftpEntryNameColor is the name column's color for an entry of the mode. The
// tone is the pure part; only here does it become the theme's colors, so the
// rest of the row (icon, selection, hover, match) keeps the colors it had.
func (state *State) sftpEntryNameColor(mode os.FileMode) gfx.Color {
	switch sftpNameToneFor(mode) {
	case sftpNameExecutable:
		return state.pal.success
	case sftpNameUnreadable:
		return state.pal.danger
	}
	return state.pal.text
}
