package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/ui"
	"golang.org/x/text/encoding/simplifiedchinese"
	_ "modernc.org/sqlite"
)

func TestImportTabbyThroughChooserPreservesAuthentication(t *testing.T) {
	key := writeWorkbenchIdentity(t, "test key", "")
	file := filepath.Join(t.TempDir(), "config.yaml")
	content := `profiles:
  - type: ssh
    name: Key host
    options:
      host: key.example.test
      auth: publicKey
      privateKeys: ['file://` + key + `']
  - type: ssh
    name: Password host
    options:
      host: password.example.test
      auth: password
      password: fixture-password
`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	options.OpenFiles = func(request app.OpenFileOptions) ([]string, error) {
		if !strings.Contains(request.Title, "Tabby") {
			t.Fatalf("wrong picker title: %q", request.Title)
		}
		return []string{file}, nil
	}
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	if _, texts := paintedTexts(state); !contains(texts, "Tabby") {
		t.Fatal("Tabby is missing from the chooser")
	}
	state.Click(hitImportTabby)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 0 {
		t.Fatal("the import should wait for password confirmation")
	}
	state.Click(hitImportConnectionsOnly)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatal("the import did not save both connections")
	}
	name, _ := hostPasswordSecretName(state.hosts[1])
	if _, found, err := state.secrets.vault.Get(name); err != nil || found {
		t.Fatal("connections-only import should leave the password absent")
	}
	state.Click(hitHostImportDone)
	state.Click(hitImportSessions)
	state.Click(hitImportTabby)
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 1 {
		t.Fatal("reimport should offer to fill one missing password")
	}
	state.Click(hitImportSavePasswords)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatal("reimport should fill the password without duplicating hosts")
	}
	if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "fixture-password" {
		t.Fatal("confirmed password was not stored in the vault")
	}
	restarted := newTestState(t, options)
	if len(restarted.hosts) != 2 {
		t.Fatal("imported hosts were not restored")
	}
	keyHost, passwordHost := restarted.hosts[0], restarted.hosts[1]
	catalog := hostCatalog{}
	auth := catalog.authenticationFor(keyHost)
	if len(restarted.identities) != 1 || !restarted.identities[0].Stored {
		t.Fatal("the imported private key was not restored from the vault")
	}
	if keyHost.User != "root" || !auth.RequirePublicKey || !slices.Equal(auth.IdentityFiles, []string{restarted.identities[0].Path}) ||
		passwordHost.Auth != authPassword {
		t.Fatal("imported authentication settings were not restored")
	}
	if value, found := vaultValue(t, restarted, name); !found || value != "fixture-password" {
		t.Fatal("the vault did not retain the imported password")
	}
}

