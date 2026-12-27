package workbench

import (
	"archive/zip"
	"crypto/rc4"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
)

func encryptXshellPasswordForTest(t *testing.T, keyMaterial, plain string) string {
	t.Helper()
	key := sha256.Sum256([]byte(keyMaterial))
	cipher, err := rc4.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(plain))
	cipher.XORKeyStream(encrypted, []byte(plain))
	digest := sha256.Sum256([]byte(plain))
	return base64.StdEncoding.EncodeToString(append(encrypted, digest[:]...))
}

func reverseForTest(input string) string {
	runes := []rune(input)
	for left, right := 0, len(runes)-1; left < right; left, right = left+1, right-1 {
		runes[left], runes[right] = runes[right], runes[left]
	}
	return string(runes)
}

func stubXshellDefaultUserSID(t *testing.T, user, sid string) {
	t.Helper()
	previous := xshellDefaultUserSID
	xshellDefaultUserSID = func() (string, string) { return user, sid }
	t.Cleanup(func() { xshellDefaultUserSID = previous })
}

func TestImportingXshellWithoutPasswordDoesNotPrompt(t *testing.T) {
	stubXshellDefaultUserSID(t, "", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.xsh")
	body := "[SessionInfo]\r\nVersion=8.0\r\n[CONNECTION]\r\nHost=web.example.com\r\nPort=22\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=deploy\r\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.Click(hitImportSessions)
	state.Click(hitImportXshell)
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("modal=%v hosts=%+v, want direct import without unlock prompt", state.modal, state.hosts)
	}
}

func TestImportingXshellArchiveUnlocksWithMasterPassword(t *testing.T) {
	stubXshellDefaultUserSID(t, "", "")
	dir := t.TempDir()
	archive := filepath.Join(dir, "sessions.xts")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	sshCipher := encryptXshellPasswordForTest(t, "master-key-1", "ssh-secret")
	rdpCipher := encryptXshellPasswordForTest(t, "master-key-1", "rdp-secret")
	entries := map[string]string{
		"Prod/web.xsh": "[SessionInfo]\r\nVersion=8.0\r\n[CONNECTION]\r\nHost=web.example.com\r\nPort=2222\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=deploy\r\nPassword=" + sshCipher + "\r\n",
		"Prod/win.xsh": "[SessionInfo]\r\nVersion=8.0\r\n[CONNECTION]\r\nHost=win.example.com\r\nPort=3389\r\nProtocol=RDP\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=Administrator\r\nPassword=" + rdpCipher + "\r\n",
	}
	for name, content := range entries {
		member, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{archive}, nil }
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.Click(hitImportSessions)
	state.Click(hitImportXshell)
	if state.modal != modalForm || state.form.title != state.messages.Tools.XshellVaultTitle {
		t.Fatalf("modal=%v title=%q, want Xshell unlock form", state.modal, state.form.title)
	}

	// Empty submit asks for credentials.
	state.submitForm()
	if state.modal != modalForm || state.form.dialogError != state.messages.Tools.XshellVaultNeedCredentials {
		t.Fatalf("empty submit: modal=%v error=%q", state.modal, state.form.dialogError)
	}

	// Wrong master password reports failure and clears the secret field.
	state.form.set(0, "wrong")
	state.submitForm()
	if state.modal != modalForm || state.form.dialogError != state.messages.Tools.XshellVaultUnlockFailed {
		t.Fatalf("wrong master: modal=%v error=%q", state.modal, state.form.dialogError)
	}
	if state.form.value(0) != "" {
		t.Fatalf("master password field was not cleared after failure")
	}

	// Right master password opens the password preview with both SSH and RDP passwords.
	state.form.set(0, "master-key-1")
	state.submitForm()
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 2 {
		t.Fatalf("unlocked modal=%v eligible=%d, want preview with 2 passwords", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("after save: modal=%v hosts=%+v", state.modal, state.hosts)
	}
	byLabel := map[string]Host{}
	for _, host := range state.hosts {
		byLabel[host.Label] = host
	}
	for label, want := range map[string]string{"web": "ssh-secret", "win": "rdp-secret"} {
		host := byLabel[label]
		got, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart))
		if err != nil || !found || got != want {
			t.Fatalf("%s saved password = %q found=%v err=%v, want %q", label, got, found, err, want)
		}
	}
}

