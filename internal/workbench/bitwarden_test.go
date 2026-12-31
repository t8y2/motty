package workbench

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestBitwardenURIAddress(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{"http://36.133.164.128:9500/crs", "36.133.164.128"},
		{"https://36.133.164.128:9500/crs", "36.133.164.128"},
		{"36.133.111.3", "36.133.111.3"},
		{"host:9500/path", "host"},
		{"http://[::1]:8080/", "::1"},
		{"", ""},
	} {
		if got := bitwardenURIAddress(test.raw); got != test.want {
			t.Errorf("bitwardenURIAddress(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func bitwardenTestItems() []bitwardenItem {
	return []bitwardenItem{
		{Name: "A-root", Login: &bitwardenLogin{Username: "root", Password: "p1", URIs: []bitwardenURI{{URI: "http://36.133.172.240:9500/crs"}}}},
		{Name: "B-cxkj", Login: &bitwardenLogin{Username: "cxkj", Password: "p2", URIs: []bitwardenURI{{URI: "36.133.172.240"}}}},
		{Name: "C-nouser", Login: &bitwardenLogin{Password: "p3", URIs: []bitwardenURI{{URI: "http://36.133.172.240"}}}},
		{Name: "D-other", Login: &bitwardenLogin{Username: "root", Password: "p4", URIs: []bitwardenURI{{URI: "10.0.0.1"}}}},
		{Name: "E-nopw", Login: &bitwardenLogin{Username: "root", Password: "", URIs: []bitwardenURI{{URI: "36.133.172.240"}}}},
	}
}

func bitwardenMatchNames(matches []bitwardenItem) string {
	names := make([]string, 0, len(matches))
	for _, item := range matches {
		names = append(names, item.Name)
	}
	return strings.Join(names, ",")
}

func TestBitwardenMatchesByAddressAndUser(t *testing.T) {
	items := bitwardenTestItems()
	for _, test := range []struct{ host, user, want string }{
		{"36.133.172.240", "root", "A-root,C-nouser"},
		{"36.133.172.240", "cxkj", "B-cxkj,C-nouser"},
		{"36.133.172.240", "ROOT", "A-root,C-nouser"},
		{"36.133.172.240", "", "A-root,B-cxkj,C-nouser"},
		{"10.0.0.1", "root", "D-other"},
		{"10.0.0.1", "cxkj", ""},
		{"192.168.0.1", "root", ""},
	} {
		if got := bitwardenMatchNames(bitwardenMatches(items, test.host, test.user)); got != test.want {
			t.Errorf("matches(%q, %q) = %q, want %q", test.host, test.user, got, test.want)
		}
	}
}

func TestBitwardenHostAuthentication(t *testing.T) {
	var host Host
	if !host.applyTransport(savedTransport{Authentication: "bitwarden"}) || host.Auth != authBitwarden {
		t.Fatal("Bitwarden authentication did not survive the catalog round trip")
	}
	if got := host.transport().Authentication; got != "bitwarden" {
		t.Fatalf("saved authentication = %q", got)
	}
	var catalog hostCatalog
	if auth := catalog.authenticationFor(host); auth.Methods != sshconn.AuthKeyboardInteractive|sshconn.AuthPassword || auth.Agent || len(auth.IdentityFiles) != 0 {
		t.Fatalf("authentication = %+v", auth)
	}
	if _, ok := hostPasswordSecretName(host); ok {
		t.Fatal("Bitwarden host has a password vault entry of its own")
	}
	state := newTestState(t, testOptions(t))
	state.editor.protocol, state.editor.auth = protocolSSH, authBitwarden
	if state.editor.auth.usesPassword() {
		t.Fatal("Bitwarden host shows a password field")
	}
	if state.hostOffersCredential() {
		t.Fatal("Bitwarden host offers a password credential")
	}
}

func TestHostDialogSelectsBitwarden(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthBitwarden)
	typeInto(state, hitDialogLabel, "Vault")
	typeInto(state, hitDialogAddress, "36.133.172.240")
	typeInto(state, hitDialogUser, "root")
	state.Click(hitDialogSubmit)
	added := state.hosts[len(state.hosts)-1]
	if added.Auth != authBitwarden {
		t.Fatalf("added host authentication = %d, want bitwarden", added.Auth)
	}
}

func TestBitwardenLookupErrors(t *testing.T) {
	state := newTestState(t, testOptions(t))
	who := "root@36.133.172.240"

	t.Setenv("BW_SESSION", "")
	state.bitwarden.envRead = false
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); !errors.Is(err, errBitwardenLocked) {
		t.Fatalf("no session error = %v", err)
	}

	state.bitwarden.session = "test-session"
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })

	bitwardenListItems = func(context.Context, string) ([]byte, error) {
		return []byte(`[
			{"name":"A-root","login":{"username":"root","password":"p1","uris":[{"uri":"http://36.133.172.240:9500/crs"}]}},
			{"name":"A-root-2","login":{"username":"root","password":"p2","uris":[{"uri":"36.133.172.240"}]}}
		]`), nil
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || !strings.Contains(err.Error(), who) ||
		!strings.Contains(err.Error(), "A-root") || !strings.Contains(err.Error(), "A-root-2") {
		t.Fatalf("ambiguous error = %v", err)
	}

	bitwardenListItems = func(context.Context, string) ([]byte, error) {
		return []byte(`[{"name":"A-root","login":{"username":"root","password":"p1","uris":[{"uri":"36.133.172.240"}]}}]`), nil
	}
	if got, err := state.bitwardenPassword("36.133.172.240", "root"); err != nil || got != "p1" {
		t.Fatalf("lookup = %q, %v", got, err)
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "cxkj"); err == nil || !strings.Contains(err.Error(), "cxkj@36.133.172.240") {
		t.Fatalf("no match error = %v", err)
	}

	bitwardenListItems = func(context.Context, string) ([]byte, error) {
		return nil, errBitwardenMissing
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || err.Error() != state.messages.BitwardenMissing {
		t.Fatalf("missing CLI error = %v", err)
	}

	bitwardenListItems = func(context.Context, string) ([]byte, error) {
		return nil, errors.New("boom")
	}
	if _, err := state.bitwardenPassword("36.133.172.240", "root"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("query error = %v", err)
	}
}

func setBitwardenTestHost(t *testing.T, state *State) {
	t.Helper()
	for index := range state.hosts {
		if state.hosts[index].Address == "prod.example.com" {
			state.hosts[index].Auth = authBitwarden
			return
		}
	}
	t.Fatal("the prod.example.com test host was not found")
}

// waitBitwardenLookup drains posted work until autofill has picked up the
// result and removed the session's lookup.
func waitBitwardenLookup(t *testing.T, state *State, sessionID uint32) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		state.drainAI()
		if _, ok := state.bitwarden.lookups[sessionID]; !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the Bitwarden lookup did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBitwardenLookupRunsOffTheWindowThread(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.session = "test-session"

	started := make(chan struct{})
	release := make(chan struct{})
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(ctx context.Context, session string) ([]byte, error) {
		if session != "test-session" {
			t.Errorf("bw session = %q", session)
		}
		close(started)
		<-release
		return []byte(`[{"name":"A-root","login":{"username":"deploy","password":"p1","uris":[{"uri":"prod.example.com"}]}}]`), nil
	}

	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the lookup did not start")
	}
	if state.modal != modalNone {
		t.Fatalf("modal %d while the lookup is blocked: the window thread waited for it", state.modal)
	}
	if len(fake.passwords) != 0 {
		t.Fatalf("passwords sent before the lookup finished: %v", fake.passwords)
	}
	close(release)
	waitBitwardenLookup(t, state, state.sessions[0].ID)
	if len(fake.passwords) != 1 || fake.passwords[0] != "p1" {
		t.Fatalf("passwords = %v, want [p1]", fake.passwords)
	}
}

