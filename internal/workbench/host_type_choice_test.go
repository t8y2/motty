package workbench

import (
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// chooseNewHostType picks a connection type in the host dialog's sidebar or
// narrow chooser, as a click on its item does.
func chooseNewHostType(state *State, kind hostConnectionType) {
	state.Click(hitHostTypeChoice.At(int(kind)))
}

// The New Host button opens directly on the live SSH form with the grouped
// connection-type sidebar beside it on desktop-width windows so SSH/RDP users
// need no extra modal step.
func TestNewHostDialogOpensSplitSidebarDirectlyOnSSH(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	if state.modal != modalNewHost || state.editor.choosingType {
		t.Fatalf("New Host opened modal=%v choosingType=%v", state.modal, state.editor.choosingType)
	}
	if state.editor.connectionType() != connectionSSH {
		t.Fatalf("default connection type = %v, want SSH", state.editor.connectionType())
	}
	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); !ok {
		t.Fatal("the SSH form was not painted immediately")
	}
	if _, ok := hitByID(canvas, hitHostTypeSearch); !ok {
		t.Fatal("the sidebar search field was not painted")
	}
	if !contains(texts, state.messages.HostTypes.GroupPopular) {
		t.Fatal("the sidebar Popular group heading was not painted")
	}
	for _, kind := range state.editor.connectionChoices() {
		label := state.hostConnectionChoiceLabel(kind)
		if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(kind))); !ok {
			t.Errorf("connection type %q has no sidebar choice", label)
		}
		if kind == connectionLocal && !contains(texts, state.messages.Tools.ProtocolLocal) {
			t.Errorf("the sidebar does not name the local shell")
		}
	}
	if runtime.GOOS != "windows" && state.editor.protocol != protocolWSL {
		if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionWSL))); ok {
			t.Fatal("WSL is offered on a platform that cannot run it")
		}
	}

	// Clicking a sidebar type switches the live form in place without leaving the form.
	state.Click(hitHostTypeChoice.At(int(connectionLocal)))
	if state.editor.choosingType || state.editor.protocol != protocolLocal {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); !ok {
		t.Fatal("the form disappeared after choosing a sidebar type")
	}
}

// Opening New Host focuses the Name field immediately; arrow keys navigate the
// sidebar list when focused there and Enter picks the type and returns focus to
// the Name field.
func TestHostTypeSidebarFocusAndKeyboardNavigation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	driver := modalEventDriver(t, state)
	state.Click(hitAddHost)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("initial focus opening New Host = %v, want label field %v", got, hitDialogLabel)
	}

	// Arrow navigation from SSH moves to RDP (next in the Popular group), and Up
	// at the first item does not wrap past the top.
	first := hitHostTypeChoice.At(int(connectionSSH))
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Modifiers: 0, Target: first})
	if !result.Handled || result.Focus != hitHostTypeChoice.At(int(connectionRDP)) {
		t.Fatalf("down arrow from SSH: handled=%v focus=%v, want RDP", result.Handled, result.Focus)
	}
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Modifiers: 0, Target: first})
	if !result.Handled || !result.Focus.IsZero() {
		t.Fatalf("up arrow at top item: handled=%v focus=%v", result.Handled, result.Focus)
	}

	// Pressing Enter on RDP selects it and moves focus to the form's label field.
	rdp := hitHostTypeChoice.At(int(connectionRDP))
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: 0, Target: rdp})
	if !result.Handled || result.Focus != hitDialogLabel {
		t.Fatalf("Enter on RDP: handled=%v focus=%v, want label field", result.Handled, result.Focus)
	}
	if state.editor.protocol != protocolRDP || state.editor.port.String() != "3389" {
		t.Fatalf("after Enter on RDP: protocol=%v port=%q", state.editor.protocol, state.editor.port.String())
	}
}

// Typing in the sidebar filter narrows the visible connection types across
// names, descriptions and aliases.
func TestHostTypeSidebarSearchFiltersChoices(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	state.editor.typeSearch.SetText("proxmox")
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSPICE))); !ok {
		t.Fatal("SPICE was not matched by alias 'proxmox'")
	}
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH))); ok {
		t.Fatal("SSH remained visible when filtering for 'proxmox'")
	}
}

// Switching connection types in the sidebar keeps shared fields like the host's
// label while updating protocol-specific defaults.
func TestHostTypeSidebarPreservesSharedFields(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.label.Insert("Dev box")

	state.Click(hitHostTypeChoice.At(int(connectionRDP)))
	if state.editor.choosingType || state.editor.protocol != protocolRDP {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	if got := state.editor.label.String(); got != "Dev box" {
		t.Fatalf("label after changing type = %q, want Dev box", got)
	}
	if state.editor.port.String() != "3389" {
		t.Fatalf("RDP port after changing type = %q, want 3389", state.editor.port.String())
	}
}

// On narrow windows where the split sidebar cannot fit, the form shows the
// compact connection-type entry button that opens the grouped chooser overlay.
func TestNarrowWindowFallsBackToGroupedTypeChooser(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	narrow := gfx.Size{Width: 700, Height: 700}
	canvas, _ := paintAt(state, narrow)
	if _, ok := hitByID(canvas, hitDialogConnectionType); !ok {
		t.Fatal("narrow form did not paint the compact connection-type entry")
	}
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH))); ok {
		t.Fatal("narrow form painted the split sidebar")
	}

	state.Click(hitDialogConnectionType)
	if !state.editor.choosingType {
		t.Fatal("clicking connection-type entry on a narrow window did not open the chooser")
	}
	canvas, _ = paintAt(state, narrow)
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionRDP))); !ok {
		t.Fatal("narrow chooser did not paint RDP card")
	}
	if _, ok := hitByID(canvas, hitDialogLabel); ok {
		t.Fatal("narrow chooser kept the form painted underneath")
	}

	state.Click(hitHostTypeChoice.At(int(connectionRDP)))
	if state.editor.choosingType || state.editor.protocol != protocolRDP {
		t.Fatalf("narrow chooser left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
}
