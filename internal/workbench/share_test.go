package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// lender is a fake connection that can lend itself, as the real one does.
type lender struct {
	*fakeConn
	world *sharingWorld
}

func (l *lender) Share(func()) (Connection, error) {
	l.fakeConn.mu.Lock()
	connected := l.fakeConn.status.Phase == sshconn.PhaseConnected
	l.fakeConn.mu.Unlock()
	if !connected || l.world.refuse {
		return nil, sshconn.ErrNotShareable
	}
	child := &fakeConn{greeting: l.world.greeting, shellHold: l.world.shellHold}
	l.fakeConn.mu.Lock()
	generation, fingerprint := l.fakeConn.status.ConnectionGeneration, l.fakeConn.status.HostKey.Fingerprint
	l.fakeConn.mu.Unlock()
	child.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ConnectionGeneration = generation
		status.HostKey.Fingerprint = fingerprint
	})
	l.world.shared = append(l.world.shared, child)
	lent := &lender{fakeConn: child, world: l.world}
	if l.world.slowShells {
		return &slowLender{lender: lent}, nil
	}
	return lent, nil
}

// slowLender is a lent connection whose shell opens on the network's time, as
// a real one does.
type slowLender struct{ *lender }

func (*slowLender) opensShellSlowly() bool { return true }

type sharingWorld struct {
	*world
	shared []*fakeConn
	refuse bool
	// slowShells lends connections whose shells open in the background, so a
	// test can hold the request there.
	slowShells bool
	// greeting is what the shells of lent connections print as they open.
	greeting string
	// shellHold, when set, holds the shell requests of lent connections until
	// it is closed. With slowShells, the tab is made while its shell opens.
	shellHold chan struct{}
}

// newSharingWorld dials connections that can be shared.
func newSharingWorld(t testing.TB) (*sharingWorld, Options) {
	t.Helper()
	known, options := newWorld(t)
	sharing := &sharingWorld{world: known}
	options.Dial = func(config sshconn.Config) Connection {
		fake := &fakeConn{}
		known.configs = append(known.configs, config)
		known.conns = append(known.conns, fake)
		return &lender{fakeConn: fake, world: sharing}
	}
	return sharing, options
}

func (world *sharingWorld) connectFirst(t testing.TB, state *State) *fakeConn {
	t.Helper()
	openHost(state)
	if len(world.conns) != 1 {
		t.Fatalf("dials = %d", len(world.conns))
	}
	fake := world.conns[0]
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.ConnectionGeneration = uint64(len(world.conns))
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()
	return fake
}

func TestASplitOfAConnectedHostSharesItsConnectionInsteadOfDialing(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	first := world.connectFirst(t, state)

	state.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 1 || len(world.shared) != 1 {
		t.Fatalf("dials %d, shares %d: want the one dial and one share", len(world.conns), len(world.shared))
	}
	split, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !split.shared || split.phase != sshconn.PhaseConnected {
		t.Fatalf("split session = %+v", split)
	}
	if len(world.shared[0].shells) != 1 {
		t.Fatalf("the shared tab opened %d shells, want its own", len(world.shared[0].shells))
	}
	if len(first.shells) != 1 {
		t.Fatalf("the first tab has %d shells", len(first.shells))
	}
	if text := split.term.screen.Text(); strings.Contains(text, "connection") {
		t.Fatalf("sharing is announced in the terminal: %q", text)
	}
}

// A new tab of a host another tab is connected to dials its own transport. A
// bastion binds every channel of a transport to the asset picked on it, so a
// borrowed one would skip the menu and land on that tab's asset (#2164).
func TestANewTabOnAConnectedHostDialsItsOwnConnection(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)

	state.Click(hitNewTab)
	clickPickerRow(t, state, state.hosts[0].Label)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d: a new tab must have its own connection", len(world.conns), len(world.shared))
	}
	if len(state.sessions) != 2 || state.sessions[1].shared {
		t.Fatalf("sessions = %+v", state.sessions)
	}
}

