package workbench

import (
	"encoding/json"
	"fmt"
	"motty/internal/sshconfig"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"motty/internal/sshconn"
)

// The setting accepts a new host's key for every host; a host's own
// StrictHostKeyChecking from ssh_config wins either way, jumps included.
func TestAcceptNewHostKeysFollowsTheSettingAndEachHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshSyncLoad()
	target := Host{ID: 41, CatalogID: "db", Label: "db", Address: "db.test", User: "u", Port: 22}
	jump := Host{ID: 42, CatalogID: "bastion", Label: "bastion", Address: "bastion.test", User: "u", Port: 22}
	synced := map[string]bool{"bastion": false}
	state.hostCatalog.syncedHostKeys = func() syncedHostKeys { return syncedHostKeys{accept: synced} }
	target.finish()
	jump.finish()
	state.hosts = []Host{target, jump}
	state.proxies = []proxyRecord{{ID: 1, TargetID: target.ID, JumpID: jump.ID}}
	jumpEndpoint := sshconn.Endpoint{Host: "bastion.test", Port: 22, User: "u"}

	config, _, valid := state.hostCatalog.sshConfigFor(target, target, state.connectionEnv(nil))
	if !valid || config.AcceptNewHostKeys || config.EndpointAcceptNewHostKeys[jumpEndpoint] {
		t.Fatalf("setting off: target %t jump %t", config.AcceptNewHostKeys, config.EndpointAcceptNewHostKeys[jumpEndpoint])
	}

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	state.Click(hitSettingsSSHAcceptNewHostKeys)
	if !state.acceptNewHostKeys {
		t.Fatal("the toggle did not turn the setting on")
	}
	config, _, _ = state.hostCatalog.sshConfigFor(target, target, state.connectionEnv(nil))
	if !config.AcceptNewHostKeys {
		t.Fatal("setting on: the target still asks")
	}
	if accept, ok := config.EndpointAcceptNewHostKeys[jumpEndpoint]; !ok || accept {
		t.Fatalf("setting on: jump accept=%t ok=%t, want its ssh_config entry to keep asking", accept, ok)
	}

	state.acceptNewHostKeys = false
	synced["db"] = true
	config, _, _ = state.hostCatalog.sshConfigFor(state.hosts[0], state.hosts[0], state.connectionEnv(nil))
	if !config.AcceptNewHostKeys {
		t.Fatal("a host with StrictHostKeyChecking accept-new still asks")
	}
}

func TestAcceptNewHostKeysSurvivesRestart(t *testing.T) {
	options := freshOptions(t)
	first := newTestState(t, options)
	first.Click(hitSettings)
	first.selectSettingsCategory(settingsConnection)
	first.Click(hitSettingsSSHAcceptNewHostKeys)
	first.save()
	second := newTestState(t, options)
	if !second.acceptNewHostKeys {
		t.Fatal("the setting did not survive a restart")
	}
}

// Agent connections read the saved settings and the sync file, and follow the
// same policy.
func TestAcceptNewHostKeysReachesTheAgentCatalog(t *testing.T) {
	if catalog := catalogFromSaved(savedState{SSHAcceptNewHostKeys: true}, "user", keyMessages{}); !catalog.acceptNewHostKeys {
		t.Fatal("the agent's catalog ignores the setting")
	}
	no := false
	path := filepath.Join(t.TempDir(), "ssh-config-sync.json")
	file := sshSyncFile{Version: sshSyncFileVersion, Enabled: true, Links: []sshSyncLink{
		{ID: "strict", Alias: "strict", AcceptNewHostKeys: &no},
		{ID: "gone", Alias: "gone", Detached: true, AcceptNewHostKeys: &no},
	}}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	accept := readSyncedHostKeys(path).accept
	if value, ok := accept["strict"]; !ok || value {
		t.Fatalf("synced = %v, want strict to ask", accept)
	}
	if _, ok := accept["gone"]; ok {
		t.Fatalf("synced = %v, want the detached host left to the setting", accept)
	}
}

