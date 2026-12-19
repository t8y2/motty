package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func workspaceDraftHostID(index int) gfx.ID {

	return hitWorkspaceDraftHostList.At(index + 1)
}

func hostCatalogIDs(hosts []Host) []string {
	ids := make([]string, len(hosts))
	for index := range hosts {
		ids[index] = hosts[index].CatalogID
	}
	return ids
}

// draftGroupedHosts gives the state one local-shell companion and hosts across
// three groups, in catalog order, so grouping has something to rearrange.
func draftGroupedHosts(t *testing.T, state *State) {
	t.Helper()
	state.hosts = nil
	specs := []struct {
		id    uint32
		cata  string
		label string
		group string
	}{
		{1, "host_omega", "Omega", "Zeta"},
		{2, "host_alpha", "Alpha", ""},
		{3, "host_beta", "Beta", "Servers"},
		{4, "host_gamma", "Gamma", "Servers"},
		{5, "host_delta", "Delta", "Network"},
	}
	for _, spec := range specs {
		host := Host{
			ID: spec.id, CatalogID: spec.cata, Label: spec.label,
			Address: spec.cata + ".example.com", Port: 22, Group: spec.group,
		}
		host.finish()
		state.hosts = append(state.hosts, host)
	}
}
