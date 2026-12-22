package sessionimport

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFileZilla(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const fileZillaSites = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4" platform="windows">
	<Servers>
		<Server>
			<Host>files.example.com</Host>
			<Port>2121</Port>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass>d3m0</Pass>
			<LogonType>0</LogonType>
			<Folder>/pub</Folder>
		</Server>
		<Server>
			<Host>secure.example.com</Host>
			<Port>21</Port>
			<Protocol>4</Protocol>
			<User>bob</User>
			<Pass>s3cret</Pass>
		</Server>
		<Server>
			<Host>shell.example.com</Host>
			<Port>2222</Port>
			<Protocol>1</Protocol>
			<User>deploy</User>
			<LogonType>4</LogonType>
		</Server>
		<Server>
			<Host>archive.example.org</Host>
			<Protocol>0</Protocol>
			<LogonType>3</LogonType>
		</Server>
		<Server>
			<Host>broken.example.com</Host>
			<Port>0</Port>
			<Protocol>0</Protocol>
		</Server>
		<Folder>Clients
			<Server>
				<Host>acme.example.com</Host>
				<Port>21</Port>
				<Protocol>0</Protocol>
				<User>acme</User>
				<Pass>pw</Pass>
			</Server>
			<Folder>Acme
				<Server>
					<Host>staging.acme.example.com</Host>
					<Protocol>1</Protocol>
					<User>ci</User>
					<LogonType>2</LogonType>
				</Server>
			</Folder>
		</Folder>
	</Servers>
</FileZilla3>
`

func TestParseFileZillaReadsItsSites(t *testing.T) {
	result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", fileZillaSites))
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Protocol: FTP, Name: "demo@files.example.com", Host: "files.example.com", Port: 2121,
			User: "demo", Password: "d3m0", Source: "sitemanager.xml"},
		{Protocol: FTP, Secure: true, Name: "bob@secure.example.com", Host: "secure.example.com", Port: 21,
			User: "bob", Password: "s3cret", Source: "sitemanager.xml"},
		{Protocol: SSH, Name: "deploy@shell.example.com", Host: "shell.example.com", Port: 2222, User: "deploy",
			SSHSettings: &SSHSettings{Auth: "agent"}, Source: "sitemanager.xml"},
		{Protocol: FTP, Name: "anonymous@archive.example.org", Host: "archive.example.org",
			User: "anonymous", Source: "sitemanager.xml"},
		{Protocol: FTP, Name: "acme@acme.example.com", Group: "Clients", Host: "acme.example.com", Port: 21,
			User: "acme", Password: "pw", Source: "sitemanager.xml"},
		{Protocol: SSH, Name: "ci@staging.acme.example.com", Group: "Clients/Acme",
			Host: "staging.acme.example.com", User: "ci", Source: "sitemanager.xml"},
	}
	// The password of a site set to ask for one is not carried, and a site whose
	// port cannot be read is left out rather than guessed.
	if !reflect.DeepEqual(result.Entries, want) {
		t.Fatalf("entries =\n%+v\nwant\n%+v", result.Entries, want)
	}
	if result.Skipped != 1 {
		t.Fatalf("skipped = %d, want 1", result.Skipped)
	}
	if result.PlainSecrets != 3 {
		t.Fatalf("plain secrets = %d, want 3", result.PlainSecrets)
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "port") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
}

const fileZillaRecent = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4">
	<Servers>
		<RecentServer>
			<Host>ftp.gnu.org</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>anonymous</User>
			<Pass>me@example.com</Pass>
		</RecentServer>
		<RecentServer>
			<Host>old.example.com</Host>
			<Protocol>2</Protocol>
		</RecentServer>
	</Servers>
</FileZilla3>
`

func TestParseFileZillaReadsRecentServers(t *testing.T) {
	result, err := ParseFileZilla(writeFileZilla(t, "recentservers.xml", fileZillaRecent))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	got := result.Entries[0]
	if got.Protocol != FTP || got.Host != "ftp.gnu.org" || got.Name != "anonymous@ftp.gnu.org" || got.Port != 21 {
		t.Fatalf("recent = %+v", got)
	}
	if result.Skipped != 1 {
		t.Fatalf("an FTP-over-HTTP site was not left out: skipped = %d", result.Skipped)
	}
}

func TestParseFileZillaRejectsAnotherFile(t *testing.T) {
	if _, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", "<html><body>no</body></html>")); err == nil {
		t.Fatal("a file of another shape imported without an error")
	}
	if _, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", "<FileZilla3><Servers/></FileZilla3>")); err == nil {
		t.Fatal("a file with no servers at all imported without an error")
	}
}

