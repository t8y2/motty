package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/monitoring"
	"motty/internal/sessionlog"
	"motty/internal/sshconn"
)

// addUserlessHost saves an SSH host that names no login.
func addUserlessHost(state *State, label, address string) Host {
	return addStreamHost(state, Host{Label: label, Address: address, Port: 22, Protocol: protocolSSH})
}

// answerSSHUsername types user into the open username prompt and connects.
func answerSSHUsername(t *testing.T, state *State, user string) {
	t.Helper()
	if state.modal != modalSSHUsername {
		t.Fatalf("modal = %v, want the SSH username prompt", state.modal)
	}
	typeInto(state, hitSSHUsernameField, user)
	state.Click(hitSSHUsernameSubmit)
}

func TestSSHUsernamePromptSettingIsSavedAndReset(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1800})
	if _, ok := hitByID(&canvas, hitSettingsSSHPromptUsername); !ok {
		t.Fatal("connection settings do not show the username prompt switch")
	}
	state.Click(hitSettingsSSHPromptUsername)
	if !state.sshPromptUsername {
		t.Fatal("the switch did not turn the prompt on")
	}
	if !syncedSettings["default_ssh_prompt_username"] {
		t.Fatal("the prompt setting does not sync like the default SSH username")
	}

	reopened := newTestState(t, options)
	if !reopened.sshPromptUsername {
		t.Fatal("the prompt setting was not saved")
	}
	reopened.restoreSettingsDefaults(settingsConnection, settingsTabNone)
	if reopened.sshPromptUsername {
		t.Fatal("restoring the connection defaults left the prompt on")
	}
}

// A saved SSH host without a login asks for one for the tab, never for the
// host, and the tab keeps it: reconnecting, duplicating the tab and an
// edit of the host do not ask again.
func TestSavedSSHHostWithoutUserAsksOncePerTab(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.101")

	session := state.openHostSession(host)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("saved host connected without asking: modal=%v dials=%d", state.modal, len(world.configs))
	}
	if !session.restored || !session.usernameAsked || session.Address != "10.11.11.101:22" {
		t.Fatalf("waiting tab = restored %v asked %v address %q", session.restored, session.usernameAsked, session.Address)
	}
	state.Click(hitSSHUsernameSubmit)
	if state.sshUsernamePrompt.err != state.messages.ErrSSHUsernameRequired || len(world.configs) != 0 {
		t.Fatalf("an empty username was accepted: err=%q dials=%d", state.sshUsernamePrompt.err, len(world.configs))
	}
	answerSSHUsername(t, state, "alice")
	if state.modal != modalNone || len(world.configs) != 1 || world.configs[0].User != "alice" || world.configs[0].Host != "10.11.11.101" {
		t.Fatalf("tab did not connect as alice: modal=%v dials=%+v", state.modal, world.configs)
	}
	if saved, _ := state.hostByID(host.ID); saved.User != "" {
		t.Fatalf("the answer was saved to the host: %+v", saved)
	}
	session, _ = state.sessionByIDPointer(session.ID)
	if session.restored || session.usernameAsked || session.Address != "alice@10.11.11.101:22" {
		t.Fatalf("connected tab = restored %v asked %v address %q", session.restored, session.usernameAsked, session.Address)
	}

	// An edit of the host reaches the tab without taking its login.
	index := state.hostDialogCandidateIndex(host)
	updated := state.hosts[index]
	updated.Label = "Renamed"
	state.replaceHost(index, state.hosts[index], updated)
	session, _ = state.sessionByIDPointer(session.ID)
	if session.host.Label != "Renamed" || session.host.User != "alice" {
		t.Fatalf("edit gave the tab %+v", session.host)
	}

	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
	state.Wake()
	state.reconnect(session)
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "alice" {
		t.Fatalf("reconnect asked again or changed the login: modal=%v dials=%+v", state.modal, world.configs)
	}

	// A terminal copy needs the existing transport. A tab copy dials again.
	state.shareConnections = shareConnectionsOff
	state.duplicateTerminalSession(session)
	if state.status != state.messages.ConnShareDisabled || len(world.configs) != 2 || state.modal != modalNone {
		t.Fatalf("terminal copy with sharing off: status=%q modal=%v dials=%d", state.status, state.modal, len(world.configs))
	}
	if !state.duplicateTab(state.deck.ActiveWorkspace()) {
		t.Fatal("failed to duplicate the tab")
	}
	if state.modal != modalNone || len(world.configs) != 3 || world.configs[2].User != "alice" {
		t.Fatalf("duplicate asked again or changed the login: modal=%v dials=%+v", state.modal, world.configs)
	}

	// Opening the host again from the list asks again: the answer is the tab's.
	state.newHostSession(host)
	if state.modal != modalSSHUsername || len(world.configs) != 3 {
		t.Fatalf("a new tab borrowed another tab's login: modal=%v dials=%d", state.modal, len(world.configs))
	}
}

// Canceling leaves the tab on its page; Connect there asks again.
func TestCanceledSSHUsernamePromptWaitsOnThePage(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.101")
	session := state.openHostSession(host)
	state.Click(hitSSHUsernameCancel)
	if state.modal != modalNone || len(world.configs) != 0 {
		t.Fatalf("cancel connected: modal=%v dials=%d", state.modal, len(world.configs))
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.SSHUsernameNeededTitle) || !contains(texts, state.messages.SSHUsernameNeededBody) {
		t.Fatalf("the waiting page does not say what it needs: %q", texts)
	}
	state.Click(state.paneIdentity(session, hitConnRetry))
	answerSSHUsername(t, state, "bob")
	if len(world.configs) != 1 || world.configs[0].User != "bob" {
		t.Fatalf("Connect on the page did not ask: %+v", world.configs)
	}
}

// A host whose own login or identity names the account, a link and a
// session with the setting off keep connecting as before.
func TestSSHUsernamePromptOnlyForHostsWithoutLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	state.credentials = []credential{{ID: "cred_1", Name: "shared", User: "ops"}}
	withIdentity := addStreamHost(state, Host{Label: "Identity", Address: "10.0.0.2", Port: 22, Protocol: protocolSSH, Credential: "cred_1"})

	state.openHostSession(state.hosts[0]) // Production, user deploy
	state.openHostSession(withIdentity)
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[0].User != "deploy" || world.configs[1].User != "ops" {
		t.Fatalf("a host with a login was asked: modal=%v dials=%+v", state.modal, world.configs)
	}
	state.connectParsed(connection{target: target{host: "10.0.0.3", port: 22}, protocol: protocolSSH})
	if state.modal != modalNone || len(world.configs) != 3 || world.configs[2].User != state.hostCatalog.systemUser {
		t.Fatalf("a link was asked or lost the system account: modal=%v dials=%+v", state.modal, world.configs)
	}

	state.sshPromptUsername = false
	state.openHostSession(addUserlessHost(state, "Bare", "10.0.0.4"))
	if state.modal != modalNone || len(world.configs) != 4 || world.configs[3].User != state.hostCatalog.systemUser {
		t.Fatalf("with the setting off a host without a login = modal %v dials %+v", state.modal, world.configs)
	}
}

