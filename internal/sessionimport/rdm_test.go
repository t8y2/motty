package sessionimport

import (
	"crypto/des"
	"crypto/md5"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// rdmObfuscate is the inverse of rdmDeobfuscate, used to make passwords longer
// than one cipher block; the one-block vector below comes from RDM itself.
func rdmObfuscate(t *testing.T, text, key string) string {
	t.Helper()
	sum := md5.Sum([]byte(key))
	block, err := des.NewTripleDESCipher(append(sum[:], sum[:8]...))
	if err != nil {
		t.Fatal(err)
	}
	padding := des.BlockSize - len(text)%des.BlockSize
	plain := append([]byte(text), []byte(strings.Repeat(string(rune(padding)), padding))...)
	out := make([]byte, len(plain))
	for offset := 0; offset < len(plain); offset += des.BlockSize {
		block.Encrypt(out[offset:], plain[offset:])
	}
	return base64.StdEncoding.EncodeToString(out)
}

func writeRDM(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "export.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRDMDeobfuscatesTheSSHPasswordRDMWrites(t *testing.T) {
	// "ccb" as Remote Desktop Manager obfuscated it for an SSH Shell entry.
	if got := rdmDeobfuscate("WqYhDbiAsH8=", rdmSSHPasswordKey); got != "ccb" {
		t.Fatalf("password = %q, want ccb", got)
	}
	long := "pässwörd with spaces 密码 1234567890"
	if got := rdmDeobfuscate(rdmObfuscate(t, long, rdmSSHPasswordKey), rdmSSHPasswordKey); got != long {
		t.Fatalf("password = %q, want %q", got, long)
	}
	for _, bad := range []string{"", "not base64!", "AAAA", "WqYhDbiAsH8=AAAAAAAA"} {
		if got := rdmDeobfuscate(bad, rdmSSHPasswordKey); got != "" {
			t.Fatalf("%q read as password %q, want none", bad, got)
		}
	}
}

func TestRDMExportImportsSSHShellEntriesWithFoldersAndPasswords(t *testing.T) {
	long := "pässwörd 密码 0123456789"
	path := writeRDM(t, `{"Connections": [
  {"ConnectionType": 25, "Name": "VM", "Group": "Lab\\VM"},
  {"ConnectionType": 77, "Name": "centos", "Group": "Lab\\VM", "Description": "template\r\nroot/x",
   "Terminal": {"Host": "192.168.1.240", "HostPort": 2146, "Username": "root", "SafePassword": "WqYhDbiAsH8=",
     "PrivateKeyPromptForPassPhrase": false, "ProxyType": 1}},
  {"ConnectionType": "SSHShell", "Name": "top", "Terminal": {"Host": "top.example", "HostPort": "2200", "Username": "me",
     "SafePassword": "`+rdmObfuscate(t, long, rdmSSHPasswordKey)+`"}},
  {"ConnectionType": 77, "Name": "keyed", "Terminal": {"Host": "key.example", "Username": "me",
     "SafePassword": "WqYhDbiAsH8=", "PrivateKeyFileName": "C:\\keys\\id_ed25519"}},
  {"ConnectionType": 77, "Name": "guarded", "Terminal": {"Host": "guarded.example", "Username": "me", "SafePassword": "AAAA"}},
  {"ConnectionType": 77, "Name": "no password", "Terminal": {"Host": "plain.example"}},
  {"ConnectionType": 1, "Name": "desktop", "Group": "Lab"},
  {"ConnectionType": 26, "Name": "credential"}
]}`)
	result, err := ParseRDM(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Name: "centos", Group: "Lab/VM", Host: "192.168.1.240", Port: 2146, User: "root", Password: "ccb", Source: "export.json"},
		{Name: "top", Host: "top.example", Port: 2200, User: "me", Password: long, Source: "export.json"},
		{Name: "keyed", Host: "key.example", User: "me", Source: "export.json"},
		{Name: "guarded", Host: "guarded.example", User: "me", Source: "export.json"},
		{Name: "no password", Host: "plain.example", Source: "export.json"},
	}
	if !reflect.DeepEqual(result.Entries, want) {
		t.Fatalf("entries = %+v, want %+v", result.Entries, want)
	}
	if result.Skipped != 1 || result.Keys != 1 || result.PlainSecrets != 2 {
		t.Fatalf("skipped=%d keys=%d plain=%d, want 1 1 2", result.Skipped, result.Keys, result.PlainSecrets)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "1 saved passwords") {
		t.Fatalf("warnings = %q, want one about the unreadable password", result.Warnings)
	}
}

func TestRDMExportAcceptsABareListAndRejectsOtherJSON(t *testing.T) {
	result, err := ParseRDM(writeRDM(t, "\xef\xbb\xbf"+`[{"ConnectionType": 77, "Name": "a", "Terminal": {"Host": "a.example"}}]`))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("bare list = %+v, %v", result, err)
	}
	for _, content := range []string{`{"bookmarks": []}`, `"text"`, `not json`, ``} {
		if _, err := ParseRDM(writeRDM(t, content)); err == nil || !strings.Contains(err.Error(), "not a Remote Desktop Manager export") {
			t.Fatalf("%q: err = %v, want a not-an-export error", content, err)
		}
	}
}