func TestBitwardenUnlockFormFollowsLanguage(t *testing.T) {
	world, opts := newWorld(t)
	opts = withSystemLanguages(opts, "en")
	opts.Group = NewGroup()
	first := newTestState(t, opts)
	opts.WindowID = 2
	second := newTestState(t, opts)
	setBitwardenTestHost(t, first)
	first.bitwarden.envRead = true
	fake := connect(t, first, world)
	const diagnostic = "prior diagnostic: %s"
	first.bitwarden.unlockError = diagnostic
	askForPassword(first, fake, 1)
	second.Click(hitSettings)
	clickSettingsChoice(t, second, second.settingsLanguageLabel(i18n.Russian))
	if first.language != i18n.Russian || first.form.dialogError != diagnostic {
		t.Fatal("language change lost the prior unlock diagnostic")
	}
	m := i18n.For(i18n.Russian)
	if first.form.title != m.BitwardenUnlockTitle || first.form.description != m.BitwardenUnlockDescription ||
		first.form.fields[0].label != m.BitwardenMasterPassword || first.form.submit != m.BitwardenUnlockSubmit {
		t.Fatal("unlock form labels did not follow the language change")
	}
	first.Click(hitFormSubmit)
	if first.form.dialogError != first.messages.BitwardenUnlockRequired {
		t.Fatal("empty submission did not show a validation error")
	}
	const draft = "synthetic draft"
	first.form.set(0, draft)
	driver := modalEventDriverSize(t, first, 1400, 900)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	field := hitFormFieldList.At(0)
	clickPaintedHit(t, driver, field)
	password := &first.form.fields[0]
	password.editor.SetSelection(text.Range{Start: 9, End: 3})
	selection, caret := password.editor.Selection(), password.editor.Caret()

	clickSettingsChoice(t, second, second.settingsLanguageLabel(i18n.English))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if first.language != i18n.English || first.form.dialogError != first.messages.BitwardenUnlockRequired {
		t.Fatal("validation error did not follow the language change")
	}
	if first.modal != modalForm || !password.pageField.Secure || first.form.value(0) != draft ||
		driver.Snapshot().Focused != field || password.editor.Selection() != selection || password.editor.Caret() != caret {
		t.Fatal("language change lost the masked draft, focus or selection")
	}
}

