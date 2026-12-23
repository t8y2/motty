package workbench

import (
 "testing"
 "motty/internal/i18n"
 "motty/internal/term"
)

func TestSafetyLocalizedWarning(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.TraditionalChinese} {
		state, _, _, _ := liveSession(t)
		state.messages = i18n.For(lang)
		state.typed(&state.sessions[0], []byte("truncate -s 0 example.txt\r"))
		_, texts := paintedTexts(state)
		if state.modal != modalCommandSafety || !contains(texts, state.messages.CommandSafety.TruncateDetail) { t.Fatalf("missing localized warning for %v: %v",lang,texts) }
	}
}

func TestSafetyRejectsApplicationSendAtPasswordPrompt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	session.term.loginPassword.open = true
	if state.sendReviewedTerminalInput(session, []byte("rm sample.txt\r"), false) || shell.typed() != "" { t.Fatal("submitted command reached the password prompt") }
}

func TestSafetySendBatchContinuesPerTarget(t *testing.T) {
	for _, mode := range []sendTarget{sendAll, sendChosen, sendCurrent} {
		state, left, right := twoLivePanes(t)
		state.modal = modalCommandPalette
		state.snippetSend.target = mode
		state.snippetSend.chosen = []uint32{state.sessions[0].ID, state.sessions[1].ID}
		if mode == sendCurrent { state.setTabBroadcast(state.deck.ActiveWorkspace(), true) }
		state.snippetSend.input.Insert("rm sample.txt")
		state.submitSend()
		if state.modal != modalCommandSafety || left.typed()+right.typed() != "" { t.Fatalf("mode %v did not hold both targets", mode) }
		first := state.commandSafety.pending.sessionID
		state.confirmCommandSafety(hitSafetySend)
		if state.modal != modalCommandSafety || state.commandSafety.pending.sessionID == first || left.typed()+right.typed() != "rm sample.txt\r" { t.Fatalf("mode %v did not independently review next target", mode) }
		state.confirmCommandSafety(hitSafetySend)
		if state.modal != modalNone || left.typed() != "rm sample.txt\r" || right.typed() != "rm sample.txt\r" { t.Fatalf("mode %v did not finish batch: %q / %q", mode,left.typed(),right.typed()) }
	}
}

func TestSafetySendBatchCancelOrReconnect(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		state, left, right := twoLivePanes(t)
		state.modal = modalCommandPalette
		state.snippetSend.target = sendAll
		state.snippetSend.input.Insert("rm sample.txt")
		state.submitSend()
		if state.modal != modalCommandSafety { t.Fatal("missing confirmation") }
		if cancel {
			state.confirmCommandSafety(hitSafetyEdit)
			if left.typed()+right.typed() != "" { t.Fatal("cancel sent batch input") }
		} else {
			for i := range state.sessions {
				s := &state.sessions[i]
				if s.ID != state.commandSafety.pending.sessionID { s.term.folderToken += "-new-shell" }
			}
			state.confirmCommandSafety(hitSafetySend)
			if left.typed()+right.typed() != "rm sample.txt\r" { t.Fatal("did not send only to unchanged target") }
		}
		if state.modal != modalNone { t.Fatal("unexpected pending confirmation") }
	}
}

func TestSafetyApplicationSendKeepsNonPromptBehavior(t *testing.T) {
	for _, mode := range []string{"alternate", "container", "initializing"} {
		t.Run(mode, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			s := &state.sessions[0]
			switch mode {
			case "alternate": s.term.screen.Write([]byte("\x1b[?1049h"))
			case "container": s.containerCommand = "fixture"
			case "initializing": s.term.injection.awaitPrompt = true
			}
			if !state.sendReviewedTerminalInput(s, []byte("rm sample.txt\r"), false) { t.Fatal("send rejected") }
			if mode == "initializing" {
				if shell.typed() != "" || len(s.term.injection.queued) != 1 { t.Fatal("input not queued") }
			} else if shell.typed() != "rm sample.txt\r" { t.Fatalf("wire = %q",shell.typed()) }
		})
	}
}

func TestSafetySubmissionUnwrapsApplicationPaste(t *testing.T) {
 const script = "echo ready\nrm sample.txt"
 for _, raw := range []string{string(term.EncodePaste(script,true)), string(term.EncodePaste(script,true))+"\r", string(term.EncodePaste(script,false))} {
  if got, submit := safetySubmission(raw); got != script || !submit { t.Fatalf("got %q, %v",got,submit) }
 }
 if _, submit := safetySubmission(string(term.EncodePaste("rm sample.txt",true))); submit { t.Fatal("single-line draft treated as submitted") }
}

func TestSafetySnippetFromSettingsPage(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.activeSection = sectionSettings
	session.term.screen.Write([]byte("\x1b[?2004h"))
	script := "echo ready\nrm sample.txt"
	state.sendResolvedSnippet(snippet{Run:true}, script, session)
	if state.modal != modalCommandSafety || shell.typed() != "" { t.Fatalf("snippet was not held: modal=%v wire=%q",state.modal,shell.typed()) }
	state.confirmCommandSafety(hitSafetySend)
	if want := string(term.EncodePaste(script,true))+"\r"; shell.typed() != want { t.Fatalf("wire=%q want %q",shell.typed(),want) }
}

func TestSafetyRootRequiresPhrase(t *testing.T) {
	for _, command := range []string{"rm -rf /", "rm -rf /*", "rm -rf sample.txt ~"} {
		t.Run(command, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			state.typed(session, []byte(command+"\r"))
			if state.modal != modalCommandSafety || state.commandSafety.pending.required == "" { t.Fatal("missing phrase gate") }
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != "" || state.modal != modalCommandSafety { t.Fatal("missing phrase did not keep the command held") }
			state.commandSafety.phrase = state.messages.CommandSafety.Confirm
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != command+"\r" { t.Fatalf("unexpected wire: %q",shell.typed()) }
		})
	}
}

func TestSafetyApplicationSendEntrypoints(t *testing.T) {
	const script = "echo ready\nrm sample.txt"
	for _, entry := range []string{"whole paste", "send form", "variables"} {
		t.Run(entry, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			session.term.screen.Write([]byte("\x1b[?2004h"))
			want := string(term.EncodePaste(script, true))
			switch entry {
			case "whole paste":
				if !state.reviewTerminalPaste(session, script) { t.Fatal("missing paste review") }
				state.confirmPasteWhole()
			case "send form":
				state.modal = modalCommandPalette
				state.snippetSend.input.Insert(script)
				state.submitSend()
				want += "\r"
			case "variables":
				state.activeSection = sectionSettings
				state.snippets.list = []snippet{{Name:"fixture", Command:"echo ready\nrm {{target:sample.txt}}", Run:true}}
				state.openSnippetVariablesDialog(0, session.ID, true)
				if state.modal != modalSnippetVariables { t.Fatal("missing variables dialog") }
				state.submitSnippetVariables()
				want += "\r"
			}
			if state.modal != modalCommandSafety || shell.typed() != "" { t.Fatalf("not held: modal=%v wire=%q",state.modal,shell.typed()) }
			state.confirmCommandSafety(hitSafetySend)
			state.confirmCommandSafety(hitSafetySend)
			if shell.typed() != want { t.Fatalf("wire=%q want %q",shell.typed(),want) }
		})
	}
}
