//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestHeadlessTerminalPredictionAppearsAfterVerifiedRemoteEcho(t *testing.T) {
	state, _, _, shell := liveSession(t)
	advance := slowLink(state)
	var input app.TextInput
	resolveInput := func(context app.TextInputContext) *app.TextInput {
		if context.Terminal {
			return state.TerminalInput(context)
		}
		input.Editor = state.EditorFor(context.ID)
		if input.Editor == nil {
			return nil
		}
		return &input
	}
	var invalidator app.Invalidator
	session, err := headless.Open(app.Config{
		Title: "predictive echo", Width: 1400, Height: 900,
		Paint: state.Paint, TextInput: resolveInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
		Invalidator: &invalidator, OnWake: state.Wake,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	terminalLabel := fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)
	if err := session.ClickLabel(terminalLabel); err != nil {
		t.Fatal(err)
	}
	if err := session.Type("abc"); err != nil {
		t.Fatal(err)
	}
	if containsExact(session.Texts(), "abc") {
		t.Fatal("headless surface displayed input before the remote verified echo")
	}

	advance(80 * time.Millisecond)
	shell.say("abc")
	invalidator.Invalidate()
	if err := session.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := session.Type("deploy"); err != nil {
		t.Fatal(err)
	}
	if !containsExact(session.Texts(), "abcdeploy") {
		t.Fatalf("headless texts do not contain the prediction: %q", session.Texts())
	}

	advance(80 * time.Millisecond)
	shell.say("de")
	invalidator.Invalidate()
	if err := session.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if guess, _, predicting := state.sessions[0].term.prediction.overlay(state.now()); !predicting || guess != "ploy" {
		t.Fatalf("headless surface did not reconcile partial echo: %q (predicting=%v)", guess, predicting)
	}
	if !containsExact(session.Texts(), "abcdeploy") {
		t.Fatalf("headless surface broke the painted row: %q", session.Texts())
	}

	shell.say("\r\nPassword: ")
	invalidator.Invalidate()
	if err := session.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if err := session.Type("secret"); err != nil {
		t.Fatal(err)
	}
	if containsSubstring(session.Texts(), "secret") {
		t.Fatal("headless surface exposed unverified password input")
	}
}

func TestHeadlessTerminalPredictionKeepsCommandAcrossEnter(t *testing.T) {
	state, _, _, shell := liveSession(t)
	advance := slowLink(state)
	var input app.TextInput
	resolveInput := func(context app.TextInputContext) *app.TextInput {
		if context.Terminal {
			return state.TerminalInput(context)
		}
		input.Editor = state.EditorFor(context.ID)
		if input.Editor == nil {
			return nil
		}
		return &input
	}
	var invalidator app.Invalidator
	view, err := headless.Open(app.Config{
		Title: "predictive echo enter", Width: 1400, Height: 900,
		Paint: state.Paint, TextInput: resolveInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
		Invalidator: &invalidator, OnWake: state.Wake,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	terminalLabel := fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)
	if err := view.ClickLabel(terminalLabel); err != nil {
		t.Fatal(err)
	}
	shell.say(folderSyncMarker(&state.sessions[0], "A") + "root@vultr:~# " + folderSyncMarker(&state.sessions[0], "B"))
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}

	if err := view.Type("docker "); err != nil {
		t.Fatal(err)
	}
	advance(150 * time.Millisecond)
	shell.say("docker ")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}

	if err := view.Type("ps"); err != nil {
		t.Fatal(err)
	}
	if !containsExact(view.Texts(), "root@vultr:~# docker ps") {
		t.Fatalf("headless surface did not show predicted suffix before Enter: %q", view.Texts())
	}

	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if !containsExact(view.Texts(), "root@vultr:~# docker ps") {
		t.Fatalf("headless surface withdrew predicted text on Enter: %q", view.Texts())
	}

	advance(150 * time.Millisecond)
	shell.say("p")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	// The sealed guess is part of the cursor row now, so the row reads the same
	// before and after the partial echo; the guess that is left is the proof.
	if guess, _, predicting := state.sessions[0].term.prediction.overlay(state.now()); !predicting || guess != "s" {
		t.Fatalf("headless surface did not keep remaining sealed prediction: %q (predicting=%v)", guess, predicting)
	}
	if !containsExact(view.Texts(), "root@vultr:~# docker ps") {
		t.Fatalf("headless surface lost the painted row: %q", view.Texts())
	}

	advance(50 * time.Millisecond)
	shell.say("s\r\n")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if _, _, predicting := state.sessions[0].term.prediction.overlay(state.now()); predicting {
		t.Fatalf("headless surface left sealed prediction after newline: %q", view.Texts())
	}
}

func TestHeadlessTerminalPredictionBackspaceAndCursorMovement(t *testing.T) {
	state, _, _, shell := liveSession(t)
	advance := slowLink(state)
	var input app.TextInput
	resolveInput := func(context app.TextInputContext) *app.TextInput {
		if context.Terminal {
			return state.TerminalInput(context)
		}
		input.Editor = state.EditorFor(context.ID)
		if input.Editor == nil {
			return nil
		}
		return &input
	}
	var invalidator app.Invalidator
	view, err := headless.Open(app.Config{
		Title: "predictive backspace and cursor", Width: 1400, Height: 900,
		Paint: state.Paint, TextInput: resolveInput,
		OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
		Invalidator: &invalidator, OnWake: state.Wake,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	terminalLabel := fmt.Sprintf(state.messages.LabelTerminalFmt, state.sessions[0].Address)
	if err := view.ClickLabel(terminalLabel); err != nil {
		t.Fatal(err)
	}
	shell.say("$ ")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	// Prove the row with one slow echo.
	if err := view.Type("hello"); err != nil {
		t.Fatal(err)
	}
	advance(100 * time.Millisecond)
	shell.say("hello")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}

	// Backspace deletes 'o' immediately in the headless view before the server answers.
	if err := view.Driver().Key(gfx.KeyBackspace, 0); err != nil {
		t.Fatal(err)
	}
	if !containsExact(view.Texts(), "$ hell") {
		t.Fatalf("headless surface did not predict backspace immediately: %q", view.Texts())
	}

	// Left arrow + mid-line insert 'p' immediately paints "$ helpl".
	if err := view.Driver().Key(gfx.KeyLeft, 0); err != nil {
		t.Fatal(err)
	}
	if caretX, ok := state.sessions[0].term.prediction.caretX(state.now()); !ok || caretX != 5 {
		t.Fatalf("headless predicted caret after left = %d (ok=%v), want 5", caretX, ok)
	}
	if err := view.Type("p"); err != nil {
		t.Fatal(err)
	}
	if !containsExact(view.Texts(), "$ helpl") {
		t.Fatalf("headless surface did not paint mid-line insert after left: %q", view.Texts())
	}

	// Server catches up; prediction reconciles cleanly.
	advance(100 * time.Millisecond)
	shell.say("\b \b\x1b[Dpl\x1b[D")
	invalidator.Invalidate()
	if err := view.Driver().Pump(); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.sessions[0].term.prediction.caretX(state.now()); ok {
		t.Fatal("headless surface left prediction active after server caught up")
	}
	if !containsExact(view.Texts(), "$ helpl") {
		t.Fatalf("headless surface broke row after reconciliation: %q", view.Texts())
	}
}
