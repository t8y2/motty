package sessionimport

import (
	"archive/zip"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func write(t testing.TB, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func utf16le(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := []byte{0xff, 0xfe}
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

func TestPuTTYRegistryExportReadsEverySSHSession(t *testing.T) {
	reg := "Windows Registry Editor Version 5.00\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\Prod%20Web]\r\n" +
		"\"HostName\"=\"web.example.com\"\r\n\"PortNumber\"=dword:000008ae\r\n\"Protocol\"=\"ssh\"\r\n\"UserName\"=\"deploy\"\r\n" +
		"\"PublicKeyFile\"=\"C:\\\\keys\\\\prod.ppk\"\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\Serial]\r\n\"HostName\"=\"\"\r\n\"Protocol\"=\"serial\"\r\n\"SerialLine\"=\"COM7\"\r\n\"SerialSpeed\"=dword:0001c200\r\n\"SerialDataBits\"=dword:00000007\r\n\"SerialParity\"=dword:00000002\r\n\"SerialStopHalfbits\"=dword:00000004\r\n\"SerialFlowControl\"=dword:00000002\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\SshHostKeys]\r\n\"rsa2@22:x\"=\"0x1\"\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\Default%20Settings]\r\n\"HostName\"=\"\"\r\n\"Protocol\"=\"ssh\"\r\n\r\n" +
		"[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\user@db.example.com]\r\n\"HostName\"=\"root@db.example.com\"\r\n\"Protocol\"=\"ssh\"\r\n"
	dir := t.TempDir()
	for name, data := range map[string][]byte{"utf16.reg": utf16le(reg), "utf8.reg": []byte(reg)} {
		result, err := ParsePuTTY(write(t, dir, name, data))
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Entries) != 3 {
			t.Fatalf("%s: entries = %+v warnings %v", name, result.Entries, result.Warnings)
		}
		prod := result.Entries[0]
		if prod.Name != "Prod Web" || prod.Host != "web.example.com" || prod.Port != 2222 || prod.User != "deploy" {
			t.Errorf("%s: prod = %+v", name, prod)
		}
		if want := (&SSHSettings{IdentityFiles: []string{`C:\keys\prod.ppk`}}); !reflect.DeepEqual(prod.SSHSettings, want) {
			t.Errorf("%s: prod settings = %+v, want %+v", name, prod.SSHSettings, want)
		}
		if console := result.Entries[1]; console.Protocol != Serial || console.Host != "COM7" || console.Line != "115200 7E2" || console.Flow != "rtscts" {
			t.Errorf("%s: serial = %+v", name, console)
		}
		if db := result.Entries[2]; db.Host != "db.example.com" || db.User != "root" {
			t.Errorf("%s: db = %+v: a user@host address is split", name, db)
		}
		if result.Skipped != 0 || result.Keys != 0 {
			t.Errorf("%s: skipped %d keys %d", name, result.Skipped, result.Keys)
		}
		if len(result.Warnings) != 0 {
			t.Errorf("%s: warnings = %q, want none", name, result.Warnings)
		}
	}
}

func TestPuTTYRegistryExportLeavesOutTheDefaultSettings(t *testing.T) {
	const sessions = `[HKEY_CURRENT_USER\Software\SimonTatham\PuTTY\Sessions\`
	const web = sessions + "web]\r\n\"HostName\"=\"web.example.com\"\r\n\"Protocol\"=\"ssh\"\r\n"
	const serial = sessions + "console]\r\n\"Protocol\"=\"serial\"\r\n\"SerialLine\"=\"COM3\"\r\n"
	for _, test := range []struct {
		name, values string
	}{
		{"empty host", "\"HostName\"=\"\"\r\n\"Protocol\"=\"ssh\"\r\n"},
		{"network host", "\"HostName\"=\"db.example.com\"\r\n\"Protocol\"=\"ssh\"\r\n"},
		{"proxy", "\"HostName\"=\"\"\r\n\"Protocol\"=\"ssh\"\r\n\"ProxyMethod\"=dword:00000005\r\n"},
		{"default serial line", "\"HostName\"=\"\"\r\n\"Protocol\"=\"serial\"\r\n\"SerialLine\"=\"COM1\"\r\n"},
		{"custom serial line", "\"HostName\"=\"\"\r\n\"Protocol\"=\"serial\"\r\n\"SerialLine\"=\"COM3\"\r\n"},
		{"serial with stale host", "\"HostName\"=\"db.example.com\"\r\n\"Protocol\"=\"serial\"\r\n\"SerialLine\"=\"COM1\"\r\n"},
		{"raw", "\"HostName\"=\"\"\r\n\"Protocol\"=\"raw\"\r\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := "Windows Registry Editor Version 5.00\r\n\r\n" + sessions +
				"Default%20Settings]\r\n" + test.values + "\r\n" + web + "\r\n" + serial
			result, err := ParsePuTTY(write(t, t.TempDir(), "putty.reg", []byte(reg)))
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Entries) != 2 || result.Skipped != 0 || len(result.Warnings) != 0 {
				t.Fatalf("entries %+v skipped %d warnings %q, want only web and console", result.Entries, result.Skipped, result.Warnings)
			}
			if host := result.Entries[0]; host.Name != "web" || host.Host != "web.example.com" || host.Protocol != SSH {
				t.Errorf("web = %+v", host)
			}
			if host := result.Entries[1]; host.Name != "console" || host.Host != "COM3" || host.Protocol != Serial {
				t.Errorf("console = %+v", host)
			}
		})
	}
}

func TestPuTTYKeyAndProxy(t *testing.T) {
	dir := t.TempDir()
	local := []string{"localhost", "127.0.0.0/8", "::1"}
	const session = "HostName=db.example.com\nProtocol=ssh\nProxyHost=proxy.example.com\nProxyPort=1080\nProxyUsername=me\nProxyPassword=secret\n"
	for _, test := range []struct {
		name, session string
		want          *SSHSettings
		warnings      int
	}{
		{"none", session + "ProxyMethod=0\nPublicKeyFile=\n", nil, 0},
		{"key", session + "ProxyMethod=0\nPublicKeyFile=/home/me/id.ppk\n", &SSHSettings{IdentityFiles: []string{"/home/me/id.ppk"}}, 0},
		{"socks5", session + "ProxyMethod=2\n", &SSHSettings{Proxy: &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1080", User: "me", Bypass: local}}, 0},
		{"long proxy username", session + "ProxyMethod=2\nProxyUsername=" + strings.Repeat("é", 128) + "\n",
			&SSHSettings{Proxy: &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1080", Bypass: local}}, 1},
		{"max proxy username", session + "ProxyMethod=3\nProxyUsername=" + strings.Repeat("a", 255) + "\n",
			&SSHSettings{Proxy: &OutboundProxy{Kind: ProxyHTTPConnect, Address: "proxy.example.com:1080", User: strings.Repeat("a", 255), Bypass: local}}, 0},
		{"http and key", session + "ProxyMethod=3\nPublicKeyFile=/home/me/id.ppk\n", &SSHSettings{
			IdentityFiles: []string{"/home/me/id.ppk"},
			Proxy:         &OutboundProxy{Kind: ProxyHTTPConnect, Address: "proxy.example.com:1080", User: "me", Bypass: local},
		}, 0},
		{"local command", session + "ProxyMethod=5\nPublicKeyFile=/home/me/id.ppk\n", &SSHSettings{IdentityFiles: []string{"/home/me/id.ppk"}}, 1},
		{"no proxy address", "HostName=db.example.com\nProtocol=ssh\nProxyMethod=2\nProxyHost=\n", nil, 1},
	} {
		result, err := ParsePuTTY(write(t, dir, test.name, []byte(test.session)))
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s: %+v %v", test.name, result, err)
		}
		if got := result.Entries[0].SSHSettings; !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: settings = %+v, want %+v", test.name, got, test.want)
		}
		if len(result.Warnings) != test.warnings {
			t.Errorf("%s: warnings = %q, want %d", test.name, result.Warnings, test.warnings)
		}
	}
}

func TestPuTTYProxyExclusions(t *testing.T) {
	dir := t.TempDir()
	local := []string{"localhost", "127.0.0.0/8", "::1"}
	for index, test := range []struct {
		host, settings string
		direct         bool
		bypass         []string
		warnings       int
	}{
		// PuTTY never uses the proxy for this computer unless it is told to.
		{"127.0.0.1", "", true, nil, 0},
		{"127.0.0.1", "ProxyLocalhost=0", true, nil, 0},
		{"localhost", "ProxyLocalhost=0", true, nil, 0},
		{"::1", "", true, nil, 0},
		{"127.0.0.1", "ProxyLocalhost=1", false, nil, 0},
		{"db.example.com", "ProxyLocalhost=1", false, nil, 0},
		{"127.0.0.1", "ProxyLocalhost=1\nProxyExcludeList=127.*", true, nil, 0},
		// A session that never reaches its proxy loses nothing by its kind.
		{"127.0.0.1", "ProxyMethod=5", true, nil, 0},
		{"db.example.com", "ProxyExcludeList=DB.example.com", true, nil, 0},
		{"db.example.com", "ProxyExcludeList=10.*, *.example.com", true, nil, 0},
		{"192.168.88.7", "ProxyExcludeList=192.168.88.*,*.example.com", true, nil, 0},
		{"db.example.com", "ProxyExcludeList=db*", true, nil, 0},
		{"db.example.com", "ProxyExcludeList=*", true, nil, 0},
		// PuTTY compares only as much of the host as the rule is long.
		{"10.0.0.12", "ProxyExcludeList=10.0.0.1", true, nil, 0},
		{"db.example.com", "ProxyExcludeList=192.168.88.*,10.*, *.example.org intranet", false,
			append(slices.Clone(local), "192.168.88.0/24", "10.0.0.0/8", "*.example.org", "intranet"), 0},
		{"db.example.com", "ProxyExcludeList=web*,*prod,192.168.1*,10.*", false, append(slices.Clone(local), "10.0.0.0/8"), 1},
		{"db.example.com", "ProxyExcludeList=.example.com", false, local, 1},
		// A rule truncated to empty must not bypass every host or enter the bypass list.
		{"db.example.com", "ProxyExcludeList=::1", false, local, 0},
		{"db.example.com", "ProxyExcludeList=[::1]", false, local, 0},
		// In Motty *.example.com would be example.com as well.
		{"example.com", "ProxyExcludeList=*.example.com", false, local, 1},
		{"db.example.com", "ProxyDNS=0", false, local, 1},
		{"db.example.com", "ProxyDNS=0\nProxyLocalhost=1", false, nil, 0},
		{"db.example.com", "ProxyDNS=0\nProxyLocalhost=1\nProxyExcludeList=10.*", false, []string{"10.0.0.0/8"}, 1},
		{"192.0.2.1", "ProxyDNS=0", false, local, 0},
		{"db.example.com", "ProxyExcludeList=10.*\nProxyDNS=1", false, append(slices.Clone(local), "10.0.0.0/8"), 0},
		{"db.example.com", "ProxyExcludeList=10.*\nProxyDNS=0", false, append(slices.Clone(local), "10.0.0.0/8"), 1},
		{"db.example.com", "ProxyExcludeList=" + strings.Repeat("10.0.0.1,", 60), false,
			append(slices.Clone(local), slices.Repeat([]string{"10.0.0.1"}, 47)...), 1},
	} {
		session := "HostName=" + test.host + "\nProtocol=ssh\nProxyMethod=2\nProxyHost=proxy.example.com\nProxyPort=1080\n" + test.settings + "\n"
		result, err := ParsePuTTY(write(t, dir, fmt.Sprint(index), []byte(session)))
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s %s: %+v %v", test.host, test.settings, result, err)
		}
		want := &SSHSettings{Proxy: &OutboundProxy{Kind: ProxySOCKS5, Address: "proxy.example.com:1080", Bypass: test.bypass}}
		if test.direct {
			want.Proxy = &OutboundProxy{Kind: ProxyDirect}
		}
		if got := result.Entries[0].SSHSettings; !reflect.DeepEqual(got, want) {
			t.Errorf("%s %s: proxy = %+v, want %+v", test.host, test.settings, got.Proxy, want.Proxy)
		}
		if len(result.Warnings) != test.warnings {
			t.Errorf("%s %s: warnings = %q, want %d", test.host, test.settings, result.Warnings, test.warnings)
		}
	}
}

func TestPuTTYProxyExclusionWarningSkipsEmptyRules(t *testing.T) {
	const session = "HostName=db.example.com\nProtocol=ssh\nProxyMethod=2\nProxyHost=proxy.example.com\n" +
		"ProxyExcludeList=::1,web*,[::1],*prod,::1\n"
	result, err := ParsePuTTY(write(t, t.TempDir(), "session", []byte(session)))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	want := []string{"session: session: proxy exclusions not imported: web*, *prod"}
	if !reflect.DeepEqual(result.Warnings, want) {
		t.Errorf("warnings = %q, want %q", result.Warnings, want)
	}
}

func TestPuTTYUnixSessionFile(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "My%20Server", []byte("Present=1\nHostName=10.0.0.5\nPortNumber=22\nProtocol=ssh\nUserName=me\n"))
	result, err := ParsePuTTY(path)
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "My Server" || got.Host != "10.0.0.5" || got.Port != 22 || got.User != "me" {
		t.Fatalf("entry = %+v", got)
	}
	if _, err := ParsePuTTY(write(t, dir, "notes.txt", []byte("hello"))); err == nil {
		t.Fatal("an unrelated file was accepted")
	}
}

// PuTTY escapes the bytes of a session name, and on a Chinese Windows those are
// GBK: %D6%D0%CE%C4 is 中文. A Unix PuTTY writes the same name in UTF-8.
func TestPuTTYSessionNameInTheSystemCodePage(t *testing.T) {
	dir := t.TempDir()
	key := func(name string) string {
		return "[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\" + name + "]\r\n\"HostName\"=\"10.0.0.5\"\r\n\"Protocol\"=\"ssh\"\r\n\r\n"
	}
	export := "Windows Registry Editor Version 5.00\r\n\r\n" + key("%D6%D0%CE%C4%20web") + key("%E4%B8%AD%E6%96%87%20web")
	result, err := ParsePuTTY(write(t, dir, "putty.reg", utf16le(export)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("entries = %#v", result.Entries)
	}
	for _, entry := range result.Entries {
		if entry.Name != "中文 web" {
			t.Errorf("registry name = %q, want %q", entry.Name, "中文 web")
		}
	}

	result, err = ParsePuTTY(write(t, dir, "%D6%D0%CE%C4", []byte("HostName=10.0.0.5\nProtocol=ssh\n")))
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Name != "中文" {
		t.Fatalf("file: %#v, %v", result.Entries, err)
	}
}

// PuTTY takes the part before the last '@' of the address as the login even when
// the session also saves an auto-login name, and does so for Telnet too.
func TestPuTTYAddressUserWinsOverUserName(t *testing.T) {
	dir := t.TempDir()
	for _, test := range []struct {
		name, session, host, user string
	}{
		{"both", "HostName=root@db.example.com\nProtocol=ssh\nUserName=deploy\n", "db.example.com", "root"},
		{"nested", "HostName=me@corp@gate.example.com\nProtocol=ssh\nUserName=deploy\n", "gate.example.com", "me@corp"},
		{"telnet", "HostName=admin@switch.example.com\nProtocol=telnet\n", "switch.example.com", ""},
	} {
		result, err := ParsePuTTY(write(t, dir, test.name, []byte(test.session)))
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s: %+v %v", test.name, result, err)
		}
		if got := result.Entries[0]; got.Host != test.host || got.User != test.user {
			t.Errorf("%s: host %q user %q, want %q and %q", test.name, got.Host, got.User, test.host, test.user)
		}
	}
}

// PuTTY on Unix names a session file after the session with no extension, and
// keeps a '.' as it is (make_session_filename in unix/storage.c).
func TestPuTTYUnixSessionFileKeepsTheDotsOfItsName(t *testing.T) {
	dir := t.TempDir()
	for file, want := range map[string]string{
		"web.example.com":    "web.example.com",
		"10.0.0.5":           "10.0.0.5",
		"Prod%20db.internal": "Prod db.internal",
	} {
		result, err := ParsePuTTY(write(t, dir, file, []byte("HostName=10.0.0.5\nProtocol=ssh\n")))
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s: %+v %v", file, result, err)
		}
		if got := result.Entries[0].Name; got != want {
			t.Errorf("session file %s read as %q, want %q", file, got, want)
		}
	}
}

const xshellSession = "[CONNECTION]\r\nHost=192.168.1.20\r\nPort=2200\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=admin\r\nPassword=ENCRYPTED\r\nUserKey=mykey\r\n"

func TestXshellSessionFilesAndArchives(t *testing.T) {
	dir := t.TempDir()
	result, err := ParseXshell(write(t, dir, "router.xsh", utf16le(xshellSession)))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "router" || got.Host != "192.168.1.20" || got.Port != 2200 || got.User != "admin" || result.Keys != 1 {
		t.Fatalf("entry = %+v keys %d", got, result.Keys)
	}

	archive := filepath.Join(dir, "export.xts")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, body := range map[string]string{
		"Servers/Prod/web.xsh":  strings.Replace(xshellSession, "192.168.1.20", "web.example.com", 1),
		"Servers\\Lab\\tel.xsh": "[CONNECTION]\r\nHost=lab\r\nProtocol=TELNET\r\n",
		"readme.txt":            "ignore me",
	} {
		member, _ := writer.Create(name)
		member.Write(utf16le(body))
	}
	writer.Close()
	file.Close()
	result, err = ParseXshell(archive)
	if err != nil || len(result.Entries) != 2 || result.Skipped != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["web"]; got.Group != "Servers/Prod" || got.Host != "web.example.com" || got.Protocol != SSH {
		t.Fatalf("entry = %+v", got)
	}
	if got := byName["tel"]; got.Group != "Servers/Lab" || got.Host != "lab" || got.Protocol != Telnet {
		t.Fatalf("Telnet entry = %+v", got)
	}
	if _, err := ParseXshell(write(t, dir, "bad.xsh", []byte("nothing"))); err == nil {
		t.Fatal("a file with no [CONNECTION] was accepted")
	}
}

// A Sessions folder is read all the way down: every .xsh under it becomes a
// host and each subfolder becomes a group, so a tree the user organised in
// Xshell survives the import. Non-.xsh files in the tree are ignored.
func TestXshellFolderRecursesAndKeepsGroups(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"root.xsh":        "[CONNECTION]\r\nHost=root.example.test\r\nProtocol=SSH\r\n",
		"目录A/a.xsh":       "[CONNECTION]\r\nHost=a.example.test\r\nProtocol=SSH\r\n",
		"目录A/子目录B/b1.xsh": "[CONNECTION]\r\nHost=b1.example.test\r\nProtocol=SSH\r\n",
		"目录A/子目录B/b2.xsh": "[CONNECTION]\r\nHost=b2.example.test\r\nProtocol=TELNET\r\n",
		"目录A/notes.txt":   "ignore me",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := ParseXshell(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 4 {
		t.Fatalf("entries = %+v, warnings %v", result.Entries, result.Warnings)
	}
	groups := map[string]string{}
	for _, entry := range result.Entries {
		groups[entry.Name] = entry.Group
	}
	for name, group := range map[string]string{
		"root": "", "a": "目录A", "b1": "目录A/子目录B", "b2": "目录A/子目录B",
	} {
		if groups[name] != group {
			t.Fatalf("%s group = %q, want %q (all %v)", name, groups[name], group, groups)
		}
	}
	if _, err := ParseXshell(t.TempDir()); err == nil {
		t.Fatal("a folder with no .xsh files was accepted")
	}
}

// Xshell keeps a session's description in [CONNECTION] Description, with line
// breaks and backslashes escaped inside the value. The fixed label in
// [SessionInfo] or [Information] is not the session's notes.
func TestXshellDescriptionBecomesNotesWithLineBreaks(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"ssh.xsh": "[SessionInfo]\r\nVersion=7.1\r\nDescription=Xshell session file\r\n" +
			"[Information]\r\nDescription=Xshell Session Profile\r\n" +
			"[CONNECTION]\r\nHost=10.0.0.1\r\nPort=22\r\nProtocol=SSH\r\n" +
			`Description=登录账号：root\r\n登录密码：p@ss\nC:\\Users\\admin\q` + "\r\n",
		"rdp.xsh": "[SessionInfo]\r\nDescription=Xshell session file\r\n" +
			"[CONNECTION]\r\nHost=10.0.0.2\r\nProtocol=RDP\r\nDescription=第一行\\n第二行\r\n",
		"telnet.xsh": "[SessionInfo]\r\nDescription=Xshell session file\r\n" +
			"[CONNECTION]\r\nHost=10.0.0.3\r\nProtocol=TELNET\r\nDescription=one\\r\\ntwo\r\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), utf16le(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := ParseXshell(root)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	want := map[string]string{
		"ssh":    "登录账号：root\n登录密码：p@ss\nC:\\Users\\admin\\q",
		"rdp":    "第一行\n第二行",
		"telnet": "one\ntwo",
	}
	for name, notes := range want {
		if got := byName[name].Notes; got != notes {
			t.Errorf("%s notes = %q, want %q", name, got, notes)
		}
	}
}

// An RDP session saved in an Xshell Sessions folder is a host Motty can open,
// so it must come through the folder import like an SSH or Telnet one instead of
// being counted as skipped. Its saved port is kept, and a session that names
// none falls back to RDP's default 3389.
func TestXshellFolderImportsRDPSessions(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"desktop.xsh": "[SessionInfo]\r\nVersion=7.1\r\nDescription=Xshell session file\r\n" +
			"[CONNECTION]\r\nHost=10.1.1.1\r\nPort=53389\r\nProtocol=RDP\r\n" +
			"[CONNECTION:AUTHENTICATION]\r\nUserName=Administrator\r\nPassword=ENCRYPTED\r\n",
		"default-port.xsh": "[CONNECTION]\r\nHost=win.example.test\r\nProtocol=RDP\r\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), utf16le(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := ParseXshell(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 || result.Skipped != 0 {
		t.Fatalf("entries = %+v, skipped = %d", result.Entries, result.Skipped)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["desktop"]; got.Protocol != RDP || got.Host != "10.1.1.1" || got.Port != 53389 || got.User != "Administrator" {
		t.Fatalf("RDP entry = %+v", got)
	}
	if got := byName["default-port"]; got.Protocol != RDP || got.Port != 3389 {
		t.Fatalf("RDP entry without a port = %+v", got)
	}
}

func TestXshellArchiveReadsLegacyChineseMemberNames(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "sessions.xts")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for _, entry := range []struct {
		name   string
		legacy bool
	}{
		{"Xshell/NAS存储/管理主机.xsh", true},
		{"Xshell/云服务器/生产.xsh", false},
	} {
		name := entry.name
		if entry.legacy {
			encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(name))
			if err != nil {
				t.Fatal(err)
			}
			name = string(encoded)
		}
		member, err := writer.CreateHeader(&zip.FileHeader{Name: name, NonUTF8: entry.legacy})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(utf16le(xshellSession)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := ParseXshell(archive)
	if err != nil || len(result.Entries) != 2 {
		t.Fatalf("entries = %+v, err = %v", result.Entries, err)
	}
	groups := map[string]string{}
	for _, entry := range result.Entries {
		groups[entry.Name] = entry.Group
	}
	if groups["管理主机"] != "Xshell/NAS存储" || groups["生产"] != "Xshell/云服务器" {
		t.Fatalf("imported names and folders = %q", groups)
	}
}

func TestMobaXtermSessionsKeepFoldersAndSkipOtherProtocols(t *testing.T) {
	text := "[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\nLocal box=#109#0%127.0.0.1%22%me%%-1%-1%%%22%%0%0%0%%%-1%0%0%0%%1080%%0%0%1%%0%%%%%0%_Std_Colors_0_%80%24%0%1%-1%<None>%%0%0%-1%-1#0# #-1\r\n" +
		"[Bookmarks_1]\r\nSubRep=Clients\\Acme\r\nImgNum=41\r\nWeb=#109#0%web.acme.test%2222%root%%-1%-1%%\r\nWindows=#91#4%10.1.1.1%3389%Administrator%\r\nFiles=#98#7%ftp.acme.test%21%u%\r\n"
	dir := t.TempDir()
	result, err := ParseMobaXterm(write(t, dir, "s.mxtsessions", []byte(text)))
	if err != nil || len(result.Entries) != 3 || result.Skipped != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "Local box" || got.Host != "127.0.0.1" || got.Port != 22 || got.User != "me" || got.Group != "" {
		t.Fatalf("first = %+v", got)
	}
	if got := result.Entries[1]; got.Name != "Web" || got.Group != "Clients/Acme" || got.Host != "web.acme.test" || got.Port != 2222 || got.User != "root" {
		t.Fatalf("second = %+v", got)
	}
	if _, err := ParseMobaXterm(write(t, dir, "x.txt", []byte("[Other]\na=b"))); err == nil {
		t.Fatal("a file with no [Bookmarks] was accepted")
	}
}

func TestMobaXtermReadsRemoteDesktopAndVNCSessions(t *testing.T) {
	text := "[Bookmarks]\r\nSubRep=Office\r\nImgNum=41\r\n" +
		"Windows= #91#4%10.1.1.1%3390%CORP\\alice%0%0%0%0%-1%0%0%-1%%%%%0%0%%-1%%-1%-1%0%-1%0%-1#MobaFont%10%0%0%-1%15#0# #-1\r\n" +
		"Screen= #128#5%10.1.1.2%5901%-1%0%%%%%0%0%%0%-1%%0#MobaFont%10%0%0%-1%15#0# #-1\r\n" +
		"Browser= #313#11%https://example.test%443%-1%0#MobaFont%10#0# #-1\r\n"
	result, err := ParseMobaXterm(write(t, t.TempDir(), "s.mxtsessions", []byte(text)))
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Protocol: RDP, Name: "Windows", Group: "Office", Host: "10.1.1.1", Port: 3390, User: `CORP\alice`, Source: "s.mxtsessions"},
		{Protocol: VNC, Name: "Screen", Group: "Office", Host: "10.1.1.2", Port: 5901, Source: "s.mxtsessions"},
	}
	if !reflect.DeepEqual(result.Entries, want) || result.Skipped != 1 {
		t.Fatalf("entries = %+v, skipped %d; want %+v, skipped 1", result.Entries, result.Skipped, want)
	}
}

func TestMobaXtermUndoesItsEscapes(t *testing.T) {
	text := "[Bookmarks]\r\nSubRep=R__PIPE__D\\Lab\r\nImgNum=42\r\n" +
		"web__DIEZE__1__PTVIRG__ __DBLQUO__new__DBLQUO__=#109#0%web.example.test%22%me__PERCENT__corp%%-1%-1%%\r\n"
	result, err := ParseMobaXterm(write(t, t.TempDir(), "s.mxtsessions", []byte(text)))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != `web#1; "new"` || got.Group != "R|D/Lab" || got.User != "me%corp" {
		t.Fatalf("name = %q, group = %q, user = %q", got.Name, got.Group, got.User)
	}
}

// MobaXterm writes a username taken from its saved credentials as "[name]".
// The brackets are MobaXterm's notation, not part of the login.
func TestMobaXtermUsernameDropsSavedCredentialBrackets(t *testing.T) {
	text := "[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\n" +
		"Board=#109#0%10.10.82.114%22%[petalinux]%%-1%-1%%\r\n" +
		"Typed=#109#0%10.10.82.113%22%petalinux%%-1%-1%%\r\n" +
		"Half=#109#0%10.10.82.115%22%[petalinux%%-1%-1%%\r\n"
	result, err := ParseMobaXterm(write(t, t.TempDir(), "s.mxtsessions", []byte(text)))
	if err != nil || len(result.Entries) != 3 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0].User; got != "petalinux" {
		t.Fatalf("saved-credential username = %q, want the name inside the brackets", got)
	}
	if got := result.Entries[1].User; got != "petalinux" {
		t.Fatalf("typed username = %q, want it unchanged", got)
	}
	if got := result.Entries[2].User; got != "[petalinux" {
		t.Fatalf("username with one bracket = %q, want it unchanged", got)
	}
}

