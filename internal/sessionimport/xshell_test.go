package sessionimport

import (
	"archive/zip"
	"crypto/rc4"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// encryptXshellTestPassword builds an Xshell 5.1+/6/7/8 password ciphertext:
// base64(RC4(SHA256(keyMaterial), plain) || SHA256(plain)).
func encryptXshellTestPassword(t *testing.T, keyMaterial, plain string) string {
	t.Helper()
	key := sha256.Sum256([]byte(keyMaterial))
	cipher, err := rc4.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	encrypted := make([]byte, len(plain))
	cipher.XORKeyStream(encrypted, []byte(plain))
	digest := sha256.Sum256([]byte(plain))
	payload := append(encrypted, digest[:]...)
	return base64.StdEncoding.EncodeToString(payload)
}

func makeXshellSessionText(version, protocol, host, port, user, password string) string {
	var b strings.Builder
	if version != "" {
		b.WriteString("[SessionInfo]\r\nVersion=")
		b.WriteString(version)
		b.WriteString("\r\n")
	}
	b.WriteString("[CONNECTION]\r\nHost=")
	b.WriteString(host)
	b.WriteString("\r\n")
	if port != "" {
		b.WriteString("Port=")
		b.WriteString(port)
		b.WriteString("\r\n")
	}
	b.WriteString("Protocol=")
	b.WriteString(protocol)
	b.WriteString("\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=")
	b.WriteString(user)
	b.WriteString("\r\n")
	if password != "" {
		b.WriteString("Password=")
		b.WriteString(password)
		b.WriteString("\r\n")
	}
	return b.String()
}

func TestOpenXshellDecryptsMasterPasswordAndUserSID(t *testing.T) {
	dir := t.TempDir()
	const (
		master   = " master-secret "
		userName = "alice"
		sid      = "S-1-5-21-1234567890-2345678901-3456789012-1001"
	)

	// Xshell 8 with master password: SHA256(master).
	masterCipher := encryptXshellTestPassword(t, master, "s3cr3t-master")
	masterPath := write(t, dir, "prod.xsh", utf16le(makeXshellSessionText("8.0", "SSH", "10.0.0.10", "2222", "root", masterCipher)))

	source, err := OpenXshell([]string{masterPath})
	if err != nil {
		t.Fatal(err)
	}
	if !source.RequiresUnlock() {
		t.Fatal("RequiresUnlock = false, want true")
	}
	plainRead, err := source.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(plainRead.Entries) != 1 || plainRead.Entries[0].Password != "" {
		t.Fatalf("Read() leaked or missed entry: %+v", plainRead.Entries)
	}
	if _, err := source.Unlock(XshellUnlockKey{MasterPassword: []byte("wrong")}); !errors.Is(err, ErrXshellUnlock) {
		t.Fatalf("wrong master err = %v, want ErrXshellUnlock", err)
	}
	unlocked, err := source.Unlock(XshellUnlockKey{MasterPassword: []byte(master)})
	if err != nil {
		t.Fatal(err)
	}
	if len(unlocked.Entries) != 1 || unlocked.Entries[0].Password != "s3cr3t-master" {
		t.Fatalf("unlocked entries = %+v", unlocked.Entries)
	}

	// Xshell 7/8 without master password (matching Xpass): SHA256(reverse(SID) + userName).
	v78Key := reverseString(sid) + userName
	v78Cipher := encryptXshellTestPassword(t, v78Key, "xshell78-pass")
	v78Path := write(t, dir, "dev.xsh", utf16le(makeXshellSessionText("7.0", "SSH", "10.0.0.20", "22", "deploy", v78Cipher)))

	// Xshell 5.1/6 without master password: SHA256(userName + SID).
	v6Cipher := encryptXshellTestPassword(t, userName+sid, "xshell6-pass")
	v6Path := write(t, dir, "legacy6.xsession", []byte(makeXshellSessionText("6.0", "SSH", "10.0.0.21", "22", "ops", v6Cipher)))

	multi, err := OpenXshell([]string{v78Path, v6Path})
	if err != nil {
		t.Fatal(err)
	}
	if !multi.RequiresUnlock() {
		t.Fatal("multi.RequiresUnlock = false, want true")
	}
	// Passing DOMAIN\user should strip the domain prefix and match Environment.UserName.
	unlocked, err = multi.Unlock(XshellUnlockKey{UserName: `WORKGROUP\` + userName, SID: " " + sid + " "})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, entry := range unlocked.Entries {
		got[entry.Name] = entry.Password
	}
	if got["dev"] != "xshell78-pass" || got["legacy6"] != "xshell6-pass" {
		t.Fatalf("unlocked passwords = %v", got)
	}

	// When a wrong master password is supplied alongside a valid user/SID, master
	// takes precedence and must fail rather than silently falling back to SID.
	if _, err := multi.Unlock(XshellUnlockKey{
		MasterPassword: []byte("wrong-master"),
		UserName:       userName,
		SID:            sid,
	}); !errors.Is(err, ErrXshellUnlock) {
		t.Fatalf("wrong master with valid SID err = %v, want ErrXshellUnlock", err)
	}
}

func TestOpenXshellArchivesXtsXsessionAndFolders(t *testing.T) {
	dir := t.TempDir()
	const (
		userName = "admin"
		sid      = "S-1-5-21-987654321-123456789-111111111-1002"
	)
	key := reverseString(sid) + userName
	sshCipher := encryptXshellTestPassword(t, key, "ssh-pass-!@#")
	rdpCipher := encryptXshellTestPassword(t, key, "rdp-pass-456")

	// 1. .xts ZIP archive with SSH + RDP passwords and subfolders.
	xtsPath := filepath.Join(dir, "bundle.xts")
	writeZip(t, xtsPath, map[string][]byte{
		"Prod/app.xsh":      utf16le(makeXshellSessionText("8.0", "SSH", "app.example.com", "22", "ubuntu", sshCipher)),
		"Prod/win.xsession": utf16le(makeXshellSessionText("8.0", "RDP", "win.example.com", "3390", "Administrator", rdpCipher)),
		"notes.txt":         []byte("ignored"),
	})
	xtsSource, err := OpenXshell([]string{xtsPath})
	if err != nil {
		t.Fatal(err)
	}
	if !xtsSource.RequiresUnlock() {
		t.Fatal("xts RequiresUnlock = false, want true")
	}
	xtsResult, err := xtsSource.Unlock(XshellUnlockKey{UserName: userName, SID: sid})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Entry{}
	for _, entry := range xtsResult.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["app"]; got.Group != "Prod" || got.Protocol != SSH || got.Password != "ssh-pass-!@#" {
		t.Fatalf("app entry = %+v", got)
	}
	if got := byName["win"]; got.Group != "Prod" || got.Protocol != RDP || got.Port != 3390 || got.Password != "rdp-pass-456" {
		t.Fatalf("win entry = %+v", got)
	}

	// 2. ZIP-packed .xsession archive detected by magic header.
	xsessionZip := filepath.Join(dir, "packed.xsession")
	writeZip(t, xsessionZip, map[string][]byte{
		"Lab/node.xsh": utf16le(makeXshellSessionText("7.1", "SSH", "node.local", "22", "lab", sshCipher)),
	})
	zipSource, err := OpenXshell([]string{xsessionZip})
	if err != nil {
		t.Fatal(err)
	}
	zipResult, err := zipSource.Unlock(XshellUnlockKey{UserName: userName, SID: sid})
	if err != nil {
		t.Fatal(err)
	}
	if len(zipResult.Entries) != 1 || zipResult.Entries[0].Group != "Lab" || zipResult.Entries[0].Password != "ssh-pass-!@#" {
		t.Fatalf("packed .xsession result = %+v", zipResult.Entries)
	}

	// 3. Sessions folder containing .xsh and .xsession files in subfolders.
	folder := filepath.Join(dir, "Sessions")
	for rel, content := range map[string]string{
		"Team/a.xsh":      makeXshellSessionText("8.0", "SSH", "a.example.test", "22", "root", sshCipher),
		"Team/b.xsession": makeXshellSessionText("8.0", "RDP", "b.example.test", "", "Admin", rdpCipher),
		"Team/plain.xsh":  makeXshellSessionText("8.0", "SSH", "c.example.test", "22", "root", ""),
	} {
		full := filepath.Join(folder, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, utf16le(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folderSource, err := OpenXshell([]string{folder})
	if err != nil {
		t.Fatal(err)
	}
	folderResult, err := folderSource.Unlock(XshellUnlockKey{UserName: userName, SID: sid})
	if err != nil {
		t.Fatal(err)
	}
	if len(folderResult.Entries) != 3 {
		t.Fatalf("folder entries = %+v", folderResult.Entries)
	}
	folderByName := map[string]Entry{}
	for _, entry := range folderResult.Entries {
		folderByName[entry.Name] = entry
	}
	if folderByName["a"].Password != "ssh-pass-!@#" || folderByName["b"].Password != "rdp-pass-456" || folderByName["plain"].Password != "" {
		t.Fatalf("folder passwords = %+v", folderByName)
	}
}

func TestOpenXshellPartialDecryptWarnsAndNoPasswordSkipsUnlock(t *testing.T) {
	dir := t.TempDir()
	noPass := write(t, dir, "nopass.xsh", []byte(makeXshellSessionText("8.0", "SSH", "10.0.0.1", "22", "root", "")))
	source, err := OpenXshell([]string{noPass})
	if err != nil {
		t.Fatal(err)
	}
	if source.RequiresUnlock() {
		t.Fatal("session without password should not require unlock")
	}

	good := write(t, dir, "good.xsh", []byte(makeXshellSessionText("8.0", "SSH", "10.0.0.2", "22", "root",
		encryptXshellTestPassword(t, "master-a", "pw-good"))))
	other := write(t, dir, "other.xsh", []byte(makeXshellSessionText("8.0", "SSH", "10.0.0.3", "22", "root",
		encryptXshellTestPassword(t, "master-b", "pw-other"))))

	mixed, err := OpenXshell([]string{good, other})
	if err != nil {
		t.Fatal(err)
	}
	result, err := mixed.Unlock(XshellUnlockKey{MasterPassword: []byte("master-a")})
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if byName["good"].Password != "pw-good" || byName["other"].Password != "" {
		t.Fatalf("mixed entries = %+v", byName)
	}
	if len(result.Warnings) == 0 {
		t.Fatal("expected warning for undecrypted session password")
	}
}

func TestCurrentWindowsUserSID(t *testing.T) {
	user, sid := CurrentWindowsUserSID()
	if runtime.GOOS == "windows" {
		if user == "" || strings.Contains(user, `\`) {
			t.Fatalf("Windows username = %q, want non-empty account without domain", user)
		}
		if !strings.HasPrefix(sid, "S-1-") {
			t.Fatalf("Windows SID = %q, want S-1-*", sid)
		}
	} else {
		if user != "" || sid != "" {
			t.Fatalf("non-Windows returned (%q, %q), want empty", user, sid)
		}
	}
}

func writeZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, body := range files {
		member, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