// TestParseFileZillaDecodesBase64Passwords covers the FileZilla 3.72 export
// that writes <Pass encoding="base64"> and <Logontype>, alongside the plain
// spelling the older client uses. Both arrive at the vault as the password the
// person typed.
func TestParseFileZillaDecodesBase64Passwords(t *testing.T) {
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.72.1" platform="windows">
	<Servers>
		<Server>
			<Host>192.168.8.121</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<Type>1</Type>
			<User>sciimgvip</User>
			<Pass encoding="base64">ODlKbjZxc3c=</Pass>
			<Logontype>0</Logontype>
			<Name>static files</Name>
		</Server>
		<Server>
			<Host>ask.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass encoding="base64">dGVzdDEyMw==</Pass>
			<Logontype>1</Logontype>
			<Name>ask site</Name>
		</Server>
		<Server>
			<Host>old.example.com</Host>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass>plain text</Pass>
		</Server>
		<Server>
			<Host>damaged.example.com</Host>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass encoding="base64">@@not base64@@</Pass>
		</Server>
	</Servers>
</FileZilla3>`
	result, err := ParseFileZilla(writeFileZilla(t, "sites.xml", content))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 4 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if got := result.Entries[0].Password; got != "89Jn6qsw" {
		t.Fatalf("base64 password = %q, want 89Jn6qsw", got)
	}
	// A site marked "ask for password" still carries its saved password in the
	// file; the import keeps it rather than throwing the export's data away.
	if got := result.Entries[1].Password; got != "test123" {
		t.Fatalf("ask-site password = %q, want test123", got)
	}
	if got := result.Entries[2].Password; got != "plain text" {
		t.Fatalf("plain password = %q", got)
	}
	if got := result.Entries[3].Password; got != "" {
		t.Fatalf("a damaged base64 password was kept: %q", got)
	}
	if result.PlainSecrets != 3 {
		t.Fatalf("plain secrets = %d, want 3", result.PlainSecrets)
	}
}

func TestParseFileZillaDropsCryptPasswordWithWarning(t *testing.T) {
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.72.1">
	<Servers>
		<Server>
			<Host>secret.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass encoding="crypt">abc123enc</Pass>
			<Logontype>1</Logontype>
		</Server>
	</Servers>
</FileZilla3>`
	result, err := ParseFileZilla(writeFileZilla(t, "sites.xml", content))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v", result.Entries)
	}
	if result.Entries[0].Password != "" {
		t.Fatalf("encrypted password was imported as plaintext: %q", result.Entries[0].Password)
	}
	if len(result.Warnings) == 0 || !strings.Contains(result.Warnings[0], "master-password") {
		t.Fatalf("warnings = %v", result.Warnings)
	}
}

func TestParseFileZillaFollowsANameWhenTheSiteHasOne(t *testing.T) {
	// A site's own name wins over the address, whichever way the file spells it.
	for _, content := range []string{
		`<FileZilla3><Servers><Server><Name>Lab box</Name><Host>lab.example.com</Host><Protocol>0</Protocol><User>tech</User></Server></Servers></FileZilla3>`,
		`<FileZilla3><Servers><Server name="Lab box"><Host>lab.example.com</Host><Protocol>0</Protocol><User>tech</User></Server></Servers></FileZilla3>`,
	} {
		result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", content))
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Entries) != 1 || result.Entries[0].Name != "Lab box" {
			t.Fatalf("entries = %+v", result.Entries)
		}
	}
}

