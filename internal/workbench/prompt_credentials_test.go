package workbench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	"motty/internal/ftpclient"
	"motty/internal/i18n"
	"motty/internal/rfb"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestHostPromptCredentialsRoundTrip(t *testing.T) {
	for name, protocol := range map[string]hostProtocol{"Telnet": protocolTelnet, "RDP": protocolRDP, "VNC": protocolVNC, "FTP": protocolFTP} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			state := newTestState(t, options)
			state.openHostDialog()
			state.editor.setProtocol(protocol)
			state.editor.label.Insert("Test")
			state.editor.address.Insert("test.example")
			canvas, _ := paintedTexts(state)
			if _, ok := hitByID(canvas, hitDialogPromptCredentials); !ok || state.editor.promptCredentials || state.hostTestAvailable() {
				t.Fatal("missing opt-in checkbox, enabled by default or offered an SSH test")
			}
			if protocol == protocolRDP {
				state.Click(hitDialogSubmit)
				if state.dialogError != state.messages.Desktop.ErrRDPUser {
					t.Fatal("a fixed RDP host still needs an account")
				}
			}
			state.editor.user.Insert("fixed")
			state.editor.password.Insert("kept")
			state.Click(hitDialogSubmit)
			if state.modal != modalNone {
				t.Fatal(state.dialogError)
			}
			host := state.hosts[len(state.hosts)-1]
			secret, _ := hostPasswordSecretName(host)
			for _, enabled := range []bool{true, false} {
				state.openEditHostID(host.ID)
				if state.editor.promptCredentials == enabled {
					t.Fatal("unexpected initial checkbox state")
				}
				state.Click(hitDialogPromptCredentials)
				state.Click(hitDialogSubmit)
				if state.modal != modalNone {
					t.Fatal(state.dialogError)
				}
				state = newTestState(t, options)
				saved, ok := state.hostByCatalogID(host.CatalogID)
				if !ok || saved.PromptCredentials != enabled || saved.PromptUsername || saved.User != "fixed" {
					t.Fatal("toggling only the checkbox did not round trip")
				}
				if value, found, err := state.secrets.vault.Get(secret); err != nil || !found || value != "kept" {
					t.Fatal("the fixed account lost its password")
				}
				raw, err := json.Marshal(saved.transport())
				if err != nil || bytes.Contains(raw, []byte("prompt_credentials")) != enabled {
					t.Fatal("disabled option changed the legacy record")
				}
				host = saved
			}
		})
	}
}

func TestHostPromptCredentialsPasswordField(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
		viaSSH   bool
	}{
		{"Telnet", protocolTelnet, false}, {"RDP", protocolRDP, false},
		{"VNC", protocolVNC, false}, {"VNC via SSH", protocolVNC, true}, {"FTP", protocolFTP, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.editor.setProtocol(tc.protocol)
			state.editor.viaSSH = tc.viaSSH
			state.editor.password.Insert("fixed-secret")
			driver := modalEventDriverSize(t, state, 1400, 900)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			clickPaintedHit(t, driver, hitDialogPassword)
			clickPaintedHit(t, driver, hitDialogPromptCredentials)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			input := paintedHit(t, driver, hitDialogPassword)
			if input.Role != gfx.RoleTextField || !input.Disabled || input.Value != "" || state.EditorFor(hitDialogPassword) != nil {
				t.Fatal("expected an empty disabled password field without an editable secret")
			}
			// Neither the field nor its label should move focus to the hidden draft.
			for _, hit := range driver.Snapshot().Hits {
				if hit.ID != hitDialogPassword {
					continue
				}
				if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				if driver.Snapshot().Focused == hitDialogPassword {
					t.Fatal("disabled password took focus")
				}
			}
			previous, next := hitDialogPort, hitDialogPromptCredentials
			if tc.viaSSH {
				previous = hitDialogUser // the SSH account is still editable
			}
			if tc.protocol == protocolTelnet {
				next = state.editor.form.choiceIDs.backspace
				keys := paintedHit(t, driver, next)
				prompt := paintedHit(t, driver, hitDialogPromptCredentials)
				if prompt.Bounds.Y < keys.Bounds.Bottom() {
					t.Fatal("the Telnet credential checkbox overlaps the keyboard settings")
				}
			}
			clickPaintedHit(t, driver, previous)
			if err := driver.Key(gfx.KeyTab, 0); err != nil {
				t.Fatal(err)
			}
			if driver.Snapshot().Focused != next {
				t.Error("Tab did not skip the disabled login fields")
			}
			if err := driver.Key(gfx.KeyTab, gfx.ModifierShift); err != nil {
				t.Fatal(err)
			}
			if driver.Snapshot().Focused != previous {
				t.Error("Shift+Tab did not return to the previous editable field")
			}
			clickPaintedHit(t, driver, hitDialogPromptCredentials)
			clickPaintedHit(t, driver, hitDialogPassword)
			if driver.Snapshot().Focused != hitDialogPassword || state.editor.password.String() != "fixed-secret" {
				t.Fatal("switching back did not restore the editable password")
			}
		})
	}
}

func TestPromptCredentialsRDPWithoutSavedUser(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolRDP)
	state.editor.label.Insert("Windows")
	state.editor.address.Insert("windows.example")
	state.editor.password.Insert("hidden-draft")
	state.Click(hitDialogPromptCredentials)
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatal(state.dialogError)
	}
	state = newTestState(t, options)
	host := state.hosts[len(state.hosts)-1]
	if !host.PromptCredentials || host.User != "" || host.Protocol != protocolRDP {
		t.Fatal("unable to save an RDP host that will prompt for a Windows user")
	}
	if _, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart)); err != nil || found {
		t.Fatal("saved a password from the disabled field")
	}
	s := state.openHostSession(host)
	answerSSHUsername(t, state, "CORP\\")
	if state.modal != modalSSHUsername || state.sshUsernamePrompt.err == "" || s.conn != nil {
		t.Fatal("accepted an empty Windows account")
	}
	state.Click(hitSSHUsernameCancel)
	if s.conn != nil || !state.canReconnect(s) {
		t.Fatal("cancelling before dialing did not leave the tab ready to retry")
	}
}