func TestMobaXtermChineseEncoding(t *testing.T) {
	text := "[Bookmarks]\r\nSubRep=客户\\生产\r\n中文主机=#109#0%web.example.test%22%root%\r\n"
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string][]byte{
		"gb18030.mxtsessions": legacy,
		"utf8.mxtsessions":    []byte(text),
		"utf16.mxtsessions":   utf16le(text),
	} {
		path := write(t, t.TempDir(), name, contents)
		result, err := ParseMobaXterm(path)
		if name == "utf8.mxtsessions" && errors.Is(err, ErrAmbiguousMobaEncoding) {
			result, err = ParseMobaXtermWithEncoding(path, MobaUTF8)
		}
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%s: entries=%d err=%v", name, len(result.Entries), err)
		}
		if got := result.Entries[0]; got.Name != "中文主机" || got.Group != "客户/生产" {
			t.Fatalf("%s: name=%q group=%q", name, got.Name, got.Group)
		}
	}
}

// The visible import path must read a BOM-less .xsh a Chinese Windows writes
// as GB18030: its host and user arrive as Chinese, not as dropped bytes
// (issue #332).
func TestParseXshellReadsBOMLessGB18030Sessions(t *testing.T) {
	text := "[CONNECTION]\r\nHost=生产主机.example\r\nPort=22\r\nProtocol=SSH\r\n[CONNECTION:AUTHENTICATION]\r\nUserName=管理员\r\n"
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	result, err := ParseXshell(write(t, t.TempDir(), "中文会话.xsh", legacy))
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "中文会话" || got.Host != "生产主机.example" || got.User != "管理员" {
		t.Fatalf("entry = %+v", got)
	}
}