// A split borrows the transport of the pane it repeats, not the one another tab
// of the same host dialed: that other tab may sit on a different bastion asset.
func TestASplitBorrowsThePaneItRepeatsNotAnotherTabs(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)

	state.Click(hitNewTab)
	clickPickerRow(t, state, state.hosts[0].Label)
	second := world.conns[1]
	second.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.ConnectionGeneration = 2
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d before the split", len(world.conns), len(world.shared))
	}
	ownerID := state.activeSessionID

	state.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 2 || len(world.shared) != 1 {
		t.Fatalf("dials %d, shares %d: the split must borrow the tab it repeats", len(world.conns), len(world.shared))
	}
	split, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || split.sharedFrom != ownerID {
		t.Fatalf("split borrowed from %d, want the pane it split from (%d)", split.sharedFrom, ownerID)
	}
}

// sudoLender is a lending connection whose session turned the tools' sudo
// switch on, so a container shell can borrow that authorization.
type sudoLender struct{ *lender }

func (*sudoLender) RunSudoCommand(context.Context, string, string, int) ([]byte, error) {
	return nil, nil
}

// TestContainerTabSharesOnlyItsSourceAndOpensIndependentPTY checks the tab
// borrows only its source's transport and starts the container command as the
// login user when no sudo authorization exists.
func TestContainerTabSharesOnlyItsSourceAndOpensIndependentPTY(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no active source session")
	}
	source.term.live = true
	const command = "docker exec -it 0f1e2d3c4b5a /bin/sh"
	if err := state.openContainerTab(source.ID, "web", command); err != nil {
		t.Fatal(err)
	}
	if len(world.conns) != 1 || len(world.shared) != 1 || len(state.sessions) != 2 {
		t.Fatalf("dials=%d shares=%d tabs=%d", len(world.conns), len(world.shared), len(state.sessions))
	}
	newTab := &state.sessions[1]
	if !newTab.shared || newTab.ID == source.ID || state.activeSessionID != newTab.ID || newTab.term == source.term ||
		len(world.shared[0].configs) != 1 || world.shared[0].configs[0].Command != command || len(original.configs) != 1 || original.configs[0].Command != "" {
		t.Fatalf("container tab=%+v shared configs=%+v original configs=%+v", newTab, world.shared[0].configs, original.configs)
	}
	if config := world.shared[0].configs[0]; config.Sudo || config.SudoPassword != "" {
		t.Fatalf("a terminal without an authorization started privileged: %+v", config)
	}
	if newTab.Title != "Production · web" || len(state.deck.Workspaces(nil)) != 2 || state.tabOptions[1].Label != newTab.Title {
		t.Fatalf("container tab has no distinct target label: title=%q tabs=%+v", newTab.Title, state.tabOptions)
	}
	if state.canReconnect(newTab) {
		t.Fatal("command tab must not silently redial its source as a normal host")
	}
}

func TestContainerTabStartsUnderTheSudoTheToolsAlreadyHave(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	original := world.connectFirst(t, state)
	source, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no active source session")
	}
	source.term.live = true
	lending, ok := source.conn.(*lender)
	if !ok {
		t.Fatalf("the source is not a lending connection: %T", source.conn)
	}
	source.conn = &sudoLender{lender: lending}
	source.sudoCommands, source.sudoPassword = true, "secret"
	sourceID := source.ID
	const command = "docker exec -it 0f1e2d3c4b5a sh"
	if err := state.openContainerTab(sourceID, "web", command); err != nil {
		t.Fatal(err)
	}
	if len(world.shared) != 1 || len(world.shared[0].configs) != 1 || len(original.configs) != 1 {
		t.Fatalf("shared=%d shared shells=%+v original shells=%+v", len(world.shared), world.shared, original.configs)
	}
	config := world.shared[0].configs[0]
	if config.Command != command || !config.Sudo || config.SudoPassword != "secret" {
		t.Fatalf("the container terminal did not borrow the authorization: %+v", config)
	}
	if tab := &state.sessions[1]; tab.containerSudo || tab.containerSudoPassword != "" {
		t.Fatalf("the tab kept the privilege after its shell started: %+v", tab)
	}
	checked, ok := state.sessionByIDPointer(sourceID)
	if !ok || !checked.sudoCommands || checked.sudoPassword != "secret" {
		t.Fatal("starting the tab changed the source's authorization")
	}
}

