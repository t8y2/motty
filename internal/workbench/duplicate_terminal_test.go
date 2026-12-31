package workbench

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/vivaui/viva/gfx"
	"motty/internal/muxsession"
	"motty/internal/sshconn"
)

// A background OpenShell can finish before the copy returns. Hold its
// reply until the test has observed or changed the pending tab.
func (world *sharingWorld) holdShell(t *testing.T) func() {
	hold := make(chan struct{})
	world.lentShellHold = hold
	// A synchronous OpenShell would block the test before it can release
	// the reply. Fail locally instead of waiting for the package timeout.
	var once sync.Once
	timer := time.AfterFunc(waitBudget(), func() {
		once.Do(func() {
			t.Error("timed out waiting for the test to release the borrowed shell")
			close(hold)
		})
	})
	release := func() {
		timer.Stop()
		once.Do(func() { close(hold) })
	}
	t.Cleanup(release)
	return release
}

// TestCopyProgress checks explicit shared copies and ordinary tab copies.
func TestCopyProgress(t *testing.T) {
	world, options := newSharingWorld(t)
	var now time.Duration
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.hosts[0].ShareTabs = true
	world.connectFirst(t, state)
	source := state.deck.ActiveWorkspace()
	session, _ := state.tabSessionForWorkspace(source)
	release := world.holdShell(t)
	state.duplicateTerminalSession(session)
	copied, _ := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if copied == session || !copied.shared || copied.term.shell != nil {
		t.Fatal("expected a borrowed connection awaiting its shell")
	}
	if !state.showsProgress(copied) {
		t.Error("shared terminal copy hid progress before the shell opened")
	}
	now += time.Second
	release()
	waitUntil(t, state, "borrowed shell", func() bool { return copied.term.shell != nil })
	if state.showsProgress(copied) {
		t.Error("silent shared terminal displayed the connection page")
	}
	release = world.holdShell(t)
	if !state.duplicateTab(source) {
		t.Fatal("could not duplicate the tab")
	}
	reused, _ := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !reused.shared {
		t.Fatal("expected automatic connection reuse")
	}
	if reused.term.shell != nil || !state.showsProgress(reused) {
		t.Fatal("automatically shared tab should show progress while opening its shell")
	}
	release()
	waitUntil(t, state, "shared tab shell", func() bool { return reused.term.shell != nil })
	if state.showsProgress(reused) {
		t.Error("silent automatically shared tab displayed the connection page")
	}
	world.refuse = true
	if !state.duplicateTab(source) || len(world.conns) != 2 {
		t.Fatal("expected a fresh dial")
	}
	fresh, _ := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !state.showsProgress(fresh) {
		t.Error("fresh dial did not display the connection page")
	}
}

// TestDuplicateTerminalTab checks the default gesture, policy gates and strict reuse.
func TestDuplicateTerminalTab(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source := state.deck.ActiveWorkspace()
	session, ok := state.tabSessionForWorkspace(source)
	if !ok {
		t.Fatal("missing source")
	}
	if state.tabDoubleClick != tabDoubleClickTerminal || tabDoubleClickFromString("") != tabDoubleClickTerminal || tabDoubleClickFromString("rename") != tabDoubleClickRename {
		t.Fatal("unexpected double-click default or saved choice")
	}
	session.host.ShareTabs = false
	state.shareConnections = shareConnectionsOff
	state.duplicateTerminalSession(session)
	if state.status != state.messages.ConnShareDisabled || len(state.workspaceTabs) != 1 || len(world.shared) != 0 || len(world.conns) != 1 {
		t.Fatalf("disabled copy: status=%q tabs=%d shares=%d dials=%d", state.status, len(state.workspaceTabs), len(world.shared), len(world.conns))
	}
	state.shareConnections = shareConnectionsOn
	// Explicit copies work even when ordinary tabs must dial independently (#3605).
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: hitTabList.At(int(source))})
	if len(state.workspaceTabs) != 2 || state.workspaceTabs[0].ID != source || state.deck.ActiveWorkspace() == source || len(world.shared) != 1 || len(world.conns) != 1 {
		t.Fatalf("tabs=%d shared=%d dials=%d", len(state.workspaceTabs), len(world.shared), len(world.conns))
	}
	world.refuse = true
	session, _ = state.tabSessionForWorkspace(source)
	state.duplicateTerminalSession(session)
	if len(world.conns) != 1 || len(state.workspaceTabs) != 2 {
		t.Fatal("failed Share opened an independent tab")
	}
	world.refuse = false
	world.slowShells = true
	world.lentShellErr = &ssh.OpenChannelError{Reason: ssh.ResourceShortage}
	session, _ = state.tabSessionForWorkspace(source)
	state.duplicateTerminalSession(session)
	waitUntil(t, state, "failed duplicate cleanup", func() bool { return len(state.workspaceTabs) == 2 })
	if len(world.shared) != 2 || len(world.conns) != 1 || len(state.workspaceTabs) != 2 {
		t.Fatalf("unexpected fallback: tabs=%d shared=%d dials=%d", len(state.workspaceTabs), len(world.shared), len(world.conns))
	}
	if !state.duplicateTab(source) || len(world.conns) != 2 || len(world.shared) != 2 {
		t.Fatalf("ordinary tab copy: dials=%d shares=%d", len(world.conns), len(world.shared))
	}
}