func TestMobaXtermMalformedLegacyEncodingDoesNotDropBytes(t *testing.T) {
	path := write(t, t.TempDir(), "broken.mxtsessions", append([]byte("[Bookmarks]\n"), []byte{'x', 0x81, '=', '#', '1', '#', '0', '%', 'h', '%', '2', '2', '%', 'u', '%', '\n'}...))
	if _, err := ParseMobaXterm(path); err == nil {
		t.Fatal("invalid legacy bytes were accepted and silently dropped")
	}
}

func TestMobaXtermAmbiguousGB18030CanBeSelectedExplicitly(t *testing.T) {
	text := "[Bookmarks]\n隆=#109#0%host.example.test%22%root%\n"
	legacy, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	if err != nil || !utf8.Valid(legacy) {
		t.Fatal("fixture must be ambiguous but valid UTF-8")
	}
	path := write(t, t.TempDir(), "ambiguous.mxtsessions", legacy)
	if _, err := ParseMobaXterm(path); !errors.Is(err, ErrAmbiguousMobaEncoding) {
		t.Fatalf("default import did not pause for ambiguous text: %v", err)
	}
	plain := write(t, t.TempDir(), "plain.mxtsessions", []byte("[Bookmarks]\nWeb=#109#0%web.example.test%22%root%\n"))
	if result, err := Parse(MobaXterm, []string{plain, path}); !errors.Is(err, ErrAmbiguousMobaEncoding) || len(result.Entries) != 0 {
		t.Fatalf("mixed import committed files before resolving encoding: entries=%d err=%v", len(result.Entries), err)
	}
	result, err := ParseWithOptions(MobaXterm, []string{path}, ParseOptions{MobaEncoding: MobaGB18030})
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Name != "隆" {
		t.Fatalf("explicit GB18030 did not recover the Chinese name: entries=%d err=%v", len(result.Entries), err)
	}
	result, err = ParseWithOptions(MobaXterm, []string{path}, ParseOptions{MobaEncoding: MobaUTF8})
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Name != "¡" {
		t.Fatalf("explicit UTF-8 was ignored: entries=%d err=%v", len(result.Entries), err)
	}
}

