package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The bottom strip paints the tools its declaration laid out. Dismissing the
// command palette during its declaration makes the notes panel visible again
// after the strip already declared no tools; the paint must not address boxes
// that were never declared, and the next paint shows the strip's notes tool.
func TestBottomDockPaintsDeclaredStrip(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	session.term = nil
	session.restored = true
	state.ensureToolbarDock()
	for i := range state.toolbars.dock {
		entry := &state.toolbars.dock[i]
		if entry.Group == toolbarTerminal && entry.Key == "notes" {
			entry.Zone = toolbarDockBottom
		}
	}
	state.noteSidebarState().open = true
	state.openCommandPalette()
	size := gfx.Size{Width: 1400, Height: 900}
	paintAt(state, size)
	if state.modal != modalCommandPalette {
		t.Fatalf("modal = %v, want command palette", state.modal)
	}
	clickInEventPass(t, state, size, hitCommandPaletteDismiss)
	if state.modal != modalNone {
		t.Fatalf("modal = %v after dismiss, want none", state.modal)
	}
	paintAt(state, size)
	found := false
	for _, hit := range state.toolbarDock.hits[:state.toolbarDock.count] {
		if hit.tool.id == hitNotesPanel && hit.zone == toolbarDockBottom {
			found = hit.bounds.Width > 0 && hit.bounds.Height > 0
		}
	}
	if !found {
		t.Fatal("bottom strip did not paint the notes tool after the palette closed")
	}
}
