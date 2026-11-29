package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The send key setting is stored like the rest of the assistant's settings, and
// a window opened on the same database reads it back.
func TestTheSendKeyIsStoredAndReadBack(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	if got := state.ai.settings.sendKey; got != aiSendOnEnter {
		t.Fatalf("a new install sends with %q, want Enter", got)
	}
	chooseSelectOption(t, state, m.SendKey, state.settingsAISendKeyLabel(aiSendOnControlEnter))
	if got := settingValue(t, world.db(t), "ai.send_key"); got != "ctrl-enter" {
		t.Fatalf("ai.send_key = %q, want ctrl-enter", got)
	}
	if got := state.ai.settings.sendKey; got != aiSendOnControlEnter {
		t.Fatalf("the window still sends with %q", got)
	}
	state.Close()
	again := world.open(t)
	if got := again.ai.settings.sendKey; got != aiSendOnControlEnter {
		t.Fatalf("a new window sends with %q, want Ctrl+Enter", got)
	}
	db, err := again.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	// And back, so neither key is a one-way trip.
	chooseSelectOption(t, again, m.SendKey, state.settingsAISendKeyLabel(aiSendOnEnter))
	if got := settingValue(t, db, "ai.send_key"); got != "enter" {
		t.Fatalf("ai.send_key = %q, want enter", got)
	}
}

// Enter sends by default, and the default leaves Ctrl+Enter where it always
// went: the message box does not take it ahead of the text system.
func TestEnterSendsByDefaultAndCtrlEnterIsLeftAlone(t *testing.T) {
	state, typed := chatBox(t)
	typed("first")
	before := len(state.ai.items)
	winKey(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitAIInput})
	if len(state.ai.items) <= before {
		t.Fatal("Enter did not send a message")
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	for _, modifier := range []gfx.Modifiers{gfx.ModifierControl, gfx.ModifierMeta} {
		if _, claimed := state.aiPanelShortcut(gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: modifier, Target: hitAIInput}); claimed {
			t.Fatalf("the default send key claimed Enter with modifiers %v", modifier)
		}
	}
}

// With Ctrl+Enter chosen, a bare Enter starts a new line instead of sending,
// through every route the window offers: the native editor, the named key path,
// and the key the window hands to the application first.
func TestCtrlEnterChosenKeepsEnterForNewLines(t *testing.T) {
	state, typed := chatBox(t)
	state.aiPut("ai.send_key", aiSendOnControlEnter.String())
	if got := state.ai.settings.sendKey; got != aiSendOnControlEnter {
		t.Fatalf("send key = %q", got)
	}
	// The native editor route (what typing Enter becomes in a real window).
	typed("first")
	before := len(state.ai.items)
	state.aiPanelText(app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextInsertNewline})
	if len(state.ai.items) != before {
		t.Fatal("Enter sent with Ctrl+Enter chosen")
	}
	if got := state.ai.input.String(); got != "first\n" {
		t.Fatalf("input = %q, want a line break", got)
	}
	// The named key route takes the same decision.
	winKey(state, gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitAIInput})
	if len(state.ai.items) != before {
		t.Fatal("the key path sent with Ctrl+Enter chosen")
	}
	if got := state.ai.input.String(); got != "first\n\n" {
		t.Fatalf("input = %q, want two line breaks", got)
	}
	// Shift+Enter still makes a line, as it always did.
	winKey(state, gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift, Target: hitAIInput})
	if got := state.ai.input.String(); got != "first\n\n\n" {
		t.Fatalf("input = %q, want three line breaks", got)
	}
	// And Ctrl+Enter sends, taken before the text system can make a line of it.
	if _, claimed := state.aiPanelShortcut(gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierMeta, Target: hitAIInput, Repeat: true}); !claimed {
		t.Fatal("Cmd+Enter is not claimed with Ctrl+Enter chosen")
	}
	winKey(state, gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl, Target: hitAIInput})
	if len(state.ai.items) <= before {
		t.Fatal("Ctrl+Enter did not send with Ctrl+Enter chosen")
	}
	pumpWindow(t, state, func() bool { return state.ai.run == nil })
	if got := state.ai.input.String(); got != "" {
		t.Fatalf("input after the send = %q", got)
	}
}

// An input method that is mid-composition owns Ctrl+Enter too: the preedit is
// not a message yet, and the editor must keep the composition it holds.
func TestCtrlEnterDuringCompositionStaysWithTheInputMethod(t *testing.T) {
	for _, key := range []aiSendKey{aiSendOnEnter, aiSendOnControlEnter} {
		state, typed := chatBox(t)
		state.aiPut("ai.send_key", key.String())
		if got := state.ai.settings.sendKey; got != key {
			t.Fatalf("send key = %q", got)
		}
		typed("first")
		state.aiPanelText(app.TextEvent{Kind: app.TextSetMarked, Text: "ni", MarkedSelection: app.TextRange{Start: 7, End: 7}})
		if _, composing := state.ai.input.Composition(); !composing {
			t.Fatal("the input method is not composing")
		}
		before := len(state.ai.items)
		preedit := state.ai.input.String()
		winKey(state, gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl, Target: hitAIInput})
		if len(state.ai.items) != before {
			t.Fatalf("Ctrl+Enter sent during composition with %q chosen", key)
		}
		if got := state.ai.input.String(); got != preedit {
			t.Fatalf("composition = %q, want the preedit %q", got, preedit)
		}
	}
}

// chatBox is a window with the assistant open on a live session and a model
// that answers at once, plus a helper that types into the message box the way
// the runtime does.
func chatBox(t *testing.T) (*State, func(string)) {
	t.Helper()
	state, _ := panelState(t, quietModel{answer: "hello back"})
	withModel(t, state)
	state.Click(hitAIToggle)
	paintAt(state, panelWide)
	typed := func(text string) {
		t.Helper()
		input := state.AIPanelInput(app.TextInputContext{ID: hitAIInput})
		if input == nil || input.OnEvent == nil {
			t.Fatal("the message box has no editor")
		}
		if _, err := input.OnEvent(app.TextEvent{Kind: app.TextInsert, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	return state, typed
}

// winKey is a key event as the window delivers it.
func winKey(state *State, event gfx.KeyEvent) {
	windowKeyRoutes(state, event)
}
