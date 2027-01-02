package sshconfig

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func loadText(t *testing.T, content string) (*Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if content != "\x00missing" {
		writeTestConfig(t, path, content)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return config, path
}

func saved(t *testing.T, config *Config, path string) string {
	t.Helper()
	if err := config.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func str(value string) *string  { return &value }
func port(value uint16) *uint16 { return &value }

func TestDocumentRoundTripKeepsEveryByte(t *testing.T) {
	for _, input := range []string{
		"", "\n", "Host a\n", "Host a", "Host a\r\n  User x\r\n", "a\r\nb\nc\r\n", "\r\n\r\n", "# only\n\n\n", "x\r", "tab\tindent\n\tUser y\n",
	} {
		if got := string(newDoc("p", []byte(input), true, 0o600).bytes()); got != input {
			t.Errorf("round trip of %q = %q", input, got)
		}
	}
}

func FuzzDocumentRoundTrip(f *testing.F) {
	for _, seed := range []string{"", "Host a\n  HostName b\n", "a\r\nb\nc", "\r\r\n\n\r"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if got := newDoc("p", data, true, 0o600).bytes(); !bytes.Equal(got, data) {
			t.Fatalf("round trip of %q = %q", data, got)
		}
	})
}

func TestApplyCreatesFenceBeforeGeneralBlocksAndKeepsTheRest(t *testing.T) {
	config, path := loadText(t, `# my hosts
Host mine
    HostName mine.example   # keep me
    User me

# defaults for everything
Host *
    ServerAliveInterval 30
`)
	if err := config.Apply(Edit{Alias: "web", HostName: str("10.0.0.5"), User: str("deploy"), Port: port(2200)}); err != nil {
		t.Fatal(err)
	}
	want := `# my hosts
Host mine
    HostName mine.example   # keep me
    User me

` + managedBegin + `
Host web
    HostName 10.0.0.5
    User deploy
    Port 2200
` + managedEnd + `

# defaults for everything
Host *
    ServerAliveInterval 30
`
	if got := saved(t, config, path); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	host, ok := config.Host("WEB")
	if !ok || host.HostName != "10.0.0.5" || host.User != "deploy" || host.Port != 2200 {
		t.Fatalf("evaluated host = %+v, %v", host, ok)
	}
}

func TestApplyAppendsToTheFenceAndRemoveTidiesUp(t *testing.T) {
	config, path := loadText(t, "Host mine\n    HostName mine.example\n")
	for _, alias := range []string{"one", "two"} {
		if err := config.Apply(Edit{Alias: alias, HostName: str(alias + ".example")}); err != nil {
			t.Fatal(err)
		}
	}
	got := saved(t, config, path)
	want := "Host mine\n    HostName mine.example\n\n" + managedBegin + "\nHost one\n    HostName one.example\n\nHost two\n    HostName two.example\n" + managedEnd + "\n"
	if got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	for _, alias := range []string{"two", "one"} {
		removed, err := config.Remove(alias)
		if err != nil || !removed {
			t.Fatalf("Remove(%s) = %v, %v", alias, removed, err)
		}
	}
	if got := saved(t, config, path); got != "Host mine\n    HostName mine.example\n" {
		t.Fatalf("after removing everything, file = %q", got)
	}
}

func TestApplyEditsOnlyWhatTheUserWroteInPlace(t *testing.T) {
	config, path := loadText(t, `Host prod
  HostName old.example # was here
  User   root
  Port=22
  IdentityFile ~/.ssh/id_prod

Host other
    HostName other.example
`)
	err := config.Apply(Edit{Alias: "prod", HostName: str("new.example"), User: str(""), Port: port(2222), ProxyJump: str("bastion")})
	if err != nil {
		t.Fatal(err)
	}
	want := `Host prod
  HostName new.example # was here
  Port=2222
  IdentityFile ~/.ssh/id_prod
  ProxyJump bastion

Host other
    HostName other.example
`
	if got := saved(t, config, path); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
}

func TestApplyClearsEveryOccurrenceOfDirective(t *testing.T) {
	config, path := loadText(t, `Host web
    HostName 10.0.0.1
    User alice
    Port 2200
    user bob
    IdentityFile ~/.ssh/id_web

Host other
    User keep

Host web
    User carol
    Port 2222
`)
	if err := config.Apply(Edit{Alias: "web", User: str(""), Port: port(0)}); err != nil {
		t.Fatal(err)
	}
	want := `Host web
    HostName 10.0.0.1
    IdentityFile ~/.ssh/id_web

Host other
    User keep

Host web
`
	if got := saved(t, config, path); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	host, ok := config.Host("web")
	if !ok || host.User != "" || host.Port != 0 {
		t.Fatalf("host = %+v, %v; want empty User and Port 0", host, ok)
	}
	other, ok := config.Host("other")
	if !ok || other.User != "keep" {
		t.Fatalf("other = %+v, %v; want User keep", other, ok)
	}
}

func TestSharedBlocksAreNeverEdited(t *testing.T) {
	config, path := loadText(t, "Host a b\n    HostName shared.example\n")
	if got := config.Ownership("a"); got != Shared {
		t.Fatalf("Ownership = %v", got)
	}
	if err := config.Apply(Edit{Alias: "a", User: str("x")}); !errors.Is(err, ErrShared) {
		t.Fatalf("Apply = %v, want ErrShared", err)
	}
	if err := config.Rename("a", "c"); !errors.Is(err, ErrShared) {
		t.Fatalf("Rename = %v, want ErrShared", err)
	}
	if config.Changed() {
		t.Fatal("a refused edit left changes behind")
	}
	if _, err := config.Remove("a"); err != nil {
		t.Fatalf("Remove of a name that has no block of its own = %v", err)
	}
	_ = path
}

func TestRemoveRefusesUserBlocks(t *testing.T) {
	config, _ := loadText(t, "Host mine\n    HostName mine.example\n")
	if removed, err := config.Remove("mine"); removed || !errors.Is(err, ErrNotManaged) {
		t.Fatalf("Remove = %v, %v", removed, err)
	}
	if config.Changed() {
		t.Fatal("a refused removal left changes behind")
	}
}

func TestRenameKeepsTheBlock(t *testing.T) {
	config, path := loadText(t, "Host old # note\n    HostName h.example\nHost taken\n")
	if err := config.Rename("old", "taken"); !errors.Is(err, ErrExists) {
		t.Fatalf("Rename onto an existing host = %v", err)
	}
	if err := config.Rename("old", "new"); err != nil {
		t.Fatal(err)
	}
	if got := saved(t, config, path); got != "Host new # note\n    HostName h.example\nHost taken\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestRenameKeepsAllDedicatedBlocks(t *testing.T) {
	config, path := loadText(t, "Host old\n HostName server.example\nHost old\n User deploy\n Port 2222\n")
	if err := config.Rename("old", "new"); err != nil {
		t.Fatal(err)
	}
	check := func(config *Config) {
		t.Helper()
		host, ok := config.Host("new")
		if !ok || host.HostName != "server.example" || host.User != "deploy" || host.Port != 2222 {
			t.Errorf("evaluated host = %+v, %v", host, ok)
		}
		if host, ok := config.Host("old"); ok {
			t.Errorf("old alias remains: %+v", host)
		}
	}
	check(config)
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	check(reloaded)
}

func loadCrossFileRename(t *testing.T) (*Config, map[string]string) {
	t.Helper()
	directory := canonicalPath(t.TempDir())
	includedDir := filepath.Join(directory, "config.d")
	if err := os.Mkdir(includedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(directory, "config")
	included := filepath.Join(includedDir, "work.conf")
	before := map[string]string{
		root:     "Include config.d/work.conf\r\nHost old # keep\r\n  HostName server.example\r\n",
		included: "Host old\n\tUser deploy\n\tPort 2222\n",
	}
	for path, content := range before {
		writeTestConfig(t, path, content)
	}
	config, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Rename("old", "new"); err != nil {
		t.Fatal(err)
	}
	return config, before
}

func checkCrossFileRenameUnchanged(t *testing.T, config *Config, before map[string]string) {
	t.Helper()
	for path, want := range before {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v; want %q", path, data, err, want)
		}
		if got := string(config.docs[path].raw); got != want {
			t.Errorf("loaded bytes for %s = %q, want %q", path, got, want)
		}
		matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".ssh-config-*.tmp"))
		if err != nil || len(matches) != 0 {
			t.Errorf("temporary files remain beside %s: %v, %v", path, matches, err)
		}
	}
	if !config.Changed() {
		t.Error("failed save discarded the edits")
	}
}

