package workbench

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
)

func telnetLoginLines(login *telnetLogin, text string, now time.Duration) []string {
	lines, n := login.feed(text, now)
	return append([]string(nil), lines[:n]...)
}

func TestTelnetLoginAnswersPromptsOnceAcrossReads(t *testing.T) {
	login := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(login, "User", time.Millisecond); len(got) != 0 {
		t.Fatalf("partial username prompt produced %q", got)
	}
	if got := telnetLoginLines(login, "name: ", 2*time.Millisecond); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("username prompt answer = %q, want admin", got)
	}
	if got := telnetLoginLines(login, "Pass", 3*time.Millisecond); len(got) != 0 {
		t.Fatalf("partial password prompt produced %q", got)
	}
	if got := telnetLoginLines(login, "word: ", 4*time.Millisecond); !slices.Equal(got, []string{"swordfish"}) {
		t.Fatalf("password prompt answer = %q", got)
	}
	if !login.stopped || login.password != "" || login.tail != "" {
		t.Fatalf("finished login kept state: stopped=%v pass=%q tail=%q", login.stopped, login.password, login.tail)
	}
	if got := telnetLoginLines(login, "Password: ", 5*time.Millisecond); len(got) != 0 {
		t.Fatalf("repeated password prompt produced %q, want nothing", got)
	}
}

func TestTelnetLoginAnswersCombinedPromptsInOneRead(t *testing.T) {
	login := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(login, "login:\r\nPassword: ", time.Millisecond); !slices.Equal(got, []string{"admin", "swordfish"}) {
		t.Fatalf("combined prompts answered %q", got)
	}
	if !login.stopped {
		t.Fatal("combined prompts left the password exchange armed")
	}
}

func TestTelnetLoginUsernameOnlyAndPasswordOnly(t *testing.T) {
	onlyUser := newTelnetLogin("admin", "", false, 0)
	if got := telnetLoginLines(onlyUser, "login: ", time.Millisecond); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("username-only answer = %q", got)
	}
	if !onlyUser.stopped {
		t.Fatal("username-only exchange stayed armed")
	}
	if got := telnetLoginLines(onlyUser, "Password: ", 2*time.Millisecond); len(got) != 0 {
		t.Fatalf("username-only exchange sent %q at a password prompt", got)
	}

	onlyPassword := newTelnetLogin("", "swordfish", true, 0)
	if got := telnetLoginLines(onlyPassword, "login: ", time.Millisecond); !slices.Equal(got, []string{""}) {
		t.Fatalf("blank username answer = %q", got)
	}
	if onlyPassword.stopped {
		t.Fatal("username prompt stopped a password-only exchange")
	}
	if got := telnetLoginLines(onlyPassword, "Password: ", 2*time.Millisecond); !slices.Equal(got, []string{"swordfish"}) {
		t.Fatalf("password-only answer = %q", got)
	}
	if !onlyPassword.stopped {
		t.Fatal("password-only exchange stayed armed")
	}
}

func TestTelnetLoginWakesContinuePromptOnce(t *testing.T) {
	login := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(login, "Press RETURN to continue. ", time.Millisecond); !slices.Equal(got, []string{""}) {
		t.Fatalf("continue prompt answer = %q, want one empty line", got)
	}
	if got := telnetLoginLines(login, "Press RETURN to continue. ", 2*time.Millisecond); len(got) != 0 {
		t.Fatalf("continue prompt answered twice: %q", got)
	}
	if login.stopped {
		t.Fatal("continue prompt stopped the exchange before login")
	}
	if got := telnetLoginLines(login, "login: ", 3*time.Millisecond); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("username after wake = %q", got)
	}
	if got := telnetLoginLines(login, "Password: ", 4*time.Millisecond); !slices.Equal(got, []string{"swordfish"}) {
		t.Fatalf("password after wake = %q", got)
	}
}

