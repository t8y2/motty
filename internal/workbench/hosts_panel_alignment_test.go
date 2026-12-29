package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestHostsPanelHostLeadAlignsUngroupedAndGroupedRows(t *testing.T) {
	if got := hostsPanelHostLead(hostTreeRow{Kind: hostTreeHost, Depth: 0}); got != hostsPanelSidePad {
		t.Fatalf("ungrouped host lead = %v, want %v", got, hostsPanelSidePad)
	}
	if got := hostsPanelHostLead(hostTreeRow{Kind: hostTreeHost, Depth: 1}); got != hostsPanelGroupedHostLead {
		t.Fatalf("grouped host lead = %v, want %v", got, hostsPanelGroupedHostLead)
	}
}

func TestHostsPanelUngroupedHostAlignsWithSearchBox(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_one", Label: "devbox-gwz-1", Address: "10.0.0.1", User: "root", Port: 22},
	}
	state.nextHostID = 2
	state.hosts[0].normalizeEndpoint()
	state.hosts[0].finish()
	state.hostDataChanged()

	// Switch to the terminal page and open the session manager panel.
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = true
	state.hostsPanel.stale = true

	canvas, _ := paintedTexts(state)
	var searchHit gfx.Hit
	foundSearch := false
	for _, hit := range canvas.Hits() {
		if hit.ID == hitHostsPanelSearch {
			searchHit = hit
			foundSearch = true
			break
		}
	}
	if !foundSearch {
		t.Fatalf("search box hit target not found in hosts panel")
	}

	var hostLabelX float32
	foundHost := false
	body := state.hostsPanel.body
	for _, text := range canvas.Texts() {
		if text.Value == "devbox-gwz-1" &&
			text.Bounds.X >= body.X && text.Bounds.X < body.X+body.Width &&
			text.Bounds.Y >= body.Y && text.Bounds.Y < body.Y+body.Height {
			hostLabelX = text.Bounds.X
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("host label text not found in hosts panel body")
	}

	// Without groups, the host badge aligns with the search box left edge,
	// followed by an 8px gap before the host label.
	wantLabelX := searchHit.Bounds.X + hostsPanelBadge + 8
	if hostLabelX != wantLabelX {
		t.Fatalf("ungrouped host label X = %v, want %v (search X=%v, badge=%v)", hostLabelX, wantLabelX, searchHit.Bounds.X, hostsPanelBadge)
	}
}

func TestHostsPanelGroupedHostKeepsFolderAlignment(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, CatalogID: "host_one", Label: "devbox-gwz-1", Address: "10.0.0.1", User: "root", Port: 22, Group: "Prod"},
	}
	state.nextHostID = 2
	state.hosts[0].normalizeEndpoint()
	state.hosts[0].finish()
	state.hostDataChanged()

	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = true
	state.hostsPanel.stale = true

	canvas, _ := paintAt(state, gfx.Size{Width: 1700, Height: 950})
	var search, disclosure gfx.Hit
	for _, hit := range canvas.Hits() {
		switch hit.ID {
		case hitHostsPanelSearch:
			search = hit
		case state.hostsPanel.tree.DisclosureID(0):
			disclosure = hit
		}
	}
	if search.Bounds.Width == 0 || disclosure.Bounds.Width == 0 || disclosure.Bounds.X != search.Bounds.X {
		t.Errorf("group disclosure %v should align with the search box %v", disclosure.Bounds, search.Bounds)
	}
	body := state.hostsPanel.body
	var hostLabelX float32
	foundHost := false
	for _, text := range canvas.Texts() {
		if text.Value == "devbox-gwz-1" &&
			text.Bounds.X >= body.X && text.Bounds.X < body.X+body.Width &&
			text.Bounds.Y >= body.Y && text.Bounds.Y < body.Y+body.Height {
			hostLabelX = text.Bounds.X
			foundHost = true
			break
		}
	}
	if !foundHost {
		t.Fatalf("grouped host label text not found in hosts panel body")
	}

	// Grouped hosts sit at Depth=1: panel inset (8) + tree indent (20) + grouped lead (4) + badge (16) + gap (8).
	wantLabelX := search.Bounds.X + hostsPanelIndent + hostsPanelGroupedHostLead + hostsPanelBadge + 8
	if hostLabelX != wantLabelX {
		t.Fatalf("grouped host label X = %v, want %v (body X=%v)", hostLabelX, wantLabelX, body.X)
	}
}