func TestRenameAcrossFilesStagesBeforeReplacing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	config, before := loadCrossFileRename(t)
	directory := filepath.Join(filepath.Dir(config.Path()), "config.d")
	t.Cleanup(func() { os.Chmod(directory, 0o700) })
	if err := os.Chmod(directory, 0o500); err != nil {
		t.Skipf("cannot make directory read-only: %v", err)
	}
	probe, err := os.CreateTemp(directory, ".probe-*")
	if err == nil {
		probe.Close()
		os.Remove(probe.Name())
		t.Skip("cannot make directory read-only on this filesystem")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if err := config.Save(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Save = %v, want permission error", err)
	}
	checkCrossFileRenameUnchanged(t, config, before)
}

func TestRenameAcrossFilesRollsBackFailedReplacement(t *testing.T) {
	config, before := loadCrossFileRename(t)
	failure := errors.New("injected replacement failure")
	replacements := 0
	err := config.save(func(from, to string) error {
		replacements++
		if replacements == 2 {
			data, err := os.ReadFile(config.Path())
			want := strings.Replace(before[config.Path()], "Host old", "Host new", 1)
			if err != nil || string(data) != want {
				t.Fatalf("first replacement = %q, %v; want %q", data, err, want)
			}
			return failure
		}
		return os.Rename(from, to)
	})
	if !errors.Is(err, failure) || replacements != 2 {
		t.Fatalf("Save = %v after %d replacements, want injected failure after two", err, replacements)
	}
	checkCrossFileRenameUnchanged(t, config, before)
	if err := config.Save(); err != nil {
		t.Fatalf("retry Save: %v", err)
	}
	for path, content := range before {
		data, err := os.ReadFile(path)
		want := strings.Replace(content, "Host old", "Host new", 1)
		if err != nil || string(data) != want {
			t.Errorf("retry %s = %q, %v; want %q", path, data, err, want)
		}
		backup, err := os.ReadFile(path + backupSuffix)
		if err != nil || string(backup) != content {
			t.Errorf("backup of %s = %q, %v; want %q", path, backup, err, content)
		}
	}
}

