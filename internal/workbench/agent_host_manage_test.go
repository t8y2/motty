package workbench

import (
	"strings"
	"testing"

	"motty/internal/ai/store"
)

// The full-access stdio server manages the saved catalog end to end: the tools
// are listed, a create persists through the same records the application reads,
// and the created host is not opened to agents. Revoking full access removes the
// tools and refuses the call.
func TestServeAgentMCPFullAccessManagesTheHostCatalog(t *testing.T) {
	world := newAgentWorld(t)
	saveAgentState(t, world, true)
	setMode := func(value string) {
		t.Helper()
		db, err := store.Open(world.options.AIDatabasePath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.SetSetting(agentModeSetting, value); err != nil {
			t.Fatal(err)
		}
	}
	setMode(AgentModeAllowAll)

	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	create := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"host_edit","arguments":{"action":"create","label":"staging","address":"10.1.2.3","user":"ops","group":"Ops","tags":["new"]}}}`
	replies := serveAgent(t, world.options, list, create)
	if !strings.Contains(replies[1], `"name":"host_edit"`) || !strings.Contains(replies[1], `"name":"host_query"`) {
		t.Fatalf("full-access catalog lacks the host tools: %s", replies[1])
	}
	if strings.Contains(replies[2], `"isError":true`) || !strings.Contains(replies[2], "saved") {
		t.Fatalf("host_edit was refused: %s", replies[2])
	}

	saved, _, err := loadState(world.options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, host := range saved.Hosts {
		if host.Label == "staging" {
			found = host.Address == "10.1.2.3" && host.Group == "Ops"
		}
	}
	if !found {
		t.Fatalf("host not persisted: %+v", saved.Hosts)
	}
	for _, id := range saved.AgentHosts {
		if id != "host_web" {
			t.Fatalf("a host created through MCP was opened to agents: %v", saved.AgentHosts)
		}
	}

	query := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"host_query","arguments":{"action":"hosts"}}}`
	if replies = serveAgent(t, world.options, query); !strings.Contains(replies[1], "staging") || !strings.Contains(replies[1], "10.1.2.3") {
		t.Fatalf("host_query did not show the new host: %s", replies[1])
	}

	setMode(AgentModeCommands)
	remove := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"host_edit","arguments":{"action":"delete","host_id":"host_web"}}}`
	replies = serveAgent(t, world.options, list, remove)
	if strings.Contains(replies[1], `"name":"host_edit"`) {
		t.Fatalf("the command level still lists host_edit: %s", replies[1])
	}
	if !strings.Contains(replies[2], `"error"`) && !strings.Contains(replies[2], `"isError":true`) {
		t.Fatalf("the command level let host_edit run: %s", replies[2])
	}
	if after, _, err := loadState(world.options.StatePath); err != nil || len(after.Hosts) != 2 {
		t.Fatalf("a refused delete changed the catalog: %+v %v", after.Hosts, err)
	}
}