func TestMobaXtermRejectsDamagedUTF16(t *testing.T) {
	valid := utf16le("[Bookmarks]\nName=#109#0%host.example.test%22%root%\n")
	for name, damaged := range map[string][]byte{
		"odd byte":           append(append([]byte(nil), valid...), 0xaa),
		"unpaired surrogate": append(append([]byte(nil), valid...), 0x00, 0xd8),
		"isolated low":       append(append([]byte(nil), valid...), 0x00, 0xdc),
	} {
		if _, err := ParseMobaXterm(write(t, t.TempDir(), name+".mxtsessions", damaged)); err == nil {
			t.Fatalf("%s was silently accepted", name)
		}
	}
}

func TestWindTermSessionsFileKeepsGroupsAndSkipsOtherProtocols(t *testing.T) {
	text := `[
	{"session.group": "00-admin>01-infini", "session.icon": "linux", "session.label": "Web", "session.port": 2222, "session.protocol": "SSH", "session.target": "web.example.com", "session.uuid": "a"},
	{"session.label": "Box", "session.protocol": "SSH", "session.target": "root@10.0.0.9", "session.identityFile": "C:\\k", "session.autoExecution": "10.0.0.9"},
	{"session.label": "Tel", "session.protocol": "Telnet", "session.target": "10.0.0.10"},
	{"session.label": "Serial", "session.protocol": "Serial"}
	]`
	dir := t.TempDir()
	result, err := ParseWindTerm(write(t, dir, "user.sessions", []byte(text)))
	if err != nil || len(result.Entries) != 3 || result.Skipped != 1 || result.Keys != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "Web" || got.Group != "00-admin/01-infini" || got.Host != "web.example.com" || got.Port != 2222 {
		t.Fatalf("first = %+v", got)
	}
	if got := result.Entries[1]; got.Host != "10.0.0.9" || got.User != "root" || got.Command != "10.0.0.9" || got.SSHSettings == nil || !slices.Equal(got.SSHSettings.IdentityFiles, []string{`C:\k`}) {
		t.Fatalf("second = %+v", got)
	}
	if _, err := ParseWindTerm(write(t, dir, "x.json", []byte(`{"a":1}`))); err == nil {
		t.Fatal("an object was accepted as a session list")
	}
}

func TestElectermBookmarksKeepTheirFoldersAndSkipOtherKinds(t *testing.T) {
	const export = `{
	"bookmarkGroups": [
		{"id": "default", "title": "default", "bookmarkIds": ["free"], "bookmarkGroupIds": ["clients"]},
		{"id": "clients", "title": "Clients", "bookmarkIds": [], "bookmarkGroupIds": ["acme"]},
		{"id": "acme", "title": "Acme", "bookmarkIds": ["web"], "bookmarkGroupIds": ["prod"]},
		{"id": "prod", "title": "Prod", "bookmarkIds": ["db", "tel"], "bookmarkGroupIds": []},
		{"id": "ring-a", "title": "RingA", "bookmarkIds": ["box"], "bookmarkGroupIds": ["ring-b"]},
		{"id": "ring-b", "title": "RingB", "bookmarkIds": [], "bookmarkGroupIds": ["ring-a"]},
		{"id": "", "title": "nameless", "bookmarkIds": [], "bookmarkGroupIds": []}
	],
	"bookmarks": [
		{"id": "web", "title": "Web", "host": "web.acme.test", "port": "2222", "username": "root", "type": "ssh", "authType": "password", "password": "hunter2"},
		{"id": "db", "title": "", "host": "db.acme.test", "username": "deploy", "authType": "privateKey", "privateKey": "-----BEGIN KEY-----"},
		{"id": "tel", "title": "Switch", "host": "sw.lab", "port": 23, "type": "telnet", "username": "admin"},
		{"id": "box", "title": "Box", "host": "box.lab", "passphrase": "open sesame"},
		{"id": "free", "title": "Free", "host": "free.lab"},
		{"id": "bad", "title": "Bad", "host": "has space", "password": "never imported or counted"},
		{"id": "desk", "title": "Desktop", "host": "win.lab", "port": 3389, "type": "rdp"}
	]
}`
	dir := t.TempDir()
	result, err := Parse(Electerm, []string{write(t, dir, "bookmarks-2026-10-26.json", []byte(export))})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 5 || result.Skipped != 1 || result.Keys != 1 || result.PlainSecrets != 3 {
		t.Fatalf("%+v", result)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["Web"]; got.Group != "Clients/Acme" || got.Host != "web.acme.test" || got.Port != 2222 || got.User != "root" {
		t.Fatalf("web = %+v", got)
	}
	if byName["Web"].Password != "hunter2" || byName["db.acme.test"].Password != "" || byName["Switch"].Password != "" {
		t.Fatal("only password-authenticated SSH sessions may carry login passwords")
	}
	// A bookmark with no title of its own is named after its address.
	if got := byName["db.acme.test"]; got.Group != "Clients/Acme/Prod" || got.User != "deploy" {
		t.Fatalf("db = %+v", got)
	}
	if got := byName["Switch"]; got.Protocol != Telnet || got.Port != 23 || got.User != "" || got.Group != "Clients/Acme/Prod" {
		t.Fatalf("telnet = %+v", got)
	}
	// Two groups that each sit in the other do not make a folder that runs on for
	// ever.
	if got := byName["Box"]; got.Group != "RingB/RingA" || got.Port != 0 || got.Protocol != SSH {
		t.Fatalf("box = %+v", got)
	}
	// Electerm's own "default" group holds what was never filed; it is not a folder.
	if got := byName["Free"]; got.Group != "" {
		t.Fatalf("free = %+v", got)
	}

	for _, notAnExport := range []string{`[{"id": "web"}]`, `{}`, `not json`} {
		if _, err := ParseElecterm(write(t, dir, "other.json", []byte(notAnExport))); err == nil {
			t.Fatalf("%s was accepted as an export", notAnExport)
		}
	}
	_, err = ParseElecterm(write(t, dir, "array.json", []byte(`[{"id": "web"}]`)))
	if err == nil || !strings.Contains(err.Error(), "JSON array") {
		t.Fatalf("an array export was refused with %v", err)
	}
}

func TestElectermGroupNestingIsBoundedAndKeepsTheInnermostFolders(t *testing.T) {
	const levels = 5000
	groups := make([]string, 0, levels)
	for level := range levels {
		members, children := `""`, `""`
		if level == levels-1 {
			members = `"deep"`
		} else {
			children = fmt.Sprintf(`"g%d"`, level+1)
		}
		groups = append(groups, fmt.Sprintf(`{"id": "g%d", "title": "G%d", "bookmarkIds": [%s], "bookmarkGroupIds": [%s]}`,
			level, level, members, children))
	}
	export := `{"bookmarkGroups": [` + strings.Join(groups, ",") + `], "bookmarks": [{"id": "deep", "title": "Deep", "host": "deep.lab"}]}`
	result, err := Parse(Electerm, []string{write(t, t.TempDir(), "deep.json", []byte(export))})
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%v %+v", err, result)
	}
	folders := strings.Split(result.Entries[0].Group, "/")
	if len(folders) != maxGroupDepth || folders[len(folders)-1] != fmt.Sprintf("G%d", levels-1) {
		t.Fatalf("%d folders, last %q", len(folders), folders[len(folders)-1])
	}
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "shortened") {
		t.Fatalf("warnings = %q", result.Warnings)
	}
}