func TestBitwardenUnlockFormCancelEndsThePrompt(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.envRead = true
	state.bitwarden.session = ""
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	if state.modal != modalForm || state.form.title != state.messages.BitwardenUnlockTitle {
		t.Fatalf("modal %d, title %q", state.modal, state.form.title)
	}
	state.Click(hitFormCancel)
	if fake.canceled != 1 || state.modal != modalNone {
		t.Fatalf("canceled=%d modal=%d", fake.canceled, state.modal)
	}
	state.Wake()
	if state.modal != modalNone {
		t.Fatalf("the unlock dialog came back: modal=%d", state.modal)
	}
}

func TestBitwardenLockedSessionOpensUnlockForm(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.envRead = true
	state.bitwarden.session = "stale"
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(context.Context, string) ([]byte, error) { return nil, errBitwardenLocked }

	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	waitBitwardenLookup(t, state, state.sessions[0].ID)
	if state.modal != modalForm || state.form.title != state.messages.BitwardenUnlockTitle {
		t.Fatalf("modal %d, title %q", state.modal, state.form.title)
	}
	if state.bitwarden.session != "" {
		t.Fatalf("stale session = %q", state.bitwarden.session)
	}
}

func TestBitwardenFallbackPasswordDialogCannotSave(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.session = "test-session"
	state.credentials = append(state.credentials, credential{ID: "shared", Name: "Shared"})
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(context.Context, string) ([]byte, error) { return []byte(`[]`), nil }

	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	waitBitwardenLookup(t, state, state.sessions[0].ID)
	if state.modal != modalPassword {
		t.Fatalf("modal %d, want the password dialog", state.modal)
	}
	if state.passwordError == "" {
		t.Fatal("the password dialog has no lookup error")
	}
	if state.secrets.canSave || state.secrets.save {
		t.Fatalf("the fallback password dialog offers to save: canSave=%v save=%v", state.secrets.canSave, state.secrets.save)
	}
	if got := state.passwordCredentialCandidates(&state.sessions[0]); len(got) != 0 {
		t.Fatalf("the fallback password dialog offers shared credentials: %v", got)
	}
}

