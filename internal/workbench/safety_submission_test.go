package workbench

import (
	"github.com/vivaui/viva/gfx"
	"motty/internal/commandsafety"
	"motty/internal/i18n"
	"motty/internal/term"
	"strings"
	"testing"
	"time"
)

func TestSafetyModifiedSubmit(t *testing.T) {
	for _, event := range []gfx.KeyEvent{{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift}, {Key: gfx.KeyEnter, Modifiers: gfx.ModifierControl}, {Text: "j", Modifiers: gfx.ModifierControl}, {Text: "m", Modifiers: gfx.ModifierControl}} {
		state, _, _, shell := safetyLiveSession(t)
		s := &state.sessions[0]
		s.term.inputGuard.active, s.term.inputGuard.known, s.term.inputGuard.prefix = true, true, "rm sample.txt"
		key(state, 0, event)
		if state.modal != modalCommandSafety || shell.typed() != "" {
			t.Fatalf("not held: %+v, wire %q", event, shell.typed())
		}
		wire := string(state.commandSafety.pending.input.bytes)
		state.confirmCommandSafety(hitSafetySend)
		if shell.typed() != wire {
			t.Fatalf("wire %q want %q", shell.typed(), wire)
		}
	}
}

func TestSafetyUnreviewableInput(t *testing.T) {
	for _, command := range []string{"echo '\x1b[31m'; rm sample.txt", "echo hi\x15rm sample.txt", "r\x08rm sample.txt", "echo hi\x07", strings.Repeat("x", 16385)} {
		state, _, _, shell := safetyLiveSession(t)
		state.typed(&state.sessions[0], []byte(command+"\r"))
		if state.modal != modalCommandSafety || state.commandSafety.pending.rule != "unreviewable" || shell.typed() != "" {
			t.Fatal("unreviewable input was not held")
		}
	}
}

func TestSafetyKittyEncodedEnter(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	s.term.screen.Write([]byte("\x1b[>8u"))
	s.term.inputGuard.active, s.term.inputGuard.known, s.term.inputGuard.prefix = true, true, "rm sample.txt"
	event := gfx.KeyEvent{Key: gfx.KeyEnter}
	wire, _ := s.term.encodeTerminalKey(event)
	if string(wire) != "\x1b[13u" {
		t.Fatalf("fixture did not enable kitty: %q", wire)
	}
	key(state, 0, event)
	if state.modal != modalCommandSafety || shell.typed() != "" {
		t.Fatal("encoded Return not held")
	}
	state.confirmCommandSafety(hitSafetySend)
	if shell.typed() != string(wire) {
		t.Fatalf("wire = %q", shell.typed())
	}
}

func TestSafetyBroadcastPasteConfirmsBatchOnce(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing active pane")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true, gap: time.Millisecond})
	if state.modal != modalCommandSafety || left.typed()+right.typed() != "" {
		t.Fatal("batch not held before first write")
	}
	state.confirmCommandSafety(hitSafetySend)
	if state.modal != modalNone || left.typed() != "rm sample.txt\r" || right.typed() != "rm sample.txt\r" {
		t.Fatal("approval did not send once to both panes")
	}
	state.advancePasteQueue(s, state.now()+time.Second)
	if want := "rm sample.txt\recho next\r"; left.typed() != want || right.typed() != want {
		t.Fatalf("wire = %q / %q", left.typed(), right.typed())
	}
}

func TestSafetyBroadcastPasteCancellationSendsNothing(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	state.startPasteQueue(s, []string{"echo first", "rm sample.txt"}, pasteOptions{submitLast: true})
	if state.modal != modalCommandSafety {
		t.Fatal("no batch review")
	}
	state.confirmCommandSafety(hitSafetyEdit)
	state.advancePasteQueue(s, state.now()+time.Second)
	if left.typed()+right.typed() != "" || s.term.pasteQueue.active {
		t.Fatal("canceled batch sent input")
	}
}

func TestSafetyBroadcastManualReturnResumesPeers(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing active pane")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	for i := range state.sessions {
		g := &state.sessions[i].term.inputGuard
		g.active, g.known, g.prefix = true, true, "rm sample.txt"
	}
	state.terminalEnter(s, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal != modalCommandSafety || left.typed()+right.typed() != "" {
		t.Fatal("source was not held")
	}
	state.confirmCommandSafety(hitSafetySend)
	if state.modal != modalNone || left.typed() != "\r" || right.typed() != "\r" {
		t.Fatalf("wire = %q / %q", left.typed(), right.typed())
	}
}