func TestPromptCredentialsCancelsOutstandingRetries(t *testing.T) {
	for name, protocol := range map[string]hostProtocol{"Telnet": protocolTelnet, "RDP": protocolRDP, "VNC": protocolVNC, "FTP": protocolFTP} {
		t.Run(name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectThree
			offline := errors.New("offline")
			state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return nil, offline }
			state.openFTP = func(context.Context, Host, string) (*ftpclient.Client, error) { return nil, offline }
			state.openStream = func(context.Context, streamRequest) (Shell, error) { return nil, offline }
			host := Host{Address: "retry.example", Label: "Retry", Protocol: protocol}
			if protocol == protocolRDP {
				host.User = "saved"
			}
			host = addStreamHost(state, host)
			s := state.openHostSession(host)
			if protocol == protocolFTP {
				tab, _ := state.sftpWorkspace.findOpenTabForHost(host)
				s = &tab.session
			}
			waitUntil(t, state, "a pending automatic retry", func() bool { return s.reconnectPending })
			conn := s.conn
			edited := host
			edited.PromptCredentials = true
			state.replaceHost(state.hostIndex(host.ID), host, edited)
			s.reconnectDue = state.now()
			state.advanceReconnects()
			if s.conn != conn || s.reconnectPending || state.modal != modalNone {
				t.Fatal("a retry queued before enabling the prompt started a new connection")
			}
		})
	}
}

func TestPromptCredentialsOnlyOnSupportedProtocols(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	for _, protocol := range []hostProtocol{protocolSSH, protocolSFTP, protocolSPICE, protocolSerial, protocolADB, protocolWeb} {
		state.editor.setProtocol(protocol)
		state.Click(hitDialogPromptCredentials)
		if state.editor.promptCredentials || state.editor.promptUsername {
			t.Fatalf("unrelated protocol %v accepted the switch", protocol)
		}
	}
}

func promptCredentialsHost(t *testing.T, state *State, protocol hostProtocol) Host {
	t.Helper()
	state.credentials = []credential{{ID: "team", Name: "Team", User: "saved"}}
	host := addStreamHost(state, Host{Label: "Example", Address: "login.example", Protocol: protocol, User: "fixed", Credential: "team", PromptCredentials: true})
	for _, name := range []string{hostSecretName(host.CatalogID, hostPasswordPart), credentialSecretName("team")} {
		if err := state.secrets.vault.Set(name, "kept"); err != nil {
			t.Fatal(err)
		}
	}
	return host
}

func waitCredentials(t *testing.T, state *State, s *Session, fields int) {
	t.Helper()
	waitUntil(t, state, "a fresh credential prompt", func() bool { return state.modal == modalPassword })
	if state.promptSession() != s || len(state.passwordFields) != fields || state.secrets.save || state.secrets.canSave || len(state.passwordCredentialCandidates(s)) != 0 {
		t.Fatalf("wrong credential prompt for session %d: session=%d fields=%d save=%v", s.ID, state.modalSession, len(state.passwordFields), state.secrets.canSave)
	}
	for i := range state.passwordFields {
		if state.passwordFields[i].String() != "" || state.passwordQuestions[i].Secret != (i == fields-1) {
			t.Fatal("prefilled or incorrectly masked credential")
		}
	}
}

func answerCredentials(t *testing.T, state *State, values ...string) {
	t.Helper()
	if len(values) != len(state.passwordFields) {
		t.Fatal("wrong number of answers")
	}
	for i, value := range values {
		state.passwordFields[i].Insert(value)
	}
	state.Click(hitPasswordSubmit)
}

