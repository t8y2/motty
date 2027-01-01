package sshconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

func TestParseFile(t *testing.T) {
	tests := []struct {
		name         string
		config       string
		setup        func(t *testing.T, directory string)
		wantHosts    []Host
		wantWarnings []WarningCode
	}{
		{
			name: "precedence multiple aliases and wildcard defaults",
			config: `
Host alpha beta
    HostName shared.example
Host a*
    User wildcard-user
    Port 2200
Host *
    User fallback-user
    Port 22
Host alpha
    HostName too-late.example
    User too-late
`,
			wantHosts: []Host{
				{Alias: "alpha", HostName: "shared.example", User: "wildcard-user", Port: 2200},
				{Alias: "beta", HostName: "shared.example", User: "fallback-user", Port: 22},
			},
		},
		{
			name: "negated wildcard",
			config: `
Host alpha beta
Host * !beta
    User selected
`,
			wantHosts: []Host{
				{Alias: "alpha", HostName: "alpha", User: "selected"},
				{Alias: "beta", HostName: "beta"},
			},
		},
		{
			name: "pure wildcards are not imported",
			config: `
Host *
    User fallback
Host prod-?
    Port 22
`,
			wantHosts: []Host{},
		},
		{
			name: "relative home include and cycle",
			config: `
Include child.conf
Include ~/shared.conf
Host root
    HostName root.example
`,
			setup: func(t *testing.T, directory string) {
				writeTestConfig(t, filepath.Join(directory, "child.conf"), `
Host included
    User child-user
Include config
`)
				writeTestConfig(t, filepath.Join(directory, "shared.conf"), `
Host home
    HostName home.example
`)
			},
			wantHosts: []Host{
				{Alias: "included", HostName: "included", User: "child-user"},
				{Alias: "home", HostName: "home.example"},
				{Alias: "root", HostName: "root.example"},
			},
			wantWarnings: []WarningCode{WarningIncludeCycle},
		},
		{
			name: "global lines after an include stay global",
			config: `
Include extra.conf
User global-user
Port 2201
Host myserver
    HostName 10.0.0.1
`,
			setup: func(t *testing.T, directory string) {
				writeTestConfig(t, filepath.Join(directory, "extra.conf"), `
Host orb
    HostName 127.0.0.1
`)
			},
			wantHosts: []Host{
				{Alias: "orb", HostName: "127.0.0.1", User: "global-user", Port: 2201},
				{Alias: "myserver", HostName: "10.0.0.1", User: "global-user", Port: 2201},
			},
		},
		{
			name: "match at the end of an include ends with it",
			config: `
Include extra.conf
User global-user
Host myserver
    HostName 10.0.0.1
`,
			setup: func(t *testing.T, directory string) {
				writeTestConfig(t, filepath.Join(directory, "extra.conf"), `
Host orb
    HostName 127.0.0.1
Match exec "test -f /tmp/flag"
    User hidden
`)
			},
			wantHosts: []Host{
				{Alias: "orb", HostName: "127.0.0.1", User: "global-user"},
				{Alias: "myserver", HostName: "10.0.0.1", User: "global-user"},
			},
			wantWarnings: []WarningCode{WarningUnsupportedMatch},
		},
		{
			name: "include inside a host block stays in it",
			config: `
Host a
    HostName a.example
    Include extra.conf
    User a-user
    Port 2202
`,
			setup: func(t *testing.T, directory string) {
				writeTestConfig(t, filepath.Join(directory, "extra.conf"), `
Host b
    HostName b.example
`)
			},
			wantHosts: []Host{
				{Alias: "a", HostName: "a.example", User: "a-user", Port: 2202},
				{Alias: "b", HostName: "b"},
			},
		},
		{
			name: "host blocks of an include inside a host block need both to match",
			config: `
Host *.corp
    Include corp.conf
    User corp-user
`,
			setup: func(t *testing.T, directory string) {
				writeTestConfig(t, filepath.Join(directory, "corp.conf"), `
Host db.corp
    HostName 10.1.1.1
Host other
    HostName other.example
`)
			},
			wantHosts: []Host{
				{Alias: "db.corp", HostName: "10.1.1.1", User: "corp-user"},
				{Alias: "other", HostName: "other"},
			},
		},
		{
			name: "quoted values path expansion and proxy jumps",
			config: `
Host quoted
    HostName = "ssh.example.com"
    User 'Jane Doe'
    IdentityFile "~/keys/id with space"
    ProxyJump "alice@jump1:2200,[2001:db8::1]:2222,bob@jump3"
`,
			wantHosts: []Host{
				{
					Alias:        "quoted",
					HostName:     "ssh.example.com",
					User:         "Jane Doe",
					IdentityFile: filepath.Join("$HOME", "keys", "id with space"),
					Options:      &ConnectionOptions{IdentityFiles: []string{filepath.Join("$HOME", "keys", "id with space")}},
					ProxyJump: []JumpHost{
						{Host: "jump1", User: "alice", Port: 2200},
						{Host: "2001:db8::1", Port: 2222},
						{Host: "jump3", User: "bob"},
					},
				},
			},
		},
		{
			name: "match commands unsupported directives and dynamic values",
			config: `
Host unsafe
Match exec "test -f /tmp/flag"
    User hidden
Host safe
    HostName safe.example
    ProxyCommand nc gateway %h
    ForwardAgent yes
Host dynamic
    HostName %n.example
    IdentityFile "~/keys/%h"
    ProxyJump jump-%h
`,
			wantHosts: []Host{
				{Alias: "unsafe", HostName: "unsafe"},
				{Alias: "safe", HostName: "safe.example", ProxyCommand: "nc gateway %h"},
				{Alias: "dynamic"},
			},
			wantWarnings: []WarningCode{
				WarningUnsupportedMatch,
				WarningUnsupportedDirective,
				WarningDynamicValue,
				WarningDynamicValue,
				WarningDynamicValue,
			},
		},
		{
			name: "HostName tokens",
			config: `
Host web1 db
    HostName %h.example.com
Host linklocal
    HostName fe80::1%%eth0
Host escaped
    HostName %%h.example.com
`,
			wantHosts: []Host{
				{Alias: "web1", HostName: "web1.example.com"},
				{Alias: "db", HostName: "db.example.com"},
				{Alias: "linklocal", HostName: "fe80::1%eth0"},
				{Alias: "escaped", HostName: "%h.example.com"},
			},
		},
		{
			name: "invalid first port blocks later fallback",
			config: `
Host bad-port
    Port 70000
Host *
    Port 22
`,
			wantHosts:    []Host{{Alias: "bad-port", HostName: "bad-port"}},
			wantWarnings: []WarningCode{WarningInvalidPort},
		},
		{
			name: "dynamic first value blocks static fallback",
			config: `
Host dynamic-first
    HostName %n.internal
    IdentityFile "~/keys/%h"
    ProxyJump jump-%h
Host *
    HostName fallback.example
    IdentityFile "~/keys/fallback"
    ProxyJump fallback-jump
`,
			wantHosts: []Host{{Alias: "dynamic-first", Options: &ConnectionOptions{IdentityFiles: []string{filepath.Join("$HOME", "keys", "fallback")}}}},
			wantWarnings: []WarningCode{
				WarningDynamicValue,
				WarningDynamicValue,
				WarningDynamicValue,
			},
		},
		{
			name: "proxy command kept as written and competing with proxy jump",
			config: `
Host tunnel
    HostName ssh.example.com
    ProxyCommand "C:\Program Files (x86)\cloudflared\cloudflared.exe" access ssh --hostname %h
Host equals
    ProxyCommand=nc -X connect -x 'proxy:3128' %h %p
Host jump-first
    ProxyJump gateway
    ProxyCommand nc %h %p
Host command-first
    ProxyCommand nc %h %p
    ProxyJump gateway
Host disabled
    ProxyCommand none
Host *
    ProxyCommand fallback %h
`,
			wantHosts: []Host{
				{Alias: "tunnel", HostName: "ssh.example.com", ProxyCommand: `"C:\Program Files (x86)\cloudflared\cloudflared.exe" access ssh --hostname %h`},
				{Alias: "equals", HostName: "equals", ProxyCommand: "nc -X connect -x 'proxy:3128' %h %p"},
				{Alias: "jump-first", HostName: "jump-first", ProxyJump: []JumpHost{{Host: "gateway"}}},
				{Alias: "command-first", HostName: "command-first", ProxyCommand: "nc %h %p"},
				{Alias: "disabled", HostName: "disabled"},
			},
		},
		{
			name: "malformed quoted value",
			config: `
Host broken
    HostName "unterminated
`,
			wantHosts:    []Host{{Alias: "broken", HostName: "broken"}},
			wantWarnings: []WarningCode{WarningInvalidSyntax},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("HOME", directory)
			if test.setup != nil {
				test.setup(t, directory)
			}
			path := filepath.Join(directory, "config")
			writeTestConfig(t, path, test.config)
			result, err := ParseFile(path)
			if err != nil {
				t.Fatal(err)
			}
			wantHosts := replaceTestHome(test.wantHosts, directory)
			if !reflect.DeepEqual(result.Hosts, wantHosts) {
				t.Fatalf("Hosts = %#v, want %#v", result.Hosts, wantHosts)
			}
			gotWarnings := warningCodes(result.Warnings)
			if !reflect.DeepEqual(gotWarnings, test.wantWarnings) {
				t.Fatalf("warning codes = %v, want %v; warnings = %+v", gotWarnings, test.wantWarnings, result.Warnings)
			}
			for _, warning := range result.Warnings {
				if warning.Path == "" || warning.Line <= 0 || warning.Detail == "" {
					t.Fatalf("incomplete warning: %+v", warning)
				}
			}
		})
	}
}