func TestSafetyBroadcastUnreviewedSourceDoesNotAuthorizePeer(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	s.host.Label = "unreviewed source"
	state.options.CommandSafety = func(host string) bool { return host != "unreviewed source" }
	for i := range state.sessions {
		g := &state.sessions[i].term.inputGuard
		g.active, g.known, g.prefix = true, true, "rm sample.txt"
	}
	state.terminalEnter(s, gfx.KeyEvent{Key: gfx.KeyEnter})
	if state.modal != modalCommandSafety || state.commandSafety.pending.sessionID == s.ID || left.typed()+right.typed() != "\r" {
		t.Fatal("peer did not independently review the submission")
	}
}

func TestSafetyBroadcastAlternateSubmissionsResume(t *testing.T) {
	for _, wire := range []string{"\r", "\n", "rm sample.txt\r"} {
		state, left, right := safetyTwoPanes(t)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		if len(wire) == 1 {
			for i := range state.sessions {
				g := &state.sessions[i].term.inputGuard
				g.active, g.known, g.prefix = true, true, "rm sample.txt"
			}
			state.typedKey(s, []byte(wire))
		} else {
			state.typed(s, []byte(wire))
		}
		if state.modal != modalCommandSafety || left.typed()+right.typed() != "" {
			t.Fatalf("not held: %q", wire)
		}
		state.confirmCommandSafety(hitSafetySend)
		if state.modal != modalCommandSafety || left.typed()+right.typed() != wire {
			t.Fatalf("peer not held: %q", wire)
		}
		state.confirmCommandSafety(hitSafetySend)
		if left.typed() != wire || right.typed() != wire {
			t.Fatalf("unexpected input for %q: %q / %q", wire, left.typed(), right.typed())
		}
	}
}

func TestSafetyBroadcastPasteStaleTargetSendsNothing(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true})
	q := state.commandSafety.pending.broadcastPaste
	if q == nil || len(q.broadcast) != 2 {
		t.Fatal("missing target snapshot")
	}
	q.broadcast[1].owner.folderToken += "-reconnected"
	state.confirmCommandSafety(hitSafetySend)
	if left.typed()+right.typed() != "" || s.term.pasteQueue.active {
		t.Fatal("stale batch sent input")
	}
}

func TestSafetyBroadcastPasteWithoutFinding(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		state, left, right := safetyTwoPanes(t)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		state.commandSafetyEnabled = !disabled
		line := "echo first"
		if disabled {
			line = "rm sample.txt"
		}
		state.startPasteQueue(s, []string{line, "echo next"}, pasteOptions{submitLast: true})
		// A disabled guard sends the whole queue at once: the lines share one
		// immediate submitLast delivery instead of pausing after the first.
		want := line + "\r"
		if disabled {
			want = "rm sample.txt\recho next\r"
		}
		if state.modal == modalCommandSafety || left.typed() != want || right.typed() != want {
			t.Fatalf("unexpected review (disabled=%v): %q / %q", disabled, left.typed(), right.typed())
		}
	}
}

func TestSafetySubmissionCombinesDraftAndPaste(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	g := &s.term.inputGuard
	g.active, g.known, g.prefix = true, true, "rm -rf "
	state.typed(s, []byte("/\r"))
	if state.modal != modalCommandSafety || state.commandSafety.pending.required == "" || shell.typed() != "" {
		t.Fatal("combined root command not held")
	}
}

func TestSafetyConfirmDrainsForegroundSwitch(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	state.typed(s, []byte("truncate --size 0 sample.txt\r"))
	if state.modal != modalCommandSafety {
		t.Fatal("expected truncate review")
	}
	shell.say("\x1b[?1049h")
	state.confirmCommandSafety(hitSafetySend)
	if !s.term.screen.Modes().AltScreen || shell.typed() != "" || state.modal == modalCommandSafety {
		t.Fatal("approval survived a foreground switch")
	}
}

func TestSafetyBroadcastPasteDoesNotAddNewRecipient(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	var peer *Session
	state.forEachBroadcastPeer(s.ID, func(p *Session) { peer = p })
	if peer == nil {
		t.Fatal("no peer")
	}
	state.toggleBroadcastPause(peer.ID)
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true})
	q := state.commandSafety.pending.broadcastPaste
	if q == nil || len(q.broadcast) != 1 {
		t.Fatal("paused pane included in review")
	}
	state.toggleBroadcastPause(peer.ID)
	state.confirmCommandSafety(hitSafetySend)
	state.advancePasteQueue(s, state.now()+time.Second)
	if left.typed() != "" && right.typed() != "" || left.typed()+right.typed() != "rm sample.txt\recho next\r" {
		t.Fatalf("broadcast changed: %q / %q", left.typed(), right.typed())
	}
}