func TestNetcattyHostsExportKeepsGroupsAndSkipsWhatItCannotConnect(t *testing.T) {
	const header = "Groups,Label,Tags,Notes,Hostname/IP,Protocol,Port,Username,Password,KeyPath,Passphrase,Proxy,ProxyJump,LocalShell,SshInputCompatibility\r\n"
	export := "\uFEFF" + header +
		"Project/Prod,\"Web, primary\",\"prod,web\",\"two\nlines\",web.example.com,ssh,2222,deploy,hunter2,,,,,,true\r\n" +
		"Project/Prod,DB,,,10.0.0.5,ssh,22,admin,,~/.ssh/id_ed25519,open sesame,,,,true\r\n" +
		"/Lab//Nested/,v6,,,[2001:db8::1],ssh,22,root,,,,,,,true\r\n" +
		",Switch,,,sw.lab,telnet,2323,admin,,,,,,,\r\n" +
		",Shell,,,localhost,local,22,me,,,,,,/bin/zsh,\r\n" +
		",'=cmd,,,box.lab,ssh,22,'-dash,,,,,,,true\r\n" +
		",Bad,,,has space,ssh,22,x,topsecret,,,,,,true\r\n" +
		",,,,,ssh,22,x,,,,,,,true\r\n"
	dir := t.TempDir()
	result, err := Parse(Netcatty, []string{write(t, dir, "hosts_export_2026-10-31.csv", []byte(export))})
	if err != nil {
		t.Fatal(err)
	}
	// The local shell is skipped; "has space" is rejected and its password is not
	// counted; the row with no address is silently ignored.
	if len(result.Entries) != 5 || result.Skipped != 1 || result.Keys != 1 || result.PlainSecrets != 2 {
		t.Fatalf("%+v", result)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["Web, primary"]; got.Group != "Project/Prod" || got.Host != "web.example.com" || got.Port != 2222 || got.User != "deploy" {
		t.Fatalf("web = %+v", got)
	}
	if byName["Web, primary"].Password != "hunter2" || byName["DB"].Password != "" || byName["Switch"].Password != "" {
		t.Fatal("only SSH rows without a key may carry login passwords")
	}
	if got := byName["DB"]; got.Group != "Project/Prod" || got.Host != "10.0.0.5" || got.User != "admin" {
		t.Fatalf("db = %+v", got)
	}
	if got := byName["v6"]; got.Group != "Lab/Nested" || got.Host != "2001:db8::1" {
		t.Fatalf("v6 = %+v", got)
	}
	if got := byName["Switch"]; got.Protocol != Telnet || got.Port != 2323 || got.User != "" || got.Group != "" {
		t.Fatalf("telnet = %+v", got)
	}
	// Netcatty puts a quote before a cell a spreadsheet would run as a formula.
	if got := byName["=cmd"]; got.User != "-dash" {
		t.Fatalf("guarded = %+v", got)
	}

	for _, notAnExport := range []string{"", "Name,Port\r\nweb,22\r\n"} {
		if _, err := ParseNetcatty(write(t, dir, "other.csv", []byte(notAnExport))); err == nil {
			t.Fatalf("%q was accepted as an export", notAnExport)
		}
	}
}

func TestPlaintextPasswordsStayWithTheirOwnEntriesAcrossFiles(t *testing.T) {
	dir := t.TempDir()
	first := write(t, dir, "first.csv", []byte("Hostname/IP,Protocol,Username,Password\nweb.example.test,ssh,root,first\n"))
	second := write(t, dir, "second.csv", []byte("Hostname/IP,Protocol,Username,Password\ndb.example.test,ssh,admin,'=second\n"))
	result, err := Parse(Netcatty, []string{first, second})
	if err != nil || len(result.Entries) != 2 {
		t.Fatalf("entries=%d err=%v", len(result.Entries), err)
	}
	if result.Entries[0].Password != "first" || result.Entries[1].Password != "=second" {
		t.Fatal("password candidates were lost or changed across files")
	}
	if strings.Contains(strings.Join(result.Warnings, "\n"), "first") || strings.Contains(strings.Join(result.Warnings, "\n"), "second") {
		t.Fatal("secret appeared in import warning")
	}
}

func TestAnEntryWithNoUsableAddressIsWarnedAbout(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "s.mxtsessions", []byte("[Bookmarks]\nBad=#109#0%has space%22%u%\nAlso=#109#0%%22%u%\n"))
	result, err := ParseMobaXterm(path)
	if err != nil || len(result.Entries) != 0 || len(result.Warnings) != 2 {
		t.Fatalf("%+v %v", result, err)
	}
}

func TestParseJoinsFilesAndReportsOnlyWhenNothingWasRead(t *testing.T) {
	dir := t.TempDir()
	good := write(t, dir, "a.xsh", []byte(xshellSession))
	bad := write(t, dir, "b.xsh", []byte("nothing"))
	result, err := Parse(Xshell, []string{good, bad})
	if err != nil || len(result.Entries) != 1 || len(result.Warnings) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err := Parse(Xshell, []string{bad}); err == nil {
		t.Fatal("no entries and a failure must be an error")
	}
	if _, err := Parse(Xshell, nil); err == nil {
		t.Fatal("no files must be an error")
	}
	if _, err := Parse(PuTTY, []string{filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("a missing file must be an error")
	}
}

func TestNamesAreMadeSafeToShow(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "s.mxtsessions", []byte("[Bookmarks]\nA\x1b[2Jb=#109#0%h.example%22%u%\n"))
	result, _ := ParseMobaXterm(path)
	if len(result.Entries) != 1 || strings.ContainsAny(result.Entries[0].Name, "\x1b") {
		t.Fatalf("%+v", result.Entries)
	}
}

func TestBastionXshellSessionIgnoresPlaceholderKeysAndAcceptsSSH2(t *testing.T) {
	const bastion = "[CONNECTION]\r\nHost=127.0.0.1\r\nPort=63871\r\nProtocol=SSH\r\n" +
		"[CONNECTION:AUTHENTICATION]\r\nUserName=root\r\nPassword=ENCRYPTED\r\nUserKey=fake_rsa\r\n" +
		"[CONNECTION:SSH]\r\nCipherList=aes128-cbc,aes192-cbc,aes256-cbc\r\n"
	dir := t.TempDir()
	result, err := ParseXshell(write(t, dir, "tunnel.xsh", []byte(bastion)))
	if err != nil || len(result.Entries) != 1 || result.Keys != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	got := result.Entries[0]
	if got.Host != "127.0.0.1" || got.Port != 63871 || got.User != "root" || got.Protocol != SSH {
		t.Fatalf("entry = %+v", got)
	}
	if !IsLoopbackHost(got.Host) || !IsPlaceholderKey("fake_rsa") || IsPlaceholderKey("mykey") {
		t.Fatalf("loopback/placeholder helpers: host %v fake %v real %v", IsLoopbackHost(got.Host), IsPlaceholderKey("fake_rsa"), IsPlaceholderKey("mykey"))
	}

	ssh2 := strings.Replace(bastion, "Protocol=SSH", "Protocol=SSH2", 1)
	result, err = ParseXshell(write(t, dir, "ssh2.xsh", []byte(ssh2)))
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Protocol != SSH {
		t.Fatalf("SSH2 synonym: %+v %v", result, err)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "LocalHost"} {
		if !IsLoopbackHost(host) {
			t.Fatalf("%q should be loopback", host)
		}
	}
	if IsLoopbackHost("example.com") || IsLoopbackHost("192.168.1.1") {
		t.Fatal("remote hosts must not look like loopback")
	}
}

func FuzzParsers(f *testing.F) {
	f.Add([]byte(xshellSession))
	f.Add([]byte("[Bookmarks]\nA=#109#0%h%22%u%\n"))
	f.Add([]byte("Windows Registry Editor Version 5.00\n\n[HKEY_CURRENT_USER\\Software\\SimonTatham\\PuTTY\\Sessions\\x]\n\"HostName\"=\"h\"\n"))
	f.Add(utf16le(xshellSession))
	f.Add([]byte(`[{"session.label":"a","session.target":"h","session.port":22,"session.protocol":"SSH"}]`))
	f.Add([]byte(`{"bookmarks":[{"id":"a","title":"t","host":"h","port":22,"type":"telnet"}],"bookmarkGroups":[{"id":"g","title":"G","bookmarkIds":["a"],"bookmarkGroupIds":["g"]}]}`))
	f.Add([]byte(`<Connections ConfVersion="2.6"><Node Name="g" Type="Container"><Node Name="a" Type="Connection" Hostname="h" Protocol="SSH2" SSHOptions="-i &quot;C:\k.ppk&quot;" /></Node></Connections>`))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(dir, "fuzz.in")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, client := range []Client{PuTTY, Xshell, MobaXterm, WindTerm, Electerm, MRemoteNG} {
			result, _ := Parse(client, []string{path})
			for _, entry := range result.Entries {
				if entry.Host == "" || entry.Port < 0 || entry.Port > 65535 || strings.ContainsAny(entry.Name+entry.Host, "\x00\x1b\n") {
					t.Fatalf("unsafe entry %+v", entry)
				}
			}
		}
	})
}