func TestContainerTabDoesNotDialAgainWhenSharingIsRefused(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	source := state.activeSessionID
	state.sessions[0].term.live = true
	world.refuse = true
	if err := state.openContainerTab(source, "web", "docker exec -it 0f1e2d3c4b5a /bin/sh"); err == nil {
		t.Fatal("a refused share silently connected again")
	}
	if len(world.conns) != 1 || len(world.shared) != 0 || len(state.sessions) != 1 || state.activeSessionID != source {
		t.Fatalf("dials=%d shares=%d tabs=%d active=%d", len(world.conns), len(world.shared), len(state.sessions), state.activeSessionID)
	}
}

func TestContainerTabDoesNotReconnectAsAnOrdinarySSHHost(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.sessions[0].term.live = true
	if err := state.openContainerTab(state.activeSessionID, "web", "docker exec -it 0f1e2d3c4b5a /bin/sh"); err != nil {
		t.Fatal(err)
	}
	tab := &state.sessions[1]
	state.connectionReconnect = reconnectForever
	state.updateReconnect(tab, sshconn.Status{Phase: sshconn.PhaseClosed, Err: sshconn.ErrDisconnected})
	if tab.reconnectPending || state.reconnectWaiters != 0 || len(world.conns) != 1 {
		t.Fatalf("container tab scheduled another login: pending=%v waiters=%d dials=%d", tab.reconnectPending, state.reconnectWaiters, len(world.conns))
	}
}

func TestContainerTabIsNotSavedOrRestoredAsAnOrdinaryHost(t *testing.T) {
	world, options := newSharingWorld(t)
	first := newTestState(t, options)
	world.connectFirst(t, first)
	source := first.activeSessionID
	first.sessions[0].term.live = true
	if err := first.openContainerTab(source, "web", "docker exec -it 0f1e2d3c4b5a sh"); err != nil {
		t.Fatal(err)
	}
	saved := first.snapshot()
	if len(saved.Sessions) != 1 || saved.Deck == nil || len(saved.Deck.Workspaces) != 1 {
		t.Fatalf("command tab persisted: sessions=%d workspaces=%+v", len(saved.Sessions), saved.Deck)
	}
	second := newTestState(t, options)
	if len(second.sessions) != 1 || second.sessions[0].ID == 0 || second.sessions[0].containerCommand != "" ||
		len(second.deck.Workspaces(nil)) != 1 || second.activeSessionID != second.sessions[0].ID {
		t.Fatalf("restored a command tab as an ordinary host: sessions=%+v workspaces=%+v", second.sessions, second.deck.Workspaces(nil))
	}
}

func TestLoneContainerTabRestoresNeitherHostNorEmptyWorkspace(t *testing.T) {
	world, options := newSharingWorld(t)
	first := newTestState(t, options)
	world.connectFirst(t, first)
	source := first.activeSessionID
	first.sessions[0].term.live = true
	if err := first.openContainerTab(source, "web", "docker exec -it 0f1e2d3c4b5a sh"); err != nil {
		t.Fatal(err)
	}
	workspace, _, ok := first.deck.PaneForSession(layoutcore.SessionID(source))
	if !ok {
		t.Fatal("source has no workspace")
	}
	first.closeWorkspace(workspace)
	confirmRunningClose(first)
	saved := first.snapshot()
	if len(saved.Sessions) != 0 || saved.Deck == nil || len(saved.Deck.Workspaces) != 0 || saved.Deck.ActiveWorkspace != 0 {
		t.Fatalf("a command-only workspace persisted: sessions=%+v deck=%+v", saved.Sessions, saved.Deck)
	}
	restored := newTestState(t, options)
	if len(restored.sessions) != 0 || len(restored.deck.Workspaces(nil)) != 0 {
		t.Fatalf("command-only workspace restored an empty or ordinary host tab: %+v", restored.sessions)
	}
}

