package workbench

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"motty/internal/otp"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

var kbiTestEndpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}

func kbiQ(text string, secret bool) []sshconn.Question {
	return []sshconn.Question{{Text: text, Secret: secret}}
}

func setKBIPrompt(state *State, fake *fakeConn, attempt, round, exchange int, ep sshconn.Endpoint, role sshconn.EndpointRole, questions []sshconn.Question) {
	fake.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt, s.Round, s.Exchange = sshconn.PhasePasswordPrompt, attempt, round, exchange
		s.Endpoint, s.EndpointRole, s.Questions = ep, role, questions
	})
	state.Wake()
}

func newSavedMFAConnect(t *testing.T, password, seed string) (*State, *world, *fakeConn) {
	t.Helper()
	state, w := otpState(t)
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	if password != "" {
		if err := state.secrets.vault.Set(prodPasswordName, password); err != nil {
			t.Fatal(err)
		}
	}
	if seed != "" {
		if err := state.secrets.vault.Set(prodOTPName, seed); err != nil {
			t.Fatal(err)
		}
	}
	return state, w, connect(t, state, w)
}

func TestSavedPasswordAutofillsAfterOTPRoundInSameExchange(t *testing.T) {
	_, options := newWorld(t)
	options.WallNow = func() time.Time { return time.Unix(59, 0) }
	options.Dial = func(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
	options.Invalidate = func() {}

	var mu sync.Mutex
	var received []string
	serverConfig := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			code, err := ask("", "", []string{"Verification code: "}, []bool{false})
			if err != nil || len(code) != 1 || code[0] != testOTPCode {
				return nil, os.ErrPermission
			}
			password, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(password) != 1 || password[0] != "hunter2" {
				return nil, os.ErrPermission
			}
			mu.Lock()
			received = append(received, code[0], password[0])
			mu.Unlock()
			return nil, nil
		},
	}
	port := startHostMFAServer(t, serverConfig)
	state := newTestState(t, options)
	host := addStreamHost(state, Host{
		Label: "OTPThenPassword", Address: "127.0.0.1", Port: port, User: "tester",
		Protocol: protocolSSH, InteractiveOnly: true,
	})
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}
	pwName := hostSecretName(host.CatalogID, hostPasswordPart)
	if err := state.secrets.vault.Set(pwName, "hunter2"); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostOTPPart), testOTPSeed); err != nil {
		t.Fatal(err)
	}

	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "host key", func() bool { return state.modal == modalHostKey || session.failed() })
	state.Click(hitHostKeyTrust)
	waitUntil(t, state, "shell", func() bool {
		return strings.Contains(screenText(state, 0), "MFA connected") || session.failed() || state.modal == modalPassword
	})
	if state.modal == modalPassword || session.failed() {
		t.Fatalf("stopped or failed: modal=%d round=%d questions=%+v err=%v", state.modal, session.round, session.questions, session.err)
	}
	mu.Lock()
	got := append([]string(nil), received...)
	mu.Unlock()
	if len(got) != 2 || got[0] != testOTPCode || got[1] != "hunter2" {
		t.Fatalf("received %q, want [%q hunter2]", got, testOTPCode)
	}
	if saved, found, err := state.secrets.vault.Get(pwName); err != nil || !found || saved != "hunter2" {
		t.Fatalf("saved password changed: found=%v value=%q err=%v", found, saved, err)
	}
}

