package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// A background tab running an alt-screen or DECSTBM program (such as a TUI
// with a pinned footer) must hear the new window size immediately when the
// window resizes. Otherwise its screen is resized (and DECSTBM margins reset
// on a row change) while the program keeps painting for the old size, corrupting
// the terminal until another resize happens.
func TestHiddenTerminalWithScrollRegionResizesShellImmediately(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	// Simulate an inline TUI with a pinned footer below a DECSTBM scroll region.
	state.applyOutput(session, []byte("\x1b[1;18r\x1b[20;1H> Ask Codex to do anything"))
	if !session.term.screen.ScrollRegionActive() {
		t.Fatal("expected DECSTBM scroll region to be active")
	}

	// Hide the terminal behind another page (same as an inactive tab/workspace).
	state.activeSection = sectionSettings
	before := shell.resizeCount()
	state.Resize(gfx.Size{Width: 900, Height: 650})

	cols, rows := session.term.screen.Size()
	if shell.resizeCount() != before+1 {
		t.Fatalf("hidden DECSTBM shell received %d resizes, want 1", shell.resizeCount()-before)
	}
	if got := shell.lastResize(); got != [2]int{cols, rows} {
		t.Fatalf("hidden DECSTBM shell resized to %v, want %dx%d", got, cols, rows)
	}
	if session.term.shellWaiting {
		t.Fatal("hidden DECSTBM shell should not remain queued after immediate resize")
	}
}

func TestHiddenTerminalInAltScreenResizesShellImmediately(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.applyOutput(session, []byte("\x1b[?1049hfull-screen tui"))
	if !session.term.screen.Modes().AltScreen {
		t.Fatal("expected alt screen to be active")
	}

	state.activeSection = sectionSettings
	before := shell.resizeCount()
	state.Resize(gfx.Size{Width: 900, Height: 650})

	cols, rows := session.term.screen.Size()
	if shell.resizeCount() != before+1 {
		t.Fatalf("hidden alt-screen shell received %d resizes, want 1", shell.resizeCount()-before)
	}
	if got := shell.lastResize(); got != [2]int{cols, rows} {
		t.Fatalf("hidden alt-screen shell resized to %v, want %dx%d", got, cols, rows)
	}
	if session.term.shellWaiting {
		t.Fatal("hidden alt-screen shell should not remain queued after immediate resize")
	}
}

func TestHiddenTerminalWithScrollRegionFlushesAfterPointerRelease(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.applyOutput(session, []byte("\x1b[1;18r\x1b[20;1H> Ask Codex to do anything"))

	state.activeSection = sectionSettings
	state.pointerHeld = true
	before := shell.resizeCount()
	state.Resize(gfx.Size{Width: 900, Height: 650})
	if shell.resizeCount() != before {
		t.Fatalf("shell resized while pointer was held")
	}
	if !session.term.shellWaiting {
		t.Fatal("expected shell size to be queued while pointer is held")
	}
	// A second drag step runs after the first resize already reset DECSTBM
	// margins; the pending hidden-sync intent must survive until release.
	state.Resize(gfx.Size{Width: 820, Height: 580})
	if shell.resizeCount() != before {
		t.Fatalf("shell resized on second drag step while pointer was held")
	}

	state.pointerHeld = false
	state.flushShellSizes()
	cols, rows := session.term.screen.Size()
	if shell.resizeCount() != before+1 {
		t.Fatalf("hidden DECSTBM shell received %d resizes after pointer release, want 1", shell.resizeCount()-before)
	}
	if got := shell.lastResize(); got != [2]int{cols, rows} {
		t.Fatalf("hidden DECSTBM shell resized to %v after pointer release, want %dx%d", got, cols, rows)
	}
}

func TestHiddenTerminalWithScrollRegionSyncsAcrossNonPointerResizeSteps(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.applyOutput(session, []byte("\x1b[1;18r\x1b[20;1H> Ask Codex to do anything"))
	if !session.term.screen.ScrollRegionActive() {
		t.Fatal("expected DECSTBM scroll region to be active")
	}

	// Simulate an OS-driven window-border drag where pointerHeld stays false.
	state.activeSection = sectionSettings
	before := shell.resizeCount()
	state.Resize(gfx.Size{Width: 900, Height: 650})
	if shell.resizeCount() != before+1 {
		t.Fatalf("first non-pointer resize sent %d resizes, want 1", shell.resizeCount()-before)
	}
	if session.term.screen.ScrollRegionActive() {
		t.Fatal("expected row resize to reset DECSTBM margins before program redraw")
	}

	// Second resize step arrives before the program has sent new DECSTBM margins.
	state.Resize(gfx.Size{Width: 820, Height: 580})
	cols, rows := session.term.screen.Size()
	if shell.resizeCount() != before+2 {
		t.Fatalf("second non-pointer resize sent %d total resizes, want 2", shell.resizeCount()-before)
	}
	if got := shell.lastResize(); got != [2]int{cols, rows} {
		t.Fatalf("hidden DECSTBM shell resized to %v on second step, want %dx%d", got, cols, rows)
	}
	if session.term.shellWaiting {
		t.Fatal("hidden DECSTBM shell should not remain queued after second non-pointer resize")
	}
}
