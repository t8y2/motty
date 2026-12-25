package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func everySSHHostDefault() newSSHHostDefaults {
	return newSSHHostDefaults{
		forwardX11: true, agentForward: true, shareTabs: true, noHistory: true, autoRecord: true,
		idleKeepAlive: idleKeepAliveFiveMinutes,
	}
}

// The Connection settings switches are saved, seed the New Host form, and leave
// the hosts already saved as they were.
func TestNewSSHHostDefaultsSeedOnlyNewHosts(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitAddHost)
	chooseNewHostType(state, connectionSSH)
	state.editor.label.Insert("Existing")
	state.editor.address.Insert("existing.example")
	state.Click(hitDialogSubmit)

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	for _, id := range []gfx.ID{hitSettingsSSHDefaultX11, hitSettingsSSHDefaultAgent, hitSettingsSSHDefaultShareTabs,
		hitSettingsSSHDefaultNoHistory, hitSettingsSSHDefaultAutoRecord} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Fatalf("connection settings do not show switch %v", id)
		}
		state.Click(id)
	}
	clickSettingsChoiceInRow(t, state, state.messages.Tools.IdleKeepAliveField, state.idleKeepAlivePresetLabel(idleKeepAliveFiveMinutes))
	if state.sshHostDefaults != everySSHHostDefault() {
		t.Fatalf("defaults after the clicks = %+v", state.sshHostDefaults)
	}

	state.activeSection = sectionHosts
	state.openHostDialog()
	editor := &state.editor
	if !editor.forwardX11 || !editor.agentForward || !editor.shareTabs || !editor.noHistory || !editor.autoRecord ||
		editor.idleKeepAlive != idleKeepAliveFiveMinutes {
		t.Fatalf("new host form: x11=%v agent=%v share=%v noHistory=%v record=%v idle=%v",
			editor.forwardX11, editor.agentForward, editor.shareTabs, editor.noHistory, editor.autoRecord, editor.idleKeepAlive)
	}
	editor.label.Insert("New")
	editor.address.Insert("new.example")
	state.Click(hitDialogSubmit)
	for _, host := range state.hosts {
		switch host.Label {
		case "Existing":
			if host.ForwardX11 || host.AgentForward || host.ShareTabs || host.NoHistory || host.AutoRecord || host.IdleKeepAlive != 0 {
				t.Fatalf("existing host changed with the defaults: %+v", host)
			}
			state.openEditHostID(host.ID)
			if state.editor.sshDefaults != nil || state.editor.forwardX11 {
				t.Fatal("editing a saved host applied the new-host defaults")
			}
			state.closeModal()
		case "New":
			if !host.ForwardX11 || !host.AgentForward || !host.ShareTabs || !host.NoHistory || !host.AutoRecord || host.IdleKeepAlive != 5*time.Minute {
				t.Fatalf("new host did not save the defaults: %+v", host)
			}
		}
	}

	again := newTestState(t, options)
	if again.sshHostDefaults != everySSHHostDefault() {
		t.Fatalf("reloaded defaults = %+v", again.sshHostDefaults)
	}
	again.restoreSettingsDefaults(settingsConnection, settingsTabNone)
	if again.sshHostDefaults != (newSSHHostDefaults{}) {
		t.Fatalf("restoring connection defaults kept %+v", again.sshHostDefaults)
	}
}

