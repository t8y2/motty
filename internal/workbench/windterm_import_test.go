package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
)

// Encrypted with fingerprint-1 and master " master-secret "; the plaintext is
// {"PasswordEnabled":true,"Password":" secret ","session.user":"deploy"}.
const windTermMasterLockedLogin = "xCSsthKpnyjEgvx1zOw2rU6noHJj5/EtRQj0+Z4incUd4D9Szbg+1/07c8Sf+IuiVDh7+GQ80spldkp3BHSui4RJyFZkZOaJYKg4gKwGqP0="

func writeWindTermImportFile(t *testing.T, master bool, sessions string) string {
	t.Helper()
	root := t.TempDir()
	terminal := filepath.Join(root, "terminal")
	if err := os.MkdirAll(terminal, 0o700); err != nil {
		t.Fatal(err)
	}
	if master {
		config := `{"application.fingerprint":"fingerprint-1","application.masterPassword":true}`
		if err := os.WriteFile(filepath.Join(root, "user.config"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(terminal, "user.sessions")
	if err := os.WriteFile(path, []byte(sessions), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportingWindTermAutoLoginAddsAccountAndSavesPassword(t *testing.T) {
	path := writeWindTermImportFile(t, false, `[{
		"session.label":"Web","session.protocol":"SSH","session.target":"web.example.com","session.port":2222,
		"session.autoLogin":"{\"PasswordEnabled\":true,\"Password\":\"hunter2\",\"session.user\":\"deploy\"}"
	}]`)
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 1 {
		t.Fatalf("modal=%v eligible=%d, want the password preview with one savable password", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("modal=%v hosts=%+v", state.modal, state.hosts)
	}
	host := state.hosts[0]
	if host.Label != "Web" || host.Address != "web.example.com" || host.Port != 2222 || host.User != "deploy" {
		t.Fatalf("host = %+v", host)
	}
	value, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart))
	if err != nil || !found || value != "hunter2" {
		t.Fatalf("saved password = %q found=%v err=%v, want hunter2", value, found, err)
	}
}

func TestImportedWindTermKeyKeepsDefaultIdentityFallback(t *testing.T) {
	path := writeWindTermImportFile(t, false, `[{
		"session.label":"Web","session.protocol":"SSH","session.target":"web.example.com",
		"ssh.identityFilePath.windows":"C:\\other-machine\\key"
	}]`)
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	state.Click(hitImportConnectionsOnly)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts = %v", state.hosts)
	}
	var catalog hostCatalog
	got := catalog.authenticationFor(state.hosts[0]).IdentityFiles
	want := append([]string{`C:\other-machine\key`}, sshconn.DefaultIdentityFiles()...)
	if !slices.Equal(got, want) || len(want) < 2 {
		t.Fatalf("identity order = %q, want %q", got, want)
	}
}

func TestImportingLockedWindTermSessionsAsksForMasterPassword(t *testing.T) {
	path := writeWindTermImportFile(t, true, `[{
		"session.label":"Web","session.protocol":"SSH","session.target":"fallback@example.com",
		"session.autoLogin":"`+windTermMasterLockedLogin+`"
	}]`)
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	if state.modal != modalForm || state.form.title != state.messages.Tools.WindTermVaultTitle {
		t.Fatalf("modal=%v title=%q, want the WindTerm master password form", state.modal, state.form.title)
	}
	state.form.set(0, "wrong")
	state.submitForm()
	if state.modal != modalForm || state.form.dialogError != state.messages.Tools.WindTermVaultUnlockFailed {
		t.Fatalf("wrong master: modal=%v error=%q", state.modal, state.form.dialogError)
	}
	state.form.set(0, " master-secret ")
	state.submitForm()
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 1 {
		t.Fatalf("unlocked modal=%v eligible=%d", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts = %+v", state.hosts)
	}
	host := state.hosts[0]
	if host.User != "deploy" || host.Address != "example.com" {
		t.Fatalf("host = %+v", host)
	}
	value, found, err := state.secrets.vault.Get(hostSecretName(host.CatalogID, hostPasswordPart))
	if err != nil || !found || value != " secret " {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
}

func TestImportingLockedWindTermSessionsCanSkipUnlock(t *testing.T) {
	path := writeWindTermImportFile(t, true, `[{
		"session.label":"Web","session.protocol":"SSH","session.target":"fallback@example.com",
		"session.autoLogin":"`+windTermMasterLockedLogin+`"
	}]`)
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	if state.modal != modalForm {
		t.Fatalf("modal=%v, want the master password form", state.modal)
	}
	state.Click(hitFormBack)
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("after skip: modal=%v hosts=%+v", state.modal, state.hosts)
	}
	host := state.hosts[0]
	if host.Label != "Web" || host.Address != "example.com" || host.User != "fallback" {
		t.Fatalf("host = %+v", host)
	}
}