func checkCredentialsPrivate(t *testing.T, state *State, host Host, s *Session, values ...string) {
	t.Helper()
	saved, ok := state.hostByID(host.ID)
	if !ok || saved.User != host.User || saved.Credential != host.Credential || s.host.User != host.User || s.host.Credential != host.Credential {
		t.Fatal("changed a saved login or the tab's host")
	}
	for _, name := range []string{hostSecretName(host.CatalogID, hostPasswordPart), credentialSecretName("team")} {
		if value, ok, err := state.secrets.vault.Get(name); err != nil || !ok || value != "kept" {
			t.Fatal("changed a saved password")
		}
	}
	if s.pendingSecretValue != "" || s.pendingCredentialID != "" || s.typedPassword != "" || s.typedPendingValue != "" {
		t.Fatal("staged a temporary credential for saving or sharing")
	}
	config, err := json.Marshal(state.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	log := appendConnectionLog(nil, s)
	for _, record := range sessionLogRows(t, state) {
		if record.CatalogID == host.CatalogID && record.Account != "" {
			t.Fatal("session journal recorded an account for a one-time login")
		}
	}
	assertSessionLogFileOmits(t, state, values...)
	for _, value := range values {
		if bytes.Contains(config, []byte(value)) || bytes.Contains(log, []byte(value)) {
			t.Fatal("temporary credential in a restore record or connection log")
		}
	}
}

func TestPromptCredentialsFollowLanguageChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
		mode     ftpclient.TLSMode
	}{
		{"Telnet", protocolTelnet, ""},
		{"FTP", protocolFTP, ftpclient.TLSOff},
		{"FTPS", protocolFTP, ftpclient.TLSRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := withSystemLanguages(freshOptions(t), "en")
			options.Group = NewGroup()
			settings := newTestState(t, options)
			settings.Click(hitSettings)
			options.WindowID = 2
			state := newTestState(t, options)
			host := addStreamHost(state, Host{Protocol: tc.protocol, Address: "login.example", FTPMode: tc.mode, PromptCredentials: true})
			streams := &streamWorld{}
			streams.install(state)
			ftpDials := make(chan struct{}, 1)
			state.openFTP = func(context.Context, Host, string) (*ftpclient.Client, error) {
				ftpDials <- struct{}{}
				return nil, ftpclient.ErrLogin
			}
			var session *Session
			if tc.protocol == protocolFTP {
				tab := state.ensureSFTPWorkspace().openRemoteTabFromHost(1, host, "", false)
				session = &tab.session
			} else {
				session = state.openHostSession(host)
			}
			waitCredentials(t, state, session, 2)
			if tc.protocol == protocolFTP {
				state.Click(hitPasswordSubmit) // Keep the missing username error open too.
			}
			driver := modalEventDriverSize(t, state, 820, 580)
			user, password := &state.passwordFields[0], &state.passwordFields[1]
			user.Insert("example")
			password.Insert("draft")
			clickPaintedHit(t, driver, hitPasswordField)
			selection := text.Range{Start: 1, End: 4}
			user.SetSelection(selection)
			for _, label := range []string{settings.messages.SettingsLanguageRussian, settings.messages.SettingsLanguageEnglish} {
				previous := state.language
				clickSettingsChoice(t, settings, label)
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
				if state.language == previous || state.language != settings.language || state.modal != modalPassword || state.promptSession() != session {
					t.Fatal("language change did not reach the open prompt")
				}
				m := &state.messages
				want := fmt.Sprintf(m.CredentialsOnceFmt, tc.name+" "+session.Address)
				if tc.protocol == protocolTelnet {
					want += "\n" + m.Tools.TelnetPlaintext
				} else if tc.mode == ftpclient.TLSOff {
					want += "\n" + m.Tools.FTPPlaintext
				}
				if state.passwordDescription != want || paintedHit(t, driver, hitPasswordField).Label != m.FieldUser {
					t.Error("stale sign-in description, warning or username label")
				}
				if tc.protocol == protocolFTP && state.passwordError != m.ErrFTPUsernameRequired {
					t.Error("stale FTP validation error")
				}
				secret := paintedHit(t, driver, hitPasswordFields.At(2))
				if !secret.Secure || secret.Label != m.PasswordLabel || driver.Snapshot().Focused != hitPasswordField ||
					&state.passwordFields[0] != user || user.String() != "example" || user.Selection() != selection || password.String() != "draft" {
					t.Fatal("language change reset the editors, focus or masking")
				}
			}
			state.Click(hitPasswordCancel)
			state.Wake()
			if state.modal == modalPassword || len(streams.requests()) != 0 || len(ftpDials) != 0 {
				t.Fatal("cancelling after a language change must not start a connection")
			}
		})
	}
}

func TestTelnetPromptCredentials(t *testing.T) {
	state := newTestState(t, testOptions(t))
	streams := &streamWorld{}
	streams.install(state)
	host := promptCredentialsHost(t, state, protocolTelnet)
	s := state.openHostSession(host)
	waitCredentials(t, state, s, 2)
	state.Click(hitPasswordCancel)
	state.Wake()
	if len(streams.requests()) != 0 || !state.canReconnect(s) {
		t.Fatal("cancel dialed or prevented retry")
	}
	state.reconnect(s)
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "visit-one", "visit-pass")
	waitUntil(t, state, "Telnet stream", func() bool { return s.term.shell != nil })
	shell := streams.shells[0]
	shell.say("Welcome\r\nlog")
	state.Wake()
	if shell.typed() != "" {
		t.Fatal("sent credentials before a prompt")
	}
	shell.say("in: ")
	state.Wake()
	if shell.typed() != "visit-one\r" {
		t.Fatal("did not send only the prompted username")
	}
	shell.say("Password: ")
	state.Wake()
	shell.say("Login incorrect\r\nlogin: Password: ")
	state.Wake()
	if shell.typed() != "visit-one\rvisit-pass\r" || s.term.telnetLogin != nil {
		t.Fatal("login did not stop after the first attempt")
	}
	checkCredentialsPrivate(t, state, host, s, "visit-one", "visit-pass")
	state.reconnect(s)
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "visit-two", "other-pass")
	waitUntil(t, state, "second Telnet stream", func() bool { return s.term.shell != nil })
	next := streams.shells[1]
	next.say("login: ")
	state.Wake()
	next.say("router# ")
	state.Wake()
	next.say("Password: ")
	state.Wake()
	if next.typed() != "visit-two\r" {
		t.Fatal("sent a password after reaching a command prompt")
	}
	checkCredentialsPrivate(t, state, host, s, "visit-two", "other-pass")
}

