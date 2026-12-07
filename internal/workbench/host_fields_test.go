//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// fieldsMenuHit finds a fields menu row by label. The sidebar has a "Notes"
// page too, so the menu row is the rightmost match: the menu hangs off the
// hosts header, not the navigation rail.
func fieldsMenuHit(canvas *gfx.Canvas, label string) (gfx.Hit, bool) {
	var found gfx.Hit
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleMenuItem && hit.Label == label && hit.Bounds.X > found.Bounds.X {
			found = hit
		}
	}
	return found, !found.ID.IsZero()
}

func clickFieldsMenuRow(t *testing.T, state *State, size gfx.Size, label string) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	row, ok := fieldsMenuHit(&canvas, label)
	if !ok {
		t.Fatalf("no fields menu row %q is painted", label)
	}
	canvas = gfx.Canvas{}
	canvas.BeginEventPass(row.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

func TestHostFieldsMenuHidesColumnsAndPersists(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts[0].Notes = "Owner: Alice"
	state.hosts[0].Tags = "database"
	state.syncVisible()
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() []string {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		var texts []string
		for _, text := range canvas.Texts() {
			texts = append(texts, text.Value)
		}
		return texts
	}
	toggle := func(label string) {
		t.Helper()
		state.Paint(&gfx.Canvas{}, size)
		state.Click(hitHostFields)
		if !state.hostFieldsMenu {
			t.Fatalf("the fields menu did not open for %q", label)
		}
		clickFieldsMenuRow(t, state, size, label)
		state.hostFieldsMenu = false
	}
	checked := func(label string) bool {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		row, ok := fieldsMenuHit(&canvas, label)
		if !ok {
			t.Fatalf("no fields menu row %q is painted", label)
		}
		return row.Checked
	}

	state.Paint(&gfx.Canvas{}, size)
	state.Click(hitHostFields)
	for _, label := range []string{
		state.messages.Tools.HostFieldAddress,
		state.messages.Tools.HostFieldProtocol,
		state.messages.Tools.HostFieldTags,
		state.messages.Tools.HostFieldNotes,
		state.messages.Tools.HostFieldStatus,
	} {
		if !checked(label) {
			t.Fatalf("field %q starts hidden", label)
		}
	}
	state.hostFieldsMenu = false

	toggle(state.messages.Tools.HostFieldAddress)
	if texts := paint(); contains(texts, "prod.example.com") {
		t.Fatal("the address column is still painted after it was turned off")
	}
	toggle(state.messages.Tools.HostFieldProtocol)
	if texts := paint(); contains(texts, "SSH") {
		t.Fatal("the protocol column is still painted after it was turned off")
	}
	toggle(state.messages.Tools.HostFieldTags)
	if texts := paint(); contains(texts, "database") {
		t.Fatal("the tag column is still painted after it was turned off")
	}
	toggle(state.messages.Tools.HostFieldNotes)
	if texts := paint(); contains(texts, "Owner: Alice") {
		t.Fatal("the notes column is still painted after it was turned off")
	}
	toggle(state.messages.Tools.HostFieldStatus)
	if texts := paint(); contains(texts, state.messages.HostStateIdle) {
		t.Fatal("the status column is still painted after it was turned off")
	}

	reloaded := newTestState(t, options)
	if reloaded.hostFields != state.hostFields {
		t.Fatalf("saved fields = %+v, want %+v", reloaded.hostFields, state.hostFields)
	}
	var canvas gfx.Canvas
	reloaded.Paint(&canvas, size)
	for _, text := range canvas.Texts() {
		if text.Value == "prod.example.com" || text.Value == state.messages.HostStateIdle || text.Value == "Owner: Alice" {
			t.Fatalf("a hidden column came back after reload: %q", text.Value)
		}
	}
}

func TestHostFieldsMenuRestoresHiddenColumn(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hostFields.hideNotes = true
	state.hosts[0].Notes = "Owner: Alice"
	state.syncVisible()
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	state.Click(hitHostFields)
	clickFieldsMenuRow(t, state, gfx.Size{Width: 1400, Height: 900}, state.messages.Tools.HostFieldNotes)
	if state.hostFields.hideNotes {
		t.Fatal("the notes field did not come back")
	}
	if _, texts := paintAt(state, gfx.Size{Width: 1400, Height: 900}); !contains(texts, "Owner: Alice") {
		t.Fatalf("the notes column was not painted after it came back: %v", texts)
	}
}
