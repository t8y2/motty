package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestAgentHostsDialogPicksHosts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)

	hostByLabel := func(label string) Host {
		t.Helper()
		for _, host := range state.hosts {
			if host.Label == label {
				return host
			}
		}
		t.Fatalf("no host %q in the catalog", label)
		return Host{}
	}
	prod, staging, router := hostByLabel("Production"), hostByLabel("Staging"), hostByLabel("Router")

	// The picker is reachable before any host is open: choosing is how hosts
	// first become open.
	var settingsCanvas gfx.Canvas
	state.Paint(&settingsCanvas, gfx.Size{Width: 1280, Height: 2400})
	if button, ok := hitByID(&settingsCanvas, hitAISetAgentHostsView); !ok || button.Disabled {
		t.Fatalf("Select hosts is missing or disabled with no host open (found=%v, disabled=%v)", ok, button.Disabled)
	}

	state.Click(hitAISetAgentHostsView)
	if state.modal != modalAgentHosts {
		t.Fatalf("Select hosts did not open the dialog (modal %v)", state.modal)
	}
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 900, Height: 700})
		return &canvas
	}
	card := func(canvas *gfx.Canvas, host Host) gfx.Hit {
		t.Helper()
		hit, ok := hitByID(canvas, hitAgentHostsList.At(int(host.ID)))
		if !ok {
			t.Fatalf("host %q is not listed in the dialog", host.Label)
		}
		if hit.Role != gfx.RoleCheckbox {
			t.Fatalf("host %q is not a checkbox (role %v)", host.Label, hit.Role)
		}
		return hit
	}
	savedHosts := func() []string {
		t.Helper()
		saved, _, err := loadState(options.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		return saved.AgentHosts
	}

	// Every SSH host is offered, whether or not it is open to agents.
	canvas := paint()
	for _, host := range []Host{prod, staging, router} {
		if hit := card(canvas, host); hit.Checked {
			t.Fatalf("host %q starts checked", host.Label)
		}
	}

	// Checking a card opens the host and saves the per-host choice.
	state.Click(hitAgentHostsList.At(int(prod.ID)))
	if state.modal != modalAgentHosts {
		t.Fatal("checking a host closed the dialog")
	}
	if !state.agentHosts[prod.CatalogID] || state.agentHosts[staging.CatalogID] || state.agentHosts[router.CatalogID] {
		t.Fatalf("after checking Production: %v", state.agentHosts)
	}
	if state.agentHostMode != agentHostModeFollow {
		t.Fatalf("mode = %v, want per-host", state.agentHostMode)
	}
	if got := savedHosts(); !slices.Equal(got, []string{prod.CatalogID}) {
		t.Fatalf("saved hosts = %v, want only %q", got, prod.CatalogID)
	}

	// The card reads back checked, the others still clear.
	canvas = paint()
	if hit := card(canvas, prod); !hit.Checked {
		t.Fatal("the checked host did not stay checked")
	}
	if hit := card(canvas, staging); hit.Checked {
		t.Fatal("an unchecked host became checked")
	}

	// Closing the dialog and choosing all hosts fills every card; unchecking
	// one takes the per-host choice again.
	state.Click(hitAgentHostsClose)
	if state.modal != modalNone {
		t.Fatal("Close did not close the dialog")
	}
	clickSettingsChoiceInRow(t, state, state.messages.AISettings.AgentHosts, state.messages.AISettings.AgentHostsAll)
	if state.agentHostMode != agentHostModeAll {
		t.Fatalf("mode = %v, want all hosts", state.agentHostMode)
	}
	state.Click(hitAISetAgentHostsView)
	canvas = paint()
	for _, host := range []Host{prod, staging, router} {
		if hit := card(canvas, host); !hit.Checked {
			t.Fatalf("host %q is not checked under All hosts", host.Label)
		}
	}
	state.Click(hitAgentHostsList.At(int(router.ID)))
	if state.agentHostMode != agentHostModeFollow {
		t.Fatalf("mode after unchecking a host = %v, want per-host", state.agentHostMode)
	}
	if state.agentHosts[router.CatalogID] || !state.agentHosts[prod.CatalogID] || !state.agentHosts[staging.CatalogID] {
		t.Fatalf("after unchecking Router: %v", state.agentHosts)
	}
	if got := savedHosts(); slices.Contains(got, router.CatalogID) ||
		!slices.Contains(got, prod.CatalogID) || !slices.Contains(got, staging.CatalogID) {
		t.Fatalf("saved hosts = %v, want Production and Staging open, Router closed", got)
	}
}

func TestAgentHostsDialogSearchKeepsAccess(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsMCP)
	var prod, router Host
	for _, host := range state.hosts {
		switch host.Label {
		case "Production":
			prod = host
		case "Router":
			router = host
		}
	}
	if prod.ID == 0 || router.ID == 0 {
		t.Fatal("sample hosts are missing")
	}

	state.Click(hitAISetAgentHostsView)
	state.Click(hitAgentHostsList.At(int(prod.ID)))
	editor := state.agentHostsEditor(hitAgentHostsQuery)
	if editor == nil {
		t.Fatal("the dialog search field is not editable")
	}
	editor.Insert("Router")
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 900, Height: 700})
	if _, ok := hitByID(&canvas, hitAgentHostsList.At(int(router.ID))); !ok {
		t.Fatal("searching hid the matching host")
	}
	if _, ok := hitByID(&canvas, hitAgentHostsList.At(int(prod.ID))); ok {
		t.Fatal("searching left a non-matching host in the list")
	}
	if !state.agentHosts[prod.CatalogID] {
		t.Fatal("searching changed a host's access")
	}

	// Checking a host the filter leaves only adds that host; the open host the
	// filter hides stays open.
	state.Click(hitAgentHostsList.At(int(router.ID)))
	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if !state.agentHosts[prod.CatalogID] || !state.agentHosts[router.CatalogID] {
		t.Fatalf("after checking Router under a filter: %v", state.agentHosts)
	}
	if !slices.Contains(saved.AgentHosts, prod.CatalogID) || !slices.Contains(saved.AgentHosts, router.CatalogID) {
		t.Fatalf("saved hosts = %v, want Production and Router open", saved.AgentHosts)
	}
}
