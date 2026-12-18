package workbench

import "github.com/vivaui/viva/components"

// paintSSHSyncSettings is the group of Connection settings for the sync with the
// OpenSSH config. With several windows open they show and change the one the
// first window keeps.
// paintSSHSyncSettings paints the SSH config sync's rows in the section they
// are declared in, SSH integration.
func (state *State) paintSSHSyncSettings(page *settingsPage) {
	if browserPlatform() {
		// A page has no local OpenSSH config file to sync with.
		return
	}
	m := state.messages.SSHSync
	owner := state.syncLeader()
	owner.sshSyncLoad()
	view := &owner.sshSync
	on := view.file.Enabled
	page.toggleRow(m.ToggleRow, m.ToggleDescription, on, hitSettingsSSHSyncToggle)
	page.actionRow(m.FileRow, owner.sshConfigPathText(), !on,
		components.ButtonAction{ID: hitSettingsSSHSyncFile, Label: m.FileChoose, Variant: components.ButtonDefault},
		components.ButtonAction{ID: hitSettingsSSHSyncReset, Label: m.FileReset, Variant: components.ButtonGhost})
	page.actionRow(m.NowRow, owner.sshSyncDescription(), !on,
		components.ButtonAction{ID: hitSettingsSSHSyncNow, Label: m.NowButton, Variant: components.ButtonDefault})
}
