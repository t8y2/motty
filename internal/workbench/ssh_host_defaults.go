package workbench

import (
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
)

// The switches of Connection settings' "New SSH host defaults" group.
var (
	hitSettingsSSHDefaultX11        = tree.ID(settingsHits, "ssh-default-x11")
	hitSettingsSSHDefaultAgent      = tree.ID(settingsHits, "ssh-default-agent")
	hitSettingsSSHDefaultShareTabs  = tree.ID(settingsHits, "ssh-default-share-tabs")
	hitSettingsSSHDefaultNoHistory  = tree.ID(settingsHits, "ssh-default-no-history")
	hitSettingsSSHDefaultAutoRecord = tree.ID(settingsHits, "ssh-default-auto-record")
	// A default interval is one of the fixed presets; a custom interval is a
	// per-host choice.
	sshDefaultIdleKeepAliveChoices = idleKeepAliveChoices[:idleKeepAliveCustom]
)

// newSSHHostDefaults are the advanced options a new SSH host starts with: the
// New Host form fills them in, and a temporary host made from a target the user
// typed (a quick connection) takes them. A saved host keeps its own choices, so
// changing a default changes no existing host.
type newSSHHostDefaults struct {
	forwardX11, agentForward, shareTabs, noHistory, autoRecord bool
	idleKeepAlive                                              idleKeepAlivePreset
}

// sshOverrides records which of the options the new-SSH-host defaults set the
// user has changed on the form. A changed option is the user's: a protocol
// change neither takes it out nor puts the default back.
type sshOverrides struct {
	forwardX11, agentForward, shareTabs, noHistory, autoRecord, idleKeepAlive bool
	// forwardX11Value and agentForwardValue are the choices the user made for
	// the two switches mosh and Eternal Terminal clear; a plain SSH form
	// restores them instead of the default.
	forwardX11Value, agentForwardValue bool
}

// sshDefaultIdleKeepAlive is the preset a saved default interval names. The
// state file keeps seconds, so reordering the presets cannot change what a
// saved value means; an interval no preset offers is off.
func sshDefaultIdleKeepAlive(seconds int) idleKeepAlivePreset {
	for _, preset := range sshDefaultIdleKeepAliveChoices {
		if preset.duration() == time.Duration(seconds)*time.Second {
			return preset
		}
	}
	return idleKeepAliveOff
}

// applyTo gives a temporary SSH host the defaults, as saving the New Host form
// would: a mosh or Eternal Terminal session carries no X11 or agent forwarding
// and shares no connection between tabs.
func (defaults newSSHHostDefaults) applyTo(host *Host) {
	if !host.bootTerminal() {
		host.ForwardX11, host.AgentForward, host.ShareTabs = defaults.forwardX11, defaults.agentForward, defaults.shareTabs
	}
	host.NoHistory, host.AutoRecord = defaults.noHistory, defaults.autoRecord
	host.IdleKeepAlive = defaults.idleKeepAlive.duration()
}

// applySSHDefaults puts the new-SSH-host defaults into the New Host form while
// it is on SSH (on), or takes them out again when it moves to another protocol.
// Only what a default set and the user has not changed is touched: a box the
// user ticked or cleared, and an interval the user picked, stay as they are.
func (editor *hostEditor) applySSHDefaults(on bool) {
	defaults, touched := editor.sshDefaults, editor.sshOverrides
	if defaults == nil {
		return
	}
	for _, option := range []struct {
		field        *bool
		set, touched bool
	}{
		{&editor.forwardX11, defaults.forwardX11, touched.forwardX11},
		{&editor.agentForward, defaults.agentForward, touched.agentForward},
		{&editor.shareTabs, defaults.shareTabs, touched.shareTabs},
		{&editor.noHistory, defaults.noHistory, touched.noHistory},
		{&editor.autoRecord, defaults.autoRecord, touched.autoRecord},
	} {
		if option.set && !option.touched {
			*option.field = on
		}
	}
	if defaults.idleKeepAlive != idleKeepAliveOff && !touched.idleKeepAlive {
		editor.idleKeepAlive = idleKeepAliveOff
		if on {
			editor.idleKeepAlive = defaults.idleKeepAlive
		}
	}
}