// The defaults belong to SSH: a new Telnet or serial host does not record or
// send keepalives because an SSH default asks for it, and switching back to
// SSH brings them back. A box no default sets keeps what the user chose.
func TestNewSSHHostDefaultsStayWithSSH(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshHostDefaults = newSSHHostDefaults{noHistory: true, autoRecord: true, forwardX11: true, idleKeepAlive: idleKeepAliveFiveMinutes}
	state.openHostDialog()
	editor := &state.editor
	editor.agentForward = true // ticked by hand; no default sets it
	for _, protocol := range []hostProtocol{protocolTelnet, protocolSerial} {
		editor.setProtocol(protocol)
		if editor.noHistory || editor.autoRecord || editor.forwardX11 || editor.idleKeepAlive != idleKeepAliveOff {
			t.Fatalf("%v form kept SSH defaults: noHistory=%v record=%v x11=%v idle=%v",
				protocol, editor.noHistory, editor.autoRecord, editor.forwardX11, editor.idleKeepAlive)
		}
		if !editor.agentForward {
			t.Fatalf("%v form dropped a choice no default made", protocol)
		}
		editor.setProtocol(protocolSSH)
		if !editor.noHistory || !editor.autoRecord || !editor.forwardX11 || editor.idleKeepAlive != idleKeepAliveFiveMinutes {
			t.Fatalf("switching back to SSH from %v lost the defaults", protocol)
		}
	}

	// An interval the user picked instead of the default is theirs to keep.
	editor.chooseIdleKeepAlive(idleKeepAliveTenMinutes)
	editor.setProtocol(protocolTelnet)
	if editor.idleKeepAlive != idleKeepAliveTenMinutes {
		t.Fatalf("Telnet form dropped the interval the user picked: %v", editor.idleKeepAlive)
	}
}

// Mosh and Eternal Terminal carry no forwarding, so choosing one clears the
// forwarding defaults; going back to a plain SSH terminal restores them, as
// going back from another protocol does.
func TestNewSSHHostDefaultsReturnFromBootTerminals(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshHostDefaults = newSSHHostDefaults{forwardX11: true, agentForward: true}
	state.openHostDialog()
	editor := &state.editor
	for _, boot := range []hostConnectionType{connectionMosh, connectionET} {
		editor.connection = boot
		editor.applyConnection(connectionSSH)
		if editor.forwardX11 || editor.agentForward {
			t.Fatalf("%v kept forwarding", boot)
		}
		editor.connection = connectionSSH
		editor.applyConnection(boot)
		if !editor.forwardX11 || !editor.agentForward {
			t.Fatalf("returning from %v lost the forwarding defaults: x11=%v agent=%v", boot, editor.forwardX11, editor.agentForward)
		}
	}
}

// A target the user typed takes the defaults; a link from outside Motty does
// not, so a web page's ssh:// link cannot turn on agent or X11 forwarding.
func TestNewSSHHostDefaultsReachTypedTargetsOnly(t *testing.T) {
	cases := []struct {
		name       string
		searchType hostConnectionType
		forwarding bool
	}{
		{"bare address", connectionAll, true},
		{"selected SSH", connectionSSH, true},
		{"selected Mosh", connectionMosh, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.hosts = nil
			state.sshHostDefaults = everySSHHostDefault()
			state.hostSearchType = tc.searchType
			typeSearch(state, "192.168.3.222")
			state.Click(hitConnect)
			if len(state.sessions) != 1 {
				t.Fatalf("sessions = %d, want 1", len(state.sessions))
			}
			host := state.sessions[0].host
			if host.ForwardX11 != tc.forwarding || host.AgentForward != tc.forwarding || host.ShareTabs != tc.forwarding ||
				!host.NoHistory || !host.AutoRecord || host.IdleKeepAlive != 5*time.Minute {
				t.Fatalf("typed host = %+v", host)
			}
		})
	}

	_, options := newWorld(t)
	state := newTestState(t, options)
	state.sshHostDefaults = everySSHHostDefault()
	parsed, err := parseConnection("ssh://alice@link.example.com")
	if err != nil {
		t.Fatal(err)
	}
	state.connectParsed(parsed)
	if len(state.sessions) == 0 {
		t.Fatal("the link did not connect")
	}
	if host := state.sessions[len(state.sessions)-1].host; host.ForwardX11 || host.AgentForward || host.ShareTabs ||
		host.NoHistory || host.AutoRecord || host.IdleKeepAlive != 0 {
		t.Fatalf("link host took the new-host defaults: %+v", host)
	}
}