func TestParseFileZillaReadsProtocolNumbers(t *testing.T) {
	// A real export writes only the <Protocol> number: 0 FTP, 3 implicit FTPS,
	// 4 explicit FTPS (FTPES) and 6 plain FTP chosen despite a TLS offer.
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4">
	<Servers>
		<Server>
			<Host>plain.example.com</Host>
			<Protocol>0</Protocol>
		</Server>
		<Server>
			<Host>insecure.example.com</Host>
			<Protocol>6</Protocol>
		</Server>
		<Server>
			<Host>explicit.example.com</Host>
			<Port>21</Port>
			<Protocol>4</Protocol>
		</Server>
		<Server>
			<Host>implicit.example.com</Host>
			<Port>990</Port>
			<Protocol>3</Protocol>
		</Server>
	</Servers>
</FileZilla3>`
	result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", content))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, entry := range result.Entries {
		if entry.Protocol != FTP {
			t.Fatalf("%s imported as %v, want FTP", entry.Host, entry.Protocol)
		}
		got[entry.Host] = entry.Secure
	}
	if secure, ok := got["plain.example.com"]; !ok || secure {
		t.Fatalf("plain FTP = %v %v, want imported insecure", secure, ok)
	}
	if secure, ok := got["insecure.example.com"]; !ok || secure {
		t.Fatalf("INSECURE_FTP = %v %v, want imported insecure", secure, ok)
	}
	if !got["explicit.example.com"] {
		t.Fatal("explicit FTPS (Protocol 4) was not imported as secure")
	}
	if _, ok := got["implicit.example.com"]; ok {
		t.Fatal("implicit FTPS (Protocol 3) was imported as explicit FTPS")
	}
	if result.Skipped != 1 || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "implicit") {
		t.Fatalf("expected implicit FTPS skipped+warned, skipped=%d warnings=%v", result.Skipped, result.Warnings)
	}
}

func TestParseFileZillaRequiresExplicitTLSFromEncryptionField(t *testing.T) {
	// FileZilla 3.x exports "Encryption" (Require explicit/implicit FTP over TLS).
	// Explicit required must import as Secure; implicit FTPS is not supported and must be skipped (not mis-imported as explicit).
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4">
	<Servers>
		<Server>
			<Host>explicit.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>u</User>
			<Encryption>Require explicit FTP over TLS</Encryption>
		</Server>
		<Server>
			<Host>implicit.example.com</Host>
			<Port>990</Port>
			<Protocol>0</Protocol>
			<User>u</User>
			<Encryption>Require implicit FTP over TLS</Encryption>
		</Server>
		<Server>
			<Host>optional.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>u</User>
			<Encryption>Use explicit FTP over TLS if available</Encryption>
		</Server>
		<Server>
			<Host>plain.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>u</User>
			<Encryption>Use plain FTP</Encryption>
		</Server>
	</Servers>
</FileZilla3>`
	result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", content))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %+v warnings=%v", result.Entries, result.Warnings)
	}
	got := map[string]bool{}
	for _, e := range result.Entries {
		got[e.Host] = e.Secure
	}
	if !got["explicit.example.com"] {
		t.Fatal("Require explicit FTP over TLS was imported as insecure")
	}
	if _, ok := got["implicit.example.com"]; ok {
		t.Fatal("implicit FTPS was imported as explicit FTPS")
	}
	if got["optional.example.com"] {
		t.Fatal("optional TLS was imported as required-secure")
	}
	if got["plain.example.com"] {
		t.Fatal("plain FTP was imported as secure")
	}
	if result.Skipped != 1 || len(result.Warnings) != 1 {
		t.Fatalf("expected implicit FTPS skipped+warned, skipped=%d warnings=%v", result.Skipped, result.Warnings)
	}
}