func TestRDPPromptCredentials(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolRDP)
	type attempt struct{ user, password, redirect string }
	dials := make(chan attempt, 8)
	tries := 0
	state.dialDesktop = func(ctx context.Context, req desktopRequest) (desktop.Session, error) {
		password, err := req.Ask()
		if err != nil {
			return nil, err
		}
		tries++
		login := attempt{user: req.Host.User, password: password}
		if tries == 1 {
			dials <- login
			return nil, rdp.ErrAuthFailed
		}
		if tries <= 4 {
			login.redirect, err = req.AskAccount("CORP", "broker")
			if err != nil {
				return nil, err
			}
		}
		dials <- login
		if tries == 2 {
			return nil, fmt.Errorf("%w: %w", rdp.ErrAuthFailed, &rdp.RedirectedAccountError{Domain: "CORP", Username: "broker", Err: errors.New("refused")})
		}
		return newFollowingDesktop(640, 480, false), nil
	}
	s := state.openHostSession(host)
	answerSSHUsername(t, state, "CORP\\visit-rdp")
	waitCredentials(t, state, s, 1)
	answerCredentials(t, state, "mistyped")
	waitCredentials(t, state, s, 1)
	if state.passwordError == "" {
		t.Fatal("missing password retry")
	}
	answerCredentials(t, state, "rdp-pass")
	waitCredentials(t, state, s, 1)
	if !strings.Contains(state.passwordDescription, "broker") {
		t.Fatal("missing redirected account")
	}
	answerCredentials(t, state, "wrong-hop")
	waitCredentials(t, state, s, 1)
	state.setLanguage(i18n.Russian)
	if !strings.Contains(state.passwordDescription, "broker") || state.passwordError != state.messages.PasswordRetryFactor {
		t.Fatal("retried the wrong account")
	}
	answerCredentials(t, state, "hop-pass")
	waitUntil(t, state, "RDP desktop", func() bool { return s.desk != nil })
	state.startConnectionWithSize(s, s.host, true, &desktopTarget{width: 720, height: 480, scale: 1})
	waitUntil(t, state, "RDP resize without another question", func() bool { return s.phase == sshconn.PhaseConnected })
	state.reconnect(s)
	if state.modal != modalSSHUsername || state.sshUsernamePrompt.editor.String() != "" {
		t.Fatal("manual reconnect reused the previous account")
	}
	answerSSHUsername(t, state, "second@rdp.example")
	waitCredentials(t, state, s, 1)
	answerCredentials(t, state, "other-pass")
	waitUntil(t, state, "second RDP login", func() bool { return s.phase == sshconn.PhaseConnected })
	want := []attempt{
		{"CORP\\visit-rdp", "mistyped", ""},
		{"CORP\\visit-rdp", "rdp-pass", "wrong-hop"},
		{"CORP\\visit-rdp", "rdp-pass", "hop-pass"},
		{"CORP\\visit-rdp", "rdp-pass", "hop-pass"},
		{"second@rdp.example", "other-pass", ""},
	}
	for i, expect := range want {
		select {
		case got := <-dials:
			if got != expect {
				t.Fatalf("wrong RDP credentials at attempt %d", i)
			}
		default:
			t.Fatalf("missing RDP attempt %d", i)
		}
	}
	checkCredentialsPrivate(t, state, host, s, "visit-rdp", "rdp-pass", "hop-pass", "second@rdp.example", "other-pass")
}

func TestVNCPromptCredentialsPasswordOnly(t *testing.T) {
	fixture := startVNCFixture(t, "vnc-pass")
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolVNC)
	host.Address, host.Port = "127.0.0.1", uint16(fixture.listener.Addr().(*net.TCPAddr).Port)
	state.hosts[len(state.hosts)-1] = host
	s := state.openHostSession(host)
	waitCredentials(t, state, s, 1)
	answerCredentials(t, state, "mistyped")
	waitCredentials(t, state, s, 1)
	if state.passwordError == "" {
		t.Fatal("missing VNC retry")
	}
	answerCredentials(t, state, "vnc-pass")
	waitUntil(t, state, "VNC picture", func() bool { return s.desk != nil })
	state.reconnect(s)
	waitCredentials(t, state, s, 1)
	state.Click(hitPasswordCancel)
	waitUntil(t, state, "cancelled VNC connection", func() bool { return s.phase == sshconn.PhaseClosed })
	checkCredentialsPrivate(t, state, host, s, "vnc-pass", "mistyped")
}

func TestVNCPromptCredentialsSystemAccountRetry(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolVNC)
	host.User = ""
	state.hosts[len(state.hosts)-1] = host
	name := hostSecretName(host.CatalogID, vncSystemPasswordPart("previous"))
	if err := state.secrets.vault.Set(name, "previous-pass"); err != nil {
		t.Fatal(err)
	}
	attempts := make(chan [2]string, 2)
	state.dialDesktop = func(ctx context.Context, req desktopRequest) (desktop.Session, error) {
		user, password, err := req.AskCredentials()
		if err != nil {
			return nil, err
		}
		attempts <- [2]string{user, password}
		if len(attempts) == 1 {
			return nil, rfb.ErrAuthFailed
		}
		return newFollowingDesktop(640, 480, false), nil
	}
	s := state.openHostSession(host)
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "first-vnc", "bad-vnc")
	waitCredentials(t, state, s, 2)
	state.setLanguage(i18n.Chinese)
	if state.passwordQuestions[0].Text != state.messages.Desktop.FieldVNCUser || state.passwordError != state.messages.PasswordRetryFactor {
		t.Fatal("VNC retry kept its old username label or error")
	}
	answerCredentials(t, state, "second-vnc", "fresh-vnc")
	waitUntil(t, state, "VNC system account", func() bool { return s.desk != nil })
	if len(attempts) != 2 || <-attempts != [2]string{"first-vnc", "bad-vnc"} || <-attempts != [2]string{"second-vnc", "fresh-vnc"} {
		t.Fatal("wrong system account")
	}
	if value, ok, err := state.secrets.vault.Get(name); err != nil || !ok || value != "previous-pass" {
		t.Fatal("lost saved VNC system password")
	}
	checkCredentialsPrivate(t, state, host, s, "first-vnc", "bad-vnc", "second-vnc", "fresh-vnc")
}

func TestVNCPromptCredentialsNegotiatedSecurity(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolVNC)
	serve := func(fixture *vncFixture) {
		state.options.DialDirect = func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			server.SetDeadline(time.Now().Add(10 * time.Second))
			go fixture.serve(server, "")
			return client, nil
		}
	}
	serve(&vncFixture{ard: true})
	s := state.openHostSession(host)
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "ard-user", "ard-pass")
	waitUntil(t, state, "Apple Remote Desktop", func() bool { return s.desk != nil })
	checkCredentialsPrivate(t, state, host, s, "ard-user", "ard-pass")
	serve(&vncFixture{noAuth: true})
	state.reconnect(s)
	waitUntil(t, state, "VNC without authentication", func() bool { return s.phase == sshconn.PhaseConnected })
	if state.modal != modalNone {
		t.Fatal("unnecessary prompt on an unauthenticated server")
	}
}

