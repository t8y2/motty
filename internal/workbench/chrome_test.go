package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// windowKeyRoutes and its pointer and wheel peers deliver an event the way the
// window's Config does: the page's own elements first, then the application's
// handlers.
func windowKeyRoutes(state *State, event gfx.KeyEvent) gfx.EventResult {
	return state.WindowConfig(app.Config{OnKey: state.Key}).OnKey(event)
}

func windowPointerRoutes(state *State, event gfx.PointerEvent) gfx.EventResult {
	return state.WindowConfig(app.Config{OnPointer: state.Pointer}).OnPointer(event)
}

func windowScrollRoutes(state *State, event gfx.ScrollEvent) gfx.EventResult {
	return state.WindowConfig(app.Config{OnScroll: state.Scroll}).OnScroll(event)
}

// hitByID finds the control painted with id. A form field's title is a hit with
// the control's identity too, so the control comes before its label.
func hitByID(canvas *gfx.Canvas, id gfx.ID) (gfx.Hit, bool) {
	if rowLabel, ok := menuRowLabel(id); ok {
		for _, hit := range canvas.Hits() {
			if hit.Role == gfx.RoleMenuItem && hit.Label == rowLabel {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	var label gfx.Hit
	var labelled bool
	for _, hit := range canvas.Hits() {
		if hit.ID != id {
			continue
		}
		if !hit.IsLabel {
			return hit, true
		}
		if !labelled {
			label, labelled = hit, true
		}
	}
	return label, labelled
}

// hitByLabel finds the first painted button with label: a page-owned dialog
// button is named by its place, not by an application identity. The first
// match is the dialog's, because the page declares dialogs before the section
// body is painted; a section can carry a button with the same label.
func hitByLabel(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	return hitByLabelSnapshot(canvas.Hits(), label)
}

// hitByLabelSnapshot is hitByLabel over a snapshot's hits.
func hitByLabelSnapshot(hits []gfx.Hit, label string) (gfx.Hit, bool) {
	for _, hit := range hits {
		if hit.Label == label && hit.Role == gfx.RoleButton {
			return hit, true
		}
	}
	return gfx.Hit{}, false
}

// narrowSection paints the state with the assistant panel as wide as it goes,
// which leaves the section beside it the least room it promises: about 345px on
// a 1262-wide window, the narrowest a real window can put a section in.
func narrowSection(t *testing.T, state *State) (*gfx.Canvas, []string) {
	t.Helper()
	state.ai.open = true
	state.ai.panelWidth = 5000
	return paintAt(state, gfx.Size{Width: 1262, Height: 900})
}

// headerHit is the control with id nearest the top: a section paints some of its
// buttons twice, once in its header and once in its empty state.
func headerHit(t *testing.T, canvas *gfx.Canvas, id gfx.ID) gfx.Hit {
	t.Helper()
	var found gfx.Hit
	first := true
	for _, hit := range canvas.Hits() {
		if hit.ID == id && (first || hit.Bounds.Y < found.Bounds.Y) {
			found, first = hit, false
		}
	}
	if first {
		t.Fatalf("hit %d is not painted", id)
	}
	return found
}