func TestBitwardenUnlockKeepsSessionInState(t *testing.T) {
	state := newTestState(t, testOptions(t))
	t.Setenv("BW_SESSION", "inherited")
	state.bitwarden.envRead = true
	original := bitwardenUnlockCLI
	t.Cleanup(func() { bitwardenUnlockCLI = original })
	bitwardenUnlockCLI = func(ctx context.Context, masterPassword string) (string, error) {
		if masterPassword != "master" {
			t.Errorf("master password = %q", masterPassword)
		}
		return "unlocked-key", nil
	}
	state.sessions = append(state.sessions, Session{ID: 1, prompt: 1, phase: sshconn.PhasePasswordPrompt})
	state.startBitwardenUnlock(&state.sessions[0], "master")
	if !state.bitwarden.unlockBusy {
		t.Fatal("the unlock did not start")
	}
	deadline := time.Now().Add(3 * time.Second)
	for state.bitwarden.unlockBusy {
		state.drainAI()
		if time.Now().After(deadline) {
			t.Fatal("the unlock did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if state.bitwarden.session != "unlocked-key" {
		t.Fatalf("session = %q", state.bitwarden.session)
	}
	if got := os.Getenv("BW_SESSION"); got != "inherited" {
		t.Fatalf("BW_SESSION in the process environment = %q, want it unchanged", got)
	}
}

func TestBitwardenDisconnectDismissesUnlockForm(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.envRead = true
	state.bitwarden.session = ""
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	if state.modal != modalForm || !state.bitwarden.unlockFormOpen {
		t.Fatalf("modal %d, unlock form open %v", state.modal, state.bitwarden.unlockFormOpen)
	}
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseClosed })
	state.Wake()
	if state.modal != modalNone || state.bitwarden.unlockFormOpen {
		t.Fatalf("after disconnect: modal %d, unlock form open %v", state.modal, state.bitwarden.unlockFormOpen)
	}
}

func TestBitwardenDisconnectCancelsLookupAndIgnoresIt(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.session = "test-session"

	started := make(chan struct{})
	canceled := make(chan struct{})
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(ctx context.Context, session string) ([]byte, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}

	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	<-started
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseClosed })
	state.Wake()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("the lookup was not cancelled by the disconnect")
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(state.bitwarden.lookups) != 0 {
		state.drainAI()
		if time.Now().After(deadline) {
			t.Fatal("the lookup was not forgotten")
		}
		time.Sleep(time.Millisecond)
	}
	state.drainAI()
	if len(fake.passwords) != 0 {
		t.Fatalf("a stale lookup sent passwords after the disconnect: %v", fake.passwords)
	}
}

func TestBitwardenStoppedUnlockIgnoresItsLateResult(t *testing.T) {
	state := newTestState(t, testOptions(t))
	started := make(chan struct{})
	release := make(chan struct{})
	original := bitwardenUnlockCLI
	t.Cleanup(func() { bitwardenUnlockCLI = original })
	bitwardenUnlockCLI = func(ctx context.Context, masterPassword string) (string, error) {
		close(started)
		<-release
		return "", errors.New("context canceled")
	}
	state.startBitwardenUnlock(&Session{ID: 1}, "master")
	<-started
	state.stopBitwardenUnlock()
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		state.drainAI()
		if state.bitwarden.unlockError != "" {
			t.Fatalf("a cancelled unlock wrote its error: %q", state.bitwarden.unlockError)
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if state.bitwarden.unlockBusy || state.bitwarden.unlockSession != 0 {
		t.Fatalf("unlock state after late result: busy=%v session=%d", state.bitwarden.unlockBusy, state.bitwarden.unlockSession)
	}
}

func TestBitwardenTabTeardownCancelsPendingUnlock(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.envRead = true
	state.bitwarden.session = ""
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	if state.modal != modalForm {
		t.Fatalf("modal %d, want the unlock form", state.modal)
	}

	started := make(chan struct{})
	canceled := make(chan struct{})
	original := bitwardenUnlockCLI
	t.Cleanup(func() { bitwardenUnlockCLI = original })
	bitwardenUnlockCLI = func(ctx context.Context, masterPassword string) (string, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return "", ctx.Err()
	}
	state.form.set(0, "master")
	state.submitForm()
	<-started
	state.closeSession(state.sessions[0].ID)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("a tab teardown did not cancel the pending unlock")
	}
	state.drainAI()
	if state.bitwarden.session != "" || state.bitwarden.unlockBusy || state.bitwarden.unlockError != "" {
		t.Fatalf("after teardown: session=%q busy=%v error=%q", state.bitwarden.session, state.bitwarden.unlockBusy, state.bitwarden.unlockError)
	}
}

