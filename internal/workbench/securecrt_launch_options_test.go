package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"
)

func launchTestState(t *testing.T) (*State, *world, *int) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	raised := 0
	options.Raise = func() { raised++ }
	state := newTestState(t, options)
	state.Wake()
	return state, world, &raised
}

// A 4A gateway launches Motty like SecureCRT and may add the generic launch
// options its wrapper needs. The session uses the one-time password directly,
// stays on its interactive channel, and gets the idle probe it asked for.
func TestSecureCRTLaunchOptionsApplyToOneSession(t *testing.T) {
	state, world, _ := launchTestState(t)
	state.Launch([]string{
		"--interactive-only", "--idle-keepalive", "1m",
		"/TITLEBAR", "10.0.0.9", "/N", "10.0.0.9", "/T",
		"/SSH2", "203.0.113.5", "/P", "2200", "/L", "ops", "/PASSWORD", "s3cret",
	})
	state.Wake()
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	if config.Host != "203.0.113.5" || config.Port != 2200 || config.User != "ops" {
		t.Fatalf("dialed %s@%s:%d, want the gateway", config.User, config.Host, config.Port)
	}
	auth := config.Authentication[sshconn.Endpoint{Host: "203.0.113.5", Port: 2200, User: "ops"}]
	if want := sshconn.AuthKeyboardInteractive | sshconn.AuthPassword; auth.Methods != want || auth.Agent || len(auth.IdentityFiles) != 0 {
		t.Fatalf("one-time launch authentication = %+v, want only password and keyboard-interactive", auth)
	}
	if !config.InteractiveOnly {
		t.Fatal("the launch's --interactive-only request was lost")
	}
	if config.KeepAlive.Interval <= 0 || !config.KeepAlive.UseTCP {
		t.Fatalf("restricted session keepalive = %+v, want TCP keepalive instead of global requests", config.KeepAlive)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("opened %d sessions, want 1", len(state.sessions))
	}
	session := state.sessions[0]
	if session.Title != "10.0.0.9" {
		t.Fatalf("session title = %q, want the /N server name", session.Title)
	}
	if session.host.linkPassword != "s3cret" {
		t.Fatalf("session kept link password %q", session.host.linkPassword)
	}
	if session.host.IdleKeepAlive != time.Minute || session.host.idleInput() != idleInputNUL {
		t.Fatalf("session idle keepalive = %v input %v, want 1m of NUL", session.host.IdleKeepAlive, session.host.idleInput())
	}
}

// An ordinary SecureCRT launch must keep the usual key probes and global
// keepalive, and must not start typing idle probes on its own.
func TestSecureCRTLaunchWithoutOptionsKeepsDefaults(t *testing.T) {
	state, world, _ := launchTestState(t)
	state.Launch([]string{
		"/N", "10.0.0.9", "/T", "/SSH2", "203.0.113.5", "/P", "2200", "/L", "ops",
	})
	state.Wake()
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	auth := config.Authentication[sshconn.Endpoint{Host: "203.0.113.5", Port: 2200, User: "ops"}]
	if auth.Methods != sshconn.AuthAll || !auth.Agent {
		t.Fatalf("ordinary launch authentication = %+v, want automatic methods with the agent", auth)
	}
	if config.InteractiveOnly {
		t.Fatal("an ordinary SecureCRT launch became interactive-only")
	}
	if config.KeepAlive.UseTCP {
		t.Fatalf("ordinary launch keepalive = %+v, want global keepalive requests", config.KeepAlive)
	}
	if len(state.sessions) != 1 || state.sessions[0].host.IdleKeepAlive != 0 {
		t.Fatalf("ordinary launch started with idle keepalive %v", state.sessions[0].host.IdleKeepAlive)
	}
}