func TestTelnetLoginWakesContinuePromptVariants(t *testing.T) {
	for _, text := range []string{
		"Press RETURN to get started!",
		"Press any key to continue . . .",
		"Hit Enter to begin",
		"请按回车继续\r\n",
	} {
		login := newTelnetLogin("admin", "swordfish", true, 0)
		if got := telnetLoginLines(login, text, time.Millisecond); !slices.Equal(got, []string{""}) {
			t.Fatalf("%q answer = %q, want one empty line", text, got)
		}
	}
	login := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(login, "Press return for the menu.\r\n", time.Millisecond); len(got) != 0 || login.stopped {
		t.Fatalf("unrelated press notice answered %q stopped=%v", got, login.stopped)
	}
}

func TestTelnetLoginBannerAndPromptShapes(t *testing.T) {
	login := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(login, "Last login: yesterday from console\r\n", time.Millisecond); len(got) != 0 {
		t.Fatalf("last-login notice answered %q", got)
	}
	banner := "\x1b[32m" + strings.Repeat("banner ", 400) + "\r\n用户名：\x1b[0m"
	if got := telnetLoginLines(login, banner, 2*time.Millisecond); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("Chinese username prompt with long banner answered %q", got)
	}
	if got := telnetLoginLines(login, "\x1b[1m密码：\x1b[0m", 3*time.Millisecond); !slices.Equal(got, []string{"swordfish"}) {
		t.Fatalf("ANSI Chinese password prompt answered %q", got)
	}
}

func TestTelnetLoginStopsWhenLoginIsOver(t *testing.T) {
	atPrompt := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(atPrompt, "router# ", time.Millisecond); len(got) != 0 {
		t.Fatalf("command prompt produced %q", got)
	}
	if !atPrompt.stopped {
		t.Fatal("command prompt left the exchange armed")
	}
	if got := telnetLoginLines(atPrompt, "Password: ", 2*time.Millisecond); len(got) != 0 {
		t.Fatalf("later password prompt got %q after the exchange was over", got)
	}

	withoutPassword := newTelnetLogin("admin", "", false, 0)
	if got := telnetLoginLines(withoutPassword, "Password: ", time.Millisecond); len(got) != 0 {
		t.Fatalf("password prompt without saved password got %q", got)
	}
	if !withoutPassword.stopped {
		t.Fatal("unanswerable password prompt left the exchange armed")
	}
}

func TestTelnetLoginExpiresAfterMinuteOnTheWorkbenchClock(t *testing.T) {
	login := newTelnetLogin("admin", "swordfish", true, time.Second)
	if got := telnetLoginLines(login, "login: ", time.Second+telnetLoginTimeout); !slices.Equal(got, []string{"admin"}) {
		t.Fatalf("prompt at the timeout boundary answered %q", got)
	}
	late := newTelnetLogin("admin", "swordfish", true, 0)
	if got := telnetLoginLines(late, "login: ", telnetLoginTimeout+time.Millisecond); len(got) != 0 {
		t.Fatalf("expired login answered %q", got)
	}
	if !late.stopped {
		t.Fatal("expired login stayed armed")
	}
}

func TestTelnetLoginCanSendASavedEmptyPassword(t *testing.T) {
	login := newTelnetLogin("admin", "", true, 0)
	if got := telnetLoginLines(login, "Password: ", time.Millisecond); !slices.Equal(got, []string{""}) {
		t.Fatalf("saved empty password answer = %q", got)
	}
}

func TestTelnetTargetsUseTheSharedParser(t *testing.T) {
	parsed, err := parseConnection("telnet://alice:user:password@switch.example.com:2323/")
	if err != nil || parsed.protocol != protocolTelnet || parsed.host != "switch.example.com" || parsed.port != 2323 || parsed.user != "alice" || parsed.password != "user:password" || !parsed.explicitPort {
		t.Fatalf("Telnet URL = %+v, %v", parsed, err)
	}
	command, err := parseConnection("telnet alice@switch.example.com 2323")
	if err != nil || command.protocol != protocolTelnet || command.host != "switch.example.com" || command.port != 2323 || command.user != "alice" || command.password != "" || !command.explicitPort {
		t.Fatalf("Telnet command target = %+v, %v", command, err)
	}
	short, err := parseConnection("telnet 192.168.3.222")
	if err != nil || short.protocol != protocolTelnet || short.host != "192.168.3.222" || short.port != defaultTelnetPort || short.explicitPort {
		t.Fatalf("Telnet host target = %+v, %v", short, err)
	}
}

