package sessionimport

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The ciphertext values below were produced from UniTerm's export format
// (PBKDF2-HMAC-SHA256 with 100000 iterations, AES-256-GCM per field) by an
// independent implementation, so this test pins interoperability rather than
// round-tripping this package with itself.
const unitermEncryptedFixture = `{
  "format": "uniterm",
  "version": 1,
  "encrypted": true,
  "kdf": {"algo": "pbkdf2-sha256", "iterations": 100000, "salt": "ABEiM0RVZneImaq7zN3u/w=="},
  "groups": [
    {"id": "g1", "name": "Work"},
    {"id": "g2", "name": "Prod", "parentId": "g1"},
    {"id": "cycle1", "name": "Loop", "parentId": "cycle2"},
    {"id": "cycle2", "name": "Loop2", "parentId": "cycle1"}
  ],
  "connections": [
    {"id": "c1", "name": "web", "remark": "primary\r\nweb", "type": "ssh", "host": "web.example",
     "port": 2222, "user": "ops", "authType": "password", "password": "enc:v1:AAECAwQFBgcICQoL:yKQVbHSWbvYfopswKkSw2GND6c22MX9qwP+AeVY4b/qh",
     "totpSecret": "enc:v1:DA0ODxAREhMUFRYX:mmRw5Fs9Gy1J2Itad1IH0uLzE5mwiu49nCy6",
     "groupId": "g2", "postLoginScript": "echo hi\nuptime"},
    {"id": "c2", "name": "desk", "type": "rdp", "host": "corp.example", "port": 3390, "user": "alice",
     "rdpDomain": "CORP", "authType": "password", "password": "enc:v1:GBkaGxwdHh8gISIj:ZFb+Ukp8WZAriVnOVUh/6/smoj4+5jkH95s=", "groupId": "g1"},
    {"id": "c3", "name": "keyed", "type": "ssh", "host": "key.example", "user": "root", "authType": "key",
     "keyPath": "/keys/id_ed25519", "keyContent": "enc:v1:MDEyMzQ1Njc4OTo7:IKPXV+7xlS5wNb9C3lboCLr77HBOmvMq8HstgOQLmdpY1M1fbXtblCRoTOAn86aM9ZNm",
     "password": "enc:v1:JCUmJygpKissLS4v:baOBmyO0DS1Bb5eM8g039Uuv8sqNWTqPy75H/Izx"},
    {"id": "c4", "name": "serial", "type": "serial", "serialPort": "/dev/ttyUSB0",
     "serialBaudRate": 9600, "serialDataBits": 7, "serialStopBits": 2, "serialParity": "even"},
    {"id": "c5", "name": "telnet", "type": "telnet", "host": "tel.example", "user": "ignored"},
    {"id": "c6", "name": "desktop", "type": "vnc", "host": "vnc.example"},
    {"id": "c7", "name": "tunneled", "type": "ssh", "host": "target.example", "tunnelSSHConnId": "c8"},
    {"id": "c8", "name": "jump", "type": "ssh", "host": "jump.example", "port": 2200, "user": "jumpuser",
     "authType": "key", "keyPath": "/keys/jump"},
    {"id": "c9", "name": "proxy", "type": "ssh", "host": "proxy.example", "proxyId": "p1"},
    {"id": "c10", "name": "dangling", "type": "ssh", "host": "dangling.example", "tunnelSSHConnId": "missing"},
    {"id": "c11", "name": "serial15", "type": "serial", "serialPort": "COM9", "serialStopBits": 1.5},
    {"id": "c12", "name": "prompted", "type": "ssh", "host": "prompt.example", "authType": "",
     "postLoginScript": "setup", "postLoginExpectSteps": [{"expect": "login:", "send": "ops", "enter": true}]},
    {"id": "c13", "name": "files", "type": "sftp", "host": "files.example"},
    {"id": "c14", "name": "database", "type": "database", "host": "db.example"},
    {"id": "c15", "name": "looped", "type": "ssh", "host": "looped.example", "groupId": "cycle1"},
    {"id": "c16", "name": "defaults", "type": "serial", "serialPort": "COM3"}
  ]
}`

func writeUniterm(t *testing.T, content string) string {
	t.Helper()
	return write(t, t.TempDir(), "export.utm", []byte(content))
}