// A synced host takes the StrictHostKeyChecking its file sets, kept on this
// computer and not on the host: it follows the file even when the file's
// address cannot be read, and holds only while the host follows the file.
func TestSyncedHostKeyCheckingFollowsTheFileOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "config")
	write := func(text string) {
		if err := os.WriteFile(root, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Host strict\n    HostName strict.example\n    StrictHostKeyChecking accept-new\n")
	options := freshOptions(t)
	options.SSHConfigPath = root
	state := newTestState(t, options)
	state.clickSSHSync(hitSettingsSSHSyncToggle)
	find := func() Host {
		for _, host := range state.hosts {
			if host.Label == "strict" {
				return host
			}
		}
		t.Fatal("host strict is missing")
		return Host{}
	}
	// A connection reads what the sync last saved.
	accepts := func() bool {
		return state.acceptNewHostKeysFor(find(), state.syncedHostKeysNow())
	}
	if !accepts() {
		t.Fatal("a synced host with accept-new still asks")
	}
	if find().SSHOptions != nil {
		t.Fatalf("host options = %+v, want the value kept off the host", find().SSHOptions)
	}
	write("Host strict\n    HostName %h.corp\n    StrictHostKeyChecking yes\n")
	state.syncSSHConfig(true)
	if accepts() {
		t.Fatal("the file now asks, and the host does not")
	}
	// A file that cannot be read says nothing certain: its hosts ask, whatever
	// the setting.
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	state.syncSSHConfig(true)
	state.acceptNewHostKeys = true
	if accepts() {
		t.Fatal("with the file gone the host still saves keys unasked")
	}
	state.acceptNewHostKeys = false
	write("Host strict\n    HostName strict.example\n    StrictHostKeyChecking accept-new\n")
	state.syncSSHConfig(true)
	if !accepts() {
		t.Fatal("the file is back with accept-new, and the host asks")
	}
	state.clickSSHSync(hitSettingsSSHSyncToggle)
	if accepts() {
		t.Fatal("with the sync off the host still follows the file")
	}
	state.clickSSHSync(hitSettingsSSHSyncToggle)
	write("Host other\n    HostName other.example\n")
	state.syncSSHConfig(true)
	if accepts() {
		t.Fatal("a host the file no longer has still follows it")
	}
}

// A sync file that cannot be read makes every host ask.
func TestUnreadableSyncFileMakesEveryHostAsk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh-config-sync.json")
	if synced := readSyncedHostKeys(path); synced.askAll || synced.accept != nil {
		t.Fatalf("no file: %+v, want no synced host", synced)
	}
	if err := os.WriteFile(path, []byte("{damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	synced := readSyncedHostKeys(path)
	catalog := hostCatalog{acceptNewHostKeys: true}
	if !synced.askAll || catalog.acceptNewHostKeysFor(Host{CatalogID: "any"}, synced) {
		t.Fatalf("damaged file: %+v, want every host to ask", synced)
	}
}

// A one-time import keeps no StrictHostKeyChecking, and says so.
func TestOneTimeImportNotesTheHostKeyCheckingItLeaves(t *testing.T) {
	state := newTestState(t, testOptions(t))
	no := false
	parsed := sshconfig.Result{Hosts: []sshconfig.Host{
		{Alias: "prod", HostName: "prod.test", AcceptNewHostKeys: &no, HostKeyCheckingSet: true},
		{Alias: "plain", HostName: "plain.test"},
		// Made to ask by the file's other lines, without setting it itself.
		{Alias: "aliased", HostName: "aliased.test", AcceptNewHostKeys: &no},
		{Alias: "stage", HostName: "stage.test", AcceptNewHostKeys: &no, HostKeyCheckingSet: true},
	}}
	plan := newHostImportBuilder(state, parsed).build(parsed.Hosts)
	want := fmt.Sprintf(state.messages.SSHConfigWarningHostKeyCheckingFmt, "prod, stage")
	if !slices.Contains(plan.warnings, want) || len(plan.warnings) != 1 {
		t.Fatalf("warnings = %q, want only %q", plan.warnings, want)
	}
}

// A window whose links no longer allow it makes a host ask, whatever a sync
// file it could not save still says.
func TestSyncedHostKeysAskWhereTheWindowNoLongerAllows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	yes := true
	file := sshSyncFile{Version: sshSyncFileVersion, Enabled: true, Links: []sshSyncLink{{ID: "prod", Alias: "prod", AcceptNewHostKeys: &yes}}}
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state.sshSyncStorePath(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	state.sshSync = sshSyncState{}
	state.sshSyncLoad()
	if accept, ok := state.syncedHostKeysNow().accept["prod"]; !ok || !accept {
		t.Fatal("both say accept-new, and the host asks")
	}
	state.sshSync.file.Links[0].AcceptNewHostKeys = nil
	if state.syncedHostKeysNow().accept["prod"] {
		t.Fatal("the window's link no longer allows it, and the host saves keys unasked")
	}
}

func TestSyncedHostKeyCheckingFollowersUseFreshDiskPolicy(t *testing.T) {
	options := freshOptions(t)
	options.Group = NewGroup()
	leader := newTestState(t, options)
	leader.sshSyncLoad()
	yes, no := true, false
	leader.sshSync.file = sshSyncFile{Version: sshSyncFileVersion, Enabled: true, Links: []sshSyncLink{
		{ID: "prod", Alias: "prod", AcceptNewHostKeys: &no},
		{ID: "other", Alias: "other", AcceptNewHostKeys: &no},
	}}
	if err := leader.sshSyncSave(); err != nil {
		t.Fatal(err)
	}
	follower := newTestState(t, options)
	follower.sshSyncLoad()
	if leader.syncLeader() != leader || follower.syncLeader() != leader {
		t.Fatal("the two windows do not share a leader")
	}
	check := func(state *State, id string, want bool) {
		t.Helper()
		got := state.syncedHostKeysNow()
		if value, ok := got.accept[id]; !ok || value != want || got.askAll {
			t.Fatalf("window %p host %s = %+v, want %t", state, id, got, want)
		}
	}
	check(follower, "prod", false)
	leader.sshSync.file.Links[0].AcceptNewHostKeys = &yes
	if err := leader.sshSyncSave(); err != nil {
		t.Fatal(err)
	}
	check(leader, "prod", true)
	check(follower, "prod", true)
	check(follower, "other", false)

	// A local change that actually failed to save still asks, even when disk
	// says accept-new; it must not be confused with the follower's stale copy.
	leader.sshSync.file.Links[0].AcceptNewHostKeys = &no
	check(leader, "prod", false)
	check(follower, "prod", true)
	if err := leader.sshSyncSave(); err != nil {
		t.Fatal(err)
	}
	check(follower, "prod", false)
}
