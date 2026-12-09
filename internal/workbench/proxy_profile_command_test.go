package workbench

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
)

func TestProxyProfileCommandConsentIsLocalAndFollowsTheReviewedCommand(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	const original = "connector %h %p %r %%"
	state.openProxyProfileDialog("")
	state.proxyProfileForm.kind = sshconn.ProxyCommand
	typeInto(state, hitProxyProfileName, "Gateway")
	typeInto(state, hitProxyProfileAddress, original)
	state.Click(hitProxyProfileSubmit)
	if len(state.proxyProfiles) != 1 || state.modal != modalNone {
		t.Fatalf("command profile not saved: %q", state.proxyProfileForm.dialogError)
	}
	id := state.proxyProfiles[0].ID
	useProxyProfile(t, state, 0, id)
	host := state.hosts[0]
	check := func(s *State, want string, confirmed bool) {
		t.Helper()
		proxy := s.proxyForHost(host)
		if proxy == nil || proxy.Kind != sshconn.ProxyCommand || proxy.Command != want || (proxy.Err == nil) != confirmed {
			t.Fatalf("command %q, confirmed %t: proxy %+v", want, confirmed, proxy)
		}
	}
	check(newTestState(t, options), original, true)
	exported, err := state.buildHostCatalogDocument([]Host{host}, true)
	if err != nil || exported.Version != hostCatalogCommandProfileVersion {
		t.Fatalf("command profile catalog version = %d, error = %v", exported.Version, err)
	}
	data, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	exported, err = parseHostCatalogDocument(data)
	if err != nil {
		t.Fatal(err)
	}
	importer := newTestState(t, freshOptions(t))
	if added, _, err := importer.applyHostCatalogWithSecrets(exported); err != nil || added != 1 {
		t.Fatalf("import command profile: added %d, error %v", added, err)
	}
	check(importer, original, false)
	document, err := state.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	other := newTestState(t, testOptions(t))
	if _, err := other.applyBackup(document); err != nil {
		t.Fatal(err)
	}
	check(other, original, false)
	other.openProxyProfileDialog(id)
	other.Click(hitProxyProfileSubmit)
	check(other, original, true)

	const replacement = "other-connector %h %p"
	state.openProxyProfileDialog(id)
	state.proxyProfileForm.address = *text.NewEditor(replacement)
	state.Click(hitProxyProfileSubmit)
	check(state, replacement, true)
	updated, err := state.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.applyBackup(updated); err != nil {
		t.Fatal(err)
	}
	check(other, replacement, false)
	if _, err := other.applyBackup(document); err != nil {
		t.Fatal(err)
	}
	check(other, original, false)
}

func TestAgentRefusesEvenALocallyConfirmedProxyProfileCommand(t *testing.T) {
	world := newAgentWorld(t)
	profile := proxyProfile{ID: "prof_connector", Name: "Gateway", Kind: sshconn.ProxyCommand, Address: "connector %h %p", commandConfirmed: true}
	world.catalog.proxyProfiles = []proxyProfile{profile}
	host := &world.catalog.hosts[0]
	host.ProxyProfile = profile.ID
	conn, err := world.backend().dial(t.Context(), *host)
	if conn != nil {
		conn.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "does not run for agents") {
		t.Fatalf("agent connection with a command profile: %v", err)
	}
}

func TestProxyProfileMalformedCommandCannotFallBackToDirect(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	host := state.hosts[0]
	host.ProxyProfile = "prof_gateway"
	host.ProxyBypass = "localhost"
	for _, command := range []string{"", "connector %x", "connector\n"} {
		state.restoreProxyProfiles(savedState{ProxyProfiles: []savedProxyProfile{
			{ID: host.ProxyProfile, Name: "Gateway", Kind: "command", Address: command},
		}})
		p := state.proxyForHost(host)
		want := sshconn.CheckProxyCommand(command)
		if p == nil || !p.Uses("host.example:22") || p.Err == nil || p.Err.Error() != want.Error() {
			t.Fatalf("malformed command %q must block this route: %+v", command, p)
		}
		if p.Uses("localhost:22") {
			t.Fatal("the host's explicit bypass was lost")
		}
	}
}

func TestProxyProfileCommandValidatesTokensAndHasNoEndpointProbe(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	state.openProxyProfileDialog("")
	clickPageLabel(t, state, gfx.RoleRadio, state.messages.Tools.ProxyCommand)
	if state.proxyProfileForm.kind != sshconn.ProxyCommand {
		t.Fatalf("command choice selected kind %v", state.proxyProfileForm.kind)
	}
	typeInto(state, hitProxyProfileName, "Gateway")
	typeInto(state, hitProxyProfileAddress, "connector %x")
	state.Click(hitProxyProfileSubmit)
	if state.modal != modalProxyProfile || state.proxyProfileForm.dialogError != state.messages.Tools.ProxyErrorCommand {
		t.Fatalf("invalid command error = %q", state.proxyProfileForm.dialogError)
	}
	state.proxyProfileForm.address = *text.NewEditor("connector %h %p")
	run := state.proxyProfileForm.testRun
	state.testProxyProfile()
	if state.proxyProfileForm.testRunning || state.proxyProfileForm.testRun != run {
		t.Fatal("the draft command started an endpoint probe")
	}
}

func TestProxyProfileManualRouteOnlyCopiesAReviewedCommand(t *testing.T) {
	for _, tc := range []struct {
		name            string
		confirmed       bool
		alreadySelected bool
	}{
		{name: "choose unreviewed profile"},
		{name: "choose reviewed profile", confirmed: true},
		{name: "already using unreviewed profile", alreadySelected: true},
		{name: "already using reviewed profile", confirmed: true, alreadySelected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, options := proxyWorld(t)
			state := newTestState(t, options)
			p := proxyProfile{ID: "prof_gateway", Name: "Gateway", Kind: sshconn.ProxyCommand, Address: "connector %h %p", commandConfirmed: tc.confirmed}
			state.proxyProfiles = []proxyProfile{p}
			if tc.alreadySelected {
				state.hosts[0].ProxyProfile = p.ID
			}
			state.openEditHostID(state.hosts[0].ID)
			state.Click(hitHostProxyConfigure)
			choose := func(label string) {
				t.Helper()
				clickPageLabel(t, state, gfx.RoleCombobox, state.messages.ProxyProfiles.ProfileLabel)
				clickPageLabel(t, state, gfx.RoleOption, label)
			}
			if !tc.alreadySelected {
				choose(state.proxyProfileChoiceLabel(p.ID))
			}
			choose(state.messages.ProxyProfiles.Manual)
			state.Click(hitOutboundProxySubmit)
			if tc.confirmed {
				if state.modal != modalNewHost || state.editor.proxy == nil || state.editor.proxy.address != p.Address {
					t.Fatalf("reviewed command was not copied: %+v", state.editor.proxy)
				}
			} else if state.modal != modalOutboundProxy || state.proxyForm.address.String() != "" || state.proxyForm.dialogError != state.messages.Tools.ProxyErrorCommand {
				t.Fatalf("an unreviewed command became a manual route: draft %q, saved %+v", state.proxyForm.address.String(), state.editor.proxy)
			}
		})
	}
}