func TestSavedPasswordAutofillsAfterManualAndRepeatedOTPRounds(t *testing.T) {
	t.Run("manual OTP then saved password", func(t *testing.T) {
		state, _, fake := newSavedMFAConnect(t, "hunter2", "")
		setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		if state.modal != modalPassword || len(fake.passwords) != 0 {
			t.Fatalf("expected manual OTP prompt, got modal=%d sent=%q", state.modal, fake.passwords)
		}
		typeInto(state, hitPasswordField, testOTPCode)
		state.Click(hitPasswordSubmit)
		setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if state.modal != modalNone || len(fake.passwords) != 2 || fake.passwords[1] != "hunter2" {
			t.Fatalf("password not autofilled after manual OTP: modal=%d sent=%q", state.modal, fake.passwords)
		}
	})

	t.Run("autofilled OTP then manual OTP then saved password", func(t *testing.T) {
		state, _, fake := newSavedMFAConnect(t, "hunter2", testOTPSeed)
		setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		if state.modal != modalPassword || len(fake.passwords) != 1 {
			t.Fatalf("round 2 OTP must be manual: modal=%d sent=%q", state.modal, fake.passwords)
		}
		typeInto(state, hitPasswordField, "654321")
		state.Click(hitPasswordSubmit)
		setKBIPrompt(state, fake, 1, 3, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if state.modal != modalNone || len(fake.passwords) != 3 || fake.passwords[2] != "hunter2" {
			t.Fatalf("round 3 password not autofilled: modal=%d sent=%q", state.modal, fake.passwords)
		}
	})
}

func TestSavedPasswordAutofillStopsAfterPasswordOrNonOTPRound(t *testing.T) {
	ep, jump := kbiTestEndpoint, sshconn.Endpoint{Host: "jump.example.com", Port: 22, User: "jump"}
	type step struct {
		attempt, round, exchange int
		ep                       sshconn.Endpoint
		role                     sshconn.EndpointRole
		questions                []sshconn.Question
		manual                   string
		wantAuto                 int
	}
	for _, tc := range []struct {
		name      string
		jumpOTP   bool
		steps     []step
		wantModal modalKind
		wantSent  int
	}{
		{"repeated password in round 3", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 2},
			{1, 3, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 2},
		}, modalPassword, 2},
		{"password change rounds after round 1 password", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("Current password: ", true), "", 1},
			{1, 3, 1, ep, sshconn.EndpointTarget, kbiQ("New password: ", true), "", 1},
			{1, 4, 1, ep, sshconn.EndpointTarget, kbiQ("Retype new password: ", true), "", 1},
		}, modalPassword, 1},
		{"non-OTP round 1 blocks round 2", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("PIN: ", true), "1234", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
		}, modalPassword, 1},
		{"non-OTP round 2 blocks round 3", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("PIN: ", true), "1234", 2},
			{1, 3, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 2},
		}, modalPassword, 2},
		{"multi-question round 2 blocks autofill", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, []sshconn.Question{{Text: "Password: ", Secret: true}, {Text: "Verification code: ", Secret: true}}, "", 1},
		}, modalPassword, 1},
		{"attempt greater than 1 never autofills", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 2},
			{2, 1, 2, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "654321", 3},
			{2, 2, 2, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 3},
		}, modalPassword, 3},
		{"mismatched exchange fails closed", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 2, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
		}, modalPassword, 1},
		{"zero exchange fails closed", false, []step{
			{1, 1, 0, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 0, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
		}, modalPassword, 1},
		{"skipped round fails closed", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 1},
			{1, 3, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
		}, modalPassword, 1},
		{"jump OTP never authorizes target round 2", true, []step{
			{1, 1, 1, jump, sshconn.EndpointProxyJump, kbiQ("Verification code: ", true), "", 1},
			{1, 2, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
		}, modalPassword, 1},
		{"partial success prevents re-sending password", false, []step{
			{1, 1, 1, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 1},
			{1, 1, 2, ep, sshconn.EndpointTarget, kbiQ("Verification code: ", true), "", 2},
			{1, 2, 2, ep, sshconn.EndpointTarget, kbiQ("Password: ", true), "", 2},
		}, modalPassword, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seed := testOTPSeed
			if tc.jumpOTP {
				seed = ""
			}
			state, _, fake := newSavedMFAConnect(t, "hunter2", seed)
			if tc.jumpOTP {
				jid := catalogIDFor(Host{Protocol: protocolSSH, Address: "jump.example.com", User: "jump", Port: 22})
				state.hosts = append(state.hosts, Host{ID: 99, CatalogID: jid, Label: "Jump", Address: "jump.example.com", User: "jump", Port: 22, Protocol: protocolSSH})
				if err := state.secrets.vault.Set(hostSecretName(jid, hostOTPPart), testOTPSeed); err != nil {
					t.Fatal(err)
				}
			}
			for _, s := range tc.steps {
				setKBIPrompt(state, fake, s.attempt, s.round, s.exchange, s.ep, s.role, s.questions)
				if s.manual != "" {
					if state.modal != modalPassword {
						t.Fatalf("expected manual dialog before %q, got modal=%d", s.manual, state.modal)
					}
					typeInto(state, hitPasswordField, s.manual)
					state.Click(hitPasswordSubmit)
				}
				if len(fake.passwords) != s.wantAuto {
					t.Fatalf("round %d (%+v): sent=%q (len %d), want %d", s.round, s.questions, fake.passwords, len(fake.passwords), s.wantAuto)
				}
			}
			if state.modal != tc.wantModal || len(fake.passwords) != tc.wantSent {
				t.Fatalf("final modal=%d sent=%q, want modal=%d len=%d", state.modal, fake.passwords, tc.wantModal, tc.wantSent)
			}
		})
	}
}

