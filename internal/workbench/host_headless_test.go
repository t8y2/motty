package workbench

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/tools"
)

func catalogSeed(t *testing.T, path string, state savedState) {
	t.Helper()
	state.Version, state.HostCatalogVersion, state.ShortcutVersion = stateFileVersion, hostCatalogSchemaVersion, shortcutSchemaVersion
	if err := saveState(path, state); err != nil {
		t.Fatalf("seed state: %v", err)
	}
}

func catalogReload(t *testing.T, path string) savedState {
	t.Helper()
	saved, _, err := loadState(path)
	if err != nil {
		t.Fatalf("reload state: %v", err)
	}
	return saved
}

func mustHost(t *testing.T, saved savedState, id string) savedHost {
	t.Helper()
	host, ok := catalogHostByID(saved.Hosts, id)
	if !ok {
		t.Fatalf("host %s not in %+v", id, saved.Hosts)
	}
	return host
}

func strptr(s string) *string { return &s }
func intptr(i int) *int       { return &i }

func editStatus(t *testing.T, out string, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	var status struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if e := json.Unmarshal([]byte(out), &status); e != nil {
		t.Fatalf("edit output %q: %v", out, e)
	}
	return status.Status
}

func TestHeadlessHostCreatePersistsFieldsWithoutSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{
		Hosts:         []savedHost{{ID: "host_a", Label: "Alpha", Address: "10.0.0.1", User: "ops", Port: 22}},
		Credentials:   []savedCredential{{ID: "cred_x", Name: "shared"}},
		ProxyProfiles: []savedProxyProfile{{ID: "pp_1", Name: "corp", Kind: "socks5", Address: "10.1.1.1:1080"}},
	})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	out, err := hosts.Edit(tools.HostEditArgs{
		Action: "create", Protocol: strptr("rdp"), Label: strptr("Beta"), Address: strptr("10.0.0.2"),
		Port: intptr(3389), User: strptr("admin"), Group: strptr(" Prod / Web "),
		Tags: &[]string{"prod", " prod ", "web"}, Notes: strptr("handed over"), CredentialID: strptr("cred_x"), JumpHostID: strptr("host_a"), ProxyProfileID: strptr("pp_1"),
	}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("create status = %s (%s)", status, out)
	}

	saved := catalogReload(t, path)
	var created *savedHost
	for index := range saved.Hosts {
		if saved.Hosts[index].Label == "Beta" {
			created = &saved.Hosts[index]
		}
	}
	if created == nil {
		t.Fatalf("created host not saved: %+v", saved.Hosts)
	}
	if created.Protocol != "rdp" || created.Address != "10.0.0.2" || created.Port != 3389 || created.User != "admin" {
		t.Fatalf("created host = %+v", created)
	}
	if created.Group != "Prod/Web" {
		t.Fatalf("group = %q, want normalized Prod/Web", created.Group)
	}
	if strings.Join(created.Tags, ",") != "prod,web" {
		t.Fatalf("tags = %v", created.Tags)
	}
	if created.Credential != "cred_x" {
		t.Fatalf("credential = %q", created.Credential)
	}
	if created.ProxyProfile != "pp_1" {
		t.Fatalf("proxy profile = %q", created.ProxyProfile)
	}
	if strings.Contains(out, "shared") {
		t.Fatalf("create output leaked a secret name: %s", out)
	}
	var routed bool
	for _, route := range saved.Proxies {
		if route.TargetID == created.ID && route.JumpID == "host_a" && route.JumpAddress == "10.0.0.1" {
			routed = true
		}
	}
	if !routed {
		t.Fatalf("jump route missing: %+v", saved.Proxies)
	}
	for _, id := range saved.AgentHosts {
		if id == created.ID {
			t.Fatalf("new host was opened to agents")
		}
	}

	page, err := hosts.Query(tools.HostQueryArgs{Action: "hosts"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	var listed struct {
		Status string            `json:"status"`
		Hosts  []json.RawMessage `json:"hosts"`
	}
	if e := json.Unmarshal([]byte(page), &listed); e != nil {
		t.Fatalf("query json: %v", e)
	}
	if listed.Status != "ok" || len(listed.Hosts) != 2 {
		t.Fatalf("query = %s", page)
	}
}

func TestHeadlessHostCreateRefusesDuplicates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{Hosts: []savedHost{{
		ID: "host_a", Label: "Alpha", Address: "10.0.0.1", User: "ops", Port: 3389,
		savedTransport: savedTransport{Protocol: "rdp"},
	}}})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	out, err := hosts.Edit(tools.HostEditArgs{Action: "create", Label: strptr("alpha"), Address: strptr("10.9.9.9")}, nil)
	if status := editStatus(t, out, err); status != "conflict" {
		t.Fatalf("same name in same group: status = %s (%s)", status, out)
	}
	out, err = hosts.Edit(tools.HostEditArgs{Action: "create", Protocol: strptr("rdp"), Label: strptr("Other"), Address: strptr("10.0.0.1"), Port: intptr(3389)}, nil)
	if status := editStatus(t, out, err); status != "conflict" {
		t.Fatalf("same RDP endpoint: status = %s (%s)", status, out)
	}
	if saved := catalogReload(t, path); len(saved.Hosts) != 1 {
		t.Fatalf("a refused create still wrote: %+v", saved.Hosts)
	}
}

func TestHeadlessSSHHostsCanShareEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{Hosts: []savedHost{{
		ID: "host_a", Label: "Development", Address: "bastion.example.invalid", User: "dev", Port: 22, Group: "Bastions",
	}}})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	out, err := hosts.Edit(tools.HostEditArgs{
		Action: "create", Protocol: strptr("ssh"), Label: strptr("Production"),
		Address: strptr("bastion.example.invalid"), Port: intptr(22), User: strptr("prod"), Group: strptr("Bastions"),
	}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("create at shared SSH endpoint: status = %s (%s)", status, out)
	}

	saved := catalogReload(t, path)
	if len(saved.Hosts) != 2 {
		t.Fatalf("want two saved hosts, got %+v", saved.Hosts)
	}
	if production := saved.Hosts[1]; production.Label != "Production" || production.User != "prod" {
		t.Fatalf("production profile = %+v", production)
	}

	out, err = hosts.Edit(tools.HostEditArgs{
		Action: "update", HostID: "host_a", User: strptr("prod"),
	}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("update at shared SSH endpoint: status = %s (%s)", status, out)
	}
	saved = catalogReload(t, path)
	if len(saved.Hosts) != 2 {
		t.Fatalf("update should retain both profiles, got %+v", saved.Hosts)
	}
	dev := mustHost(t, saved, "host_a")
	if dev.User != "prod" || dev.Label != "Development" || dev.Address != "bastion.example.invalid" || dev.Port != 22 {
		t.Fatalf("updated development profile = %+v", dev)
	}
	if production := mustHost(t, saved, saved.Hosts[1].ID); production.Label != "Production" || production.User != "prod" {
		t.Fatalf("production profile changed: %+v", production)
	}
}

func TestHeadlessHostUpdateChangesOnlyGivenFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{Hosts: []savedHost{
		{ID: "host_a", Label: "Alpha", Address: "10.0.0.1", User: "ops", Port: 22, Group: "Prod"},
		{ID: "host_b", Label: "Beta", Address: "10.0.0.2", User: "ops", Port: 22, Group: "Prod"},
	}})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	out, err := hosts.Edit(tools.HostEditArgs{Action: "update", HostID: "host_a", Port: intptr(2222), Notes: strptr("changed")}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("update status = %s (%s)", status, out)
	}
	host := mustHost(t, catalogReload(t, path), "host_a")
	if host.Port != 2222 || host.Notes != "changed" {
		t.Fatalf("updated fields = %+v", host)
	}
	if host.Label != "Alpha" || host.Address != "10.0.0.1" || host.Group != "Prod" {
		t.Fatalf("omitted fields changed: %+v", host)
	}

	out, err = hosts.Edit(tools.HostEditArgs{Action: "update", HostID: "host_a", Label: strptr("Beta")}, nil)
	if status := editStatus(t, out, err); status != "conflict" {
		t.Fatalf("update to a duplicate name: status = %s (%s)", status, out)
	}
}

