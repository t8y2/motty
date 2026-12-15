package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func modalEventDriver(t *testing.T, state *State) *app.Driver {
	t.Helper()
	return modalEventDriverSize(t, state, 1400, 700)
}

// modalEventDriverSize is modalEventDriver for a window of a chosen size.
func modalEventDriverSize(t *testing.T, state *State, width, height int) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "modal events", Width: width, Height: height, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll,
		TextInput: func(c app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(c.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

// clickPaintedHit presses the control named id through the driver's real
// pointer event pass, the way a window does.
func clickPaintedHit(t *testing.T, driver *app.Driver, id gfx.ID) {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id && !hit.IsLabel && hit.Bounds.Width > 0 {
			if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("the painted control %v was not found", id)
}

// dialogOutsidePoint is a point on the scrim beside the open dialog: left of its
// leftmost control, halfway down its body.
func dialogOutsidePoint(t *testing.T, driver *app.Driver) (float32, float32) {
	t.Helper()
	left, top, bottom := float32(1<<30), float32(1<<30), float32(0)
	for _, hit := range driver.Snapshot().Hits {
		if hit.Scope != dialogScope || hit.ID.IsZero() {
			continue
		}
		left = min(left, hit.Bounds.X)
		top = min(top, hit.Bounds.Y)
		bottom = max(bottom, hit.Bounds.Y+hit.Bounds.Height)
	}
	if left == 1<<30 {
		t.Fatal("the dialog painted no controls")
	}
	return max(left-16, 4), top + (bottom-top)/2
}