// Opening several hosts at once asks for one login at a time.
func TestSelectedHostsAskForTheirUsernamesInTurn(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	first := addUserlessHost(state, "First", "10.0.0.1")
	second := addUserlessHost(state, "Second", "10.0.0.2")
	state.Click(hitHostCheckList.At(int(first.ID)))
	state.Click(hitHostCheckList.At(int(second.ID)))
	state.Click(hitConnectSelectedHosts)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("workspace launch did not ask: modal=%v dials=%d", state.modal, len(world.configs))
	}
	asked := state.modalSession
	answerSSHUsername(t, state, "alice")
	if state.modal != modalSSHUsername || state.modalSession == asked || len(world.configs) != 1 {
		t.Fatalf("second pane was not asked after the first: modal=%v session=%d dials=%d", state.modal, state.modalSession, len(world.configs))
	}
	answerSSHUsername(t, state, "bob")
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[0].User != "alice" || world.configs[1].User != "bob" {
		t.Fatalf("panes did not connect with their own logins: modal=%v dials=%+v", state.modal, world.configs)
	}
}

// A restore never raises the prompt: a tab that was given a login reconnects
// with it, and one that was not waits on its page.
func TestRestoredTabsReuseTheirLoginOrWait(t *testing.T) {
	world, options := newWorld(t)
	first := newTestState(t, options)
	first.sshPromptUsername = true
	first.restoreConnect = restoreConnectAll
	asked := addUserlessHost(first, "Asked", "10.0.0.1")
	waiting := addUserlessHost(first, "Waiting", "10.0.0.2")
	first.openHostSession(asked)
	answerSSHUsername(t, first, "alice")
	first.openHostSession(waiting)
	first.Click(hitSSHUsernameCancel)
	first.save()
	dials := len(world.configs)

	state := newTestState(t, options)
	state.Wake()
	if state.modal != modalNone {
		t.Fatalf("restore raised a dialog: %v", state.modal)
	}
	if len(world.configs) != dials+1 || world.configs[dials].User != "alice" || world.configs[dials].Host != "10.0.0.1" {
		t.Fatalf("restore did not reconnect the asked tab as alice: %+v", world.configs[dials:])
	}
	var page *Session
	for index := range state.sessions {
		if state.sessions[index].host.Address == "10.0.0.2" {
			page = &state.sessions[index]
		}
	}
	if page == nil || !page.restored || !page.usernameAsked || page.usernameQueued {
		t.Fatalf("the tab without a login did not wait on its page: %+v", page)
	}
	state.reconnect(page)
	answerSSHUsername(t, state, "bob")
	if len(world.configs) != dials+2 || world.configs[dials+1].User != "bob" {
		t.Fatalf("Connect on the restored page did not ask: %+v", world.configs[dials:])
	}
}

// A typed SSH target without an account asks instead of using root, unless
// an account is remembered for it; the answer is the account a saved password
// remembers.
func TestQuickConnectAsksForSSHUsername(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.sshPromptUsername = true
	state.defaultSSHUsername = ""
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	typeSearch(state, "192.168.3.222")
	state.Click(hitConnect)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("quick connect did not ask: modal=%v dials=%d", state.modal, len(world.configs))
	}
	answerSSHUsername(t, state, "alice")
	if len(world.configs) != 1 || world.configs[0].User != "alice" {
		t.Fatalf("quick connect did not use the answer: %+v", world.configs)
	}
	if len(state.hosts) != 0 {
		t.Fatalf("quick connect saved a host: %+v", state.hosts)
	}
	session := &state.sessions[0]
	typed := Host{Address: "192.168.3.222", User: "alice", Port: 22, Protocol: protocolSSH}
	if !session.host.quickConnect || session.host.CatalogID != catalogIDFor(typed) {
		t.Fatalf("answered host %+v is not the host alice@192.168.3.222 would be", session.host)
	}
	state.secrets.canSave, state.secrets.save = true, true
	state.stageSecret(session, state.passwordName(session), "hunter2")
	state.rememberSecret(session)

	state.connectParsedInNewTab(connection{
		target: target{host: "192.168.3.222", port: defaultPort}, protocol: protocolSSH,
		explicitProtocol: true, quickConnect: true,
	})
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "alice" {
		t.Fatalf("a remembered account was asked for again: modal=%v dials=%+v", state.modal, world.configs)
	}

	// Other protocols keep their default account.
	state.connectParsedInNewTab(connection{
		target: target{host: "192.168.3.223", port: defaultRDPPort}, protocol: protocolRDP,
		explicitProtocol: true, quickConnect: true,
	})
	if state.modal != modalNone || state.sessions[len(state.sessions)-1].host.User != "administrator" {
		t.Fatalf("RDP quick connect = modal %v host %+v", state.modal, state.sessions[len(state.sessions)-1].host)
	}
}

// With tab reuse on, opening the host again returns to the tab that was given
// a login rather than asking for another.
func TestReusedTabKeepsItsAskedLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	state.startupReuse = true
	host := addUserlessHost(state, "Bare", "10.11.11.101")
	first := state.openHostSession(host)
	answerSSHUsername(t, state, "alice")
	again := state.openHostSession(host)
	if state.modal != modalNone || len(world.configs) != 1 || again == nil || again.ID != first.ID {
		t.Fatalf("opening the host again did not reuse the tab: modal=%v dials=%d", state.modal, len(world.configs))
	}

	// A failed tab is dialed again from the saved host, under its login.
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
	state.Wake()
	again = state.openHostSession(host)
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "alice" || again == nil || again.ID != first.ID {
		t.Fatalf("reopening the failed tab asked again or changed the login: modal=%v dials=%+v", state.modal, world.configs)
	}
}

