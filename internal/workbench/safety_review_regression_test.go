package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSafetyPasteAfterConfirmationKeepsScheduledRow(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	state.setCommandSafetyRules(nil)
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true, gap: time.Millisecond})
	if state.modal != modalCommandSafety || !s.term.pasteQueue.active || shell.typed() != "" {
		t.Fatal("paste was not paused")
	}
	state.confirmCommandSafety(hitSafetySend)
	if shell.typed() != "rm sample.txt\r" || !s.term.pasteQueue.active || s.term.pasteQueue.next != 1 {
		t.Fatalf("first row: wire=%q active=%v next=%d due=%v now=%v", shell.typed(), s.term.pasteQueue.active, s.term.pasteQueue.next, s.term.pasteQueue.due, state.now())
	}
	state.advancePasteQueue(s, state.now()+time.Second)
	if shell.typed() != "rm sample.txt\recho next\r" || s.term.pasteQueue.active {
		t.Fatalf("next row: wire=%q active=%v due=%v now=%v", shell.typed(), s.term.pasteQueue.active, s.term.pasteQueue.due, state.now())
	}
}

func TestSafetyUnknownDraftShowsUnavailableInsteadOfBlankPreview(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	// An empty screen after the draft was entered leaves the submit opaque to
	// both readers. Enter itself carries no command bytes to classify.
	s.term.screen.ClearScreen()
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	state.Wake()
	now += time.Second
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	pending := state.commandSafety.pending
	if state.modal != modalCommandSafety || pending.rule != "unreviewable" || shell.typed() != "" {
		t.Fatalf("unknown input was not held: modal=%v rule=%q wire=%q", state.modal, pending.rule, shell.typed())
	}
	_, texts := paintedTexts(state)
	if !pending.draftUnknown || !pending.noSend || !contains(texts, state.messages.CommandSafety.ReviewUnavailable) {
		t.Fatalf("unknown draft has no unavailable preview: %v %#v %q", state.modal, pending, texts)
	}
	state.confirmCommandSafety(hitSafetySend)
	if shell.typed() != "" || state.modal != modalCommandSafety {
		t.Fatalf("unknown blank preview authorized input: %q", shell.typed())
	}
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
}

func TestSafetyUnreviewableTextPreviewAndSendFormResubmit(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	state.openSnippetPicker()
	state.snippetSend.target, state.snippetSend.chosen, state.snippetSend.noRun = sendChosen,
		[]uint32{state.sessions[0].ID, state.sessions[1].ID}, true
	state.snippetSend.input.Insert("echo visible")
	state.submitSend()
	if state.modal != modalCommandSafety {
		t.Fatal("review did not open")
	}
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
	// A literal editing sequence must still be shown. Its raw bytes cannot
	// be checked as a command, but the form has no shell draft to append.
	state.snippetSend.input.Insert("; echo opaque\x1b[2C")
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSnippetSendButton)
	pending := state.commandSafety.pending
	_, texts := paintedTexts(state)
	want := "echo visible; echo opaque\x1b[2C"
	if state.modal != modalCommandSafety || pending.rule != "unreviewable" || pending.draftUnknown || pending.noSend ||
		pending.preview != want || !contains(texts, pending.preview) {
		t.Fatalf("unknown input preview: modal=%v rule=%q draftUnknown=%v noSend=%v required=%q literalReturn=%v preview=%q painted=%v",
			state.modal, pending.rule, pending.draftUnknown, pending.noSend, pending.required, pending.input.literalReturn(),
			pending.preview, contains(texts, pending.preview))
	}
	state.confirmCommandSafety(hitSafetySend)
	if left.typed() != want || right.typed() != "" || state.modal != modalCommandSafety {
		t.Fatalf("first target changed: %q / %q modal=%v", left.typed(), right.typed(), state.modal)
	}
	state.confirmCommandSafety(hitSafetySend)
	if left.typed() != want || right.typed() != want || state.modal != modalNone {
		t.Fatalf("second target changed: %q / %q modal=%v", left.typed(), right.typed(), state.modal)
	}
	if left.typed() != want || right.typed() != want || state.commandPalette.snippets {
		t.Fatalf("approved send did not deliver its exact text once to each target: %q / %q form=%v", left.typed(), right.typed(), state.commandPalette.snippets)
	}
	state.openSnippetPicker()
	if state.modal != modalCommandPalette || state.snippetSend.input.String() != "" || state.snippetSend.noRun {
		t.Fatalf("fresh form state: modal=%v input=%q noRun=%v", state.modal, state.snippetSend.input.String(), state.snippetSend.noRun)
	}
	state.snippetSend.target, state.snippetSend.chosen, state.snippetSend.noRun = sendChosen,
		[]uint32{state.sessions[0].ID, state.sessions[1].ID}, true
	state.snippetSend.input.Insert(want)
	state.submitSend()
	if state.modal != modalCommandSafety || left.typed()+right.typed() != want+want {
		t.Fatalf("resubmit bypassed review or sent before confirmation: %v %q / %q", state.modal, left.typed(), right.typed())
	}
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
	if state.modal != modalCommandPalette || !state.commandPalette.snippets || state.snippetSend.input.String() != want ||
		state.snippetSend.target != sendChosen || len(state.snippetSend.chosen) != 2 || !state.snippetSend.noRun {
		t.Fatalf("cancelled opaque send did not restore its input: modal=%v input=%q targets=%v", state.modal, state.snippetSend.input.String(), len(state.snippetSend.chosen))
	}
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSnippetSendButton)
	if state.modal != modalCommandSafety || left.typed()+right.typed() != want+want {
		t.Fatalf("resubmitting delivered before confirmation: %v %q / %q", state.modal, left.typed(), right.typed())
	}
	state.confirmCommandSafety(hitSafetySend)
	state.confirmCommandSafety(hitSafetySend)
	if want := want + want; left.typed() != want || right.typed() != want || state.modal != modalNone {
		t.Fatalf("restored send did not deliver once per target: %q / %q modal=%v", left.typed(), right.typed(), state.modal)
	}
}