func TestUnitermEncryptedExportNeedsExportPasswordForLoginPasswords(t *testing.T) {
	path := writeUniterm(t, unitermEncryptedFixture)
	source, err := OpenUnitermExport(path)
	if err != nil {
		t.Fatal(err)
	}
	if !source.RequiresUnlock() {
		t.Fatal("an encrypted export did not report that it needs its export password")
	}
	locked, err := source.ReadConnections()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range locked.Entries {
		if entry.Password != "" {
			t.Fatalf("locked import exposed a password: %+v", entry)
		}
	}
	if locked.PlainSecrets != 0 || len(locked.Entries) != 12 || locked.Skipped != 4 || locked.Keys != 2 {
		t.Fatalf("locked totals = %d hosts, %d skipped, %d keys, %d plaintext", len(locked.Entries), locked.Skipped, locked.Keys, locked.PlainSecrets)
	}

	if _, err := source.Unlock([]byte("wrong")); !errors.Is(err, ErrUnitermUnlock) {
		t.Fatalf("wrong export password = %v, want ErrUnitermUnlock", err)
	}
	result, err := source.Unlock([]byte("export-pass"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Name: "web", Group: "Work/Prod", Protocol: SSH, Host: "web.example", Port: 2222, User: "ops",
			Password: "ssh-secret-密码", Notes: "primary\nweb", Command: "echo hi\nuptime",
			SSHSettings: &SSHSettings{Auth: "password"}, Source: "export.utm"},
		{Name: "desk", Group: "Work", Protocol: RDP, Host: "corp.example", Port: 3390,
			User: `CORP\alice`, Password: "rdp-secret", Source: "export.utm"},
		{Name: "keyed", Protocol: SSH, Host: "key.example", Port: 22, User: "root",
			SSHSettings: &SSHSettings{Auth: "publicKey", IdentityFiles: []string{"/keys/id_ed25519"}}, Source: "export.utm"},
		{Name: "serial", Protocol: Serial, Host: "/dev/ttyUSB0", Line: "9600 7E2", Source: "export.utm"},
		{Name: "telnet", Protocol: Telnet, Host: "tel.example", Port: 23, Source: "export.utm"},
		{Name: "desktop", Protocol: VNC, Host: "vnc.example", Port: 5900, Source: "export.utm"},
		{Name: "tunneled", Protocol: SSH, Host: "target.example", Port: 22,
			SSHSettings: &SSHSettings{Auth: "password", Jump: &SSHJump{Host: "jump.example", User: "jumpuser", Port: 2200, KeyPath: "/keys/jump"}}, Source: "export.utm"},
		{Name: "jump", Protocol: SSH, Host: "jump.example", Port: 2200, User: "jumpuser",
			SSHSettings: &SSHSettings{Auth: "publicKey", IdentityFiles: []string{"/keys/jump"}}, Source: "export.utm"},
		{Name: "prompted", Protocol: SSH, Host: "prompt.example", Port: 22, Command: "setup",
			SSHSettings: &SSHSettings{Auth: "password"}, Source: "export.utm"},
		{Name: "files", Protocol: SSH, Host: "files.example", Port: 22,
			SSHSettings: &SSHSettings{Auth: "password"}, Source: "export.utm"},
		{Name: "looped", Group: "Loop2/Loop", Protocol: SSH, Host: "looped.example", Port: 22,
			SSHSettings: &SSHSettings{Auth: "password"}, Source: "export.utm"},
		{Name: "defaults", Protocol: Serial, Host: "COM3", Line: "115200 8N1", Source: "export.utm"},
	}
	if !reflect.DeepEqual(result.Entries, want) {
		t.Fatalf("entries = %+v\nwant = %+v", result.Entries, want)
	}
	if result.PlainSecrets != 0 || result.Skipped != 4 || result.Keys != 2 {
		t.Fatalf("unlocked totals = %d skipped, %d keys, %d plaintext", result.Skipped, result.Keys, result.PlainSecrets)
	}
	joined := strings.Join(result.Warnings, "\n")
	for _, part := range []string{"proxy profile", "tunnel or jump host", "serial sessions", "login prompt replies"} {
		if !strings.Contains(joined, part) {
			t.Fatalf("warnings = %q, want one about %s", result.Warnings, part)
		}
	}
	for _, entry := range result.Entries {
		if entry.Name == "keyed" && entry.Password != "" {
			t.Fatal("a key passphrase was offered as the login password")
		}
	}
}

func TestUnitermCiphertextVerificationCoversEverySecretAndTampering(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
	}{
		{"tampered ssh password", strings.Replace(unitermEncryptedFixture,
			"yKQVbHSWbvYfopswKkSw2GND6c22MX9qwP+AeVY4b/qh", "zKQVbHSWbvYfopswKkSw2GND6c22MX9qwP+AeVY4b/qh", 1)},
		{"tampered key content", strings.Replace(unitermEncryptedFixture,
			"IKPXV+7xlS5wNb9C3lboCLr77HBOmvMq8HstgOQLmdpY1M1fbXtblCRoTOAn86aM9ZNm", "JKPXV+7xlS5wNb9C3lboCLr77HBOmvMq8HstgOQLmdpY1M1fbXtblCRoTOAn86aM9ZNm", 1)},
	} {
		source, err := OpenUnitermExport(writeUniterm(t, test.content))
		if err != nil {
			t.Fatal(err)
		}
		_, err = source.Unlock([]byte("export-pass"))
		if !errors.Is(err, ErrUnitermUnlock) {
			t.Fatalf("%s: err = %v, want ErrUnitermUnlock", test.name, err)
		}
	}
}

