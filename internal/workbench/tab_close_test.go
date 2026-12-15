package workbench

import "testing"

// confirmRunningClose answers the question that closing a session which still
// runs asks, for tests about what closing does rather than about the question.
func confirmRunningClose(state *State) {
	if state.modal == modalCloseTabs {
		state.Click(hitTabsCloseConfirm)
	}
}

// promptMark is one shell-integration marker for the session's own token, as the
// injected Bash or Zsh prompt prints it.
func promptMark(shell *fakeShell, token, mark string) {
	shell.say("\x1b]133;" + mark + ";motty=" + token + "\x07")
}

// atPromptSession builds a session whose shell reports command starts and sits
// at an untouched prompt, without dialing anything.
func atPromptSession(t *testing.T, local bool) *Session {
	t.Helper()
	tr := newTerminal(80, 24)
	tr.shell = &fakeShell{}
	tr.screen.SetPromptToken("tok")
	tr.screen.Write([]byte("\x1b]133;A;motty=tok\x07$ "))
	tr.screen.Write([]byte("\x1b]133;B;motty=tok\x07"))
	if !tr.screen.AtPrompt() {
		t.Fatal("fixture did not reach an idle prompt")
	}
	tr.commandReporting = true
	hostID := uint32(7)
	if local {
		hostID = localHostID
	}
	return &Session{ID: 1, HostID: hostID, term: tr}
}

// A remote shell that reports command starts and sits at its prompt is still a
// live connection to another machine, so closing its tab asks first.
func TestARemoteSessionAtItsPromptStillAsks(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	token := state.sessions[0].term.folderToken
	state.sessions[0].term.commandReporting = true
	promptMark(shell, token, "A")
	promptMark(shell, token, "B")
	state.Wake()
	if !state.sessions[0].term.screen.AtPrompt() {
		t.Fatal("the shell is not recognised as sitting at its prompt")
	}
	state.Click(hitTabCloseList.At(int(id)))
	if state.modal != modalCloseTabs || len(state.tabsClose.running) != 1 {
		t.Fatalf("modal %d, running %v", state.modal, state.tabsClose.running)
	}
	state.Click(hitTabsCloseCancel)
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("cancel closed the remote session")
	}
	state.Click(hitTabCloseList.At(int(id)))
	state.Click(hitTabsCloseConfirm)
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("confirming left the remote session open")
	}
}

// Turning off the running-session question still closes a remote tab directly,
// even when it is idle at its prompt.
func TestTheRunningCloseSwitchStillClosesAnIdleRemoteSession(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	token := state.sessions[0].term.folderToken
	state.sessions[0].term.commandReporting = true
	promptMark(shell, token, "A")
	promptMark(shell, token, "B")
	state.Wake()
	state.Click(hitSettingsCloseConfirmToggle)
	if !state.closeConfirmOff {
		t.Fatal("the switch did not turn the question off")
	}
	state.Click(hitTabCloseList.At(int(id)))
	if state.modal == modalCloseTabs {
		t.Fatal("asked after the question was turned off")
	}
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the turned-off session did not close")
	}
}

// A remote session whose shell has ended has nothing left to end, so its tab
// closes without asking.
func TestARemoteEndedSessionClosesWithoutAsking(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	shell.end(nil)
	state.Wake()
	state.Click(hitTabCloseList.At(int(id)))
	if state.modal == modalCloseTabs {
		t.Fatal("asked about a session that already ended")
	}
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the ended session did not close")
	}
}

// A local idle shell is not a running command, so closing its tab asks
// nothing; that is the behavior #966 asked for and the remote rule keeps.
func TestALocalIdleShellClosesWithoutAsking(t *testing.T) {
	if sessionRunning(atPromptSession(t, true)) {
		t.Fatal("a local shell idle at its prompt counts as running")
	}
	if !sessionRunning(atPromptSession(t, false)) {
		t.Fatal("a remote shell idle at its prompt does not count as running")
	}
}

// A local shell is protected again as soon as the tab might be running
// something the shell never reported, or when it cannot report commands at all.
func TestALocalShellThatMayBeRunningStillAsks(t *testing.T) {
	cases := map[string]func(session *Session){
		"typed at prompt":      func(session *Session) { session.term.keyedSincePrompt = true },
		"typed dirty prompt":   func(session *Session) { session.term.promptDirty = true },
		"submitted line":       func(session *Session) { session.term.submittedLines = 1 },
		"no prompt on screen":  func(session *Session) { session.term.screen.Write([]byte("\x1b]133;C;motty=tok\x07")) },
		"no command reporting": func(session *Session) { session.term.commandReporting = false },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			session := atPromptSession(t, true)
			change(session)
			if !sessionRunning(session) {
				t.Fatal("a local shell that may be running counts as idle")
			}
		})
	}
	if sessionRunning(&Session{ID: 1, HostID: localHostID}) {
		t.Fatal("a session without a shell counts as running")
	}
}