// TestDuplicateTerminalUnsupportedSessions rejects sessions without a reusable terminal.
func TestDuplicateTerminalUnsupportedSessions(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	session, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok {
		t.Fatal("missing source")
	}
	host := session.host
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
		terminal hostTerminal
		command  string
		muxName  string
		muxKind  muxsession.Kind
		share    bool
		want     string
	}{
		{name: "serial", protocol: protocolSerial, want: state.messages.ConnDuplicateUnsupported},
		{name: "desktop", protocol: protocolRDP, want: state.messages.ConnDuplicateUnsupported},
		{name: "telnet", protocol: protocolTelnet, want: state.messages.ConnDuplicateUnsupported},
		{name: "mosh", terminal: terminalMosh, want: state.messages.ConnDuplicateBootUnsupported},
		{name: "et with sharing", terminal: terminalET, share: true, want: state.messages.ConnDuplicateBootUnsupported},
		{name: "container", command: "docker exec -it app sh", share: true, want: state.messages.ConnDuplicateCommandUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session.host = host
			session.host.Protocol, session.host.Terminal, session.host.ShareTabs = tc.protocol, tc.terminal, tc.share
			session.containerCommand, session.muxName, session.muxKind = tc.command, tc.muxName, tc.muxKind
			state.duplicateTerminalSession(session)
			if state.status != tc.want || len(state.workspaceTabs) != 1 || len(world.conns) != 1 || len(world.shared) != 0 {
				t.Fatalf("status=%q tabs=%d dials=%d shares=%d", state.status, len(state.workspaceTabs), len(world.conns), len(world.shared))
			}
		})
	}
	session.host = host
	session.containerCommand, session.muxName, session.muxKind = "", "", muxsession.Tmux
	session.host.Protocol, session.host.Address = protocolWSL, ""
	if !hasTerminalSource(session) || state.focusedShortcutTerminal(gfx.ID{}) != session {
		t.Fatal("default WSL was not recognized as a terminal")
	}
}

// TestDuplicateTerminalOfAMultiplexerTab copies a tab the multiplexer panel
// opened, named or not, as a plain shell on its host, over the connection of
// the tab it was opened on.
func TestDuplicateTerminalOfAMultiplexerTab(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind muxsession.Kind
		mux  string
	}{
		{name: "tmux", kind: muxsession.Tmux, mux: "work"},
		{name: "unnamed zellij", kind: muxsession.Zellij},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newSharingWorld(t)
			state := newTestState(t, options)
			world.connectFirst(t, state)
			source, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
			if !ok {
				t.Fatal("missing source")
			}
			sourceID := source.ID
			state.openMuxTab(source, tc.kind, tc.mux, false)
			muxWorkspace := state.deck.ActiveWorkspace()
			tab, ok := state.tabSessionForWorkspace(muxWorkspace)
			if !ok || tab.ID == sourceID || !tab.commandSeesHostFiles || len(world.shared) != 1 {
				t.Fatalf("the panel did not open its tab: status=%q shares=%d", state.status, len(world.shared))
			}
			state.duplicateTerminalSession(tab)
			copied, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
			if !ok || copied.ID == tab.ID || len(state.workspaceTabs) != 3 {
				t.Fatalf("no copy: status=%q tabs=%d", state.status, len(state.workspaceTabs))
			}
			if len(world.conns) != 1 || len(world.shared) != 2 {
				t.Fatalf("the copy did not borrow the source tab's connection: dials=%d shares=%d", len(world.conns), len(world.shared))
			}
			if copied.containerCommand != "" || copied.muxName != "" || copied.muxSource != 0 || copied.commandSeesHostFiles {
				t.Fatalf("the copy is not a plain shell: command=%q mux=%q source=%d", copied.containerCommand, copied.muxName, copied.muxSource)
			}
			if index, _ := state.workspaceTab(state.deck.ActiveWorkspace()); index == 0 || state.workspaceTabs[index-1].ID != muxWorkspace {
				t.Fatal("the copy did not land after its source")
			}
		})
	}
}

