package workbench

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/vault"
)

// fakeClipboard models Viva's plain and sensitive clipboard operations using a
// monotonic sequence counter instead of reading back clipboard plaintext.
type fakeClipboard struct {
	text           string
	seq            uint64
	plainCalls     int
	sensitiveCalls int
	clearCalls     int
}

func (clip *fakeClipboard) bind(options *Options) {
	options.SetClipboardText = clip.setPlain
	options.SetSensitiveClipboardText = clip.setSensitive
	options.SensitiveClipboard = func() bool { return true }
}

func (clip *fakeClipboard) setPlain(value string) error {
	clip.plainCalls++
	clip.seq++
	clip.text = value
	return nil
}

func (clip *fakeClipboard) setExternal(value string) {
	clip.seq++
	clip.text = value
}

func (clip *fakeClipboard) setSensitive(value string) (func() (bool, error), error) {
	clip.sensitiveCalls++
	clip.seq++
	clip.text = value
	expected := clip.seq
	var once sync.Once
	return func() (bool, error) {
		cleared := false
		once.Do(func() {
			clip.clearCalls++
			if clip.seq == expected {
				clip.seq++
				clip.text = ""
				cleared = true
			}
		})
		return cleared, nil
	}, nil
}

func TestCopyConnectionInfoWithPasswordFromHostAndTabMenus(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	useChinese(t, state)
	target := state.hosts[1]
	secretName, ok := hostPasswordSecretName(target)
	if !ok {
		t.Fatal("default SSH host has no password secret name")
	}
	if err := state.secrets.vault.Set(secretName, "P@ssw0rd!99"); err != nil {
		t.Fatal(err)
	}

	wantUser := state.login(target)
	want := strings.Join([]string{
		fmt.Sprintf("%s: %s", state.messages.CopyInfoFieldName, target.Label),
		fmt.Sprintf("%s: SSH", state.messages.CopyInfoFieldProtocol),
		fmt.Sprintf("%s: %s", state.messages.FieldAddress, target.Address),
		fmt.Sprintf("%s: %d", state.messages.FieldPort, target.Port),
		fmt.Sprintf("%s: %s", state.messages.FieldUser, wantUser),
		fmt.Sprintf("%s: P@ssw0rd!99", state.messages.FieldPassword),
	}, "\n")

	run := func(source string, openMenu func(), isOpen func() bool, hitID gfx.ID) {
		t.Helper()
		clip.text = ""
		plainBefore, sensitiveBefore := clip.plainCalls, clip.sensitiveCalls
		openMenu()
		chooseMenu(t, state, hitID)
		if isOpen() {
			t.Fatalf("%s stayed open after choosing copy with password", source)
		}
		if state.modal != modalCopyCredentialConfirm || clip.text != "" {
			t.Fatalf("%s: modal=%v copied=%q, want confirmation before copying password", source, state.modal, clip.text)
		}
		state.Click(hitCopyCredentialConfirmOK)
		if clip.sensitiveCalls != sensitiveBefore+1 || clip.plainCalls != plainBefore {
			t.Fatalf("%s: sensitiveCalls=%d plainCalls=%d, want SetSensitiveClipboardText only",
				source, clip.sensitiveCalls-sensitiveBefore, clip.plainCalls-plainBefore)
		}
		if state.modal != modalNone || clip.text != want {
			t.Fatalf("%s: modal=%v copied:\n%s\nwant:\n%s", source, state.modal, clip.text, want)
		}
	}

	run("host menu", func() {
		rightClickHost(state, target.ID)
	}, func() bool { return state.hostMenu.open }, hitHostMenuCopyInfo)

	state.newHostSession(target)
	workspace := state.deck.ActiveWorkspace()
	run("tab menu", func() {
		rightClickTab(state, hitTabList.At(int(workspace)))
	}, func() bool { return state.tabMenu.open }, hitTabMenuCopyInfo)
}

