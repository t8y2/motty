package workbench

import (
	"testing"

	"motty/internal/sshconn"
	"motty/internal/vault"
)

func bindSudoTestCredential(state *State, session *Session, id string) {
	host := session.host
	host.Credential = id
	state.replaceHost(state.hostIndex(host.ID), session.host, host)
}

func TestSudoPasswordCandidates(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.credentials = []credential{
		{ID: "other", Name: "Another account", User: "root"},
		{ID: "key", Name: "Key", Auth: authPrivateKey, Key: "test-key"},
		{ID: "any", Name: "Password only"},
		{ID: "bound", Name: "Operations", User: session.endpoint.User},
	}
	if err := state.secrets.vault.Apply([]vault.Change{
		{Name: state.passwordName(session), Value: "fictional-host"},
		{Name: credentialSecretName("other"), Value: "fictional-other"},
		{Name: credentialSecretName("key"), Value: "obsolete"},
		{Name: credentialSecretName("any"), Value: "fictional-any"},
		{Name: credentialSecretName("bound"), Value: "fictional-bound"},
	}); err != nil {
		t.Fatal(err)
	}
	got := state.sudoPasswordCandidates(session)
	if len(got) != 3 || !got[0].host || got[0].name != session.host.Label || got[0].detail != session.endpoint.User ||
		got[1].credentialID != "any" || got[2].credentialID != "bound" {
		t.Fatal("want the host first, followed by password-only and matching identities")
	}
	bindSudoTestCredential(state, session, "bound")
	got = state.sudoPasswordCandidates(session)
	if len(got) != 2 || !got[0].host || got[0].credentialID != "bound" || got[1].credentialID != "any" {
		t.Fatal("the host's shared identity must appear exactly once")
	}
	bindSudoTestCredential(state, session, "other")
	got = state.sudoPasswordCandidates(session)
	if len(got) != 2 || got[0].credentialID != "any" || got[1].credentialID != "bound" {
		t.Fatal("a host binding must not offer another account's password")
	}
	session.role = sshconn.EndpointProxyJump
	if len(state.sudoPasswordCandidates(session)) != 0 {
		t.Fatal("a jump host must not supply the target's sudo password")
	}
}

func TestSudoPasswordPickerUnavailable(t *testing.T) {
	for _, change := range []string{"locked", "removed", "key", "account", "bound-account", "missing", "rotated", "undo"} {
		t.Run(change, func(t *testing.T) {
			state, _, fake, _ := liveSession(t)
			session := &state.sessions[0]
			session.conn = &archiveSudoTestConn{fakeConn: fake}
			state.credentials = []credential{{ID: "shared", Name: "Operations", User: session.endpoint.User}}
			if change == "bound-account" {
				bindSudoTestCredential(state, session, "shared")
			}
			name := credentialSecretName("shared")
			v := state.secrets.vault
			if err := v.Set(name, "fictional-shared"); err != nil {
				t.Fatal(err)
			}
			state.toggleRemoteLogSudo(session)
			d := &state.sudoSFTP
			if len(d.picker.candidates) != 1 {
				t.Fatal("missing shared password")
			}
			row := d.picker.candidates[0]
			state.pickSudoPassword(d, row)
			if d.password.String() != "fictional-shared" {
				t.Fatal("password was not filled")
			}
			switch change {
			case "locked":
				v.DropKeyForTests()
			case "removed":
				state.credentials = nil
			case "key":
				state.credentials[0].Auth, state.credentials[0].Key = authPrivateKey, "test-key"
			case "account", "bound-account":
				state.credentials[0].User = "another"
			case "missing":
				if err := v.Delete(name); err != nil {
					t.Fatal(err)
				}
			case "rotated":
				if err := v.Set(name, "replacement"); err != nil {
					t.Fatal(err)
				}
			case "undo":
				d.password.Insert("!")
				d.password.Undo()
				v.DropKeyForTests()
			}
			state.submitSudoSFTP()
			if session.sudoCommands || state.modal != modalSudoSFTP || d.password.String() != "" || d.row.Error == "" {
				t.Fatal("a stale selection must be cleared and leave manual entry available")
			}
			if change != "rotated" {
				state.pickSudoPassword(d, row)
				if d.password.String() != "" {
					t.Fatal("stale row filled a password")
				}
			}
			d.password.Insert("manual")
			state.submitSudoSFTP()
			if !session.sudoCommands || session.sudoPassword != "manual" {
				t.Fatal("manual entry failed")
			}
			if change == "locked" && v.KeyLoaded() {
				t.Fatal("the picker unlocked the vault")
			}
		})
	}
}