func TestLaterRoundPasswordRejectsAmbiguousAndPasswordChangePrompts(t *testing.T) {
	for _, tc := range []struct {
		wording  string
		secret   bool
		wantFill bool
	}{
		{"", true, false}, {"   ", true, false}, {"Password: ", false, false},
		{"Verification code: ", true, false}, {"One-time password: ", true, false},
		{"Password + OTP: ", true, false}, {"Password & verification code: ", true, false},
		{"OTP + Password: ", true, false}, {"Current password: ", true, false},
		{"(current) UNIX password: ", true, false}, {"New password: ", true, false},
		{"Retype new password: ", true, false}, {"Old password: ", true, false},
		{"Confirm password: ", true, false}, {"Verify password: ", true, false},
		{"Re-enter password: ", true, false}, {"2nd password: ", true, false},
		{"Second password: ", true, false}, {"Password again: ", true, false},
		{"Old password for new-prod: ", true, false},
		{"New UNIX password: ", true, false},
		{"Password (new): ", true, false},
		{"Password to verify: ", true, false},
		{"新密码：", true, false}, {"当前密码：", true, false}, {"确认密码：", true, false},
		{"Password: ", true, true}, {"deploy@prod.example.com's password: ", true, true},
		{"(deploy@prod.example.com) Password: ", true, true},
		{"Password for news@prod: ", true, true}, {"Password for renew-bot: ", true, true},
		{"Password for new-prod: ", true, true},
		{"old-bastion's password: ", true, true},
		{"new-user@host's password: ", true, true},
		{"密码：", true, true}, {"请输入密码：", true, true},
	} {
		t.Run(tc.wording, func(t *testing.T) {
			state, _, fake := newSavedMFAConnect(t, "hunter2", testOTPSeed)
			setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
			setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ(tc.wording, tc.secret))
			wantModal, wantLen := modalPassword, 1
			if tc.wantFill {
				wantModal, wantLen = modalNone, 2
			}
			if state.modal != wantModal || len(fake.passwords) != wantLen || (tc.wantFill && fake.passwords[1] != "hunter2") {
				t.Fatalf("wording=%q secret=%v: modal=%d sent=%q", tc.wording, tc.secret, state.modal, fake.passwords)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		context  string
		wantFill bool
	}{
		{"required to change context", "You are required to change your password immediately.", false},
		{"changing password context", "Changing password for ops.", false},
		{"expired password context", "Your password has expired.", false},
		{"chinese expired password context", "密码已过期，请修改密码。", false},
		{"ordinary banner with new and current", "Welcome to the new bastion. Current cluster: prod.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, fake := newSavedMFAConnect(t, "hunter2", testOTPSeed)
			setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
			setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, []sshconn.Question{{Text: "Password: ", Context: tc.context, Secret: true}})
			wantModal, wantLen := modalPassword, 1
			if tc.wantFill {
				wantModal, wantLen = modalNone, 2
			}
			if state.modal != wantModal || len(fake.passwords) != wantLen || (tc.wantFill && fake.passwords[1] != "hunter2") {
				t.Fatalf("context=%q: modal=%d sent=%q", tc.context, state.modal, fake.passwords)
			}
		})
	}
}