func TestFTPPromptCredentials(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolFTP)
	host.User = ""
	state.hosts[len(state.hosts)-1] = host
	got := make(chan [2]string, 4)
	state.openFTP = func(ctx context.Context, h Host, password string) (*ftpclient.Client, error) {
		got <- [2]string{h.User, password}
		return nil, ftpclient.ErrLogin
	}
	tab := state.ensureSFTPWorkspace().openRemoteTabFromHost(1, host, "", false)
	s := &tab.session
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "  ", "")
	if state.passwordError == "" || len(got) != 0 {
		t.Fatal("empty username chose anonymous login")
	}
	state.passwordFields[0] = text.Editor{}
	answerCredentials(t, state, "first-ftp", "wrong-ftp")
	waitCredentials(t, state, s, 2)
	if state.passwordError == "" {
		t.Fatal("missing FTP retry")
	}
	answerCredentials(t, state, "second-ftp", "fresh-ftp")
	waitCredentials(t, state, s, 2)
	state.Click(hitPasswordCancel)
	state.Wake()
	if len(got) != 2 || <-got != [2]string{"first-ftp", "wrong-ftp"} || <-got != [2]string{"second-ftp", "fresh-ftp"} || !tab.canReconnectOwned() {
		t.Fatal("FTP retry, account or cancellation incorrect")
	}
	tab.dialOwned(false)
	waitCredentials(t, state, s, 2)
	state.Click(hitPasswordCancel)
	state.Wake()
	if len(got) != 0 {
		t.Fatal("cancelled credentials reached FTP")
	}
	checkCredentialsPrivate(t, state, host, s, "first-ftp", "wrong-ftp", "second-ftp", "fresh-ftp")
}

// Exercise the real FTP dialer. Each backend opens one control connection,
// and every connection must belong to the tab that opened it.
type promptFTPLogin struct{ user, password string }

func installPromptFTPServer(state *State) <-chan promptFTPLogin {
	logins := make(chan promptFTPLogin, 16)
	state.options.DialDirect = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			server.SetDeadline(time.Now().Add(10 * time.Second))
			fmt.Fprint(server, "220 test server\r\n")
			scanner := bufio.NewScanner(server)
			var user string
			for scanner.Scan() {
				cmd, arg, _ := strings.Cut(scanner.Text(), " ")
				reply := "500 not implemented"
				switch cmd {
				case "USER":
					user, reply = arg, "331 password"
				case "PASS":
					logins <- promptFTPLogin{user, arg}
					reply = "230 accepted"
				case "TYPE":
					reply = "200 ok"
				case "PWD":
					reply = "257 \"/home/" + user + "\""
				case "QUIT":
					return
				}
				fmt.Fprint(server, reply+"\r\n")
			}
		}()
		return client, nil
	}
	return logins
}

func TestFTPPromptCredentialsControlConnections(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolFTP)
	host.FTPMode = ftpclient.TLSOff
	logins := installPromptFTPServer(state)
	first, second := state.newFTPConn(host, nil), state.newFTPConn(host, nil)
	defer first.Cancel()
	defer second.Cancel()
	waitUntil(t, state, "two FTP prompts", func() bool {
		return first.Status().Phase == sshconn.PhasePasswordPrompt && second.Status().Phase == sshconn.PhasePasswordPrompt
	})
	first.SubmitAnswers([]string{"", "not-anonymous"})
	if first.Status().Phase != sshconn.PhasePasswordPrompt {
		t.Fatal("empty username was accepted")
	}
	a, b := promptFTPLogin{"account-one", "secret-one"}, promptFTPLogin{"account-two", "secret-two"}
	connect := func(conn *ftpConn, want promptFTPLogin) {
		t.Helper()
		conn.SubmitAnswers([]string{want.user, want.password})
		waitUntil(t, state, "FTP login", func() bool { return conn.Status().Phase == sshconn.PhaseConnected })
	}
	connect(first, a)
	connect(second, b)
	use := func(conn *ftpConn, want promptFTPLogin) {
		t.Helper()
		remote, err := conn.OpenSFTP()
		if err != nil {
			t.Fatal(err)
		}
		defer remote.Close()
		if path, err := remote.Getwd(); err != nil || path != "/home/"+want.user {
			t.Fatalf("wrong FTP home directory, err=%v", err)
		}
	}
	use(second, b)
	use(first, a)
	use(first, a)
	use(second, b)
	if first.Status().Prompt != 1 || second.Status().Prompt != 1 {
		t.Fatal("opening a file backend raised another login prompt")
	}
	lazy, err := first.OpenSFTP()
	if err != nil {
		t.Fatal(err)
	}
	defer lazy.Close()
	first.Cancel()
	if _, err := lazy.Getwd(); err == nil {
		t.Fatal("cancelled FTP backend authenticated")
	}
	host.PromptCredentials, host.User, host.Credential = false, "", ""
	anonymous := state.newFTPConn(host, nil)
	defer anonymous.Cancel()
	waitUntil(t, state, "legacy anonymous FTP", func() bool { return anonymous.Status().Phase == sshconn.PhaseConnected })
	if anonymous.Status().Prompt != 0 {
		t.Fatal("anonymous FTP asked for a password")
	}
	for i, want := range []promptFTPLogin{a, b, a, b, {"anonymous", "anonymous@example.com"}} {
		select {
		case got := <-logins:
			if got != want {
				t.Fatalf("FTP login %d used the wrong credentials", i)
			}
		default:
			t.Fatalf("missing FTP login %d", i)
		}
	}
	if len(logins) != 0 {
		t.Fatal("unexpected FTP login")
	}
}

func TestFTPPromptCredentialsReconnectChangesAccount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	installPromptFTPServer(state)
	host := addStreamHost(state, Host{Label: "Files", Address: "files.example", Protocol: protocolFTP, FTPMode: ftpclient.TLSOff})
	state.openHostSession(host)
	tab, _ := state.sftpWorkspace.findOpenTabForHost(host)
	if tab == nil {
		t.Fatal("missing FTP tab")
	}
	s := &tab.session
	waitForBrowser := func() {
		t.Helper()
		waitUntil(t, state, "FTP browser", func() bool {
			return s.phase == sshconn.PhaseConnected && tab.boundConn == s.conn && tab.view.worker != nil
		})
	}
	waitForBrowser()
	for _, enabled := range []bool{true, true, false} {
		previous := tab.view.transferHost
		tab.view.sftpFolder.path = "/home/previous"
		d := &fileDocument{owner: state, view: tab.view, name: "draft.txt", cacheKey: "previous"}
		d.openRemoteWorker(tab.view.acquireFiles())
		state.fileWindows.documents = map[string]*fileDocument{d.cacheKey: d}
		state.hosts[state.hostIndex(host.ID)].PromptCredentials = enabled
		tab.dialOwned(false)
		if enabled {
			waitCredentials(t, state, s, 2)
			answerCredentials(t, state, "visitor", "private")
		}
		waitForBrowser()
		if !d.endpointStale || d.worker != nil || sameTransferHost(previous, tab.view.transferHost) {
			t.Fatal("a file or transfer from the previous login followed a new FTP account")
		}
		if tab.view.sftpFolder.path == "/home/previous" || tab.view.restorePath == "/home/previous" {
			t.Fatal("followed the previous FTP account's home directory")
		}
	}
}

