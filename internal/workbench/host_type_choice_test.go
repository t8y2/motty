package workbench

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
)

// chooseNewHostType picks a connection type on the New Host dialog's chooser
// page, as a press on its button does.
func chooseNewHostType(state *State, kind hostConnectionType) {
	state.Click(hitHostTypeChoice.At(int(kind)))
}

// The New Host button opens a compact connection-type choice first; picking a
// type shows the form for it.
func TestNewHostDialogChoosesTheConnectionTypeFirst(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	if state.modal != modalNewHost || !state.editor.choosingType {
		t.Fatalf("New Host opened modal=%v choosingType=%v", state.modal, state.editor.choosingType)
	}
	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); ok {
		t.Fatal("the form was painted before a connection type was chosen")
	}
	if !contains(texts, state.messages.FieldConnectionType) {
		t.Fatal("the connection-type chooser has no heading")
	}
	for _, kind := range state.editor.connectionChoices() {
		label := state.hostConnectionChoiceLabel(kind)
		if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(kind))); !ok {
			t.Errorf("connection type %q has no choice", label)
		}
		if kind == connectionLocal && !contains(texts, state.messages.Tools.ProtocolLocal) {
			t.Errorf("the chooser does not name the local shell")
		}
	}
	if runtime.GOOS != "windows" && state.editor.protocol != protocolWSL {
		if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionWSL))); ok {
			t.Fatal("WSL is offered on a platform that cannot run it")
		}
	}

	state.Click(hitHostTypeChoice.At(int(connectionLocal)))
	if state.editor.choosingType || state.editor.protocol != protocolLocal {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); !ok {
		t.Fatal("the form was not shown after choosing a connection type")
	}
}

// Opening the chooser focuses the current type; choosing one moves focus into
// the form, and the form's type entry brings it back to the chooser on the
// current type.
func TestHostTypeChoicePageFocus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	driver := modalEventDriver(t, state)
	state.Click(hitAddHost)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitHostTypeChoice.At(int(connectionSSH)) {
		label := ""
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == got {
				label = hit.Label + "/" + hit.Role.String()
			}
		}
		t.Fatalf("focus opening the chooser = %v (%s), want SSH %v", got, label, hitHostTypeChoice.At(int(connectionSSH)))
	}
	clickPaintedHit(t, driver, hitHostTypeChoice.At(int(connectionLocal)))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("focus after choosing a type = %v, want the label field", got)
	}
	clickPaintedHit(t, driver, hitDialogConnectionType)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if got := driver.Snapshot().Focused; got != hitHostTypeChoice.At(int(connectionLocal)) {
		t.Fatalf("focus reopening the chooser = %v, want the local shell", got)
	}
	// Up moves a row to ET; Enter chooses it and returns to its form.
	if err := driver.Key(gfx.KeyUp, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	et := hitHostTypeChoice.At(int(connectionET))
	if got := driver.Snapshot().Focused; got != et {
		t.Fatalf("focus after up = %v, want ET (%v)", got, et)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.editor.choosingType || state.editor.protocol != protocolSSH || state.editor.terminal != terminalET {
		t.Fatalf("Enter on a type left choosingType=%v protocol=%v terminal=%v", state.editor.choosingType, state.editor.protocol, state.editor.terminal)
	}
	if got := driver.Snapshot().Focused; got != hitDialogLabel {
		t.Fatalf("focus on the ET form = %v, want the label field", got)
	}
}

// The form's connection-type entry opens the chooser again, and choosing
// another type keeps the fields that are not protocol-specific.
func TestHostFormTypeEntryReturnsToTheChooser(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.label.Insert("Dev box")
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogConnectionType); !ok {
		t.Fatal("the host form has no connection-type entry")
	}
	if _, ok := hitByID(canvas, hitHostTypeChoice.At(int(connectionSSH))); ok {
		t.Fatal("the form painted the type chooser")
	}

	state.Click(hitDialogConnectionType)
	if !state.editor.choosingType {
		t.Fatal("the connection-type entry did not open the chooser")
	}
	canvas, _ = paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLabel); ok {
		t.Fatal("the form stayed painted over the chooser")
	}

	state.Click(hitHostTypeChoice.At(int(connectionRDP)))
	if state.editor.choosingType || state.editor.protocol != protocolRDP {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	if got := state.editor.label.String(); got != "Dev box" {
		t.Fatalf("label after changing type = %q", got)
	}
	if state.editor.port.String() != "3389" {
		t.Fatalf("RDP port after changing type = %q, want 3389", state.editor.port.String())
	}
}

// The chooser's arrow keys move the focus through its grid.
func TestHostTypeChooserArrowKeysMoveFocus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openNewHostDialog()
	first := hitHostTypeChoice.At(int(connectionSSH))
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Modifiers: 0, Target: first})
	if !result.Handled || result.Focus != hitHostTypeChoice.At(int(connectionTelnet)) {
		t.Fatalf("right arrow from SSH: handled=%v focus=%v, want Telnet", result.Handled, result.Focus)
	}
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Modifiers: 0, Target: hitHostTypeChoice.At(int(connectionTelnet))})
	if !result.Handled || result.Focus != hitHostTypeChoice.At(int(connectionRDP)) {
		t.Fatalf("down arrow from Telnet: handled=%v focus=%v, want RDP", result.Handled, result.Focus)
	}
	// The grid does not run past its edges.
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Modifiers: 0, Target: first})
	if !result.Handled || !result.Focus.IsZero() {
		t.Fatalf("up arrow at the top row: handled=%v focus=%v", result.Handled, result.Focus)
	}
}

func TestChooseWSLHostDoesNotPanic(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL choice is only offered on Windows")
	}
	state := newTestState(t, testOptions(t))
	listed := make(chan struct{}, 1)
	state.localShellMenu.discoverWSL = func(context.Context) []localshell.Choice {
		listed <- struct{}{}
		return nil
	}
	state.Click(hitAddHost)
	state.Click(hitHostTypeChoice.At(int(connectionWSL)))
	if state.editor.choosingType || state.editor.protocol != protocolWSL {
		t.Fatalf("choice left choosingType=%v protocol=%v", state.editor.choosingType, state.editor.protocol)
	}
	select {
	case <-listed:
	case <-time.After(time.Second):
		t.Fatal("choosing WSL did not start listing distributions")
	}
}
