package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func paintedHit(t *testing.T, driver *app.Driver, id gfx.ID) gfx.Hit {
	t.Helper()
	var best gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id && !hit.IsLabel && hit.Bounds.Width > 0 && hit.Bounds.Height > 0 && hit.Bounds.Width*hit.Bounds.Height > best.Bounds.Width*best.Bounds.Height {
			best = hit
		}
	}
	if best.ID.IsZero() {
		t.Fatalf("the painted control %v was not found", id)
	}
	return best
}

// Scroll the already laid-out form to a row and its neighbours. The caller
// repaints before interacting with the controls in the new viewport.
func scrollHostFormToControl(t *testing.T, state *State, id gfx.ID) {
	t.Helper()
	form := &state.editor.form
	for _, stop := range form.stops[:form.count] {
		if stop.id == id {
			form.scrollBy(stop.bounds.Y - form.viewport.Y + (stop.bounds.Height-form.viewport.Height)/2)
			return
		}
	}
	t.Fatalf("host form has no tab stop for %v", id)
}

// In a short dialog the row shared by Group and Tags may start below
// the viewport. Bring the full row into view before opening either picker.
func revealHostPickerRow(t *testing.T, state *State, driver *app.Driver) {
	t.Helper()
	form := &state.editor.form
	row, view := form.body.tags.Rect(), form.viewport
	if dy := row.Y + row.Height - (view.Y + view.Height); dy > 0 {
		if err := driver.Scroll(gfx.ScrollEvent{X: view.X + view.Width/2, Y: view.Y + view.Height/2, DeltaY: dy, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
}

// The host form's tags picker hangs off its field. A wheel over the form, clear
// of the open list, scrolls the form: while any of the field can be seen the
// list moves with it, and once the field is scrolled out of the form's view it
// closes as a press outside closes it. Before that the list stayed pinned over
// the form with its dismiss backdrop still covering the window.
func TestHostFormTagsPickerFollowsItsFieldAndClosesOutOfSight(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.advancedOpen = true // A long form lets the picker scroll out of sight.
	driver := modalEventDriverSize(t, state, 1000, 520)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	revealHostPickerRow(t, state, driver)
	tags := paintedHit(t, driver, hitDialogTags)
	if err := driver.Click(tags.Bounds.X+tags.Bounds.Width/2, tags.Bounds.Y+tags.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	picker := &state.editor.tagPicker
	if !picker.control.Open {
		t.Fatal("a press on the tags field did not open its list")
	}
	viewport := state.editor.form.viewport
	if viewport.Width <= 0 || viewport.Height <= 0 {
		t.Fatalf("the host form has no viewport: %v", viewport)
	}
	tagRows := func() (rows int, dismiss bool) {
		for _, hit := range driver.Snapshot().Hits {
			switch {
			case hit.ID == hitHostTagsDismiss && hit.Backdrop:
				dismiss = true
			case hit.Role == gfx.RoleOption && hit.ID.Scope() == hitHostTagOptions:
				rows++
			}
		}
		return rows, dismiss
	}
	if rows, dismiss := tagRows(); rows == 0 || !dismiss {
		t.Fatalf("the open list shows %d tag rows over dismiss backdrop %v", rows, dismiss)
	}
	// A wheel point in the form, clear of the open list and its field.
	wheel := func(dy float32) {
		t.Helper()
		x, y := viewport.X+20, viewport.Y+20
		if pointInRect(x, y, picker.popup) {
			t.Fatalf("wheel point %v,%v lies over the open list %v", x, y, picker.popup)
		}
		if err := driver.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: dy, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	// The form slot holds the picker's label too; the picker's own field lies at
	// the same offset inside the slot as it did before the form scrolled.
	slot := state.editor.form.body.tags.Rect()
	trigger := paintedHit(t, driver, hitHostTagsTrigger).Bounds
	offsetX, offsetY, fieldHeight := trigger.X-slot.X, trigger.Y-slot.Y, trigger.Height
	fieldAt := func() gfx.Rect {
		slot := state.editor.form.body.tags.Rect()
		return gfx.Rect{X: slot.X + offsetX, Y: slot.Y + offsetY, Width: trigger.Width, Height: fieldHeight}
	}
	before := state.editor.form.offset
	// Scroll until part of the field is left inside the form's view.
	field := fieldAt()
	wheel(field.Y + field.Height - viewport.Y - field.Height/2)
	if state.editor.form.offset <= before {
		t.Fatalf("the wheel over the form did not scroll it: offset %v", state.editor.form.offset)
	}
	field = fieldAt()
	if field.Y >= viewport.Y || field.Y+field.Height <= viewport.Y {
		t.Fatalf("the field at %v is not half visible under the form's top edge %v", field, viewport.Y)
	}
	if !picker.control.Open {
		t.Fatal("half hidden, the list closed instead of following its field")
	}
	if rows, dismiss := tagRows(); rows == 0 || !dismiss {
		t.Fatalf("half hidden, the list shows %d tag rows over dismiss backdrop %v", rows, dismiss)
	}
	popup := picker.popup
	if popup.Y != field.Y+field.Height+6 && popup.Y+popup.Height != field.Y-6 {
		t.Fatalf("half hidden, the list at %v does not hang off its field %v", popup, field)
	}

	// Scroll it whole out of sight: the list closes and leaves nothing behind.
	wheel(field.Y + field.Height - viewport.Y + 1)
	field = fieldAt()
	if field.Y+field.Height > viewport.Y {
		t.Fatalf("the field at %v is still inside the form's view %v", field, viewport)
	}
	if picker.control.Open {
		t.Fatalf("the field at %v is out of sight and its list is still open", field)
	}
	if rows, dismiss := tagRows(); rows != 0 || dismiss {
		t.Fatalf("the field at %v is out of sight and the list still shows %d rows over backdrop %v", field, rows, dismiss)
	}
	if picker.popup != (gfx.Rect{}) {
		t.Fatalf("the closed list still reports popup %v", picker.popup)
	}
	if values := picker.control.Values(); len(values) != 0 {
		t.Fatalf("the list chose %v on its way out", values)
	}

	// Returning the field to its starting position must not reopen the list.
	wheel(before - state.editor.form.offset)
	if picker.control.Open || picker.control.OpenPainted() {
		t.Fatalf("the list came back with its field: open=%v", picker.control.Open)
	}
	tags = paintedHit(t, driver, hitDialogTags)
	if err := driver.Click(tags.Bounds.X+tags.Bounds.Width/2, tags.Bounds.Y+tags.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if !picker.control.Open {
		t.Fatal("a press on the tags field did not open its list again")
	}
	if rows, _ := tagRows(); rows == 0 {
		t.Fatal("the reopened list shows no tag rows")
	}
}

// A wheel over an open list of the host form's own picker belongs to the list;
// one off the list belongs to the form, and one outside the form goes nowhere:
// the open list still owns the wheel so it cannot fall through to the page
// under the dialog, as before, while the wheel over the form scrolls the form
// rather than being swallowed.
func TestHostFormPickerWheelStaysWithItsListOrForm(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.advancedOpen = true // A long form lets the picker scroll out of sight.
	driver := modalEventDriverSize(t, state, 1000, 520)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	revealHostPickerRow(t, state, driver)
	tags := paintedHit(t, driver, hitDialogTags)
	if err := driver.Click(tags.Bounds.X+tags.Bounds.Width/2, tags.Bounds.Y+tags.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	picker := &state.editor.tagPicker
	if !picker.control.Open || picker.popup.Width <= 0 || picker.popup.Height <= 0 {
		t.Fatalf("the tags list is not open over a popup: open=%v popup=%v", picker.control.Open, picker.popup)
	}
	viewport := state.editor.form.viewport
	scrollAt := func(x, y, dy float32) {
		t.Helper()
		if err := driver.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: dy, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	before := state.editor.form.offset
	popup := picker.popup
	// The wheel over the list scrolls the list, not the form under it.
	scrollAt(popup.X+popup.Width/2, popup.Y+popup.Height/2, 120)
	if state.editor.form.offset != before {
		t.Fatalf("a wheel over the open list scrolled the form: offset %v -> %v", before, state.editor.form.offset)
	}
	if !picker.control.Open || picker.popup != popup {
		t.Fatalf("a wheel over the open list moved or closed it: open=%v popup %v -> %v", picker.control.Open, popup, picker.popup)
	}
	// Off the form, the wheel concerns neither the form nor anything behind it.
	outsideX, outsideY := viewport.X+20, viewport.Y+viewport.Height+10
	if pointInRect(outsideX, outsideY, viewport) || pointInRect(outsideX, outsideY, popup) {
		t.Fatalf("wheel point %v,%v is not off the form %v and its list %v", outsideX, outsideY, viewport, popup)
	}
	scrollAt(outsideX, outsideY, 120)
	if state.editor.form.offset != before {
		t.Fatalf("a wheel off the form scrolled it: offset %v -> %v", before, state.editor.form.offset)
	}
	if !picker.control.Open || picker.popup != popup {
		t.Fatalf("a wheel off the form moved or closed the list: open=%v popup %v -> %v", picker.control.Open, popup, picker.popup)
	}
	// Over the form clear of the list, the form takes the wheel and the list
	// follows its field rather than closing at once.
	scrollAt(viewport.X+20, viewport.Y+20, 60)
	if state.editor.form.offset == before {
		t.Fatalf("a wheel over the form did not scroll it with the list open: offset %v", state.editor.form.offset)
	}
	if !picker.control.Open {
		t.Fatal("the list closed before its field left the form's view")
	}
}

// The host form's group picker is a single select: its list follows the field
// and closes when the field is scrolled out of sight. The text typed in the
// field is the form's, so closing the list keeps it for the save that commits
// it, as a press outside the list does.
func TestHostFormGroupPickerClosesOutOfSightAndKeepsItsText(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.advancedOpen = true // A long form lets the picker scroll out of sight.
	driver := modalEventDriverSize(t, state, 1000, 520)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	revealHostPickerRow(t, state, driver)
	group := paintedHit(t, driver, hitDialogGroup)
	if err := driver.Click(group.Bounds.X+group.Bounds.Width/2, group.Bounds.Y+group.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	picker := &state.editor.groupPicker
	if !picker.control.Open {
		t.Fatal("a press on the group field did not open its list")
	}
	if err := driver.Type("team"); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if got := picker.control.Query.String(); got != "team" {
		t.Fatalf("the typed group is %q, want team", got)
	}
	viewport := state.editor.form.viewport
	field := paintedHit(t, driver, hitHostGroupTrigger).Bounds
	delta := field.Y + field.Height - viewport.Y + 1
	if err := driver.Scroll(gfx.ScrollEvent{X: viewport.X + 20, Y: viewport.Y + 20, DeltaY: delta, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if field.Y+field.Height-delta > viewport.Y {
		t.Fatalf("the field at %v is still inside the form's view %v", field, viewport)
	}
	if picker.control.Open {
		t.Fatal("the group field scrolled out of sight and its list is still open")
	}
	if got := picker.control.Query.String(); got != "team" {
		t.Fatalf("closing the list out of sight dropped the typed group: %q", got)
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Backdrop && hit.ID == hitHostGroupPickerDismiss {
			t.Fatalf("the closed list still paints its backdrop %v", hit)
		}
	}
}

// A focused field is brought into view when it gets the focus, not on every
// frame. A maximized window at 150% lays the form's scroll area out a fraction
// away from where the dialog's computation puts it; that difference reset the
// reveal each frame, so with the name field focused the wheel, Page Down and
// the scroll bar were pulled back to it and the form shook (#3625).
func TestHostFormScrollStaysWhereTheUserMovedItWithAFieldFocused(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.advancedOpen = true // A long form lets the picker scroll out of sight.
	driver := modalEventDriverSize(t, state, 1000, 520)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	label := paintedHit(t, driver, hitDialogLabel)
	if err := driver.Click(label.Bounds.X+label.Bounds.Width/2, label.Bounds.Y+label.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	form := &state.editor.form
	viewport := form.viewport
	for i := 0; i < 3; i++ {
		// As laid out in the real window: a fraction off the computed body.
		form.viewport.Y += 0.33
		if err := driver.Scroll(gfx.ScrollEvent{X: viewport.X + 20, Y: viewport.Y + 20, DeltaY: 120, Precise: true}); err != nil {
			t.Fatal(err)
		}
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
	}
	if want := min(float32(360), form.maxOffset); form.offset < want-1 {
		t.Fatalf("the form came back to its focused field: offset %v, want %v", form.offset, want)
	}
}

func TestHostFormScrollRevealsTheWholeLastKeepAliveControl(t *testing.T) {
	for _, transport := range []struct {
		name string
		kind hostTerminal
	}{{"SSH", terminalSSH}, {"Mosh", terminalMosh}, {"ET", terminalET}} {
		t.Run(transport.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.hosts = append(state.hosts, Host{ID: 1234, CatalogID: "keepalive", Label: "Host", Protocol: protocolSSH, Terminal: transport.kind, Address: "host.example", Port: 22})
			state.openEditHostID(1234)
			state.editor.advancedOpen = true
			driver := modalEventDriverSize(t, state, 1000, 520)
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			form := &state.editor.form
			view := form.viewport
			if err := driver.Scroll(gfx.ScrollEvent{X: view.X + 20, Y: view.Y + 20, DeltaY: form.maxOffset + view.Height, Precise: true}); err != nil {
				t.Fatal(err)
			}
			if err := driver.Pump(); err != nil {
				t.Fatal(err)
			}
			control := form.idleIntervalBox.Rect()
			view = form.viewport
			if control.Height <= 0 || control.Y < view.Y || control.Y+control.Height > view.Y+view.Height {
				t.Fatalf("keepalive at %v is clipped by the viewport %v at the end of scrolling", control, view)
			}
		})
	}
}