func TestSafetySendFormCancellationRestoresTargetAndInput(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	state.openSnippetPicker()
	if state.modal != modalCommandPalette || !state.commandPalette.snippets {
		t.Fatal("form did not open")
	}
	state.snippetSend.target = sendChosen
	state.snippetSend.chosen = []uint32{state.sessions[0].ID, state.sessions[1].ID}
	state.snippetSend.noRun = true
	state.snippetSend.input.Insert("rm sample.txt")
	state.submitSend()
	if state.modal != modalCommandSafety {
		t.Fatalf("missing confirmation: %v %#v", state.modal, state.commandSafety)
	}
	clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
	if state.modal != modalCommandPalette || !state.commandPalette.snippets || state.snippetSend.input.String() != "rm sample.txt" {
		t.Fatalf("send form was not restored: modal=%v input=%q pending=%+v", state.modal, state.snippetSend.input.String(), state.commandSafety.pending)
	}
	if state.snippetSend.target != sendChosen || len(state.snippetSend.chosen) != 2 || !state.snippetSend.noRun || left.typed() != "" || right.typed() != "" {
		t.Fatalf("send settings changed: %+v %q", state.snippetSend, left.typed()+right.typed())
	}
	state.submitSend()
	for i, want := range []*fakeShell{left, right} {
		if state.modal == modalCommandSafety {
			state.confirmCommandSafety(hitSafetySend)
		}
		state.advancePasteQueue(&state.sessions[i], state.now()+time.Hour)
		if want.typed() != "rm sample.txt" {
			t.Fatalf("second send did not resume same form: %q / %q", left.typed(), right.typed())
		}
	}
}

func TestSafetyDisabledBroadcastPastePreservesPendingQueue(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	state.activeSection = sectionSettings
	state.clickSettings(safetyMasterToggle)
	if state.safetyOn(&state.sessions[0]) || state.safetyOn(&state.sessions[1]) {
		t.Fatal("toggle did not disable safety")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	if !state.broadcasting(s.ID) {
		t.Fatal("fixture did not enable broadcast")
	}
	// While one ordinary broadcast paste is pending, another still starts
	// normally instead of being refused before the available recipients run.
	if !state.startPasteQueue(s, []string{"echo queued", "echo pending"}, pasteOptions{submitLast: true, gap: time.Hour}) {
		t.Fatal("legacy paste was refused")
	}
	want := "echo queued\recho pending\r"
	if left.typed() != want || right.typed() != want || state.modal != modalNone {
		t.Fatalf("initial legacy paste: %q / %q modal=%v", left.typed(), right.typed(), state.modal)
	}
	if !state.startPasteQueue(s, []string{"echo next"}, pasteOptions{submitLast: true}) {
		t.Fatal("split broadcast was refused while a queue was pending")
	}
	want += "echo next\r"
	if state.modal != modalNone || left.typed() != want || right.typed() != want {
		t.Fatalf("normal broadcast paste: %q / %q modal=%v", left.typed(), right.typed(), state.modal)
	}
}

func TestSafetyLongEarlyDraftOnPlainShellBlocked(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	shell.say("\r\n$ ")
	state.Wake()
	now += time.Second
	state.Wake()
	prefix, suffix := "rm ", strings.Repeat("x", 18000)
	for at := len(prefix); at > 0; {
		part := min(at, len(prefix))
		state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: prefix[at-part : at]})
		now += time.Duration(part)
		shell.say(prefix[at-part : at])
		state.Wake()
		at -= part
	}
	for at := len(suffix); at > 0; {
		part := 1
		for _, n := range []int{128, 32} {
			if at >= n {
				part = n
				break
			}
		}
		// The input is repetitive; each event carries an ordinary repeated
		// keystroke sequence and may coalesce without changing its text.
		state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: suffix[at-part : at]})
		now += time.Duration(part)
		shell.say(suffix[at-part : at])
		state.Wake()
		at -= part
	}
	draft := prefix + suffix
	if shell.typed() != draft {
		t.Fatalf("fixture input did not reach shell")
	}
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal != modalCommandSafety || shell.typed() != draft {
		t.Fatalf("plain early long draft bypassed confirmation: modal=%v written=%d", state.modal, len(shell.typed()))
	}
}

