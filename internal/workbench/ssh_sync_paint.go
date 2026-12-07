package workbench

import "github.com/vivaui/viva/components"

// paintSSHSyncSettings is the group of Connection settings for the sync with the
// OpenSSH config. With several windows open they show and change the one the
// first window keeps.
func (state *State) paintSSHSyncSettings(page *settingsPage) {
	page.group(state.messages.SSHSync.Group, func() {
		state.paintSSHSyncRows(page)
	})
}

func (state *State) paintSSHSyncRows(page *settingsPage) {
	m := state.messages.SSHSync
	owner := state.syncLeader()
	owner.sshSyncLoad()
	on := owner.sshSync.file.Enabled
	page.toggleRow(m.ToggleRow, m.ToggleDescription, on, hitSettingsSSHSyncToggle)
	if !on {
		return
	}
	page.actionRow(m.FileRow, owner.sshConfigPathText(), false,
		components.ButtonAction{ID: hitSettingsSSHSyncFile, Label: m.FileChoose, Variant: components.ButtonOutline},
		components.ButtonAction{ID: hitSettingsSSHSyncReset, Label: m.FileReset, Variant: components.ButtonGhost})
	page.actionRow(m.NowRow, owner.sshSyncDescription(), false,
		components.ButtonAction{ID: hitSettingsSSHSyncNow, Label: m.NowButton, Variant: components.ButtonOutline})
}
