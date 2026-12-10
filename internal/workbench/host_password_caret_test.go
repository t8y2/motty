package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// The host editor's password field owns its caret: the empty field shows one
// immediately, hides it after the lit half, and shows it again when the user
// clicks the field that already has the keyboard.
func TestHostPasswordFieldCaretBlinksAndRestartsOnClick(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	driver := modalEventDriver(t, state)
	// Let the dialog's opening transition finish inside the caret's first lit phase.
	if err := driver.Advance(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitDialogPassword)

	field := hostPasswordField(t, driver)
	if !hostPasswordCaretShown(t, driver, field) {
		t.Fatal("the focused empty password field did not paint a caret")
	}
	if editor := driver.Snapshot().Editor; editor == nil {
		t.Fatal("the password field has no native editor")
	} else if !editor.HideNativeOverlays {
		t.Fatal("the password field still lets the platform paint its caret")
	}
	if err := driver.Advance(components.CaretBlinkHalf + time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if hostPasswordCaretShown(t, driver, field) {
		t.Fatal("the password caret did not blink off")
	}
	clickPaintedHit(t, driver, hitDialogPassword)
	if !hostPasswordCaretShown(t, driver, field) {
		t.Fatal("clicking the already-focused password field did not restart its caret")
	}
}

// hostPasswordField is the text control of the host form's password group.
func hostPasswordField(t *testing.T, driver *app.Driver) gfx.Rect {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == hitDialogPassword && hit.Role == gfx.RoleTextField && !hit.IsLabel {
			return hit.Bounds
		}
	}
	t.Fatal("the host password field was not painted")
	return gfx.Rect{}
}

// hostPasswordCaretShown reports whether a caret is painted at the start of the
// field, where an empty value puts it.
func hostPasswordCaretShown(t *testing.T, driver *app.Driver, bounds gfx.Rect) bool {
	t.Helper()
	if bounds.Width == 0 {
		t.Fatal("the host password field has no bounds")
	}
	for _, primitive := range driver.Snapshot().Primitives {
		r := primitive.Bounds
		if r.Width == 1 && r.Height >= 10 &&
			r.X > bounds.X && r.X < bounds.X+12 &&
			r.Y > bounds.Y && r.Y+r.Height < bounds.Y+bounds.Height {
			return true
		}
	}
	return false
}

// A password wider than its field keeps the caret inside the field, so typing and
// selecting at the end
// of a long password stay visible.
func TestHostPasswordFieldScrollsALongValueToItsCaret(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	driver := modalEventDriver(t, state)
	if err := driver.Advance(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	clickPaintedHit(t, driver, hitDialogPassword)
	state.EditorFor(hitDialogPassword).Insert(strings.Repeat("0123456789", 12))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	var field gfx.Rect
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == hitDialogPassword && hit.Role == gfx.RoleTextField && !hit.IsLabel {
			field = hit.Bounds
		}
	}
	if field.Width == 0 {
		t.Fatal("the host password field was not painted")
	}
	shown := false
	for _, primitive := range driver.Snapshot().Primitives {
		r := primitive.Bounds
		if r.Width == 1 && r.Height >= 10 && r.Y > field.Y && r.Y+r.Height < field.Y+field.Height && r.X > field.X {
			shown = true
			if r.X+r.Width > field.X+field.Width {
				t.Fatalf("the caret at %+v is outside the field %+v", r, field)
			}
		}
	}
	if !shown {
		t.Fatal("the caret at the end of a long password was not painted")
	}
}
