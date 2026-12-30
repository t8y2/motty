package workbench

import (
	"maps"
	"slices"
	"strings"

	"motty/internal/vault"
)

// mergeAliases is, for each dropped host of merges, the ID of the host that
// stays, following a host that was itself folded into another.
func mergeAliases(merges []hostMerge) map[string]string {
	if len(merges) == 0 {
		return nil
	}
	aliases := make(map[string]string, len(merges))
	for _, merge := range merges {
		aliases[merge.dropped.CatalogID] = merge.kept.CatalogID
	}
	for dropped, kept := range aliases {
		for steps := 0; steps < len(aliases); steps++ {
			next, again := aliases[kept]
			if !again {
				break
			}
			kept = next
		}
		aliases[dropped] = kept
	}
	return aliases
}

// resolveMerged is the ID a reference to the host with id now means.
func (catalog *hostCatalog) resolveMerged(id string) string {
	if kept, ok := catalog.merged[id]; ok {
		return kept
	}
	return id
}

// foldMergedHosts brings everything that referred to a host that mergeSameHosts
// dropped over to the host that stayed: the routes and workspaces of saved, the
// hosts an agent may use, the tabs open in this window and the saved password.
// It returns saved with those references replaced; the slices it changes are
// copies, so what the caller loaded is untouched.
func (state *State) foldMergedHosts(saved savedState, merges []hostMerge) (savedState, error) {
	merges = slices.Clone(merges)
	slices.SortFunc(merges, func(a, b hostMerge) int {
		return strings.Compare(a.dropped.CatalogID, b.dropped.CatalogID)
	})
	state.merged = mergeAliases(merges)
	if err := state.moveMergedSecrets(merges); err != nil {
		state.merged = nil
		return saved, err
	}
	state.mergedHosts = true

	saved.Proxies = slices.Clone(saved.Proxies)
	for index := range saved.Proxies {
		saved.Proxies[index].TargetID = state.resolveMerged(saved.Proxies[index].TargetID)
		saved.Proxies[index].JumpID = state.resolveMerged(saved.Proxies[index].JumpID)
	}

	saved.WorkspaceTemplates = slices.Clone(saved.WorkspaceTemplates)
	for index, template := range saved.WorkspaceTemplates {
		commands := template.paneCommands()
		template.HostIDs = slices.Clone(template.HostIDs)
		valid := true
		for position, id := range template.HostIDs {
			resolved := state.resolveMerged(id)
			template.HostIDs[position] = resolved
			if slices.Contains(template.HostIDs[:position], resolved) {
				if host, found := state.hostByCatalogID(resolved); found && !workspaceHostRepeatable(host) {
					valid = false
					break
				}
			}
		}
		if !valid {
			continue
		}
		template.setPaneCommands(commands)
		if normalized, err := normalizeWorkspaceTemplate(template); err == nil {
			saved.WorkspaceTemplates[index] = normalized
		}
	}

	// Resolve the snapshot independently so a synced pane edit still
	// invalidates directories when the template is restored.
	saved.WorkspaceDirectories = maps.Clone(saved.WorkspaceDirectories)
	for id, dirs := range saved.WorkspaceDirectories {
		dirs.HostIDs = slices.Clone(dirs.HostIDs)
		for position, hostID := range dirs.HostIDs {
			dirs.HostIDs[position] = state.resolveMerged(hostID)
		}
		saved.WorkspaceDirectories[id] = dirs
	}

	for dropped, kept := range state.merged {
		if state.agentHosts[dropped] {
			delete(state.agentHosts, dropped)
			if state.agentHosts == nil {
				state.agentHosts = make(map[string]bool)
			}
			state.agentHosts[kept] = true
		}
	}

	if saved.Sync != nil {
		syncCopy := *saved.Sync
		syncChanged := false
		if syncCopy.SFTP != nil && syncCopy.SFTP.HostID != "" {
			if resolved := state.resolveMerged(syncCopy.SFTP.HostID); resolved != syncCopy.SFTP.HostID {
				sftpCopy := *syncCopy.SFTP
				sftpCopy.HostID = resolved
				syncCopy.SFTP = &sftpCopy
				syncChanged = true
			}
		}
		if len(syncCopy.Inactive) > 0 {
			inactiveCopy := slices.Clone(syncCopy.Inactive)
			for i := range inactiveCopy {
				if inactiveCopy[i].SFTP != nil && inactiveCopy[i].SFTP.HostID != "" {
					if resolved := state.resolveMerged(inactiveCopy[i].SFTP.HostID); resolved != inactiveCopy[i].SFTP.HostID {
						sftpCopy := *inactiveCopy[i].SFTP
						sftpCopy.HostID = resolved
						inactiveCopy[i].SFTP = &sftpCopy
						syncChanged = true
					}
				}
			}
			if syncChanged {
				syncCopy.Inactive = inactiveCopy
			}
		}
		if syncChanged {
			saved.Sync = &syncCopy
		}
	}
	if state.sync.kind == syncSFTP && state.sync.sftp.hostID != "" {
		state.sync.sftp.hostID = state.resolveMerged(state.sync.sftp.hostID)
	}
	for i := range state.syncInactive {
		if state.syncInactive[i].kind == syncSFTP && state.syncInactive[i].sftp.hostID != "" {
			state.syncInactive[i].sftp.hostID = state.resolveMerged(state.syncInactive[i].sftp.hostID)
		}
	}

	for _, merge := range merges {
		kept, ok := state.hostByCatalogID(state.resolveMerged(merge.dropped.CatalogID))
		if !ok {
			continue
		}
		for index := range state.sessions {
			if session := &state.sessions[index]; session.HostID == merge.dropped.ID && merge.dropped.ID != 0 {
				host := kept
				// A login the tab was asked for stays with it, as its
				// secrets do (moveMergedSecrets).
				if session.host.askedUser && session.host.PromptUsername == kept.PromptUsername && state.storedLogin(kept) == "" {
					host = hostWithAskedUser(kept, session.host.User)
				}
				session.HostID, session.host = kept.ID, host
				if session.conn == nil {
					session.Address = state.sessionAddress(host)
				}
			}
		}
	}
	return saved, nil
}

