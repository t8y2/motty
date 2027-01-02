package workbench

import (
	"archive/zip"
	"bytes"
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
	if !ok || routeApp.JumpID != gotMid.ID || routeApp.Stopped || !routeApp.ViaShell || routeApp.Relay != "ncat %h %p" || !routeApp.RelayUnconfirmed {
		t.Fatalf("routeApp = %+v (ok=%v), want pending approval imported shell relay", routeApp, ok)
	}
	if _, active := dst.proxyRoute(gotApp.ID); active {
		t.Fatal("unconfirmed imported shell relay was returned as active by proxyRoute")
	}
	if _, valid := dst.hostCatalog.proxyChainFor(gotApp); valid {
		t.Fatal("unconfirmed imported shell relay was allowed by proxyChainFor")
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
	if _, ok := dst.proxyRoute(gotTarget.ID); ok {
		t.Fatal("unconfirmed imported shell relay must not be active before local approval")
	}
	if _, valid := dst.hostCatalog.proxyChainFor(gotTarget); valid {
		t.Fatal("unconfirmed imported shell relay must fail closed in proxyChainFor")
	}
	var route proxyRecord
	var found bool
	for _, r := range dst.proxies {
		if r.TargetID == gotTarget.ID {
			route, found = r, true
			break
		}
	}
	if !found || route.JumpID != gotJump.ID || !route.ViaShell || route.Relay != "nc %h %p" || !route.RelayUnconfirmed {
		t.Fatalf("imported plain route = %+v (ok=%v)", route, found)
	}
	if route.cells[2] != dst.messages.ProxyRelayPendingApproval {
		t.Fatalf("imported route status = %q, want %q", route.cells[2], dst.messages.ProxyRelayPendingApproval)
	}

	// Toggling the switch or batch actions must not bypass local approval.
	dst.toggleProxyByID(route.ID)
	dst.proxyChecked = map[uint32]bool{route.ID: true}
	dst.batchToggleCheckedProxies(false)
	dst.toggleBastionHub(gotJump.ID)
	if still, ok := dst.proxyByID(route.ID); !ok || !still.RelayUnconfirmed {
		t.Fatalf("route approval bypassed via toggle/batch: %+v (ok=%v)", still, ok)
	}

	// Persistence round-trip keeps RelayUnconfirmed until explicitly reviewed.
	restored := decodeProxies([]savedProxy{{
		ID: route.ID, TargetID: gotTarget.CatalogID, JumpID: gotJump.CatalogID,
		TargetAddress: gotTarget.Address, TargetUser: gotTarget.User, TargetPort: gotTarget.Port,
		JumpAddress: gotJump.Address, JumpUser: gotJump.User, JumpPort: gotJump.Port,
		ViaShell: true, RelayCommand: route.Relay, RelayUnconfirmed: route.RelayUnconfirmed,
	}}, dst.hosts)
	if len(restored) != 1 || !restored[0].RelayUnconfirmed {
		t.Fatalf("decodeProxies dropped RelayUnconfirmed: %+v", restored)
	}

	// Reviewing and saving the route in the editor approves the relay command.
	dst.openEditProxyID(route.ID)
	if !dst.proxyEditor.relayUnconfirmed {
		t.Fatal("proxy editor did not show imported relay as unconfirmed")
	}
	dst.submitProxyDialog()
	approved, ok := dst.proxyRoute(gotTarget.ID)
	if !ok || approved.RelayUnconfirmed || approved.Relay != "nc %h %p" {
		t.Fatalf("approved route = %+v (ok=%v)", approved, ok)
	}
	if approved.cells[2] != dst.messages.ProxyRunning {
		t.Fatalf("approved route status = %q, want %q", approved.cells[2], dst.messages.ProxyRunning)
	}
	if _, valid := dst.hostCatalog.proxyChainFor(gotTarget); !valid {
		t.Fatal("approved route was still rejected by proxyChainFor")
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
	// Invalid relay command falls back to default ("") and still stays pending approval.
	var routeRelay proxyRecord
	var foundRelay bool
	for _, r := range dst.proxies {
		if r.TargetID == badRelayTarget.ID {
			routeRelay, foundRelay = r, true
			break
		}
	}
	if !foundRelay || !routeRelay.ViaShell || routeRelay.Relay != "" || !routeRelay.RelayUnconfirmed {
		t.Fatalf("routeRelay = %+v (ok=%v), want ViaShell=true Relay='' RelayUnconfirmed=true", routeRelay, foundRelay)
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

func TestHostCatalogExcelDecodesPasswordAndNotesEscapes(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for name, contents := range map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Hosts" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<sst><si><t>_x005F_x0041_</t></si><si><t>before_x000D_after</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
<row><c t="inlineStr"><is><t>Name</t></is></c><c t="inlineStr"><is><t>Address</t></is></c><c t="inlineStr"><is><t>Password</t></is></c><c t="inlineStr"><is><t>Notes</t></is></c></row>
<row><c t="inlineStr"><is><t>Escaped</t></is></c><c t="inlineStr"><is><t>escaped.example</t></is></c><c t="s"><v>0</v></c><c t="s"><v>1</v></c></row>
</sheetData></worksheet>`,
	} {
		part, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	dst := newTestState(t, Options{})
	dst.messages = i18n.For(i18n.English)
	imported, err := dst.readHostCatalogWorkbook(data.Bytes())
	if err != nil {
		t.Fatalf("readHostCatalogWorkbook: %v", err)
	}
	if len(imported.problems) != 0 || len(imported.document.Hosts) != 1 || len(imported.secrets) != 1 {
		t.Fatalf("imported = (%d hosts, %d secrets, %+v problems)", len(imported.document.Hosts), len(imported.secrets), imported.problems)
	}
	if got := imported.secrets[0].Value; got != "_x0041_" {
		t.Fatalf("password = %q, want _x0041_", got)
	}
	if got := imported.document.Hosts[0].Notes; got != "before\rafter" {
		t.Fatalf("notes = %q, want %q", got, "before\rafter")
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

func TestHostCatalogImportedCustomRelayOnExistingJumpHostRequiresApproval(t *testing.T) {
	dst := newTestState(t, Options{})
	existingJump := testCatalogHost(1, "host_existing_bastion", "Corp Bastion", "Infra", "bastion.example", "ops", 22, "")
	dst.hosts = []Host{existingJump}
	dst.nextHostID = 2
	dst.hostDataChanged()

	doc := hostCatalogDocument{
		Format:  hostCatalogFormat,
		Version: hostCatalogSchemaVersion,
		Hosts: []savedHost{
			savedHostFromHost(testCatalogHost(0, "host_dup_bastion", "Corp Bastion", "Infra", "bastion.example", "ops", 22, "")),
			savedHostFromHost(testCatalogHost(0, "host_inner", "Inner Box", "Infra", "10.0.5.9", "ops", 22, "")),
		},
		Proxies: []savedProxy{{
			TargetID: "host_inner", JumpID: "host_dup_bastion",
			ViaShell: true, RelayCommand: "sh -c 'custom-relay %h %p'",
			// Claiming already-approved in the catalog must not bypass local review.
			RelayUnconfirmed: false,
		}},
	}
	added, duplicates := dst.applyHostCatalog(doc)
	if added != 1 || duplicates != 1 || len(dst.proxies) != 1 {
		t.Fatalf("applyHostCatalog = (%d, %d) proxies=%d, want (1, 1, 1)", added, duplicates, len(dst.proxies))
	}
	inner, ok := dst.hostByCatalogID("host_inner")
	if !ok {
		t.Fatal("missing host_inner")
	}
	route := dst.proxies[0]
	if route.JumpID != existingJump.ID || !route.ViaShell || !route.RelayUnconfirmed {
		t.Fatalf("imported route = %+v, want existing jump with RelayUnconfirmed=true", route)
	}
	if _, active := dst.proxyRoute(inner.ID); active {
		t.Fatal("unconfirmed custom relay on existing jump host was active")
	}
	config, _, valid := dst.hostCatalog.sshConfigFor(inner, inner, dst.connectionEnv(nil))
	if valid || config.Host != "" || len(config.Relays) != 0 {
		t.Fatalf("sshConfigFor allowed unconfirmed relay: valid=%v host=%q relays=%+v", valid, config.Host, config.Relays)
	}
	if route.cells[2] != dst.messages.ProxyRelayPendingApproval {
		t.Fatalf("route status = %q, want %q", route.cells[2], dst.messages.ProxyRelayPendingApproval)
	}
	// Copying the route must preserve RelayUnconfirmed rather than approving it implicitly.
	targetCopy := testCatalogHost(99, "host_copy", "Inner Copy", "Infra", "10.0.5.10", "ops", 22, "")
	dst.hostDialogMode = hostDialogCopy
	dst.hostDialogID = inner.ID
	if copied, ok := dst.hostCopyRoute(targetCopy); !ok || !copied.RelayUnconfirmed {
		t.Fatalf("hostCopyRoute dropped RelayUnconfirmed: %+v (ok=%v)", copied, ok)
	}
	dst.hostDialogMode = 0
	dst.hostDialogID = 0
	// Approving in the editor activates the route and exposes its relay command.
	dst.openEditProxyID(route.ID)
	dst.submitProxyDialog()
	approvedConfig, _, approvedValid := dst.hostCatalog.sshConfigFor(inner, inner, dst.connectionEnv(nil))
	if !approvedValid || approvedConfig.Host == "" || len(approvedConfig.Relays) != 1 {
		t.Fatalf("approved sshConfigFor = (valid=%v, host=%q, relays=%+v)", approvedValid, approvedConfig.Host, approvedConfig.Relays)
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

func TestHostCatalogPendingRelayReportsTheHopAndDoesNotDial(t *testing.T) {
	for _, test := range []struct {
		name     string
		protocol hostProtocol
	}{
		{name: "SSH"},
		{name: "RDP", protocol: protocolRDP},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			outer := testCatalogHost(1, "outer", "Outer jump", "", "outer.example", "ops", 22, "")
			inner := testCatalogHost(2, "inner", "Inner jump", "", "inner.example", "ops", 22, "")
			target := testCatalogHost(3, "target", "Target", "", "target.example", "ops", 22, "")
			target.Protocol = test.protocol
			target.finish()
			state.hosts = []Host{outer, inner, target}
			state.proxies = []proxyRecord{
				{ID: 1, TargetID: target.ID, JumpID: inner.ID},
				{ID: 2, TargetID: inner.ID, JumpID: outer.ID, ViaShell: true, RelayUnconfirmed: true},
			}
			state.hostDataChanged()
			state.refreshProxies()
			state.connectionReconnect = reconnectForever

			session := state.openHostSession(target)
			if session == nil || session.err == nil || !strings.Contains(session.err.Error(), inner.Label) ||
				!strings.Contains(session.err.Error(), state.messages.ProxyTitle) {
				t.Fatalf("connection did not identify the pending route: %+v", session)
			}
			if len(world.conns) != 0 || session.conn != nil || session.reconnectPending {
				t.Fatal("the pending route dialed or queued a retry before approval")
			}

			state.openEditProxyID(2)
			state.submitProxyDialog()
			state.reconnect(session)
			if len(world.conns) != 1 || session.conn == nil {
				t.Fatal("manual retry did not dial through the approved route")
			}
		})
	}
}

func TestHostCatalogPlainImportSavesPerHostPlaintextPasswordsAfterConfirmation(t *testing.T) {
	raw := []byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{
				"id": "host_efae7610422f34a9b444a4b3",
				"label": "192.168.101.18",
				"group": "01-test",
				"icon": "auto",
				"address": "192.168.101.18",
				"user": "root",
				"port": 22,
				"authentication": "password",
				"password": "123456"
			},
			{
				"label": "No ID Host",
				"group": "01-test",
				"address": "192.168.101.19",
				"user": "ops",
				"port": 2222,
				"password": " space secret "
			},
			{
				"id": "host_key_only",
				"label": "Key Only",
				"address": "192.168.101.20",
				"user": "ops",
				"authentication": "key",
				"password": "ignored-key-password"
			},
			{
				"id": "host_blank_pw",
				"label": "Blank PW",
				"address": "192.168.101.21",
				"user": "ops",
				"password": "   "
			}
		],
		"groups": [
			{"name": "01-Home", "explicit": true}
		],
		"secrets": [
			{"name": "host:host_efae7610422f34a9b444a4b3:password", "value": "dropped-top-level-secret"},
			{"name": "credential:cred_drop", "value": "dropped-cred-secret"}
		]
	}`)

	dst := newTestState(t, Options{})
	dst.secrets.vault = openExportTestVault(t)
	dst.importHostCatalogData(raw)

	if dst.modal != modalForm {
		t.Fatalf("modal = %v, want modalForm for plaintext password confirmation", dst.modal)
	}
	if len(dst.hosts) != 0 {
		t.Fatalf("hosts imported before confirmation: %d", len(dst.hosts))
	}
	if !strings.Contains(dst.form.description, "2") {
		t.Fatalf("form description = %q, want count 2 (key-only and blank passwords excluded)", dst.form.description)
	}

	dst.clickForm(hitFormSubmit)
	if dst.modal != modalNone {
		t.Fatalf("modal stayed open after save: %v (error=%q)", dst.modal, dst.form.dialogError)
	}
	if len(dst.hosts) != 4 {
		t.Fatalf("dst.hosts = %d, want 4", len(dst.hosts))
	}
	if dst.hostGroupIndex("01-Home") < 0 {
		t.Fatal("missing 01-Home group after import")
	}

	first, ok := dst.hostByCatalogID("host_efae7610422f34a9b444a4b3")
	if !ok || first.Address != "192.168.101.18" || first.Group != "01-test" {
		t.Fatalf("first host = %+v (ok=%v)", first, ok)
	}
	firstSecret, ok := hostPasswordSecretName(first)
	if !ok {
		t.Fatal("first host has no password secret name")
	}
	if got, found, err := dst.secrets.vault.Get(firstSecret); err != nil || !found || got != "123456" {
		t.Fatalf("first host password = (%q, %v, %v), want %q", got, found, err, "123456")
	}

	var noIDHost Host
	for _, host := range dst.hosts {
		if host.Label == "No ID Host" {
			noIDHost = host
			break
		}
	}
	if noIDHost.CatalogID == "" {
		t.Fatal("No ID Host did not receive a catalog ID")
	}
	noIDSecret, _ := hostPasswordSecretName(noIDHost)
	if got, found, err := dst.secrets.vault.Get(noIDSecret); err != nil || !found || got != " space secret " {
		t.Fatalf("No ID Host password = (%q, %v, %v), want %q", got, found, err, " space secret ")
	}

	if _, found, err := dst.secrets.vault.Get("host:host_key_only:password"); err != nil || found {
		t.Fatalf("key-only host unexpectedly saved password: found=%v err=%v", found, err)
	}
	if _, found, err := dst.secrets.vault.Get("host:host_blank_pw:password"); err != nil || found {
		t.Fatalf("blank-password host unexpectedly saved password: found=%v err=%v", found, err)
	}
	if _, found, err := dst.secrets.vault.Get("credential:cred_drop"); err != nil || found {
		t.Fatalf("plain catalog unexpectedly imported top-level secret: found=%v err=%v", found, err)
	}
}

func TestHostCatalogPlainImportConnectionsOnlyCancelAndNoPasswordFastPath(t *testing.T) {
	withPassword := []byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_1", "label": "App", "address": "10.0.0.1", "user": "root", "password": "secret"}
		]
	}`)

	// Choosing "Connections only" imports hosts without writing passwords to the vault.
	connOnly := newTestState(t, Options{})
	connOnly.secrets.vault = openExportTestVault(t)
	connOnly.importHostCatalogData(withPassword)
	if connOnly.modal != modalForm {
		t.Fatalf("modal = %v, want modalForm", connOnly.modal)
	}
	connOnly.clickForm(hitFormBack)
	if connOnly.modal != modalNone || len(connOnly.hosts) != 1 {
		t.Fatalf("connections-only import: modal=%v hosts=%d, want modalNone and 1 host", connOnly.modal, len(connOnly.hosts))
	}
	if _, found, err := connOnly.secrets.vault.Get("host:host_1:password"); err != nil || found {
		t.Fatalf("connections-only import wrote password to vault: found=%v err=%v", found, err)
	}

	// Cancelling imports neither hosts nor passwords.
	cancelled := newTestState(t, Options{})
	cancelled.secrets.vault = openExportTestVault(t)
	cancelled.importHostCatalogData(withPassword)
	cancelled.clickForm(hitFormCancel)
	if cancelled.modal != modalNone || len(cancelled.hosts) != 0 {
		t.Fatalf("cancelled import mutated state: modal=%v hosts=%d", cancelled.modal, len(cancelled.hosts))
	}

	// Plain catalog without any password imports directly without opening a confirmation dialog.
	withoutPassword := []byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_2", "label": "Plain", "address": "10.0.0.2", "user": "root"}
		]
	}`)
	direct := newTestState(t, Options{})
	direct.importHostCatalogData(withoutPassword)
	if direct.modal != modalNone || len(direct.hosts) != 1 {
		t.Fatalf("passwordless plain import: modal=%v hosts=%d, want modalNone and 1 host", direct.modal, len(direct.hosts))
	}
}

