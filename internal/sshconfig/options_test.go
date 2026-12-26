package sshconfig

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestConnectionOptionsFollowOpenSSHPrecedence(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config")
	writeTestConfig(t, path, `
Host specific disabled inherited
Host specific
    ServerAliveInterval 1m30s
    ServerAliveCountMax 5
    IdentitiesOnly yes
    IdentityFile /keys/specific
Host disabled
    ServerAliveInterval 0
    ServerAliveCountMax 0
    IdentitiesOnly no
Host *
    ServerAliveInterval 15
    ServerAliveCountMax 3
    IdentitiesOnly yes
    IdentityFile /keys/shared
`)
	result, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 0 || len(result.Hosts) != 3 {
		t.Fatalf("result = %+v", result)
	}
	for index, expected := range []struct {
		interval, count int
		only            bool
		paths           []string
	}{
		{90, 5, true, []string{"/keys/specific", "/keys/shared"}},
		{0, 0, false, []string{"/keys/shared"}},
		{15, 3, true, []string{"/keys/shared"}},
	} {
		options := result.Hosts[index].Options
		if options == nil || *options.ServerAliveInterval != expected.interval || *options.ServerAliveCountMax != expected.count ||
			*options.IdentitiesOnly != expected.only || !reflect.DeepEqual(options.IdentityFiles, expected.paths) {
			t.Fatalf("host %s options = %+v", result.Hosts[index].Alias, options)
		}
	}
}

// OpenSSH reads true and false as yes and no, in any case, and the first value
// still wins over a later default.
func TestIdentitiesOnlyReadsTrueAndFalse(t *testing.T) {
	for _, test := range []struct {
		value, fallback string
		want            bool
	}{
		{"true", "no", true},
		{"TRUE", "no", true},
		{"false", "yes", false},
		{"False", "yes", false},
	} {
		path := filepath.Join(t.TempDir(), "config")
		writeTestConfig(t, path, "Host h\n    IdentitiesOnly "+test.value+"\nHost *\n    IdentitiesOnly "+test.fallback+"\n")
		result, err := ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		options := result.Hosts[0].Options
		if len(result.Warnings) != 0 || options == nil || options.IdentitiesOnly == nil || *options.IdentitiesOnly != test.want {
			t.Errorf("IdentitiesOnly %s = %+v warnings = %+v, want %t", test.value, options, result.Warnings, test.want)
		}
	}
}

// ConnectTimeout follows OpenSSH: the first value wins, a time format is read
// as seconds, and zero is kept so the application's own timeout applies.
func TestConnectTimeoutIsReadPerHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	writeTestConfig(t, path, `
Host slow
    ConnectTimeout 1m
Host off
    ConnectTimeout 0
Host plain
    HostName plain.example
Host *
    ConnectTimeout 45
`)
	result, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 0 || len(result.Hosts) != 3 {
		t.Fatalf("result = %+v", result)
	}
	for index, want := range []int{60, 0, 45} {
		options := result.Hosts[index].Options
		if options == nil || options.ConnectTimeout == nil || *options.ConnectTimeout != want {
			t.Fatalf("host %s options = %+v, want ConnectTimeout %d", result.Hosts[index].Alias, options, want)
		}
	}
	clone := result.Hosts[0].Options.Clone()
	if !clone.Equal(result.Hosts[0].Options) || clone.Equal(result.Hosts[2].Options) || !clone.Valid() {
		t.Fatal("ConnectTimeout is not cloned, compared or validated")
	}
	*clone.ConnectTimeout = 5
	if *result.Hosts[0].Options.ConnectTimeout != 60 {
		t.Fatal("a clone shares its ConnectTimeout")
	}
}