func TestEndedContainerTabCannotInterceptOpeningItsOriginalHost(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	sourceID, host := state.activeSessionID, state.sessions[0].host
	state.sessions[0].term.live = true
	if err := state.openContainerTab(sourceID, "web", "docker exec -it 0f1e2d3c4b5a sh"); err != nil {
		t.Fatal(err)
	}
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sourceID))
	if !ok {
		t.Fatal("source tab lost its workspace")
	}
	state.closeWorkspace(workspace)
	confirmRunningClose(state)
	if len(state.sessions) != 1 || state.sessions[0].containerCommand == "" {
		t.Fatalf("command tab did not remain after closing source: %+v", state.sessions)
	}
	opened := state.openHostSession(host)
	if opened == nil || opened.containerCommand != "" || opened.ID == state.sessions[0].ID || len(state.sessions) != 2 {
		t.Fatalf("ordinary host reused command tab: opened=%+v dials=%d tabs=%d", opened, len(world.conns), len(state.sessions))
	}
}

func TestContainerTabDoesNotAssumePOSIXShellOnWindowsSSHHost(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.sessions[0].term.live = true
	state.sessions[0].host.System = sshconn.SystemWindows
	if err := state.openContainerTab(state.activeSessionID, "web", "docker exec -it 0f1e2d3c4b5a sh"); err == nil {
		t.Fatal("Windows SSH host accepted an unverified POSIX command tab")
	}
	if len(state.sessions) != 1 || len(world.shared) != 0 {
		t.Fatalf("Windows host opened an unsupported tab: tabs=%d shares=%d", len(state.sessions), len(world.shared))
	}
}

func TestAChangedEffectiveProxyPolicyNeverSharesTheOldConnection(t *testing.T) {
	tests := []struct {
		name        string
		initialHost *outboundProxy
		initial     outboundProxy
		nextHost    *outboundProxy
		next        outboundProxy
	}{
		{
			name:     "proxied to direct",
			initial:  outboundProxy{kind: sshconn.ProxySOCKS5, address: "global.proxy:1080"},
			nextHost: &outboundProxy{},
		},
		{
			name:        "direct to dedicated",
			initialHost: &outboundProxy{},
			nextHost:    &outboundProxy{kind: sshconn.ProxyHTTPConnect, address: "host.proxy:3128"},
		},
		{
			name:    "inherited global proxy changed",
			initial: outboundProxy{kind: sshconn.ProxySOCKS5, address: "first.proxy:1080"},
			next:    outboundProxy{kind: sshconn.ProxySOCKS5, address: "second.proxy:1080"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			world, options := newSharingWorld(t)
			state := newTestState(t, options)
			state.proxy = test.initial
			state.hosts[0].Proxy = cloneOutboundProxy(test.initialHost)
			world.connectFirst(t, state)

			state.proxy = test.next
			state.hosts[0].Proxy = cloneOutboundProxy(test.nextHost)
			// Host editing updates open tabs for future reconnects, but it cannot
			// change the transport their live connection already established.
			state.sessions[0].host = state.hosts[0]
			state.Click(hitPaneSplitHorizontal)
			if len(world.conns) != 2 || len(world.shared) != 0 {
				t.Fatalf("dials=%d shares=%d: the split borrowed a transport dialed under another proxy policy", len(world.conns), len(world.shared))
			}
		})
	}
}

