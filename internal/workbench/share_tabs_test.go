package workbench

import (
	"errors"
	"testing"
	"time"

	"motty/internal/sshconn"
)

func TestShareTabsIsAnIndependentSavedHostChoice(t *testing.T) {
	world, options := newSharingWorld(t)
	if err := saveState(options.StatePath, savedState{Hosts: bastionHosts(), ShareConnections: "off"}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	for _, host := range state.hosts {
		state.openEditHostID(host.ID)
		state.Click(hitDialogShareTabs)
		state.Click(hitDialogSubmit)
		if state.dialogError != "" {
			t.Fatal(state.dialogError)
		}
	}
	again := newTestState(t, options)
	again.selectedHostID = again.hosts[0].ID
	if !again.hosts[0].ShareTabs || !again.hosts[1].ShareTabs {
		t.Fatalf("saved choices = %v, %v", again.hosts[0].ShareTabs, again.hosts[1].ShareTabs)
	}
	world.connectFirst(t, again)
	again.openHostSession(again.hosts[1])
	if len(world.conns) != 1 || len(world.shared) != 1 || len(world.shared[0].shells) != 1 {
		t.Fatalf("after restart: %d dials, %d shares, want two shells on one connection", len(world.conns), len(world.shared))
	}
	again.Click(hitPaneSplitHorizontal)
	if len(world.conns) != 2 || len(world.shared) != 1 {
		t.Fatal("cross-tab sharing overrode the disabled split setting")
	}
}

func newTabHosts(t *testing.T) (*sharingWorld, Options) {
	t.Helper()
	world, options := newSharingWorld(t)
	hosts := bastionHosts()
	hosts[0].ShareTabs, hosts[1].ShareTabs = true, true
	hosts[0].LoginCommand, hosts[1].LoginCommand = "ssh 132", "ssh 134"
	if err := saveState(options.StatePath, savedState{Hosts: hosts}); err != nil {
		t.Fatal(err)
	}
	return world, options
}

func tabConnected(conn *fakeConn, state *State) {
	conn.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ConnectionGeneration = 1
	})
	state.Wake()
}

func TestShareTabsWaitForTheFirstShellAndSurviveItsClose(t *testing.T) {
	world, options := newTabHosts(t)
	dial := options.Dial
	options.Dial = func(config sshconn.Config) Connection {
		return &slowLender{lender: dial(config).(*lender)}
	}
	state := newTestState(t, options)
	state.openHostSession(state.hosts[0])
	state.openHostSession(state.hosts[1])
	if len(world.conns) != 1 || state.sessions[1].details[stageConnect] != state.messages.ConnDetailWaitingForTab {
		t.Fatalf("got %d dials, want 134 to wait for 132", len(world.conns))
	}
	hold := make(chan struct{})
	world.conns[0].shellHold = hold
	tabConnected(world.conns[0], state)
	close(hold)
	if len(world.shared) != 0 {
		t.Fatal("134 took the primary shell")
	}
	for deadline := time.Now().Add(2 * time.Second); len(world.shared) == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		state.Wake()
	}
	if len(world.shared) != 1 || len(world.shared[0].shells) != 1 ||
		state.sessions[0].term.login.line != "ssh 132" || state.sessions[1].term.login.line != "ssh 134" {
		t.Fatal("each tab needs its own shell and login command")
	}
	state.closeSession(state.sessions[0].ID)
	next := state.hosts[0]
	next.Label, next.LoginCommand = "Target C", "ssh 136"
	state.openHostSession(next)
	if len(world.conns) != 1 || len(world.shared) != 2 || world.shared[0].canceled != 0 || state.sessions[1].term.login.line != "ssh 136" {
		t.Fatal("closing 132 prevented 136 from joining 134")
	}
}

func TestShareTabsRestoreWaitsForOneManualLogin(t *testing.T) {
	world, options := newTabHosts(t)
	first := newTestState(t, options)
	first.restoreConnect = restoreConnectAll
	first.openHostSession(first.hosts[0])
	first.openHostSession(first.hosts[1])
	first.save()
	before := len(world.conns)
	state := newTestState(t, options)
	state.Wake()
	if len(world.conns) != before+1 {
		t.Fatal("restore should start one connection")
	}
	world.conns[before].set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
	})
	state.Wake()
	if state.modal != modalNone || !state.sessions[0].restored || !state.sessions[1].restored {
		t.Fatal("silent restore should leave both tabs ready for a manual connection")
	}
	state.reconnect(&state.sessions[1])
	tabConnected(world.conns[before+1], state)
	if len(world.conns) != before+2 || len(world.shared) != 1 || state.sessions[0].restored || state.sessions[0].term.shell == nil {
		t.Fatal("connecting 134 did not resume the waiting 132 tab")
	}
}