// Copy Password puts the saved password alone on the sensitive clipboard, from
// the host menu and the session tab menu alike, so it can be pasted at a
// prompt that takes nothing else, such as sudo's. The confirmation warns about
// the password alone, and only confirming reads the vault.
func TestCopyPasswordFromHostAndTabMenus(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	useChinese(t, state)
	target := state.hosts[1]
	secretName, ok := hostPasswordSecretName(target)
	if !ok {
		t.Fatal("default SSH host has no password secret name")
	}
	if err := state.secrets.vault.Set(secretName, "sudo-secret"); err != nil {
		t.Fatal(err)
	}
	wantDescription := fmt.Sprintf(state.messages.CopyPasswordConfirmDescriptionFmt,
		target.Label, secretClipboardDisplaySeconds(state.secretClipboardClearAfter()))

	run := func(source string, openMenu func(), isOpen func() bool, hitID gfx.ID) {
		t.Helper()
		clip.text = ""
		plainBefore, sensitiveBefore := clip.plainCalls, clip.sensitiveCalls
		openMenu()
		chooseMenu(t, state, hitID)
		if isOpen() || state.modal != modalCopyCredentialConfirm || clip.text != "" {
			t.Fatalf("%s: open=%v modal=%v copied=%q, want the confirmation before any password",
				source, isOpen(), state.modal, clip.text)
		}
		// The dialog wraps its description over several painted lines.
		if _, texts := paintedTexts(state); !strings.Contains(strings.Join(texts, ""), wantDescription) {
			t.Fatalf("%s: the confirmation does not warn about copying the password alone:\n%s", source, strings.Join(texts, "\n"))
		}
		state.Click(hitCopyCredentialConfirmOK)
		if clip.sensitiveCalls != sensitiveBefore+1 || clip.plainCalls != plainBefore {
			t.Fatalf("%s: sensitiveCalls=%d plainCalls=%d, want SetSensitiveClipboardText only",
				source, clip.sensitiveCalls-sensitiveBefore, clip.plainCalls-plainBefore)
		}
		if state.modal != modalNone || clip.text != "sudo-secret" {
			t.Fatalf("%s: modal=%v copied=%q, want the password alone", source, state.modal, clip.text)
		}
	}

	run("host menu", func() {
		rightClickHost(state, target.ID)
	}, func() bool { return state.hostMenu.open }, hitHostMenuCopyPassword)

	state.newHostSession(target)
	workspace := state.deck.ActiveWorkspace()
	run("tab menu", func() {
		rightClickTab(state, hitTabList.At(int(workspace)))
	}, func() bool { return state.tabMenu.open }, hitTabMenuCopyPassword)
}

func TestCopyCredentialConfirmCanBeCanceledAndConfirmedByKeyboard(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "top-secret"); err != nil {
		t.Fatal(err)
	}

	// Cancel via Cancel button.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	if state.modal != modalCopyCredentialConfirm {
		t.Fatalf("modal = %v, want modalCopyCredentialConfirm", state.modal)
	}
	state.Click(hitCopyCredentialConfirmCancel)
	if state.modal != modalNone || clip.text != "" {
		t.Fatalf("after cancel: modal=%v copied=%q", state.modal, clip.text)
	}

	// Cancel via Escape.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if !result.Handled || state.modal != modalNone || clip.text != "" {
		t.Fatalf("after Escape: handled=%v modal=%v copied=%q", result.Handled, state.modal, clip.text)
	}

	// Confirm via Enter when confirm button is focused.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCopyCredentialConfirmOK})
	if !result.Handled || state.modal != modalNone || !strings.Contains(clip.text, "Password: top-secret") {
		t.Fatalf("after Enter on confirm: handled=%v modal=%v copied=%q", result.Handled, state.modal, clip.text)
	}
}

type scheduledTimer struct {
	delay   time.Duration
	fire    func()
	stopped bool
}