// Tabs of one saved host that were asked for different logins keep their
// passwords apart: one account's saved password is never sent as another, and
// deleting the host deletes them all. The one-time code seed stays the host's.
func TestAskedLoginsKeepTheirOwnSecrets(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	host := addStreamHost(state, Host{Label: "Bare", Address: "10.11.11.101", Port: 22, Protocol: protocolSSH, Auth: authPassword})
	alice := state.newHostSession(host)
	answerSSHUsername(t, state, "alice")
	bob := state.newHostSession(host)
	answerSSHUsername(t, state, "bob")
	alice, _ = state.sessionByIDPointer(alice.ID)
	bob, _ = state.sessionByIDPointer(bob.ID)

	alicePassword, bobPassword := state.passwordName(alice), state.passwordName(bob)
	aliceOTP, bobOTP := state.otpSecretName(alice), state.otpSecretName(bob)
	shared := hostSecretName(host.CatalogID, hostPasswordPart)
	if alicePassword == bobPassword || alicePassword == shared || !strings.HasPrefix(alicePassword, shared+":") {
		t.Fatalf("password slots: alice %q bob %q", alicePassword, bobPassword)
	}
	if aliceOTP != otpName(host) || bobOTP != otpName(host) {
		t.Fatalf("one-time code seed: alice %q bob %q, want the host's %q", aliceOTP, bobOTP, otpName(host))
	}
	if err := state.secrets.vault.Set(alicePassword, "alice-secret"); err != nil {
		t.Fatal(err)
	}

	ask := func(conn *fakeConn, user string) {
		conn.set(func(status *sshconn.Status) {
			status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
			status.Endpoint = sshconn.Endpoint{Host: "10.11.11.101", Port: 22, User: user}
			status.Questions = []sshconn.Question{{Secret: true}}
		})
		state.Wake()
	}
	ask(world.conns[1], "bob")
	if len(world.conns[1].passwords) != 0 || state.modal != modalPassword {
		t.Fatalf("bob was sent a saved password: %q modal=%v", world.conns[1].passwords, state.modal)
	}
	state.Click(hitPasswordCancel)
	ask(world.conns[0], "alice")
	if len(world.conns[0].passwords) != 1 || world.conns[0].passwords[0] != "alice-secret" {
		t.Fatalf("alice's saved password was not sent: %q", world.conns[0].passwords)
	}

	state.closeSession(bob.ID)
	state.closeSession(alice.ID)
	state.hostActionIDs = []uint32{host.ID}
	state.openDeleteCapturedHosts()
	state.Click(hitHostDeleteConfirm)
	if _, ok := state.hostByID(host.ID); ok {
		t.Fatalf("the host was not deleted: modal=%v error=%q status=%q", state.modal, state.dialogError, state.status)
	}
	for _, name := range []string{alicePassword} {
		if _, found, err := state.secrets.vault.Get(name); err != nil || found {
			t.Fatalf("deleting the host kept %q (err %v)", name, err)
		}
	}
}

// Reopening a session-log record of a host without a login asks for the
// login, starting from the record's account, and never dials it unasked: a
// record from before the prompt was turned on names this computer's account.
func TestSessionLogReopenOffersTheRecordedLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.101")
	record := func(id, account string) sessionlog.Record {
		return sessionlog.Record{
			ID: id, TargetKind: sessionlog.TargetSavedHost, CatalogID: host.CatalogID,
			Protocol: sessionLogProtocol(host), Address: host.Address, Account: account, Port: sessionLogPort(host),
		}
	}
	old, asked := record("old", state.hostCatalog.systemUser), record("asked", "alice")
	state.sessionLogs.view.rows = []sessionlog.Record{old, asked}

	state.reopenSessionLogRecord(old.ID)
	if state.modal != modalSSHUsername || len(world.configs) != 0 || state.sshUsernamePrompt.editor.String() != state.hostCatalog.systemUser {
		t.Fatalf("an old record = modal %v dials %d prompt %q", state.modal, len(world.configs), state.sshUsernamePrompt.editor.String())
	}
	state.Click(hitSSHUsernameCancel)

	state.reopenSessionLogRecord(asked.ID)
	if state.modal != modalSSHUsername || len(world.configs) != 0 || state.sshUsernamePrompt.editor.String() != "alice" {
		t.Fatalf("reopen = modal %v dials %d prompt %q", state.modal, len(world.configs), state.sshUsernamePrompt.editor.String())
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSSHUsernameField})
	if state.modal != modalNone || len(world.configs) != 1 || world.configs[0].User != "alice" {
		t.Fatalf("Enter did not accept the offered login: modal %v dials %+v", state.modal, world.configs)
	}
}

// Tabs that only wait for a login do not use up the restore's dial budget.
func TestRestoreBudgetSkipsTabsWaitingForALogin(t *testing.T) {
	world, options := newWorld(t)
	first := newTestState(t, options)
	first.restoreConnect = restoreConnectAll
	for index := range maxAutoRestoreConnections {
		first.openHostSession(addUserlessHost(first, "Bare", "10.0.0."+string(rune('1'+index))))
	}
	first.newHostSession(first.hosts[0]) // Production, user deploy
	first.sshPromptUsername = true
	first.save()
	dials := len(world.configs)

	state := newTestState(t, options)
	state.Wake()
	if len(world.configs) != dials+1 || world.configs[dials].User != "deploy" {
		t.Fatalf("restore after waiting tabs dialed %+v", world.configs[dials:])
	}
	waiting := 0
	for index := range state.sessions {
		if state.sessions[index].usernameAsked {
			waiting++
		}
	}
	if waiting != maxAutoRestoreConnections {
		t.Fatalf("%d restored tabs wait for a login, want %d", waiting, maxAutoRestoreConnections)
	}
}

// A typed target stays a quick connection after restart, whether it already
// has a login or is still waiting for one. Waiting is decided by the login,
// not by dropping quickConnect.
func TestRestoredTypedTabStaysQuickConnect(t *testing.T) {
	for _, prompt := range []bool{false, true} {
		_, options := newWorld(t)
		first := newTestState(t, options)
		first.hosts = nil
		first.sshPromptUsername, first.defaultSSHUsername = prompt, ""
		typeSearch(first, "192.168.3.222")
		first.Click(hitConnect)
		first.save()

		state := newTestState(t, options)
		if len(state.sessions) != 1 {
			t.Fatalf("prompt=%v: restored %d tabs", prompt, len(state.sessions))
		}
		session := &state.sessions[0]
		if !session.host.quickConnect {
			t.Fatalf("prompt=%v: restored typed tab lost quickConnect", prompt)
		}
		if prompt {
			if session.host.User != "" || !state.asksSSHUsername(session.host) {
				t.Fatalf("prompt=%v: waiting tab user=%q asks=%v", prompt, session.host.User, state.asksSSHUsername(session.host))
			}
		} else if session.host.User == "" || state.asksSSHUsername(session.host) {
			t.Fatalf("prompt=%v: connected tab user=%q asks=%v", prompt, session.host.User, state.asksSSHUsername(session.host))
		}
	}
}

