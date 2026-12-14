//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
)

// Exercise the product's actual document renderer and scroll area in a retained
// scope. This is a document UI fixture, not a simulated remote connection.
func TestRetainedDetailDocumentScrollsThroughWindowRouting(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var document remoteDetailText
	var lines []string
	for i := range 120 {
		lines = append(lines, fmt.Sprintf("entry-%03d", i))
	}
	scope := Tree().Feature("retained-detail-document")
	spec := remoteDetailSpec{
		textID: scope.At(1), textIDLabel: "Document",
		scrollbarID: scope.At(2), scrollbarLabel: "Document scrollbar",
		source: remoteDetailSource(strings.Join(lines, "\n")), width: 300,
	}
	show, runs := true, 0
	view := func() {
		if show {
			ui.MemoOn(spec.source, func() {
				runs++
				state.declareRemoteDetail(&document, spec)
			}).Fill()
		}
	}
	page := ui.NewPage(ui.PageConfig{Tree: Tree(), Theme: &state.theme, View: view})
	var invalidator app.Invalidator
	driver, err := app.NewDriver(desktop.Configure(page, app.Config{
		Title: "Detail", Width: 300, Height: 200, Tree: Tree(), Invalidator: &invalidator,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	t.Cleanup(page.Close)
	repaint := func() {
		t.Helper()
		invalidator.Invalidate()
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		repaint()
	}
	before := runs
	repaint()
	repaint()
	if runs != before {
		t.Fatalf("the unchanged detail document reran its declaration: %d -> %d", before, runs)
	}
	if document.scrollState == nil || document.scrollState.Max() <= 0 {
		t.Fatal("the document did not publish a scrollable viewport")
	}
	visible := func(value string) bool {
		for _, text := range driver.Snapshot().Texts {
			if strings.Contains(text.Value, value) {
				return true
			}
		}
		return false
	}
	if !visible("entry-000") {
		t.Fatal("the first document entry is not published")
	}
	at := gfx.ScrollEvent{X: document.scrollBounds.X + 30, Y: document.scrollBounds.Y + 30, DeltaY: 320, Precise: true}
	if err := driver.Scroll(at); err != nil {
		t.Fatal(err)
	}
	repaint()
	if document.scrollState.Offset <= 0 || visible("entry-000") {
		t.Fatal("wheel input did not move the retained document's visible content")
	}
	show = false
	repaint()
	if result := page.RouteWheel(at); result.Handled {
		t.Fatal("the unmounted document still handled its old scroll geometry")
	}
}