func TestCopiedCredentialAutoClearsClipboardOnlyWhenUnchanged(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	var timers []*scheduledTimer
	options.PostAfter = func(delay time.Duration, fn func()) func() {
		entry := &scheduledTimer{delay: delay, fire: fn}
		timers = append(timers, entry)
		return func() { entry.stopped = true }
	}
	state := newTestState(t, options)
	state.secretClipboardTTL = 12 * time.Second
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "ephemeral-secret"); err != nil {
		t.Fatal(err)
	}

	// 1. Unchanged clipboard is cleared when the scheduled callback fires.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if !strings.Contains(clip.text, "Password: ephemeral-secret") || len(timers) != 1 || timers[0].delay != 12*time.Second {
		t.Fatalf("scheduled = %+v, clipboard = %q", timers, clip.text)
	}
	timers[0].fire()
	if clip.text != "" || state.status != state.messages.CopyCredentialCleared {
		t.Fatalf("after timer callback: clipboard=%q status=%q, want cleared clipboard and status", clip.text, state.status)
	}

	// 2. If another app replaced the clipboard (advancing sequence), the clear
	// handle leaves the newer clipboard content untouched without reading it.
	state.status = "ready"
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if len(timers) != 2 || !strings.Contains(clip.text, "Password: ephemeral-secret") {
		t.Fatalf("second copy timers=%d clipboard=%q", len(timers), clip.text)
	}
	clip.setExternal("user copied something else")
	timers[1].fire()
	if clip.text != "user copied something else" || state.status == state.messages.CopyCredentialCleared {
		t.Fatalf("timer overwrote external clipboard or status: clipboard=%q status=%q", clip.text, state.status)
	}

	// 3. A subsequent non-sensitive copy stops the pending secret timer; even a
	// late callback execution is ignored.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if len(timers) != 3 {
		t.Fatalf("third copy timers=%d", len(timers))
	}
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuName)
	if !timers[2].stopped || clip.text != target.Label {
		t.Fatalf("after plain copy: stopped=%v clipboard=%q, want stopped and %q", timers[2].stopped, clip.text, target.Label)
	}
	timers[2].fire()
	if clip.text != target.Label {
		t.Fatalf("stopped timer cleared plain copy: %q", clip.text)
	}

	// 4. Copying a second secret stops the first timer and supersedes its serial.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	firstTimer := timers[len(timers)-1]
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	secondTimer := timers[len(timers)-1]
	if !firstTimer.stopped || secondTimer.stopped {
		t.Fatalf("first.stopped=%v second.stopped=%v", firstTimer.stopped, secondTimer.stopped)
	}
	firstTimer.fire()
	if !strings.Contains(clip.text, "Password: ephemeral-secret") {
		t.Fatalf("stale serial cleared newer secret: %q", clip.text)
	}
	secondTimer.fire()
	if clip.text != "" {
		t.Fatalf("current timer did not clear secret: %q", clip.text)
	}
}

func TestCloseClearsPendingCopiedCredentialOnlyWhenUnchanged(t *testing.T) {
	// 1. Closing the window before TTL clears the clipboard when unchanged.
	clip1 := &fakeClipboard{}
	options1 := testOptions(t)
	clip1.bind(&options1)
	var timer1 *scheduledTimer
	options1.PostAfter = func(delay time.Duration, fn func()) func() {
		timer1 = &scheduledTimer{delay: delay, fire: fn}
		return func() { timer1.stopped = true }
	}
	state := newTestState(t, options1)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "close-secret"); err != nil {
		t.Fatal(err)
	}
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if !strings.Contains(clip1.text, "Password: close-secret") || !state.secretClipboard.active {
		t.Fatalf("before Close: clipboard=%q active=%v", clip1.text, state.secretClipboard.active)
	}
	state.Close()
	if clip1.text != "" || state.secretClipboard.active || state.secretClipboard.stop != nil || !timer1.stopped {
		t.Fatalf("after Close with unchanged clipboard: clipboard=%q active=%v stopped=%v", clip1.text, state.secretClipboard.active, timer1.stopped)
	}

	// 2. Closing the window after another copy replaced the clipboard leaves
	// the newer clipboard text intact while still disarming the timer.
	clip2 := &fakeClipboard{}
	options2 := testOptions(t)
	clip2.bind(&options2)
	var timer2 *scheduledTimer
	options2.PostAfter = func(delay time.Duration, fn func()) func() {
		timer2 = &scheduledTimer{delay: delay, fire: fn}
		return func() { timer2.stopped = true }
	}
	state2 := newTestState(t, options2)
	target2 := state2.hosts[1]
	secretName2, _ := hostPasswordSecretName(target2)
	if err := state2.secrets.vault.Set(secretName2, "close-secret-2"); err != nil {
		t.Fatal(err)
	}
	rightClickHost(state2, target2.ID)
	chooseMenu(t, state2, hitHostMenuCopyInfo)
	state2.Click(hitCopyCredentialConfirmOK)
	clip2.setExternal("unrelated user text")
	state2.Close()
	if clip2.text != "unrelated user text" || state2.secretClipboard.active || !timer2.stopped {
		t.Fatalf("after Close with modified clipboard: clipboard=%q active=%v stopped=%v", clip2.text, state2.secretClipboard.active, timer2.stopped)
	}

	// 3. Closing a window with no pending secret never touches the clipboard.
	clip3 := &fakeClipboard{}
	options3 := testOptions(t)
	clip3.bind(&options3)
	state3 := newTestState(t, options3)
	state3.Close()
	if clip3.plainCalls != 0 || clip3.sensitiveCalls != 0 || clip3.clearCalls != 0 {
		t.Fatalf("Close without pending secret made calls: plain=%d sensitive=%d clear=%d",
			clip3.plainCalls, clip3.sensitiveCalls, clip3.clearCalls)
	}
}