// restoreSSHForwardingDefaults puts back the X11 and agent forwarding defaults
// that choosing mosh or Eternal Terminal cleared, when the form returns to a
// plain SSH terminal. An option the user changed is left as it is.
func (editor *hostEditor) restoreSSHForwardingDefaults() {
	defaults, touched := editor.sshDefaults, editor.sshOverrides
	if defaults == nil {
		return
	}
	if touched.forwardX11 {
		editor.forwardX11 = touched.forwardX11Value
	} else if defaults.forwardX11 {
		editor.forwardX11 = true
	}
	if touched.agentForward {
		editor.agentForward = touched.agentForwardValue
	} else if defaults.agentForward {
		editor.agentForward = true
	}
}

// chooseIdleKeepAlive takes the interval preset the form's select chose. A
// custom interval starts at one minute when nothing is typed yet.
func (editor *hostEditor) chooseIdleKeepAlive(preset idleKeepAlivePreset) {
	editor.idleKeepAlive = preset
	editor.sshOverrides.idleKeepAlive = true
	if preset == idleKeepAliveCustom && strings.TrimSpace(editor.idleInterval.String()) == "" {
		editor.idleInterval.Insert("1")
		editor.idleUnit = idleIntervalMinutes
	}
}

// paintSSHHostDefaultsSettings declares the group that sets newSSHHostDefaults,
// last on the Connection page so it pushes none of the existing groups down.
func (state *State) paintSSHHostDefaultsSettings(page *settingsPage) {
	m, tools := state.messages, state.messages.Tools
	defaults := &state.sshHostDefaults
	page.group(m.SettingsSSHNewHostDefaults, func() {
		page.hintRow(m.SettingsSSHNewHostDefaultsDescription)
		page.editing("default_ssh_forward_x11")
		page.toggleRow(tools.X11Forward, "", defaults.forwardX11, hitSettingsSSHDefaultX11)
		page.editing("default_ssh_agent_forward")
		page.toggleRow(tools.AgentForward, "", defaults.agentForward, hitSettingsSSHDefaultAgent)
		page.editing("default_ssh_share_tabs")
		page.toggleRow(tools.ShareTabs, "", defaults.shareTabs, hitSettingsSSHDefaultShareTabs)
		page.editing("default_ssh_no_history")
		page.toggleRow(m.History.HostNoRecord, "", defaults.noHistory, hitSettingsSSHDefaultNoHistory)
		page.editing("default_ssh_auto_record")
		page.toggleRow(tools.AutoRecord, "", defaults.autoRecord, hitSettingsSSHDefaultAutoRecord)
		page.editing("default_ssh_idle_seconds")
		settingsChoiceRow(page, tools.IdleKeepAliveField, "", &defaults.idleKeepAlive, sshDefaultIdleKeepAliveChoices, state.idleKeepAlivePresetLabel,
			func() { state.save() }, nil)
	})
}

// clickSSHHostDefaults flips one of the group's switches and saves.
func (state *State) clickSSHHostDefaults(id gfx.ID) bool {
	defaults := &state.sshHostDefaults
	var option *bool
	switch id {
	case hitSettingsSSHDefaultX11:
		option = &defaults.forwardX11
	case hitSettingsSSHDefaultAgent:
		option = &defaults.agentForward
	case hitSettingsSSHDefaultShareTabs:
		option = &defaults.shareTabs
	case hitSettingsSSHDefaultNoHistory:
		option = &defaults.noHistory
	case hitSettingsSSHDefaultAutoRecord:
		option = &defaults.autoRecord
	default:
		return false
	}
	*option = !*option
	state.save()
	return true
}
