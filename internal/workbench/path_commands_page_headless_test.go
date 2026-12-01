//go:build darwin || windows || linux

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

// The Paths & Commands page paints its Snippets table and opens the editor dialog
// without layout problems, and an edit made there reaches the snippet list,
// including the new per-snippet scope.
func TestPathCommandsPagePaintsAndEditsWithoutProblems(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	addTestSnippets(state,
		snippet{Name: "alpha", Group: "Ops", Command: "echo alpha"},
		snippet{Name: "beta", Group: "Ops", Command: "echo beta", Scope: []string{"host-1"}},
	)

	view, err := headless.Open(app.Config{
		Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint,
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
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if problems := headless.CheckLayout(view.Snapshot()); len(problems) > 0 {
		t.Fatalf("paths & commands page layout problems: %v", problems)
	}
	texts := strings.Join(view.Texts(), "\n")
	for _, want := range []string{"alpha", "beta", "Snippets", "Scope", "Command"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("missing %q in painted paths & commands page: %v", want, view.Texts())
		}
	}

	// Editing the first row renames the snippet and closes the dialog.
	state.openPathCommandEdit(0)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalPathCommandEdit {
		t.Fatalf("edit dialog did not open: modal = %v", state.modal)
	}
	// Scope add/remove acts on the edit copy; keep one server so the dialog's
	// scrollable add-list has a row to paint (its render is a plain widget, not
	// an overlay, so it needs no popup).
	state.hosts = append(state.hosts, Host{Label: "server-1", CatalogID: "c1"})
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	state.pathCommands.edit.nameEd = text.Editor{}
	state.pathCommands.edit.nameEd.Insert("alpha renamed")
	state.savePathCommandEdit()
	if state.modal != modalNone {
		t.Fatalf("save did not close the dialog: modal = %v", state.modal)
	}
	if got := state.snippets.list[0].Name; got != "alpha renamed" {
		t.Fatalf("first snippet name = %q, want %q", got, "alpha renamed")
	}

	// A new snippet keeps the scope it was given.
	state.openPathCommandEdit(-1)
	state.pathCommands.edit.nameEd = text.Editor{}
	state.pathCommands.edit.cmdEd = text.Editor{}
	state.pathCommands.edit.nameEd.Insert("gamma")
	state.pathCommands.edit.cmdEd.Insert("echo gamma")
	state.pathCommands.edit.scope = []string{"host-1", "host-2"}
	state.savePathCommandEdit()
	if len(state.snippets.list) != 3 {
		t.Fatalf("snippet count = %d, want 3", len(state.snippets.list))
	}
	if scope := state.snippets.list[2].Scope; len(scope) != 2 || scope[0] != "host-1" || scope[1] != "host-2" {
		t.Fatalf("new snippet scope = %v, want [host-1 host-2]", scope)
	}
}

// Dragging the divider between the first two columns resizes them, and toggling
// a value in the group filter keeps only that group's rows.
func TestPathCommandsColumnResizeAndGroupFilter(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.English)
	state.activeSection = sectionPathCommands
	addTestSnippets(state,
		snippet{Name: "a", Group: "g1", Command: "echo a"},
		snippet{Name: "b", Group: "g2", Command: "echo b"},
		snippet{Name: "c", Group: "g1", Command: "echo c"},
	)
	view, err := headless.Open(app.Config{
		Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	page := &state.pathCommands
	if maxX := page.table.Scroll.MaxX(); maxX > 1 {
		t.Fatalf("unexpected sideways overflow at the default width: %v (content=%v viewport=%v widths=%v)",
			maxX, page.table.Scroll.ContentWidth, page.table.Scroll.ViewportWidth, page.drawWidths)
	}
	before0, before1 := page.colWidths[0], page.colWidths[1]

	drag := func(dividerIndex int, dx float32) {
		t.Helper()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		var divider gfx.Hit
		found := false
		for _, hit := range view.Snapshot().Hits {
			if hit.ID == hitPathCommandColDivider.At(dividerIndex) && !hit.Block {
				divider, found = hit, true
				break
			}
		}
		if !found {
			t.Fatalf("divider %d not painted (dividers=%v widths=%v)", dividerIndex, page.colResize.dividers, page.drawWidths)
		}
		x, y := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
		if err := view.Driver().Press(x, y, gfx.PointerButtonPrimary); err != nil {
			t.Fatal(err)
		}
		if err := view.Driver().Move(x+dx, y+40); err != nil {
			t.Fatal(err)
		}
		if err := view.Driver().Release(x+dx, y+40, gfx.PointerButtonPrimary); err != nil {
			t.Fatal(err)
		}
	}

	drag(0, 24)
	if page.colWidths[0] < before0+10 || page.colWidths[1] > before1-10 {
		t.Fatalf("drag did not resize name/group: before [%v %v] after [%v %v]", before0, before1, page.colWidths[0], page.colWidths[1])
	}
	// Every divider resizes, not only the first three columns.
	scopeBefore, shortcutBefore := page.colWidths[2], page.colWidths[3]
	drag(2, 20)
	if page.colWidths[2] < scopeBefore+10 || page.colWidths[3] > shortcutBefore-10 {
		t.Fatalf("scope/shortcut did not resize: scope %v->%v shortcut %v->%v", scopeBefore, page.colWidths[2], shortcutBefore, page.colWidths[3])
	}
	shortcutBefore = page.colWidths[3]
	drag(3, -20)
	if page.colWidths[3] >= shortcutBefore {
		t.Fatalf("shortcut/command divider did not resize the shortcut column: %v -> %v", shortcutBefore, page.colWidths[3])
	}
	// Widening the window grows the command column to fill it.
	commandBefore := page.commandW
	if err := view.Resize(1500, 800); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if page.commandW <= commandBefore {
		t.Fatalf("command column did not grow with the window: %v -> %v", commandBefore, page.commandW)
	}
	if maxX := page.table.Scroll.MaxX(); maxX > 1 {
		t.Fatalf("sideways overflow after widening the window: %v", maxX)
	}
	// A narrow window compresses the chosen widths to fit instead of spilling.
	page.colWidths = [4]float32{600, 400, 400, 300}
	if err := view.Resize(900, 700); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if page.drawWidths[0] >= page.colWidths[0] {
		t.Fatalf("narrow window did not compress columns: draw=%v chosen=%v", page.drawWidths, page.colWidths)
	}
	if maxX := page.table.Scroll.MaxX(); maxX > 1 {
		t.Fatalf("compressed columns still spilled past the window: %v (content=%v viewport=%v draw=%v)",
			maxX, page.table.Scroll.ContentWidth, page.table.Scroll.ViewportWidth, page.drawWidths)
	}

	// Group filter: keep only g1.
	state.openPathCommandFilter(1)
	g1 := -1
	for index, value := range page.filterVals {
		if value == "g1" {
			g1 = index
			break
		}
	}
	if g1 < 0 {
		t.Fatalf("group g1 missing from filter values %v", page.filterVals)
	}
	state.choosePathCommandFilter(hitPathCommandFilterList.At(g1))
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if len(page.rows.order) != 2 {
		t.Fatalf("filtered rows = %d, want 2 (g1 only)", len(page.rows.order))
	}
	for _, snippetIndex := range page.rows.order {
		if group := state.snippets.list[snippetIndex].Group; group != "g1" {
			t.Fatalf("filter kept a %q row", group)
		}
	}
}