func TestSafetyBroadcastPasteCompactDialog(t *testing.T) {
	state, _, _ := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	lines := make([]string, 80)
	for i := range lines {
		lines[i] = "echo review line"
	}
	lines[0] = "rm sample.txt"
	state.startPasteQueue(s, lines, pasteOptions{submitLast: true})
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 640, Height: 480})
	for _, id := range []gfx.ID{hitSafetyEdit, hitSafetySend, hitSafetyBatchScroll} {
		hit, ok := hitByID(&canvas, id)
		if !ok || hit.Bounds.Width <= 0 || hit.Bounds.Height <= 0 {
			t.Fatalf("missing control %v", id)
		}
	}
}

func TestSafetyBroadcastPasteStopsOnFailure(t *testing.T) {
	state, left, right := safetyTwoPanes(t)
	s, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true, gap: time.Millisecond})
	if state.modal != modalCommandSafety {
		t.Fatal("no batch review")
	}
	state.confirmCommandSafety(hitSafetySend)
	right.refuse = true
	state.advancePasteQueue(s, state.now()+time.Second)
	if s.term.pasteQueue.active {
		t.Fatal("failed batch still active")
	}
	before := left.typed() + right.typed()
	state.advancePasteQueue(s, state.now()+2*time.Second)
	if left.typed()+right.typed() != before {
		t.Fatal("failed batch resumed")
	}
}

func TestSafetyLineSnippetDoesNotReportDisconnected(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	state.sendResolvedSnippet(snippet{Lines: true, Run: true}, "rm sample.txt\necho next", &state.sessions[0])
	if state.modal != modalCommandSafety || shell.typed() != "" || state.status == state.messages.Tools.StatusSnippetNotConnected {
		t.Fatal("first line not held without error")
	}
}

func TestSafetyWaitForPromptConfirmationClearsSubmissionDebt(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	tr := s.term
	tr.pasteQueue = terminalPasteQueue{active: true, pasteOptions: pasteOptions{waitForPrompt: true, submitLast: true}, lines: []string{"# guarded", "echo next"}, token: tr.folderToken}
	state.setCommandSafetyRules([]commandsafety.Rule{{Name: "fixture", Pattern: `^# guarded`}})
	tr.submittedLines = 2
	state.sendPasteLine(s, state.now())
	if state.modal != modalCommandSafety || tr.submittedLines != 2 || shell.typed() != "" {
		t.Fatal("review did not preserve pending prompt state")
	}
	state.confirmCommandSafety(hitSafetySend)
	if shell.typed() != "# guarded\r" || tr.submittedLines >= 2 || tr.pasteQueue.next != 1 || tr.pasteQueue.inputSeq != tr.execInputSeq {
		t.Fatalf("queue did not resume with clean submission state: wire=%q debt=%d next=%d", shell.typed(), tr.submittedLines, tr.pasteQueue.next)
	}
}

func TestSafetyOverlongDraftAndSubmission(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	s.term.inputGuard.active, s.term.inputGuard.known = true, true
	s.term.inputGuard.prefix = strings.Repeat("x", 16384) + "suffix"
	state.typed(s, []byte("suffix\r"))
	if state.modal != modalCommandSafety || state.commandSafety.pending.rule != "unreviewable" || shell.typed() != "" {
		t.Fatal("oversize draft was not held")
	}
}

func TestSafetyMovedWorkspaceUsesDestination(t *testing.T) {
	source, _, _, shell := safetyLiveSession(t)
	dest := newTestState(t, testOptions(t))
	dest.commandSafetyEnabled = true
	payload, ok := source.detachWorkspace(source.deck.ActiveWorkspace())
	if !ok || !dest.attachPayload(payload, tabDrop{kind: dropReorder}) {
		t.Fatal("could not move workspace")
	}
	s, ok := dest.sessionByIDPointer(dest.activeSessionID)
	if !ok {
		t.Fatal("moved session missing")
	}
	dest.typed(s, []byte("rm sample.txt\r"))
	if source.modal == modalCommandSafety || dest.modal != modalCommandSafety || shell.typed() != "" {
		t.Fatal("review bound to wrong window")
	}
	dest.confirmCommandSafety(hitSafetySend)
	if shell.typed() != "rm sample.txt\r" {
		t.Fatalf("wire %q", shell.typed())
	}
}

