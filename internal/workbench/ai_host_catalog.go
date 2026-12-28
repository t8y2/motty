package workbench

import (
	"context"
	"reflect"
	"slices"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

var _ gate.HostManageBackend = (*aiBackend)(nil)

// QueryHosts reads the saved host catalog for the in-app assistant. It uses the
// window's live state so an edit made a moment earlier is already visible and
// never touches a secret.
func (b *aiBackend) QueryHosts(ctx context.Context, a tools.HostQueryArgs) (string, error) {
	return aiCall(b.state, ctx, func() (string, error) {
		return queryHostCatalog(b.state.snapshot(), a), nil
	})
}

// EditHost changes the saved host catalog from the in-app assistant. The gate
// asks the user before this is called in Agent mode; the edit is then written
// through the window's own configuration path so open tabs, the host page and
// the other windows stay in step.
func (b *aiBackend) EditHost(ctx context.Context, a tools.HostEditArgs) (string, error) {
	return aiCall(b.state, ctx, func() (string, error) {
		return b.state.editHostCatalog(a)
	})
}

func queryHostCatalog(saved savedState, a tools.HostQueryArgs) string {
	switch a.Action {
	case "groups":
		return hostGroupsJSON(saved, a)
	case "read":
		return hostReadJSON(saved, a)
	}
	return hostListJSON(saved, a)
}

func (state *State) editHostCatalog(a tools.HostEditArgs) (string, error) {
	if !state.hasStore() {
		return hostFailureJSON("storage_error", "the configuration store is unavailable"), nil
	}
	if state.modal == modalNewHost {
		return hostFailureJSON("conflict", "finish the open host dialog in Motty before changing the saved host catalog"), nil
	}
	previous := state.snapshot()
	edited := cloneCatalogState(previous)
	outcome := applyHostEdit(&edited, a, state.hostCatalogConnected)
	if outcome.status != "saved" {
		return outcome.JSON(), nil
	}
	if !hostCatalogChanged(previous, edited) {
		return outcome.JSON(), nil
	}

	kept := make(map[string]bool, len(edited.Hosts))
	for _, host := range edited.Hosts {
		kept[host.ID] = true
	}
	var deleted []Host
	for _, host := range state.hosts {
		if !kept[host.CatalogID] {
			deleted = append(deleted, host)
		}
	}
	if len(deleted) > 0 {
		if !state.flushNoteDraft() {
			return hostFailureJSON("conflict", "a note draft could not be saved; try again before deleting a host"), nil
		}
		if err := state.deleteHostSecrets(deleted); err != nil {
			return hostFailureJSON("storage_error", "%s", err.Error()), nil
		}
		for _, host := range deleted {
			state.unlinkNoteHost(host.CatalogID)
		}
	}

	oldHosts := slices.Clone(state.hosts)
	state.applyEditedHostCatalog(edited, oldHosts)
	if err := state.saveWithResult(); err != nil {
		_ = state.refreshShared()
		state.invalidateWindow()
		return hostFailureJSON("storage_error", "the saved host catalog could not be saved: %s", err.Error()), nil
	}
	state.invalidateWindow()
	return outcome.JSON(), nil
}

func hostCatalogChanged(previous, edited savedState) bool {
	return !reflect.DeepEqual(previous.Hosts, edited.Hosts) ||
		!reflect.DeepEqual(previous.HostGroups, edited.HostGroups) ||
		!reflect.DeepEqual(previous.Proxies, edited.Proxies) ||
		!reflect.DeepEqual(previous.AgentHosts, edited.AgentHosts) || !reflect.DeepEqual(previous.AgentFTPHosts, edited.AgentFTPHosts)
}

func (state *State) hostCatalogConnected(catalogID string) bool {
	var host Host
	found := false
	for _, candidate := range state.hosts {
		if candidate.CatalogID == catalogID {
			host, found = candidate, true
			break
		}
	}
	if !found {
		return false
	}
	for index := range state.sessions {
		if state.sessions[index].HostID == host.ID {
			return true
		}
	}
	for _, forward := range state.forwards {
		if forward.matchesHost(host) && !state.endpointShared(host, host.ID) {
			return true
		}
	}
	for _, tunnel := range state.forwardTunnels {
		if tunnel.host.ID == host.ID {
			return true
		}
	}
	return false
}

// applyEditedHostCatalog replaces the live catalog fields from an edited
// snapshot, keeping each existing host's run-local number and bringing open
// tabs, forwards and proxy routes along with the changed records.
func (state *State) applyEditedHostCatalog(edited savedState, oldHosts []Host) {
	known := make(map[string]uint32, len(state.hosts))
	for _, host := range state.hosts {
		if host.CatalogID != "" {
			known[host.CatalogID] = host.ID
		}
	}
	hosts, next := decodeHosts(edited.Hosts, known, state.nextHostID)
	state.hosts = hosts
	state.nextHostID = next

	oldByID := make(map[string]Host, len(oldHosts))
	for _, old := range oldHosts {
		oldByID[old.CatalogID] = old
	}
	for index := range state.hosts {
		// Login steps are device-local and are not part of the shared host record.
		state.hosts[index].loginSteps = edited.LoginSteps[state.hosts[index].CatalogID]
		updated := state.hosts[index]
		old, existed := oldByID[updated.CatalogID]
		if existed && !reflect.DeepEqual(savedHostFromHost(old), savedHostFromHost(updated)) {
			state.replaceHost(index, old, updated)
		}
	}

	state.hostGroups = state.hostGroups[:0]
	for _, entry := range edited.HostGroups {
		name := normalizeHostGroupPath(entry.Name)
		if name == "" || state.hostGroupIndex(name) >= 0 {
			continue
		}
		state.hostGroups = append(state.hostGroups, hostGroup{
			Name: name, Expanded: !entry.Collapsed, Explicit: entry.Explicit,
			Pinned: entry.Pinned, Order: max(0, entry.Order), HostGap: max(0, entry.HostGap),
		})
	}
	state.agentHosts = edited.agentPermissions()
	state.restoreProxies(edited.Proxies)
	state.hostDataChanged()
}
