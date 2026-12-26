package workbench

import "motty/internal/vault"

// loadVaultIdentities brings the vault's data key into memory, asking the
// system store to unlock it when needed, and refreshes the identities that
// depend on the vault: stored keys, key files whose public half is named by a
// saved passphrase, and saved secrets still under the legacy layout. Use it for
// actions the user started; start-up and background work use
// tryLoadVaultIdentities.
func (state *State) loadVaultIdentities() error {
	return state.syncVaultIdentities(true)
}

// tryLoadVaultIdentities is loadVaultIdentities without asking to unlock a
// locked system store: a locked store returns vault.ErrKeystoreLocked.
func (state *State) tryLoadVaultIdentities() error {
	return state.syncVaultIdentities(false)
}

func (state *State) syncVaultIdentities(allowPrompt bool) error {
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return vault.ErrUnavailable
	}
	if vaultFile.NeedsConversion() {
		return vault.ErrNeedsConversion
	}
	if vaultFile.Len() == 0 {
		return nil
	}
	if !vaultFile.KeyLoaded() {
		var err error
		if allowPrompt {
			err = vaultFile.Prepare()
		} else {
			err = vaultFile.PrepareIfUnlocked()
		}
		if err != nil {
			return err
		}
	} else if state.secrets.identitiesLoaded {
		return nil
	}
	state.afterVaultKeyLoaded()
	return nil
}

// afterVaultKeyLoaded refreshes what the window derived from the vault once its
// data key is in memory.
func (state *State) afterVaultKeyLoaded() {
	_ = state.pruneTombstones()
	state.migrateSecretsToHosts(false)
	state.refreshPassphraseNamedIdentities()
	state.reloadStoredIdentities()
	state.secrets.identitiesLoaded = true
	if state.sync.waitingForVault {
		state.sync.waitingForVault = false
		state.scheduleSync()
	}
	state.reconcileSFTPServer()
	state.scheduleSFTPPoll()
}

// hostNeedsVaultIdentities reports whether connecting to host may read saved
// secrets from the vault: stored keys and key passphrases, proxy passwords,
// saved login passwords and one-time codes. Serial and ADB connections have no
// saved secrets of their own, and local shells never touch the vault.
func hostNeedsVaultIdentities(host Host) bool {
	if host.isLocal() {
		return false
	}
	return host.Protocol != protocolADB && host.Protocol != protocolSerial
}

// connectionNeedsVaultIdentities reports whether a connection to host, or to
// one of the jump hosts or the SSH gateway on its route, resolves keys from the
// vault.
func (state *State) connectionNeedsVaultIdentities(host Host) bool {
	if hostNeedsVaultIdentities(host) {
		return true
	}
	if chain, valid := state.hostCatalog.proxyChainFor(host); valid {
		for _, jump := range chain {
			if hostNeedsVaultIdentities(jump) {
				return true
			}
		}
	}
	if host.tunneled() && hostNeedsVaultIdentities(state.gatewayFor(host)) {
		return true
	}
	return false
}

// refreshPassphraseNamedIdentities re-inspects key files whose public half can
// only be read with the passphrase the vault keeps for them. They were listed
// without that name while the data key was not in memory.
func (state *State) refreshPassphraseNamedIdentities() {
	vaultFile := state.secrets.vault
	if vaultFile == nil {
		return
	}
	messages := state.keyMessages()
	for index := range state.identities {
		identity := &state.identities[index]
		if identity.Stored || identity.Error != "" || identity.Fingerprint != "" || !identity.Encrypted || identity.SecurityKey {
			continue
		}
		*identity = inspectIdentity(identity.ID, identity.Path, messages, vaultFile)
	}
}