// A restored quick-connect tab that already had a username keeps that login
// and does not raise the SSH username prompt, even with the prompt setting on.
func TestRestoredConnectedQuickConnectTabDoesNotAskUsername(t *testing.T) {
	world, options := newWorld(t)
	first := newTestState(t, options)
	first.hosts = nil
	first.sshPromptUsername = true
	first.defaultSSHUsername = ""
	first.restoreConnect = restoreConnectAll

	typeSearch(first, "alice@192.168.3.222")
	first.Click(hitConnect)
	if first.modal != modalNone || len(world.configs) != 1 || world.configs[0].User != "alice" {
		t.Fatalf("typed login did not connect: modal=%v dials=%+v", first.modal, world.configs)
	}

	first.connectParsedInNewTab(connection{
		target: target{host: "192.168.3.223", port: defaultPort}, protocol: protocolSSH,
		explicitProtocol: true, quickConnect: true,
	})
	answerSSHUsername(t, first, "bob")
	if len(world.configs) != 2 || world.configs[1].User != "bob" {
		t.Fatalf("answered login did not connect: %+v", world.configs)
	}
	first.save()
	dials := len(world.configs)

	state := newTestState(t, options)
	state.Wake()
	if state.modal != modalNone {
		t.Fatalf("restore raised a dialog: %v", state.modal)
	}
	if len(state.sessions) != 2 {
		t.Fatalf("restored %d tabs", len(state.sessions))
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if !session.host.quickConnect || session.host.User == "" || session.usernameAsked || state.asksSSHUsername(session.host) {
			t.Fatalf("restored tab asked again: asked=%v host=%+v asks=%v", session.usernameAsked, session.host, state.asksSSHUsername(session.host))
		}
	}
	if len(world.configs) != dials+2 {
		t.Fatalf("restore dialed %+v", world.configs[dials:])
	}
	got := map[string]bool{}
	for _, config := range world.configs[dials:] {
		got[config.User+"@"+config.Host] = true
	}
	if !got["alice@192.168.3.222"] || !got["bob@192.168.3.223"] {
		t.Fatalf("restore did not reuse the saved logins: %+v", world.configs[dials:])
	}
}

// A pending automatic retry does not dial behind the prompt.
func TestUsernamePromptCancelsAPendingRetry(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.connectionReconnect = reconnectForever
	session := state.openHostSession(addUserlessHost(state, "Bare", "10.11.11.101"))
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
	state.Wake()
	session, _ = state.sessionByIDPointer(session.ID)
	if !session.reconnectPending {
		t.Fatal("the failed tab has no retry pending")
	}
	state.sshPromptUsername = true
	state.reconnect(session)
	if state.modal != modalSSHUsername || session.reconnectPending {
		t.Fatalf("prompt = %v, retry pending = %v", state.modal, session.reconnectPending)
	}
}

// When a merge drops a saved host, the secrets of its asked logins move to the
// host that stays, never over that host's own, and none is left behind; a
// surviving host whose identity names the login takes none of them.
func TestMergedHostCarriesItsAskedLoginSecrets(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	state.credentials = []credential{{ID: "cred_1", Name: "shared", User: "ops"}}
	kept := addStreamHost(state, Host{Label: "Bare", Address: "10.0.0.1", Port: 22, Protocol: protocolSSH, CatalogID: "host_kept"})
	keptWithLogin := addStreamHost(state, Host{Label: "Ops", Address: "10.0.0.2", Port: 22, Protocol: protocolSSH, CatalogID: "host_ops", Credential: "cred_1"})
	dropped := Host{Label: "Bare", Address: "10.0.0.1", Port: 22, Protocol: protocolSSH, CatalogID: "host_dropped"}
	droppedOps := Host{Label: "Ops", Address: "10.0.0.2", Port: 22, Protocol: protocolSSH, CatalogID: "host_dropped_ops"}
	set := func(name, value string) {
		t.Helper()
		if err := state.secrets.vault.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	set(hostSecretName(dropped.CatalogID, "password:alice"), "alice-dropped")
	set(hostSecretName(dropped.CatalogID, hostPasswordClaimPart), "claimed")
	set(hostSecretName(dropped.CatalogID, "password:bob"), "bob-dropped")
	set(hostSecretName(kept.CatalogID, "password:bob"), "bob-kept")
	set(hostSecretName(droppedOps.CatalogID, "password:carol"), "carol-dropped")

	merges := []hostMerge{{dropped: dropped, kept: kept}, {dropped: droppedOps, kept: keptWithLogin}}
	state.merged = mergeAliases(merges)
	if err := state.moveMergedSecrets(merges); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		hostSecretName(kept.CatalogID, "password:alice"):      "alice-dropped",
		hostSecretName(kept.CatalogID, hostPasswordClaimPart): "claimed",
		hostSecretName(kept.CatalogID, "password:bob"):        "bob-kept",
	}
	for name, value := range want {
		if got, found, err := state.secrets.vault.Get(name); err != nil || !found || got != value {
			t.Fatalf("%s = %q found=%v err=%v, want %q", name, got, found, err, value)
		}
	}
	for _, name := range []string{
		hostSecretName(dropped.CatalogID, "password:alice"),
		hostSecretName(dropped.CatalogID, "password:bob"), hostSecretName(droppedOps.CatalogID, "password:carol"),
		hostSecretName(keptWithLogin.CatalogID, "password:carol"),
	} {
		if _, found, err := state.secrets.vault.Get(name); err != nil || found {
			t.Fatalf("%s is still in the vault (err %v)", name, err)
		}
	}
}

// A one-time code seed saved in the host form serves every login the host's
// tabs are asked for: a password that ends in the code is still sent.
func TestAskedLoginUsesTheHostOTPSeedSavedInTheForm(t *testing.T) {
	world, options := newWorld(t)
	options.WallNow = func() time.Time { return time.Unix(59, 0) }
	state := newTestState(t, options)
	state.sshPromptUsername = true
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	host := addStreamHost(state, Host{Label: "Bare", Address: "10.11.11.101", Port: 22, Protocol: protocolSSH, Auth: authPassword})
	state.selectedHostID, state.hostSelections = host.ID, nil
	state.openEditHost()
	state.editor.appendTOTP = true
	state.editor.field(fieldOTP).Insert(testOTPSeed)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving the host form failed: modal=%v error=%q", state.modal, state.dialogError)
	}
	host, _ = state.hostByID(host.ID)
	if !host.AppendTOTP {
		t.Fatal("the host does not append the code")
	}

	session := state.openHostSession(host)
	answerSSHUsername(t, state, "alice")
	session, _ = state.sessionByIDPointer(session.ID)
	if err := state.secrets.vault.Set(state.passwordName(session), "hunter2"); err != nil {
		t.Fatal(err)
	}
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
		status.Endpoint = sshconn.Endpoint{Host: "10.11.11.101", Port: 22, User: "alice"}
		status.Questions = []sshconn.Question{{Secret: true}}
	})
	state.Wake()
	if got := world.conns[0].passwords; len(got) != 1 || got[0] != "hunter2"+testOTPCode {
		t.Fatalf("password with code = %q, modal=%v error=%q", got, state.modal, state.passwordError)
	}
}

// A typed target that was still waiting for its login when the app closed
// waits again after a restore; a link's target keeps this computer's account.
func TestRestoredQuickConnectTabStillAsks(t *testing.T) {
	world, options := newWorld(t)
	first := newTestState(t, options)
	first.hosts = nil
	first.sshPromptUsername = true
	first.restoreConnect = restoreConnectAll
	typeSearch(first, "192.168.3.222")
	first.Click(hitConnect)
	first.Click(hitSSHUsernameCancel)
	first.connectParsed(connection{target: target{host: "10.0.0.3", port: 22}, protocol: protocolSSH})
	first.save()
	dials := len(world.configs)

	state := newTestState(t, options)
	state.Wake()
	if state.modal != modalNone || len(world.configs) != dials+1 || world.configs[dials].Host != "10.0.0.3" {
		t.Fatalf("restore = modal %v dials %+v", state.modal, world.configs[dials:])
	}
	var typed *Session
	for index := range state.sessions {
		if state.sessions[index].host.Address == "192.168.3.222" {
			typed = &state.sessions[index]
		}
	}
	if typed == nil || !typed.restored || !typed.usernameAsked || !typed.host.quickConnect {
		t.Fatalf("the typed tab did not wait for its login: %+v", typed)
	}
	state.reconnect(typed)
	answerSSHUsername(t, state, "alice")
	if len(world.configs) != dials+2 || world.configs[dials+1].User != "alice" {
		t.Fatalf("the restored typed tab did not ask: %+v", world.configs[dials:])
	}
}