func TestShareTabsRequireBothHostsAndMatchingPolicy(t *testing.T) {
	for name, change := range map[string]func(*Host){
		"disabled":         func(h *Host) { h.ShareTabs = false },
		"user":             func(h *Host) { h.User = "other" },
		"port":             func(h *Host) { h.Port++ },
		"address":          func(h *Host) { h.Address = "other.example.com" },
		"auth":             func(h *Host) { h.Auth = authPassword },
		"identity":         func(h *Host) { h.IdentitiesOnly = true },
		"credential":       func(h *Host) { h.Credential = "other" },
		"interactive only": func(h *Host) { h.InteractiveOnly = true },
		"forward agent":    func(h *Host) { h.AgentForward = true },
		"append TOTP":      func(h *Host) { h.AppendTOTP = true },
		"X11":              func(h *Host) { h.ForwardX11 = true },
		"proxy":            func(h *Host) { h.Proxy = &outboundProxy{kind: sshconn.ProxySOCKS5, address: "proxy.example.com:1080"} },
		"link password":    func(h *Host) { h.linkPassword = "temporary" },
	} {
		t.Run(name, func(t *testing.T) {
			world, options := newTabHosts(t)
			state := newTestState(t, options)
			a, b := state.hosts[0], state.hosts[1]
			change(&b)
			state.openHostSession(b)
			state.openHostSession(a)
			if len(world.conns) != 2 {
				t.Fatal("different policies joined the same login")
			}
			tabConnected(world.conns[1], state)
			state.openHostSession(b)
			if len(world.shared) != 0 {
				t.Fatal("different policies shared an authenticated transport")
			}
		})
	}
}

func TestShareTabsMatchSavedSecretSourcesAndRevisions(t *testing.T) {
	for _, part := range []string{hostPasswordPart, hostOTPPart} {
		t.Run(part, func(t *testing.T) {
			world, options := newTabHosts(t)
			state := newTestState(t, options)
			for _, host := range state.hosts {
				if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, part), "same text"); err != nil {
					t.Fatal(err)
				}
			}
			world.connectFirst(t, state)
			state.openHostSession(state.hosts[1])
			if len(world.conns) != 2 {
				t.Fatal("shared different private secrets")
			}
		})
	}
	world, options := newTabHosts(t)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "shared", Auth: authPassword}}
	state.hosts[0].Credential, state.hosts[1].Credential = "shared", "shared"
	name := credentialSecretName("shared")
	if err := state.secrets.vault.Set(name, "old"); err != nil {
		t.Fatal(err)
	}
	world.connectFirst(t, state)
	state.openHostSession(state.hosts[1])
	if len(world.shared) != 1 {
		t.Fatal("did not reuse a shared credential")
	}
	if err := state.secrets.vault.Set(name, "new"); err != nil {
		t.Fatal(err)
	}
	state.openHostSession(state.hosts[1])
	if len(world.conns) != 2 {
		t.Fatal("a rotated credential reused the old login")
	}
}

func TestShareTabsOneRetryAfterNetworkLoss(t *testing.T) {
	world, options := newTabHosts(t)
	now := time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	first := world.connectFirst(t, state)
	state.openHostSession(state.hosts[1])
	disconnectEstablished(first, state)
	disconnectEstablished(world.shared[0], state)
	now += 2 * time.Second
	state.Wake()
	if len(world.conns) != 2 {
		t.Fatalf("got %d total dials, want one retry", len(world.conns))
	}
	tabConnected(world.conns[1], state)
	if len(world.shared) != 2 || state.sessions[1].term.shell == nil || state.reconnectWaiters != 0 {
		t.Fatal("the second tab did not follow the reconnect")
	}
}

func TestShareTabsRefusedShellNeverReplaysTheFirstAnswer(t *testing.T) {
	world, options := newTabHosts(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	first := &state.sessions[0]
	first.typedPasswordName, first.typedPassword = state.passwordName(first), "PIN-and-one-time-code"
	second := state.openHostSession(state.hosts[0])
	if !second.shared {
		t.Fatal("expected the second tab to reuse the same saved host")
	}
	state.shellOpened(second, nil, errors.New("session limit"))
	if len(world.conns) != 2 || second.shared || world.conns[0].canceled != 0 {
		t.Fatal("expected only the refused tab to dial separately")
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Questions = []sshconn.Question{{Text: "Password:", Secret: true}}
	})
	state.Wake()
	if state.modal != modalPassword || len(world.conns[1].answers) != 0 || len(world.conns[1].passwords) != 0 {
		t.Fatal("the separate login must ask for a fresh answer")
	}
}