func TestSudoPasswordPickerRefreshesHostBinding(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session := &state.sessions[0]
	session.conn = &archiveSudoTestConn{fakeConn: fake}
	state.credentials = []credential{{ID: "shared", Name: "Operations", User: session.endpoint.User}}
	if err := state.secrets.vault.Apply([]vault.Change{
		{Name: state.passwordName(session), Value: "fictional-host"},
		{Name: credentialSecretName("shared"), Value: "fictional-shared"},
	}); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoCommands(session, false)
	d := &state.sudoSFTP
	if len(d.picker.candidates) != 2 || !d.picker.candidates[0].host {
		t.Fatal("expected the host password and a shared identity")
	}

	// The host switched to a shared identity while the menu was open.
	bindSudoTestCredential(state, session, "shared")
	state.pickSudoPassword(d, d.picker.candidates[0])
	if d.password.String() != "" || d.row.Error == "" ||
		len(d.picker.candidates) != 1 || d.picker.candidates[0].credentialID != "shared" {
		t.Fatal("the stale host row should be rejected and the list refreshed")
	}
	state.pickSudoPassword(d, d.picker.candidates[0])
	if d.password.String() != "fictional-shared" || d.row.Error != "" || session.sudoCommands {
		t.Fatal("the refreshed identity should be selectable without reopening the dialog")
	}

	// Removing that identity before confirmation restores the host's own password.
	state.credentials = nil
	state.submitSudoSFTP()
	if state.modal != modalSudoSFTP || session.sudoCommands || d.password.String() != "" || d.row.Error == "" {
		t.Fatal("confirmation should reject and clear the removed identity")
	}
	if len(d.picker.candidates) != 1 || !d.picker.candidates[0].host || d.picker.candidates[0].credentialID != "" {
		t.Fatal("expected only the host's own password after the identity was removed")
	}
	state.pickSudoPassword(d, d.picker.candidates[0])
	if d.password.String() != "fictional-host" || d.row.Error != "" || session.sudoCommands {
		t.Fatal("the refreshed host password should still require confirmation")
	}
	state.submitSudoSFTP()
	if !session.sudoCommands || session.sudoPassword != "fictional-host" {
		t.Fatal("confirmation did not use the reselected host password")
	}
}

func TestSudoPasswordPickerRechecksSavedHost(t *testing.T) {
	for _, tc := range []struct {
		change, stage string
		keepPassword  bool
	}{
		{"address", "pick", false},
		{"address", "submit", false},
		{"account", "pick", false},
		{"account", "submit", false},
		{"port", "pick", false},
		// An unchanged password must also be rejected when its owner changes.
		{"account", "submit-unchanged", true},
		{"dashboard-address", "submit", true},
		{"dashboard-binding", "submit", true},
	} {
		t.Run(tc.change+"/"+tc.stage, func(t *testing.T) {
			state, _, fake, _ := liveSession(t)
			session := &state.sessions[0]
			session.conn = &archiveSudoTestConn{fakeConn: fake}
			if tc.change == "dashboard-address" || tc.change == "dashboard-binding" {
				// Monitoring holds a separate copy of the host, even after a catalog edit.
				source := &dashboardSource{session: Session{
					ID: 901, host: session.host, endpoint: session.endpoint, phase: session.phase, conn: session.conn,
				}}
				state.dashboard.sources = map[string]*dashboardSource{session.host.CatalogID: source}
				session = &source.session
			}
			state.credentials = []credential{{ID: "shared", Name: "Operations", User: session.endpoint.User}}
			name := state.passwordName(session)
			if err := state.secrets.vault.Apply([]vault.Change{
				{Name: name, Value: "fictional-original"},
				{Name: credentialSecretName("shared"), Value: "fictional-shared"},
			}); err != nil {
				t.Fatal(err)
			}
			state.toggleSudoCommands(session, false)
			d := &state.sudoSFTP
			if len(d.picker.candidates) != 2 || !d.picker.candidates[0].host {
				t.Fatal("expected the original host and a matching shared identity")
			}
			row := d.picker.candidates[0]
			beforeSubmit := tc.stage != "pick"
			if beforeSubmit {
				state.pickSudoPassword(d, row)
				if d.password.String() != "fictional-original" {
					t.Fatal("the original host password was not filled")
				}
			}

			// The catalog ID and the live SSH connection both survive the edit.
			host := session.host
			switch tc.change {
			case "address", "dashboard-address":
				host.Address = "elsewhere.example"
			case "dashboard-binding":
				host.Credential = "shared"
			case "port":
				host.Port++
			case "account":
				host.User = "other"
			}
			state.replaceHost(state.hostIndex(host.ID), session.host, host)
			if session.conn != d.transport.conn || session.endpoint != d.endpoint || session.phase != sshconn.PhaseConnected {
				t.Fatal("the original SSH connection must stay open through the edit")
			}
			if !tc.keepPassword {
				if err := state.secrets.vault.Set(name, "fictional-replacement"); err != nil {
					t.Fatal(err)
				}
			}
			if beforeSubmit {
				state.submitSudoSFTP()
			} else {
				state.pickSudoPassword(d, row)
			}
			if state.modal != modalSudoSFTP || session.sudoCommands || d.password.String() != "" || d.row.Error == "" {
				t.Fatal("the edited host supplied a password to the original SSH connection")
			}
			if len(d.picker.candidates) != 1 || d.picker.candidates[0].host || d.picker.candidates[0].credentialID != "shared" {
				t.Fatal("only the matching shared identity should remain")
			}
			state.pickSudoPassword(d, d.picker.candidates[0])
			if d.password.String() != "fictional-shared" || session.sudoCommands {
				t.Fatal("a matching shared identity should still be selectable")
			}
		})
	}
}