func TestBitwardenLateUnlockIgnoredWhenPromptChanged(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.envRead = true
	state.bitwarden.session = ""
	fake := connect(t, state, world)
	askForPassword(state, fake, 1)

	started := make(chan struct{})
	release := make(chan struct{})
	original := bitwardenUnlockCLI
	t.Cleanup(func() { bitwardenUnlockCLI = original })
	bitwardenUnlockCLI = func(ctx context.Context, masterPassword string) (string, error) {
		close(started)
		<-release
		return "unlocked-key", nil
	}
	state.form.set(0, "master")
	state.submitForm()
	<-started
	state.sessions[0].prompt++
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for state.bitwarden.unlockBusy {
		state.drainAI()
		if time.Now().After(deadline) {
			t.Fatal("the unlock did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if state.bitwarden.session != "" {
		t.Fatalf("a stale unlock set the session: %q", state.bitwarden.session)
	}
}

func TestBitwardenAuthUsesDialedJumpPolicy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	endpoint := sshconn.Endpoint{Host: "jump.example", Port: 22, User: "SYSTEM"}
	state.hosts = []Host{
		{ID: 1, Label: "jump pass", Protocol: protocolSSH, Address: "jump.example", Port: 22, User: "SYSTEM", Auth: authPassword},
		{ID: 2, Label: "jump bw", Protocol: protocolSSH, Address: "jump.example", Port: 22, User: "SYSTEM", Auth: authBitwarden},
	}
	session := &Session{role: sshconn.EndpointProxyJump, endpoint: endpoint, jumpPolicies: []jumpPolicy{{id: 2, auth: authBitwarden, endpoint: endpoint}}}
	if !state.bitwardenAuth(session) {
		t.Fatal("a Bitwarden jump policy was not recognized")
	}
	session.jumpPolicies[0].auth = authPassword
	if state.bitwardenAuth(session) {
		t.Fatal("a non-Bitwarden jump policy was taken as Bitwarden")
	}
	session.jumpPolicies = []jumpPolicy{
		{id: 1, auth: authPassword, endpoint: endpoint},
		{id: 2, auth: authBitwarden, endpoint: endpoint},
	}
	if !state.bitwardenAuth(session) {
		t.Fatal("a duplicate endpoint must use its last (inner) matching policy")
	}
	session.jumpPolicies = []jumpPolicy{
		{id: 2, auth: authBitwarden, endpoint: endpoint},
		{id: 1, auth: authPassword, endpoint: endpoint},
	}
	if state.bitwardenAuth(session) {
		t.Fatal("a duplicate endpoint's last (inner) non-Bitwarden policy must win")
	}
}

func TestBitwardenLookupAfterRedialStartsANewLookup(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	setBitwardenTestHost(t, state)
	state.bitwarden.session = "test-session"

	started := make(chan struct{}, 1)
	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(ctx context.Context, session string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}

	fake := connect(t, state, world)
	askForPassword(state, fake, 1)
	<-started
	oldLookup := state.bitwarden.lookups[state.sessions[0].ID]
	newConn := &fakeConn{}
	state.sessions[0].conn = newConn
	state.sessions[0].prompt = 1 // a new connection reuses prompt number 1
	state.showNextPrompt()
	lookup := state.bitwarden.lookups[state.sessions[0].ID]
	if lookup == nil || lookup == oldLookup || lookup.conn != newConn {
		t.Fatalf("the redial did not start a new lookup: %+v", lookup)
	}
	// The second worker must have read the stub before cleanup restores it.
	select {
	case <-started:
	case <-time.After(waitBudget()):
		t.Fatal("the new lookup did not start")
	}
}

func TestHostTestBitwardenAuthUsesDialedJumpPolicy(t *testing.T) {
	state := newTestState(t, testOptions(t))
	endpoint := sshconn.Endpoint{Host: "jump.example", Port: 22, User: "SYSTEM"}
	state.hostTest.draft = Host{Protocol: protocolSSH, Address: "target.example.com", Auth: authPassword}
	state.hostTest.jumpPolicies = []jumpPolicy{{id: 1, auth: authBitwarden, endpoint: endpoint}}
	if !state.hostTestBitwardenAuth(sshconn.Status{Endpoint: endpoint, EndpointRole: sshconn.EndpointProxyJump}) {
		t.Fatal("a Bitwarden jump policy was not recognized by the host test")
	}
	if state.hostTestBitwardenAuth(sshconn.Status{Endpoint: endpoint, EndpointRole: sshconn.EndpointTarget}) {
		t.Fatal("the non-Bitwarden target was taken as Bitwarden")
	}
	state.hostTest.jumpPolicies = []jumpPolicy{
		{id: 1, auth: authPassword, endpoint: endpoint},
		{id: 2, auth: authBitwarden, endpoint: endpoint},
	}
	if !state.hostTestBitwardenAuth(sshconn.Status{Endpoint: endpoint, EndpointRole: sshconn.EndpointProxyJump}) {
		t.Fatal("a duplicate endpoint must use its last (inner) matching jump policy")
	}
}

func TestHostTestWithBitwardenUsesTheVaultNotTheHiddenPassword(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	editProduction(t, state)
	typeInto(state, hitDialogPassword, "hidden-old-password")
	chooseSelectOption(t, state, state.messages.FieldAuthentication, state.messages.AuthBitwarden)
	state.bitwarden.session = "test-session"

	original := bitwardenListItems
	t.Cleanup(func() { bitwardenListItems = original })
	bitwardenListItems = func(context.Context, string) ([]byte, error) {
		return []byte(`[{"name":"Production","login":{"username":"deploy","password":"from-bitwarden","uris":[{"uri":"prod.example.com"}]}}]`), nil
	}

	state.Click(hitDialogTest)
	if len(world.conns) != 1 {
		t.Fatalf("test dials = %d", len(world.conns))
	}
	conn := world.conns[0]
	conn.set(func(s *sshconn.Status) {
		s.Phase, s.Attempt = sshconn.PhasePasswordPrompt, 1
		s.Round = 1
		s.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}}
		s.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
	deadline := time.Now().Add(3 * time.Second)
	for state.hostTest.outcome == hostTestRunning && len(conn.passwords) == 0 {
		state.drainAI()
		if time.Now().After(deadline) {
			t.Fatal("the Bitwarden host test lookup did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	if len(conn.passwords) != 1 || conn.passwords[0] != "from-bitwarden" {
		t.Fatalf("passwords = %v, want [from-bitwarden]", conn.passwords)
	}
}

func TestBitwardenUnlockFormSurvivesEarlierTabRemoval(t *testing.T) {
	for _, action := range []string{"cancel", "unlock"} {
		t.Run(action, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			setBitwardenTestHost(t, state)
			state.bitwarden.envRead = true
			first := connect(t, state, world)
			for range 2 {
				state.newHostSession(state.hosts[0])
			}
			if len(world.conns) != 3 {
				t.Fatalf("dials=%d, want 3", len(world.conns))
			}
			second, third := world.conns[1], world.conns[2]
			ids := []uint32{state.sessions[0].ID, state.sessions[1].ID, state.sessions[2].ID}
			askForPassword(state, second, 1)
			if state.modal != modalForm || state.modalSession != ids[1] || !state.bitwarden.unlockFormOpen {
				t.Fatalf("unlock modal=%d session=%d, want second tab %d", state.modal, state.modalSession, ids[1])
			}
			if state.form.fields[0].label != state.messages.BitwardenMasterPassword || state.form.fields[0].label == state.messages.FieldPassword {
				t.Fatalf("unlock field label = %q", state.form.fields[0].label)
			}
			originalList, originalUnlock := bitwardenListItems, bitwardenUnlockCLI
			t.Cleanup(func() { bitwardenListItems, bitwardenUnlockCLI = originalList, originalUnlock })
			bitwardenUnlockCLI = func(_ context.Context, password string) (string, error) {
				if password != "master" {
					t.Errorf("master password = %q", password)
				}
				return "unlocked-key", nil
			}
			bitwardenListItems = func(_ context.Context, key string) ([]byte, error) {
				if key != "unlocked-key" {
					t.Errorf("vault key = %q", key)
				}
				return []byte(`[{"name":"Production","login":{"username":"deploy","password":"from-bitwarden","uris":[{"uri":"prod.example.com"}]}}]`), nil
			}
			state.closeSession(ids[0])
			if state.bitwardenSessionByID(ids[1]) == nil || state.bitwardenSessionByID(ids[2]) == nil || state.modal != modalForm || state.modalSession != ids[1] {
				t.Fatalf("closing first tab lost the second tab's form: modal=%d session=%d", state.modal, state.modalSession)
			}
			if action == "cancel" {
				state.Click(hitFormCancel)
				if first.canceled != 1 || second.canceled != 1 || third.canceled != 0 {
					t.Fatalf("cancels first=%d second=%d third=%d", first.canceled, second.canceled, third.canceled)
				}
				if state.modal != modalNone {
					t.Fatalf("cancel reopened modal %d", state.modal)
				}
				state.Wake()
				if state.modal != modalNone {
					t.Fatalf("pump reopened modal %d", state.modal)
				}
				return
			}
			state.form.set(0, "master")
			state.submitForm()
			deadline := time.Now().Add(3 * time.Second)
			for len(second.passwords) == 0 {
				state.drainAI()
				if time.Now().After(deadline) {
					t.Fatal("the second tab did not receive the unlocked password")
				}
				time.Sleep(time.Millisecond)
			}
			if len(second.passwords) != 1 || second.passwords[0] != "from-bitwarden" || len(first.passwords) != 0 || len(third.passwords) != 0 || first.canceled != 1 || second.canceled != 0 || third.canceled != 0 {
				t.Fatalf("passwords first=%v second=%v third=%v; cancels %d/%d/%d", first.passwords, second.passwords, third.passwords, first.canceled, second.canceled, third.canceled)
			}
		})
	}
}

func TestBitwardenUnlockFormDropsGoneConnection(t *testing.T) {
	for _, action := range []string{"cancel", "run"} {
		t.Run(action, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			setBitwardenTestHost(t, state)
			state.bitwarden.envRead = true
			fake := connect(t, state, world)
			askForPassword(state, fake, 1)
			id := state.sessions[0].ID
			cancel, run := state.form.cancel, state.form.run
			state.form.set(0, "master")
			state.closeSession(id)
			if action == "cancel" {
				cancel(state)
			} else {
				run(state, &state.form)
			}
			if state.modal != modalNone || state.bitwarden.unlockFormOpen || state.bitwarden.unlockBusy || state.bitwarden.lookups[id] != nil || fake.canceled != 1 {
				t.Fatalf("gone prompt modal=%d open=%v busy=%v lookup=%v canceled=%d", state.modal, state.bitwarden.unlockFormOpen, state.bitwarden.unlockBusy, state.bitwarden.lookups[id], fake.canceled)
			}
			state.Wake()
			if state.modal != modalNone {
				t.Fatalf("gone prompt reopened modal %d", state.modal)
			}
		})
	}
}

func TestBitwardenBackgroundConnectionRemovalsClearUnlock(t *testing.T) {
	for _, kind := range []string{"forward", "web"} {
		t.Run(kind, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			setBitwardenTestHost(t, state)
			state.bitwarden.envRead = true
			var id uint32
			var closeConnection func()
			if kind == "forward" {
				host := state.hosts[0]
				tunnel := state.newForwardTunnel(host)
				id = tunnel.id
				state.dialForwardTunnel(tunnel)
				closeConnection = func() { state.closeForwardTunnel(tunnel) }
			} else {
				jump := state.hosts[0]
				web := Host{ID: 102, CatalogID: "host_web", Label: "Panel", Protocol: protocolWeb, Address: "https://panel.internal/login"}
				state.startWebRouteBrowser(web, jump, proxyRecord{})
				id = state.webBrowsers[0].session.ID
				closeConnection = func() { state.closeWebRouteBrowser(state.webBrowsers[0]) }
			}
			fake := world.conns[0]
			askForPassword(state, fake, 1)
			if state.modal != modalForm || state.modalSession != id || !state.bitwarden.unlockFormOpen {
				t.Fatalf("modal=%d session=%d, want unlock for %d", state.modal, state.modalSession, id)
			}
			closeConnection()
			if state.modal != modalNone || state.bitwarden.unlockFormOpen || state.bitwarden.lookups[id] != nil || fake.canceled != 1 {
				t.Fatalf("after removal modal=%d open=%v lookup=%v canceled=%d", state.modal, state.bitwarden.unlockFormOpen, state.bitwarden.lookups[id], fake.canceled)
			}
			state.Wake()
			if state.modal != modalNone {
				t.Fatalf("removed connection reopened modal %d", state.modal)
			}
		})
	}
}

func TestBitwardenCommandsBoundInheritedPipes(t *testing.T) {
	for _, args := range [][]string{
		{"--nointeraction", "list", "items"},
		{"--nointeraction", "unlock", "--passwordenv", bitwardenUnlockEnv, "--raw"},
	} {
		command := bitwardenCommand(context.Background(), args...)
		if command.WaitDelay <= 0 || command.WaitDelay >= bitwardenTimeout {
			t.Fatalf("%v: inherited pipes can wait %v, want a positive delay shorter than the command timeout", args, command.WaitDelay)
		}
	}
}