// A merge that folds a tab's host into another keeps the login the tab was
// asked for.
func TestMergedHostKeepsTheTabsAskedLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	kept := addUserlessHost(state, "Bare", "10.0.0.1")
	dropped := addUserlessHost(state, "Bare", "10.0.0.1")
	session := state.openHostSession(dropped)
	answerSSHUsername(t, state, "alice")
	state.hosts = state.hosts[:len(state.hosts)-1]
	state.hostDataChanged()
	if _, err := state.foldMergedHosts(savedState{}, []hostMerge{{dropped: dropped, kept: kept}}); err != nil {
		t.Fatal(err)
	}
	session, _ = state.sessionByIDPointer(session.ID)
	if session.HostID != kept.ID || session.host.User != "alice" || !session.host.askedUser {
		t.Fatalf("merged tab = host %d %+v", session.HostID, session.host)
	}
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
	state.Wake()
	state.reconnect(session)
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "alice" {
		t.Fatalf("reconnect after the merge = modal %v dials %+v", state.modal, world.configs)
	}
}

// A configured default username is used as before; only a blank one makes a
// typed target ask, and with the setting off a blank one still means root.
func TestQuickConnectUsesTheDefaultUsernameOrRoot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prompt   bool
		username string
		want     string
	}{
		{"prompt on, default set", true, "deploy", "deploy"},
		{"prompt off, default blank", false, "", "root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.hosts = nil
			state.sshPromptUsername, state.defaultSSHUsername = tc.prompt, tc.username
			typeSearch(state, "192.168.3.222")
			state.Click(hitConnect)
			if state.modal == modalSSHUsername || len(world.configs) != 1 || world.configs[0].User != tc.want {
				t.Fatalf("modal=%v dials=%+v, want a dial as %q", state.modal, world.configs, tc.want)
			}
		})
	}
}

// With the setting on and no default username, a new SSH host is not given
// root: its login field says it is asked, the host is saved without one, and
// connecting asks. With the setting off it is root, as before.
func TestNewSSHHostIsAskedInsteadOfRoot(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername, state.defaultSSHUsername = true, ""
	state.openHostDialog()
	if got, want := state.hostSSHUserHint(), state.messages.FieldUserAskedOnConnect; got != want {
		t.Fatalf("hint = %q, want %q", got, want)
	}
	state.editor.label.Insert("Asked")
	state.editor.address.Insert("asked.example.com")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("submit error = %q", state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.User != "" {
		t.Fatalf("new SSH host user = %q, want none", host.User)
	}
	state.openHostSession(host)
	answerSSHUsername(t, state, "alice")
	if len(world.configs) != 1 || world.configs[0].User != "alice" {
		t.Fatalf("new host did not dial as the answer: %+v", world.configs)
	}

	// A configured default still fills the form while the setting is on.
	state.defaultSSHUsername = "ops"
	state.openHostDialog()
	if got, want := state.hostSSHUserHint(), fmt.Sprintf(state.messages.FieldUserDefaultFmt, "ops"); got != want {
		t.Fatalf("hint with a default = %q, want %q", got, want)
	}
	state.closeModal()

	off := newTestState(t, testOptions(t))
	off.defaultSSHUsername = ""
	off.openHostDialog()
	if got, want := off.hostSSHUserHint(), fmt.Sprintf(off.messages.FieldUserDefaultFmt, defaultSSHHostUser); got != want {
		t.Fatalf("hint with the setting off = %q, want %q", got, want)
	}
}

// The password typed into the New Host form of a host that names no login
// goes to the first login its prompt is answered with, and to no other; the
// host keeps it as its own.
func TestFormPasswordGoesToTheFirstAskedLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername, state.defaultSSHUsername = true, ""
	state.openHostDialog()
	state.editor.label.Insert("Asked")
	state.editor.address.Insert("10.11.11.102")
	state.editor.password.Insert("form-secret")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("submit error = %q", state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.User != "" {
		t.Fatalf("new SSH host user = %q, want none", host.User)
	}
	ask := func(conn *fakeConn, user string) {
		conn.set(func(status *sshconn.Status) {
			status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
			status.Endpoint = sshconn.Endpoint{Host: "10.11.11.102", Port: 22, User: user}
			status.Questions = []sshconn.Question{{Secret: true}}
		})
		state.Wake()
	}
	alice := state.openHostSession(host)
	answerSSHUsername(t, state, "alice")
	ask(world.conns[0], "alice")
	if got := world.conns[0].passwords; len(got) != 1 || got[0] != "form-secret" {
		t.Fatalf("alice was sent %q, want the form's password (modal=%v)", got, state.modal)
	}
	alice, _ = state.sessionByIDPointer(alice.ID)
	if value, found, _ := state.secrets.vault.Get(state.passwordName(alice)); !found || value != "form-secret" {
		t.Fatalf("alice's slot holds %q (found %v)", value, found)
	}
	if value, found, _ := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart)); !found || value != "form-secret" {
		t.Fatalf("the host's own slot holds %q (found %v), want the form's password kept", value, found)
	}

	state.openHostSession(host)
	answerSSHUsername(t, state, "bob")
	ask(world.conns[1], "bob")
	if len(world.conns[1].passwords) != 0 || state.modal != modalPassword {
		t.Fatalf("bob was sent a saved password: %q modal=%v", world.conns[1].passwords, state.modal)
	}
}

// With the prompt on, testing a host that names no login does not dial as the
// account of this computer.
func TestHostTestNeedsALoginWhenThePromptIsOn(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername, state.defaultSSHUsername = true, ""
	state.openHostDialog()
	state.editor.address.Insert("10.11.11.103")
	state.startHostTest()
	if state.hostTest.outcome != hostTestFailed || state.hostTest.message != state.messages.HostTestNoUser || len(world.configs) != 0 {
		t.Fatalf("test outcome %v %q, dials %d; want a failure asking for the username", state.hostTest.outcome, state.hostTest.message, len(world.configs))
	}
	state.editor.user.Insert("alice")
	state.startHostTest()
	if len(world.configs) != 1 || world.configs[0].User != "alice" {
		t.Fatalf("test with a username dialed %+v", world.configs)
	}
}