func TestCopyConnectionInfoResolvesSharedCredentialAndReportsMissingPassword(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)

	cred := credential{ID: "cred_shared_ops", Name: "Shared Ops", User: "ops-shared"}
	state.credentials = append(state.credentials, cred)
	if err := state.secrets.vault.Set(credentialSecretName(cred.ID), "shared-secret-pw"); err != nil {
		t.Fatal(err)
	}

	// Host using a shared credential with empty host.User inherits both user and password.
	sharedHost := state.hosts[1]
	sharedHost.User = ""
	sharedHost.Credential = cred.ID
	state.hosts[1] = sharedHost

	rightClickHost(state, sharedHost.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if !strings.Contains(clip.text, "User: ops-shared") || !strings.Contains(clip.text, "Password: shared-secret-pw") {
		t.Fatalf("shared credential copy = %q, want inherited user and shared password", clip.text)
	}

	// Password-auth host with no saved password: menu availability follows host
	// configuration without probing vault; confirming reports CopyCredentialMissing.
	clip.text = ""
	plainHost := state.hosts[0]
	rightClickHost(state, plainHost.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if clip.text != "" || state.status != state.messages.CopyCredentialMissing {
		t.Fatalf("missing password after confirm: copied=%q status=%q, want empty clipboard and missing notice", clip.text, state.status)
	}
}

func TestCopyConnectionInfoMenuVisibilityByHostConfiguration(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)

	// VNC password-only host: shows Copy Connection Info (with Password) and
	// does not fabricate an OS user.
	vnc := Host{ID: 901, CatalogID: "cat-vnc", Label: "Lab VNC", Protocol: protocolVNC, Address: "10.0.0.8", Port: 5900}
	state.hosts = append(state.hosts, vnc)
	vncSecret, _ := hostPasswordSecretName(vnc)
	if err := state.secrets.vault.Set(vncSecret, "vnc-pass"); err != nil {
		t.Fatal(err)
	}
	rightClickHost(state, vnc.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if strings.Contains(clip.text, "User:") || !strings.Contains(clip.text, "Protocol: VNC") || !strings.Contains(clip.text, "Password: vnc-pass") {
		t.Fatalf("VNC copy with password = %q", clip.text)
	}

	// Non-password hosts (SSH private key, agent, Kerberos, Telnet, Serial, WSL)
	// must omit the menu item completely.
	omittedHosts := []Host{
		{ID: 902, CatalogID: "cat-key", Label: "Prod Key", Protocol: protocolSSH, Address: "10.0.0.9", Port: 22, User: "deploy", Auth: authPrivateKey, Identity: "SHA256:prodkey"},
		{ID: 903, CatalogID: "cat-agent", Label: "Agent Host", Protocol: protocolSSH, Address: "10.0.0.10", Port: 22, User: "deploy", Auth: authAgent},
		{ID: 904, CatalogID: "cat-krb", Label: "Krb Host", Protocol: protocolSSH, Address: "10.0.0.11", Port: 22, User: "deploy", Auth: authKerberos},
		{ID: 905, CatalogID: "cat-telnet", Label: "Switch", Protocol: protocolTelnet, Address: "10.0.0.12", Port: 23},
		{ID: 906, CatalogID: "cat-serial", Label: "Console", Protocol: protocolSerial, Address: "/dev/ttyUSB0"},
		{ID: 907, CatalogID: "cat-wsl", Label: "Ubuntu Dev", Protocol: protocolWSL, Address: "Ubuntu", User: "dev"},
	}
	state.hosts = append(state.hosts, omittedHosts...)
	for _, host := range omittedHosts {
		rightClickHost(state, host.ID)
		canvas, _ := paintedTexts(state)
		if _, ok := hitByID(canvas, hitHostMenuCopyInfo); ok {
			t.Errorf("host %q (protocol=%v auth=%v) unexpectedly showed Copy Connection Info (with Password)", host.Label, host.Protocol, host.Auth)
		}
		state.hostMenu.open = false
	}

	// WSL host preserves upstream connectionHostAddress and connectionAddressAndPort.
	wslHost := omittedHosts[len(omittedHosts)-1]
	if got := connectionHostAddress(wslHost); got != "Ubuntu" {
		t.Fatalf("WSL connectionHostAddress = %q, want %q", got, "Ubuntu")
	}
	if got := connectionAddressAndPort(wslHost); got != "" {
		t.Fatalf("WSL connectionAddressAndPort = %q, want empty", got)
	}

	// Local terminal tab omits Copy Connection Info (with Password) while
	// keeping top-level Copy Connection Name enabled.
	state.openLocalTerminal()
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitTabMenuCopyName); !ok || hit.Disabled {
		t.Fatalf("local tab top-level CopyConnectionName: found=%v disabled=%v, want enabled", ok, hit.Disabled)
	}
	if _, ok := hitByID(canvas, hitTabMenuCopyInfo); ok {
		t.Fatal("local tab unexpectedly showed Copy Connection Info (with Password)")
	}
}