func TestAppendTOTPSharedCredentialAutoRestoreAndReconnect(t *testing.T) {
	t.Run("AppendTOTP sends plain password after OTP and canAutofill matches", func(t *testing.T) {
		state, w := otpState(t)
		editProduction(t, state)
		state.Click(hitDialogOTPSection)
		state.Click(hitDialogAppendTOTP)
		typeInto(state, hitDialogOTP, testOTPSeed)
		state.Click(hitDialogSubmit)
		if err := state.secrets.vault.Set(prodPasswordName, "hunter2"); err != nil {
			t.Fatal(err)
		}
		fake := connect(t, state, w)
		setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		session := &state.sessions[0]
		combined := sshconn.Status{Phase: sshconn.PhasePasswordPrompt, Attempt: 1, Round: 2, Exchange: 1, Endpoint: kbiTestEndpoint, EndpointRole: sshconn.EndpointTarget, Questions: kbiQ("Password + OTP: ", true)}
		if state.canAutofill(session, combined) {
			t.Fatal("canAutofill must reject combined prompt in round 2")
		}
		plain := combined
		plain.Questions = kbiQ("Password: ", true)
		if !state.canAutofill(session, plain) {
			t.Fatal("canAutofill should accept plain Password: in round 2")
		}
		setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, plain.Questions)
		if state.modal != modalNone || len(fake.passwords) != 2 || fake.passwords[1] != "hunter2" {
			t.Fatalf("round 2 must send plain password: modal=%d sent=%q", state.modal, fake.passwords)
		}
	})

	t.Run("shared credential not blamed after failed OTP+password exchange", func(t *testing.T) {
		state, w := otpState(t)
		cred := credential{ID: "cred_shared", Name: "Shared", User: "deploy"}
		state.credentials = []credential{cred}
		for i := range state.hosts {
			if state.hosts[i].CatalogID == prodCatalogID {
				state.hosts[i].Credential = cred.ID
			}
		}
		if err := state.secrets.vault.Prepare(); err != nil {
			t.Fatal(err)
		}
		if err := state.secrets.vault.Set(credentialSecretName(cred.ID), "hunter2"); err != nil {
			t.Fatal(err)
		}
		if err := state.secrets.vault.Set(prodOTPName, testOTPSeed); err != nil {
			t.Fatal(err)
		}
		fake := connect(t, state, w)
		setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if state.modal != modalNone || len(fake.passwords) != 2 || fake.passwords[1] != "hunter2" {
			t.Fatalf("shared password not autofilled: modal=%d sent=%q", state.modal, fake.passwords)
		}
		setKBIPrompt(state, fake, 2, 1, 2, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if state.status == state.messages.Credentials.StatusRefused {
			t.Fatal("failed OTP+password exchange must not blame shared credential")
		}
	})

	t.Run("auto-restore allows OTP then password and abandons password change", func(t *testing.T) {
		state, _, fake := newSavedMFAConnect(t, "hunter2", testOTPSeed)
		state.sessions[0].autoRestore = true
		setKBIPrompt(state, fake, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		setKBIPrompt(state, fake, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if !state.sessions[0].autoRestore || state.modal != modalNone || len(fake.passwords) != 2 || fake.passwords[1] != "hunter2" {
			t.Fatalf("restore failed: autoRestore=%v modal=%d sent=%q", state.sessions[0].autoRestore, state.modal, fake.passwords)
		}
		state2, _, fake2 := newSavedMFAConnect(t, "hunter2", testOTPSeed)
		state2.sessions[0].autoRestore = true
		setKBIPrompt(state2, fake2, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		setKBIPrompt(state2, fake2, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Current password: ", true))
		if state2.sessions[0].autoRestore || len(fake2.passwords) != 1 {
			t.Fatalf("password change should abandon restore: autoRestore=%v sent=%q", state2.sessions[0].autoRestore, fake2.passwords)
		}
	})

	t.Run("disconnect clears tracking on reconnect", func(t *testing.T) {
		state, w, first := newSavedMFAConnect(t, "hunter2", testOTPSeed)
		setKBIPrompt(state, first, 1, 1, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true))
		first.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseClosed })
		state.Wake()
		state.Click(hitHosts)
		state.startupReuse = false
		second := connect(t, state, w)
		setKBIPrompt(state, second, 1, 2, 1, kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Password: ", true))
		if state.modal != modalPassword || len(second.passwords) != 0 {
			t.Fatalf("reconnect reused stale OTP tracking: modal=%d sent=%q", state.modal, second.passwords)
		}
	})
}

func TestHostTestAnswersOTPThenSavedPassword(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exchange int
		prompt   string
		append   bool
		wantOK   bool
	}{
		{"OTP then plain password with AppendTOTP", 1, "Password: ", true, true},
		{"new password stops host test", 1, "New password: ", false, false},
		{"mismatched exchange stops host test", 2, "Password: ", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, known := otpState(t)
			saveProductionOTP(t, state)
			editProduction(t, state)
			if tc.append {
				state.Click(hitDialogOTPSection)
				state.Click(hitDialogAppendTOTP)
			}
			typeInto(state, hitDialogPassword, "hunter2")
			state.Click(hitDialogTest)
			conn := known.conns[0]
			conn.set(func(s *sshconn.Status) {
				s.Phase, s.Attempt, s.Round, s.Exchange = sshconn.PhasePasswordPrompt, 1, 1, 1
				s.Endpoint, s.EndpointRole, s.Questions = kbiTestEndpoint, sshconn.EndpointTarget, kbiQ("Verification code: ", true)
			})
			state.Wake()
			conn.set(func(s *sshconn.Status) {
				s.Phase, s.Attempt, s.Round, s.Exchange = sshconn.PhasePasswordPrompt, 1, 2, tc.exchange
				s.Endpoint, s.EndpointRole, s.Questions = kbiTestEndpoint, sshconn.EndpointTarget, kbiQ(tc.prompt, true)
			})
			state.Wake()
			if tc.wantOK {
				if state.hostTest.outcome != hostTestRunning || len(conn.passwords) != 2 || conn.passwords[0] != testOTPCode || conn.passwords[1] != "hunter2" {
					t.Fatalf("outcome=%v msg=%q sent=%q", state.hostTest.outcome, state.hostTest.message, conn.passwords)
				}
			} else if state.hostTest.outcome != hostTestReachable || state.hostTest.message != state.messages.HostTestNeedsInput || len(conn.passwords) != 1 {
				t.Fatalf("outcome=%v msg=%q sent=%q", state.hostTest.outcome, state.hostTest.message, conn.passwords)
			}
		})
	}
}