func TestDeletedFormPasswordIsNeverClaimedAgain(t *testing.T) {
	for _, nextUser := range []string{"alice", "bob"} {
		t.Run(nextUser, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.sshPromptUsername, state.defaultSSHUsername = true, ""
			state.openHostDialog()
			state.editor.label.Insert("Asked")
			state.editor.address.Insert("10.11.11.102")
			state.editor.password.Insert("form-secret")
			state.Click(hitDialogSubmit)
			if state.modal != modalNone {
				t.Fatalf("save: %q", state.dialogError)
			}
			host := state.hosts[len(state.hosts)-1]
			session := state.openHostSession(host)
			answerSSHUsername(t, state, "alice")
			session, _ = state.sessionByIDPointer(session.ID)
			if err := state.secrets.vault.Delete(state.passwordName(session)); err != nil {
				t.Fatal(err)
			}
			// Even the original account must not reclaim the deleted password.
			state.openHostSession(host)
			answerSSHUsername(t, state, nextUser)
			conn := world.conns[len(world.conns)-1]
			conn.set(func(status *sshconn.Status) {
				status.Phase, status.Attempt = sshconn.PhasePasswordPrompt, 1
				status.Endpoint = sshconn.Endpoint{Host: host.Address, Port: host.Port, User: nextUser}
				status.Questions = []sshconn.Question{{Secret: true}}
			})
			state.Wake()
			if len(conn.passwords) != 0 || state.modal != modalPassword {
				t.Fatalf("deleted password offered again: %q modal=%v", conn.passwords, state.modal)
			}
			if value, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart)); err != nil || !found || value != "form-secret" {
				t.Fatalf("host password lost: %q %v %v", value, found, err)
			}
		})
	}
}

func TestExistingAskedPasswordConsumesTheFormPasswordClaim(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	host := addUserlessHost(state, "Asked", "10.11.11.102")
	plain := hostSecretName(host.CatalogID, hostPasswordPart)
	alice := hostSecretName(host.CatalogID, "password:alice")
	if err := state.secrets.vault.Set(plain, "form-secret"); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(alice, "saved-alice"); err != nil {
		t.Fatal(err)
	}
	state.claimHostPassword(hostWithAskedUser(host, "bob"))
	if value, _, err := state.secrets.vault.Get(alice); err != nil || value != "saved-alice" {
		t.Fatalf("existing account overwritten: %q %v", value, err)
	}
	if err := state.secrets.vault.Delete(alice); err != nil {
		t.Fatal(err)
	}
	state.claimHostPassword(hostWithAskedUser(host, "bob"))
	if _, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, "password:bob")); err != nil || found {
		t.Fatalf("original password reassigned after deleting existing account: %v %v", found, err)
	}
}

func startDashboardForHosts(state *State, name string, hosts ...Host) {
	ids := make([]string, len(hosts))
	for i, host := range hosts {
		ids[i] = host.CatalogID
	}
	panel := monitoring.Panel{ID: "panel-" + name, Name: name, Hosts: ids, Interval: 5, Retention: 60}
	state.dashboard.panels = append(state.dashboard.panels, panel)
	state.dashboard.active = panel.ID
	if state.dashboard.running == nil {
		state.dashboard.running = make(map[string]bool)
	}
	state.dashboard.running[panel.ID] = true
	state.reconcileDashboard()
}

func TestDashboardPromptsForSSHUsernameAndKeepsIt(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.120")

	startDashboardForHosts(state, "bare", host)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("dashboard dialed without asking: modal=%v dials=%d", state.modal, len(world.configs))
	}
	_, texts := paintedTexts(state)
	if !contains(texts, "Bare") {
		t.Fatalf("dashboard username prompt did not name the host: %v", texts)
	}

	answerSSHUsername(t, state, "linux-user")
	if state.modal != modalNone || len(world.configs) != 1 || world.configs[0].User != "linux-user" || world.configs[0].Host != "10.11.11.120" {
		t.Fatalf("dashboard did not dial as asked user: modal=%v dials=%+v", state.modal, world.configs)
	}
	if saved, _ := state.hostByID(host.ID); saved.User != "" {
		t.Fatalf("asked username was written to saved host: %+v", saved)
	}

	// Pumping and editing the host label keep the asked username without reconnecting.
	state.pumpDashboard()
	index := state.hostDialogCandidateIndex(host)
	updated := state.hosts[index]
	updated.Label = "Bare Renamed"
	state.replaceHost(index, state.hosts[index], updated)
	state.pumpDashboard()
	if state.modal != modalNone || len(world.configs) != 1 {
		t.Fatalf("pump or label edit prompted or redialed: modal=%v dials=%d", state.modal, len(world.configs))
	}

	// Retrying the dashboard source keeps the asked username without asking again.
	source := state.dashboard.sources[host.CatalogID]
	state.connectDashboardSource(source)
	state.pumpDashboard()
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "linux-user" {
		t.Fatalf("dashboard retry asked again or lost login: modal=%v dials=%+v", state.modal, world.configs)
	}

	// Saving a username on the host overrides the asked username and reconnects as it.
	updated = state.hosts[index]
	updated.User = "ops"
	state.replaceHost(index, state.hosts[index], updated)
	state.pumpDashboard()
	if state.modal != modalNone || len(world.configs) != 3 || world.configs[2].User != "ops" {
		t.Fatalf("saved username did not override asked login: modal=%v dials=%+v", state.modal, world.configs)
	}
}

func TestDashboardSuggestsConnectedTabAskedUsername(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.121")

	session := state.openHostSession(host)
	answerSSHUsername(t, state, "alice")
	world.conns[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	session, _ = state.sessionByIDPointer(session.ID)
	if session.phase != sshconn.PhaseConnected {
		t.Fatalf("interactive session phase = %v, want connected", session.phase)
	}

	startDashboardForHosts(state, "suggest", host)
	if state.modal != modalSSHUsername || len(world.configs) != 1 {
		t.Fatalf("dashboard did not prompt when host has no saved login: modal=%v dials=%d", state.modal, len(world.configs))
	}
	if got := state.sshUsernamePrompt.editor.String(); got != "alice" {
		t.Fatalf("suggested username = %q, want %q", got, "alice")
	}
	state.Click(hitSSHUsernameSubmit)
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "alice" {
		t.Fatalf("confirming suggested username failed: modal=%v dials=%+v", state.modal, world.configs)
	}
}

func TestDashboardCanceledSSHUsernamePromptMarksFailedAndRetryAsksAgain(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	host := addUserlessHost(state, "Bare", "10.11.11.122")

	startDashboardForHosts(state, "cancel", host)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("dashboard dialed without asking: modal=%v dials=%d", state.modal, len(world.configs))
	}
	state.Click(hitSSHUsernameCancel)
	source := state.dashboard.sources[host.CatalogID]
	if state.modal != modalNone || len(world.configs) != 0 || !source.blocked {
		t.Fatalf("cancel did not stop dashboard source: modal=%v dials=%d blocked=%v", state.modal, len(world.configs), source.blocked)
	}
	if snap, _ := state.dashboard.engine.Read(state.dashboard.panels[0].ID, host.CatalogID, 60, 0); snap.Status != monitoring.Failed {
		t.Fatalf("canceled dashboard status = %v, want failed", snap.Status)
	}
	state.pumpDashboard()
	if state.modal != modalNone || len(world.configs) != 0 {
		t.Fatalf("pump reopened canceled prompt or dialed: modal=%v dials=%d", state.modal, len(world.configs))
	}
	state.activeSection = sectionDashboard
	state.Click(hitDashboardRetryList.At(int(host.ID)))
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("retry did not prompt again: modal=%v dials=%d", state.modal, len(world.configs))
	}
	answerSSHUsername(t, state, "bob")
	if len(world.configs) != 1 || world.configs[0].User != "bob" {
		t.Fatalf("retry did not dial as bob: %+v", world.configs)
	}
}