func TestCopyConnectionInfoUnlocksLegacyVaultAfterConfirmation(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "vault-secret-123"); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.LegacyForTests("master-pass"); err != nil {
		t.Fatal(err)
	}

	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	if state.modal != modalCopyCredentialConfirm || clip.text != "" {
		t.Fatalf("before confirm: modal=%v copied=%q, want confirmation dialog first", state.modal, clip.text)
	}
	state.Click(hitCopyCredentialConfirmOK)
	if state.modal != modalVaultUnlock || clip.text != "" {
		t.Fatalf("locked legacy vault: modal=%v copied=%q, want unlock prompt before copy", state.modal, clip.text)
	}
	state.secrets.unlock.Insert("master-pass")
	state.submitVaultUnlock()
	if state.modal != modalNone || !strings.Contains(clip.text, "Password: vault-secret-123") {
		t.Fatalf("after vault unlock: modal=%v copied=%q, want copied password info", state.modal, clip.text)
	}
}

type countingDeniedKeystore struct {
	loads int
	mem   *memKeys
	deny  bool
}

func (k *countingDeniedKeystore) Load(service, account string) ([]byte, error) {
	k.loads++
	if k.deny {
		return nil, vault.ErrKeystoreDenied
	}
	return k.mem.Load(service, account)
}

func (k *countingDeniedKeystore) Store(service, account string, secret []byte) error {
	return k.mem.Store(service, account, secret)
}

func (k *countingDeniedKeystore) Delete(service, account string) error {
	return k.mem.Delete(service, account)
}

// Opening and repainting the context menu must never touch the OS keystore;
// the vault is read only after the user clicks and confirms.
func TestCopyConnectionInfoDoesNotProbeKeystoreUntilConfirmedClick(t *testing.T) {
	ks := &countingDeniedKeystore{mem: &memKeys{}}
	clip := &fakeClipboard{}
	options := testOptions(t)
	options.Keystore = ks
	clip.bind(&options)
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "s3cret"); err != nil {
		t.Fatal(err)
	}
	state.secrets.vault.DropKeyForTests()
	ks.loads = 0
	ks.deny = true

	rightClickHost(state, target.ID)
	for range 5 {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	}
	if ks.loads != 0 {
		t.Fatalf("keystore Load calls while host menu open = %d, want 0", ks.loads)
	}

	// Clicking Copy Connection Info (with Password) opens confirmation without touching the keystore yet.
	chooseMenu(t, state, hitHostMenuCopyInfo)
	if state.modal != modalCopyCredentialConfirm || ks.loads != 0 {
		t.Fatalf("after clicking Copy Connection Info: modal=%v loads=%d, want confirm modal and 0 keystore loads", state.modal, ks.loads)
	}

	// Canceling still never touches the keystore.
	state.Click(hitCopyCredentialConfirmCancel)
	if ks.loads != 0 {
		t.Fatalf("keystore Load calls after cancel = %d, want 0", ks.loads)
	}

	// Only confirming actually reads the vault/keystore.
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if ks.loads != 1 {
		t.Fatalf("keystore Load calls after confirm = %d, want 1", ks.loads)
	}
}