func TestSaveCreatesMissingFileAndDirectoryPrivately(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".ssh", "config")
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Apply(Edit{Alias: "web", HostName: str("web.example")}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	want := managedBegin + "\nHost web\n    HostName web.example\n" + managedEnd + "\n"
	if data, _ := os.ReadFile(path); string(data) != want {
		t.Fatalf("file = %q", data)
	}
	if runtime.GOOS != "windows" {
		for target, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != mode {
				t.Fatalf("%s mode = %v, %v; want %v", target, info.Mode().Perm(), err, mode)
			}
		}
	}
	if _, err := os.Stat(path + backupSuffix); err == nil {
		t.Fatal("a backup was made of a file that did not exist")
	}
}

func TestSaveKeepsModeBackupAndRefusesChangedFile(t *testing.T) {
	config, path := loadText(t, "Host a\n    HostName a.example\n")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Apply(Edit{Alias: "a", User: str("u")}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("Host a\n    HostName edited-meanwhile.example\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(); !errors.Is(err, ErrChanged) {
		t.Fatalf("Save over a changed file = %v, want ErrChanged", err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "edited-meanwhile") {
		t.Fatalf("the other change was lost: %q", data)
	}

	config, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Apply(Edit{Alias: "a", User: str("u")}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + backupSuffix)
	if err != nil || !strings.Contains(string(backup), "edited-meanwhile") {
		t.Fatalf("backup = %q, %v", backup, err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
			t.Fatalf("mode = %v", info.Mode().Perm())
		}
	}
}

func TestSaveWritesThroughASymlinkAndKeepsIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	directory := t.TempDir()
	target := filepath.Join(directory, "dotfiles", "ssh_config")
	link := filepath.Join(directory, "config")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestConfig(t, target, "Host a\n    HostName a.example\n")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	config, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Apply(Edit{Alias: "a", User: str("u")}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v, %v", info, err)
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), "User u") {
		t.Fatalf("target = %q", data)
	}
}

func TestEditsReachIncludedFilesAndKeepCRLF(t *testing.T) {
	directory := t.TempDir()
	root := filepath.Join(directory, "config")
	included := filepath.Join(directory, "work.conf")
	writeTestConfig(t, root, "Include work.conf\r\nHost *\r\n    User fallback\r\n")
	writeTestConfig(t, included, "Host work\r\n    HostName work.example\r\n")
	config, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Ownership("work"); got != Own {
		t.Fatalf("Ownership = %v", got)
	}
	if err := config.Apply(Edit{Alias: "work", Port: port(2200)}); err != nil {
		t.Fatal(err)
	}
	if err := config.Apply(Edit{Alias: "new", HostName: str("new.example")}); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(included); string(data) != "Host work\r\n    HostName work.example\r\n    Port 2200\r\n" {
		t.Fatalf("included file = %q", data)
	}
	data, _ := os.ReadFile(root)
	if strings.Contains(strings.ReplaceAll(string(data), "\r\n", ""), "\n") || !strings.Contains(string(data), managedBegin+"\r\nHost new\r\n") {
		t.Fatalf("root file = %q", data)
	}
}