// This test covers the encoding ladder of the shared reader: a BOM-less ANSI
// export from a Chinese Windows (as Xshell writes them)
// is GB18030 and must read as Chinese, not as dropped bytes; valid UTF-8 is
// never reinterpreted; bytes that survive no decoding still drop their bad
// parts (issue #332).
func TestDecodingANSIGB18030SessionsAndStillDroppingTheRest(t *testing.T) {
	encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("Host=主机.example\r\nUser=管理员\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := decode(encoded); got != "Host=主机.example\r\nUser=管理员\r\n" {
		t.Fatalf("GB18030 text = %q", got)
	}
	if got := decode([]byte("Host=utf8 主机\r\n")); got != "Host=utf8 主机\r\n" {
		t.Fatalf("valid UTF-8 was reinterpreted: %q", got)
	}
	if got := decode(utf16le("Host=宽字符\r\n")); got != "Host=宽字符\r\n" {
		t.Fatalf("UTF-16 BOM text = %q", got)
	}
	// 0x80 is neither valid UTF-8 nor GB18030, so only the bad byte drops.
	if got := decode([]byte{'H', 0x80, 'o'}); got != "Ho" {
		t.Fatalf("undecodable bytes = %q, want \"Ho\"", got)
	}
}

const secureCRTSession = "S:\"Protocol Name\"=SSH2\r\n" +
	"S:\"Hostname\"=web.example.com\r\n" +
	"D:\"[SSH2] Port\"=00000898\r\n" +
	"S:\"Username\"=\"deploy\"\r\n" +
	"S:\"Password V2\"=03:7f59810d05b03f8e49b96e091dad49cb\r\n" +
	"D:\"Session Password Saved\"=00000001\r\n" +
	"S:\"Identity Filename V2\"=C:\\keys\\prod\r\n"

func TestSecureCRTFolderReadsSessionsWithGroupsAndLeavesPasswordsAlone(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "Sessions")
	files := map[string]string{
		"__FolderData__.ini":      "S:\"Name\"=ignored\r\n",
		"Default.ini":             "S:\"Protocol Name\"=SSH2\r\n",
		"Production/Web/prod.ini": secureCRTSession,
		"Production/db.ini": "S:\"Protocol Name\"=Telnet\r\nS:\"Hostname\"=db.example.com\r\n" +
			"D:\"[Telnet] Port\"=00000017\r\nS:\"Username\"=admin\r\n",
		"Lab/serial.ini":   "S:\"Protocol Name\"=Serial\r\nS:\"Hostname\"=COM1\r\n",
		"Lab/notes.txt":    "not a session\r\n",
		"Lab/readme.ini":   "unrelated text\r\n",
		"Lab/rdp-host.ini": "S:\"Protocol Name\"=RDP\r\nS:\"Hostname\"=desktop.example.com\r\n",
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

	result, err := ParseSecureCRT(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 {
		t.Fatalf("entries = %+v warnings %v", result.Entries, result.Warnings)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	prod := byName["prod"]
	if prod.Group != "Production/Web" || prod.Protocol != SSH || prod.Host != "web.example.com" ||
		prod.Port != 2200 || prod.User != "deploy" {
		t.Errorf("prod = %+v", prod)
	}
	if prod.Password != "" {
		t.Errorf("an encrypted SecureCRT password was taken: %q", prod.Password)
	}
	db := byName["db"]
	if db.Group != "Production" || db.Protocol != Telnet || db.Host != "db.example.com" ||
		db.Port != 23 || db.User != "" {
		t.Errorf("db = %+v", db)
	}
	if result.Keys != 1 || result.Skipped != 2 || result.PlainSecrets != 0 {
		t.Errorf("keys %d skipped %d plain %d", result.Keys, result.Skipped, result.PlainSecrets)
	}
}

// A session that signs in with a SecureCRT credential entry stores no login
// name of its own; the name lives next to Sessions, under Credentials.
func TestSecureCRTCredentialManagerFillsMissingLoginNames(t *testing.T) {
	config := filepath.Join(t.TempDir(), "Config")
	sessions := filepath.Join(config, "Sessions")
	credentials := filepath.Join(config, "Credentials")
	for _, path := range []string{sessions, credentials} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(credentials, "Ops Login.ini"): "S:\"Username\"=deploy\r\nS:\"Password V2\"=03:00\r\n",
		filepath.Join(credentials, "lower.ini"):     "S:\"Username\"=admin\r\n",
		filepath.Join(sessions, "blank.ini"): "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=a.example.test\r\n" +
			"S:\"Username\"=\r\nS:\"Credential Title\"=OPS LOGIN\r\n",
		filepath.Join(sessions, "own.ini"): "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=b.example.test\r\n" +
			"S:\"Username\"=root\r\nS:\"Credential Title\"=lower\r\n",
		filepath.Join(sessions, "unknown.ini"): "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=c.example.test\r\n" +
			"S:\"Username\"=\r\nS:\"Credential Title\"=missing\r\n",
	}
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	result, err := ParseSecureCRT(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %+v warnings %v", result.Entries, result.Warnings)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	if got := byName["blank"].User; got != "deploy" {
		t.Errorf("blank session user = %q, want the credential's login name", got)
	}
	if got := byName["own"].User; got != "root" {
		t.Errorf("a session's own login name was replaced by its credential's: %q", got)
	}
	if got := byName["unknown"].User; got != "" {
		t.Errorf("an unresolvable credential title made up a login name: %q", got)
	}
}

// Choosing the Config folder reads the credentials beside Sessions and does
// not take their files for sessions of their own.
func TestSecureCRTConfigFolderReadsCredentialsWithoutImportingThem(t *testing.T) {
	config := filepath.Join(t.TempDir(), "Config")
	for _, path := range []string{filepath.Join(config, "Sessions"), filepath.Join(config, "Credentials")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	session := "S:\"Protocol Name\"=SSH2\r\nS:\"Hostname\"=web.example.test\r\n" +
		"S:\"Credential Title\"=ops\r\n"
	credential := "S:\"Username\"=deploy\r\nS:\"Password V2\"=03:00\r\n"
	if err := os.WriteFile(filepath.Join(config, "Sessions", "web.ini"), []byte(session), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "Credentials", "ops.ini"), []byte(credential), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := ParseSecureCRT(config)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].User != "deploy" {
		t.Fatalf("entries = %+v warnings %v", result.Entries, result.Warnings)
	}
}

func TestSecureCRTChosenConfigFolderDoesNotPutSessionsInAGroup(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "Config")
	path := filepath.Join(root, "Sessions", "Clients", "web.ini")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(secureCRTSession), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Global.ini"), []byte("D:\"Single Instance\"=00000001\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ParseSecureCRT(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Group != "Clients" {
		t.Fatalf("entries = %+v", result.Entries)
	}
}

func TestSecureCRTSingleFileAndWrongFolder(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "web.ini", []byte(secureCRTSession))
	result, err := ParseSecureCRT(path)
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0]; got.Name != "web" || got.Group != "" || got.Port != 2200 {
		t.Fatalf("entry = %+v", got)
	}

	if _, err := ParseSecureCRT(write(t, dir, "other.ini", []byte("just some text\n"))); err == nil {
		t.Fatal("an unrelated .ini was accepted as a session")
	}
	empty := filepath.Join(dir, "Empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseSecureCRT(empty); err == nil {
		t.Fatal("an empty folder was accepted as a Sessions folder")
	}
}