func TestSudoPasswordPickerUsesTheAskedLogin(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session := &state.sessions[0]
	session.conn = &archiveSudoTestConn{fakeConn: fake}
	host := session.host
	host.PromptUsername, host.User = true, ""
	state.replaceHost(state.hostIndex(host.ID), session.host, host)
	session.host = hostWithAskedUser(host, session.endpoint.User)
	if err := state.secrets.vault.Set(state.passwordName(session), "fictional-account"); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoCommands(session, false)
	d := &state.sudoSFTP
	if len(d.picker.candidates) != 1 || !d.picker.candidates[0].host {
		t.Fatal("a per-connection username should keep its own saved password")
	}
	state.pickSudoPassword(d, d.picker.candidates[0])
	if d.password.String() != "fictional-account" {
		t.Fatal("the catalog's empty username hid the authenticated account")
	}
}

func TestSudoPasswordPickerManualAndPasswordless(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session := &state.sessions[0]
	session.conn = &archiveSudoTestConn{fakeConn: fake}
	state.toggleSudoCommands(session, false)
	if len(state.sudoSFTP.picker.candidates) != 0 {
		t.Fatal("empty vault offered a password")
	}
	state.submitSudoSFTP()
	if !session.sudoCommands || session.sudoPassword != "" {
		t.Fatal("passwordless sudo failed")
	}
	state.toggleSudoCommands(session, false)
	name := state.passwordName(session)
	if err := state.secrets.vault.Set(name, "fictional-login"); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoCommands(session, false)
	d := &state.sudoSFTP
	state.pickSudoPassword(d, d.picker.candidates[0])
	state.submitSudoSFTP()
	if !session.sudoCommands || session.sudoPassword != "fictional-login" {
		t.Fatal("confirmation did not use the chosen password")
	}
	state.toggleSudoCommands(session, false)
	if session.sudoCommands || session.sudoPassword != "" {
		t.Fatal("turning off sudo retained the password")
	}
	state.secrets.vault.DropKeyForTests()
	state.toggleSudoCommands(session, false)
	if len(d.picker.candidates) != 0 || state.secrets.vault.KeyLoaded() {
		t.Fatal("a locked vault should not be opened")
	}
}

func TestSudoPasswordPickerDashboardSource(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	active := &state.sessions[0]
	source := &dashboardSource{session: Session{
		ID: 901, host: active.host, endpoint: active.endpoint, phase: sshconn.PhaseConnected,
		conn: &archiveSudoTestConn{fakeConn: fake},
	}}
	state.dashboard.sources = map[string]*dashboardSource{active.host.CatalogID: source}
	if err := state.secrets.vault.Set(state.passwordName(&source.session), "fictional-dashboard"); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoCommands(&source.session, false)
	d := &state.sudoSFTP
	if !d.dashboard || len(d.picker.candidates) != 1 {
		t.Fatal("the dashboard did not offer its host password")
	}
	state.pickSudoPassword(d, d.picker.candidates[0])
	if source.session.sudoCommands || active.sudoCommands {
		t.Fatal("picking should not elevate monitoring")
	}
	state.submitSudoSFTP()
	if !source.session.sudoCommands || source.session.sudoPassword != "fictional-dashboard" || active.sudoCommands {
		t.Fatal("confirmation did not stay with the monitoring source")
	}
}