func TestDamagedFenceRefusesToWrite(t *testing.T) {
	config, _ := loadText(t, managedBegin+"\nHost a\n    HostName a.example\n")
	if err := config.Apply(Edit{Alias: "b", HostName: str("b.example")}); !errors.Is(err, ErrMarkers) {
		t.Fatalf("Apply = %v, want ErrMarkers", err)
	}
}

func TestBlocksNextToTheFenceStayApart(t *testing.T) {
	config, path := loadText(t, "Host before\n    HostName before.example\n")
	for _, alias := range []string{"inside"} {
		if err := config.Apply(Edit{Alias: alias, HostName: str("in.example")}); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.Apply(Edit{Alias: "before", User: str("b")}); err != nil {
		t.Fatal(err)
	}
	got := saved(t, config, path)
	want := "Host before\n    HostName before.example\n    User b\n\n" + managedBegin + "\nHost inside\n    HostName in.example\n" + managedEnd + "\n"
	if got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
}

func TestValuesAreQuotedWhenNeeded(t *testing.T) {
	config, path := loadText(t, "Host a\n    HostName a.example\n")
	if err := config.Apply(Edit{Alias: "a", User: str(`my user`)}); err != nil {
		t.Fatal(err)
	}
	if got := saved(t, config, path); !strings.Contains(got, `User "my user"`) {
		t.Fatalf("file = %q", got)
	}
	host, _ := config.Host("a")
	if host.User != "my user" {
		t.Fatalf("user read back = %q", host.User)
	}
	if err := config.Apply(Edit{Alias: "a", User: str("bad%u")}); err == nil {
		t.Fatal("a value with a token was written")
	}
}

// A # inside a value is part of it, so an edit replaces all of it, and a comment
// right where the value goes stays a comment.
func TestEditsReplaceAValueHoldingAHash(t *testing.T) {
	config, path := loadText(t, "Host box\n    User ops#2\nHost team\n    User ops#2 # shared\nHost spare\n    User # todo\n")
	for _, alias := range []string{"box", "team", "spare"} {
		if err := config.Apply(Edit{Alias: alias, User: str("deploy")}); err != nil {
			t.Fatal(err)
		}
	}
	want := "Host box\n    User deploy\nHost team\n    User deploy # shared\nHost spare\n    User deploy # todo\n"
	if got := saved(t, config, path); got != want {
		t.Fatalf("file =\n%s\nwant\n%s", got, want)
	}
	for _, alias := range []string{"box", "team", "spare"} {
		if host, _ := config.Host(alias); host.User != "deploy" {
			t.Errorf("%s user read back = %q", alias, host.User)
		}
	}
}

func TestAliasForAndValidAlias(t *testing.T) {
	for label, want := range map[string]string{
		"web":          "web",
		"生产 DB":        "生产-DB",
		"  a  b  ":     "a-b",
		"a*b?c":        "a-b-c",
		"-lead":        "lead",
		"!!!":          "",
		"":             "",
		"user@host:22": "user@host:22",
	} {
		if got := AliasFor(label); got != want {
			t.Errorf("AliasFor(%q) = %q, want %q", label, got, want)
		}
		if want != "" && !ValidAlias(want) {
			t.Errorf("ValidAlias(%q) = false", want)
		}
	}
}

func TestFormatJumps(t *testing.T) {
	got := FormatJumps([]JumpHost{{Host: "bastion"}, {Host: "::1", User: "u", Port: 2200}, {Host: "h", Port: 22}})
	if got != "bastion,u@[::1]:2200,h:22" {
		t.Fatalf("FormatJumps = %q", got)
	}
	parsed, err := parseProxyJump(got)
	if err != nil || len(parsed) != 3 || parsed[1] != (JumpHost{Host: "::1", User: "u", Port: 2200}) {
		t.Fatalf("parse back = %+v, %v", parsed, err)
	}
}

func TestParseProxyJumpSSHURI(t *testing.T) {
	got, err := parseProxyJump("ssh://alice@bastion:2222,ssh://jump,ssh://first.last%40corp@[2001:db8::1]:22,bob@plain")
	want := []JumpHost{
		{Host: "bastion", User: "alice", Port: 2222},
		{Host: "jump"},
		{Host: "2001:db8::1", User: "first.last@corp", Port: 22},
		{Host: "plain", User: "bob"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("parseProxyJump = %+v, %v; want %+v", got, err, want)
	}
	if _, err := parseProxyJump("ssh://bad%zz@host"); err == nil {
		t.Fatal("a malformed escape in the user was accepted")
	}
}

func TestApplyProxyJumpSSHURIPercentEncodedUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	jump := "ssh://first.last%40corp@bastion:2222"
	if err := config.Apply(Edit{Alias: "corp", HostName: str("app.internal"), ProxyJump: str(jump)}); err != nil {
		t.Fatalf("Apply create: %v", err)
	}
	updated := "ssh://jane%20doe@[2001:db8::1]:22"
	if err := config.Apply(Edit{Alias: "corp", ProxyJump: str(updated)}); err != nil {
		t.Fatalf("Apply update: %v", err)
	}
	hosts := config.Result().Hosts
	want := []JumpHost{{Host: "2001:db8::1", User: "jane doe", Port: 22}}
	if len(hosts) != 1 || !reflect.DeepEqual(hosts[0].ProxyJump, want) {
		t.Fatalf("reloaded ProxyJump = %+v, want %+v", hosts, want)
	}
	for _, rejected := range []string{
		"ssh://%r@bastion",
		"ssh://first.last%40corp@bastion-%h",
		"ssh://foo%25h@bastion",
		"ssh://%24%28id%29@bastion",
		"ssh://%60id%60@bastion",
	} {
		if err := config.Apply(Edit{Alias: "corp", ProxyJump: str(rejected)}); err == nil {
			t.Errorf("Apply(%q) unexpectedly succeeded", rejected)
		}
	}
}

// Adding a host must never change what the others in the file evaluate to, whatever
// the file looks like.
func FuzzApplyLeavesOtherHostsAlone(f *testing.F) {
	for _, seed := range []string{
		"", "Host a\n  HostName b\n", "Match all\n  User x\nHost *\n  Port 1\n", "Host a b\r\n  User u\r\n",
		managedBegin + "\nHost a\n" + managedEnd + "\n", "Host *\n", "# c\nHost x*\n  User y",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Skip()
		}
		config, err := Load(path)
		if err != nil {
			t.Skip()
		}
		before := config.Result().Hosts
		if err := config.Apply(Edit{Alias: "zz-new-host", HostName: str("zz.example"), User: str("zz")}); err != nil {
			return
		}
		after := config.Result().Hosts
		byAlias := map[string]Host{}
		for _, host := range after {
			byAlias[strings.ToLower(host.Alias)] = host
		}
		for _, host := range before {
			if got := byAlias[strings.ToLower(host.Alias)]; !reflect.DeepEqual(got, host) {
				t.Fatalf("host %q changed from %+v to %+v\nfile:\n%s", host.Alias, host, got, content)
			}
		}
		if _, ok := byAlias["zz-new-host"]; !ok {
			t.Fatalf("the new host is missing\nfile:\n%s", content)
		}
	})
}