func TestFinalShellDataFolderReadsGroupsAndLeavesPasswordsAndHistoryAlone(t *testing.T) {
	root := filepath.Join(t.TempDir(), "FinalShell")
	files := map[string]string{
		"config.json":          `{"secret_key_list":[{"id":"key1","name":"prod","key_data":"cGVt"}]}`,
		"conn/one/folder.json": `{"id":"clients","name":"Clients","parent_id":"root"}`,
		"conn/two/folder.json": `{"id":"acme","name":"Acme","parent_id":"clients"}`,
		"conn/two/prod_connect_config.json": `{"id":"h1","name":"prod","host":"prod.example.test","port":2222,` +
			`"user_name":"deploy","password":"U2FsdGVkX1+cipher","authentication_type":1,` +
			`"secret_key_id":"key1","conection_type":100,"parent_id":"acme"}`,
		"conn/top_connect_config.json": `{"id":"h2","name":"top","host":"top.example.test","port":"2200",` +
			`"user_name":"root","conection_type":100,"parent_id":"root"}`,
		"conn/desktop_connect_config.json": `{"id":"h3","name":"desktop","host":"10.1.1.1",` +
			`"conection_type":101,"parent_id":"root"}`,
		"conn/orphan_connect_config.json": `{"id":"h4","name":"orphan","host":"orphan.example.test",` +
			`"user_name":"me","conection_type":100,"parent_id":"missing"}`,
		"conn/broken_connect_config.json": `{"id":`,
		// Historical copies and deleted entries must not come back.
		"backup/conn/old_connect_config.json":   `{"id":"old","name":"old","host":"old.example.test","conection_type":100}`,
		"deleted/conn/gone_connect_config.json": `{"id":"gone","name":"gone","host":"gone.example.test","conection_type":100}`,
		"temp/conn/draft_connect_config.json":   `{"id":"draft","name":"draft","host":"draft.example.test","conection_type":100}`,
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

	result, err := Parse(FinalShell, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %+v warnings %v", result.Entries, result.Warnings)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	prod, found := byName["prod"]
	if !found || prod.Group != "Clients/Acme" || prod.Host != "prod.example.test" || prod.Port != 2222 || prod.User != "deploy" {
		t.Errorf("prod = %+v", prod)
	}
	if prod.Password != "" {
		t.Errorf("an encrypted FinalShell password was taken: %q", prod.Password)
	}
	if top := byName["top"]; top.Group != "" || top.Port != 2200 || top.User != "root" {
		t.Errorf("top = %+v", top)
	}
	if orphan := byName["orphan"]; orphan.Group != "" || orphan.Host != "orphan.example.test" {
		t.Errorf("orphan = %+v", orphan)
	}
	if _, found := byName["old"]; found {
		t.Error("a backup copy was imported")
	}
	if _, found := byName["gone"]; found {
		t.Error("a deleted session was imported")
	}
	if result.Keys != 1 || result.Skipped != 1 || result.PlainSecrets != 0 {
		t.Errorf("keys %d skipped %d plain %d", result.Keys, result.Skipped, result.PlainSecrets)
	}
	warnings := strings.Join(result.Warnings, "\n")
	if !strings.Contains(warnings, "not valid JSON") {
		t.Errorf("warnings = %q", warnings)
	}
	if !strings.Contains(warnings, "outside the chosen folder") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestFinalShellNeedsADataFolder(t *testing.T) {
	dir := t.TempDir()
	path := write(t, dir, "prod_connect_config.json", []byte(`{"id":"h1","host":"prod.example.test"}`))
	if _, err := ParseFinalShell(path); err == nil {
		t.Fatal("a single host file was accepted instead of the data folder")
	}
	empty := filepath.Join(dir, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFinalShell(empty); err == nil {
		t.Fatal("an empty folder was accepted as a FinalShell data folder")
	}
	configOnly := filepath.Join(dir, "config-only")
	if err := os.Mkdir(configOnly, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configOnly, "config.json"), []byte(`{"quick_commands":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseFinalShell(configOnly); err == nil {
		t.Fatal("a folder without host configurations was accepted")
	}
}

func TestFinalShellFolderCycleStopsAtItself(t *testing.T) {
	root := filepath.Join(t.TempDir(), "FinalShell")
	files := map[string]string{
		"conn/one/folder.json": `{"id":"a","name":"A","parent_id":"b"}`,
		"conn/two/folder.json": `{"id":"b","name":"B","parent_id":"a"}`,
		"conn/one/host_connect_config.json": `{"id":"h1","name":"host","host":"host.example.test",` +
			`"conection_type":100,"parent_id":"a"}`,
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
	result, err := ParseFinalShell(root)
	if err != nil || len(result.Entries) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if got := result.Entries[0].Group; got != "A/B" && got != "B/A" {
		t.Fatalf("group = %q", got)
	}
}

// Folder records count toward the same entry limit as hosts: a damaged folder
// full of folder.json files must not grow the group map without bound.
func TestFinalShellCountsFolderRecordsTowardTheLimit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "FinalShell")
	for index := 0; index < 6; index++ {
		dir := filepath.Join(root, "conn", fmt.Sprintf("f%d", index))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "folder.json", []byte(fmt.Sprintf(`{"id":"f%d","name":"F%d","parent_id":"root"}`, index, index)))
	}
	if err := os.MkdirAll(filepath.Join(root, "conn"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "conn"), "a_connect_config.json",
		[]byte(`{"id":"h0","name":"host","host":"h.example.test","user_name":"me","conection_type":100,"parent_id":"root"}`))

	result, err := parseFinalShellFolderWithin(root, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 {
		t.Fatalf("entries = %+v, want the one host read before the cap", result.Entries)
	}
	joined := strings.Join(result.Warnings, "\n")
	if !strings.Contains(joined, "more than 4 records") {
		t.Fatalf("warnings = %q, want the record cap warning", joined)
	}
}

// xtermStore writes an Xterminal local-store.db: the same local_store table
// its generic SQLite service creates, with one JSON payload per row.
func xtermStore(t *testing.T, path string, rows []struct{ key, payload string }) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.Exec(`CREATE TABLE local_store (
		store_key TEXT NOT NULL,
		item_id TEXT NOT NULL,
		payload TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (store_key, item_id)
	)`); err != nil {
		t.Fatal(err)
	}
	for index, row := range rows {
		if _, err := store.Exec(
			`INSERT INTO local_store(store_key, item_id, payload, updated_at, created_at) VALUES (?, ?, ?, ?, ?)`,
			row.key, fmt.Sprintf("item-%d", index), row.payload, index, index,
		); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestXterminalLocalStoreReadsConnectionsAndTheirFolders(t *testing.T) {
	groupKey := "local-user-GeneralDatabaseLocalImp-SERVER"
	serverKey := "local-user-GeneralDatabaseLocalImp-ServerDatabaseLocalImp"
	path := xtermStore(t, filepath.Join(t.TempDir(), "sqlite", "local-store.db"), []struct{ key, payload string }{
		{groupKey, `{"_id":"clients","type":"SERVER","name":"Clients","parentId":null}`},
		{groupKey, `{"_id":"acme","type":"SERVER","name":"Acme","parentId":"clients"}`},
		{groupKey, `{"_id":"prod","type":"SERVER","name":"Prod","parentId":"acme"}`},
		{groupKey, `{"_id":"ring-a","type":"SERVER","name":"RingA","parentId":"ring-b"}`},
		{groupKey, `{"_id":"ring-b","type":"SERVER","name":"RingB","parentId":"ring-a"}`},
		{serverKey, `{"_id":"h1","title":"Web","host":"web.acme.test","port":2222,"username":"deploy","groupId":"prod","authType":"password","password":"hunter2","note":"line1\nline2\nline3","connectionConfig":{"init":{"bash":"cd /srv/app"}}}`},
		{serverKey, `{"_id":"h2","host":"db.acme.test","port":"2200","username":"admin","groupId":"missing","note":{"text":"unrecognized"},"authType":"privateKey","privateKey":"-----BEGIN KEY-----"}`},
		{serverKey, `{"_id":"h3","title":"Box","host":"box.lab","groupId":"ring-a"}`},
		{serverKey, `{"_id":`},
		{"local-user-GeneralDatabaseLocalImp-rdp", `{"_id":"rdp","title":"Desktop","host":"win.lab","port":3389}`},
		{"another-user-GeneralDatabaseLocalImp-SERVER", `{"_id":"prod","type":"SERVER","name":"OtherProd","parentId":null}`},
		{"another-user-GeneralDatabaseLocalImp-ServerDatabaseLocalImp", `{"_id":"other","title":"Other","host":"other.lab","groupId":"prod"}`},
	})
	result, err := Parse(Xterminal, []string{path})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 4 || result.Keys != 1 || result.PlainSecrets != 0 {
		t.Fatalf("entries = %+v, keys %d, plain secrets %d", result.Entries, result.Keys, result.PlainSecrets)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	web := byName["Web"]
	if web.Group != "Clients/Acme/Prod" || web.Host != "web.acme.test" || web.Port != 2222 || web.User != "deploy" || web.Command != "cd /srv/app" {
		t.Fatalf("web = %+v", web)
	}
	if web.Notes != "line1\nline2\nline3" {
		t.Fatalf("web notes = %q", web.Notes)
	}
	if web.Password != "" {
		t.Fatalf("an encrypted Xterminal password was taken: %q", web.Password)
	}
	// A connection with no title is named after its address; a port stored as
	// text still reads as a port.
	if db := byName["db.acme.test"]; db.Group != "" || db.Port != 2200 || db.User != "admin" || db.Protocol != SSH || db.Notes != "" {
		t.Fatalf("db = %+v", db)
	}
	// Two folders that each sit in the other do not make a folder that runs on
	// for ever.
	if box := byName["Box"]; box.Group != "RingA/RingB" && box.Group != "RingB/RingA" {
		t.Fatalf("box = %+v", box)
	}
	// A connection saved under another local user of the same repository still
	// comes along; the RDP table is a different protocol and does not.
	if got := byName["Other"]; got.Group != "OtherProd" || got.Host != "other.lab" {
		t.Fatalf("other = %+v", got)
	}
	if _, found := byName["Desktop"]; found {
		t.Fatal("an RDP record was imported as an SSH connection")
	}
	warnings := strings.Join(result.Warnings, "\n")
	if !strings.Contains(warnings, "not valid JSON") || !strings.Contains(warnings, "without one") {
		t.Fatalf("warnings = %q", warnings)
	}
	if strings.Contains(warnings, "hunter2") || strings.Contains(warnings, "BEGIN KEY") {
		t.Fatalf("a secret appeared in an import warning: %q", warnings)
	}
}

func TestXterminalDatabaseCanBeChosenByItsDataFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "xterminal")
	path := xtermStore(t, filepath.Join(root, "sqlite", "local-store.db"), []struct{ key, payload string }{
		{"local-user-GeneralDatabaseLocalImp-ServerDatabaseLocalImp", `{"_id":"h1","title":"Web","host":"web.example.test","port":22,"username":"root"}`},
	})
	if _, err := ParseXterminal(root); err != nil {
		t.Fatalf("the sqlite folder's parent was not accepted: %v", err)
	}
	if _, err := ParseXterminal(filepath.Dir(path)); err != nil {
		t.Fatalf("the sqlite folder was not accepted: %v", err)
	}
	portable := filepath.Join(t.TempDir(), "xt_data")
	xtermStore(t, filepath.Join(portable, "userData", "sqlite", "local-store.db"), []struct{ key, payload string }{
		{"local-user-GeneralDatabaseLocalImp-ServerDatabaseLocalImp", `{"_id":"h1","title":"Web","host":"web.example.test"}`},
	})
	if result, err := ParseXterminal(portable); err != nil || len(result.Entries) != 1 {
		t.Fatalf("portable userData was not found: %+v %v", result, err)
	}
}

func TestXterminalLocalStoreNeedsItsConnections(t *testing.T) {
	dir := t.TempDir()
	if _, err := ParseXterminal(dir); err == nil {
		t.Fatal("a folder without local-store.db was accepted")
	}
	empty := xtermStore(t, filepath.Join(dir, "empty", "local-store.db"), nil)
	if _, err := ParseXterminal(empty); err == nil {
		t.Fatal("a store with no SSH connections was accepted")
	}
	plain := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(plain, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseXterminal(plain); err == nil {
		t.Fatal("a text file was accepted as the local store")
	}
}

func writeXPipeVault(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestXPipeVaultReadsSSHRDPAndVNCWithTheirFolders(t *testing.T) {
	root := filepath.Join(t.TempDir(), "vault")
	writeXPipeVault(t, root, map[string]string{
		"categories/all/category.json":     `{"uuid":"bfb0b51a-e7a3-4ce4-8878-8d4cb5828d6c","name":"All connections","parentUuid":null}`,
		"categories/default/category.json": `{"uuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40","name":"Default","parentUuid":"bfb0b51a-e7a3-4ce4-8878-8d4cb5828d6c"}`,
		"categories/clients/category.json": `{"uuid":"clients","name":"Clients","parentUuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40"}`,
		"categories/acme/category.json":    `{"uuid":"acme","name":"Acme","parentUuid":"clients"}`,
		"categories/ring-a/category.json":  `{"uuid":"ring-a","name":"RingA","parentUuid":"ring-b"}`,
		"categories/ring-b/category.json":  `{"uuid":"ring-b","name":"RingB","parentUuid":"ring-a"}`,
		// An SSH connection with its login written into the connection.
		"stores/web/entry.json": `{"uuid":"web","name":"Web","categoryUuid":"acme","tags":["prod"]}`,
		"stores/web/store.json": `{"type":"ssh","host":"web.acme.test","port":2222,"identity":{"type":"inPlace","identityStore":{"type":"localIdentity","username":"deploy","password":{"secrets":[{"name":"vault","secret":"cipher"}]},"sshIdentity":{"type":"file","file":"/home/me/.ssh/web","password":{"type":"none"}}}}}`,
		// An SSH connection whose login and key are a referenced identity.
		"stores/db/entry.json":    `{"uuid":"db","name":"DB","categoryUuid":"clients"}`,
		"stores/db/store.json":    `{"type":"ssh","host":"db.acme.test","port":22,"identity":{"type":"ref","ref":"ident"}}`,
		"stores/ident/entry.json": `{"uuid":"ident","name":"root"}`,
		"stores/ident/store.json": `{"type":"syncedIdentity","username":"root","password":{"type":"none"},"sshIdentity":{"type":"file","file":"<DATA>/keys/id_ed25519","publicKey":"ssh-ed25519 AAAA"}}`,
		// RDP and VNC are hosts Motty can open; Docker is not a host.
		"stores/desk/entry.json":   `{"uuid":"desk","name":"Windows","categoryUuid":"acme"}`,
		"stores/desk/store.json":   `{"type":"rdpSimple","host":"10.1.1.1","port":3389,"identity":{"type":"ref","ref":"ident"}}`,
		"stores/vnc/entry.json":    `{"uuid":"vnc","name":"Desktop","categoryUuid":"ring-a"}`,
		"stores/vnc/store.json":    `{"type":"vnc","host":"10.1.1.2"}`,
		"stores/docker/store.json": `{"type":"docker","host":"container"}`,
		// A default-category connection has no user folder.
		"stores/plain/entry.json": `{"uuid":"plain","name":"Plain","categoryUuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40"}`,
		"stores/plain/store.json": `{"type":"ssh","host":"plain.example.test","port":22,"identity":{"type":"inPlace","identityStore":{"sshIdentity":{"type":"file","file":"~/.ssh/plain"}}}}`,
		// A damaged or encrypted record is skipped, not fatal.
		"stores/broken/store.json": `not json`,
	})
	result, err := Parse(XPipe, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 5 || result.Keys != 1 || result.PlainSecrets != 0 {
		t.Fatalf("entries = %+v, keys %d, plain secrets %d", result.Entries, result.Keys, result.PlainSecrets)
	}
	byName := map[string]Entry{}
	for _, entry := range result.Entries {
		byName[entry.Name] = entry
	}
	web := byName["Web"]
	if web.Group != "Clients/Acme" || web.Host != "web.acme.test" || web.Port != 2222 || web.User != "deploy" || web.Protocol != SSH {
		t.Fatalf("web = %+v", web)
	}
	if web.SSHSettings == nil || !web.SSHSettings.KeepDefaultIdentities || !slices.Equal(web.SSHSettings.IdentityFiles, []string{"/home/me/.ssh/web"}) {
		t.Fatalf("web key = %+v", web.SSHSettings)
	}
	if web.Password != "" {
		t.Fatalf("an encrypted XPipe password was taken: %q", web.Password)
	}
	if db := byName["DB"]; db.Group != "Clients" || db.User != "root" || db.Protocol != SSH || db.SSHSettings != nil {
		t.Fatalf("db = %+v", db)
	}
	if desk := byName["Windows"]; desk.Group != "Clients/Acme" || desk.Protocol != RDP || desk.Port != 3389 || desk.User != "root" || desk.SSHSettings != nil {
		t.Fatalf("rdp = %+v", desk)
	}
	if vnc := byName["Desktop"]; vnc.Protocol != VNC || vnc.Host != "10.1.1.2" || vnc.Port != 0 {
		t.Fatalf("vnc = %+v", vnc)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if plain := byName["Plain"]; plain.Group != "" || plain.User != "" ||
		plain.SSHSettings == nil || !slices.Equal(plain.SSHSettings.IdentityFiles, []string{filepath.Join(home, ".ssh", "plain")}) {
		t.Fatalf("plain = %+v", plain)
	}
	if box := byName["Desktop"]; box.Group != "RingA/RingB" && box.Group != "RingB/RingA" {
		t.Fatalf("vnc group = %q", box.Group)
	}
	warnings := strings.Join(result.Warnings, "\n")
	if !strings.Contains(warnings, "not readable JSON") {
		t.Fatalf("warnings = %q", warnings)
	}
	if strings.Contains(warnings, "cipher") {
		t.Fatalf("a secret appeared in an import warning: %q", warnings)
	}
}

func TestXPipeVaultCanBeChosenByItsStorageOrDataFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "xpipe")
	storage := filepath.Join(root, "storage")
	writeXPipeVault(t, storage, map[string]string{
		"categories/default/category.json": `{"uuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40","name":"Default","parentUuid":null}`,
		"stores/web/entry.json":            `{"uuid":"web","name":"Web","categoryUuid":"97458c07-75c0-4f9d-a06e-92d8cdf67c40"}`,
		"stores/web/store.json":            `{"type":"ssh","host":"web.example.test","port":22,"identity":{"type":"inPlace","identityStore":{"username":"root"}}}`,
	})
	if result, err := ParseXPipe(storage); err != nil || len(result.Entries) != 1 {
		t.Fatalf("storage folder: %+v %v", result, err)
	}
	if result, err := ParseXPipe(root); err != nil || len(result.Entries) != 1 {
		t.Fatalf("data folder: %+v %v", result, err)
	}
}

func TestXPipeVaultNeedsItsStoresAndConnections(t *testing.T) {
	dir := t.TempDir()
	if _, err := ParseXPipe(dir); err == nil {
		t.Fatal("a folder without stores and categories was accepted")
	}
	empty := writeXPipeVault(t, filepath.Join(t.TempDir(), "empty"), map[string]string{
		"categories/default/category.json": `{"uuid":"default","name":"Default"}`,
		"stores/docker/store.json":         `{"type":"docker","host":"container"}`,
	})
	if _, err := ParseXPipe(empty); err == nil {
		t.Fatal("a vault without SSH, RDP or VNC connections was accepted")
	}
}

func TestParseMobaXtermBracketedNamesAndSectionComments(t *testing.T) {
	const text = `[Bookmarks] ; first group
SubRep=Servers
ImgNum=42
[prod] web=#109#0%10.0.0.1%22%root%%-1%-1%%
after=#109#0%10.0.0.2%22%deploy%%-1%-1%%
[Bookmarks_1] # next group
SubRep=Lab
ImgNum=42
[lab]=#109#0%10.0.0.3%22%[deploy]
`
	path := write(t, t.TempDir(), "sessions.mxtsessions", []byte(text))
	result, err := ParseMobaXterm(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ name, group, user string }{
		{"[prod] web", "Servers", "root"},
		{"after", "Servers", "deploy"},
		{"[lab]", "Lab", "deploy"},
	}
	if len(result.Entries) != len(want) {
		t.Fatalf("entries = %+v, want %d sessions", result.Entries, len(want))
	}
	for i, entry := range result.Entries {
		if entry.Name != want[i].name || entry.Group != want[i].group || entry.User != want[i].user {
			t.Errorf("entry %d = %+v, want %+v", i, entry, want[i])
		}
	}
}
