package workbench

import "fmt"

func (state *State) paintVaultSSHAgentSettingsGroup(page *settingsPage) {
	m := state.messages
	description := m.VaultSSHAgentDescription
	if state.vaultSSHAgent != nil {
		description = fmt.Sprintf(m.VaultSSHAgentActiveFmt, state.vaultSSHAgent.Address())
	}
	page.groupAt(m.VaultSSHAgentToggle, m.SettingsGroupSecurity, func() {
		page.toggleRow(m.VaultSSHAgentToggle, description, state.vaultSSHAgentEnabled, hitVaultSSHAgentToggle)
	})
}