func TestDashboardPromptsMultipleHostsInOrderAndHonorsSavedLoginEdit(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sshPromptUsername = true
	first := addStreamHost(state, Host{CatalogID: "host-c", Label: "First", Address: "10.11.11.123", Port: 22, Protocol: protocolSSH})
	second := addStreamHost(state, Host{CatalogID: "host-a", Label: "Second", Address: "10.11.11.124", Port: 22, Protocol: protocolSSH})
	panel := monitoring.Panel{ID: "panel-multi", Name: "multi", Hosts: []string{first.CatalogID, "host-b-missing", second.CatalogID}, Interval: 5, Retention: 60}
	state.dashboard.panels = append(state.dashboard.panels, panel)
	state.dashboard.active = panel.ID
	if state.dashboard.running == nil {
		state.dashboard.running = make(map[string]bool)
	}
	state.dashboard.running[panel.ID] = true
	state.reconcileDashboard()
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatalf("multi dashboard did not prompt: modal=%v dials=%d", state.modal, len(world.configs))
	}
	firstSession := state.dashboard.sources[first.CatalogID].session.ID
	secondSession := state.dashboard.sources[second.CatalogID].session.ID
	if state.modalSession != firstSession {
		t.Fatalf("first dashboard prompt session = %d, want %d", state.modalSession, firstSession)
	}
	answerSSHUsername(t, state, "alice")
	if state.modal != modalSSHUsername || state.modalSession != secondSession || len(world.configs) != 1 {
		t.Fatalf("second dashboard host did not prompt next: modal=%v session=%d want=%d dials=%d", state.modal, state.modalSession, secondSession, len(world.configs))
	}
	// Editing the waiting host to save a username closes the prompt and dials with it.
	index := state.hostDialogCandidateIndex(second)
	updated := state.hosts[index]
	updated.User = "ops"
	state.replaceHost(index, state.hosts[index], updated)
	state.pumpDashboard()
	if state.modal != modalNone || len(world.configs) != 2 || world.configs[1].User != "ops" {
		t.Fatalf("saving username while waiting did not close prompt and dial: modal=%v dials=%+v", state.modal, world.configs)
	}
}

func TestHostPromptUsernameRequiresFreshLogin(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.defaultSSHUsername = "default-user"
	state.restoreConnect = restoreConnectAll
	state.openHostDialog()
	state.editor.label.Insert("Rotating")
	state.editor.address.Insert("rotating.example.com")
	state.Click(hitDialogPromptUsername)
	state.Click(hitDialogTest)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatal("Test Connection used a default login")
	}
	state.Click(hitSSHUsernameCancel)
	if state.modal != modalNewHost || len(world.configs) != 0 {
		t.Fatal("cancelling the username prompt lost the draft or dialed")
	}
	state.Click(hitDialogTest)
	answerSSHUsername(t, state, "trial")
	if state.modal != modalNewHost || len(world.configs) != 1 || world.configs[0].User != "trial" {
		t.Fatal("Test Connection did not use the temporary login and return to the form")
	}
	state.Click(hitDialogSubmit)
	host := state.hosts[len(state.hosts)-1]
	if host.User != "" || !host.PromptUsername {
		t.Fatalf("saved login = %q, prompt = %v", host.User, host.PromptUsername)
	}
	s := state.openHostSession(host)
	if len(world.configs) != 1 {
		t.Fatal("dialed before the answer")
	}
	answerSSHUsername(t, state, "first-temporary")
	if len(world.configs) != 2 || world.configs[1].User != "first-temporary" {
		t.Fatal("wrong first login")
	}
	first := state.passwordName(s)
	if strings.Contains(first, "first-temporary") {
		t.Fatal("the password key contains the temporary login")
	}
	world.conns[1].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseFailed })
	state.Wake()
	if s.reconnectPending {
		t.Fatal("scheduled an unattended login")
	}
	state.reconnect(s)
	if state.modal != modalSSHUsername || state.sshUsernamePrompt.editor.String() != "" || len(world.configs) != 2 {
		t.Fatal("a reconnect reused the first login")
	}
	answerSSHUsername(t, state, "second-temporary")
	if len(world.configs) != 3 || world.configs[2].User != "second-temporary" || state.passwordName(s) == first {
		t.Fatal("reconnect did not separate the two accounts")
	}
	saved := state.snapshot()
	if len(saved.Sessions) != 1 || saved.Sessions[0].User != "" {
		t.Fatal("saved a temporary login for restore")
	}
	state.save()
	reopened := newTestState(t, options)
	reopened.Wake()
	if len(reopened.sessions) != 1 || !reopened.sessions[0].restored || reopened.modal != modalNone || len(world.configs) != 3 {
		t.Fatalf("restore did not wait: sessions=%d modal=%v dials=%d", len(reopened.sessions), reopened.modal, len(world.configs))
	}
	reopened.reconnect(&reopened.sessions[0])
	answerSSHUsername(t, reopened, "third-temporary")
	if len(world.configs) != 4 || world.configs[3].User != "third-temporary" {
		t.Fatal("restored tab did not use the new login")
	}
}

func TestHostPromptUsernameOverridesIdentity(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "shared", Name: "Team", User: "ops"}}
	host := addStreamHost(state, Host{Label: "Rotating", Address: "rotating.example.com", Port: 22, Protocol: protocolSSH, PromptUsername: true, Credential: "shared"})
	if config, _, ok := state.hostCatalog.sshConfigFor(host, host, state.connectionEnv(nil)); ok || config.Host != "" {
		t.Fatal("an unattended dial can fall back to a stored account")
	}
	state.openSessionLogHost(sessionlog.Record{Account: "former"}, host)
	if state.sshUsernamePrompt.editor.String() != "" {
		t.Fatal("offered an old account")
	}
	answerSSHUsername(t, state, "other")
	if len(world.configs) != 1 || world.configs[0].User != "other" || state.passwordShared(&state.sessions[0]) {
		t.Fatal("an unrelated account inherited the identity's password")
	}
	startDashboardForHosts(state, "rotating", host)
	if state.sshUsernamePrompt.editor.String() != "" {
		t.Fatal("dashboard borrowed the terminal's login")
	}
	answerSSHUsername(t, state, "ops")
	source := state.dashboard.sources[host.CatalogID]
	if len(world.configs) != 2 || world.configs[1].User != "ops" || !state.passwordShared(&source.session) {
		t.Fatal("the matching account lost its shared identity")
	}
	state.connectDashboardSource(source)
	state.Click(hitSSHUsernameCancel)
	if len(world.configs) != 2 || !source.blocked {
		t.Fatal("dashboard retried without a fresh answer")
	}
}