func TestPromptCredentialsAgentFTPCannotReuseSavedLogin(t *testing.T) {
	w := newAgentWorld(t)
	b, _ := testAgentDispatch(t, w)
	host := savedHost{ID: "host_ftp", Label: "files", Address: "127.0.0.1", Port: 21, savedTransport: savedTransport{Protocol: "ftp", FTPMode: ftpclient.TLSOff}}
	save := func(prompt bool) Host {
		t.Helper()
		host.PromptCredentials = prompt
		saveAgentCatalog(t, w, savedState{Hosts: []savedHost{host}, AgentFTPHosts: []string{host.ID}})
		if err := b.RefreshPermissions(t.Context()); err != nil {
			t.Fatal(err)
		}
		catalog := b.snapshot()
		h, ok := catalog.hostByCatalogID(host.ID)
		if !ok || !catalog.permitsFTP(h) {
			t.Fatal("the FTP grant changed")
		}
		return h
	}
	previous := save(false)
	lazy, err := b.openAgentFTP(t.Context(), previous)
	if err != nil {
		t.Fatal(err)
	}
	defer lazy.Close()
	h := save(true)
	if _, err := lazy.Getwd(); !errors.Is(err, errAgentNoHost) {
		t.Fatalf("an unopened backend bypassed the new prompt setting: %v", err)
	}
	if _, err := b.openAgentFTP(t.Context(), h); err == nil || !strings.Contains(err.Error(), "interactive credentials") {
		t.Fatalf("unattended FTP did not require an interactive login: %v", err)
	}
	if _, err := b.openAgentFTP(t.Context(), previous); err == nil {
		t.Fatal("an old request bypassed the new prompt setting")
	}
}

func TestVNCPromptCredentialsViaSSH(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	gateway := state.hosts[0]
	secret, _ := hostPasswordSecretName(gateway)
	if err := state.secrets.vault.Set(secret, "gateway-pass"); err != nil {
		t.Fatal(err)
	}
	host := addStreamHost(state, Host{Protocol: protocolVNC, Address: gateway.Address, User: gateway.User, ViaSSH: true, PromptCredentials: true})
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, vncSystemPasswordPart(gateway.User)), "desktop-saved"); err != nil {
		t.Fatal(err)
	}
	got := make(chan [3]string, 1)
	state.dialDesktop = func(ctx context.Context, req desktopRequest) (desktop.Session, error) {
		user, pass, err := req.AskCredentials()
		if err != nil {
			return nil, err
		}
		got <- [3]string{req.Host.User, user, pass}
		return newFollowingDesktop(640, 480, false), nil
	}
	s := state.openHostSession(host)
	inner := connectDesktopGateway(t, state, world, sshconn.Endpoint{Host: gateway.Address, User: gateway.User, Port: gateway.Port})
	waitCredentials(t, state, s, 2)
	answerCredentials(t, state, "desktop-only", "desktop-pass")
	waitUntil(t, state, "VNC over SSH", func() bool { return s.desk != nil })
	if len(got) != 1 || <-got != [3]string{"", "desktop-only", "desktop-pass"} || len(inner.passwords) != 1 {
		t.Fatal("VNC and SSH exchanged credentials")
	}
}

func connectDesktopGateway(t *testing.T, state *State, world *world, gateway sshconn.Endpoint) *fakeConn {
	t.Helper()
	if len(world.configs) != 1 {
		t.Fatal("expected one SSH tunnel")
	}
	cfg := world.configs[0]
	if cfg.Host != gateway.Host || cfg.User != gateway.User || cfg.Port != gateway.Port {
		t.Fatal("the desktop prompt changed the SSH gateway or its account")
	}
	inner := world.conns[0]
	inner.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhasePasswordPrompt
		status.Attempt = 1
		status.Endpoint = gateway
		status.Questions = []sshconn.Question{{Secret: true}}
	})
	world.configs[0].Notify()
	state.Wake()
	if len(inner.passwords) != 1 || inner.passwords[0] != "gateway-pass" || state.modal != modalNone {
		t.Fatal("expected the SSH gateway to receive its own saved password")
	}
	inner.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	world.configs[0].Notify()
	return inner
}

