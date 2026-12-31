package sessionimport

import (
	"motty/internal/ftpclient"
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
			<LogonType>1</LogonType>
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
			<LogonType>5</LogonType>
		</Server>
		<Server>
			<Host>archive.example.org</Host>
			<Protocol>0</Protocol>
			<LogonType>0</LogonType>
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
		{Protocol: FTP, needsFTPMode: true, Name: "demo@files.example.com", Host: "files.example.com", Port: 2121,
			User: "demo", Password: "d3m0", Source: "sitemanager.xml"},
		{Protocol: FTP, Name: "bob@secure.example.com", Host: "secure.example.com", Port: 21,
			User: "bob", Password: "s3cret", Source: "sitemanager.xml"},
		{Protocol: SSH, Name: "deploy@shell.example.com", Host: "shell.example.com", Port: 2222, User: "deploy",
			SSHSettings: &SSHSettings{Auth: "agent"}, Source: "sitemanager.xml"},
		{Protocol: FTP, needsFTPMode: true, Name: "anonymous@archive.example.org", Host: "archive.example.org",
			User: "anonymous", Source: "sitemanager.xml"},
		{Protocol: FTP, needsFTPMode: true, Name: "acme@acme.example.com", Group: "Clients", Host: "acme.example.com", Port: 21,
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
			<Host>lab.example.org</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<Type>1</Type>
			<User>demo</User>
			<Pass encoding="base64">ZGVtby10ZXN0</Pass>
			<Logontype>1</Logontype>
			<Name>static files</Name>
		</Server>
		<Server>
			<Host>normal.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Pass encoding="base64">dGVzdDEyMw==</Pass>
			<Logontype>1</Logontype>
			<Name>normal site</Name>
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
	if got := result.Entries[0].Password; got != "demo-test" {
		t.Fatalf("base64 password = %q, want demo-test", got)
	}
	if got := result.Entries[1].Password; got != "test123" {
		t.Fatalf("normal-site password = %q, want test123", got)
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
		got[entry.Host] = entry.FTPMode != ftpclient.TLSOff
	}
	if secure, ok := got["plain.example.com"]; !ok || !secure {
		t.Fatalf("FTP with AUTH TLS = %v %v, want secure", secure, ok)
	}
	if secure, ok := got["insecure.example.com"]; !ok || secure {
		t.Fatalf("INSECURE_FTP = %v %v, want imported insecure", secure, ok)
	}
	if !got["explicit.example.com"] {
		t.Fatal("explicit FTPS (Protocol 4) was not imported as secure")
	}
	if !got["implicit.example.com"] || result.Entries[3].FTPMode != ftpclient.TLSImplicit || result.Skipped != 0 {
		t.Fatalf("implicit FTPS: %+v", result)
	}
}

func TestParseFileZillaRequiresExplicitTLSFromEncryptionField(t *testing.T) {
	// FileZilla 3.x exports "Encryption" (Require explicit/implicit FTP over TLS).
	// Explicit and implicit sites must remain distinct.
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
	if len(result.Entries) != 4 {
		t.Fatalf("entries = %+v warnings=%v", result.Entries, result.Warnings)
	}
	got := map[string]bool{}
	for _, e := range result.Entries {
		got[e.Host] = e.FTPMode != ftpclient.TLSOff
	}
	if !got["explicit.example.com"] {
		t.Fatal("Require explicit FTP over TLS was imported as insecure")
	}
	if !got["implicit.example.com"] || result.Entries[1].FTPMode != ftpclient.TLSImplicit {
		t.Fatalf("implicit FTPS: %+v", result)
	}
	if !got["optional.example.com"] {
		t.Fatal("optional TLS was downgraded to plaintext")
	}
	if got["plain.example.com"] {
		t.Fatal("plain FTP was imported as secure")
	}

}

// SetDefaultFTPMode applies the chosen encryption to FTP sites whose export
// leaves it unsaid, while keeping the mode of sites that name their own.
func TestParseFileZillaWithMode(t *testing.T) {
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4"><Servers>
	<Server><Host>plain.example.com</Host><Protocol>0</Protocol></Server>
	<Server><Host>explicit.example.com</Host><Protocol>4</Protocol></Server>
	<Server><Host>implicit.example.com</Host><Protocol>3</Protocol></Server>
	<Server><Host>insecure.example.com</Host><Protocol>6</Protocol></Server>
	<Server><Host>require.example.com</Host><Protocol>0</Protocol><Encryption>Require explicit FTP over TLS</Encryption></Server>
</Servers></FileZilla3>`
	path := writeFileZilla(t, "sitemanager.xml", content)
	for _, mode := range []ftpclient.TLSMode{ftpclient.TLSRequired, ftpclient.TLSOff, ftpclient.TLSImplicit} {
		result, err := ParseFileZilla(path)
		if err != nil {
			t.Fatal(err)
		}
		if !result.NeedsFTPMode() {
			t.Fatal("missing batch choice")
		}
		if len(result.Entries) != 5 {
			t.Fatalf("entries = %+v", result.Entries)
		}
		result.SetDefaultFTPMode(mode)
		if result.NeedsFTPMode() {
			t.Fatal("unresolved FTP mode")
		}
		got := map[string]ftpclient.TLSMode{}
		for _, e := range result.Entries {
			got[e.Host] = e.FTPMode
		}
		if got["plain.example.com"] != mode {
			t.Errorf("default mode %q gave plain.example.com %q", mode, got["plain.example.com"])
		}
		if got["explicit.example.com"] != ftpclient.TLSRequired || got["implicit.example.com"] != ftpclient.TLSImplicit ||
			got["insecure.example.com"] != ftpclient.TLSOff || got["require.example.com"] != ftpclient.TLSRequired {
			t.Errorf("default mode %q overwrote explicit sites: %+v", mode, got)
		}
	}
}

// Fixed protocol numbers win over a conflicting <Encryption> marker: a
// downgrade to plain FTP must never undo an explicitly configured FTPS site.
func TestParseFileZillaProtocolNumbersWinOverEncryptionField(t *testing.T) {
	const content = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3 version="3.66.4"><Servers>
	<Server><Host>explicit.example.com</Host><Protocol>4</Protocol><Encryption>Use plain FTP</Encryption></Server>
	<Server><Host>implicit.example.com</Host><Protocol>3</Protocol><Encryption>Use plain FTP</Encryption></Server>
	<Server><Host>insecure.example.com</Host><Protocol>6</Protocol><Encryption>Require explicit FTP over TLS</Encryption></Server>
</Servers></FileZilla3>`
	for _, mode := range []ftpclient.TLSMode{ftpclient.TLSRequired, ftpclient.TLSOff, ftpclient.TLSImplicit} {
		result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", content))
		if err != nil {
			t.Fatal(err)
		}
		if result.NeedsFTPMode() {
			t.Fatal("fixed protocols do not need a batch choice")
		}
		result.SetDefaultFTPMode(mode)
		if result.NeedsFTPMode() {
			t.Fatal("unresolved FTP mode")
		}
		got := map[string]ftpclient.TLSMode{}
		for _, e := range result.Entries {
			got[e.Host] = e.FTPMode
		}
		if got["explicit.example.com"] != ftpclient.TLSRequired ||
			got["implicit.example.com"] != ftpclient.TLSImplicit ||
			got["insecure.example.com"] != ftpclient.TLSOff {
			t.Errorf("default mode %q let <Encryption> override fixed protocols: %+v", mode, got)
		}
	}
}

func TestParseFileZillaReadsTheKeyFileOfASite(t *testing.T) {
	const sites = `<FileZilla3 version="3.69.1" platform="windows">
	<Servers>
		<Server>
			<Host>shell.example.com</Host>
			<Port>22</Port>
			<Protocol>1</Protocol>
			<User>deploy</User>
			<Keyfile>C:\Users\me\My Keys\deploy.ppk</Keyfile>
			<Logontype>5</Logontype>
		</Server>
		<Server>
			<Host>agent.example.com</Host>
			<Port>22</Port>
			<Protocol>1</Protocol>
			<User>deploy</User>
			<Logontype>5</Logontype>
		</Server>
		<Server>
			<Host>password.example.com</Host>
			<Port>22</Port>
			<Protocol>1</Protocol>
			<User>deploy</User>
			<Keyfile>C:\Users\me\old.ppk</Keyfile>
			<Logontype>2</Logontype>
		</Server>
	</Servers>
</FileZilla3>`
	result, err := ParseFileZilla(writeFileZilla(t, "sitemanager.xml", sites))
	if err != nil {
		t.Fatal(err)
	}
	want := []*SSHSettings{
		{IdentityFiles: []string{`C:\Users\me\My Keys\deploy.ppk`}},
		{Auth: "agent"},
		nil, // the site asks for a password, so its old key is not used
	}
	if len(result.Entries) != len(want) {
		t.Fatalf("entries = %+v", result.Entries)
	}
	for index, entry := range result.Entries {
		if !reflect.DeepEqual(entry.SSHSettings, want[index]) {
			t.Errorf("%s: settings = %+v, want %+v", entry.Host, entry.SSHSettings, want[index])
		}
	}
}

func TestParseFileZillaReadsRecentServersFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recentservers.xml")
	const text = `<?xml version="1.0" encoding="UTF-8"?>
<FileZilla3>
	<RecentServers>
		<Server>
			<Host>ftp.example.com</Host>
			<Port>21</Port>
			<Protocol>0</Protocol>
			<User>demo</User>
			<Logontype>1</Logontype>
		</Server>
	</RecentServers>
</FileZilla3>
`
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ParseFileZilla(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v, want the one recent server", result.Entries)
	}
}