func TestHostPromptUsernamePreservesFixedAccount(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.label.Insert("Operations")
	state.editor.address.Insert("ops.example.com")
	state.editor.user.Insert("ops")
	state.editor.password.Insert("fixed-password")
	state.Click(hitDialogSubmit)
	id := state.hosts[len(state.hosts)-1].ID
	state.openEditHostID(id)
	state.Click(hitDialogPromptUsername)
	state.Click(hitDialogSubmit)
	state = newTestState(t, options)
	host := state.hosts[len(state.hosts)-1]
	s := state.openHostSession(host)
	answerSSHUsername(t, state, "visitor")
	if len(world.configs) != 1 || world.configs[0].User != "visitor" {
		t.Fatal("the fixed login overrode the prompt")
	}
	if _, found, err := state.secrets.vault.Get(state.passwordName(s)); err != nil || found {
		t.Fatal("the fixed password was assigned to the visitor")
	}
	state.openEditHostID(host.ID)
	state.Click(hitDialogPromptUsername)
	state.Click(hitDialogSubmit)
	state = newTestState(t, options)
	host = state.hosts[len(state.hosts)-1]
	if host.User != "ops" || host.PromptUsername {
		t.Fatal("turning off the prompt did not restore the previous login")
	}
	if value, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart)); err != nil || !found || value != "fixed-password" {
		t.Fatal("the fixed password was lost")
	}
}

func TestHostPromptUsernameForOwnedSFTP(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Files", Address: "files.example.com", Port: 22, Protocol: protocolSSH, PromptUsername: true})
	w := state.ensureSFTPWorkspace()
	tab := w.openRemoteTabFromHost(1, host, "", false)
	if state.modal != modalSSHUsername || len(world.configs) != 0 {
		t.Fatal("file tab dialed before asking")
	}
	state.Click(hitSSHUsernameCancel)
	if !tab.canReconnectOwned() || len(world.configs) != 0 {
		t.Fatal("cancelled file tab cannot retry")
	}
	tab.dialOwned(false)
	answerSSHUsername(t, state, "files-user")
	if len(world.configs) != 1 || world.configs[0].User != "files-user" {
		t.Fatal("file tab used the wrong account")
	}
}

// The SSH account is fixed before the password dialog opens. A selected
// identity must never send its password to the system fallback account.
func TestSSHPasswordSourceReplacesOnlyTheSystemLogin(t *testing.T) {
	for _, tc := range []struct {
		name, login  string
		bind, refuse bool
	}{
		{name: "terminal", bind: true},
		{name: "refused", bind: true, refuse: true},
		{name: "files"},
		{name: "dashboard"},
		{name: "explicit", login: "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.systemUser = "local"
			host := addStreamHost(state, Host{Label: "Imported", Protocol: protocolSSH, Address: "server.example", User: tc.login, Port: 2222})
			entry := credential{ID: "lab", Name: "Lab", User: "remote"}
			state.credentials = []credential{entry}
			secret := credentialSecretName(entry.ID)
			if err := state.secrets.vault.Set(secret, "shared"); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "files":
				state.ensureSFTPWorkspace().openRemoteTabFromHost(1, host, "", false)
			case "dashboard":
				startDashboardForHosts(state, "lab", host)
			default:
				state.openHostSession(host)
			}
			ask := func(dial, attempt int, jump bool) {
				c := world.configs[dial]
				world.conns[dial].set(func(s *sshconn.Status) {
					s.Phase, s.Attempt, s.Round = sshconn.PhasePasswordPrompt, attempt, 1
					s.Questions = []sshconn.Question{{Secret: true}}
					s.Endpoint = sshconn.Endpoint{Host: c.Host, Port: c.Port, User: c.User}
					s.EndpointRole = sshconn.EndpointTarget
					if jump {
						s.Endpoint.Host, s.EndpointRole = "jump.example", sshconn.EndpointProxyJump
					}
				})
				state.Wake()
			}
			ask(0, 1, false)
			first := world.conns[0]
			before := state.passwordDescription
			state.Click(hitPasswordCredentialItems.At(0))
			if tc.login != "" {
				state.Click(hitPasswordSubmit)
				if len(world.conns) != 1 || len(first.passwords) != 1 || first.passwords[0] != "shared" {
					t.Fatal("an explicit host login equal to the system user was replaced")
				}
				return
			}
			if !strings.Contains(state.passwordDescription, "remote@") || len(world.conns) != 1 {
				t.Fatal("the dialog must preview the new login without dialing")
			}
			state.Click(hitPasswordCredentialOwn)
			if state.passwordDescription != before || first.canceled != 0 {
				t.Fatal("clearing the selection did not restore the original login")
			}
			state.Click(hitPasswordCredentialItems.At(0))
			if tc.bind {
				state.Click(hitPasswordSave)
			}
			state.Click(hitPasswordSubmit)
			if first.canceled != 1 || len(first.answers) != 0 || len(world.configs) != 2 || world.configs[1].User != entry.User {
				t.Fatal("the original connection was answered or the new login was not dialed exactly once")
			}
			second := world.conns[1]
			if tc.name == "terminal" {
				ask(1, 1, true)
				if state.modal != modalPassword || len(second.answers) != 0 {
					t.Fatal("target identity answered a jump host")
				}
				typeInto(state, hitPasswordField, "jump")
				state.Click(hitPasswordSubmit)
			}
			ask(1, 1, false)
			if state.modal != modalNone || len(second.passwords) == 0 || second.passwords[len(second.passwords)-1] != "shared" {
				t.Fatal("the new target did not receive the selected password automatically")
			}
			if saved, _ := state.hostByID(host.ID); saved.Credential != "" || saved.User != "" {
				t.Fatal("an identity was saved before authentication")
			}
			if tc.refuse {
				ask(1, 2, false)
				if state.modal != modalPassword || len(second.passwords) != 1 || len(world.conns) != 2 {
					t.Fatal("a refusal must offer a manual retry without replaying the identity")
				}
				if _, found, err := state.secrets.vault.Get(secret); err != nil || !found {
					t.Fatal("a refusal removed the shared password")
				}
				typeInto(state, hitPasswordField, "replacement")
				state.Click(hitPasswordSubmit)
			}
			if tc.name == "files" || tc.name == "dashboard" {
				return
			}
			second.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.Wake()
			saved, _ := state.hostByID(host.ID)
			if saved.User != "" || (saved.Credential == entry.ID) != (tc.bind && !tc.refuse) {
				t.Fatal("only an accepted identity explicitly selected for saving should be bound")
			}
		})
	}
}