func validTestTOTP(code string) bool {
	secret, err := otp.Parse(testOTPSeed)
	if err != nil {
		return false
	}
	now := time.Now()
	for _, offset := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		if secret.Code(now.Add(offset)) == code {
			return true
		}
	}
	return false
}

func TestAgentDialAnswersOTPThenSavedPassword(t *testing.T) {
	for _, tc := range []struct {
		name           string
		partialSuccess bool
		round2Prompt   string
		wantErr        bool
	}{
		{"OTP then password connects", false, "Password: ", false},
		{"new password prompt refused", false, "New password: ", true},
		{"partial success prevents re-sending password", true, "Password: ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var received []string
			var round2Called bool
			challenge := func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
				code, err := ask("", "", []string{"Verification code: "}, []bool{false})
				if err != nil || len(code) != 1 || !validTestTOTP(code[0]) {
					return nil, os.ErrPermission
				}
				mu.Lock()
				round2Called = true
				mu.Unlock()
				pw, err := ask("", "", []string{tc.round2Prompt}, []bool{false})
				if err != nil || len(pw) != 1 {
					return nil, os.ErrPermission
				}
				mu.Lock()
				received = append(received, code[0], pw[0])
				mu.Unlock()
				if pw[0] != "hunter2" {
					return nil, os.ErrPermission
				}
				return nil, nil
			}
			cfg := &ssh.ServerConfig{KeyboardInteractiveCallback: challenge}
			if tc.partialSuccess {
				cfg = &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
					if string(pw) != "hunter2" {
						return nil, os.ErrPermission
					}
					return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: challenge}}
				}}
			}
			_, priv, err := newTestEd25519()
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(priv)
			if err != nil {
				t.Fatal(err)
			}
			cfg.AddHostKey(signer)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				raw, err := ln.Accept()
				if err != nil {
					return
				}
				defer raw.Close()
				_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
				conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					_ = ch.Reject(ssh.UnknownChannelType, "unused")
				}
			}()
			t.Cleanup(func() { _ = ln.Close(); <-done })
			port := uint16(ln.Addr().(*net.TCPAddr).Port)
			dir := t.TempDir()
			keys := &memKeys{}
			opts := AgentOptions{KnownHostsPath: filepath.Join(dir, "known_hosts"), StatePath: filepath.Join(dir, "config.db"), AIDatabasePath: filepath.Join(dir, "ai.db"), VaultPath: filepath.Join(dir, "vault.json"), Keystore: keys, Idle: time.Minute}
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
			if err := os.WriteFile(opts.KnownHostsPath, []byte(knownhosts.Line([]string{knownhosts.Normalize(addr)}, signer.PublicKey())+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			host := Host{ID: 1, CatalogID: "host_mfa", Label: "mfa", Address: "127.0.0.1", Port: port, User: "ops", Protocol: protocolSSH, Auth: authPassword, InteractiveOnly: true}
			saved, err := vault.Open(opts.VaultPath, keys)
			if err != nil {
				t.Fatal(err)
			}
			if err := saved.Set(hostSecretName(host.CatalogID, hostPasswordPart), "hunter2"); err != nil {
				t.Fatal(err)
			}
			if err := saved.Set(hostSecretName(host.CatalogID, hostOTPPart), testOTPSeed); err != nil {
				t.Fatal(err)
			}
			backend := newAgentBackend(hostCatalog{hosts: []Host{host}, systemUser: "tester", connectionTimeout: 5 * time.Second, agentHosts: map[string]bool{"host_mfa": true}}, opts.withDefaults())
			t.Cleanup(backend.Close)
			conn, err := backend.dial(context.Background(), host)
			if tc.wantErr {
				if err == nil {
					conn.Close()
					t.Fatal("expected agent dial refusal")
				}
				mu.Lock()
				reached := round2Called
				mu.Unlock()
				if !reached {
					t.Fatalf("did not reach round 2 after OTP, err=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("agent dial failed: %v", err)
			}
			conn.Close()
			mu.Lock()
			got := append([]string(nil), received...)
			mu.Unlock()
			if len(got) != 2 || !validTestTOTP(got[0]) || got[1] != "hunter2" {
				t.Fatalf("received %q, want [valid TOTP, hunter2]", got)
			}
		})
	}
}
