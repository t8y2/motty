package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// TestIsolatedAITerminalSharesConnectionAndKeepsFocus checks that the assistant
// gets its own visible tab on the parent's connection, starts in the parent's
// directory, follows the view for a visible run, uses a private-history shell,
// and closes with its parent.
func TestIsolatedAITerminalSharesConnectionAndKeepsFocus(t *testing.T) {
	world, options := newSharingWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.shareConnections = shareConnectionsOn
	parent, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok {
		t.Fatal("missing parent session")
	}
	parent.term.integrated = true
	parent.term.reportedDirectory.Path = "/srv/app"
	state.ai.settings.terminalMode = aiTerminalIsolated
	parentWorkspace := state.deck.ActiveWorkspace()
	otherWorkspace, _, err := state.deck.Create("other")
	if err != nil {
		t.Fatal(err)
	}
	if !state.ActivatePane(parent.ID) {
		t.Fatal("could not return to the parent terminal")
	}

	workspaceBefore := state.deck.ActiveWorkspace()
	tabsBefore := len(state.deck.Workspaces(nil))

	child, err := state.aiExecSession(parent, true)
	if err != nil {
		t.Fatal(err)
	}
	if child.ID == parent.ID || child.aiParentID != parent.ID {
		t.Fatalf("child = %+v, want an assistant terminal of session %d", child, parent.ID)
	}
	if child.Title != "AI · "+parent.Title || !child.customTitle {
		t.Fatalf("child title = %q custom=%v, want AI prefix", child.Title, child.customTitle)
	}
	if child.startDirectory != "/srv/app" && child.localDirectory != "/srv/app" {
		t.Fatalf("child start directory = %q/%q, want /srv/app", child.startDirectory, child.localDirectory)
	}
	if state.deck.ActiveWorkspace() == workspaceBefore || state.activeSessionID != child.ID {
		t.Fatalf("visible AI terminal did not follow the view: workspace=%v session=%d, want %d", state.deck.ActiveWorkspace(), state.activeSessionID, child.ID)
	}
	if state.activeSection != sectionTerminal {
		t.Fatalf("active section = %v, want terminal", state.activeSection)
	}
	if len(state.workspaceTabs) != tabsBefore+1 {
		t.Fatalf("tabs = %d, want %d", len(state.workspaceTabs), tabsBefore+1)
	}
	ordered := state.deck.Workspaces(nil)
	if len(ordered) != 3 || ordered[0].ID != parentWorkspace || ordered[2].ID != otherWorkspace {
		t.Fatalf("workspace order = %+v, want parent, AI terminal, other", ordered)
	}
	if childWorkspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(child.ID)); !ok || ordered[1].ID != childWorkspace {
		t.Fatalf("AI terminal workspace = %v, want it directly after the parent", ordered)
	}
	if len(world.conns) != 1 || len(world.shared) != 1 {
		t.Fatalf("dials=%d shared=%d, want one shared connection", len(world.conns), len(world.shared))
	}

	pumpUntil(t, state, "the AI terminal shell", func() bool {
		shared := world.shared[0]
		shared.mu.Lock()
		opened := len(shared.shells) > 0
		shared.mu.Unlock()
		return opened
	})
	shared := world.shared[0]
	// A fake shell becomes live once it has spoken, as a real shell does when
	// its prompt arrives.
	shared.shell(t).say("\x1b[0m")
	state.Wake()
	pumpUntil(t, state, "the AI terminal to go live", func() bool {
		session, ok := state.sessionByIDPointer(child.ID)
		return ok && session.term != nil && session.term.shell != nil && session.term.live
	})
	shared.mu.Lock()
	configs := append([]sshconn.ShellConfig(nil), shared.configs...)
	shared.mu.Unlock()
	if len(configs) == 0 || !configs[len(configs)-1].PrivateHistory {
		t.Fatalf("AI terminal shell config = %+v, want PrivateHistory", configs)
	}

	again, err := state.aiExecSession(parent)
	if err != nil || again.ID != child.ID {
		t.Fatalf("second call = %+v, %v; want the same assistant terminal", again, err)
	}

	// The assistant terminal is transient: saving must not persist its tab.
	saved := state.snapshot()
	for _, session := range saved.Sessions {
		if session.Label == child.Title {
			t.Fatalf("saved sessions kept the assistant terminal: %+v", saved.Sessions)
		}
	}

	state.closeSession(parent.ID)
	if _, ok := state.sessionByIDPointer(parent.ID); ok {
		t.Fatal("parent session survived closeSession")
	}
	if _, ok := state.sessionByIDPointer(child.ID); ok {
		t.Fatal("assistant terminal survived its parent's closeSession")
	}
}