func TestSudoPasswordPickerBorrowedFilePane(t *testing.T) {
	state, source, w, _, tab, remote, _ := openSFTPWorkspaceFixture(t)
	fake := source.conn.(*fakeConn)
	source.conn = &archiveSudoTestConn{fakeConn: fake, remote: remote}
	tab.syncBorrowedConnection()
	other := w.openRemoteTabFromSessionAt(1, source, "", false, false)
	w.selectPaneTab(1, tab.id)
	waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && !other.view.busy })
	if err := state.secrets.vault.Set(state.passwordName(source), "fictional-pane"); err != nil {
		t.Fatal(err)
	}
	state.toggleSudoSFTP(&tab.session, tab.view)
	d := &state.sudoSFTP
	if state.modal != modalSudoSFTP || w.sudoSFTPOpen || len(d.picker.candidates) != 1 {
		t.Fatal("the embedded file pane did not use the main window dialog")
	}
	row := d.picker.candidates[0]
	w.selectPaneTab(1, other.id)
	state.pickSudoPassword(d, row)
	if d.password.String() != "" {
		t.Fatal("a hidden tab supplied a password to a different pane")
	}
	w.selectPaneTab(1, tab.id)
	state.pickSudoPassword(d, row)
	if d.password.String() != "fictional-pane" {
		t.Fatal("the original pane could not use its own password")
	}
	// The terminal reconnected before the file tab processed the change.
	source.conn = &archiveSudoTestConn{fakeConn: fake, remote: remote}
	state.submitSudoSFTP()
	if tab.view.sudo || other.view.sudo || source.files.sudo || d.password.String() != "" {
		t.Fatal("a file tab used a stale borrowed connection")
	}
}

func TestSudoPasswordPickerRejectsChangedTarget(t *testing.T) {
	for _, change := range []string{"tab", "reconnect", "generation", "disconnected", "endpoint", "account", "files", "transfer", "busy", "dedicated", "logs", "dashboard"} {
		t.Run(change, func(t *testing.T) {
			state, session, fake, remote := openTestSFTP(t)
			conn := &archiveSudoTestConn{fakeConn: fake, remote: remote}
			session.conn = conn
			view := session.files
			if err := state.secrets.vault.Set(state.passwordName(session), "fictional-first"); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "logs":
				state.toggleRemoteLogSudo(session)
			case "dashboard":
				source := &dashboardSource{session: Session{
					ID: 901, phase: sshconn.PhaseConnected, host: session.host, endpoint: session.endpoint, conn: conn,
				}}
				state.dashboard.sources = map[string]*dashboardSource{session.host.CatalogID: source}
				session = &source.session
				state.toggleSudoCommands(session, false)
			default:
				state.toggleSudoSFTP(session, view)
			}
			d := &state.sudoSFTP
			if len(d.picker.candidates) != 1 {
				t.Fatal("expected one host password")
			}
			row := d.picker.candidates[0]
			state.pickSudoPassword(d, row)
			if d.password.String() != "fictional-first" {
				t.Fatal("the original target was rejected")
			}
			switch change {
			case "tab":
				state.activeSessionID++
			case "reconnect", "logs", "dashboard":
				session.conn = &archiveSudoTestConn{fakeConn: fake, remote: remote}
			case "disconnected":
				fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
			case "generation":
				fake.set(func(status *sshconn.Status) { status.ConnectionGeneration++ })
			case "endpoint":
				session.endpoint.User = "other"
			case "account":
				fake.set(func(status *sshconn.Status) { status.Endpoint = sshconn.Endpoint{Host: "other.example", User: "other"} })
			case "files":
				session.files = &sftpView{}
				defer func() { session.files = view }()
			case "transfer":
				session.host.Transfer = transferSCP
			case "busy":
				view.busy = true
			case "dedicated":
				view.dedicated = &sftpDedicated{conn: &archiveSudoTestConn{fakeConn: fake}, ready: true}
				defer func() { view.dedicated = nil }()
			}
			state.submitSudoSFTP()
			if session.sudoCommands || view.sudo || state.sessions[0].sudoCommands || d.password.String() != "" {
				t.Fatal("sudo confirmed for a stale or busy target")
			}
		})
	}
}