func TestTelnetHostSavesRestoresAndClearsItsAccount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolTelnet)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogPassword); !ok {
		t.Fatal("Telnet host form painted no password field")
	}
	if state.hostEndpointRows() != 3 {
		t.Fatalf("Telnet form rows = %d, want 3", state.hostEndpointRows())
	}
	typeInto(state, hitDialogLabel, "Switch")
	typeInto(state, hitDialogAddress, "switch.example.com")
	typeInto(state, hitDialogUser, "admin")
	typeInto(state, hitDialogPassword, "swordfish")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("Telnet host was not saved: modal=%d error=%q", state.modal, state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Protocol != protocolTelnet || host.User != "admin" || host.Port != defaultTelnetPort {
		t.Fatalf("saved Telnet host = %+v", host)
	}
	name := hostSecretName(host.CatalogID, hostPasswordPart)
	if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "swordfish" {
		t.Fatalf("saved Telnet password = %q found=%v err=%v", value, found, err)
	}
	if copyName, ok := state.hostPasswordSecretNameForCopy(host); !ok || copyName != name {
		t.Fatalf("copy secret name = %q %v, want %q", copyName, ok, name)
	}

	state.openEditHostID(host.ID)
	if state.editor.password.String() != "swordfish" || !state.editor.passwordSaved {
		t.Fatalf("editing prefilled %q saved=%v", state.editor.password.String(), state.editor.passwordSaved)
	}
	state.editor.password = text.Editor{}
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("cleared Telnet password did not save: modal=%d error=%q", state.modal, state.dialogError)
	}
	if _, found, err := state.secrets.vault.Get(name); err != nil || found {
		t.Fatalf("cleared Telnet password remains: found=%v err=%v", found, err)
	}
}

func TestTelnetHostUsesSharedPasswordCredential(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.credentials = []credential{{ID: "cred_1", Name: "Shared", User: "ops"}}
	state.openHostDialog()
	state.editor.setProtocol(protocolTelnet)
	state.editor.credential = "cred_1"
	if !state.hostOffersCredential() {
		t.Fatal("Telnet host does not offer shared credentials")
	}
	typeInto(state, hitDialogLabel, "Switch")
	typeInto(state, hitDialogAddress, "switch.example.com")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("shared-credential Telnet host was not saved: modal=%d error=%q", state.modal, state.dialogError)
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Protocol != protocolTelnet || host.Credential != "cred_1" || host.User != "" {
		t.Fatalf("shared-credential Telnet host = %+v", host)
	}
	if name, ok := state.hostPasswordSecretNameForCopy(host); !ok || name != credentialSecretName("cred_1") {
		t.Fatalf("shared-credential copy secret = %q %v", name, ok)
	}
}

func TestHostsBatchEditAllowsTelnetUserAndCredential(t *testing.T) {
	form := &formDialog{}
	form.selectedFields[batchUser] = true
	if field := incompatibleBatchHostField(Host{Protocol: protocolTelnet}, form); field >= 0 {
		t.Fatalf("Telnet user reported as unsupported field %d", field)
	}
	form = &formDialog{}
	form.selectedFields[batchCredential] = true
	if field := incompatibleBatchHostField(Host{Protocol: protocolTelnet}, form); field >= 0 {
		t.Fatalf("Telnet credential reported as unsupported field %d", field)
	}
	if field := incompatibleBatchHostField(Host{Protocol: protocolSerial}, form); field != batchCredential {
		t.Fatalf("serial credential unsupported field = %d, want %d", field, batchCredential)
	}
}