func TestAnotherHostIsDialedNotShared(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)

	state.Click(hitHosts)
	state.Click(hitHostList.At(2)) // Staging
	openHost(state)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d: a different host must be its own connection", len(world.conns), len(world.shared))
	}
}

// Several saved hosts can name one bastion account, each standing for the
// asset the user picks in the bastion's menu. A bastion binds the channels of
// one transport to the asset chosen on it, so lending the first host's
// connection to the second skips the menu and lands on the first asset, and the
// file panels of both follow whichever asset was chosen last (#1305).
func TestAnotherSavedHostAtTheSameAccountIsDialedNotShared(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)

	second := state.hosts[0]
	second.ID, second.CatalogID, second.Label = state.nextHostID, "host_bastion_second_asset", "Second asset"
	state.nextHostID++
	state.hosts = append(state.hosts, second)
	state.Click(hitHosts)
	state.selectedHostID = second.ID
	openHost(state)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d: another saved host must be its own connection", len(world.conns), len(world.shared))
	}
	opened, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || opened.HostID != second.ID || opened.shared {
		t.Fatalf("opened session = %+v", opened)
	}
}

func TestSharingCanBeTurnedOffAndTheChoiceIsKept(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	state.Click(hitSettings)
	state.Click(hitSettingsShareToggle)
	if state.shareConnections != shareConnectionsOff {
		t.Fatal("the setting did not change")
	}

	state.setActiveSection(sectionTerminal)
	state.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d: with sharing off a split dials", len(world.conns), len(world.shared))
	}

	again := newTestState(t, options)
	if again.shareConnections != shareConnectionsOff {
		t.Fatal("the setting was not saved")
	}
	again.Click(hitSettings)
	again.Click(hitSettingsShareToggle)
	if again.shareConnections != shareConnectionsOn || again.snapshot().ShareConnections != "on" {
		t.Fatal("turning it back on did not stick")
	}
}

func TestAConnectionThatIsNotConnectedYetIsNotLent(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	openHost(state) // still connecting
	state.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("dials %d, shares %d: a connection that is not up cannot be lent", len(world.conns), len(world.shared))
	}
}

func TestAServerThatRefusesAnotherShellOnASharedConnectionGetsASeparateOne(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)

	// The borrowed connection is full: its shell cannot be opened.
	state.Click(hitPaneSplitHorizontal)
	split, _ := state.sessionByIDPointer(state.activeSessionID)
	if !split.shared {
		t.Fatal("the split was not shared")
	}
	world.shared[0].mu.Lock()
	world.shared[0].shellErr = errors.New("ssh: rejected: administratively prohibited (open failed)")
	world.shared[0].mu.Unlock()
	split.term.shell = nil
	split.term.ended = false
	split.avoidShare = false
	state.openShell(split)

	if len(world.conns) != 2 {
		t.Fatalf("dials = %d, want a separate connection after the refusal", len(world.conns))
	}
	if split.shared || split.err != nil || split.term.ended {
		t.Fatalf("the tab did not recover: shared %t, err %v, ended %t", split.shared, split.err, split.term.ended)
	}
}