// A defaulted option the user changed on the form is theirs: a protocol round
// trip neither undoes a cleared box nor a chosen interval, while the options
// left alone still follow the defaults.
func TestNewSSHHostDefaultsKeepUserOverrides(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sshHostDefaults = newSSHHostDefaults{forwardX11: true, agentForward: true, noHistory: true, idleKeepAlive: idleKeepAliveFiveMinutes}
	state.openHostDialog()
	editor := &state.editor
	state.Click(hitDialogForwardX11)
	editor.chooseIdleKeepAlive(idleKeepAliveOff)
	if editor.forwardX11 || editor.idleKeepAlive != idleKeepAliveOff {
		t.Fatalf("form after the changes: x11=%v idle=%v", editor.forwardX11, editor.idleKeepAlive)
	}

	editor.setProtocol(protocolTelnet)
	editor.setProtocol(protocolSSH)
	if editor.forwardX11 || editor.idleKeepAlive != idleKeepAliveOff {
		t.Fatalf("Telnet round trip undid the user's choices: x11=%v idle=%v", editor.forwardX11, editor.idleKeepAlive)
	}
	if !editor.noHistory || !editor.agentForward {
		t.Fatalf("untouched defaults did not come back: noHistory=%v agent=%v", editor.noHistory, editor.agentForward)
	}

	editor.connection = connectionMosh
	editor.applyConnection(connectionSSH)
	editor.connection = connectionSSH
	editor.applyConnection(connectionMosh)
	if editor.forwardX11 || !editor.agentForward {
		t.Fatalf("Mosh round trip: x11=%v (cleared by the user), agent=%v (untouched)", editor.forwardX11, editor.agentForward)
	}

	// Turned off and on again is still the user's choice, and it is on.
	state.Click(hitDialogForwardX11)
	editor.setProtocol(protocolTelnet)
	editor.setProtocol(protocolSSH)
	if !editor.forwardX11 {
		t.Fatal("Telnet round trip cleared X11 the user turned back on")
	}

	// The terminals that carry no forwarding clear the switches; the user's own
	// choice comes back when the form returns to plain SSH.
	editor.connection = connectionMosh
	editor.applyConnection(connectionSSH)
	editor.connection = connectionSSH
	editor.applyConnection(connectionMosh)
	if !editor.forwardX11 || !editor.agentForward {
		t.Fatalf("Mosh round trip cleared the user's choices: x11=%v agent=%v", editor.forwardX11, editor.agentForward)
	}
	editor.connection = connectionET
	editor.applyConnection(connectionSSH)
	editor.connection = connectionSSH
	editor.applyConnection(connectionET)
	if !editor.forwardX11 || !editor.agentForward {
		t.Fatalf("Eternal Terminal round trip cleared the user's choices: x11=%v agent=%v", editor.forwardX11, editor.agentForward)
	}
}

// The default interval is saved as seconds, which a reload maps back to its
// preset; a number of seconds no preset offers is off.
func TestNewSSHHostDefaultIdleKeepAliveSavesSeconds(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.sshHostDefaults.idleKeepAlive = idleKeepAliveTenMinutes
	state.save()
	if got := state.snapshot().DefaultSSHIdleSeconds; got != 600 {
		t.Fatalf("saved interval = %d seconds, want 600", got)
	}
	if again := newTestState(t, options); again.sshHostDefaults.idleKeepAlive != idleKeepAliveTenMinutes {
		t.Fatalf("reloaded interval = %v", again.sshHostDefaults.idleKeepAlive)
	}
	for seconds, want := range map[int]idleKeepAlivePreset{0: idleKeepAliveOff, 60: idleKeepAliveOneMinute, 300: idleKeepAliveFiveMinutes, 90: idleKeepAliveOff} {
		if got := sshDefaultIdleKeepAlive(seconds); got != want {
			t.Fatalf("%d seconds = %v, want %v", seconds, got, want)
		}
	}
}
