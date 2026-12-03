//go:build darwin || windows || linux

package workbench

import (
	"fmt"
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

// Clearing the host search is a change to the list being declared: the toolbar
// is declared after the Tree, so the clear must wait for the paint to end. Run
// during it, it rebuilt the rows under the frame that had already declared
// them, and a group row's painter was then asked for a host row's avatar
// (#2059). The filtered tree here is two group rows below one another, while
// the cleared one starts with the Default group and its hosts, so the row
// under the second group row changes kind.
func TestClearingTheHostSearchKeepsTheDeclaredRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	query := "a"
	for i := range state.hosts {
		host := &state.hosts[i]
		host.Label = fmt.Sprintf("srv%d", i+1)
		host.Address = fmt.Sprintf("10.0.0.%d", i+1)
		host.User = "root"
		host.Group, host.Tags, host.Notes = "", "", ""
		host.Icon = hostIconKey // "a" must not match a host, only the groups
	}
	for _, name := range []string{"Alpha", "Beta"} {
		if !state.createHostRootGroup(name) {
			t.Fatalf("creating group %q: %s", name, state.dialogError)
		}
	}
	state.hostDataChanged()
	view := hostSearchHeadlessView(t, state, gfx.Size{Width: 1400, Height: 900})
	if err := view.Type(query); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(state.hostTreeRows) != 2 || state.hostTreeRows[1].Kind != hostTreeGroup {
		t.Fatalf("the filtered tree is %v, want the two groups' rows", state.hostTreeRows)
	}
	if err := view.ClickLabel(state.messages.SearchClear); err != nil {
		t.Fatal(err)
	}
	if state.search.String() != "" {
		t.Fatalf("the search still holds %q after its clear", state.search.String())
	}
	listed := 0
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeHost {
			listed++
		}
	}
	if listed != len(state.hosts) {
		t.Fatalf("the cleared tree lists %d of %d hosts", listed, len(state.hosts))
	}
}