func TestImportingMobaXtermSessionsAddsGroupedHostsOnceAndSaysWhatItLeftOut(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sessions.mxtsessions")
	content := "[Bookmarks]\nSubRep=Clients\\Acme\nImgNum=42\n" +
		"Web=#109#0%web.acme.test%2222%root%\n" +
		"Production=#109#0%prod.example.com%22%deploy%\n" +
		"Desktop=#91#4%10.1.1.1%3389%Administrator%\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	options.Keystore = &memKeys{}
	// A host already saved, which the second session repeats.
	if err := saveState(options.StatePath, savedState{Hosts: sampleHosts}); err != nil {
		t.Fatal(err)
	}
	var request app.OpenFileOptions
	options.OpenFiles = func(asked app.OpenFileOptions) ([]string, error) {
		request = asked
		return []string{file}, nil
	}
	state := newTestState(t, options)

	state.Click(hitImportMenu)
	clickPageMenuRow(t, state, state.messages.Tools.ImportSessions)
	if state.modal != modalImportSessions {
		t.Fatalf("modal = %d", state.modal)
	}
	state.Click(hitImportMobaXterm)
	if !request.AllowMultiple || !strings.Contains(request.Title, "MobaXterm") {
		t.Fatalf("OpenFiles request = %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != len(sampleHosts)+1 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	host := state.hosts[len(state.hosts)-1]
	if host.Label != "Web" || host.Group != "Clients/Acme" || host.Address != "web.acme.test" || host.User != "root" || host.Port != 2222 {
		t.Fatalf("host = %+v", host)
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "MobaXterm") || !strings.Contains(result.summary, "1 already saved") {
		t.Fatalf("summary = %q", result.summary)
	}
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "not imported") || !strings.Contains(warnings, "No readable login passwords") {
		t.Fatalf("warnings = %q", warnings)
	}
	if !strings.Contains(warnings, "Production (prod.example.com) was not imported") {
		t.Fatalf("the skipped session is not named: %q", warnings)
	}

	// It is kept.
	if restarted := newTestState(t, options); len(restarted.hosts) != len(sampleHosts)+1 {
		t.Fatalf("restored %d hosts", len(restarted.hosts))
	}
}

func TestImportingAmbiguousMobaXtermChineseWithExplicitEncoding(t *testing.T) {
	text := "[Bookmarks]\nSubRep=Production\n隆=#109#0%host.example.test%22%root%\n"
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "legacy.mxtsessions")
	if err := os.WriteFile(file, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if state.modal != modalMobaEncoding || len(state.hosts) != 0 {
		t.Fatal("ambiguous default import persisted a garbled host")
	}
	_, texts := paintedTexts(state)
	if !contains(texts, "UTF-8: Production / ¡ · root@host.example.test") || !contains(texts, "GB18030: Production / 隆 · root@host.example.test") {
		t.Fatalf("encoding choices do not show distinguishable names: %v", texts)
	}
	state.Click(hitMobaChooseGB18030)
	if len(state.hosts) != 1 || state.hosts[0].Label != "隆" || state.hosts[0].Group != "Production" {
		t.Fatalf("explicit encoding did not preserve labels/groups: %+v", state.hosts)
	}
}

func TestAmbiguousMobaXtermBytesOutsideSessionsDoNotAsk(t *testing.T) {
	// The comment's bytes read as both encodings, but no imported session does:
	// there is nothing to choose between.
	text := "[Bookmarks]\n; 客户\nWeb=#109#0%host.example.test%22%root%\n"
	file := filepath.Join(t.TempDir(), "utf8.mxtsessions")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if state.modal == modalMobaEncoding {
		t.Fatal("bytes that do not change a session asked which encoding to use")
	}
	if len(state.hosts) != 1 || state.hosts[0].Label != "Web" {
		t.Fatalf("import = %+v", state.hosts)
	}
}

func TestAmbiguousMobaXtermFilesMustBeImportedSeparately(t *testing.T) {
	dir := t.TempDir()
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("[Bookmarks]\n隆=#109#0%gb.example.test%22%root%\n"))
	if err != nil {
		t.Fatal(err)
	}
	gbPath := filepath.Join(dir, "legacy.mxtsessions")
	utf8Path := filepath.Join(dir, "utf8.mxtsessions")
	if err := os.WriteFile(gbPath, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(utf8Path, []byte("[Bookmarks]\n中文=#109#0%utf8.example.test%22%root%\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{gbPath, utf8Path}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if len(state.hosts) != 0 || state.modal == modalMobaEncoding || !strings.Contains(state.status, "one file") {
		t.Fatalf("mixed encodings were not rejected before import: hosts=%d modal=%d status=%q", len(state.hosts), state.modal, state.status)
	}
}

func TestMobaEncodingPreviewShowsUsernameDifferences(t *testing.T) {
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("[Bookmarks]\nWeb=#109#0%web.example.test%22%隆%\n"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "user.mxtsessions")
	if err := os.WriteFile(file, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if state.modal != modalMobaEncoding || !strings.Contains(state.mobaEncoding.gb, "隆") || !strings.Contains(state.mobaEncoding.utf8, "¡") {
		t.Fatalf("username difference not shown: %+v", state.mobaEncoding)
	}
}

func TestImportWithoutPasswordsDoesNotClaimSuccessWhenHostSaveIsBlocked(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sessions.mxtsessions")
	if err := os.WriteFile(file, []byte("[Bookmarks]\nWeb=#109#0%web.example.test%22%root%\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.saveBlocked = true
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if state.modal == modalHostImportResult || len(state.hosts) != 0 {
		t.Fatalf("blocked config reported successful import: modal=%d hosts=%d", state.modal, len(state.hosts))
	}
}

func TestImportingSessionsToleratesCancelAndBadFiles(t *testing.T) {
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	var answer error
	var paths []string
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return paths, answer }
	state := newTestState(t, options)

	answer = app.ErrCanceled
	state.Click(hitImportSessions)
	state.Click(hitImportXshell)
	if state.modal != modalNone || state.status != state.messages.Tools.ImportCanceled {
		t.Fatalf("modal %d status %q", state.modal, state.status)
	}

	answer = errors.New("no picker")
	state.Click(hitImportSessions)
	state.Click(hitImportPuTTY)
	if state.status != state.messages.ActionFeedback.FilePickerFailed {
		t.Fatalf("status = %q", state.status)
	}

	answer = nil
	paths = []string{filepath.Join(t.TempDir(), "nothing.xsh")}
	state.Click(hitImportSessions)
	state.Click(hitImportXshell)
	if want := fmt.Sprintf(state.messages.ActionFeedback.ImportSessionsFailedFmt, "Xshell"); state.modal != modalNone || len(state.hosts) != 0 || state.status != want {
		t.Fatalf("modal %d, hosts %d, status %q", state.modal, len(state.hosts), state.status)
	}

	state.Click(hitImportSessions)
	state.Click(hitImportSessionsCancel)
	if state.modal != modalNone {
		t.Fatalf("modal = %d", state.modal)
	}
}

func TestImportingElectermBookmarksAddsHostsWithTheirNestedGroups(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bookmarks-2026-10-26.json")
	content := `{"bookmarkGroups": [
		{"id": "lab", "title": "Lab", "bookmarkIds": [], "bookmarkGroupIds": ["prod"]},
		{"id": "prod", "title": "Prod", "bookmarkIds": ["pi"], "bookmarkGroupIds": []}
	], "bookmarks": [
		{"id": "pi", "title": "Pi", "host": "pi.local", "port": 22, "username": "me", "type": "ssh", "authType": "password", "password": "secret"}
	]}`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportElecterm)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 0 {
		t.Fatalf("import applied before password consent: modal=%d hosts=%d", state.modal, len(state.hosts))
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts %+v", state.hosts)
	}
	if host := state.hosts[0]; host.Label != "Pi" || host.Group != "Lab/Prod" || host.Address != "pi.local" || host.User != "me" {
		t.Fatalf("host = %+v", host)
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "Electerm") {
		t.Fatalf("summary = %q", result.summary)
	}
	// Electerm writes passwords into the export in the clear, which is a thing to
	// be told about rather than the usual "each program encrypts them".
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "readable passwords") || strings.Contains(warnings, "each program encrypts") {
		t.Fatalf("warnings = %q", warnings)
	}
	if value, found := vaultValue(t, state, hostSecretName(state.hosts[0].CatalogID, hostPasswordPart)); !found || value != "secret" {
		t.Fatal("Electerm password was not saved in the host vault")
	}
	state.Click(hitHostImportDone)
	state.openEditHostID(state.hosts[0].ID)
	if state.editor.password.String() != "secret" {
		t.Fatal("imported password was not available when editing its host")
	}
}

func TestImportGuideLinkOpensTheDocsAndKeepsTheChooserOpen(t *testing.T) {
	var opened []string
	options := freshOptions(t)
	options.OpenURL = func(url string) error { opened = append(opened, url); return nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportGuide)
	if len(opened) != 1 || !strings.HasPrefix(opened[0], "https://motty.page/") {
		t.Fatalf("opened %q", opened)
	}
	if state.modal != modalImportSessions {
		t.Fatalf("modal = %d, want the chooser to stay open", state.modal)
	}
}

func TestImportingNetcattyHostsAddsHostsWithTheirGroups(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts_export_2026-10-31.csv")
	content := "Groups,Label,Tags,Notes,Hostname/IP,Protocol,Port,Username,Password,KeyPath,Passphrase\r\n" +
		"Lab/Pi,Pi,,,pi.local,ssh,22,me,secret,,\r\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 0 {
		t.Fatalf("import applied before password consent: modal=%d hosts=%d", state.modal, len(state.hosts))
	}
	state.Click(hitImportConnectionsOnly)
	if len(state.hosts) != 1 {
		t.Fatalf("hosts %+v", state.hosts)
	}
	if host := state.hosts[0]; host.Label != "Pi" || host.Group != "Lab/Pi" || host.Address != "pi.local" || host.User != "me" {
		t.Fatalf("host = %+v", host)
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "Netcatty") {
		t.Fatalf("summary = %q", result.summary)
	}
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "readable passwords") {
		t.Fatalf("warnings = %q", warnings)
	}
	if _, found := vaultValue(t, state, hostSecretName(state.hosts[0].CatalogID, hostPasswordPart)); found {
		t.Fatal("connection-only import saved a password")
	}
}