func TestUnitermPlaintextExportReadsConnectionsAndCountsSecrets(t *testing.T) {
	content := `{"format":"uniterm","encrypted":false,
	  "groups":[{"id":"g","name":"Lab"}],
	  "quickCommands":{"version":1,"groups":[],"commands":[{"id":"q1","name":"ls","command":"ls -la"}]},
	  "connections":[
	    {"id":"a","name":"ssh","type":"ssh","host":"a.example","port":2222,"user":"me","authType":"password","password":"plain-a","groupId":"g"},
	    {"id":"b","name":"rdp","type":"rdp","host":"b.example","user":"admin","password":"plain-b"},
	    {"id":"c","name":"bad","type":"ssh","host":"c.example","authType":"keyText","password":"keypass","keyContent":"plain-key"}
	  ]}`
	result, err := Parse(UniTerm, []string{writeUniterm(t, content)})
	if err != nil {
		t.Fatal(err)
	}
	source, err := OpenUnitermExport(writeUniterm(t, content))
	if err != nil {
		t.Fatal(err)
	}
	if source.RequiresUnlock() {
		t.Fatal("a plaintext export asked for an export password")
	}
	if len(result.Entries) != 3 || result.PlainSecrets != 3 || result.Keys != 1 {
		t.Fatalf("result = %+v, want 3 entries, 3 plaintext secrets and 1 key", result)
	}
	if result.Entries[0].Password != "plain-a" || result.Entries[0].Group != "Lab" ||
		result.Entries[1].Password != "plain-b" || result.Entries[1].User != "admin" {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if result.Entries[2].Password != "" {
		t.Fatal("key material passphrase was offered as a login password")
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "1 quick commands") {
		t.Fatalf("warnings = %q, want one about the unimported quick commands", result.Warnings)
	}
}

func TestUnitermRejectsMalformedFilesAndUnsupportedKDF(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    string
	}{
		{"not json", `{"format":"uniterm","connections":[{"password":"malformed-secret"`, "not a UniTerm export"},
		{"other format", `{"format":"other","connections":[]}`, "not a UniTerm export"},
		{"array", `[]`, "not a UniTerm export"},
		{"wrong field type", `{"format":"uniterm","connections":{"value":"malformed-secret"}}`, "not a UniTerm export"},
	} {
		_, err := OpenUnitermExport(writeUniterm(t, test.content))
		if err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "malformed-secret") {
			t.Fatalf("%s: err = %v, want an error containing %q and no file value", test.name, err, test.want)
		}
	}
	for _, test := range []struct {
		name string
		kdf  string
	}{
		{"missing kdf", `"encrypted":true`},
		{"bad algo", `"encrypted":true,"kdf":{"algo":"scrypt","iterations":100000,"salt":"ABEiM0RVZneImaq7zN3u/w=="}`},
		{"zero iterations", `"encrypted":true,"kdf":{"algo":"pbkdf2-sha256","iterations":0,"salt":"ABEiM0RVZneImaq7zN3u/w=="}`},
		{"huge iterations", `"encrypted":true,"kdf":{"algo":"pbkdf2-sha256","iterations":1000000000,"salt":"ABEiM0RVZneImaq7zN3u/w=="}`},
		{"bad salt", `"encrypted":true,"kdf":{"algo":"pbkdf2-sha256","iterations":100000,"salt":"!"}`},
	} {
		path := writeUniterm(t, `{"format":"uniterm",`+test.kdf+`,"connections":[{"id":"c","name":"n","type":"ssh","host":"h.example","password":"enc:v1:x:y"}]}`)
		source, err := OpenUnitermExport(path)
		if err != nil {
			t.Fatalf("%s: open: %v", test.name, err)
		}
		if _, err := source.Unlock([]byte("pw")); err == nil {
			t.Fatalf("%s: Unlock succeeded, want an error", test.name)
		}
	}
	if _, err := OpenUnitermExport(filepath.Join(t.TempDir(), "missing.utm")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file err = %v, want os.ErrNotExist", err)
	}
}

func TestUnitermKeepsHighSerialBaudRates(t *testing.T) {
	line, ok := unitermSerialLine(unitermConnection{SerialBaudRate: 15_000_000})
	if !ok || line != "15000000 8N1" {
		t.Fatalf("unitermSerialLine(15000000) = %q, %v; want 15000000 8N1", line, ok)
	}
}
