package sessionimport

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeMRemoteNG(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "confCons.xml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMRemoteNGImportsSessionsFoldersLoginsAndKeyFiles(t *testing.T) {
	path := writeMRemoteNG(t, `<?xml version="1.0" encoding="utf-8"?>
<Connections Name="Connections" Export="False" EncryptionEngine="AES" BlockCipherMode="GCM" KdfIterations="1000" FullFileEncryption="False" Protected="secret" ConfVersion="2.6">
  <Node Name="Lab" Type="Container" Expanded="True">
    <Node Name="web" Type="Connection" Hostname="web.example" Protocol="SSH2" Port="2222" Username="deploy" Domain="corp" Descr="primary&#xA;web" Password="ciphertext" SSHOptions="-v -i &quot;C:\Keys\web key.ppk&quot; -batch" />
    <Node Name="db" Type="Connection" Hostname="db.example" Protocol="SSH1" Port="" Username="root" />
    <Node Name="Windows" Type="Container">
      <Node Name="admin" Type="Connection" Hostname="win.example" Protocol="RDP" Port="3390" Username="alice" Domain="CORP" Password="cipher" Descr="Windows lab" />
    </Node>
    <Node Name="   " Type="Container">
      <Node Name="bare" Type="Connection" Hostname="bare.example" Protocol="VNC" Username="viewer" />
    </Node>
  </Node>
  <Node Name="legacy" Type="Connection" Hostname="legacy.example" Username="ops" />
  <Node Name="telnet" Hostname="tel.example" Protocol="Telnet" Port="2323" />
  <Node Name="http" Type="Connection" Hostname="web.example" Protocol="HTTP" Port="80" />
  <Node Name="raw" Type="Connection" Hostname="raw.example" Protocol="RAW" />
  <Node Name="nohost" Type="Connection" Hostname="" Protocol="SSH2" />
</Connections>`)
	result, err := ParseMRemoteNG(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Name: "web", Group: "Lab", Host: "web.example", Port: 2222, User: "deploy",
			Notes: "primary\nweb", Source: "confCons.xml",
			SSHSettings: &SSHSettings{IdentityFiles: []string{`C:\Keys\web key.ppk`}}},
		{Name: "db", Group: "Lab", Host: "db.example", Port: 22, User: "root", Source: "confCons.xml"},
		{Name: "admin", Group: "Lab/Windows", Protocol: RDP, Host: "win.example", Port: 3390,
			User: `CORP\alice`, Notes: "Windows lab", Source: "confCons.xml"},
		{Name: "bare", Group: "Lab", Protocol: VNC, Host: "bare.example", Port: 5900, User: "viewer", Source: "confCons.xml"},
		{Name: "legacy", Protocol: RDP, Host: "legacy.example", Port: 3389, User: "ops", Source: "confCons.xml"},
		{Name: "telnet", Protocol: Telnet, Host: "tel.example", Port: 2323, Source: "confCons.xml"},
	}
	if !reflect.DeepEqual(result.Entries, want) {
		t.Fatalf("entries = %+v, want %+v", result.Entries, want)
	}
	if result.Skipped != 2 || result.Keys != 0 || result.PlainSecrets != 0 {
		t.Fatalf("skipped=%d keys=%d plain=%d, want 2 0 0", result.Skipped, result.Keys, result.PlainSecrets)
	}
	var hostWarning, passwordWarning bool
	for _, warning := range result.Warnings {
		hostWarning = hostWarning || strings.Contains(warning, "no usable host address")
		passwordWarning = passwordWarning || strings.Contains(warning, "2 saved passwords")
	}
	if !hostWarning || !passwordWarning {
		t.Fatalf("warnings = %q, want the host and password warnings", result.Warnings)
	}
}

func TestMRemoteNGShortensDeepFoldersAndRejectsUnreadableFiles(t *testing.T) {
	var deep strings.Builder
	for index := 0; index < maxGroupDepth+3; index++ {
		deep.WriteString(`<Node Name="f`)
		deep.WriteString(strings.Repeat("x", index%2))
		deep.WriteString(`" Type="Container">`)
	}
	deep.WriteString(`<Node Name="deep" Type="Connection" Hostname="deep.example" Protocol="SSH2" />`)
	for index := 0; index < maxGroupDepth+3; index++ {
		deep.WriteString(`</Node>`)
	}
	path := writeMRemoteNG(t, `<Connections ConfVersion="2.6">`+deep.String()+`</Connections>`)
	result, err := ParseMRemoteNG(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v, want one", result.Entries)
	}
	groups := strings.Split(result.Entries[0].Group, "/")
	if len(groups) != maxGroupDepth {
		t.Fatalf("group depth = %d, want %d: %q", len(groups), maxGroupDepth, result.Entries[0].Group)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "folders nested more than") {
		t.Fatalf("warnings = %q, want the deep folder warning", result.Warnings)
	}

	for name, content := range map[string]string{
		"plain text":   `not xml`,
		"other root":   `<Other><Node Name="a" Hostname="a.example" Protocol="SSH2" /></Other>`,
		"truncated":    `<Connections><Node Name="a" Hostname="a.example"`,
		"empty tree":   `<Connections ConfVersion="2.6"></Connections>`,
		"full encrypt": `<Connections FullFileEncryption="True" ConfVersion="2.6">ciphertext</Connections>`,
	} {
		if _, err := ParseMRemoteNG(writeMRemoteNG(t, content)); err == nil {
			t.Fatalf("%s: no error", name)
		} else if name == "full encrypt" && !strings.Contains(err.Error(), "encrypted") {
			t.Fatalf("%s: err = %v, want an encrypted file error", name, err)
		} else if name != "full encrypt" && !strings.Contains(err.Error(), "not an mRemoteNG") {
			t.Fatalf("%s: err = %v, want a not-mRemoteNG error", name, err)
		}
	}
}

func TestMRemoteNGIdentityFileFromSSHOptions(t *testing.T) {
	for options, want := range map[string]string{
		`-i "C:\Program Files\Keys\id.ppk" -batch`: `C:\Program Files\Keys\id.ppk`,
		`-v -i /keys/id_ed25519`:                   `/keys/id_ed25519`,
		`-agent -no-trivial-auth`:                  "",
		`-i`:                                       "",
		``:                                         "",
	} {
		if got := mremotengIdentityFile(options); got != want {
			t.Fatalf("identity file of %q = %q, want %q", options, got, want)
		}
	}
}