// A ~/.ssh/config symlinked into a dotfiles tree keeps its relative Includes
// resolved beside the link (~/.ssh), as OpenSSH does, not beside the target.
func TestSymlinkedRootResolvesRelativeIncludesBesideLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(sshDir, "config.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "config")
	writeTestConfig(t, target, "Include config.d/*.conf\n")
	writeTestConfig(t, filepath.Join(sshDir, "config.d", "work.conf"), "Host work\n    HostName work.example\n    User deploy\n")
	root := filepath.Join(sshDir, "config")
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Hosts) != 1 || parsed.Hosts[0].Alias != "work" || parsed.Hosts[0].HostName != "work.example" {
		t.Fatalf("ParseFile hosts = %+v, warnings = %+v", parsed.Hosts, parsed.Warnings)
	}
	config, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if host, ok := config.Host("work"); !ok || host.HostName != "work.example" {
		t.Fatalf("Load lost the included host: host=%+v ok=%v warnings=%+v", host, ok, config.Result().Warnings)
	}
}

// Relative Includes in an included file resolve from the root config directory,
// as OpenSSH does, not from the included file's subdirectory.
func TestNestedRelativeIncludeResolvesFromRootDirectory(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HOME", directory)
	if err := os.MkdirAll(filepath.Join(directory, "config.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(directory, "config")
	writeTestConfig(t, root, "Include config.d/nested.conf\n")
	writeTestConfig(t, filepath.Join(directory, "config.d", "nested.conf"), "Include shared.conf\n")
	writeTestConfig(t, filepath.Join(directory, "shared.conf"), "Host shared\n    HostName shared.example\n")
	result, err := ParseFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 1 || result.Hosts[0].Alias != "shared" || result.Hosts[0].HostName != "shared.example" {
		t.Fatalf("Hosts = %+v, warnings = %+v", result.Hosts, result.Warnings)
	}
}

func TestIncludeDepthIsBounded(t *testing.T) {
	directory := t.TempDir()
	for index := 0; index < maxIncludeDepth+2; index++ {
		name := filepath.Join(directory, includeName(index))
		content := "Host deepest\n    HostName deepest.example\n"
		if index < maxIncludeDepth+1 {
			content = "Include " + includeName(index+1) + "\n"
		}
		writeTestConfig(t, name, content)
	}
	result, err := ParseFile(filepath.Join(directory, includeName(0)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 0 {
		t.Fatalf("Hosts = %#v, want none beyond include depth", result.Hosts)
	}
	if got := warningCodes(result.Warnings); !reflect.DeepEqual(got, []WarningCode{WarningIncludeDepth}) {
		t.Fatalf("warning codes = %v, want [%s]", got, WarningIncludeDepth)
	}
}

func TestParseContentImportsWhatThePagePicked(t *testing.T) {
	parsed, err := ParseContent("config", []byte(`
Host picked
    HostName picked.example
    User picked-user
    Port 2222
Include also.conf
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Hosts) != 1 || parsed.Hosts[0].Alias != "picked" || parsed.Hosts[0].HostName != "picked.example" ||
		parsed.Hosts[0].User != "picked-user" || parsed.Hosts[0].Port != 2222 {
		t.Fatalf("hosts = %+v", parsed.Hosts)
	}
	if !slices.Contains(warningCodes(parsed.Warnings), WarningIncludeRead) {
		t.Fatalf("warnings = %v; the include must be reported, not read", warningCodes(parsed.Warnings))
	}
}

func TestParseFileRootErrors(t *testing.T) {
	if _, err := ParseFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing selected file was accepted")
	}
	if _, err := ParseFile(t.TempDir()); err == nil {
		t.Fatal("directory selected as config was accepted")
	}
}

func writeTestConfig(t testing.TB, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func warningCodes(warnings []Warning) []WarningCode {
	if len(warnings) == 0 {
		return nil
	}
	codes := make([]WarningCode, len(warnings))
	for index, warning := range warnings {
		codes[index] = warning.Code
	}
	return codes
}

func replaceTestHome(hosts []Host, home string) []Host {
	result := make([]Host, len(hosts))
	copy(result, hosts)
	for index := range result {
		result[index].Options = result[index].Options.Clone()
		if result[index].Options != nil {
			for pathIndex, path := range result[index].Options.IdentityFiles {
				if stringsHasTestHome(path) {
					result[index].Options.IdentityFiles[pathIndex] = filepath.Join(home, path[len("$HOME")+1:])
				}
			}
		}
		if stringsHasTestHome(result[index].IdentityFile) {
			result[index].IdentityFile = filepath.Join(home, result[index].IdentityFile[len("$HOME")+1:])
		}
	}
	return result
}

func stringsHasTestHome(path string) bool {
	return len(path) > len("$HOME") && path[:len("$HOME")] == "$HOME" && os.IsPathSeparator(path[len("$HOME")])
}

func includeName(index int) string {
	return "config-" + string(rune('a'+index))
}

// OpenSSH reads a backslash before anything but a quote, a backslash or a space
// as itself, which is how a Windows path in IdentityFile is written.
func TestBackslashesKeepWindowsPaths(t *testing.T) {
	for _, test := range []struct{ line, want string }{
		{`IdentityFile C:\Users\me\.ssh\id_ed25519`, `C:\Users\me\.ssh\id_ed25519`},
		{`IdentityFile "C:\\Users\\me\\id key"`, `C:\Users\me\id key`},
		{`IdentityFile C:\Users\me\id\ key`, `C:\Users\me\id key`},
		{`IdentityFile 'C:\Users\me\id'`, `C:\Users\me\id`},
	} {
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, []byte("Host box\n    "+test.line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Hosts) != 1 || result.Hosts[0].IdentityFile != test.want {
			t.Errorf("%s read as %+v, want %q", test.line, result.Hosts, test.want)
		}
	}
}

// OpenSSH starts a comment only where a word would start (argv_split), so a #
// inside a value, such as a user or a Windows path, is part of the value.
func TestHashInsideAValueIsNotAComment(t *testing.T) {
	for _, test := range []struct{ line, user, identityFile string }{
		{line: `User ops#2`, user: "ops#2"},
		{line: `User "ops"#2`, user: "ops#2"},
		{line: `User ops\ #2`, user: "ops #2"},
		{line: `User ops # note`, user: "ops"},
		{line: "User ops\t#note", user: "ops"},
		{line: `IdentityFile C:\Users\dev#1\.ssh\id_ed25519`, identityFile: `C:\Users\dev#1\.ssh\id_ed25519`},
	} {
		path := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(path, []byte("Host box\n    "+test.line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, err := ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Hosts) != 1 || result.Hosts[0].User != test.user || result.Hosts[0].IdentityFile != test.identityFile {
			t.Errorf("%s read as %+v, want user %q identity file %q", test.line, result.Hosts, test.user, test.identityFile)
		}
	}
}

func TestParseFileProxyJumpSSHURIPercentEncodedUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	content := `
Host corp
    HostName app.internal
    ProxyJump ssh://first.last%40corp@[2001:db8::1]:22,ssh://jane%20doe@bastion:2222
Host dyn-host
    HostName app.internal
    ProxyJump ssh://first.last%40corp@bastion-%h
Host dyn-user
    HostName app.internal
    ProxyJump ssh://%r@bastion
Host plain-percent
    HostName app.internal
    ProxyJump first.last%40corp@bastion
Host encoded-token
    HostName app.internal
    ProxyJump ssh://foo%25h@bastion
Host encoded-cmd
    HostName app.internal
    ProxyJump ssh://%24%28id%29@bastion
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantJumps := []JumpHost{
		{Host: "2001:db8::1", User: "first.last@corp", Port: 22},
		{Host: "bastion", User: "jane doe", Port: 2222},
	}
	if len(result.Hosts) != 6 {
		t.Fatalf("got %d hosts, want 6", len(result.Hosts))
	}
	if !reflect.DeepEqual(result.Hosts[0].ProxyJump, wantJumps) {
		t.Fatalf("corp ProxyJump = %+v, want %+v (warnings=%+v)", result.Hosts[0].ProxyJump, wantJumps, result.Warnings)
	}
	for _, host := range result.Hosts[1:] {
		if len(host.ProxyJump) != 0 {
			t.Errorf("%s unexpectedly parsed ProxyJump = %+v", host.Alias, host.ProxyJump)
		}
	}
	if len(result.Warnings) != 5 {
		t.Fatalf("got %d warnings %+v, want 5 dynamic-value warnings", len(result.Warnings), result.Warnings)
	}
	for _, w := range result.Warnings {
		if w.Code != WarningDynamicValue {
			t.Errorf("warning code = %q, want %q", w.Code, WarningDynamicValue)
		}
	}
}

func TestParseContentReadsNoIncludedFile(t *testing.T) {
	included := filepath.Join(t.TempDir(), "extra.conf")
	writeTestConfig(t, included, "Host other\n    HostName other.example\n")
	parsed, err := ParseContent("config", []byte("Host picked\n    HostName picked.example\nInclude "+quoteArg(included)+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Hosts) != 1 || parsed.Hosts[0].Alias != "picked" {
		t.Fatalf("hosts = %+v, want only the given file's", parsed.Hosts)
	}
	if !slices.Contains(warningCodes(parsed.Warnings), WarningIncludeRead) {
		t.Fatalf("warnings = %+v, want the include reported", parsed.Warnings)
	}
}

// "IdentityFile none" means no key file, so there is none to import.
func TestIdentityFileNoneNamesNoKey(t *testing.T) {
	for _, value := range []string{"none", "None"} {
		result, err := ParseContent("config", []byte("Host box\n    IdentityFile "+value+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		host := result.Hosts[0]
		if host.IdentityFile != "" {
			t.Errorf("IdentityFile %s: key to import = %q, want none", value, host.IdentityFile)
		}
		// The option stays, so that the connection offers no default key.
		if host.Options == nil || !slices.Equal(host.Options.IdentityFiles, []string{"none"}) {
			t.Errorf("IdentityFile %s: options = %+v", value, host.Options)
		}
		if len(result.Warnings) != 0 {
			t.Errorf("IdentityFile %s: unexpected warnings = %+v", value, result.Warnings)
		}
	}

	// A real IdentityFile after "IdentityFile none" still becomes the key to import.
	result, err := ParseContent("config", []byte("Host *\n    IdentityFile none\nHost box\n    IdentityFile /keys/work\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 1 {
		t.Fatalf("hosts = %+v, want 1 host", result.Hosts)
	}
	host := result.Hosts[0]
	if host.IdentityFile != "/keys/work" {
		t.Errorf("key to import = %q, want /keys/work", host.IdentityFile)
	}
	if host.Options == nil || !slices.Equal(host.Options.IdentityFiles, []string{"none", "/keys/work"}) {
		t.Errorf("options = %+v, want [none /keys/work]", host.Options)
	}
	if len(result.Warnings) != 0 {
		t.Errorf("unexpected warnings = %+v", result.Warnings)
	}
}