// A platform whose clipboard cannot keep a secret out of history and sync
// (SetSensitiveClipboardText would only fail) never offers to copy a password:
// neither copy row appears in the host menu or the session tab menu, while the
// plain copy rows stay.
func TestCopyConnectionInfoIsOmittedWithoutASensitiveClipboard(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	options.SensitiveClipboard = func() bool { return false }
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "unsupported-secret"); err != nil {
		t.Fatal(err)
	}

	rightClickHost(state, target.ID)
	canvas, _ := paintedTexts(state)
	for _, id := range []gfx.ID{hitHostMenuCopyInfo, hitHostMenuCopyPassword} {
		if _, ok := hitByID(canvas, id); ok {
			t.Fatalf("host menu row %v offered to copy a password without a sensitive clipboard", tree.Text(id))
		}
	}
	if _, ok := hitByID(canvas, hitHostMenuName); !ok {
		t.Fatal("host menu lost its plain copy row")
	}
	state.hostMenu.open = false

	state.newHostSession(target)
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))
	canvas, _ = paintedTexts(state)
	for _, id := range []gfx.ID{hitTabMenuCopyInfo, hitTabMenuCopyPassword} {
		if _, ok := hitByID(canvas, id); ok {
			t.Fatalf("tab menu row %v offered to copy a password without a sensitive clipboard", tree.Text(id))
		}
	}
	if clip.sensitiveCalls != 0 {
		t.Fatalf("sensitive clipboard written %d times", clip.sensitiveCalls)
	}
}

// A clear that fails (another program holds the clipboard open) must not strand
// the password: the handle is kept and tried again until it clears, and the
// retries stop once it has.
func TestCopiedCredentialClearRetriesAfterAFailure(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	failures := 2
	options.SetSensitiveClipboardText = func(value string) (func() (bool, error), error) {
		clear, err := clip.setSensitive(value)
		if err != nil {
			return nil, err
		}
		return func() (bool, error) {
			if failures > 0 {
				failures--
				return false, fmt.Errorf("clipboard busy")
			}
			return clear()
		}, nil
	}
	var timers []*scheduledTimer
	options.PostAfter = func(delay time.Duration, fn func()) func() {
		entry := &scheduledTimer{delay: delay, fire: fn}
		timers = append(timers, entry)
		return func() { entry.stopped = true }
	}
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "busy-secret"); err != nil {
		t.Fatal(err)
	}

	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	if len(timers) != 1 || !strings.Contains(clip.text, "busy-secret") {
		t.Fatalf("after copy: timers=%d clipboard=%q", len(timers), clip.text)
	}
	for fired := 0; fired < len(timers); fired++ {
		if fired > 10 {
			t.Fatal("clear retried without bound")
		}
		timers[fired].fire()
	}
	if len(timers) != 3 {
		t.Fatalf("timers = %d, want the expiry and one retry per failure", len(timers))
	}
	if clip.text != "" || state.status != state.messages.CopyCredentialCleared {
		t.Fatalf("after retries: clipboard=%q status=%q, want the secret cleared", clip.text, state.status)
	}
}

// When the window closes while a failed clear is waiting for its retry, the
// kept handle gets one more try instead of leaving the password behind.
func TestClosingRetriesAFailedCredentialClear(t *testing.T) {
	clip := &fakeClipboard{}
	options := testOptions(t)
	clip.bind(&options)
	failures := 1
	options.SetSensitiveClipboardText = func(value string) (func() (bool, error), error) {
		clear, err := clip.setSensitive(value)
		if err != nil {
			return nil, err
		}
		return func() (bool, error) {
			if failures > 0 {
				failures--
				return false, fmt.Errorf("clipboard busy")
			}
			return clear()
		}, nil
	}
	var timers []*scheduledTimer
	options.PostAfter = func(delay time.Duration, fn func()) func() {
		entry := &scheduledTimer{delay: delay, fire: fn}
		timers = append(timers, entry)
		return func() { entry.stopped = true }
	}
	state := newTestState(t, options)
	target := state.hosts[1]
	secretName, _ := hostPasswordSecretName(target)
	if err := state.secrets.vault.Set(secretName, "close-secret"); err != nil {
		t.Fatal(err)
	}
	rightClickHost(state, target.ID)
	chooseMenu(t, state, hitHostMenuCopyInfo)
	state.Click(hitCopyCredentialConfirmOK)
	timers[0].fire()
	if !strings.Contains(clip.text, "close-secret") {
		t.Fatalf("failed clear changed the clipboard: %q", clip.text)
	}
	state.clearSecretClipboardNow()
	if clip.text != "" {
		t.Fatalf("closing left the secret on the clipboard: %q", clip.text)
	}
	if len(timers) < 2 || !timers[len(timers)-1].stopped {
		t.Fatal("closing left a clear retry scheduled")
	}
}
