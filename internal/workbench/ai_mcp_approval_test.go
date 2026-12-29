package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/gate"
	"motty/internal/ai/store"
)

func TestQuietApprovalNotifiesInsteadOfRaisingABackgroundWindow(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	setDesktopMCPMode(t, options.AIStorePath, "ask")
	set := func(value string) {
		t.Helper()
		db, err := store.Open(options.AIStorePath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.SetSetting(mcpQuietApprovalSetting, value); err != nil {
			t.Fatal(err)
		}
	}
	// The window reads the choice when the first question comes, although its
	// assistant was never opened.
	set("on")
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	raised, visible := 0, true
	var notes []app.Notification
	var notifyErr error
	state.options.Notify = func(note app.Notification) error {
		notes = append(notes, note)
		return notifyErr
	}
	state.windowVisible = func() bool { return visible }
	hub := NewAIHub(options.AIStorePath)
	t.Cleanup(hub.Close)
	hub.Add(state, func() { raised++ })

	ask := func() func() {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		before := len(state.ai.approvals)
		go func() {
			defer close(done)
			_, _, _ = hub.approve(ctx, gate.Request{Tool: "terminal_exec", Summary: "secret command"})
		}()
		waitFor(t, state, func() bool { return len(state.ai.approvals) == before+1 })
		return func() {
			t.Helper()
			cancel()
			<-done
			waitFor(t, state, func() bool { return len(state.ai.approvals) == before })
		}
	}
	expect := func(when string, wantRaised, wantNotes int) {
		t.Helper()
		if raised != wantRaised || len(notes) != wantNotes {
			t.Fatalf("%s: raised %d times with %d notifications, want %d and %d", when, raised, len(notes), wantRaised, wantNotes)
		}
	}

	state.windowInactive = true
	first := ask()
	expect("in the background", 0, 1)
	if want := (app.Notification{Title: state.messages.AISettings.MCPApprovalWaiting, Body: state.messages.AISettings.MCPApprovalWaitingBody}); notes[0] != want {
		t.Fatalf("notification = %+v", notes[0])
	}
	second := ask()
	expect("while a question already waits", 0, 1)
	second()
	first()

	ask()()
	expect("after the questions were answered", 0, 2)

	state.windowInactive = false
	inFront := ask()
	expect("in front", 1, 2)
	state.windowInactive = true
	ask()()
	expect("in the background while one asked in front still waits", 1, 3)
	inFront()

	// Two agents asking at the same time: both questions are added before the
	// window handles either.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			_, _, _ = hub.approve(ctx, gate.Request{Tool: "terminal_exec", Summary: "secret command"})
			done <- struct{}{}
		}()
	}
	waitFor(t, state, func() bool { return len(state.ai.approvals) == 2 })
	cancel()
	<-done
	<-done
	waitFor(t, state, func() bool { return len(state.ai.approvals) == 0 })
	expect("two at the same time", 1, 4)
	state.windowInactive = false

	visible = false
	ask()()
	expect("hidden in the tray", 1, 5)

	notifyErr = errors.New("no notification service")
	ask()()
	expect("when the notification fails", 2, 6)

	notifyErr = nil
	set("off")
	state.reloadAISettings()
	ask()()
	expect("switched off", 3, 6)
}