func TestSafetyPhraseClickKeepsPending(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	state.typed(&state.sessions[0], []byte("rm -rf /\r"))
	state.Click(hitSafetyPhrase)
	if state.modal != modalCommandSafety || !state.commandSafety.armed || shell.typed() != "" {
		t.Fatal("click dismissed the pending command")
	}
}

func TestSafetyPasteContinuesAfterConfirmation(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	s := &state.sessions[0]
	state.startPasteQueue(s, []string{"rm sample.txt", "echo next"}, pasteOptions{submitLast: true, gap: time.Millisecond})
	if state.modal != modalCommandSafety || !s.term.pasteQueue.active || shell.typed() != "" {
		t.Fatal("paste was not paused")
	}
	state.confirmCommandSafety(hitSafetySend)
	state.advancePasteQueue(s, state.now()+time.Second)
	if shell.typed() != "rm sample.txt\recho next\r" {
		t.Fatalf("wire = %q", shell.typed())
	}
}

func TestSafetyLocalizedWarning(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.TraditionalChinese} {
		state, _, _, _ := safetyLiveSession(t)
		state.messages = i18n.For(lang)
		state.typed(&state.sessions[0], []byte("truncate -s 0 example.txt\r"))
		_, texts := paintedTexts(state)
		if state.modal != modalCommandSafety || !contains(texts, state.messages.CommandSafety.TruncateDetail) {
			t.Fatalf("missing localized warning for %v: %v", lang, texts)
		}
	}
}

func TestSafetyRejectsApplicationSendAtPasswordPrompt(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	session := &state.sessions[0]
	session.term.loginPassword.open = true
	if state.sendReviewedTerminalInput(session, []byte("rm sample.txt\r"), false) || shell.typed() != "" {
		t.Fatal("submitted command reached the password prompt")
	}
}

func TestSafetySendBatchContinuesPerTarget(t *testing.T) {
	for _, mode := range []sendTarget{sendAll, sendChosen, sendCurrent} {
		state, left, right := safetyTwoPanes(t)
		state.modal = modalCommandPalette
		state.snippetSend.target = mode
		state.snippetSend.chosen = []uint32{state.sessions[0].ID, state.sessions[1].ID}
		if mode == sendCurrent {
			state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
		}
		state.snippetSend.input.Insert("rm sample.txt")
		state.submitSend()
		if state.modal != modalCommandSafety || left.typed()+right.typed() != "" {
			t.Fatalf("mode %v did not hold both targets", mode)
		}
		first := state.commandSafety.pending.sessionID
		state.confirmCommandSafety(hitSafetySend)
		if state.modal != modalCommandSafety || state.commandSafety.pending.sessionID == first || left.typed()+right.typed() != "rm sample.txt\r" {
			t.Fatalf("mode %v did not independently review next target", mode)
		}
		state.confirmCommandSafety(hitSafetySend)
		if state.modal != modalNone || left.typed() != "rm sample.txt\r" || right.typed() != "rm sample.txt\r" {
			t.Fatalf("mode %v did not finish batch: %q / %q", mode, left.typed(), right.typed())
		}
	}
}

func TestSafetySendBatchCancelOrReconnect(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		state, left, right := safetyTwoPanes(t)
		state.modal = modalCommandPalette
		state.snippetSend.target = sendAll
		state.snippetSend.input.Insert("rm sample.txt")
		state.submitSend()
		if state.modal != modalCommandSafety {
			t.Fatal("missing confirmation")
		}
		if cancel {
			state.confirmCommandSafety(hitSafetyEdit)
			if left.typed()+right.typed() != "" {
				t.Fatal("cancel sent batch input")
			}
		} else {
			for i := range state.sessions {
				s := &state.sessions[i]
				if s.ID != state.commandSafety.pending.sessionID {
					s.term.folderToken += "-new-shell"
				}
			}
			state.confirmCommandSafety(hitSafetySend)
			if left.typed()+right.typed() != "rm sample.txt\r" {
				t.Fatal("did not send only to unchanged target")
			}
		}
		if state.modal != modalNone {
			t.Fatal("unexpected pending confirmation")
		}
	}
}