func TestShareTabsStopTogetherOnAuthFailure(t *testing.T) {
	world, options := newTabHosts(t)
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	state.openHostSession(state.hosts[0])
	state.openHostSession(state.hosts[1])
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase, status.Err = sshconn.PhaseFailed, sshconn.ErrAuthFailed
	})
	state.Wake()
	if len(world.conns) != 1 || state.reconnectWaiters != 0 || state.sessions[1].err != sshconn.ErrAuthFailed || !state.canReconnect(&state.sessions[1]) {
		t.Fatal("authentication failure left a waiter behind or started another login")
	}
}

func TestShareTabsCloseDuringLogin(t *testing.T) {
	world, options := newTabHosts(t)
	state := newTestState(t, options)
	state.openHostSession(state.hosts[0])
	state.openHostSession(state.hosts[1])
	state.openHostSession(state.hosts[1])
	state.closeSession(state.sessions[1].ID)
	state.Wake()
	if len(world.conns) != 1 || world.conns[0].canceled != 0 {
		t.Fatal("closing a waiter affected the login")
	}
	state.openHostSession(state.hosts[1])
	state.closeSession(state.sessions[0].ID)
	state.Wake()
	if len(world.conns) != 2 || world.conns[0].canceled != 1 {
		t.Fatal("one of the remaining tabs should take over")
	}
	tabConnected(world.conns[1], state)
	if len(world.shared) != 1 || state.sessions[1].term.shell == nil {
		t.Fatal("second remaining tab is still waiting")
	}
}

func TestShareTabsRecheckRouteWhileWaiting(t *testing.T) {
	world, options := newTabHosts(t)
	state := newTestState(t, options)
	a, b := state.hosts[0], state.hosts[1]
	state.openHostSession(a)
	state.openHostSession(b)
	jump := Host{ID: state.nextHostID, CatalogID: "host_jump", Address: "gateway.example.com", Port: 22, User: "ops"}
	state.hosts = append(state.hosts, jump)
	state.proxies = []proxyRecord{{ID: 1, TargetID: b.ID, JumpID: jump.ID}}
	tabConnected(world.conns[0], state)
	if len(world.conns) != 2 || len(world.shared) != 0 || len(world.configs[1].ProxyJumps) != 1 {
		t.Fatal("the waiting tab bypassed its new jump host")
	}
}

func TestShareTabsDoNotJoinAnotherHostsFileWindow(t *testing.T) {
	world, options := newTabHosts(t)
	options.OpenContentWindow = nil
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.sftpOpenMode = sftpOpenTab
	world.connectFirst(t, state)
	state.openHostSFTPWindow(state.hosts[1])
	if len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatal("an independent file window borrowed another host's terminal")
	}
}

func TestShareTabsRestoreCountsTransportsAndRespectsScope(t *testing.T) {
	for _, policy := range []restoreConnectPolicy{restoreConnectOff, restoreConnectActive, restoreConnectAll} {
		t.Run(policy.String(), func(t *testing.T) {
			world, options := newTabHosts(t)
			first := newTestState(t, options)
			first.restoreConnect = policy
			// Save the tab layout too. Sessions alone are restored as panes
			// of the same tab, all covered by the current-tab policy.
			const tabs = maxAutoRestoreConnections + 2
			for i := range tabs {
				first.openHostSession(first.hosts[i%2])
			}
			first.save()
			before := len(world.conns)
			state := newTestState(t, options)
			state.Wake()
			if policy == restoreConnectOff {
				if len(world.conns) != before {
					t.Fatal("restore off dialed")
				}
				state.reconnect(&state.sessions[0])
			}
			if got := len(world.conns) - before; got != 1 {
				t.Fatalf("got %d dials", got)
			}
			tabConnected(world.conns[before], state)
			want := 0
			if policy == restoreConnectAll {
				want = tabs - 1
			}
			if len(world.shared) != want {
				t.Fatalf("got %d shares, want %d", len(world.shared), want)
			}
		})
	}
}

func TestShareTabsRefusedShellDoesNotAutofillTheSameOTP(t *testing.T) {
	world, options := newTabHosts(t)
	options.WallNow = func() time.Time { return time.Unix(59, 0) }
	state := newTestState(t, options)
	if err := state.secrets.vault.Set(otpName(state.hosts[0]), testOTPSeed); err != nil {
		t.Fatal(err)
	}
	world.connectFirst(t, state)
	second := state.openHostSession(state.hosts[0])
	state.shellOpened(second, nil, errors.New("session limit"))
	if len(world.conns) != 2 {
		t.Fatal("missing separate login")
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Questions = []sshconn.Question{{Text: "Verification code:", Secret: true}}
	})
	state.Wake()
	if state.modal != modalPassword || len(world.conns[1].answers) != 0 || len(world.conns[1].passwords) != 0 {
		t.Fatal("repeated the current one-time code on a separate login")
	}
}
