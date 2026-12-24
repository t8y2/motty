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

// Closing the terminal tab of a terminal-only window while the settings tab is
// open hands over to that tab instead of treating the window as empty and
// closing it.
func TestClosingTheLastTerminalTabHandsOverToTheSettingsTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	windowClosed := false
	state.options.CloseWindow = func() { windowClosed = true }
	state.closeConfirmOff = true
	state.setTerminalOnly(true)
	state.openSettings()
	workspace := state.deck.ActiveWorkspace()
	if workspace == 0 || !state.settingsTab {
		t.Fatalf("setup left workspace=%v settingsTab=%v", workspace, state.settingsTab)
	}
	if !state.activateWorkspace(workspace) {
		t.Fatal("could not bring the terminal tab back to front")
	}
	state.rebuildTabOptions()
	state.Click(hitTabCloseList.At(int(workspace)))
	if windowClosed {
		t.Fatal("closing the terminal tab closed the window while the settings tab was open")
	}
	if state.activeSection != sectionSettings || !state.settingsTab {
		t.Fatalf("after close: section=%v settingsTab=%v, want settings in front", state.activeSection, state.settingsTab)
	}
	if len(state.sessions) != 0 || len(state.deck.Workspaces(nil)) != 0 {
		t.Fatalf("after close: sessions=%d workspaces=%d, want the terminal tab gone", len(state.sessions), len(state.deck.Workspaces(nil)))
	}
}

// Closing a background terminal tab while settings is in front must leave
// settings in front rather than switching to the terminal page or closing.
func TestClosingABackgroundTerminalTabKeepsSettingsInFront(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	windowClosed := false
	state.options.CloseWindow = func() { windowClosed = true }
	state.closeConfirmOff = true
	state.setTerminalOnly(true)
	workspace := state.deck.ActiveWorkspace()
	state.openSettings()
	state.rebuildTabOptions()
	state.Click(hitTabCloseList.At(int(workspace)))
	if windowClosed {
		t.Fatal("closing a background terminal tab closed the window")
	}
	if state.activeSection != sectionSettings || !state.settingsTab {
		t.Fatalf("after close: section=%v settingsTab=%v, want settings still in front", state.activeSection, state.settingsTab)
	}
	if len(state.sessions) != 0 || len(state.deck.Workspaces(nil)) != 0 {
		t.Fatal("the background terminal tab did not close")
	}
}

// Closing the last pane session of a workspace takes the same path as a pane
// close and must hand over to the open settings tab too.
func TestClosingTheLastPaneSessionHandsOverToTheSettingsTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	windowClosed := false
	state.options.CloseWindow = func() { windowClosed = true }
	state.closeConfirmOff = true
	state.setTerminalOnly(true)
	workspace := state.deck.ActiveWorkspace()
	state.openSettings()
	if !state.activateWorkspace(workspace) {
		t.Fatal("could not bring the terminal tab back to front")
	}
	sessionID := state.activeSessionID
	if sessionID == 0 {
		t.Fatal("no active session in the terminal tab")
	}
	state.requestCloseSession(sessionID)
	if windowClosed {
		t.Fatal("closing the last pane session closed the window while the settings tab was open")
	}
	if state.activeSection != sectionSettings || !state.settingsTab {
		t.Fatalf("after close: section=%v settingsTab=%v, want settings in front", state.activeSection, state.settingsTab)
	}
	if len(state.sessions) != 0 || len(state.deck.Workspaces(nil)) != 0 {
		t.Fatal("the last pane session did not take its workspace with it")
	}
}

// Closing a document tab with the settings tab to its right hands over to the
// settings tab, following the bar order across tab kinds.
func TestClosingADocumentTabHandsOverToTheSettingsTabOnItsRight(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	doc := &fileDocument{owner: state, cacheKey: "doc-1", name: "notes.txt"}
	state.openDocumentInMainTab(doc)
	state.openSettings()
	if !state.activateDocumentTab(doc.tabID) {
		t.Fatal("could not bring the document tab to front")
	}
	state.requestCloseDocumentTab(doc)
	if state.activeSection != sectionSettings || !state.settingsTab {
		t.Fatalf("after close: section=%v settingsTab=%v, want settings in front", state.activeSection, state.settingsTab)
	}
	if !doc.closed {
		t.Fatal("the document tab did not close")
	}
}

// Closing the settings tab hands over to the tab on its right, not to the last
// document tab wherever it stands.
func TestClosingTheSettingsTabHandsOverToTheTabOnItsRight(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.options.Invalidate = func() {}
	doc := &fileDocument{owner: state, cacheKey: "doc-1", name: "notes.txt"}
	state.openDocumentInMainTab(doc)
	state.openSettings()
	state.placeSettingsTab(0)
	if state.settingsTabPlace() != 0 {
		t.Fatalf("settings place = %d, want 0", state.settingsTabPlace())
	}
	state.activateSettingsTab()
	state.closeSettingsTab()
	if state.activeSection != sectionTerminal {
		t.Fatalf("after close: section=%v, want the workspace tab on the right", state.activeSection)
	}
	if doc.closed {
		t.Fatal("closing settings closed the document tab")
	}
	state.removeDocumentTab(doc)
}