func TestSaveStagesEveryIncludeBeforeReplacingConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this test requires Unix directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	includeDir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(includeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	includePath := filepath.Join(includeDir, "included")
	main := "Host same\n    User first\nHost *\n    Include subdir/included\n"
	included := "Host same\n    User second\n"
	writeTestConfig(t, path, main)
	writeTestConfig(t, includePath, included)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Apply(Edit{Alias: "same", User: str("")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(includeDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(includeDir, 0o700) })
	if probe, err := os.CreateTemp(includeDir, ".probe-"); err == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		t.Skip("the test user can write to a read-only directory")
	}
	if err := cfg.Save(); err == nil {
		t.Fatal("Save succeeded with an unwritable Include directory")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != main {
		t.Fatalf("main config changed on failure: %q, %v", got, err)
	}
	if got, err := os.ReadFile(includePath); err != nil || string(got) != included {
		t.Fatalf("Include changed on failure: %q, %v", got, err)
	}
	if !cfg.Changed() {
		t.Fatal("Save lost pending edits after failure")
	}
	if err := os.Chmod(includeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, includePath} {
		if got, err := os.ReadFile(name); err != nil || strings.Contains(string(got), "User ") {
			t.Fatalf("%s kept its User directive after retry: %q, %v", name, got, err)
		}
	}
}
