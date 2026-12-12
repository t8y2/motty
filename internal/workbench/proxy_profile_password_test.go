package workbench

import (
	"testing"

	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
)

func TestProxyProfilePasswordRequiresTheSameRouteAndLogin(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	id := addProxyProfile(t, state, "Office", "one.example:1080", "alice", "dummy-password")
	state.openProxyProfileDialog(id)
	if state.proxyProfileForm.password.String() != "" {
		t.Fatal("a saved password was copied into an editable draft")
	}
	host := Host{ProxyProfile: id}
	original := state.proxyProfiles[0]
	for _, alter := range []func(*proxyProfile){
		func(p *proxyProfile) { p.Kind = sshconn.ProxyHTTPConnect },
		func(p *proxyProfile) { p.Address = "two.example:1080" },
		func(p *proxyProfile) { p.User = "bob" },
	} {
		p := original
		alter(&p)
		state.proxyProfiles[0] = p
		if proxy := state.proxyForHost(host); proxy == nil || proxy.Password != "" {
			t.Fatal("a changed proxy identity received the previous identity's password")
		}
		if state.proxyProfileTestRoute(p).Password != "" {
			t.Fatal("the test route reused a password for a different identity")
		}
	}
	original.Name = "Renamed"
	state.proxyProfiles[0] = original
	if proxy := state.proxyForHost(host); proxy == nil || proxy.Password != "dummy-password" {
		t.Fatal("renaming the profile lost the password for an unchanged identity")
	}
	if state.proxyProfileTestRoute(original).Password != "dummy-password" {
		t.Fatal("testing an unchanged identity lost its stored password")
	}
}

func TestProxyProfileRestoredCommandNeverUsesALegacyPasswordForANewProxy(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	const id = "prof_review"
	const legacy = "proxy-profile:prof_review:password"
	if err := state.secrets.vault.Set(legacy, "dummy-legacy"); err != nil {
		t.Fatal(err)
	}
	state.proxyProfiles = []proxyProfile{{ID: id, Name: "Old", Kind: sshconn.ProxyHTTPConnect, Address: "old.example:3128", User: "alice"}}
	state.save()
	source := newTestState(t, testOptions(t))
	source.proxyProfiles = []proxyProfile{{ID: id, Name: "Office", Kind: sshconn.ProxyCommand, Address: "connector %h %p"}}
	document, err := source.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.applyBackup(document); err != nil {
		t.Fatal(err)
	}
	state.openProxyProfileDialog(id)
	form := &state.proxyProfileForm
	form.kind = sshconn.ProxyHTTPConnect
	form.address = *text.NewEditor("new.example:3128")
	form.user = *text.NewEditor("alice")
	draft, valid := state.proxyProfileFromForm()
	if !valid || state.proxyProfileTestRoute(draft).Password != "" {
		t.Fatal("the test route used an old password before saving the draft")
	}
	state.Click(hitProxyProfileSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving new proxy: %q", form.dialogError)
	}
	if proxy := state.proxyForHost(Host{ProxyProfile: id}); proxy == nil || proxy.Password != "" {
		t.Fatal("a restored profile reused an unbound legacy password")
	}
	if value, found, err := state.secrets.vault.Get(legacy); err != nil || !found || value != "dummy-legacy" {
		t.Fatal("the unconfirmed legacy password must be kept for an explicit decision")
	}
	state.openProxyProfileDialog(id)
	if !state.proxyProfileForm.hasLegacyPassword {
		t.Fatal("the profile editor did not offer to bind the older password")
	}
	state.Click(hitProxyProfileUseLegacy)
	if state.modal != modalNone {
		t.Fatalf("confirming the older login: %q", form.dialogError)
	}
	if proxy := state.proxyForHost(Host{ProxyProfile: id}); proxy == nil || proxy.Password != "dummy-legacy" {
		t.Fatal("explicit confirmation did not bind the chosen login")
	}
	if _, found, err := state.secrets.vault.Get(legacy); err != nil || found {
		t.Fatal("the unbound copy remained after confirmation")
	}
}

func TestProxyProfileSyncKeepsASecretWithItsOriginalLogin(t *testing.T) {
	_, options := proxyWorld(t)
	source := newTestState(t, options)
	id := addProxyProfile(t, source, "Office", "one.example:1080", "alice", "dummy-first")
	document, err := source.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	receiver := newTestState(t, freshOptions(t))
	if _, err := receiver.mergeRemote(document, false); err != nil {
		t.Fatal(err)
	}
	host := Host{ProxyProfile: id}
	if p := receiver.proxyForHost(host); p == nil || p.Password != "dummy-first" {
		t.Fatal("sync did not carry the matching login")
	}
	source.openProxyProfileDialog(id)
	source.proxyProfileForm.address = *text.NewEditor("two.example:1080")
	source.Click(hitProxyProfileSubmit)
	next, err := source.backupDocument()
	if err != nil {
		t.Fatal(err)
	}
	// A peer may have records before it receives the corresponding vault changes.
	next.Secrets = nil
	if _, err := receiver.mergeRemote(next, false); err != nil {
		t.Fatal(err)
	}
	if p := receiver.proxyForHost(host); p == nil || p.Address != "two.example:1080" || p.Password != "" {
		t.Fatal("syncing a changed route reused its former credential")
	}
}

func TestProxyProfileLockedVaultBlocksTestingAndPreservesLegacyPassword(t *testing.T) {
	_, options := proxyWorld(t)
	state := newTestState(t, options)
	id := addProxyProfile(t, state, "Office", "one.example:1080", "alice", "dummy-password")
	v := state.secrets.vault
	old := legacyProxyProfileSecretName(id)
	if err := v.Set(old, "dummy-legacy"); err != nil {
		t.Fatal(err)
	}
	state.openProxyProfileDialog(id)
	if err := v.LegacyForTests("dummy-vault-password"); err != nil {
		t.Fatal(err)
	}
	v.DropKeyForTests()
	p := state.proxyProfiles[0]
	if proxy := state.proxyForHost(Host{ProxyProfile: id}); proxy == nil || proxy.Err == nil || proxy.Password != "" {
		t.Fatal("a locked vault allowed the saved login")
	}
	state.testProxyProfile()
	if state.proxyProfileForm.testRunning || state.proxyProfileForm.dialogError == "" {
		t.Fatal("a test started with an unreadable saved login")
	}
	state.Click(hitProxyProfileUseLegacy)
	if state.modal != modalProxyProfile || state.proxyProfileForm.dialogError == "" {
		t.Fatal("migration continued with the vault locked")
	}
	if err := v.ConvertLegacy("dummy-vault-password"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{old, p.passwordSecretName()} {
		if _, found, err := v.Get(name); err != nil || !found {
			t.Fatal("a locked operation lost a saved credential")
		}
	}
}