func TestTelnetHostUsesSavedAccountOnLoginPrompts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	host := addStreamHost(state, Host{Label: "Switch", Address: "switch.example.com", Port: defaultTelnetPort, Protocol: protocolTelnet, User: "admin"})
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "swordfish"); err != nil {
		t.Fatal(err)
	}
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil && len(streams.shells) == 1
	})
	shell := streams.shells[0]
	take := func() string {
		t.Helper()
		got := shell.typed()
		shell.mu.Lock()
		shell.input = nil
		shell.mu.Unlock()
		return got
	}

	shell.say("login: ")
	state.Wake()
	if got := take(); got != "admin\r" {
		t.Fatalf("login prompt sent %q, want admin Enter", got)
	}
	shell.say("Password: ")
	state.Wake()
	if got := take(); got != "swordfish\r" {
		t.Fatalf("password prompt sent %q, want the saved password and Enter", got)
	}
	if session.term.telnetLogin != nil {
		t.Fatal("Telnet login stayed armed after sending the saved password")
	}
	shell.say("Password: ")
	state.Wake()
	if got := take(); got != "" {
		t.Fatalf("repeated password prompt sent %q", got)
	}
}

func TestTelnetLoginIsCancelledByUserInput(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	host := addStreamHost(state, Host{Label: "Switch", Address: "switch.example.com", Port: defaultTelnetPort, Protocol: protocolTelnet, User: "admin"})
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "swordfish"); err != nil {
		t.Fatal(err)
	}
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil && len(streams.shells) == 1
	})
	shell := streams.shells[0]
	shell.say("login: ")
	state.Wake()
	shell.mu.Lock()
	shell.input = nil
	shell.mu.Unlock()
	session.term.deliverLogicalInput(injectionInput{bytes: []byte("x"), logical: []byte("x"), typing: true}, true)
	if session.term.telnetLogin != nil {
		t.Fatal("user input did not cancel the Telnet login")
	}
	shell.mu.Lock()
	shell.input = nil
	shell.mu.Unlock()
	shell.say("Password: ")
	state.Wake()
	if got := shell.typed(); got != "" {
		t.Fatalf("cancelled Telnet login sent %q at the password prompt", got)
	}
}

func TestTelnetLinkPasswordIsUsedOnceAndNeverSaved(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	streams := &streamWorld{}
	streams.install(state)
	parsed, err := parseConnection("telnet://alice:user:password@switch.example.com:2323/")
	if err != nil {
		t.Fatal(err)
	}
	state.connectParsed(parsed)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the linked Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil && len(streams.shells) == 1
	})
	if session.host.User != "alice" || session.host.Port != 2323 || session.host.linkPassword != "" {
		t.Fatalf("linked host = user %q port %d remaining link password %q", session.host.User, session.host.Port, session.host.linkPassword)
	}
	shell := streams.shells[0]
	shell.say("login: ")
	state.Wake()
	if got := shell.typed(); !strings.HasPrefix(got, "alice\r") {
		t.Fatalf("link login prompt sent %q", got)
	}
	shell.mu.Lock()
	shell.input = nil
	shell.mu.Unlock()
	shell.say("Password: ")
	state.Wake()
	if got := shell.typed(); got != "user:password\r" {
		t.Fatalf("link password prompt sent %q", got)
	}
	if state.secrets.vault.Len() > 0 {
		names, err := state.secrets.vault.Names()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if value, found, err := state.secrets.vault.Get(name); err == nil && found && strings.Contains(value, "user:password") {
				t.Fatalf("one-time link password was saved in the vault as %q", name)
			}
		}
	}
}

func TestTelnetLoginUsesSharedCredentialAccount(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.credentials = []credential{{ID: "cred_1", Name: "Shared", User: "ops"}}
	if err := state.secrets.vault.Set(credentialSecretName("cred_1"), "shared-secret"); err != nil {
		t.Fatal(err)
	}
	streams := &streamWorld{}
	streams.install(state)
	addStreamHost(state, Host{Label: "Switch", Address: "switch.example.com", Port: defaultTelnetPort, Protocol: protocolTelnet, Credential: "cred_1"})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the Telnet shell", func() bool {
		return session.term != nil && session.term.shell != nil && len(streams.shells) == 1
	})
	shell := streams.shells[0]
	shell.say("login: ")
	state.Wake()
	if got := shell.typed(); got != "ops\r" {
		t.Fatalf("shared-credential login sent %q, want ops Enter", got)
	}
	shell.mu.Lock()
	shell.input = nil
	shell.mu.Unlock()
	shell.say("Password: ")
	state.Wake()
	if got := shell.typed(); got != "shared-secret\r" {
		t.Fatalf("shared-credential password sent %q", got)
	}
}
