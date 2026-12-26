package workbench

import "fmt"

func (state *State) paintVaultSSHAgentSettingsGroup(page *settingsPage) {
	m := state.messages
	description := m.VaultSSHAgentDescription
	if state.vaultSSHAgent != nil {
		description = fmt.Sprintf(m.VaultSSHAgentActiveFmt, state.vaultSSHAgent.Address())
	}
	page.group("", func() {
		page.toggleRow(m.VaultSSHAgentToggle, description, state.vaultSSHAgentEnabled, hitVaultSSHAgentToggle)
	})
}
