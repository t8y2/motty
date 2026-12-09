package workbench

import (
	"strings"
	"testing"
)

// An ended session must tell the reader the key that closes its tab, read from
// the shortcut bound here, so the platform's own shortcut is on screen instead
// of having to be remembered.
func TestAnEndedSessionNamesTheCloseKey(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.closeOnEnd = closeOnEndKeep // the hint is shown where the ended tab is kept
	label := state.shortcuts.chords.Chord(shortcutCloseTab).Label()
	if label == "" {
		t.Fatal("the close-tab shortcut is unbound, so the hint cannot name it")
	}

	shell.end(nil)
	state.Wake()

	if text := state.sessions[0].term.screen.Text(); !strings.Contains(text, label) {
		t.Fatalf("the ended screen does not name the close key %q:\n%s", label, text)
	}
}
