package workbench

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/vault"
	"motty/internal/xlsx"
)

func openExportTestVault(t *testing.T) *vault.Vault {
	t.Helper()
	opened, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), &memKeys{})
	if err != nil {
		t.Fatalf("vault.Open: %v", err)
	}
	return opened
}

func testCatalogHost(id uint32, catalogID, label, group, address, user string, port uint16, encoding string) Host {
	host := Host{
		ID:        id,
		CatalogID: catalogID,
		Label:     label,
		Group:     group,
		Address:   address,
		User:      user,
		Port:      port,
		Protocol:  protocolSSH,
		Auth:      authPassword,
		Encoding:  encoding,
	}
	host.finish()
	return host
}

func TestHostCatalogEncryptedRoundTripPreservesGroupJumpRoutesPasswordAndEncoding(t *testing.T) {
	src := newTestState(t, Options{})
	src.secrets.vault = openExportTestVault(t)

	bastion := testCatalogHost(1, "host_bastion", "Bastion", "Infra/Jump", "jump.example", "ops", 22, "")
	mid := testCatalogHost(2, "host_mid", "Mid Hop", "Infra/Jump", "mid.example", "ops", 2222, "GB18030")
	app := testCatalogHost(3, "host_app", "App Server", "Prod/Web", "10.0.0.10", "deploy", 22, "GBK")
	cred := credential{ID: "cred_shared", Name: "Shared Login", User: "deploy"}
	app.Credential = cred.ID

	src.hosts = []Host{bastion, mid, app}
	src.nextHostID = 4
	src.credentials = []credential{cred}
	src.hostGroups = []hostGroup{
		{Name: "Infra", Expanded: true, Explicit: true, Order: 0},
		{Name: "Infra/Jump", Expanded: false, Explicit: true, Pinned: true, Order: 1, HostGap: 2},
		{Name: "Prod", Expanded: true, Explicit: true, Order: 2},
		{Name: "Prod/Web", Expanded: false, Explicit: true, Order: 3, HostGap: 1},
	}
	src.proxies = []proxyRecord{
		{ID: 10, TargetID: mid.ID, JumpID: bastion.ID, Stopped: true},
		{ID: 11, TargetID: app.ID, JumpID: mid.ID, ViaShell: true, Relay: "ncat %h %p"},
	}
	src.hostDataChanged()
	src.refreshProxies()

	bastionSecret, _ := hostPasswordSecretName(bastion)
	midSecret, _ := hostPasswordSecretName(mid)
	if err := src.secrets.vault.Apply([]vault.Change{
		{Name: bastionSecret, Value: "bastion-secret"},
		{Name: midSecret, Value: "mid-secret"},
		{Name: credentialSecretName(cred.ID), Value: "shared-secret"},
	}); err != nil {
		t.Fatalf("seed vault: %v", err)
	}

	doc, err := src.buildHostCatalogDocument(src.exportedHosts(), true)
	if err != nil {
		t.Fatalf("buildHostCatalogDocument: %v", err)
	}
	if len(doc.Proxies) != 2 {
		t.Fatalf("exported proxies = %d, want 2", len(doc.Proxies))
	}
	for _, route := range doc.Proxies {
		if route.ID != 0 {
			t.Fatalf("exported route kept window-local ID %d", route.ID)
		}
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	parsed, err := parseHostCatalogDocument(raw)
	if err != nil {
		t.Fatalf("parseHostCatalogDocument: %v", err)
	}

	dst := newTestState(t, Options{})
	dst.secrets.vault = openExportTestVault(t)
	added, duplicates, err := dst.applyHostCatalogWithSecrets(parsed)
	if err != nil || added != 3 || duplicates != 0 {
		t.Fatalf("applyHostCatalogWithSecrets = (%d, %d, %v), want (3, 0, nil)", added, duplicates, err)
	}

	gotGroupIdx := dst.hostGroupIndex("Infra/Jump")
	if gotGroupIdx < 0 {
		t.Fatal("missing Infra/Jump group after import")
	}
	gotGroup := dst.hostGroups[gotGroupIdx]
	if gotGroup.Expanded || !gotGroup.Explicit || !gotGroup.Pinned || gotGroup.HostGap != 2 {
		t.Fatalf("Infra/Jump group = %+v, want collapsed explicit pinned HostGap=2", gotGroup)
	}

	gotBastion, ok := dst.hostByCatalogID("host_bastion")
	if !ok || gotBastion.Group != "Infra/Jump" {
		t.Fatalf("gotBastion = %+v (ok=%v)", gotBastion, ok)
	}
	gotMid, ok := dst.hostByCatalogID("host_mid")
	if !ok || gotMid.Group != "Infra/Jump" || gotMid.Encoding != "GB18030" {
		t.Fatalf("gotMid = %+v (ok=%v), want Group=Infra/Jump Encoding=GB18030", gotMid, ok)
	}
	gotApp, ok := dst.hostByCatalogID("host_app")
	if !ok || gotApp.Group != "Prod/Web" || gotApp.Encoding != "GBK" || gotApp.Credential != "cred_shared" {
		t.Fatalf("gotApp = %+v (ok=%v), want Group=Prod/Web Encoding=GBK Credential=cred_shared", gotApp, ok)
	}

	if len(dst.proxies) != 2 {
		t.Fatalf("imported proxies = %+v, want 2 routes", dst.proxies)
	}
	findRoute := func(targetID uint32) (proxyRecord, bool) {
		for _, route := range dst.proxies {
			if route.TargetID == targetID {
				return route, true
			}
		}
		return proxyRecord{}, false
	}
	routeMid, ok := findRoute(gotMid.ID)
	if !ok || routeMid.JumpID != gotBastion.ID || !routeMid.Stopped || routeMid.ViaShell {
		t.Fatalf("routeMid = %+v (ok=%v)", routeMid, ok)
	}
	routeApp, ok := findRoute(gotApp.ID)
	if !ok || routeApp.JumpID != gotMid.ID || routeApp.Stopped || !routeApp.ViaShell || routeApp.Relay != "ncat %h %p" {
		t.Fatalf("routeApp = %+v (ok=%v)", routeApp, ok)
	}

	for name, want := range map[string]string{
		bastionSecret:                 "bastion-secret",
		midSecret:                     "mid-secret",
		credentialSecretName(cred.ID): "shared-secret",
	} {
		got, found, err := dst.secrets.vault.Get(name)
		if err != nil || !found || got != want {
			t.Fatalf("vault[%q] = (%q, %v, %v), want %q", name, got, found, err, want)
		}
	}
}

func TestHostCatalogPlainExportOmitsSecretsButPreservesGroupJumpRoutesAndEncoding(t *testing.T) {
	src := newTestState(t, Options{})
	src.secrets.vault = openExportTestVault(t)
	bastion := testCatalogHost(1, "host_jump", "Jump", "Ops", "jump.example", "ops", 22, "")
	target := testCatalogHost(2, "host_target", "Legacy", "Ops/Legacy", "10.0.1.5", "root", 22, "Big5")
	src.hosts = []Host{bastion, target}
	src.proxies = []proxyRecord{{ID: 1, TargetID: target.ID, JumpID: bastion.ID, ViaShell: true, Relay: "nc %h %p"}}
	src.hostDataChanged()

	secretName, _ := hostPasswordSecretName(target)
	if err := src.secrets.vault.Apply([]vault.Change{{Name: secretName, Value: "top-secret-password"}}); err != nil {
		t.Fatal(err)
	}

	doc, err := src.buildHostCatalogDocument(src.exportedHosts(), false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "top-secret-password") {
		t.Fatal("plain catalog export leaked a saved password")
	}

	parsed, err := parsePlainHostCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	dst := newTestState(t, Options{})
	added, duplicates := dst.applyHostCatalog(parsed)
	if added != 2 || duplicates != 0 {
		t.Fatalf("applyHostCatalog = (%d, %d), want (2, 0)", added, duplicates)
	}
	gotJump, _ := dst.hostByCatalogID("host_jump")
	gotTarget, _ := dst.hostByCatalogID("host_target")
	if gotTarget.Group != "Ops/Legacy" || gotTarget.Encoding != "Big5" {
		t.Fatalf("gotTarget = %+v", gotTarget)
	}
	route, ok := dst.proxyRoute(gotTarget.ID)
	if !ok || route.JumpID != gotJump.ID || !route.ViaShell || route.Relay != "nc %h %p" {
		t.Fatalf("imported plain route = %+v (ok=%v)", route, ok)
	}
}

func TestHostCatalogSelectionExportOmitsDanglingJumpRoutes(t *testing.T) {
	src := newTestState(t, Options{})
	bastion := testCatalogHost(1, "host_jump", "Jump", "Ops", "jump.example", "ops", 22, "")
	target := testCatalogHost(2, "host_target", "Target", "Ops", "10.0.1.5", "ops", 22, "")
	src.hosts = []Host{bastion, target}
	src.proxies = []proxyRecord{{ID: 1, TargetID: target.ID, JumpID: bastion.ID}}
	src.hostSelections = []uint32{target.ID}

	doc, err := src.buildHostCatalogDocument(src.exportedHosts(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Hosts) != 1 || len(doc.Proxies) != 0 {
		t.Fatalf("selection export = %d hosts, %d proxies; want 1 host and 0 dangling proxies", len(doc.Hosts), len(doc.Proxies))
	}

	src.hostSelections = []uint32{bastion.ID, target.ID}
	doc, err = src.buildHostCatalogDocument(src.exportedHosts(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Hosts) != 2 || len(doc.Proxies) != 1 {
		t.Fatalf("both-selected export = %d hosts, %d proxies; want 2 hosts and 1 proxy", len(doc.Hosts), len(doc.Proxies))
	}
}

func TestHostCatalogProxyImportRemapsCollisionsProtectsExistingHostsAndRejectsInvalidRoutes(t *testing.T) {
	dst := newTestState(t, Options{})
	existingUnrelated := testCatalogHost(1, "host_a", "Local Unrelated", "Local", "local.example", "me", 22, "")
	existingJump := testCatalogHost(2, "host_existing_jump", "Shared Bastion", "Ops", "jump.example", "ops", 22, "")
	existingTarget := testCatalogHost(3, "host_existing_target", "Existing Target", "Ops", "existing.example", "ops", 22, "")
	dst.hosts = []Host{existingUnrelated, existingJump, existingTarget}
	dst.nextHostID = 4
	dst.proxies = []proxyRecord{{ID: 1, TargetID: existingUnrelated.ID, JumpID: existingJump.ID}}
	dst.nextProxyID = 2
	dst.hostDataChanged()

	doc := hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts: []savedHost{
			savedHostFromHost(testCatalogHost(0, "host_a", "Imported App", "Prod", "10.0.2.1", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_b", "Imported Jump", "Prod", "10.0.2.2", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_dup_jump", "Shared Bastion", "Ops", "jump.example", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_dup_target", "Existing Target", "Ops", "existing.example", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_c", "Uses Existing Jump", "Prod", "10.0.2.3", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_bad_relay", "Bad Relay Target", "Prod", "10.0.2.4", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_ambig", "Ambig 1", "Prod", "10.0.2.5", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_ambig", "Ambig 2", "Prod", "10.0.2.6", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_ambig_target", "Ambig Target", "Prod", "10.0.2.7", "ops", 22, "")),
		},
		Proxies: []savedProxy{
			// Colliding CatalogID "host_a" must point to the newly imported "Imported App", not "Local Unrelated".
			{ID: 1, TargetID: "host_a", JumpID: "host_b"},
			// Cycle back from host_b -> host_a must be rejected.
			{TargetID: "host_b", JumpID: "host_a"},
			// Self-loop must be rejected.
			{TargetID: "host_b", JumpID: "host_b"},
			// Newly imported host may reuse a duplicate jump host that already exists locally.
			{TargetID: "host_c", JumpID: "host_dup_jump"},
			// Existing duplicate target must never be silently rerouted.
			{TargetID: "host_dup_target", JumpID: "host_b"},
			// Invalid relay command falls back to the default command (""), matching decodeProxies.
			{TargetID: "host_bad_relay", JumpID: "host_b", ViaShell: true, RelayCommand: "nc %h %p\nrm -rf /"},
			// Ambiguous entry ID appearing twice in document.Hosts must not attach.
			{TargetID: "host_ambig_target", JumpID: "host_ambig"},
		},
	}

	added, duplicates := dst.applyHostCatalog(doc)
	if added != 7 || duplicates != 2 {
		t.Fatalf("applyHostCatalog = (%d, %d), want (7, 2)", added, duplicates)
	}

	importedApp, ok := dst.hostByCatalogID("host_a_2")
	if !ok {
		t.Fatal("colliding CatalogID was not remapped to host_a_2")
	}
	importedJump, ok := dst.hostByCatalogID("host_b")
	if !ok {
		t.Fatal("missing host_b")
	}
	usesExistingJump, ok := dst.hostByCatalogID("host_c")
	if !ok {
		t.Fatal("missing host_c")
	}
	badRelayTarget, ok := dst.hostByCatalogID("host_bad_relay")
	if !ok {
		t.Fatal("missing host_bad_relay")
	}
	ambigTarget, ok := dst.hostByCatalogID("host_ambig_target")
	if !ok {
		t.Fatal("missing host_ambig_target")
	}

	// Existing unrelated host kept its original route untouched.
	if route, ok := dst.proxyRoute(existingUnrelated.ID); !ok || route.JumpID != existingJump.ID || route.ID != 1 {
		t.Fatalf("existingUnrelated route changed: %+v (ok=%v)", route, ok)
	}
	// Existing duplicate target was not rerouted.
	if _, ok := dst.proxyRoute(existingTarget.ID); ok {
		t.Fatal("existing duplicate target was unexpectedly routed")
	}
	// Remapped target got its imported route with a fresh non-colliding ID.
	routeA, ok := dst.proxyRoute(importedApp.ID)
	if !ok || routeA.JumpID != importedJump.ID || routeA.ID == 1 {
		t.Fatalf("routeA = %+v (ok=%v), want JumpID=%d and fresh ID", routeA, ok, importedJump.ID)
	}
	// Cycle and self-loop on importedJump were rejected.
	if _, ok := dst.proxyRoute(importedJump.ID); ok {
		t.Fatal("cycle or self-loop route was accepted")
	}
	// Newly imported host reused the existing duplicate jump host.
	if routeC, ok := dst.proxyRoute(usesExistingJump.ID); !ok || routeC.JumpID != existingJump.ID {
		t.Fatalf("routeC = %+v (ok=%v), want JumpID=%d", routeC, ok, existingJump.ID)
	}
	// Invalid relay command dropped to default ("").
	if routeRelay, ok := dst.proxyRoute(badRelayTarget.ID); !ok || !routeRelay.ViaShell || routeRelay.Relay != "" {
		t.Fatalf("routeRelay = %+v (ok=%v), want ViaShell=true Relay=''", routeRelay, ok)
	}
	// Ambiguous CatalogID was rejected.
	if _, ok := dst.proxyRoute(ambigTarget.ID); ok {
		t.Fatal("ambiguous jump CatalogID was accepted")
	}
	// Ensure proxy command imported from catalog still requires confirmation.
	cmdDoc := hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts: []savedHost{{
			Label: "Cmd", Address: "cmd.example", User: "ops",
			savedTransport: savedTransport{Proxy: &savedOutboundProxy{Kind: "command", Address: "ssh -W %h:%p proxy.example"}},
		}},
	}
	dst.applyHostCatalog(cmdDoc)
	cmdHost := dst.hosts[len(dst.hosts)-1]
	if cmdHost.Proxy == nil || !cmdHost.Proxy.unconfirmed {
		t.Fatalf("imported ProxyCommand was not kept unconfirmed: %+v", cmdHost.Proxy)
	}
	if err := sshconn.CheckRelay(sshconn.Relay{Command: "nc %h %p\nrm -rf /"}); err == nil {
		t.Fatal("expected multiline relay command to fail CheckRelay")
	}
}

func TestHostCatalogApplyRollsBackProxiesOnCommitFailure(t *testing.T) {
	dst := newTestState(t, Options{})
	dst.secrets.vault = openExportTestVault(t)
	existingA := testCatalogHost(1, "host_ex_a", "Ex A", "Base", "a.example", "ops", 22, "")
	existingB := testCatalogHost(2, "host_ex_b", "Ex B", "Base", "b.example", "ops", 22, "")
	dst.hosts = []Host{existingA, existingB}
	dst.nextHostID = 3
	dst.proxies = []proxyRecord{{ID: 7, TargetID: existingA.ID, JumpID: existingB.ID}}
	dst.nextProxyID = 8
	dst.selectedProxyID = 7
	dst.hostDataChanged()
	dst.refreshProxies()

	doc := hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts: []savedHost{
			savedHostFromHost(testCatalogHost(0, "host_new_j", "New Jump", "New", "nj.example", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_new_t", "New Target", "New", "nt.example", "ops", 22, "GBK")),
		},
		Proxies: []savedProxy{{TargetID: "host_new_t", JumpID: "host_new_j"}},
		Secrets: []hostCatalogSecret{{Name: "host:host_new_t:password", Value: "pw"}},
	}

	dst.pauseSave++
	_, _, err := dst.applyHostCatalogWithSecrets(doc)
	dst.pauseSave--
	if err == nil {
		t.Fatal("expected error when commit save fails")
	}
	if len(dst.hosts) != 2 || len(dst.proxies) != 1 || dst.proxies[0].ID != 7 || dst.nextProxyID != 8 || dst.selectedProxyID != 7 {
		t.Fatalf("state mutated on failed import: hosts=%d proxies=%+v nextProxyID=%d selectedProxyID=%d",
			len(dst.hosts), dst.proxies, dst.nextProxyID, dst.selectedProxyID)
	}
	if _, found, err := dst.secrets.vault.Get("host:host_new_t:password"); err != nil || found {
		t.Fatalf("vault kept secret after rollback: found=%v err=%v", found, err)
	}
}

func TestHostCatalogExcelRejectsInvalidEncoding(t *testing.T) {
	data, err := xlsx.Write(xlsx.Sheet{
		Name:   "Hosts",
		Header: []string{"Group", "Name", "Address", "Encoding"},
		Rows: [][]xlsx.Cell{
			{xlsx.TextCell("Ops"), xlsx.TextCell("Bad"), xlsx.TextCell("bad.example"), xlsx.TextCell("NO_SUCH_CHARSET")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dst := newTestState(t, Options{})
	dst.messages = i18n.For(i18n.English)
	imported, err := dst.readHostCatalogWorkbook(data)
	if err != nil {
		t.Fatalf("readHostCatalogWorkbook: %v", err)
	}
	if len(imported.document.Hosts) != 0 || len(imported.problems) != 1 {
		t.Fatalf("got %d hosts and %d problems, want 0 hosts and 1 problem", len(imported.document.Hosts), len(imported.problems))
	}
}

func TestHostCatalogExcelPreservesEncodingSharedCredentialPasswordAndDistinctDuplicateEndpointPasswords(t *testing.T) {
	src := newTestState(t, Options{})
	src.messages = i18n.For(i18n.Chinese)
	src.secrets.vault = openExportTestVault(t)

	cred := credential{ID: "cred_excel", Name: "Shared", User: "cred-user"}
	src.credentials = []credential{cred}

	sharedHost := testCatalogHost(1, "host_shared", "Shared Cred", "Prod", "10.1.0.1", "", 22, "GBK")
	sharedHost.Credential = cred.ID
	promptHost := testCatalogHost(4, "host_prompt", "Prompt User", "Prod", "10.1.0.3", "", 22, "")
	promptHost.Credential = cred.ID
	promptHost.PromptUsername = true
	sameA := testCatalogHost(2, "host_same_a", "Target A", "Prod", "10.1.0.2", "root", 2222, "Shift_JIS")
	sameB := testCatalogHost(3, "host_same_b", "Target B", "Prod", "10.1.0.2", "root", 2222, "")
	src.hosts = []Host{sharedHost, promptHost, sameA, sameB}

	secretA, _ := hostPasswordSecretName(sameA)
	secretB, _ := hostPasswordSecretName(sameB)
	if err := src.secrets.vault.Apply([]vault.Change{
		{Name: credentialSecretName(cred.ID), Value: "cred-pass"},
		{Name: secretA, Value: "pass-a"},
		{Name: secretB, Value: "pass-b"},
	}); err != nil {
		t.Fatal(err)
	}

	data, count, err := src.buildHostCatalogWorkbook(src.hosts, true)
	if err != nil || count != 4 {
		t.Fatalf("buildHostCatalogWorkbook = (%d, %v), want (4, nil)", count, err)
	}

	// Import into a state using a different interface language.
	dst := newTestState(t, Options{})
	dst.messages = i18n.For(i18n.English)
	dst.secrets.vault = openExportTestVault(t)
	imported, err := dst.readHostCatalogWorkbook(data)
	if err != nil {
		t.Fatalf("readHostCatalogWorkbook: %v", err)
	}
	if len(imported.problems) != 0 || imported.passwords != 3 {
		t.Fatalf("imported problems=%+v passwords=%d, want 0 problems and 3 passwords", imported.problems, imported.passwords)
	}
	dst.hostCatalogExcel = imported
	if failure := dst.commitHostCatalogExcel(true); failure != "" {
		t.Fatalf("commitHostCatalogExcel: %s", failure)
	}

	if len(dst.hosts) != 4 {
		t.Fatalf("dst.hosts = %d, want 4", len(dst.hosts))
	}
	wantByLabel := map[string]struct {
		group    string
		user     string
		encoding string
		password string
	}{
		"Shared Cred": {group: "Prod", user: "cred-user", encoding: "GBK", password: "cred-pass"},
		"Prompt User": {group: "Prod", user: "", encoding: "", password: ""},
		"Target A":    {group: "Prod", user: "root", encoding: "Shift_JIS", password: "pass-a"},
		"Target B":    {group: "Prod", user: "root", encoding: "", password: "pass-b"},
	}
	for _, host := range dst.hosts {
		want := wantByLabel[host.Label]
		if host.Group != want.group || host.User != want.user || host.Encoding != want.encoding {
			t.Fatalf("host %q = (group=%q, user=%q, encoding=%q), want (%q, %q, %q)", host.Label, host.Group, host.User, host.Encoding, want.group, want.user, want.encoding)
		}
		name, ok := hostPasswordSecretName(host)
		if !ok {
			t.Fatalf("host %q has no password secret name", host.Label)
		}
		got, found, err := dst.secrets.vault.Get(name)
		if want.password == "" {
			if err != nil || found {
				t.Fatalf("host %q unexpectedly exported password: found=%v err=%v", host.Label, found, err)
			}
			continue
		}
		if err != nil || !found || got != want.password {
			t.Fatalf("host %q password = (%q, %v, %v), want %q", host.Label, got, found, err, want.password)
		}
	}
}

func TestHostCatalogExcelImportsLegacyWorkbookWithoutEncodingColumn(t *testing.T) {
	data, err := xlsx.Write(xlsx.Sheet{
		Name:   "Hosts",
		Header: []string{"Group", "Name", "Address", "Port", "User"},
		Rows: [][]xlsx.Cell{
			{xlsx.TextCell("Ops"), xlsx.TextCell("Legacy"), xlsx.TextCell("legacy.example"), xlsx.NumberCell(22), xlsx.TextCell("ops")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dst := newTestState(t, Options{})
	dst.messages = i18n.For(i18n.English)
	imported, err := dst.readHostCatalogWorkbook(data)
	if err != nil {
		t.Fatalf("readHostCatalogWorkbook: %v", err)
	}
	if len(imported.problems) != 0 || len(imported.document.Hosts) != 1 {
		t.Fatalf("imported = (%d hosts, %+v problems)", len(imported.document.Hosts), imported.problems)
	}
	dst.hostCatalogExcel = imported
	if failure := dst.commitHostCatalogExcel(false); failure != "" {
		t.Fatalf("commitHostCatalogExcel: %s", failure)
	}
	if got := dst.hosts[0]; got.Group != "Ops" || got.Encoding != "" {
		t.Fatalf("legacy imported host = (group=%q, encoding=%q), want (Ops, '')", got.Group, got.Encoding)
	}
}