func TestImportingXshellPrefillsAndUnlocksWithWindowsUserAndSID(t *testing.T) {
	const (
		user = "alice"
		sid  = "S-1-5-21-1000-2000-3000-1001"
	)
	stubXshellDefaultUserSID(t, user, sid)

	dir := t.TempDir()
	cipher := encryptXshellPasswordForTest(t, reverseForTest(sid)+user, "sid-secret-pw")
	path := filepath.Join(dir, "box.xsession")
	body := "[SessionInfo]\r\nVersion=7.0\r\n[CONNECTION]\r\nHost=10.1.2.3\r\nPort=22\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=" + cipher + "\r\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.Click(hitImportSessions)
	state.Click(hitImportXshell)
	if state.modal != modalForm {
		t.Fatalf("modal=%v, want unlock form", state.modal)
	}
	if state.form.value(0) != "" || state.form.value(1) != user || state.form.value(2) != sid {
		t.Fatalf("prefilled fields = (%q, %q, %q), want (\"\", %q, %q)", state.form.value(0), state.form.value(1), state.form.value(2), user, sid)
	}

	// Submitting directly uses the prefilled Windows username + SID.
	state.submitForm()
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 1 {
		t.Fatalf("unlocked modal=%v eligible=%d", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts = %+v", state.hosts)
	}
	got, found, err := state.secrets.vault.Get(hostSecretName(state.hosts[0].CatalogID, hostPasswordPart))
	if err != nil || !found || got != "sid-secret-pw" {
		t.Fatalf("saved password = %q found=%v err=%v", got, found, err)
	}
}

func TestImportingXshellFolderUnlocksAndCanSkip(t *testing.T) {
	stubXshellDefaultUserSID(t, "", "")
	root := t.TempDir()
	const (
		user = "bob"
		sid  = "S-1-5-21-5555-6666-7777-1005"
	)
	cipher := encryptXshellPasswordForTest(t, reverseForTest(sid)+user, "folder-pw")
	sub := filepath.Join(root, "Ops")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "[SessionInfo]\r\nVersion=8.0\r\n[CONNECTION]\r\nHost=ops.example.com\r\nPort=22\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=ops\r\nPassword=" + cipher + "\r\n"
	if err := os.WriteFile(filepath.Join(sub, "db.xsh"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	// First test: unlock folder with manual username + SID.
	options := freshOptions(t)
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return root, nil }
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.Click(hitImportSessions)
	state.Click(hitImportXshellFolder)
	if state.modal != modalForm {
		t.Fatalf("modal=%v, want unlock form", state.modal)
	}
	state.form.set(1, user)
	state.form.set(2, sid)
	state.submitForm()
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 1 {
		t.Fatalf("modal=%v eligible=%d", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 || state.hosts[0].Group != "Ops" {
		t.Fatalf("hosts = %+v", state.hosts)
	}
	got, found, err := state.secrets.vault.Get(hostSecretName(state.hosts[0].CatalogID, hostPasswordPart))
	if err != nil || !found || got != "folder-pw" {
		t.Fatalf("saved password = %q found=%v err=%v", got, found, err)
	}

	// Second test: skipping unlock imports the host without a password.
	optionsSkip := freshOptions(t)
	optionsSkip.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return root, nil }
	stateSkip := newTestState(t, optionsSkip)
	t.Cleanup(stateSkip.Close)
	stateSkip.Click(hitImportSessions)
	stateSkip.Click(hitImportXshellFolder)
	if stateSkip.modal != modalForm {
		t.Fatalf("skip test modal=%v, want unlock form", stateSkip.modal)
	}
	stateSkip.Click(hitFormBack)
	if stateSkip.modal != modalHostImportResult || len(stateSkip.hosts) != 1 {
		t.Fatalf("after skip: modal=%v hosts=%+v", stateSkip.modal, stateSkip.hosts)
	}
	_, found, err = stateSkip.secrets.vault.Get(hostSecretName(stateSkip.hosts[0].CatalogID, hostPasswordPart))
	if err != nil || found {
		t.Fatalf("skipped unlock should not save password: found=%v err=%v", found, err)
	}
}
