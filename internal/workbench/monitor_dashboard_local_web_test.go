//go:build js && wasm

package workbench

import (
	"testing"

	"motty/internal/i18n"
	"motty/internal/monitoring"
)

func TestDashboardWebPreservesUnavailableLocalTarget(t *testing.T) {
	state := &State{messages: i18n.EnglishMessages}
	local := state.dashboardLocalHost()
	if dashboardHostEligible(local) || dashboardCanOpenTerminal(local) {
		t.Fatal("the browser offered local monitoring or a local terminal from the dashboard")
	}
	if _, total, _ := state.dashboardPickerGroups(); total != 0 {
		t.Fatalf("the empty browser picker offers %d targets", total)
	}

	panel := monitoring.Panel{
		ID: "desktop-panel", Name: "From desktop", Hosts: []string{dashboardLocalHostID},
		Interval: 5, Retention: 60,
	}
	state.dashboard.panels = []monitoring.Panel{panel}
	state.dashboard.running = map[string]bool{panel.ID: true}
	state.reconcileDashboard()
	snapshot, ok := state.dashboard.engine.Summary(panel.ID, dashboardLocalHostID, 0)
	if !ok || snapshot.Status != monitoring.Unsupported {
		t.Fatalf("saved local target = %+v (found %v), want unsupported", snapshot, ok)
	}
	if state.dashboard.sources[dashboardLocalHostID] != nil {
		t.Fatal("browser started a source for the unavailable local target")
	}
	state.dashboard.editor.selected = panel.Hosts
	groups, _, _ := state.dashboardPickerGroups()
	if len(groups) != 1 || len(groups[0].missing) != 1 {
		t.Fatalf("browser editor did not preserve the unavailable selection: %+v", groups)
	}
}