// A borrowed connection that neither accepts nor refuses the shell request is
// the case a bastion produces when it silently drops the channel: without a
// deadline the tab would stay on the connection page for as long as the
// connection lived, and only closing every tab would end the wait. The tab
// gets the connection timeout, then its own connection.
func TestASharedConnectionThatNeverAnswersItsShellGetsASeparateOne(t *testing.T) {
	world, options := newSharingWorld(t)
	world.slowShells = true
	state := newTestState(t, options)
	state.connectionTimeout = 20 * time.Millisecond
	world.connectFirst(t, state)

	state.Click(hitPaneSplitHorizontal)
	split, _ := state.sessionByIDPointer(state.activeSessionID)
	if !split.shared {
		t.Fatal("the split was not shared")
	}
	deadline := time.Now().Add(2 * time.Second)
	for split.term.shell == nil && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if split.term.shell == nil {
		t.Fatal("the split never opened a shell")
	}

	// The same borrowed connection now takes the request and leaves it there.
	hold := make(chan struct{})
	world.shared[0].mu.Lock()
	world.shared[0].shellHold = hold
	world.shared[0].mu.Unlock()
	split.term.shell = nil
	split.term.ended = false
	split.avoidShare = false
	state.openShell(split)

	deadline = time.Now().Add(2 * time.Second)
	for len(world.conns) < 2 && time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
	}
	if len(world.conns) != 2 {
		t.Fatal("the tab waited on the borrowed connection instead of dialing its own")
	}
	if split.shared {
		t.Fatal("the tab kept the borrowed connection")
	}

	// The borrowed connection may answer after all; that shell has no taker.
	close(hold)
	world.shared[0].mu.Lock()
	shells := append([]*fakeShell(nil), world.shared[0].shells...)
	world.shared[0].mu.Unlock()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		world.shared[0].mu.Lock()
		shells = append([]*fakeShell(nil), world.shared[0].shells...)
		world.shared[0].mu.Unlock()
		if len(shells) > 1 {
			shells[len(shells)-1].mu.Lock()
			closed := shells[len(shells)-1].closed
			shells[len(shells)-1].mu.Unlock()
			if closed {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the shell that arrived after the timeout was left open")
}

func TestClosingTheTabThatDialedLeavesTheSharedTabAlive(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	first := world.connectFirst(t, state)
	state.Click(hitPaneSplitHorizontal)
	shared := world.shared[0]
	firstID := state.sessions[0].ID
	state.closeSession(firstID)

	if first.canceled != 1 {
		t.Fatalf("the first connection was let go %d times", first.canceled)
	}
	if shared.canceled != 0 {
		t.Fatal("closing one tab let go of the other")
	}
	if len(state.sessions) != 1 || !state.sessions[0].shared {
		t.Fatalf("sessions = %+v", state.sessions)
	}
}

// A transport is opened for the authentication policy the host had at the
// dial: one opened with a key is not a password login. Editing the policy
// changes the next connection, not the live one, so a tab opened after the edit
// has to dial and be asked (and refused, if the server refuses that method)
// instead of borrowing the transport its earlier tab still holds (#1258).
func TestAnAccountIsSharedOnlyBetweenTheSameAuthentication(t *testing.T) {
	tests := []struct {
		name             string
		first, second    string
		wantShares       bool
		wantSecondMethod sshconn.AuthMethods
	}{
		{"the same key policy", "key", "key", true, 0},
		{"the same password policy", "password", "password", true, 0},
		{"a key connection is not a password login", "key", "password", false, sshconn.AuthKeyboardInteractive | sshconn.AuthPassword},
		{"a password connection is not a key login", "password", "key", false, sshconn.AuthPublicKey | sshconn.AuthKeyboardInteractive},
		{"the automatic order is its own policy", "", "password", false, sshconn.AuthKeyboardInteractive | sshconn.AuthPassword},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			world, options := newSharingWorld(t)
			saved := savedHost{
				ID: "host_bastion", Label: "Bastion", Address: "bastion.example.com", User: "ops", Port: 22,
				savedTransport: savedTransport{Authentication: test.first},
			}
			if err := saveState(options.StatePath, savedState{Hosts: []savedHost{saved}}); err != nil {
				t.Fatal(err)
			}
			state := newTestState(t, options)
			world.connectFirst(t, state)
			next, ok := parseHostAuth(test.second)
			if !ok {
				t.Fatalf("policy %q", test.second)
			}
			// Host editing updates open tabs for future reconnects, but it cannot
			// change how their live connection already authenticated.
			state.hosts[0].Auth = next
			state.sessions[0].host = state.hosts[0]
			state.Click(hitPaneSplitHorizontal)
			if test.wantShares {
				if len(world.conns) != 1 || len(world.shared) != 1 {
					t.Fatalf("dials = %d, shares = %d: want the connection lent", len(world.conns), len(world.shared))
				}
				return
			}
			if len(world.shared) != 0 {
				t.Fatal("the connection was lent to another authentication policy")
			}
			if len(world.conns) != 2 {
				t.Fatalf("dials = %d: want the edited host's own", len(world.conns))
			}
			target := sshconn.Endpoint{Host: "bastion.example.com", Port: 22, User: "ops"}
			if got := world.configs[1].Authentication[target].Methods; got != test.wantSecondMethod {
				t.Fatalf("the edited host dialed with methods %b, want %b", got, test.wantSecondMethod)
			}
		})
	}
}

