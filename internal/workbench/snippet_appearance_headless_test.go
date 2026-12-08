//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

// The group dialog and the inline editor are the only places a color and an
// icon are chosen. This walks both as a user would: the manager's pencil opens
// the group, a palette swatch colors it, and the editor's icon list marks the
// snippet.
func TestSnippetGroupColorAndIconThroughPage(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.Chinese)
	state.activeSection = sectionSnippets
	addTestSnippets(state,
		snippet{Name: "deploy", Command: "kubectl apply -f staging/", Group: "Ops", Run: true},
	)

	view, err := headless.Open(app.Config{
		Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(c.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	click := func(id gfx.ID) {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == id {
				if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("missing hit %s; frame has %v", tree.Text(id), view.Texts())
	}
	clean := func(where string) {
		t.Helper()
		if problems := headless.CheckLayout(view.Snapshot()); len(problems) > 0 {
			t.Fatalf("%s: %v", where, problems)
		}
	}

	click(hitSnippetGroups)
	if state.modal != modalSnippetGroups {
		t.Fatalf("Manage groups opened modal %d", state.modal)
	}
	click(hitSnippetGroupRenameList.At(snippetGroupAt(t, state, "Ops")))
	if state.modal != modalSnippetGroupRename {
		t.Fatalf("the pencil opened modal %d", state.modal)
	}
	clean("group editor")
	if err := view.ClickLabel(state.messages.ColorBlue); err != nil {
		t.Fatal(err)
	}
	if state.snippetGroups.color != "#3b82f6" {
		t.Fatalf("swatch did not stage the color: %q", state.snippetGroups.color)
	}
	if err := view.ClickLabel(state.messages.HostGroupActions.Save); err != nil {
		t.Fatal(err)
	}
	if got := state.snippets.groupColor("Ops"); got != "#3b82f6" {
		t.Fatalf("saving the group stored color %q, want #3b82f6", got)
	}
	if state.modal != modalSnippetGroups {
		t.Fatalf("saving returned to modal %d, want the manager", state.modal)
	}
	click(hitSnippetGroupsDone)

	if err := view.ClickLabel(state.messages.FieldIcon); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(state.messages.IconPlay); err != nil {
		t.Fatal(err)
	}
	if got := state.snippets.list[0].Icon; got != snippetIconRun {
		t.Fatalf("chosen icon = %v, want run", got)
	}
	clean("snippet editor")
}
