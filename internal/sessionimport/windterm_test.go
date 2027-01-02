package sessionimport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Independent WindTerm ciphertext vectors, produced with Python's
// hashlib.pbkdf2_hmac('sha3_512') and AES-256-CBC/PKCS7 for fingerprint-1.
// Both decrypt to {"PasswordEnabled":true,"Password":" secret ","session.user":"deploy"}:
// one with the empty master password, one with " master-secret ".
const (
	windTermEmptyMasterLogin = "Ee0O/U90mT5Qe9H8k5AHgZsxQ64E0f2GlGxMfQKGGanWtqa5i3TMxOMs5R7Tv/hAxURUCG/Y/dPjd+HRi+/g5nJ4ZjdNEDt5u7xzsCp99LE="
	windTermWithMasterLogin  = "xCSsthKpnyjEgvx1zOw2rU6noHJj5/EtRQj0+Z4incUd4D9Szbg+1/07c8Sf+IuiVDh7+GQ80spldkp3BHSui4RJyFZkZOaJYKg4gKwGqP0="
)

func writeWindTermProfile(t *testing.T, master bool, fingerprint, sessions, oneKeys string) string {
	t.Helper()
	root := t.TempDir()
	terminal := filepath.Join(root, "terminal")
	if err := os.MkdirAll(terminal, 0o700); err != nil {
		t.Fatal(err)
	}
	if fingerprint != "" || master {
		config := fmt.Sprintf(`{"application.fingerprint":%q,"application.masterPassword":%v}`, fingerprint, master)
		if err := os.WriteFile(filepath.Join(root, "user.config"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(terminal, "user.sessions")
	if err := os.WriteFile(path, []byte(sessions), 0o600); err != nil {
		t.Fatal(err)
	}
	if oneKeys != "" {
		if err := os.WriteFile(filepath.Join(terminal, "onekeys.config"), []byte(oneKeys), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// WindTerm keeps one key path per system. The one of this system is used, and
// another only where it is the only one.
func TestWindTermKeepsTheKeyPathOfThisSystem(t *testing.T) {
	const sessions = `[
		{"session.label":"All","session.protocol":"SSH","session.target":"10.0.0.1","ssh.identityFilePath.windows":"windows","ssh.identityFilePath.macos":"darwin","ssh.identityFilePath.linux":"linux"},
		{"session.label":"Login","session.protocol":"SSH","session.target":"10.0.0.2","session.autoLogin":"{\"session.user\":\"root\",\"Public Key\":{\"windows.path\":\"windows\",\"macos.path\":\"darwin\",\"linux.path\":\"linux\"}}"},
		{"session.label":"One","session.protocol":"SSH","session.target":"10.0.0.3","ssh.identityFilePath.macos":"darwin"},
		{"session.label":"None","session.protocol":"SSH","session.target":"10.0.0.4"},
		{"session.label":"Telnet","session.protocol":"Telnet","session.target":"10.0.0.5","ssh.identityFilePath.macos":"darwin"}
	]`
	result, err := ParseWindTerm(write(t, t.TempDir(), "user.sessions", []byte(sessions)))
	if err != nil {
		t.Fatal(err)
	}
	here := runtime.GOOS
	if here != "windows" && here != "darwin" {
		here = "linux"
	}
	want := map[string]string{"All": here, "Login": here, "One": "darwin", "None": "", "Telnet": ""}
	if len(result.Entries) != len(want) || result.Keys != 0 {
		t.Fatalf("entries = %+v, keys %d", result.Entries, result.Keys)
	}
	for _, entry := range result.Entries {
		got := ""
		if entry.SSHSettings != nil {
			got = strings.Join(entry.SSHSettings.IdentityFiles, ",")
		}
		if got != want[entry.Name] {
			t.Errorf("%s: key = %q, want %q", entry.Name, got, want[entry.Name])
		}
	}
}

func TestWindTermPlaintextAutoLoginImportsAccountAndPassword(t *testing.T) {
	const sessions = `[
		{"session.label":"Web","session.group":"Prod","session.protocol":"SSH","session.target":"web.example.com","session.port":2222,"session.autoLogin":"{\"PasswordEnabled\":true,\"Password\":\"hunter2\",\"session.user\":\"deploy\"}"},
		{"session.label":"Key","session.protocol":"SSH","session.target":"key@10.0.0.9","session.identityFile":"C:\\k","ssh.identityFilePath.windows":"C:\\k2","session.autoLogin":"{\"PasswordEnabled\":false,\"Password\":\"ignored\",\"session.user\":\"other\"}"},
		{"session.label":"NoPass","session.protocol":"SSH","session.target":"10.0.0.10","session.autoLogin":"{\"PasswordEnabled\":true,\"session.user\":\"root\"}"},
		{"session.label":"SavedLogin","session.protocol":"SSH","session.target":"literal@10.0.0.11","session.autoLogin":"{\"PasswordEnabled\":true,\"Password\":\"y\",\"session.user\":\"auto\"}"},
		{"session.label":"TopUser","session.protocol":"SSH","session.target":"plain@10.0.0.12","session.user":"top","session.autoLogin":"{\"PasswordEnabled\":true,\"Password\":\"z\",\"session.user\":\"auto\"}"},
		{"session.label":"Legacy","session.protocol":"SSH","session.target":"legacy.example","session.autoLogin":"{\"Password\":\"legacy\",\"session.user\":\"old\"}"}
	]`
	dir := t.TempDir()
	result, err := ParseWindTerm(write(t, dir, "user.sessions", []byte(sessions)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 6 || result.Keys != 0 || result.PlainSecrets != 5 {
		t.Fatalf("entries=%d keys=%d plain=%d: %+v", len(result.Entries), result.Keys, result.PlainSecrets, result.Entries)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["Web"]; got.Group != "Prod" || got.Host != "web.example.com" || got.Port != 2222 || got.User != "deploy" || got.Password != "hunter2" {
		t.Fatalf("Web = %+v", got)
	}
	if got := byName["Key"]; got.Host != "10.0.0.9" || got.User != "other" || got.Password != "" || !reflect.DeepEqual(got.SSHSettings, &SSHSettings{IdentityFiles: []string{`C:\k`}, KeepDefaultIdentities: true}) {
		t.Fatalf("Key = %+v", got)
	}
	if got := byName["NoPass"]; got.User != "root" || got.Password != "" {
		t.Fatalf("NoPass = %+v", got)
	}
	if got := byName["SavedLogin"]; got.User != "auto" || got.Password != "y" {
		t.Fatalf("SavedLogin = %+v", got)
	}
	if got := byName["TopUser"]; got.Host != "10.0.0.12" || got.User != "top" || got.Password != "z" {
		t.Fatalf("TopUser = %+v", got)
	}
	// A payload without PasswordEnabled is an older WindTerm login that saved
	// its password; it is still offered.
	if got := byName["Legacy"]; got.User != "old" || got.Password != "legacy" {
		t.Fatalf("Legacy = %+v", got)
	}
}

func TestWindTermEncryptedAutoLoginUsesProfileFingerprintWithoutMaster(t *testing.T) {
	sessions := `[{"session.protocol":"SSH","session.target":"fallback@example.com","session.autoLogin":"` + windTermEmptyMasterLogin + `"}]`
	path := writeWindTermProfile(t, false, "fingerprint-1", sessions, "")
	source, err := OpenWindTermSessions(path)
	if err != nil {
		t.Fatal(err)
	}
	if source.RequiresUnlock() {
		t.Fatal("a profile with no master password must not ask for one")
	}
	result, err := ParseWindTerm(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.PlainSecrets != 0 {
		t.Fatalf("entries=%+v plain=%d warnings=%v", result.Entries, result.PlainSecrets, result.Warnings)
	}
	got := result.Entries[0]
	if got.Host != "example.com" || got.User != "deploy" || got.Password != " secret " {
		t.Fatalf("entry = %+v", got)
	}
}

func TestWindTermMasterPasswordUnlocksSavedLogins(t *testing.T) {
	sessions := `[{"session.protocol":"SSH","session.target":"fallback@example.com","session.autoLogin":"` + windTermWithMasterLogin + `"}]`
	path := writeWindTermProfile(t, true, "fingerprint-1", sessions, "")
	source, err := OpenWindTermSessions(path)
	if err != nil {
		t.Fatal(err)
	}
	if !source.RequiresUnlock() {
		t.Fatal("an encrypted login under a master password must require unlock")
	}
	locked, err := source.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(locked.Entries) != 1 || locked.Entries[0].User != "fallback" || locked.Entries[0].Password != "" {
		t.Fatalf("locked entries = %+v", locked.Entries)
	}
	if _, err := source.Unlock([]byte("wrong")); !errors.Is(err, ErrWindTermUnlock) {
		t.Fatalf("wrong master password err = %v, want ErrWindTermUnlock", err)
	}
	result, err := source.Unlock([]byte(" master-secret "))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.PlainSecrets != 0 {
		t.Fatalf("entries=%+v plain=%d warnings=%v", result.Entries, result.PlainSecrets, result.Warnings)
	}
	got := result.Entries[0]
	if got.User != "deploy" || got.Password != " secret " {
		t.Fatalf("entry = %+v", got)
	}
	if _, err := source.Unlock([]byte(" master-secret ")); err != nil {
		t.Fatalf("a correct master password could not be entered again: %v", err)
	}
}

func TestWindTermOneKeyAccountsSupplyAccountAndPassword(t *testing.T) {
	oneKeys := `[
		{"name":"ops","type":"SshOneKey","uuid":"account-key","auth":"` + windTermEmptyMasterLogin + `"},
		{"name":"other","type":"TelnetOneKey","uuid":"telnet-key","auth":"ignored"}
	]`
	sessions := `[
		{"session.protocol":"SSH","session.target":"root@10.11.0.15","session.oneKey":"account-key"},
		{"session.protocol":"SSH","session.target":"inline.example","session.autoLogin":"{\"PasswordEnabled\":true,\"Password\":\"inline\",\"session.user\":\"inline-user\"}"}
	]`
	path := writeWindTermProfile(t, false, "fingerprint-1", sessions, oneKeys)
	result, err := ParseWindTerm(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 || result.PlainSecrets != 1 {
		t.Fatalf("entries=%+v plain=%d warnings=%v", result.Entries, result.PlainSecrets, result.Warnings)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		if entry.Name == "" {
			entry.Name = entry.Host
		}
		byName[entry.Name] = entry
	}
	if got := byName["10.11.0.15"]; got.User != "deploy" || got.Password != " secret " {
		t.Fatalf("one-key entry = %+v", got)
	}
	if got := byName["inline.example"]; got.User != "inline-user" || got.Password != "inline" {
		t.Fatalf("inline entry = %+v", got)
	}
}

func TestWindTermMissingProfileConfigKeepsConnections(t *testing.T) {
	dir := t.TempDir()
	terminal := filepath.Join(dir, "terminal")
	if err := os.MkdirAll(terminal, 0o700); err != nil {
		t.Fatal(err)
	}
	sessions := `[{"session.protocol":"SSH","session.target":"host.example","session.autoLogin":"` + windTermEmptyMasterLogin + `"}]`
	path := filepath.Join(terminal, "user.sessions")
	if err := os.WriteFile(path, []byte(sessions), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ParseWindTerm(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Host != "host.example" || result.Entries[0].Password != "" {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if !strings.Contains(strings.Join(result.Warnings, "\n"), "saved logins could not be read") {
		t.Fatalf("warnings = %q", result.Warnings)
	}
}

func TestWindTermCiphertextFailureDoesNotLeakOrDropHost(t *testing.T) {
	sessions := `[
		{"session.protocol":"SSH","session.target":"one.example","session.autoLogin":"not-base64"},
		{"session.protocol":"SSH","session.target":"two.example","session.autoLogin":"{\"PasswordEnabled\":\"private-value\",\"Password\":\"leaked\"}"}
	]`
	path := writeWindTermProfile(t, false, "fingerprint-1", sessions, "")
	result, err := ParseWindTerm(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	warnings := strings.Join(result.Warnings, "\n")
	if strings.Contains(warnings, "private-value") || strings.Contains(warnings, "leaked") {
		t.Fatalf("a saved value appeared in warnings: %q", warnings)
	}
}