func TestSafetyApplicationSendKeepsNonPromptBehavior(t *testing.T) {
	for _, mode := range []string{"alternate", "container", "initializing"} {
		t.Run(mode, func(t *testing.T) {
			state, _, _, shell := safetyLiveSession(t)
			s := &state.sessions[0]
			switch mode {
			case "alternate":
				s.term.screen.Write([]byte("\x1b[?1049h"))
			case "container":
				s.containerCommand = "fixture"
			case "initializing":
				s.term.injection.awaitPrompt = true
			}
			if !state.sendReviewedTerminalInput(s, []byte("rm sample.txt\r"), false) {
				t.Fatal("send rejected")
			}
			if mode == "initializing" {
				if shell.typed() != "" || len(s.term.injection.queued) != 1 {
					t.Fatal("input not queued")
				}
			} else if shell.typed() != "rm sample.txt\r" {
				t.Fatalf("wire = %q", shell.typed())
			}
		})
	}
}

func TestSafetySubmissionUnwrapsApplicationPaste(t *testing.T) {
	const script = "echo ready\nrm sample.txt"
	for _, raw := range []string{string(term.EncodePaste(script, true)), string(term.EncodePaste(script, true)) + "\r", string(term.EncodePaste(script, false))} {
		if got, submit := safetySubmission(raw); got != script || !submit {
			t.Fatalf("got %q, %v", got, submit)
		}
	}
	if _, submit := safetySubmission(string(term.EncodePaste("rm sample.txt", true))); submit {
		t.Fatal("single-line draft treated as submitted")
	}
}

func TestSafetySnippetFromSettingsPage(t *testing.T) {
	state, _, _, shell := safetyLiveSession(t)
	session := &state.sessions[0]
	state.activeSection = sectionSettings
	session.term.screen.Write([]byte("\x1b[?2004h"))
	script := "echo ready\nrm sample.txt"
	state.sendResolvedSnippet(snippet{Run: true}, script, session)
	if state.modal != modalCommandSafety || shell.typed() != "" {
		t.Fatalf("snippet was not held: modal=%v wire=%q", state.modal, shell.typed())
	}
	state.confirmCommandSafety(hitSafetySend)
	if want := string(term.EncodePaste(script, true)) + "\r"; shell.typed() != want {
		t.Fatalf("wire=%q want %q", shell.typed(), want)
	}
}

func TestSafetyRootRequiresPhrase(t *testing.T) {
	for _, command := range []string{"rm -rf /", "rm -rf /*", "rm -rf ~/", "rm -rf sample.txt ~"} {
		t.Run(command, func(t *testing.T) {
			state, _, _, shell := safetyLiveSession(t)
			session := &state.sessions[0]
			state.typed(session, []byte(command+"\r"))
			if state.modal != modalCommandSafety || state.commandSafety.pending.required == "" {
				t.Fatal("missing phrase gate")
			}
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != "" || state.modal != modalCommandSafety {
				t.Fatal("missing phrase did not keep the command held")
			}
			paintedTexts(state)
			typeInto(state, hitSafetyPhrase, state.messages.CommandSafety.Confirm)
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != command+"\r" {
				t.Fatalf("unexpected wire: %q", shell.typed())
			}
		})
	}
}

func TestSafetyApplicationSendEntrypoints(t *testing.T) {
	const script = "echo ready\nrm sample.txt"
	for _, entry := range []string{"whole paste", "send form", "variables"} {
		t.Run(entry, func(t *testing.T) {
			state, _, _, shell := safetyLiveSession(t)
			session := &state.sessions[0]
			session.term.screen.Write([]byte("\x1b[?2004h"))
			want := string(term.EncodePaste(script, true))
			switch entry {
			case "whole paste":
				if !state.reviewTerminalPaste(session, script) {
					t.Fatal("missing paste review")
				}
				state.confirmPasteWhole()
			case "send form":
				state.modal = modalCommandPalette
				state.snippetSend.input.Insert(script)
				state.submitSend()
				want += "\r"
			case "variables":
				state.activeSection = sectionSettings
				state.snippets.list = []snippet{{Name: "fixture", Command: "echo ready\nrm {{target:sample.txt}}", Run: true}}
				state.openSnippetVariablesDialog(0, session.ID, true)
				if state.modal != modalSnippetVariables {
					t.Fatal("missing variables dialog")
				}
				state.submitSnippetVariables()
				want += "\r"
			}
			if state.modal != modalCommandSafety || shell.typed() != "" {
				t.Fatalf("not held: modal=%v wire=%q", state.modal, shell.typed())
			}
			state.confirmCommandSafety(hitSafetySend)
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != want {
				t.Fatalf("wire=%q want %q", shell.typed(), want)
			}
		})
	}
}
