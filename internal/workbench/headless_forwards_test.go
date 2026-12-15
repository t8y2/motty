package workbench

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
)

func loadSavedForwards(t *testing.T, path string) (savedState, []configstore.Entry) {
	t.Helper()
	entries, local, err := configstore.ReadOnly(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil {
		t.Fatal(err)
	}
	return saved, entries
}

func forwardCount(entries []configstore.Entry) int {
	count := 0
	for _, entry := range entries {
		if entry.Kind == "forward" {
			count++
		}
	}
	return count
}

type forwardListReply struct {
	Status   string        `json:"status"`
	Forwards []forwardView `json:"forwards"`
}

type forwardUpdateReply struct {
	Status  string      `json:"status"`
	Forward forwardView `json:"forward"`
	Message string      `json:"message"`
}

func TestHeadlessForwardsListUpdateAndBindMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	database := savedForward{ID: 1, Label: "Database", HostLabel: "Production", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 15432, DestinationHost: "10.0.0.5", DestinationPort: 5432}
	proxy := savedForward{ID: 2, Label: "Proxy", Mode: "socks5", HostLabel: "Production", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 1080}
	legacy := savedForward{Label: "Legacy", HostLabel: "Staging", HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.1.5", DestinationPort: 80}
	state := savedState{Forwards: []savedForward{database, proxy, legacy}}
	state.ForwardBindAddresses = map[string]string{savedForwardBindKey(database): "0.0.0.0"}
	if err := saveState(path, state); err != nil {
		t.Fatal(err)
	}
	forwards := newHeadlessForwards(path)
	t.Cleanup(forwards.Close)

	readList := func() forwardListReply {
		t.Helper()
		out, err := forwards.List(tools.ForwardListArgs{})
		if err != nil {
			t.Fatal(err)
		}
		var reply forwardListReply
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			t.Fatalf("list reply %q: %v", out, err)
		}
		return reply
	}
	list := readList()
	if list.Status != "ok" || len(list.Forwards) != 3 {
		t.Fatalf("list = %+v", list)
	}
	if list.Forwards[0].ID != 1 || list.Forwards[0].Mode != "local" || list.Forwards[0].DestinationHost != "10.0.0.5" || list.Forwards[0].BindAddress != "0.0.0.0" {
		t.Fatalf("local forward view = %+v", list.Forwards[0])
	}
	if list.Forwards[1].ID != 2 || list.Forwards[1].Mode != "socks5" || list.Forwards[1].DestinationHost != "" || list.Forwards[1].BindAddress != "127.0.0.1" {
		t.Fatalf("proxy forward view = %+v", list.Forwards[1])
	}
	if list.Forwards[2].ID != 3 || list.Forwards[2].Mode != "local" {
		t.Fatalf("legacy forward did not get the next free id: %+v", list.Forwards[2])
	}

	update := func(a tools.ForwardUpdateArgs) forwardUpdateReply {
		t.Helper()
		out, err := forwards.Update(a)
		if err != nil {
			t.Fatal(err)
		}
		var reply forwardUpdateReply
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			t.Fatalf("update reply %q: %v", out, err)
		}
		return reply
	}
	newHost := " 10.0.0.9 "
	reply := update(tools.ForwardUpdateArgs{ForwardID: 1, DestinationHost: &newHost})
	if reply.Status != "saved" || reply.Forward.DestinationHost != "10.0.0.9" || reply.Forward.DestinationPort != 5432 || reply.Forward.BindAddress != "0.0.0.0" {
		t.Fatalf("updated forward reply = %+v", reply)
	}
	reloaded, entries := loadSavedForwards(t, path)
	if forwardCount(entries) != 3 {
		t.Fatalf("forward records after re-key = %d, want 3", forwardCount(entries))
	}
	var stored savedForward
	for _, entry := range reloaded.Forwards {
		if entry.ID == 1 {
			stored = entry
		}
	}
	if stored.DestinationHost != "10.0.0.9" || stored.DestinationPort != 5432 {
		t.Fatalf("stored forward = %+v", stored)
	}
	oldKey, newKey := savedForwardBindKey(database), savedForwardBindKey(stored)
	if _, stale := reloaded.ForwardBindAddresses[oldKey]; stale {
		t.Fatal("the old listener address entry survived the destination change")
	}
	if reloaded.ForwardBindAddresses[newKey] != "0.0.0.0" {
		t.Fatalf("bind addresses after update = %v", reloaded.ForwardBindAddresses)
	}

	// A legacy record with no saved number gets the number it is listed under
	// written down when it is updated.
	newPort := 8443
	reply = update(tools.ForwardUpdateArgs{ForwardID: 3, DestinationPort: &newPort})
	if reply.Status != "saved" || reply.Forward.ID != 3 || reply.Forward.DestinationHost != "10.0.1.5" || reply.Forward.DestinationPort != 8443 {
		t.Fatalf("legacy forward update = %+v", reply)
	}
	reloaded, _ = loadSavedForwards(t, path)
	for _, entry := range reloaded.Forwards {
		if entry.DestinationHost == "10.0.1.5" && (entry.ID != 3 || entry.DestinationPort != 8443) {
			t.Fatalf("legacy forward stored as %+v", entry)
		}
	}

	// A proxy forward has no stored destination, and an unknown id is refused.
	reply = update(tools.ForwardUpdateArgs{ForwardID: 2, DestinationHost: &newHost})
	if reply.Status != "validation_error" || reply.Message == "" {
		t.Fatalf("socks5 update reply = %+v", reply)
	}
	reply = update(tools.ForwardUpdateArgs{ForwardID: 99, DestinationHost: &newHost})
	if reply.Status != "not_found" {
		t.Fatalf("unknown forward reply = %+v", reply)
	}
}

func TestHeadlessCatalogOffersForwardsOnlyWithFullAccess(t *testing.T) {
	has := func(specs []tools.Spec, name string) bool {
		for _, spec := range specs {
			if spec.Name == name {
				return true
			}
		}
		return false
	}
	for _, mode := range []gate.Mode{gate.ModeObserve, gate.ModeAsk} {
		specs := (&agentAccess{mode: mode}).tools()
		if has(specs, tools.NameForwardList) || has(specs, tools.NameForwardUpdate) {
			t.Fatalf("mode %v offered port forward tools", mode)
		}
	}
	full := (&agentAccess{mode: gate.ModeAllowAll}).tools()
	if !has(full, tools.NameForwardList) || !has(full, tools.NameForwardUpdate) {
		t.Fatal("full access did not offer the port forward tools")
	}
	if !strings.Contains(agentInstructions, "forward_update") {
		t.Fatal("the agent instructions do not mention forward_update")
	}
}