// TestAITerminalModeSettingPersists checks the stored setting and its default.
func TestAITerminalModeSettingPersists(t *testing.T) {
	options := freshOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	state := newTestState(t, options)
	if state.ai.settings.terminalMode != aiTerminalCurrent {
		t.Fatalf("default mode = %v, want current terminal", state.ai.settings.terminalMode)
	}
	if !state.aiPut("ai.terminal", "isolated") {
		t.Fatalf("aiPut failed: %q", state.ai.cfg.notice)
	}
	state.reloadAI()
	if state.ai.settings.terminalMode != aiTerminalIsolated {
		t.Fatalf("reloaded mode = %v, want isolated", state.ai.settings.terminalMode)
	}
	if aiTerminalModeFromString("bogus") != aiTerminalCurrent {
		t.Fatal("unknown saved mode did not fall back to current terminal")
	}
}

// TestIsolatedAITerminalExecRoutesToChild checks terminal_exec runs in the
// paired assistant terminal and leaves the user's shell untouched.
func TestIsolatedAITerminalExecRoutesToChild(t *testing.T) {
	world, options := newSharingWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.shareConnections = shareConnectionsOn
	state.ai.settings.terminalMode = aiTerminalIsolated
	parent, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok {
		t.Fatal("missing parent session")
	}
	parent.term.integrated = true
	parentShell := world.conns[0].shell(t)
	child, err := state.aiExecSession(parent)
	if err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, state, "the AI terminal shell", func() bool {
		shared := world.shared[0]
		shared.mu.Lock()
		opened := len(shared.shells) > 0
		shared.mu.Unlock()
		return opened
	})
	shared := world.shared[0]
	childShell := shared.shell(t)
	childShell.say("\x1b[0m")
	state.Wake()
	pumpUntil(t, state, "the AI terminal to go live", func() bool {
		session, ok := state.sessionByIDPointer(child.ID)
		return ok && session.term != nil && session.term.shell != nil && session.term.live
	})
	childSession, _ := state.sessionByIDPointer(child.ID)
	childSession.term.integrated = false
	childSession.term.folderIntegrationSeen = true
	childSession.term.promptStarted = true
	childSession.term.promptReady = true
	zshEchoShell(childShell)

	type outcome struct {
		result gate.ExecResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := state.ai.backend.Exec(context.Background(), aiExecArgsForTest("echo hi"))
		done <- outcome{result, err}
	}()
	var got outcome
	pumpUntil(t, state, "the assistant command in the AI terminal", func() bool {
		select {
		case got = <-done:
			return true
		case <-time.After(2 * time.Millisecond):
			return false
		}
	})
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.result.Output != "out" || got.result.ExitCode != 0 {
		t.Fatalf("result = %+v, want output out and code 0", got.result)
	}
	parentShell.mu.Lock()
	parentInput := string(parentShell.input)
	parentShell.mu.Unlock()
	if parentInput != "" {
		t.Fatalf("user terminal received assistant input: %q", parentInput)
	}
	childShell.mu.Lock()
	childInput := string(childShell.input)
	childShell.mu.Unlock()
	if !strings.Contains(childInput, "echo hi") || !strings.Contains(childInput, "GOPAI_") {
		t.Fatalf("AI terminal did not receive the wrapped command: %q", childInput)
	}
}

func aiExecArgsForTest(command string) tools.TerminalExecArgs {
	return tools.TerminalExecArgs{Command: command, TimeoutSeconds: 5}
}

// TestIsolatedModeFallsBackWithoutShellIntegration keeps a shell whose
// integration is unavailable on the current terminal instead of opening a
// terminal whose history isolation could not be installed.
func TestIsolatedModeFallsBackWithoutShellIntegration(t *testing.T) {
	world, options := newSharingWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	world.connectFirst(t, state)
	parent, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok {
		t.Fatal("missing parent session")
	}
	parent.term.integrated = false
	state.ai.settings.terminalMode = aiTerminalIsolated
	tabsBefore := len(state.deck.Workspaces(nil))
	target, err := state.aiExecSession(parent, true)
	if err != nil {
		t.Fatal(err)
	}
	if target.ID != parent.ID {
		t.Fatalf("target = %d, want the current terminal %d when integration is off", target.ID, parent.ID)
	}
	if len(state.deck.Workspaces(nil)) != tabsBefore {
		t.Fatal("fallback opened an assistant terminal")
	}
}