func TestHeadlessHostDeleteProtectsJumpHosts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{
		Hosts: []savedHost{
			{ID: "host_a", Label: "Jump", Address: "10.0.0.1", User: "ops", Port: 22},
			{ID: "host_b", Label: "Target", Address: "10.0.0.2", User: "ops", Port: 22},
		},
		Proxies: []savedProxy{{TargetID: "host_b", JumpID: "host_a", TargetAddress: "10.0.0.2", TargetPort: 22, JumpAddress: "10.0.0.1", JumpPort: 22}},
	})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	out, err := hosts.Edit(tools.HostEditArgs{Action: "delete", HostID: "host_a"}, nil)
	if status := editStatus(t, out, err); status != "conflict" {
		t.Fatalf("deleting a jump host: status = %s (%s)", status, out)
	}
	out, err = hosts.Edit(tools.HostEditArgs{Action: "delete", HostID: "host_b"}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("delete target: status = %s (%s)", status, out)
	}
	saved := catalogReload(t, path)
	if len(saved.Proxies) != 0 {
		t.Fatalf("target's route not removed: %+v", saved.Proxies)
	}
	out, err = hosts.Edit(tools.HostEditArgs{Action: "delete", HostID: "host_a"}, nil)
	if status := editStatus(t, out, err); status != "saved" {
		t.Fatalf("delete now-free jump host: status = %s (%s)", status, out)
	}
}

func TestHeadlessHostDeleteRefusesConnected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{Hosts: []savedHost{{ID: "host_a", Label: "Alpha", Address: "10.0.0.1", User: "ops", Port: 22}}})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()
	out, err := hosts.Edit(tools.HostEditArgs{Action: "delete", HostID: "host_a"}, func(id string) bool { return id == "host_a" })
	if status := editStatus(t, out, err); status != "conflict" {
		t.Fatalf("deleting a connected host: status = %s (%s)", status, out)
	}
}

func TestHeadlessHostGroups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	catalogSeed(t, path, savedState{Hosts: []savedHost{{ID: "host_a", Label: "Alpha", Address: "10.0.0.1", User: "ops", Port: 22, Group: "Prod/Web"}}})
	hosts := newHeadlessHosts(path)
	defer hosts.Close()

	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_create", Name: strptr("Staging")}); status != "saved" {
		t.Fatalf("group_create Staging = %s", status)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_create", Name: strptr("Apps"), Parent: strptr("Staging")}); status != "saved" {
		t.Fatalf("group_create child = %s", status)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_create", Name: strptr("apps"), Parent: strptr("Staging")}); status != "conflict" {
		t.Fatalf("case-variant child should conflict, got %s", status)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_create", Name: strptr("Web"), Parent: strptr("Prod")}); status != "conflict" {
		t.Fatalf("creating an existing implicit group should conflict, got %s", status)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_rename", Name: strptr("Prod/Web"), NewName: strptr("Frontend")}); status != "saved" {
		t.Fatalf("group_rename = %s", status)
	}
	saved := catalogReload(t, path)
	if host := mustHost(t, saved, "host_a"); host.Group != "Prod/Frontend" {
		t.Fatalf("rename did not move the host: %q", host.Group)
	}
	if !catalogGroupSet(saved)["Prod/Frontend"] {
		t.Fatalf("renamed group missing: %+v", saved.HostGroups)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_delete", Name: strptr("Prod/Frontend")}); status != "conflict" {
		t.Fatalf("deleting a group with hosts should conflict, got %s", status)
	}
	if status := groupEdit(t, hosts, tools.HostEditArgs{Action: "group_move", Name: strptr("Prod/Frontend"), Parent: strptr("")}); status != "saved" {
		t.Fatalf("group_move = %s", status)
	}
	if saved := catalogReload(t, path); mustHost(t, saved, "host_a").Group != "Frontend" {
		t.Fatalf("move did not move the host: %q", mustHost(t, saved, "host_a").Group)
	}
}

func groupEdit(t *testing.T, hosts *headlessHosts, args tools.HostEditArgs) string {
	t.Helper()
	out, err := hosts.Edit(args, nil)
	return editStatus(t, out, err)
}