func TestHostCatalogPlainImportIsolatesDuplicateIDsExistingHostsAndVaultErrors(t *testing.T) {
	dst := newTestState(t, Options{})
	dst.secrets.vault = openExportTestVault(t)
	existingSameID := testCatalogHost(1, "host_shared_id", "Local Box", "Local", "local.example", "me", 22, "")
	existingDup := testCatalogHost(2, "host_existing_dup", "Dup Box", "Prod", "dup.example", "root", 22, "")
	dst.hosts = []Host{existingSameID, existingDup}
	dst.nextHostID = 3
	dst.hostDataChanged()

	existingSameIDSecret, _ := hostPasswordSecretName(existingSameID)
	existingDupSecret, _ := hostPasswordSecretName(existingDup)
	if err := dst.secrets.vault.Apply([]vault.Change{
		{Name: existingSameIDSecret, Value: "keep-local"},
		{Name: existingDupSecret, Value: "keep-dup"},
	}); err != nil {
		t.Fatal(err)
	}

	// Two imported hosts intentionally reuse the same ID (copy-pasted template),
	// one collides with an existing local host ID, and one duplicates an existing host.
	raw := []byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_shared_id", "label": "Imported A", "group": "Prod", "address": "10.0.1.1", "user": "root", "password": "pw-a"},
			{"id": "host_shared_id", "label": "Imported B", "group": "Prod", "address": "10.0.1.2", "user": "root", "password": "pw-b"},
			{"id": "host_existing_dup", "label": "Dup Box", "group": "Prod", "address": "dup.example", "user": "root", "password": "overwrite-attempt"}
		]
	}`)

	dst.importHostCatalogData(raw)
	dst.clickForm(hitFormSubmit)
	if dst.modal != modalNone || len(dst.hosts) != 4 {
		t.Fatalf("after import: modal=%v hosts=%d (err=%q)", dst.modal, len(dst.hosts), dst.form.dialogError)
	}

	// Existing hosts keep their original passwords untouched.
	if got, found, err := dst.secrets.vault.Get(existingSameIDSecret); err != nil || !found || got != "keep-local" {
		t.Fatalf("existingSameID password = (%q, %v, %v), want %q", got, found, err, "keep-local")
	}
	if got, found, err := dst.secrets.vault.Get(existingDupSecret); err != nil || !found || got != "keep-dup" {
		t.Fatalf("existingDup password = (%q, %v, %v), want %q", got, found, err, "keep-dup")
	}

	// Both copy-pasted hosts received distinct remapped IDs and their own passwords.
	want := map[string]string{"Imported A": "pw-a", "Imported B": "pw-b"}
	for _, host := range dst.hosts {
		expected, ok := want[host.Label]
		if !ok {
			continue
		}
		name, _ := hostPasswordSecretName(host)
		if got, found, err := dst.secrets.vault.Get(name); err != nil || !found || got != expected {
			t.Fatalf("%s (%s) password = (%q, %v, %v), want %q", host.Label, host.CatalogID, got, found, err, expected)
		}
	}

	// When the vault is unavailable, Save passwords stays open with an error and
	// does not mutate hosts; falling back to Connections only still succeeds.
	noVault := newTestState(t, Options{})
	noVault.secrets.vault = nil
	noVault.importHostCatalogData([]byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_nv", "label": "No Vault", "address": "10.0.2.1", "user": "root", "password": "secret"}
		]
	}`))
	noVault.clickForm(hitFormSubmit)
	if noVault.modal != modalForm || noVault.form.dialogError == "" || len(noVault.hosts) != 0 {
		t.Fatalf("vault-unavailable submit: modal=%v err=%q hosts=%d", noVault.modal, noVault.form.dialogError, len(noVault.hosts))
	}
	noVault.clickForm(hitFormBack)
	if noVault.modal != modalNone || len(noVault.hosts) != 1 {
		t.Fatalf("fallback to connections-only after vault error: modal=%v hosts=%d", noVault.modal, len(noVault.hosts))
	}

	// A commit save failure rolls back both hosts and vault passwords, and keeps
	// the confirmation dialog open with the error.
	rollback := newTestState(t, Options{})
	rollback.secrets.vault = openExportTestVault(t)
	rollback.importHostCatalogData([]byte(`{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_rb", "label": "Rollback", "address": "10.0.2.2", "user": "root", "password": "secret"}
		]
	}`))
	rollback.pauseSave++
	rollback.clickForm(hitFormSubmit)
	rollback.pauseSave--
	if rollback.modal != modalForm || rollback.form.dialogError == "" || len(rollback.hosts) != 0 {
		t.Fatalf("rollback submit: modal=%v err=%q hosts=%d", rollback.modal, rollback.form.dialogError, len(rollback.hosts))
	}
	if _, found, err := rollback.secrets.vault.Get("host:host_rb:password"); err != nil || found {
		t.Fatalf("vault kept secret after rollback: found=%v err=%v", found, err)
	}
	// Retrying after the save error clears succeeds without losing the password.
	rollback.clickForm(hitFormSubmit)
	if rollback.modal != modalNone || len(rollback.hosts) != 1 {
		t.Fatalf("retry submit after rollback: modal=%v err=%q hosts=%d", rollback.modal, rollback.form.dialogError, len(rollback.hosts))
	}
	if got, found, err := rollback.secrets.vault.Get("host:host_rb:password"); err != nil || !found || got != "secret" {
		t.Fatalf("retried password = (%q, %v, %v), want %q", got, found, err, "secret")
	}
}