func TestRDPPromptCredentialsViaSSH(t *testing.T) {
	for _, tc := range []struct {
		name, savedUser, gatewayUser string
		savedSSHPort                 uint16
	}{
		{"fallback", "ssh-only", "ssh-only", 0},
		{"default SSH login", "", "local-user", 0},
		{"saved SSH host", "fixed", "gateway-user", 2222},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			state.hostCatalog.systemUser = "local-user"
			host := addStreamHost(state, Host{Protocol: protocolRDP, Address: "rdp.example", User: tc.savedUser, ViaSSH: true, PromptCredentials: true})
			gateway := sshconn.Endpoint{Host: host.Address, Port: defaultPort, User: tc.gatewayUser}
			if tc.savedSSHPort != 0 {
				gateway.Port = tc.savedSSHPort
				addStreamHost(state, Host{Protocol: protocolSSH, Address: gateway.Host, Port: gateway.Port, User: gateway.User})
			}
			if err := state.secrets.vault.Set(state.passwordSecret(host, gateway, sshconn.EndpointProxyJump), "gateway-pass"); err != nil {
				t.Fatal(err)
			}
			login := make(chan [2]string, 1)
			state.dialDesktop = func(_ context.Context, req desktopRequest) (desktop.Session, error) {
				password, err := req.Ask()
				if err != nil {
					return nil, err
				}
				login <- [2]string{req.Host.User, password}
				return newFollowingDesktop(640, 480, false), nil
			}
			s := state.openHostSession(host)
			const windows = "CORP\\desktop"
			answerSSHUsername(t, state, windows)
			inner := connectDesktopGateway(t, state, world, gateway)
			waitCredentials(t, state, s, 1)
			answerCredentials(t, state, "desktop-pass")
			waitUntil(t, state, "RDP over SSH", func() bool { return s.desk != nil })
			if len(login) != 1 || <-login != [2]string{windows, "desktop-pass"} || len(inner.passwords) != 1 || s.host.User != host.User {
				t.Fatal("RDP and SSH exchanged credentials")
			}
		})
	}
}

func TestRDPPromptCredentialsTunnelLog(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	// The saved gateway and the prompted Windows account may have the same name.
	const user = "temporary-windows-user"
	host := addStreamHost(state, Host{Protocol: protocolRDP, Address: "rdp.example", User: user, ViaSSH: true, PromptCredentials: true})
	s := state.openHostSession(host)
	answerSSHUsername(t, state, user)
	key := testHostKey
	key.AutoTrusted = true
	world.conns[0].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseAuthenticating
		status.HostKey = key
		status.Endpoint = sshconn.Endpoint{Host: host.Address, User: user, Port: defaultPort}
	})
	world.configs[0].Notify()
	state.Wake()
	log := string(appendConnectionLog(nil, s))
	if strings.Contains(log, user) || !strings.Contains(log, key.Fingerprint) || !strings.Contains(log, "jump rdp.example:22") {
		t.Fatal("the tunnel trust record must name the gateway and key without the temporary Windows user")
	}
}

func TestRDPPromptCredentialsCancelAndSeparateTabs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolRDP)
	logins := make(chan [2]string, 3)
	state.dialDesktop = func(ctx context.Context, req desktopRequest) (desktop.Session, error) {
		pass, err := req.Ask()
		if err != nil {
			return nil, err
		}
		logins <- [2]string{req.Host.User, pass}
		return newFollowingDesktop(640, 480, false), nil
	}
	firstID := state.openHostSession(host).ID
	answerSSHUsername(t, state, "cancel-me")
	first, _ := state.sessionByIDPointer(firstID)
	waitCredentials(t, state, first, 1)
	state.passwordFields[0].Insert("not-sent")
	old := first.conn
	state.Click(hitPasswordCancel)
	old.SubmitAnswers([]string{"late"})
	waitUntil(t, state, "cancelled RDP", func() bool { return first.phase == sshconn.PhaseClosed })
	if first.rdpLogin != (rdpLogin{}) || len(logins) != 0 {
		t.Fatal("cancelled RDP kept or submitted an answer")
	}
	state.reconnect(first)
	answerSSHUsername(t, state, "CORP\\one")
	waitCredentials(t, state, first, 1)
	secondID := state.openHostSession(host).ID
	first, _ = state.sessionByIDPointer(firstID)
	second, _ := state.sessionByIDPointer(secondID)
	if state.promptSession() != first || !second.usernameQueued {
		t.Fatal("second tab took over the first prompt")
	}
	answerCredentials(t, state, "secret-one")
	waitUntil(t, state, "second account question", func() bool { return state.modal == modalSSHUsername })
	if state.promptSession() != second || state.sshUsernamePrompt.editor.String() != "" {
		t.Fatal("previous username suggested to a sibling")
	}
	answerSSHUsername(t, state, "two@example.test")
	waitCredentials(t, state, second, 1)
	answerCredentials(t, state, "secret-two")
	waitUntil(t, state, "both desktops", func() bool { return first.desk != nil && second.desk != nil })
	if len(logins) != 2 {
		t.Fatal("unexpected number of RDP logins")
	}
	want := map[string]string{"CORP\\one": "secret-one", "two@example.test": "secret-two"}
	for range 2 {
		got := <-logins
		if want[got[0]] != got[1] {
			t.Fatal("credentials crossed RDP tabs")
		}
		delete(want, got[0])
	}
	checkCredentialsPrivate(t, state, host, first, "cancel-me", "not-sent", "secret-one", "secret-two", "CORP\\one", "two@example.test")
	state.disconnect(first)
	if first.rdpLogin != (rdpLogin{}) {
		t.Fatal("disconnect retained RDP credentials")
	}
}

func TestPromptCredentialsRestoredTabs(t *testing.T) {
	for name, protocol := range map[string]hostProtocol{"Telnet": protocolTelnet, "RDP": protocolRDP, "VNC": protocolVNC} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			state := newTestState(t, options)
			host := promptCredentialsHost(t, state, protocol)
			// Do not dial a real host, even if a future restore starts earlier.
			options.DialDirect = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("unexpected dial") }
			dial := func(ctx context.Context, req desktopRequest) (desktop.Session, error) {
				if _, err := req.Ask(); err != nil {
					return nil, err
				}
				return newFollowingDesktop(640, 480, false), nil
			}
			streams := &streamWorld{}
			streams.install(state)
			state.dialDesktop = dial
			s := state.openHostSession(host)
			if protocol == protocolRDP {
				answerSSHUsername(t, state, "temporary-rdp")
			}
			if protocol == protocolTelnet {
				waitCredentials(t, state, s, 2)
				answerCredentials(t, state, "temporary-telnet", "one-use")
			} else {
				waitCredentials(t, state, s, 1)
				answerCredentials(t, state, "one-use")
			}
			waitUntil(t, state, "first connection", func() bool { return s.phase == sshconn.PhaseConnected })
			checkCredentialsPrivate(t, state, host, s, "temporary-rdp", "temporary-telnet", "one-use")
			state.save()
			reopened := newTestState(t, options)
			streams.install(reopened)
			reopened.dialDesktop = dial
			if len(reopened.sessions) != 1 || !reopened.sessions[0].host.PromptCredentials {
				t.Fatal("missing restored host or prompt flag")
			}
			tab := &reopened.sessions[0]
			reopened.restoreConnect = restoreConnectAll
			reopened.connectRestoredSessions()
			waitUntil(t, reopened, "restore waiting for user", func() bool { return tab.restored && !tab.autoRestore })
			if reopened.modal != modalNone || tab.conn != nil || tab.rdpLogin != (rdpLogin{}) {
				t.Fatal("restore reused an answer or prompted without a user action")
			}
			reopened.reconnect(tab)
			if protocol == protocolRDP {
				if reopened.modal != modalSSHUsername || reopened.sshUsernamePrompt.editor.String() != "" {
					t.Fatal("restored the previous Windows username")
				}
				reopened.Click(hitSSHUsernameCancel)
				return
			}
			fields := 1
			if protocol == protocolTelnet {
				fields = 2
			}
			waitCredentials(t, reopened, tab, fields)
			reopened.Click(hitPasswordCancel)
		})
	}
}