func TestSafetyPlainEarlyPromptDraftsRemainOpaqueOrReviewable(t *testing.T) {
	var draft strings.Builder
	for len(draft.String()) < 24000 {
		fmt.Fprintf(&draft, "echo %04dxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; ", len(draft.String()))
	}
	draft.WriteString("rm -rf /")
	for _, tc := range []struct {
		prompt, command string
		delay           time.Duration
		allowed         bool
	}{
		{"# ", "rm -rf /", 5 * time.Millisecond, false},
		{"% ", "rm -rf /", 5 * time.Millisecond, false},
		{"user@host:~/repo on main> ", "rm -rf /", 5 * time.Millisecond, false},
		{"$ ", "rm -rf /", 100 * time.Millisecond, false},
		{"# ", "rm -rf /", 100 * time.Millisecond, false},
		{"% ", "rm -rf /", 100 * time.Millisecond, false},
		{"user@host:~/repo on main> ", "rm -rf /", 100 * time.Millisecond, false},
		{"$ ", "echo ok", 5 * time.Millisecond, true},
		{"# ", "", 5 * time.Millisecond, false},
		{"# ", "rm " + strings.Repeat("x", 700), 100 * time.Millisecond, false},
		{"% ", "rm " + strings.Repeat("x", 700), 100 * time.Millisecond, false},
		{"user@host:~/repo on main> ", "rm " + strings.Repeat("x", 700), 100 * time.Millisecond, false},
		{"# ", "rm " + strings.Repeat("x", 18000), 100 * time.Millisecond, false},
		{"% ", "rm " + strings.Repeat("x", 18000), 100 * time.Millisecond, false},
		{"user@host:~/repo on main> ", "rm " + strings.Repeat("x", 18000), 100 * time.Millisecond, false},
	} {
		state, _, _, shell := safetyLiveSession(t)
		s := &state.sessions[0]
		shell.say("\r\n" + tc.prompt)
		state.Wake()
		now := state.now() + tc.delay
		state.options.Now = func() time.Duration { return now }
		state.Wake()
		for _, r := range tc.command {
			state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
			now++
			shell.say(string(r))
			state.Wake()
		}
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})

		if tc.allowed {
			if state.modal == modalCommandSafety && tc.command == "" {
				clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
				if state.modal == modalCommandSafety {
					state.confirmCommandSafety(hitSafetyClose)
				}
			}
			if state.modal != modalNone || shell.typed() != tc.command+"\r" {
				t.Fatalf("%q for %q rejected: modal=%v wire=%q", tc.prompt, tc.command, state.modal, shell.typed())
			}
			continue
		}
		// Either the exact command is shown for confirmation or an unreadable
		// draft is refused. It must never reach Write before confirmation.
		if state.modal != modalCommandSafety || shell.typed() != tc.command {
			p := state.commandSafety.pending
			t.Fatalf("not held: prompt=%q got modal=%v wireLen=%d draftLen=%d previewLen=%d known=%v unknown=%v noSend=%v rule=%q", tc.prompt, state.modal, len(shell.typed()), len(tc.command), len(p.preview), p.previewKnown, p.draftUnknown, p.noSend, p.rule)
		}
		pending := state.commandSafety.pending
		if pending.rule != "unreviewable" {
			if pending.preview != tc.command {
				t.Fatalf("prompt %q rule %q got preview length %d want %d draftUnknown=%v noSend=%v", tc.prompt, pending.rule, len(pending.preview), len(tc.command), pending.draftUnknown, pending.noSend)
			}
			if len(tc.command) > 2000 {
				// This full-size regression is long enough to cover all wrapped
				// rows below; preview display itself is capped separately.
				t.Logf("verified long review preview: %d bytes", len(tc.command))
			}
			state.commandSafety.phrase.SetText(state.messages.CommandSafety.Confirm)
			state.confirmCommandSafety(hitSafetySend)
			if tc.command == "rm -rf /" && state.modal == modalCommandSafety {
				state.confirmCommandSafety(hitSafetySend)
			}
			if shell.typed() != tc.command+"\r" || state.modal != modalNone {
				t.Fatalf("reviewed command not sent: modal=%v wire=%q want=%q", state.modal, shell.typed(), tc.command)
			}
			continue
		}
		if tc.command == "" {
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != "" {
				t.Fatal("unreviewable empty confirmation sent /")
			}
			clickAIPanelPageAt(t, state, gfx.Size{Width: 1400, Height: 900}, hitSafetyEdit)
			if state.modal == modalCommandSafety {
				state.confirmCommandSafety(hitSafetyClose)
			}
			continue
		}
		if strings.TrimSpace(tc.command) != "" && !pending.noSend && pending.preview != tc.command {
			t.Fatalf("unreviewable draft has wrong preview: %q", pending.preview)
		}
		state.confirmCommandSafety(hitSafetySend)
		// An unreviewable draft with a known preview submits the proven line
		// (the shell buffer plus the approved Enter); an unreadable one is
		// refused outright and the echoed draft stays unsent.
		want := tc.command
		if !pending.noSend {
			want = tc.command + "\r"
		}
		if shell.typed() != want {
			t.Fatalf("unreviewable draft escaped confirmation: %q", shell.typed())
		}
	}
}

