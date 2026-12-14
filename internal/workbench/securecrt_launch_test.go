//go:build darwin || windows || linux

package workbench

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh/knownhosts"
)

// A 4A gateway launches the client the way SecureCRT would: the host after
// /SSH2 is the gateway to dial, while /N and /TITLEBAR name the server behind
// it. Motty must connect to the gateway and show the server's name.
func TestLaunchTextReadsASecureCRTCommandLine(t *testing.T) {
	args := []string{
		"/TITLEBAR", "10.0.0.9", "/N", "10.0.0.9", "/T",
		"/SSH2", "203.0.113.5", "/P", "2200", "/L", "ops", "/PASSWORD", "s3cret",
	}
	text, label, link, interactiveOnly := launchText(args)
	if link || interactiveOnly {
		t.Fatalf("launchText(%q) = link %v interactiveOnly %v, want a plain terminal", args, link, interactiveOnly)
	}
	if label != "10.0.0.9" {
		t.Fatalf("label = %q, want the /N name %q", label, "10.0.0.9")
	}
	parsed, err := parseConnection(text)
	if err != nil {
		t.Fatalf("the rewritten SecureCRT line %q did not parse: %v", text, err)
	}
	if parsed.host != "203.0.113.5" || parsed.port != 2200 || parsed.user != "ops" || parsed.password != "s3cret" {
		t.Fatalf("parsed %+v, want ops@203.0.113.5:2200 with the given password", parsed)
	}
}

// SecureCRT takes the account options on either side of the hostname, and its
// /N (the tab name) is the identity to show even when /TITLEBAR carries a fixed
// launcher label.
func TestLaunchTextReadsASecureCRTLineWithOptionsBeforeTheHost(t *testing.T) {
	text, label, link, _ := launchText([]string{
		"/T", "/N", "Device-A", "/TITLEBAR", "Launched By PAM",
		"/SSH2", "/L", "admin", "/PASSWORD", "pw", "10.0.0.2", "/P", "2222",
	})
	if link {
		t.Fatal("a SecureCRT launch was treated as a link")
	}
	if label != "Device-A" {
		t.Fatalf("label = %q, want the /N name %q", label, "Device-A")
	}
	parsed, err := parseConnection(text)
	if err != nil || parsed.host != "10.0.0.2" || parsed.port != 2222 || parsed.user != "admin" {
		t.Fatalf("parsed %+v, %v; want admin@10.0.0.2:2222", parsed, err)
	}
}

func TestLaunchTextFallsBackToTheTitleBarName(t *testing.T) {
	_, label, _, _ := launchText([]string{"/TITLEBAR", "Only-A-Title", "/SSH2", "gateway"})
	if label != "Only-A-Title" {
		t.Fatalf("label = %q, want the /TITLEBAR text %q", label, "Only-A-Title")
	}
}

// A SecureCRT protocol Motty cannot speak, or a switch whose meaning it does
// not know, is not guessed at: the line is left to the ordinary reader and
// then refused.
func TestSecureCRTWordsRefusesUnsupportedForms(t *testing.T) {
	for _, args := range [][]string{
		{"/SSH1", "host"},
		{"/TELNET", "host"},
		{"/SSH2", "/ACCEPTHOSTKEYS", "/L", "u", "host"},
		{"/SSH2", "/L", "u"}, // no host
	} {
		if _, _, ok := secureCRTWords(args); ok {
			t.Errorf("secureCRTWords(%q) accepted a form it cannot read", args)
		}
	}
}

func TestASecureCRTCommandLineConnectsToItsGateway(t *testing.T) {
	state, world, raised := launchState(t)
	state.Launch([]string{
		"/TITLEBAR", "10.0.0.9", "/N", "10.0.0.9", "/T",
		"/SSH2", "203.0.113.5", "/P", "2200", "/L", "ops", "/PASSWORD", "s3cret",
	})
	state.Wake()
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.Host != "203.0.113.5" || config.Port != 2200 || config.User != "ops" {
		t.Fatalf("dialed %+v, want the gateway ops@203.0.113.5:2200", config)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("have %d sessions, want 1", len(state.sessions))
	}
	if title := state.sessions[0].Title; title != "10.0.0.9" {
		t.Fatalf("session title = %q, want the server name %q, not the gateway", title, "10.0.0.9")
	}
	if pw := state.sessions[0].host.linkPassword; pw != "s3cret" {
		t.Fatalf("session kept password %q, want the launch's", pw)
	}
	if *raised != 1 {
		t.Fatalf("the window was raised %d times, want 1", *raised)
	}
}

// A SecureCRT line Motty refuses must not put the /PASSWORD it carried into the
// status line the user reads.
func TestARefusedSecureCRTCommandLineDoesNotShowItsPassword(t *testing.T) {
	const secret = "hunter2-do-not-show"
	state, world, _ := launchState(t)
	state.Launch([]string{
		"/TITLEBAR", "10.0.0.9", "/T", "/SSH2", "/ACCEPTHOSTKEYS",
		"/L", "ops", "/PASSWORD", secret, "203.0.113.5",
	})
	state.Wake()
	if len(world.configs) != 0 {
		t.Fatalf("dialed %d connections for a refused line, want 0", len(world.configs))
	}
	if strings.Contains(state.status, secret) {
		t.Fatalf("status %q shows the SecureCRT password", state.status)
	}
}

func TestRedactLaunchTextHidesSecureCRTPasswords(t *testing.T) {
	for _, text := range []string{
		"/TITLEBAR x /N x /T /SSH2 gw /P 22 /L u /PASSWORD topsecret /ACCEPT",
		"/SSH2 /L u /ENCRYPTEDPASSWORD topsecret gw",
		"/SSH2 /L u /PASSPHRASE topsecret gw",
	} {
		if got := redactLaunchText(text); strings.Contains(got, "topsecret") {
			t.Errorf("redactLaunchText(%q) = %q, still shows the secret", text, got)
		}
	}
}

// The whole path, against a real SSH server: a 4A-style SecureCRT command line
// authenticates to the gateway it names, with the password it carried.
func TestASecureCRTCommandLineAuthenticatesAgainstALoopbackServer(t *testing.T) {
	server := startAgentServer(t)
	_, options := newWorld(t)
	line := knownhosts.Line([]string{knownhosts.Normalize(server.address())}, server.hostKey.PublicKey())
	if err := os.WriteFile(options.KnownHostsPath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options.Dial = nil // dial for real, over the loopback
	state := newTestState(t, options)
	state.Wake()
	state.Launch([]string{
		"/TITLEBAR", "reachable.example", "/N", "reachable.example", "/T",
		"/SSH2", "127.0.0.1", "/P", strconv.Itoa(int(server.port)),
		"/L", "ops", "/PASSWORD", server.password,
	})
	state.Wake()
	waitUntil(t, state, "the gateway authenticated one SSH connection", func() bool {
		connections, _ := server.counts()
		return connections == 1
	})
	if len(state.sessions) != 1 || state.sessions[0].Title != "reachable.example" {
		t.Fatalf("sessions %d, want one titled reachable.example", len(state.sessions))
	}
}