// A transport is opened for the policy the host had at the dial: one confined to
// its interactive session carries TCP keepalive and no probe may be sent on it,
// so an RTT reading and shell integration never come from it. Editing that policy
// changes the next connection, not the live one, and a tab must not borrow a
// transport dialed under the other policy.
func TestAChangedInteractiveOnlyPolicyNeverSharesTheOldConnection(t *testing.T) {
	for _, test := range []struct {
		name    string
		initial bool
		next    bool
	}{
		{"left the interactive session only policy", true, false},
		{"confined to the interactive session only policy", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newSharingWorld(t)
			state := newTestState(t, options)
			state.hosts[0].InteractiveOnly = test.initial
			world.connectFirst(t, state)
			if world.configs[0].InteractiveOnly != test.initial {
				t.Fatalf("dialed config interactive-only = %v, want %v", world.configs[0].InteractiveOnly, test.initial)
			}

			state.Click(hitHosts)
			state.selectedHostID = state.hosts[0].ID
			state.openEditHost()
			state.Click(hitDialogInteractiveOnly)
			state.Click(hitDialogSubmit)
			if state.hosts[0].InteractiveOnly != test.next {
				t.Fatalf("the host was not edited: interactive-only %v", state.hosts[0].InteractiveOnly)
			}

			state.setActiveSection(sectionTerminal)
			state.Click(hitPaneSplitHorizontal)
			if len(world.conns) != 2 || len(world.shared) != 0 {
				t.Fatalf("dials=%d shares=%d: the split borrowed a transport dialed under the other policy", len(world.conns), len(world.shared))
			}
			if world.configs[1].InteractiveOnly != test.next {
				t.Fatalf("dialed config interactive-only = %v, want %v", world.configs[1].InteractiveOnly, test.next)
			}
		})
	}
}

// Two saved hosts pointing to the same bastion account (with explicit password
// authentication or a shared credential) dial separate terminal transports, and
// each host's standalone file manager window must share its own terminal's
// transport rather than dialing an unbound connection (#1348).
func TestBastionHostsWithPasswordAuthShareEachHostsOwnFileWindowConnection(t *testing.T) {
	world, options := newSharingWorld(t)
	options.OpenContentWindow = nil
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.sftpOpenMode = sftpOpenTab

	first := state.hosts[0]
	first.Auth = authPassword
	state.hosts[0] = first

	second := first
	second.ID, second.CatalogID, second.Label = state.nextHostID, "host_bastion_second_asset", "Second asset"
	state.nextHostID++
	state.hosts = append(state.hosts, second)

	world.connectFirst(t, state)
	state.openHostSession(second)
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("after opening two bastion terminals: dials=%d shares=%d, want 2 dials and 0 shares", len(world.conns), len(world.shared))
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.ConnectionGeneration = 2
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()

	state.openHostSFTPWindow(first)
	state.openHostSFTPWindow(second)
	if len(world.conns) != 2 || len(world.shared) != 2 {
		t.Fatalf("after opening each host's file window: dials=%d shares=%d, want 2 dials and 2 shares", len(world.conns), len(world.shared))
	}
	var firstWin, secondWin *sftpWindow
	for _, w := range state.sftpWindows {
		switch w.session.HostID {
		case first.ID:
			firstWin = w
		case second.ID:
			secondWin = w
		}
	}
	if firstWin == nil || secondWin == nil {
		t.Fatalf("expected two independent file windows, got first=%v second=%v", firstWin, secondWin)
	}
	if got := firstWin.session.conn.Status().ConnectionGeneration; got != 1 {
		t.Fatalf("first host file window generation = %d, want 1 (first terminal's transport)", got)
	}
	if got := secondWin.session.conn.Status().ConnectionGeneration; got != 2 {
		t.Fatalf("second host file window generation = %d, want 2 (second terminal's transport)", got)
	}
}