// moveMergedSecrets carries passwords, VNC system accounts and one-time codes
// to the surviving host without replacing its own secrets. VNC merges fail if
// their accounts cannot be carried over. Other protocols keep merging while
// the vault is unavailable, as they did before. The passwords of the logins
// the SSH username prompt was answered with (askedUserPasswordPart) move as well
// while the surviving host still names no login, and are removed from the
// dropped host either way, so none is left behind.
func (state *State) moveMergedSecrets(merges []hostMerge) error {
	hasVNC := false
	for _, merge := range merges {
		if merge.dropped.Protocol == protocolVNC {
			hasVNC = true
			break
		}
	}
	if state.secrets.vault == nil {
		if hasVNC {
			return vault.ErrUnavailable
		}
		return nil
	}
	var changes, dropped []vault.Change
	names, err := state.secrets.vault.Names()
	if err != nil && hasVNC {
		return err
	}
	for _, merge := range merges {
		kept := state.resolveMerged(merge.dropped.CatalogID)
		parts := []string{hostPasswordPart, hostOTPPart, hostLoginPasswordPart, hostPasswordClaimPart}
		survivor, ok := state.hostByCatalogID(kept)
		if !ok {
			survivor = merge.kept
		}
		for _, name := range names {
			if !strings.HasPrefix(name, hostSecretName(merge.dropped.CatalogID, hostPasswordPart+":")) {
				continue
			}
			if state.storedLogin(survivor) == "" {
				parts = append(parts, strings.TrimPrefix(name, hostSecretName(merge.dropped.CatalogID, "")))
			}
			dropped = append(dropped, vault.Change{Name: name, Delete: true})
		}
		if merge.dropped.Protocol == protocolVNC {
			prefix := hostSecretName(merge.dropped.CatalogID, "vnc-system-password:")
			for _, name := range names {
				if account, ok := strings.CutPrefix(name, prefix); ok {
					parts = append(parts, vncSystemPasswordPart(account))
				}
			}
		}
		for _, part := range parts {
			value, found, err := state.secrets.vault.Get(hostSecretName(merge.dropped.CatalogID, part))
			if err != nil {
				if merge.dropped.Protocol == protocolVNC {
					return err
				}
				continue
			}
			if !found {
				continue
			}
			changes = append(changes, vault.Change{Name: hostSecretName(kept, part), Value: value})
		}
	}
	if len(changes) > 0 {
		if _, err := state.secrets.vault.ApplyMissingWithCommit(changes, func(int) error { return nil }); err != nil {
			if hasVNC {
				return err
			}
			// What could not be carried over stays where it was.
			return nil
		}
	}
	if len(dropped) > 0 {
		_ = state.secrets.vault.Apply(dropped)
	}
	return nil
}