// TestDuplicateTerminalOfANestedMultiplexerTab copies panel tabs opened from
// another panel tab and from a container tab, and one whose source tab has
// closed: each lends the connection it was opened on.
func TestDuplicateTerminalOfANestedMultiplexerTab(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok {
		t.Fatal("missing source")
	}
	sourceID := source.ID
	active := func() *Session {
		t.Helper()
		session, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
		if !ok {
			t.Fatal("no active tab")
		}
		return session
	}
	duplicate := func(what string, tab *Session) {
		t.Helper()
		tabs, shares := len(state.workspaceTabs), len(world.shared)
		state.duplicateTerminalSession(tab)
		copied := active()
		if len(state.workspaceTabs) != tabs+1 || len(world.conns) != 1 || len(world.shared) != shares+1 || copied.containerCommand != "" {
			t.Fatalf("%s: status=%q tabs=%d dials=%d shares=%d command=%q", what, state.status, len(state.workspaceTabs), len(world.conns), len(world.shared), copied.containerCommand)
		}
	}

	state.openMuxTab(source, muxsession.Tmux, "outer", false)
	outerID := active().ID
	state.openMuxTab(active(), muxsession.Zellij, "", false)
	inner := active()
	if inner.ID == outerID || !inner.commandSeesHostFiles {
		t.Fatalf("the panel did not open the nested tab: status=%q", state.status)
	}
	duplicate("nested", inner)

	source, _ = state.sessionByIDPointer(sourceID)
	if err := state.openCommandTab(source, "app", "docker exec -it app sh"); err != nil {
		t.Fatal(err)
	}
	state.openMuxTab(active(), muxsession.Tmux, "in-container", false)
	duplicate("opened from a container tab", active())

	// The tab the multiplexer tab was opened on closes; its transport lives
	// on in the tabs it lent to.
	state.closeSession(sourceID)
	outer, ok := state.sessionByIDPointer(outerID)
	if !ok {
		t.Fatal("closing the source closed the multiplexer tab")
	}
	duplicate("source closed", outer)
}

// TestDuplicateTerminalReconnectAndSplit checks that copies and splits retain distinct policies.
func TestDuplicateTerminalReconnectAndSplit(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source := state.deck.ActiveWorkspace()
	session, _ := state.tabSessionForWorkspace(source)
	session.host.ShareTabs = true
	state.renameSession(session, "Bastion target")
	session.customTitle = true
	session.term.reportedDirectory.Path = "/srv/app"
	state.duplicateTerminalSession(session)
	copied, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || copied.Title != "Bastion target" || !copied.customTitle || copied.startDirectory != "/srv/app" || copied.splitFrom != 0 {
		t.Fatalf("copy did not preserve title, directory or tab policy: %+v", copied)
	}
	state.disconnect(copied)
	copied.host.ShareTabs = false
	state.reconnect(copied)
	if len(world.conns) != 2 || len(world.shared) != 1 {
		t.Fatalf("copy reused a disabled connection: dials=%d shares=%d", len(world.conns), len(world.shared))
	}
	state.activateWorkspace(source)
	state.Click(hitPaneSplitHorizontal)
	split, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || split.splitFrom == 0 || len(world.shared) != 2 {
		t.Fatalf("split did not borrow its source: shares=%d", len(world.shared))
	}
	state.disconnect(split)
	state.reconnect(split)
	if split.splitFrom == 0 || len(world.conns) != 2 || len(world.shared) != 3 {
		t.Fatalf("split lost its source: dials=%d shares=%d", len(world.conns), len(world.shared))
	}
}

