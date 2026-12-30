package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The Windows renderer used to fail the entire frame when a fixed-pitch
// draft contained a NUL. Exercise the actual composer and Direct3D renderer.
func TestCommandComposerDrawsEmbeddedNUL(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := state.composerSession()
	view := gridPageWindow(t, state, gfx.Size{Width: 1024, Height: 680})
	before := shell.typed()
	for _, draft := range []string{"echo 😀\x00after", "echo next"} {
		state.loadCommandDraft(session, draft)
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		if err := view.Expect("text", draft); err != nil {
			t.Fatal(err)
		}
		if _, err := view.Image(); err != nil {
			t.Fatal(err)
		}
	}
	if shell.typed() != before {
		t.Fatal("drawing a draft sent it to the shell")
	}
}