// A link carrying a one-time password also uses it directly, and a launch
// option survives the link confirmation dialog.
func TestSSHLinkCredentialUsesPasswordDirectlyAndKeepsLaunchOptions(t *testing.T) {
	state, world, _ := launchTestState(t)
	before := len(state.hosts)
	state.Launch([]string{"--idle-keepalive=2m", "ssh://ops:ticket@gateway.example.com:2222"})
	state.Wake()
	if state.modal != modalOpenLink || len(world.configs) != 0 {
		t.Fatalf("link launch: modal %d, dials %d", state.modal, len(world.configs))
	}
	state.Click(hitLaunchConnect)
	state.Wake()
	if len(world.configs) != 1 {
		t.Fatalf("dialed %d connections, want 1", len(world.configs))
	}
	config := world.configs[0]
	auth := config.Authentication[sshconn.Endpoint{Host: "gateway.example.com", Port: 2222, User: "ops"}]
	if want := sshconn.AuthKeyboardInteractive | sshconn.AuthPassword; auth.Methods != want || auth.Agent {
		t.Fatalf("link launch authentication = %+v, want only password and keyboard-interactive", auth)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("opened %d sessions, want 1", len(state.sessions))
	}
	if state.sessions[0].host.IdleKeepAlive != 2*time.Minute {
		t.Fatalf("link session idle keepalive = %v, want 2m", state.sessions[0].host.IdleKeepAlive)
	}
	if len(state.hosts) != before {
		t.Fatal("the link wrote a temporary host into the library")
	}
}

// An idle keepalive command-line override affects only the session the launch
// opens, never the saved host it names.
func TestLaunchIdleKeepAliveDoesNotChangeSavedHost(t *testing.T) {
	state, world, _ := launchTestState(t)
	state.Launch([]string{"--idle-keepalive", "2m", "deploy@prod.example.com"})
	state.Wake()
	if len(world.configs) != 1 || len(state.sessions) != 1 {
		t.Fatalf("dialed %d connections and opened %d sessions, want one each", len(world.configs), len(state.sessions))
	}
	if got := state.sessions[0].host.IdleKeepAlive; got != 2*time.Minute {
		t.Fatalf("session idle keepalive = %v, want 2m", got)
	}
	if got := state.hosts[0].IdleKeepAlive; got != 0 {
		t.Fatalf("saved host idle keepalive changed to %v", got)
	}
}

func TestLaunchRejectsInvalidIdleKeepAlive(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{"too short", []string{"--idle-keepalive", "500ms", "alice@host.example.com"}},
		{"not a duration", []string{"--idle-keepalive=nope", "alice@host.example.com"}},
		{"too long", []string{"--idle-keepalive=25h", "alice@host.example.com"}},
		{"missing value", []string{"--idle-keepalive"}},
		{"repeated", []string{"--idle-keepalive", "1m", "--idle-keepalive=2m", "alice@host.example.com"}},
		{"SecureCRT line", []string{"/SSH2", "gateway.example.com", "--idle-keepalive", "25h"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, world, _ := launchTestState(t)
			state.Launch(test.args)
			state.Wake()
			if len(world.configs) != 0 {
				t.Fatalf("dialed %d connections for %q, want none", len(world.configs), test.args)
			}
			if state.status != state.messages.Tools.ErrIdleKeepAliveInterval {
				t.Fatalf("status = %q, want %q", state.status, state.messages.Tools.ErrIdleKeepAliveInterval)
			}
		})
	}
}

// The SecureCRT parser must not mistake an option value for a destination or
// refuse the generic options a wrapper adds.
func TestLaunchTextKeepsSecureCRTTargetWithOptions(t *testing.T) {
	args := []string{
		"--interactive-only", "--idle-keepalive=1m",
		"/TITLEBAR", "10.0.0.9", "/N", "10.0.0.9", "/T",
		"/SSH2", "203.0.113.5", "/P", "2200", "/L", "ops", "/PASSWORD", "s3cret",
	}
	text, label, link, options, err := launchText(args)
	if err != nil || link || label != "10.0.0.9" || !options.interactiveOnly || options.idleKeepAlive != time.Minute {
		t.Fatalf("launchText = %q, %q, link %v, options %+v, err %v", text, label, link, options, err)
	}
	if strings.Contains(text, "--") || !strings.Contains(text, "ops") {
		t.Fatalf("rewritten SecureCRT line = %q", text)
	}
}
