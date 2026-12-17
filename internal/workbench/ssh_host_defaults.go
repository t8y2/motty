package workbench

import "github.com/vivaui/viva/gfx"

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

// normalized keeps a preset this build offers; anything else, such as a value
// a damaged or newer state file carries, is off.
func (defaults newSSHHostDefaults) normalized() newSSHHostDefaults {
	if defaults.idleKeepAlive >= idleKeepAliveCustom {
		defaults.idleKeepAlive = idleKeepAliveOff
	}
	return defaults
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
// Only what a default set is touched: a box the user ticked that no default
// sets stays as it is, and so does an interval the user picked instead of the
// default one.
func (editor *hostEditor) applySSHDefaults(on bool) {
	defaults := editor.sshDefaults
	if defaults == nil {
		return
	}
	for _, option := range []struct {
		field *bool
		set   bool
	}{
		{&editor.forwardX11, defaults.forwardX11},
		{&editor.agentForward, defaults.agentForward},
		{&editor.shareTabs, defaults.shareTabs},
		{&editor.noHistory, defaults.noHistory},
		{&editor.autoRecord, defaults.autoRecord},
	} {
		if option.set {
			*option.field = on
		}
	}
	if defaults.idleKeepAlive != idleKeepAliveOff {
		switch {
		case on && editor.idleKeepAlive == idleKeepAliveOff:
			editor.idleKeepAlive = defaults.idleKeepAlive
		case !on && editor.idleKeepAlive == defaults.idleKeepAlive:
			editor.idleKeepAlive = idleKeepAliveOff
		}
	}
}

// restoreSSHForwardingDefaults puts back the X11 and agent forwarding defaults
// that choosing mosh or Eternal Terminal cleared, when the form returns to a
// plain SSH terminal.
func (editor *hostEditor) restoreSSHForwardingDefaults() {
	if defaults := editor.sshDefaults; defaults != nil {
		editor.forwardX11 = editor.forwardX11 || defaults.forwardX11
		editor.agentForward = editor.agentForward || defaults.agentForward
	}
}

// paintSSHHostDefaultsSettings declares the group that sets newSSHHostDefaults.
func (state *State) paintSSHHostDefaultsSettings(page *settingsPage) {
	m, tools := state.messages, state.messages.Tools
	defaults := &state.sshHostDefaults
	page.group(m.SettingsSSHNewHostDefaults, func() {
		page.hintRow(m.SettingsSSHNewHostDefaultsDescription)
		page.toggleRow(tools.X11Forward, "", defaults.forwardX11, hitSettingsSSHDefaultX11)
		page.toggleRow(tools.AgentForward, "", defaults.agentForward, hitSettingsSSHDefaultAgent)
		page.toggleRow(tools.ShareTabs, "", defaults.shareTabs, hitSettingsSSHDefaultShareTabs)
		page.toggleRow(m.History.HostNoRecord, "", defaults.noHistory, hitSettingsSSHDefaultNoHistory)
		page.toggleRow(tools.AutoRecord, "", defaults.autoRecord, hitSettingsSSHDefaultAutoRecord)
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