func TestSafetyDisabledBroadcastMultilineThroughLineReview(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	state.activeSection = sectionSettings
	state.clickSettings(safetyMasterToggle)
	state.pasteConfirmOff = false
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	for _, tc := range []struct {
		name, state string
		chosen      bool
	}{
		{"initializing recipient", "init", false},
		{"chosen panes", "", true},
		{"chosen initializing pane", "init", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, left, right = safetyTwoPanes(t)
			state.commandSafetyEnabled = false
			state.activeSection = sectionSettings
			state.pasteConfirmOff = false
			state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
			if tc.chosen {
				state.snippetSend.target = sendChosen
				state.snippetSend.chosen = []uint32{state.sessions[0].ID, state.sessions[1].ID}
			} else {
				state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
				if tc.state == "queue" {
					state.sessions[1].term.pasteQueue = terminalPasteQueue{active: true, lines: []string{"queued"}, pasteOptions: pasteOptions{submitLast: true}}
				}
			}
			if tc.state == "init" {
				state.sessions[1].term.expect = &expectRun{}
			}
			s, _ = state.sessionByIDPointer(state.activeSessionID)
			beforeLeft, beforeRight := left.typed(), right.typed()
			text := "echo " + tc.name + "\r\n"
			if !state.reviewTerminalPaste(s, text) {
				t.Fatal("multiline paste was not reviewed")
			}
			state.pasteReview.editor.Insert("second\r\n")
			state.confirmPasteLines()
			// Unbracketed host CR clears the draft; bracketed hosts preserve
			// the line separator in the ordinary editor instead.
			want := strings.ReplaceAll(text, "\n", "") + "second\r"
			if s.term.screen.Modes().BracketedPaste {
				want += text + "second"
			}
			if state.modal != modalNone || left.typed() != beforeLeft+want || right.typed() != beforeRight+want {
				t.Fatalf("modal=%v sent %q / %q want %q", state.modal, left.typed(), right.typed(), want)
			}
		})
	}
}

func TestSafetyDisabledBroadcastPasteStillPastesToEachShell(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	state.activeSection = sectionSettings
	state.clickSettings(safetyMasterToggle)
	if state.safetyOn(&state.sessions[0]) || state.safetyOn(&state.sessions[1]) {
		t.Fatal("toggle did not disable safety")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	s, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !state.broadcasting(s.ID) {
		t.Fatal("fixture did not enable broadcast")
	}
	lines := []string{"echo first", "echo second"}
	opts := pasteOptions{submitLast: true, gap: time.Second}
	if !state.startPasteQueue(s, lines, opts) {
		t.Fatal("safe disabled-safety paste was refused")
	}
	if state.modal != modalNone {
		t.Fatalf("disabled-safety paste opened modal %v", state.modal)
	}
	want := "echo first\recho second\r"
	if left.typed() != want || right.typed() != want || s.term.pasteQueue.active {
		t.Fatalf("ordinary disabled-safety broadcast lines: %q / %q queue=%v", left.typed(), right.typed(), s.term.pasteQueue.active)
	}
}
