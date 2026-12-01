//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// A window with no session opens on the hosts page, and the box that names a
// connection starts with the keyboard: typing reaches it without a click.
func TestEmptyWindowStartsWithTheKeyboardInTheHostSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := hostSearchHeadlessView(t, state, gfx.Size{Width: 1400, Height: 900})
	if focused := view.Snapshot().Focused; focused != hitSearch {
		t.Fatalf("focus = %s, want %s", tree.Text(focused), tree.Text(hitSearch))
	}
	if err := view.Type("router"); err != nil {
		t.Fatal(err)
	}
	if state.search.String() != "router" {
		t.Fatalf("typing reached %q, want the host search", state.search.String())
	}
}

// hostSearchHeadlessView paints the workbench in a headless window, the way a
// new window shows it, and returns the session the test drives.
func hostSearchHeadlessView(t *testing.T, state *State, size gfx.Size) *headless.Session {
	t.Helper()
	view, err := headless.Open(app.Config{
		Width: int(size.Width), Height: int(size.Height), Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(c.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}