func TestAgentClipboardImportStillDropsPlaintextPasswords(t *testing.T) {
	clipboard := `{
		"format": "motty-host-catalog",
		"version": 4,
		"hosts": [
			{"id": "host_agent", "label": "Agent Host", "address": "10.0.9.1", "user": "root", "password": "must-not-save"}
		]
	}`
	dst := newTestState(t, Options{
		ClipboardText: func() (string, error) { return clipboard, nil },
	})
	dst.secrets.vault = openExportTestVault(t)
	dst.modal = modalImportAgent
	dst.importAgentClipboard()
	if dst.modal != modalNone || len(dst.hosts) != 1 {
		t.Fatalf("agent import: modal=%v hosts=%d, want modalNone and 1 host", dst.modal, len(dst.hosts))
	}
	if _, found, err := dst.secrets.vault.Get("host:host_agent:password"); err != nil || found {
		t.Fatalf("agent clipboard import saved a plaintext password: found=%v err=%v", found, err)
	}
}

const catalogWithWindowPassword = `{
	"format":"motty-host-catalog","version":4,
	"hosts":[{"id":"host_import_app","label":"App","address":"app.local","user":"root","password":"fake"}]
}`

func TestHostCatalogPlainImportReloadsOtherWindowAfterVaultCommit(t *testing.T) {
	_, options := newWorld(t)
	options.Group = NewGroup()
	first := newTestState(t, options)
	other := newTestState(t, options)
	if first.secrets.vault == nil || first.secrets.vault != other.secrets.vault {
		t.Fatal("expected a shared vault")
	}
	first.importHostCatalogData([]byte(catalogWithWindowPassword))
	first.clickForm(hitFormSubmit)
	if first.modal != modalNone {
		t.Fatalf("import failed: %q", first.form.dialogError)
	}
	host, ok := other.hostByCatalogID("host_import_app")
	if !ok {
		t.Fatal("other window did not reload the imported host")
	}
	name, ok := hostPasswordSecretName(host)
	if !ok {
		t.Fatal("imported host has no password key")
	}
	if got, found, err := other.secrets.vault.Get(name); err != nil || !found || got != "fake" {
		t.Fatalf("other window did not receive the password: found=%v err=%v", found, err)
	}
}

func TestHostCatalogPlainImportConflictRollsBackBeforeReload(t *testing.T) {
	options := testOptions(t)
	first := newTestState(t, options)
	second := newTestState(t, options)
	second.importHostCatalogData([]byte(catalogWithWindowPassword))
	fillNewHost(first, "Concurrent", "concurrent.example.com", "ops", "")
	first.Click(hitDialogSubmit)
	if first.modal != modalNone {
		t.Fatalf("first window did not save its host: %q", first.dialogError)
	}
	second.clickForm(hitFormSubmit)
	if second.modal != modalForm || second.form.dialogError == "" {
		t.Fatal("expected an import conflict")
	}
	if _, ok := second.hostByCatalogID("host_import_app"); ok {
		t.Fatal("conflicted host was not rolled back")
	}
	if _, found, err := second.secrets.vault.Get("host:host_import_app:password"); err != nil || found {
		t.Fatalf("password rollback: found=%v err=%v", found, err)
	}
	for _, h := range second.hosts {
		if h.Address == "concurrent.example.com" {
			return
		}
	}
	t.Fatal("second window did not reload the concurrent edit")
}
