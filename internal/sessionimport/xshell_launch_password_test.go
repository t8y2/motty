package sessionimport

import "testing"

// Vectors computed outside this package (Python RC4) from the fixed NetSarang
// pre-5.1 Xshell key, base64(RC4(MD5("!X@s#h$e%l^l&"), plaintext)). They pin the
// decryption to the documented algorithm instead of to this package's own code.
const (
	netSarangVec1Plain  = "Vf7-Passw0rd"
	netSarangVec1Cipher = "/azEEMK4mxQwlrsz"
	netSarangVec2Plain  = "bastion-42-x"
	netSarangVec2Cipher = "yauASfu2hkpzlOQv"
)

func TestParseXshellLaunchRecoversLegacyLoginPassword(t *testing.T) {
	session := "[Information]\r\nMajorVersion=3\r\nMinorVersion=0\r\n" +
		"[CONNECTION]\r\nHost=127.0.0.1\r\nPort=63871\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=" + netSarangVec1Cipher + "\r\nUserKey=fake_rsa\r\n" +
		"[CONNECTION:SSH]\r\nSaveHostKey=1\r\n"
	result, err := ParseXshellLaunch(write(t, t.TempDir(), "tunnel.xsh", []byte(session)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Password != netSarangVec1Plain {
		t.Fatalf("entries = %+v", result.Entries)
	}
}

func TestParseXshellLaunchReadsCleartextPassword(t *testing.T) {
	session := "[Information]\r\nMajorVersion=3\r\nMinorVersion=0\r\n" +
		"[CONNECTION]\r\nHost=127.0.0.1\r\nPort=22\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=" + netSarangVec2Plain + "\r\n"
	result, err := ParseXshellLaunch(write(t, t.TempDir(), "clear.xsh", []byte(session)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Password != netSarangVec2Plain {
		t.Fatalf("entries = %+v", result.Entries)
	}
}

// A modern (>=5.1) session keys the password to the source user's SID or master
// password, which Motty does not read. It must not offer the ciphertext as a
// password.
func TestParseXshellLaunchLeavesModernPassword(t *testing.T) {
	session := "[SessionInfo]\r\nVersion=8.0\r\n" +
		"[CONNECTION]\r\nHost=127.0.0.1\r\nPort=22\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=" + netSarangVec1Cipher + "\r\n"
	result, err := ParseXshellLaunch(write(t, t.TempDir(), "modern.xsh", []byte(session)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if result.Entries[0].Password != "" {
		t.Fatalf("modern password offered: %q", result.Entries[0].Password)
	}
}

// The import path must still not read Xshell passwords; encrypted sources stay
// out of import.
func TestParseXshellImportStillSkipsPassword(t *testing.T) {
	session := "[Information]\r\nMajorVersion=3\r\nMinorVersion=0\r\n" +
		"[CONNECTION]\r\nHost=127.0.0.1\r\nPort=22\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=" + netSarangVec2Plain + "\r\n"
	result, err := ParseXshell(write(t, t.TempDir(), "import.xsh", []byte(session)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Password != "" {
		t.Fatalf("import read a password: %+v", result.Entries)
	}
}
