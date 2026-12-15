package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// verticalTabsWindow opens the workbench window on state, for a test that has
// to drive real key and pointer traversal rather than the handlers alone.
func verticalTabsWindow(t *testing.T, state *State, size gfx.Size) *headless.Session {
	t.Helper()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: int(size.Width), Height: int(size.Height), Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	return view
}

// steadyAllocs is the fewest allocations per call that several measurements of
// paint saw. AllocsPerRun counts every goroutine's allocations, so background
// work the session started (desktop resources, the completion catalog) and a
// loaded CI runner add their own now and then to a loop that allocates nothing.
// A paint that really allocates does so on every call, in every measurement,
// and still fails.
func steadyAllocs(paint func()) float64 {
	best := testing.AllocsPerRun(50, paint)
	for attempt := 0; attempt < 6 && best != 0; attempt++ {
		best = min(best, testing.AllocsPerRun(50, paint))
	}
	return best
}
