package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconfig"
)

// A host's ConnectTimeout from ssh_config bounds its connect; a host without
// one, or with zero, uses the setting.
func TestConnectionTimeoutForHostPrefersItsConnectTimeout(t *testing.T) {
	catalog := hostCatalog{connectionTimeout: 10 * time.Second}
	seconds := func(value int) *sshconfig.ConnectionOptions {
		return &sshconfig.ConnectionOptions{ConnectTimeout: &value}
	}
	for _, test := range []struct {
		options *sshconfig.ConnectionOptions
		want    time.Duration
	}{
		{nil, 10 * time.Second},
		{&sshconfig.ConnectionOptions{}, 10 * time.Second},
		{seconds(0), 10 * time.Second},
		{seconds(90), 90 * time.Second},
	} {
		host := Host{Address: "example.test", Port: 22, SSHOptions: test.options}
		if got := catalog.connectionTimeoutFor(host); got != test.want {
			t.Errorf("connectionTimeoutFor(%+v) = %v, want %v", test.options, got, test.want)
		}
		config, _, _ := catalog.sshConfigFor(host, host, connectEnv{})
		if config.DialTimeout != test.want {
			t.Errorf("sshConfigFor(%+v).DialTimeout = %v, want %v", test.options, config.DialTimeout, test.want)
		}
	}
}

// typeConnectionTimeout types seconds into the Connection page's timeout
// field and commits them with Enter.
func typeConnectionTimeout(t *testing.T, state *State, value string) {
	t.Helper()
	state.selectSettingsCategory(settingsConnection)
	state.Click(hitSettingsConnectionTimeout)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: hitSettingsConnectionTimeout})
	if input == nil {
		t.Fatal("the connection timeout field has no page editor")
	}
	input.Editor.Insert(value)
	state.Key(gfx.KeyEvent{Target: hitSettingsConnectionTimeout, Key: gfx.KeyEnter})
}

func TestConnectionTimeoutIsTypedInSeconds(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	typeConnectionTimeout(t, state, "45")
	if state.connectionTimeout != 45*time.Second {
		t.Fatalf("connection timeout = %v, want 45s", state.connectionTimeout)
	}
	for _, value := range []string{"0", "121"} {
		typeConnectionTimeout(t, state, value)
		if state.connectionTimeout != 45*time.Second {
			t.Fatalf("typing %s changed the timeout to %v", value, state.connectionTimeout)
		}
	}
	for _, seconds := range []int{1, 5, 10, 45, 120} {
		if got := normalizeConnectionTimeoutSeconds(seconds); got != seconds {
			t.Errorf("normalizeConnectionTimeoutSeconds(%d) = %d", seconds, got)
		}
	}
	for _, seconds := range []int{0, -1, 121} {
		if got := normalizeConnectionTimeoutSeconds(seconds); got != 10 {
			t.Errorf("normalizeConnectionTimeoutSeconds(%d) = %d, want 10", seconds, got)
		}
	}
}

// A route waits as long as its most patient host asks for.
func TestConnectionTimeoutCoversTheJumpRoute(t *testing.T) {
	state := newTestState(t, testOptions(t))
	slow := 60
	target := Host{ID: 41, Label: "db", Address: "db.test", User: "u", Port: 22}
	jump := Host{ID: 42, Label: "bastion", Address: "bastion.test", User: "u", Port: 22, SSHOptions: &sshconfig.ConnectionOptions{ConnectTimeout: &slow}}
	target.finish()
	jump.finish()
	state.hosts = []Host{target, jump}
	state.proxies = []proxyRecord{{ID: 1, TargetID: target.ID, JumpID: jump.ID}}
	config, valid := state.sshConfigFor(&Session{host: target}, target)
	if !valid || len(config.ProxyJumps) != 1 || config.DialTimeout != 60*time.Second {
		t.Fatalf("route config = %+v valid=%t, want one jump and a 60s timeout", config, valid)
	}
}
