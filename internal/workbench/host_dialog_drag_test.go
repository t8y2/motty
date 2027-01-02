package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestHostDialogDragMovesClampsAndResets(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 900)
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}

	dragStart := paintedHit(t, driver, hitHostDialogDrag).Bounds
	submitStart := paintedHit(t, driver, hitDialogSubmit).Bounds
	closeStart := paintedHit(t, driver, hitDialogClose).Bounds

	px := dragStart.X + dragStart.Width/2
	py := dragStart.Y + dragStart.Height/2
	if err := driver.Press(px, py, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	const dx, dy = float32(60), float32(40)
	if err := driver.Move(px+dx, py+dy); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(px+dx, py+dy, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}

	submitMoved := paintedHit(t, driver, hitDialogSubmit).Bounds
	closeMoved := paintedHit(t, driver, hitDialogClose).Bounds
	if submitMoved.X != submitStart.X+dx || submitMoved.Y != submitStart.Y+dy {
		t.Fatalf("submit moved to (%v,%v), want (%v,%v)", submitMoved.X, submitMoved.Y, submitStart.X+dx, submitStart.Y+dy)
	}
	if closeMoved.X != closeStart.X+dx || closeMoved.Y != closeStart.Y+dy {
		t.Fatalf("close moved to (%v,%v), want (%v,%v)", closeMoved.X, closeMoved.Y, closeStart.X+dx, closeStart.Y+dy)
	}

	// Moving after release must not drag the dialog further.
	if err := driver.Move(px+dx+80, py+dy+40); err != nil {
		t.Fatal(err)
	}
	if got := paintedHit(t, driver, hitDialogSubmit).Bounds; got != submitMoved {
		t.Fatalf("dialog moved after release: got %v, want %v", got, submitMoved)
	}

	// Drag far beyond the top-left corner; the dialog must stay clamped inside the margin.
	dragNow := paintedHit(t, driver, hitHostDialogDrag).Bounds
	px, py = dragNow.X+dragNow.Width/2, dragNow.Y+dragNow.Height/2
	if err := driver.Press(px, py, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(px-2000, py-2000); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(px-2000, py-2000, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	dragClamped := paintedHit(t, driver, hitHostDialogDrag).Bounds
	if dragClamped.X != hostDialogEdgeMargin || dragClamped.Y != hostDialogEdgeMargin {
		t.Fatalf("dialog not clamped to margin: got (%v,%v), want (%v,%v)",
			dragClamped.X, dragClamped.Y, hostDialogEdgeMargin, hostDialogEdgeMargin)
	}

	// Closing via the moved close button works, and reopening resets to centered.
	clickPaintedHit(t, driver, hitDialogClose)
	if state.modal != modalNone {
		t.Fatalf("modal = %v, want modalNone after clicking close", state.modal)
	}
	state.openHostDialog()
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if got := paintedHit(t, driver, hitDialogSubmit).Bounds; got != submitStart {
		t.Fatalf("reopened dialog not centered: got %v, want %v", got, submitStart)
	}
}

func TestHostDialogDragIgnoresNonTitlePressAndShrinksWithinViewport(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	driver := modalEventDriverSize(t, state, 1100, 900)
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}

	submitStart := paintedHit(t, driver, hitDialogSubmit).Bounds
	view := state.editor.form.viewport
	if err := driver.Press(view.X+20, view.Y+20, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(view.X+120, view.Y+80); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(view.X+120, view.Y+80, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if got := paintedHit(t, driver, hitDialogSubmit).Bounds; got != submitStart {
		t.Fatalf("body drag moved dialog: got %v, want %v", got, submitStart)
	}

	// Drag to bottom-right, then shrink the viewport and confirm the dialog stays inside bounds.
	drag := paintedHit(t, driver, hitHostDialogDrag).Bounds
	px, py := drag.X+drag.Width/2, drag.Y+drag.Height/2
	if err := driver.Press(px, py, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(px+600, py+400); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(px+600, py+400, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Resize(820, 620); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	submit := paintedHit(t, driver, hitDialogSubmit).Bounds
	if submit.X+submit.Width > 820 || submit.Y+submit.Height > 620 {
		t.Fatalf("dialog overflowed shrunk viewport: submit=%v", submit)
	}
}