func TestFTPPromptCredentialsWindowIsolation(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	host := promptCredentialsHost(t, state, protocolFTP)
	state.openFTP = func(ctx context.Context, h Host, password string) (*ftpclient.Client, error) {
		return nil, errors.New("offline")
	}
	state.openHostSession(host)
	w := state.sftpWorkspace
	first, _ := w.findOpenTabForHost(host)
	if first == nil {
		t.Fatal("no FTP tab")
	}
	waitCredentials(t, state, &first.session, 2)
	answerCredentials(t, state, "visit-ftp", "temporary-pass")
	waitUntil(t, state, "failed dial", func() bool { return first.session.phase == sshconn.PhaseFailed })
	if first.session.reconnectPending {
		t.Fatal("an interactive login scheduled an unattended retry")
	}
	first.view.sftpFolder.path = "/home/visit-ftp"
	state.rememberSFTPLastRemote(host, first.session.Address, first.view.sftpFolder.path)
	if state.lastSFTPRemoteDir(host, first.session.Address) != "" {
		t.Fatal("shared a temporary login's directory")
	}
	state.openHostSession(host)
	var second *sftpPaneTab
	for _, tab := range w.allTabs() {
		if tab.hostID == host.ID && tab != first {
			second = tab
		}
	}
	if second == nil || sameRemoteServerTab(first, second) || sameTransferHost(first.view.transferHost, second.view.transferHost) {
		t.Fatal("two interactive FTP logins shared a file tab or transfer identity")
	}
	waitCredentials(t, state, &second.session, 2)
	state.Click(hitPasswordCancel)
	state.Wake()
	checkCredentialsPrivate(t, state, host, &first.session, "visit-ftp", "temporary-pass")
	snapshot, err := json.Marshal(state.savedSFTPWorkspace())
	if err != nil || bytes.Contains(snapshot, []byte("visit-ftp")) {
		t.Fatal("restored a temporary FTP home")
	}
	first.dialOwned(false)
	waitCredentials(t, state, &first.session, 2)
	state.Click(hitPasswordCancel)
}

func TestTelnetPromptCredentialsManualInputAndFailure(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := promptCredentialsHost(t, state, protocolTelnet)
	failed := &streamWorld{err: errors.New("offline")}
	failed.install(state)
	first := state.openHostSession(host)
	waitCredentials(t, state, first, 2)
	answerCredentials(t, state, "failed-user", "failed-pass")
	waitUntil(t, state, "failed Telnet dial", func() bool { return first.phase == sshconn.PhaseFailed })
	if first.reconnectPending || first.conn.(*streamConn).login != nil {
		t.Fatal("failed Telnet dial retained login")
	}
	streams := &streamWorld{}
	streams.install(state)
	state.reconnect(first)
	waitCredentials(t, state, first, 2)
	answerCredentials(t, state, "manual-user", "manual-pass")
	waitUntil(t, state, "first stream", func() bool { return first.term.shell != nil })
	shell := streams.shells[0]
	shell.say("login: ")
	state.Wake()
	first.term.deliverLogicalInput(injectionInput{bytes: []byte("x"), logical: []byte("x"), typing: true}, true)
	second := state.newHostSession(host)
	waitCredentials(t, state, second, 2)
	answerCredentials(t, state, "", "password-only")
	waitUntil(t, state, "second stream", func() bool { return second.term.shell != nil })
	shell.say("Password: ")
	streams.shells[1].say("Password: ")
	state.Wake()
	if shell.typed() != "manual-user\rx" || streams.shells[1].typed() != "password-only\r" {
		t.Fatal("manual input did not stop Telnet login or answers reached another tab")
	}
	checkCredentialsPrivate(t, state, host, second, "failed-user", "failed-pass", "manual-user", "manual-pass", "password-only")
}

func TestRDPPromptCredentialsKeepsAccountOTPSeparate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	s := &Session{host: Host{Protocol: protocolRDP, User: "fixed", CatalogID: "win", AppendTOTP: true, PromptCredentials: true},
		dialedProtocol: protocolRDP, promptCredentials: true, role: sshconn.EndpointTarget,
		endpoint: sshconn.Endpoint{User: rdpAccountPrefix + "fixed"}, rdpLogin: rdpLogin{user: "fixed"}}
	question := []sshconn.Question{{Secret: true}}
	if state.promptPasswordTOTP(s, question) == "" {
		t.Fatal("the fixed account lost its own TOTP setting")
	}
	s.rdpLogin.user = "temporary"
	if state.promptPasswordTOTP(s, question) != "" {
		t.Fatal("a redirect received the host's TOTP")
	}
	s.endpoint.User = rdpAccountPrefix + "temporary"
	if state.promptPasswordTOTP(s, question) != "" {
		t.Fatal("a temporary user received the fixed account's TOTP")
	}
}