// TestFailedDuplicateRestoresOnlyItsOwnFocus checks synchronous and asynchronous cleanup.
func TestFailedDuplicateRestoresOnlyItsOwnFocus(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source := state.deck.ActiveWorkspace()
	session, _ := state.tabSessionForWorkspace(source)
	session.host.ShareTabs = true
	state.duplicateTerminalSession(session)
	other := state.deck.ActiveWorkspace()
	state.activateWorkspace(source)
	session, _ = state.tabSessionForWorkspace(source)
	world.refuse = true
	state.duplicateTerminalSession(session)
	if state.deck.ActiveWorkspace() != source || state.status != state.messages.ConnShareUnavailable {
		t.Fatalf("synchronous failure lost focus or message: workspace=%v status=%q", state.deck.ActiveWorkspace(), state.status)
	}
	world.refuse, world.slowShells = false, true
	world.lentShellErr = &ssh.OpenChannelError{Reason: ssh.ResourceShortage}
	session, _ = state.tabSessionForWorkspace(source)
	state.duplicateTerminalSession(session)
	waitUntil(t, state, "failed copy restores source", func() bool { return len(state.workspaceTabs) == 2 })
	if state.deck.ActiveWorkspace() != source || state.status != state.messages.ConnDuplicateRefused {
		t.Fatalf("asynchronous failure lost focus or message: workspace=%v status=%q", state.deck.ActiveWorkspace(), state.status)
	}
	session, _ = state.tabSessionForWorkspace(source)
	release := world.holdShell(t)
	state.duplicateTerminalSession(session)
	state.activateWorkspace(other)
	release()
	waitUntil(t, state, "failed background copy", func() bool { return len(state.workspaceTabs) == 2 })
	if state.deck.ActiveWorkspace() != other {
		t.Fatalf("background failure changed focus to %v", state.deck.ActiveWorkspace())
	}
	session, _ = state.tabSessionForWorkspace(source)
	release = world.holdShell(t)
	state.duplicateTerminalSession(session)
	locked := state.deck.ActiveWorkspace()
	if err := state.deck.SetLocked(locked, true); err != nil {
		t.Fatal(err)
	}
	release()
	waitUntil(t, state, "locked failed copy", func() bool {
		copy, ok := state.tabSessionForWorkspace(locked)
		return ok && !copy.duplicatePending
	})
	lockedCopy, _ := state.tabSessionForWorkspace(locked)
	if !state.deck.Locked(locked) || len(state.workspaceTabs) != 3 || state.deck.ActiveWorkspace() != other ||
		lockedCopy.conn != nil || !lockedCopy.disconnected || lockedCopy.reconnectPending {
		t.Fatal("failed copy did not preserve the locked tab and original focus")
	}
	reportDuplicateFailure(state, fmt.Errorf("wrapped: %w", sshconn.ErrNotShareable))
	if state.status != state.messages.ConnShareUnavailable {
		t.Fatalf("unexpected unavailable message: %q", state.status)
	}
}

// TestDuplicateTerminalKeepsOriginalAccountAfterHostEdit checks that a copy of
// a live terminal stays on the authorization the source holds when the saved
// account has been edited for the next dial, and that the copy's own reconnect
// follows the edit.
func TestDuplicateTerminalKeepsOriginalAccountAfterHostEdit(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || source.Address == "" || source.host.User == "other" {
		t.Fatalf("unexpected source session: %+v", source)
	}
	original, dialed := source.Address, source.dialedTarget
	edited := state.hosts[0]
	edited.User = "other"
	state.replaceHost(0, state.hosts[0], edited)
	if source.host.User != "other" || source.Address != original {
		t.Fatalf("edit reached the live transport: user=%q address=%q", source.host.User, source.Address)
	}
	state.duplicateTerminalSession(source)
	copied, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || copied.ID == source.ID {
		t.Fatalf("no copy: status=%q tabs=%d", state.status, len(state.workspaceTabs))
	}
	if len(world.conns) != 1 || len(world.shared) != 1 || !copied.shared || copied.conn == nil {
		t.Fatalf("copy did not borrow the source transport: status=%q dials=%d shares=%d", state.status, len(world.conns), len(world.shared))
	}
	if copied.Address != original || copied.dialedTarget != dialed || copied.host.User != "other" {
		t.Fatalf("copy authorization: address=%q dialed=%+v host user=%q, want source transport %q %+v and edited host", copied.Address, copied.dialedTarget, copied.host.User, original, dialed)
	}
	if state.status == state.messages.ConnShareUnavailable {
		t.Fatalf("copy reported the connection unavailable: %q", state.status)
	}

	// The copy follows the edited host on its next dial, as the source does.
	state.disconnect(copied)
	state.reconnect(copied)
	if len(world.configs) != 2 || world.configs[1].User != "other" {
		t.Fatalf("reconnected copy did not dial the edited account: dials=%+v", world.configs)
	}
}