func TestInvalidConnectionOptionsWarnWithoutUsingLaterDefaults(t *testing.T) {
	for _, directive := range []string{
		"ServerAliveInterval -1", "ServerAliveInterval 2147483648", "ServerAliveInterval 999999999w",
		"ServerAliveInterval exec", "ServerAliveCountMax -1", "ServerAliveCountMax 1m", "IdentitiesOnly maybe",
		"ConnectTimeout -1", "ConnectTimeout soon",
	} {
		t.Run(directive, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			name, _, _ := strings.Cut(directive, " ")
			fallback := "0"
			if name == "IdentitiesOnly" {
				fallback = "no"
			}
			writeTestConfig(t, path, "Host test\n    "+directive+"\nHost *\n    "+name+" "+fallback+"\n")
			result, err := ParseFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Warnings) != 1 || result.Warnings[0].Code != WarningInvalidSyntax || result.Hosts[0].Options != nil {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

// StrictHostKeyChecking is read per host, first value winning: accept-new, no
// and off accept a new key; yes and ask keep asking.
func TestStrictHostKeyCheckingIsReadPerHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	writeTestConfig(t, path, `
Host lab
    StrictHostKeyChecking accept-new
Host legacy
    StrictHostKeyChecking=no
Host strict
    StrictHostKeyChecking yes
Host asked
    StrictHostKeyChecking Ask
Host *
    StrictHostKeyChecking off
Host plain
    Port 2222
`)
	result, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("warnings = %+v", result.Warnings)
	}
	want := map[string]bool{"lab": true, "legacy": true, "strict": false, "asked": false, "plain": true}
	for _, host := range result.Hosts {
		expected, ok := want[host.Alias]
		if !ok {
			continue
		}
		delete(want, host.Alias)
		if host.AcceptNewHostKeys == nil || *host.AcceptNewHostKeys != expected {
			t.Errorf("host %s accept-new = %v, want %t", host.Alias, host.AcceptNewHostKeys, expected)
		}
	}
	if len(want) != 0 {
		t.Fatalf("hosts not parsed: %v", want)
	}
}

// OpenSSH reads true as yes and false as off; a value it would not read asks.
// A configuration naming its own known_hosts files or a host key alias makes
// every host ask, since an unknown host would be looked up there.
func TestStrictHostKeyCheckingAsksWhenInDoubt(t *testing.T) {
	for _, test := range []struct {
		config string
		accept bool
		warn   bool
	}{
		{"Host h\n    StrictHostKeyChecking false\n", true, false},
		{"Host h\n    StrictHostKeyChecking true\nHost *\n    StrictHostKeyChecking no\n", false, false},
		{"Host h\n    StrictHostKeyChecking sometimes\nHost *\n    StrictHostKeyChecking no\n", false, true},
		{"Host h\n    StrictHostKeyChecking no\nHost other\n    UserKnownHostsFile ~/.ssh/other_hosts\n", true, true},
		{"Host h\n    StrictHostKeyChecking no\n    UserKnownHostsFile ~/.ssh/other_hosts\n", false, true},
		{"Match host *.prod\n    GlobalKnownHostsFile /etc/ssh/prod_hosts\nHost h\n    StrictHostKeyChecking no\n", false, true},
		{"Host h\n    StrictHostKeyChecking no\n    HostKeyAlias shared\n", false, true},
		{"Match host *.prod\n    Include prod.conf\nHost h\n    StrictHostKeyChecking no\n", false, true},
		{"Host h\n    StrictHostKeyChecking yes ask\nHost *\n    StrictHostKeyChecking no\n", false, true},
		{"Host h\n    StrictHostKeyChecking no\nHost *\n    KnownHostsCommand /bin/fetch %H\n", false, true},
		{"Include conf.d/${ENV}.conf\nHost h\n    StrictHostKeyChecking no\n", false, true},
	} {
		path := filepath.Join(t.TempDir(), "config")
		writeTestConfig(t, path, test.config)
		result, err := ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var accept *bool
		for _, host := range result.Hosts {
			if host.Alias == "h" {
				accept = host.AcceptNewHostKeys
			}
		}
		if accept == nil || *accept != test.accept || (len(result.Warnings) > 0) != test.warn {
			t.Errorf("%q: accept-new = %v warnings = %+v, want %t", test.config, accept, result.Warnings, test.accept)
		}
	}
}

// A Match section is not evaluated, and what it sets would come first: when one
// sets StrictHostKeyChecking, no host is given accept-new.
func TestStrictHostKeyCheckingInAMatchSectionKeepsAsking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	writeTestConfig(t, path, `
Match host *.prod.example.com
    StrictHostKeyChecking yes
Host db
    HostName db.prod.example.com
Host *
    StrictHostKeyChecking accept-new
`)
	result, err := ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Hosts) != 1 {
		t.Fatalf("hosts = %+v", result.Hosts)
	}
	if accept := result.Hosts[0].AcceptNewHostKeys; accept == nil || *accept {
		t.Fatalf("accept-new = %v, want off", accept)
	}
}

func FuzzServerAliveInterval(fuzz *testing.F) {
	for _, seed := range []string{"0", "15", "1m30s", "2h", "2147483648", "-1", "1x"} {
		fuzz.Add(seed)
	}
	fuzz.Fuzz(func(t *testing.T, value string) {
		seconds, err := parseNonnegativeOption(value, true)
		if err == nil && (seconds < 0 || seconds > 2147483647) {
			t.Fatalf("accepted interval outside OpenSSH's range: %q = %d", value, seconds)
		}
	})
}