func TestImportPasswordsKeepSameAddressSessionsApartByName(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.csv")
	content := "Label,Hostname/IP,Protocol,Port,Username,Password\n" +
		"jump-a,jump.example.com,ssh,22222,ops,secret-a\n" +
		"jump-b,jump.example.com,ssh,22222,ops,secret-b\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	if state.modal != modalSessionImportPreview || state.sessionImport.eligible != 2 {
		t.Fatalf("preview modal=%d eligible=%d", state.modal, state.sessionImport.eligible)
	}
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 2 {
		t.Fatalf("hosts %+v", state.hosts)
	}
	for index, want := range []string{"secret-a", "secret-b"} {
		value, found := vaultValue(t, state, hostSecretName(state.hosts[index].CatalogID, hostPasswordPart))
		if !found || value != want {
			t.Fatalf("host %d password %q found=%v, want %q", index, value, found, want)
		}
		if state.hosts[index].LoginCommand != "" {
			t.Fatalf("a Netcatty host took a login command: %+v", state.hosts[index])
		}
	}
}

func TestImportPasswordsOnlyFillsMissingHostsAndKeepsExistingValues(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.csv")
	content := "Label,Hostname/IP,Protocol,Port,Username,Password\n" +
		"Prod,prod.example.com,ssh,22,deploy,fill-me\n" +
		"Staging,staging.example.com,ssh,22,deploy,do-not-overwrite\n" +
		"New,new.example.com,ssh,22,root,new-secret\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.hosts = append(state.hosts, Host{ID: 1, Label: "Prod", Address: "prod.example.com", User: "deploy", Port: 22})
	state.hosts = append(state.hosts, Host{ID: 2, Label: "Staging", Address: "staging.example.com", User: "deploy", Port: 22})
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.nextHostID = 3
	if err := state.secrets.vault.Set(hostSecretName(state.hosts[1].CatalogID, hostPasswordPart), "keep-me"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	if state.modal != modalSessionImportPreview || len(state.hosts) != 2 {
		t.Fatal("expected a preview without changing hosts")
	}
	if state.sessionImport.eligible != 2 {
		t.Fatalf("eligible passwords=%d, want only missing existing and new", state.sessionImport.eligible)
	}
	canvas, texts := paintedTexts(state)
	if _, ok := hitByLabel(canvas, state.messages.Tools.ImportSavePasswords); !ok || !strings.Contains(strings.Join(texts, " "), "2 can be saved") {
		t.Fatal("preview does not show an explicit password-save choice and eligible count")
	}
	state.Click(hitImportSavePasswords)
	if state.modal != modalHostImportResult || len(state.hosts) != 3 {
		t.Fatalf("modal=%d hosts=%d error=%q", state.modal, len(state.hosts), state.dialogError)
	}
	for index, expected := range []string{"fill-me", "keep-me", "new-secret"} {
		value, found := vaultValue(t, state, hostSecretName(state.hosts[index].CatalogID, hostPasswordPart))
		if !found || value != expected {
			t.Fatalf("password for host %d not preserved/filled", index)
		}
	}
	if restarted := newTestState(t, options); len(restarted.hosts) != 3 {
		t.Fatalf("restored %d hosts", len(restarted.hosts))
	} else {
		for index, expected := range []string{"fill-me", "keep-me", "new-secret"} {
			value, found := vaultValue(t, restarted, hostSecretName(restarted.hosts[index].CatalogID, hostPasswordPart))
			if !found || value != expected {
				t.Fatalf("password for restored host %d was lost", index)
			}
		}
	}
}

func TestImportPasswordDoesNotOverwriteCredentialSavedAfterPreview(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.csv")
	if err := os.WriteFile(file, []byte("Hostname/IP,Username,Password\nnew.example.com,root,imported\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	name := hostSecretName(state.sessionImport.passwords[0].host.CatalogID, hostPasswordPart)
	if err := state.secrets.vault.Set(name, "other-window"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitImportSavePasswords)
	if value, found := vaultValue(t, state, name); !found || value != "other-window" {
		t.Fatal("import overwrote a credential saved after its preview")
	}
}

func TestImportPasswordCancelAndVaultFailureLeaveHostsUnchanged(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.csv")
	if err := os.WriteFile(file, []byte("Hostname/IP,Username,Password\nnew.example.com,root,secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	state.Click(hitImportPreviewCancel)
	if len(state.hosts) != 0 || state.modal != modalNone {
		t.Fatal("cancel imported hosts or secrets")
	}
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	state.secrets.vault = nil
	state.Click(hitImportSavePasswords)
	if len(state.hosts) != 0 || state.modal != modalSessionImportPreview || state.dialogError == "" {
		t.Fatalf("vault failure created hosts: modal=%d hosts=%d error=%q", state.modal, len(state.hosts), state.dialogError)
	}
}

func TestImportPasswordRefusesBlockedOrFailedHostPersistence(t *testing.T) {
	for _, failure := range []string{"newer config", "config write"} {
		t.Run(failure, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "hosts.csv")
			if err := os.WriteFile(file, []byte("Hostname/IP,Username,Password\nnew.example.com,root,keep-private\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			options := freshOptions(t)
			options.Keystore = &memKeys{}
			options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
			state := newTestState(t, options)
			state.Click(hitImportSessions)
			state.Click(hitImportNetcatty)
			if state.modal != modalSessionImportPreview || len(state.sessionImport.passwords) != 1 {
				t.Fatal("test did not reach a password preview")
			}
			secretName := hostSecretName(state.sessionImport.passwords[0].host.CatalogID, hostPasswordPart)
			previousLocal := append([]byte(nil), state.configBase.local...)
			if failure == "newer config" {
				state.saveBlocked = true
			} else {
				state.lastSaved, state.hasSaved = state.snapshot(), true
				state.configBase.local = []byte("{invalid local state")
				t.Cleanup(func() { state.configBase.local = previousLocal })
			}
			state.Click(hitImportSavePasswords)
			if state.modal != modalSessionImportPreview || len(state.hosts) != 0 || state.dialogError == "" {
				t.Fatalf("failed save appeared successful: modal=%d hosts=%d error=%q", state.modal, len(state.hosts), state.dialogError)
			}
			if _, found := vaultValue(t, state, secretName); found {
				t.Fatal("host persistence failed but an orphan password remains in the vault")
			}
			secrets, err := state.secrets.vault.Export()
			if err != nil || len(secrets) != 0 {
				t.Fatalf("rollback left publishable vault records: count=%d err=%v", len(secrets), err)
			}
			if failure == "config write" {
				state.configBase.local = previousLocal
				state.Click(hitImportSavePasswords)
				if state.modal != modalHostImportResult || len(state.hosts) != 1 {
					t.Fatal("retry after restoring config did not import the host")
				}
				if value, found := vaultValue(t, state, secretName); !found || value != "keep-private" {
					t.Fatal("retry did not save the password")
				}
			}
		})
	}
}

func TestImportPasswordConflictsAndKeyHostsAreSkipped(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.csv")
	content := "Hostname/IP,Protocol,Port,Username,Password\n" +
		"same.example.com,ssh,22,root,s3cr3t-first-471\n" +
		"same.example.com,ssh,22,root,s3cr3t-second-471\n" +
		"key.example.com,ssh,22,deploy,s3cr3t-for-key-471\n" +
		"fresh.example.com,ssh,22,root,s3cr3t-allowed-471\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	keyHost := Host{ID: 1, Label: "key.example.com", Address: "key.example.com", Port: 22, User: "deploy", Auth: authPrivateKey}
	keyHost.finish()
	state.hosts = append(state.hosts, keyHost)
	state.nextHostID = 2
	state.Click(hitImportSessions)
	state.Click(hitImportNetcatty)
	if state.modal != modalSessionImportPreview || len(state.sessionImport.passwords) != 1 || state.sessionImport.conflicts != 1 {
		t.Fatalf("preview has %d candidates, %d conflicts", len(state.sessionImport.passwords), state.sessionImport.conflicts)
	}
	state.Click(hitImportSavePasswords)
	if state.modal != modalHostImportResult || len(state.hosts) != 3 {
		t.Fatalf("modal=%d hosts=%d", state.modal, len(state.hosts))
	}
	for _, host := range state.hosts {
		value, found := vaultValue(t, state, hostSecretName(host.CatalogID, hostPasswordPart))
		if host.Address == "fresh.example.com" && (!found || value != "s3cr3t-allowed-471") {
			t.Fatal("fresh host lost its password")
		}
		if host.Address != "fresh.example.com" && found {
			t.Fatal("conflicting or key host got an imported password")
		}
	}
	serialized, err := json.Marshal(state.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"s3cr3t-first-471", "s3cr3t-second-471", "s3cr3t-for-key-471", "s3cr3t-allowed-471"} {
		if strings.Contains(string(serialized), secret) || strings.Contains(state.status, secret) || strings.Contains(strings.Join(state.hostImportResult.warnings[:state.hostImportResult.visible], "\n"), secret) {
			t.Fatal("an imported secret appeared in host metadata or result text")
		}
	}
}

func TestImportingWindTermSessionsAddsHostsWithTheirGroups(t *testing.T) {
	file := filepath.Join(t.TempDir(), "user.sessions")
	content := `[{"session.group":"Lab","session.label":"Pi","session.port":22,"session.protocol":"SSH","session.target":"pi.local"}]`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	if len(state.hosts) != 1 || state.hosts[0].Label != "Pi" || state.hosts[0].Group != "Lab" || !strings.Contains(state.hostImportResult.summary, "WindTerm") {
		t.Fatalf("hosts %+v, summary %q", state.hosts, state.hostImportResult.summary)
	}
}

// WindTerm lets a bastion host carry several targets reached by the command
// typed after authentication; those sessions share one address and are told
// apart by name. Its ">" group separator becomes the "/" path Motty keeps.
func TestImportingWindTermSessionsKeepsSameAddressSessionsAndTheirLoginCommands(t *testing.T) {
	file := filepath.Join(t.TempDir(), "user.sessions")
	content := `[
	{"session.group":"00-admin>01-infini","session.label":"jump-a","session.port":22222,"session.protocol":"SSH","session.target":"jump.example.com","session.user":"ops","session.autoExecution":"10.0.0.1"},
	{"session.group":"00-admin>01-infini","session.label":"jump-b","session.port":22222,"session.protocol":"SSH","session.target":"jump.example.com","session.user":"ops","session.autoExecution":"10.0.0.2"},
	{"session.group":"ica>00-ob","session.label":"jump-a","session.port":22222,"session.protocol":"SSH","session.target":"jump.example.com","session.user":"ops","session.autoExecution":"10.0.0.3"}
	]`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportWindTerm)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("modal %d, hosts %+v", state.modal, state.hosts)
	}
	for index, want := range []struct{ label, command string }{
		{"jump-a", "10.0.0.1"},
		{"jump-b", "10.0.0.2"},
	} {
		host := state.hosts[index]
		if host.Label != want.label || host.Address != "jump.example.com" || host.Port != 22222 || host.User != "ops" {
			t.Fatalf("host %d = %+v", index, host)
		}
		if host.Group != "00-admin/01-infini" || host.LoginCommand != want.command {
			t.Fatalf("host %d group %q command %q", index, host.Group, host.LoginCommand)
		}
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "2 hosts from WindTerm") || !strings.Contains(result.summary, "1 already saved") {
		t.Fatalf("summary = %q", result.summary)
	}
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "jump-a (jump.example.com:22222) was not imported") {
		t.Fatalf("the skipped session is not named: %q", warnings)
	}
}

// A MobaXterm folder that holds both sessions and subfolders must arrive as one
// group: the folder's own sessions and its children share that folder's path.
func TestImportingMobaXtermFolderWithSessionsAndSubfoldersKeepsOneGroup(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sessions.mxtsessions")
	content := "[Bookmarks]\nSubRep=65-Uyghur\\Kashgar\n" +
		"Report=#109#0%report.kashgar.test%22%root%\n" +
		"[Bookmarks_1]\nSubRep=65-Uyghur\\Kashgar\\3.0\n" +
		"Oracle=#109#0%oracle.kashgar.test%22%root%\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{file}, nil }
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	state.Click(hitImportMobaXterm)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("modal %d hosts %d", state.modal, len(state.hosts))
	}
	groups := map[string]string{}
	for _, host := range state.hosts {
		groups[host.Label] = host.Group
	}
	if got := groups["Report"]; got != "65-Uyghur/Kashgar" {
		t.Fatalf("folder's own session is in %q, want the folder's path", got)
	}
	if got := groups["Oracle"]; got != "65-Uyghur/Kashgar/3.0" {
		t.Fatalf("subfolder's session is in %q", got)
	}
	// The folder is one group, and the only one an empty-named parent leads to.
	var kashgar []string
	for _, group := range state.hostGroups {
		if hostGroupLeaf(group.Name) == "Kashgar" {
			kashgar = append(kashgar, group.Name)
		}
	}
	if len(kashgar) != 1 || kashgar[0] != "65-Uyghur/Kashgar" {
		t.Fatalf("Kashgar appears as %q, want one group", kashgar)
	}
}

// A catalog an earlier version imported with " / " between folder names reads
// back as one group per folder, not as a second group beside the folder.
func TestSavedSpacedGroupPathReadsBackAsOneGroup(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	saved := savedState{
		Hosts: []savedHost{
			{ID: "host_report", Label: "Report", Group: "65-Uyghur / Kashgar", Address: "report.kashgar.test", User: "root", Port: 22},
			{ID: "host_oracle", Label: "Oracle", Group: "65-Uyghur / Kashgar / 3.0", Address: "oracle.kashgar.test", User: "root", Port: 22},
		},
		HostGroups: []savedHostGroup{{Name: "65-Uyghur / Kashgar", Explicit: true}},
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	groups := map[string]string{}
	for _, host := range state.hosts {
		groups[host.Label] = host.Group
	}
	if got := groups["Report"]; got != "65-Uyghur/Kashgar" {
		t.Fatalf("the folder's own session is in %q", got)
	}
	if got := groups["Oracle"]; got != "65-Uyghur/Kashgar/3.0" {
		t.Fatalf("the subfolder's session is in %q", got)
	}
	var kashgar []string
	for _, group := range state.hostGroups {
		if hostGroupLeaf(group.Name) == "Kashgar" {
			kashgar = append(kashgar, group.Name)
		}
	}
	if len(kashgar) != 1 {
		t.Fatalf("Kashgar is listed as %q, want one group", kashgar)
	}
	if index := state.hostGroupIndex("65-Uyghur/Kashgar"); index < 0 || !state.hostGroups[index].Explicit {
		t.Fatalf("the folder lost its explicit group: %+v", state.hostGroups[index])
	}
}

// TestSessionImportDialogsReadTheirButtonsInThePage draws the chooser and the
// password preview as the window page declares them and presses Cancel in the
// event pass, so the page's buttons are what closes them.
func TestSessionImportDialogsReadTheirButtonsInThePage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.modal = modalImportSessions
	view := func(c ui.C) { state.declareImportSessions(c) }
	page, canvas := drawDialogPage(t, state, view)
	cancel := pageHitByLabel(t, canvas, state.messages.Cancel)
	if cancel.ID.IsZero() {
		t.Fatal("the chooser's Cancel is not painted")
	}
	clickPageHit(t, state, page, canvas, view, cancel)
	if state.modal != modalNone {
		t.Fatalf("the chooser stayed open as modal %d", state.modal)
	}

	state.modal = modalSessionImportPreview
	state.sessionImport = sessionImportPreview{plan: hostImportPlan{}}
	view = func(c ui.C) { state.declareSessionImportPreview(c) }
	page, canvas = drawDialogPage(t, state, view)
	cancel = pageHitByLabel(t, canvas, state.messages.Cancel)
	clickPageHit(t, state, page, canvas, view, cancel)
	if state.modal != modalNone || len(state.sessionImport.passwords) != 0 {
		t.Fatalf("the preview stayed open as modal %d", state.modal)
	}
}

func TestImportingSecureCRTSessionsAsksForItsSessionsFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Sessions")
	session := filepath.Join(root, "Clients", "Acme", "prod.ini")
	if err := os.MkdirAll(filepath.Dir(session), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=prod.example.test\r\n" +
		"D:\"[SSH2] Port\"=00000898\r\nS:\"Username\"=deploy\r\n" +
		"S:\"Password V2\"=03:7f59810d05b03f8e49b96e091dad49cb\r\n"
	if err := os.WriteFile(session, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	var request app.OpenDirectoryOptions
	options.OpenDirectory = func(asked app.OpenDirectoryOptions) (string, error) {
		request = asked
		return root, nil
	}
	state := newTestState(t, options)

	state.Click(hitImportSessions)
	state.Click(hitImportSecureCRT)
	if !strings.Contains(request.Title, "SecureCRT") || !strings.Contains(request.Title, "Sessions") {
		t.Fatalf("OpenDirectory request = %+v", request)
	}
	if !request.ShowHiddenFiles {
		t.Fatalf("the sessions folder picker hides dotfolders: %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	host := state.hosts[0]
	if host.Label != "prod" || host.Group != "Clients/Acme" || host.Address != "prod.example.test" ||
		host.User != "deploy" || host.Port != 2200 {
		t.Fatalf("host = %+v", host)
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "SecureCRT") {
		t.Fatalf("summary = %q", result.summary)
	}
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "No readable login passwords") {
		t.Fatalf("warnings = %q", warnings)
	}
}

// The Xshell Sessions folder entry reads the whole tree under the chosen
// folder: each nested folder becomes a group and every .xsh becomes a host,
// while the plain Xshell entry still imports individual .xsh/.xts files.
func TestImportingXshellSessionsFolderRecursesAndKeepsGroups(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Sessions")
	for name, body := range map[string]string{
		"root.xsh":        "[CONNECTION]\r\nHost=root.example.test\r\nProtocol=SSH\r\n",
		"目录A/a.xsh":       "[CONNECTION]\r\nHost=a.example.test\r\nProtocol=SSH\r\n",
		"目录A/子目录B/b1.xsh": "[CONNECTION]\r\nHost=b1.example.test\r\nProtocol=SSH\r\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	var request app.OpenDirectoryOptions
	options.OpenDirectory = func(asked app.OpenDirectoryOptions) (string, error) {
		request = asked
		return root, nil
	}
	state := newTestState(t, options)

	state.Click(hitImportSessions)
	label := fmt.Sprintf(state.messages.Tools.ImportFolderEntryFmt, "Xshell")
	if _, texts := paintedTexts(state); !contains(texts, label) {
		t.Fatalf("the chooser has no %q entry: %q", label, texts)
	}
	state.Click(hitImportXshellFolder)
	if !strings.Contains(request.Title, "Xshell") || !strings.Contains(request.Title, "Sessions") {
		t.Fatalf("OpenDirectory request = %+v", request)
	}
	if !request.ShowHiddenFiles {
		t.Fatalf("the sessions folder picker hides dotfolders: %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != 3 {
		t.Fatalf("modal %d, hosts %d: %+v", state.modal, len(state.hosts), state.hosts)
	}
	byName := map[string]Host{}
	for _, host := range state.hosts {
		byName[host.Label] = host
	}
	if byName["root"].Group != "" || byName["a"].Group != "目录A" || byName["b1"].Group != "目录A/子目录B" {
		t.Fatalf("imported groups = %+v", byName)
	}
	if !strings.Contains(state.hostImportResult.summary, "Xshell") {
		t.Fatalf("summary = %q", state.hostImportResult.summary)
	}
}

// An Xshell Sessions folder can hold RDP sessions next to terminal ones. Those
// are hosts Motty can open, so importing the folder must create an RDP host for
// them rather than counting them as skipped; issue #2868.
func TestImportingXshellSessionsFolderIncludesRDPSessions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Sessions")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"box.xsh":  "[CONNECTION]\r\nHost=box.example.test\r\nProtocol=SSH\r\n",
		"desk.xsh": "[SessionInfo]\r\nVersion=7.1\r\n[CONNECTION]\r\nHost=win.example.test\r\nPort=53389\r\nProtocol=RDP\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=Administrator\r\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return root, nil }
	state := newTestState(t, options)

	state.Click(hitImportSessions)
	state.Click(hitImportXshellFolder)
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("modal %d, hosts %d: %+v", state.modal, len(state.hosts), state.hosts)
	}
	byName := map[string]Host{}
	for _, host := range state.hosts {
		byName[host.Label] = host
	}
	desk := byName["desk"]
	if desk.Protocol != protocolRDP || desk.Address != "win.example.test" || desk.Port != 53389 || desk.User != "Administrator" {
		t.Fatalf("RDP host = %+v", desk)
	}
	if box := byName["box"]; box.Protocol != protocolSSH {
		t.Fatalf("SSH host = %+v", box)
	}
	warnings := strings.Join(state.hostImportResult.warnings[:state.hostImportResult.visible], "\n")
	if strings.Contains(warnings, "are of a kind that is not imported") {
		t.Fatalf("RDP session was reported skipped: %q", warnings)
	}
}

// A SecureCRT session that signs in with a credential entry has no login name
// of its own in the session file; the import takes the entry's, so the host
// does not fall back to the account this computer signs in with.
func TestImportingSecureCRTSessionsTakesTheCredentialManagersLoginName(t *testing.T) {
	config := filepath.Join(t.TempDir(), "Config")
	sessions := filepath.Join(config, "Sessions")
	for _, path := range []string{sessions, filepath.Join(config, "Credentials")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	session := "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=prod.example.test\r\n" +
		"S:\"Username\"=\r\nS:\"Credential Title\"=ops\r\n"
	credential := "S:\"Username\"=deploy\r\nS:\"Password V2\"=03:7f59810d05b03f8e49b96e091dad49cb\r\n"
	if err := os.WriteFile(filepath.Join(sessions, "prod.ini"), []byte(session), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "Credentials", "ops.ini"), []byte(credential), 0o600); err != nil {
		t.Fatal(err)
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return sessions, nil }
	state := newTestState(t, options)

	state.Click(hitImportSessions)
	state.Click(hitImportSecureCRT)
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	if host := state.hosts[0]; host.Address != "prod.example.test" || host.User != "deploy" {
		t.Fatalf("host = %+v", host)
	}
}

func TestImportingFinalShellSessionsAsksForItsDataFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "FinalShell")
	files := map[string]string{
		"conn/one/folder.json": `{"id":"clients","name":"Clients","parent_id":"root"}`,
		"conn/one/prod_connect_config.json": `{"id":"h1","name":"prod","host":"prod.example.test",` +
			`"port":2222,"user_name":"deploy","password":"U2FsdGVkX1+cipher",` +
			`"authentication_type":1,"conection_type":100,"parent_id":"clients"}`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	var request app.OpenDirectoryOptions
	options.OpenDirectory = func(asked app.OpenDirectoryOptions) (string, error) {
		request = asked
		return root, nil
	}
	state := newTestState(t, options)

	state.Click(hitImportSessions)
	if _, texts := paintedTexts(state); !contains(texts, "FinalShell") {
		t.Fatal("the import chooser has no FinalShell button")
	}
	state.Click(hitImportFinalShell)
	if !strings.Contains(request.Title, "FinalShell") || !strings.Contains(request.Title, "data folder") {
		t.Fatalf("OpenDirectory request = %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != 1 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	host := state.hosts[0]
	if host.Label != "prod" || host.Group != "Clients" || host.Address != "prod.example.test" ||
		host.User != "deploy" || host.Port != 2222 {
		t.Fatalf("host = %+v", host)
	}
	result := state.hostImportResult
	if !strings.Contains(result.summary, "FinalShell") {
		t.Fatalf("summary = %q", result.summary)
	}
	warnings := strings.Join(result.warnings[:result.visible], "\n")
	if !strings.Contains(warnings, "No readable login passwords") {
		t.Fatalf("warnings = %q", warnings)
	}
}

func TestImportingXterminalConnectionsAddsTheirGroups(t *testing.T) {
	root := filepath.Join(t.TempDir(), "XTerminal")
	path := filepath.Join(root, "sqlite", "local-store.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Exec(`CREATE TABLE local_store (
		store_key TEXT NOT NULL, item_id TEXT NOT NULL, payload TEXT NOT NULL,
		updated_at INTEGER NOT NULL, created_at INTEGER NOT NULL,
		PRIMARY KEY (store_key, item_id)
	)`); err != nil {
		t.Fatal(err)
	}
	rows := []struct{ key, payload string }{
		{"u-GeneralDatabaseLocalImp-SERVER", `{"_id":"prod","type":"SERVER","name":"Production","parentId":null}`},
		{"u-GeneralDatabaseLocalImp-ServerDatabaseLocalImp", `{"_id":"h1","title":"Web","host":"web.example.test","port":2222,"username":"deploy","groupId":"prod","authType":"password","password":"secret","connectionConfig":{"init":{"bash":"cd /srv"}}}`},
		{"u-GeneralDatabaseLocalImp-ServerDatabaseLocalImp", `{"_id":"h2","title":"DB","host":"db.example.test","port":22,"username":"admin"}`},
	}
	for index, row := range rows {
		if _, err := store.Exec(
			`INSERT INTO local_store(store_key, item_id, payload, updated_at, created_at) VALUES (?, ?, ?, ?, ?)`,
			row.key, fmt.Sprintf("item-%d", index), row.payload, index, index,
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	options := freshOptions(t)
	options.Keystore = &memKeys{}
	var request app.OpenDirectoryOptions
	options.OpenDirectory = func(asked app.OpenDirectoryOptions) (string, error) {
		request = asked
		return root, nil
	}
	state := newTestState(t, options)
	state.Click(hitImportMenu)
	clickPageMenuRow(t, state, state.messages.Tools.ImportSessions)
	if _, texts := paintedTexts(state); !contains(texts, "Xterminal") {
		t.Fatal("the import chooser has no Xterminal button")
	}
	state.Click(hitImportXterminal)
	if !strings.Contains(request.Title, "Xterminal") || !strings.Contains(request.Title, "data folder") {
		t.Fatalf("OpenDirectory request = %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	web := state.hosts[0]
	if web.Label != "Web" || web.Group != "Production" || web.Address != "web.example.test" || web.User != "deploy" || web.Port != 2222 || web.LoginCommand != "cd /srv" {
		t.Fatalf("web = %+v", web)
	}
	if db := state.hosts[1]; db.Label != "DB" || db.Group != "" || db.Address != "db.example.test" {
		t.Fatalf("db = %+v", db)
	}
	result := state.hostImportResult
	if strings.Contains(strings.Join(result.warnings[:result.visible], "\n"), "secret") {
		t.Fatal("an imported password appeared in the result warnings")
	}
}

func TestImportingXPipeConnectionsAddsSSHAndRDPHosts(t *testing.T) {
	root := filepath.Join(t.TempDir(), "XPipe")
	files := map[string]string{
		"storage/categories/default/category.json": `{"uuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40","name":"Default","parentUuid":null}`,
		"storage/categories/clients/category.json": `{"uuid":"clients","name":"Clients","parentUuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40"}`,
		"storage/stores/web/entry.json":            `{"uuid":"web","name":"Web","categoryUuid":"clients"}`,
		"storage/stores/web/store.json":            `{"type":"ssh","host":"web.example.test","port":2222,"identity":{"type":"inPlace","identityStore":{"username":"deploy","sshIdentity":{"type":"none"}}}}`,
		"storage/stores/desk/entry.json":           `{"uuid":"desk","name":"Windows","categoryUuid":"clients"}`,
		"storage/stores/desk/store.json":           `{"type":"rdpSimple","host":"win.example.test","port":3389,"identity":{"type":"inPlace","identityStore":{"username":"admin"}}}`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	options := freshOptions(t)
	options.Keystore = &memKeys{}
	var request app.OpenDirectoryOptions
	options.OpenDirectory = func(asked app.OpenDirectoryOptions) (string, error) {
		request = asked
		return root, nil
	}
	state := newTestState(t, options)
	state.Click(hitImportSessions)
	if _, texts := paintedTexts(state); !contains(texts, "XPipe") {
		t.Fatal("the import chooser has no XPipe button")
	}
	state.Click(hitImportXPipe)
	if !strings.Contains(request.Title, "XPipe") || !strings.Contains(request.Title, "data folder") {
		t.Fatalf("OpenDirectory request = %+v", request)
	}
	if state.modal != modalHostImportResult || len(state.hosts) != 2 {
		t.Fatalf("modal %d, hosts %d", state.modal, len(state.hosts))
	}
	byLabel := map[string]Host{}
	for _, host := range state.hosts {
		byLabel[host.Label] = host
	}
	web := byLabel["Web"]
	if web.Protocol != protocolSSH || web.Group != "Clients" || web.Address != "web.example.test" || web.User != "deploy" || web.Port != 2222 {
		t.Fatalf("web = %+v", web)
	}
	desk := byLabel["Windows"]
	if desk.Protocol != protocolRDP || desk.Group != "Clients" || desk.Address != "win.example.test" || desk.User != "admin" || desk.Port != 3389 {
		t.Fatalf("desktop = %+v", desk)
	}
}