// TestSplitKeepsOriginalAccountAfterHostEdit checks that a split of a live
// terminal borrows its source's transport and dialed authorization after the
// saved host's account has been edited.
func TestSplitKeepsOriginalAccountAfterHostEdit(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || source.Address == "" || source.host.User == "other" {
		t.Fatalf("unexpected source session: %+v", source)
	}
	original, dialed, sourceID := source.Address, source.dialedTarget, source.ID
	edited := state.hosts[0]
	edited.User = "other"
	state.replaceHost(0, state.hosts[0], edited)
	state.Click(hitPaneSplitHorizontal)
	split, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || split.ID == sourceID || split.splitFrom != sourceID {
		t.Fatalf("split session: %+v", split)
	}
	if len(world.conns) != 1 || len(world.shared) != 1 || !split.shared || split.Address != original ||
		split.dialedTarget != dialed || split.host.User != "other" {
		t.Fatalf("split authorization: status=%q dials=%d shares=%d address=%q dialed=%+v host user=%q", state.status, len(world.conns), len(world.shared), split.Address, split.dialedTarget, split.host.User)
	}
}

// TestDuplicateTabDialsEditedAccount checks that a tab copy still asks for a
// new connection to the edited account instead of borrowing the old transport.
func TestDuplicateTabDialsEditedAccount(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	edited := state.hosts[0]
	edited.User = "other"
	state.replaceHost(0, state.hosts[0], edited)
	if !state.duplicateTab(state.deck.ActiveWorkspace()) {
		t.Fatal("could not duplicate the tab")
	}
	if len(world.conns) != 2 || world.configs[1].User != "other" || len(world.shared) != 0 {
		t.Fatalf("tab copy reused the old authorization: dials=%d configs=%+v shares=%d", len(world.conns), world.configs, len(world.shared))
	}
}

// TestDuplicateTerminalKeepsOriginalCredentialAfterIdentityEdit checks that
// switching the host to another saved identity leaves the live terminal's
// authorization on its copy; the copy follows the new identity on reconnect.
func TestDuplicateTerminalKeepsOriginalCredentialAfterIdentityEdit(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.credentials = []credential{
		{ID: "cred_one", Name: "one", User: "deploy"},
		{ID: "cred_two", Name: "two", User: "other"},
	}
	state.hosts[0].Credential, state.hosts[0].User = "cred_one", ""
	world.connectFirst(t, state)
	source, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || source.dialedHostCredential != "cred_one" || len(world.configs) != 1 || world.configs[0].User != "deploy" {
		t.Fatalf("source did not dial the first identity: %+v dials=%+v", source, world.configs)
	}
	original := source.Address
	edited := state.hosts[0]
	edited.Credential = "cred_two"
	state.replaceHost(0, state.hosts[0], edited)
	state.duplicateTerminalSession(source)
	copied, ok := state.tabSessionForWorkspace(state.deck.ActiveWorkspace())
	if !ok || copied.ID == source.ID {
		t.Fatalf("no copy: status=%q tabs=%d", state.status, len(state.workspaceTabs))
	}
	if len(world.conns) != 1 || len(world.shared) != 1 || !copied.shared || copied.dialedHostCredential != "cred_one" ||
		copied.Address != original || copied.host.Credential != "cred_two" {
		t.Fatalf("copy authorization: status=%q dials=%d shares=%d credential=%q address=%q host=%q", state.status, len(world.conns), len(world.shared), copied.dialedHostCredential, copied.Address, copied.host.Credential)
	}
	state.disconnect(copied)
	state.reconnect(copied)
	if len(world.configs) != 2 || world.configs[1].User != "other" {
		t.Fatalf("reconnected copy did not dial the edited identity: dials=%+v", world.configs)
	}
}