func TestBastionHostsWithSharedCredentialShareEachHostsOwnFileWindowConnection(t *testing.T) {
	world, options := newSharingWorld(t)
	options.OpenContentWindow = nil
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.sftpOpenMode = sftpOpenTab

	first := state.hosts[0]
	first.Credential = "cred_bastion"
	state.hosts[0] = first

	second := first
	second.ID, second.CatalogID, second.Label = state.nextHostID, "host_bastion_cred_second", "Second credential asset"
	state.nextHostID++
	state.hosts = append(state.hosts, second)

	world.connectFirst(t, state)
	state.openHostSession(second)
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.ConnectionGeneration = 2
		status.HostKey.Fingerprint = "SHA256:test"
	})
	state.Wake()

	state.openHostSFTPWindow(first)
	state.openHostSFTPWindow(second)
	if len(world.conns) != 2 || len(world.shared) != 2 {
		t.Fatalf("after opening credentialed file windows: dials=%d shares=%d, want 2 dials and 2 shares", len(world.conns), len(world.shared))
	}
	var firstWin, secondWin *sftpWindow
	for _, w := range state.sftpWindows {
		switch w.session.HostID {
		case first.ID:
			firstWin = w
		case second.ID:
			secondWin = w
		}
	}
	if firstWin == nil || secondWin == nil {
		t.Fatalf("expected two independent file windows, got first=%v second=%v", firstWin, secondWin)
	}
	if got := firstWin.session.conn.Status().ConnectionGeneration; got != 1 {
		t.Fatalf("first host file window generation = %d, want 1", got)
	}
	if got := secondWin.session.conn.Status().ConnectionGeneration; got != 2 {
		t.Fatalf("second host file window generation = %d, want 2", got)
	}
}

// A host that refuses a second shell on the connection makes the split connect
// on its own. The account it was let in with is the same one, so the split is
// answered with the password the first tab already typed instead of asking.
func TestASplitThatCannotShareIsAnsweredWithThePasswordAlreadyTyped(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	first := world.connectFirst(t, state)
	first.set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Questions = []sshconn.Question{{Text: "Password:", Secret: true}}
	})
	state.Wake()
	if state.modal != modalPassword {
		t.Fatalf("modal = %d, want the password dialog", state.modal)
	}
	app.TextEvent{Kind: app.TextInsert, Text: "hunter2"}.Apply(state.EditorFor(hitPasswordField))
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitPasswordField})
	first.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected; status.ConnectionGeneration = 1 })
	state.Wake()

	state.Click(hitPaneSplitHorizontal)
	split, _ := state.sessionByIDPointer(state.activeSessionID)
	if !split.shared {
		t.Fatal("the split was not shared")
	}
	state.shellOpened(split, nil, errors.New("refused"))
	if len(world.conns) != 2 || split.shared {
		t.Fatalf("dials = %d, shared = %t: the split did not connect on its own", len(world.conns), split.shared)
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Questions = []sshconn.Question{{Text: "Password:", Secret: true}}
	})
	state.Wake()
	world.conns[1].mu.Lock()
	answers := append([][]string(nil), world.conns[1].answers...)
	world.conns[1].mu.Unlock()
	if state.modal != modalNone || len(answers) != 1 || answers[0][0] != "hunter2" {
		t.Fatalf("modal = %d, answers = %v: the password was asked again", state.modal, answers)
	}
}
