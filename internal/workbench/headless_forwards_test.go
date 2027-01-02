package workbench

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
	"motty/internal/portforward"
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

func TestHeadlessForwardsDuplicateIDsKeepSeparateBindAddresses(t *testing.T) {
	listForwards := func(t *testing.T, forwards *headlessForwards) forwardListReply {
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

	t.Run("update and remove renumbered rule", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.db")
		local := savedForward{ID: 1, Label: "Local", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.0.1", DestinationPort: 80}
		synced := local
		synced.Label, synced.LocalPort = "Synced", 8081
		localKey := savedForwardBindKey(local)
		if err := saveState(path, savedState{
			Forwards:             []savedForward{synced, local},
			ForwardBindAddresses: map[string]string{localKey: "0.0.0.0"},
		}); err != nil {
			t.Fatal(err)
		}
		forwards := newHeadlessForwards(path)
		t.Cleanup(forwards.Close)

		list := listForwards(t, forwards)
		if len(list.Forwards) != 2 ||
			list.Forwards[0].ID != 1 || list.Forwards[0].Label != "Synced" || list.Forwards[0].BindAddress != defaultForwardBindAddress ||
			list.Forwards[1].ID != 2 || list.Forwards[1].Label != "Local" || list.Forwards[1].BindAddress != "0.0.0.0" {
			t.Fatalf("listed duplicate-ID forwards = %+v", list.Forwards)
		}

		newHost := "10.0.0.2"
		out, err := forwards.Update(tools.ForwardUpdateArgs{ForwardID: 2, DestinationHost: &newHost})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 2 || reply.Forward.Label != "Local" || reply.Forward.BindAddress != "0.0.0.0" {
			t.Fatalf("updated duplicate-ID forward = %+v", reply)
		}
		reloaded, _ := loadSavedForwards(t, path)
		updatedLocal := local
		updatedLocal.DestinationHost = newHost
		updatedLocalRecord, _ := forwardRecordFromSaved(updatedLocal, updatedLocal.ID)
		if len(reloaded.ForwardBindAddresses) != 2 ||
			reloaded.ForwardBindAddresses[savedForwardBindKey(updatedLocal)] != "0.0.0.0" ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(updatedLocalRecord)] != "0.0.0.0" {
			t.Fatalf("bind addresses after update = %v", reloaded.ForwardBindAddresses)
		}

		out, err = forwards.Remove(tools.ForwardRemoveArgs{ForwardID: 2})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 2 || reply.Forward.Label != "Local" || reply.Forward.BindAddress != "0.0.0.0" {
			t.Fatalf("removed duplicate-ID forward = %+v", reply)
		}
		reloaded, _ = loadSavedForwards(t, path)
		if len(reloaded.Forwards) != 1 || reloaded.Forwards[0].Label != "Synced" {
			t.Fatalf("forwards after remove = %+v", reloaded.Forwards)
		}
		if len(reloaded.ForwardBindAddresses) != 0 {
			t.Fatalf("bind addresses after remove = %v", reloaded.ForwardBindAddresses)
		}
	})

	t.Run("remove incoming rule preserves renumbered rule address", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.db")
		local := savedForward{ID: 1, Label: "Local", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.0.1", DestinationPort: 80}
		synced := local
		synced.Label, synced.LocalPort = "Synced", 8081
		localKey := savedForwardBindKey(local)
		if err := saveState(path, savedState{
			Forwards:             []savedForward{synced, local},
			ForwardBindAddresses: map[string]string{localKey: "0.0.0.0"},
		}); err != nil {
			t.Fatal(err)
		}
		forwards := newHeadlessForwards(path)
		t.Cleanup(forwards.Close)

		out, err := forwards.Remove(tools.ForwardRemoveArgs{ForwardID: 1})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 1 || reply.Forward.Label != "Synced" || reply.Forward.BindAddress != defaultForwardBindAddress {
			t.Fatalf("removed incoming forward = %+v", reply)
		}
		reloaded, _ := loadSavedForwards(t, path)
		if len(reloaded.Forwards) != 1 || reloaded.Forwards[0].Label != "Local" {
			t.Fatalf("forwards after removing incoming = %+v", reloaded.Forwards)
		}
		localRecord, _ := forwardRecordFromSaved(local, local.ID)
		if len(reloaded.ForwardBindAddresses) != 2 ||
			reloaded.ForwardBindAddresses[localKey] != "0.0.0.0" ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(localRecord)] != "0.0.0.0" {
			t.Fatalf("bind addresses after removing incoming = %v", reloaded.ForwardBindAddresses)
		}
		list := listForwards(t, forwards)
		if len(list.Forwards) != 1 || list.Forwards[0].ID != 1 || list.Forwards[0].Label != "Local" || list.Forwards[0].BindAddress != "0.0.0.0" {
			t.Fatalf("listed remaining forward = %+v", list.Forwards)
		}
	})

	t.Run("remove keyed rule does not leak endpoint entry to sibling", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.db")
		first := savedForward{ID: 1, Label: "First", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.0.1", DestinationPort: 80}
		second := first
		second.ID, second.Label = 2, "Second"
		firstRecord, _ := forwardRecordFromSaved(first, first.ID)
		firstKey := labeledForwardBindKey(firstRecord)
		legacyKey := savedForwardBindKey(second)
		if err := saveState(path, savedState{
			Forwards:             []savedForward{first, second},
			ForwardBindAddresses: map[string]string{firstKey: "0.0.0.0", legacyKey: "::1"},
		}); err != nil {
			t.Fatal(err)
		}
		forwards := newHeadlessForwards(path)
		t.Cleanup(forwards.Close)

		out, err := forwards.Remove(tools.ForwardRemoveArgs{ForwardID: 1})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 1 || reply.Forward.Label != "First" || reply.Forward.BindAddress != "0.0.0.0" {
			t.Fatalf("removed first forward = %+v", reply)
		}
		reloaded, _ := loadSavedForwards(t, path)
		if len(reloaded.ForwardBindAddresses) != 0 {
			t.Fatalf("bind addresses after removing first = %v", reloaded.ForwardBindAddresses)
		}
		list := listForwards(t, forwards)
		if len(list.Forwards) != 1 || list.Forwards[0].ID != 2 || list.Forwards[0].Label != "Second" || list.Forwards[0].BindAddress != defaultForwardBindAddress {
			t.Fatalf("listed remaining forward = %+v", list.Forwards)
		}
	})

	t.Run("update changes endpoint sharing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.db")
		first := savedForward{ID: 1, Label: "First", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "10.0.0.1", DestinationPort: 80}
		second := first
		second.ID, second.Label, second.DestinationHost = 2, "Second", "10.0.0.2"
		firstUniqueKey := savedForwardBindKey(first)
		secondUniqueKey := savedForwardBindKey(second)
		if err := saveState(path, savedState{
			Forwards:             []savedForward{first, second},
			ForwardBindAddresses: map[string]string{firstUniqueKey: "0.0.0.0", secondUniqueKey: "::1"},
		}); err != nil {
			t.Fatal(err)
		}
		forwards := newHeadlessForwards(path)
		t.Cleanup(forwards.Close)

		checkListed := func(stage string) {
			t.Helper()
			list := listForwards(t, forwards)
			got := make(map[string]string, len(list.Forwards))
			for _, forward := range list.Forwards {
				got[forward.Label] = forward.BindAddress
			}
			if len(list.Forwards) != 2 || got["First"] != "0.0.0.0" || got["Second"] != "::1" {
				t.Fatalf("listed %s forwards = %+v", stage, list.Forwards)
			}
		}

		sharedDest := second.DestinationHost
		out, err := forwards.Update(tools.ForwardUpdateArgs{ForwardID: 1, DestinationHost: &sharedDest})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 1 || reply.Forward.BindAddress != "0.0.0.0" {
			t.Fatalf("shared update reply = %+v", reply)
		}
		sharedFirst := first
		sharedFirst.DestinationHost = sharedDest
		sharedFirstRecord, _ := forwardRecordFromSaved(sharedFirst, sharedFirst.ID)
		secondRecord, _ := forwardRecordFromSaved(second, second.ID)
		reloaded, _ := loadSavedForwards(t, path)
		if len(reloaded.ForwardBindAddresses) != 2 ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(sharedFirstRecord)] != "0.0.0.0" ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(secondRecord)] != "::1" {
			t.Fatalf("bind addresses after sharing endpoints = %v", reloaded.ForwardBindAddresses)
		}
		checkListed("shared")

		origDest := first.DestinationHost
		out, err = forwards.Update(tools.ForwardUpdateArgs{ForwardID: 1, DestinationHost: &origDest})
		if err != nil {
			t.Fatal(err)
		}
		if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.ID != 1 || reply.Forward.BindAddress != "0.0.0.0" {
			t.Fatalf("unshared update reply = %+v", reply)
		}
		firstRecord, _ := forwardRecordFromSaved(first, first.ID)
		reloaded, _ = loadSavedForwards(t, path)
		if len(reloaded.ForwardBindAddresses) != 4 ||
			reloaded.ForwardBindAddresses[firstUniqueKey] != "0.0.0.0" ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(firstRecord)] != "0.0.0.0" ||
			reloaded.ForwardBindAddresses[secondUniqueKey] != "::1" ||
			reloaded.ForwardBindAddresses[labeledForwardBindKey(secondRecord)] != "::1" {
			t.Fatalf("bind addresses after separating endpoints = %v", reloaded.ForwardBindAddresses)
		}
		checkListed("separated")
	})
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
		specs := tools.Headless((&agentAccess{mode: mode}).offers(AgentOptions{}))
		if has(specs, tools.NameForwardList) || has(specs, tools.NameForwardUpdate) || has(specs, tools.NameForwardCreate) || has(specs, tools.NameForwardRemove) {
			t.Fatalf("mode %v offered port forward tools", mode)
		}
	}
	full := tools.Headless((&agentAccess{mode: gate.ModeAllowAll}).offers(AgentOptions{}))
	for _, name := range []string{tools.NameForwardList, tools.NameForwardUpdate, tools.NameForwardCreate, tools.NameForwardRemove} {
		if !has(full, name) {
			t.Fatalf("full access did not offer %s", name)
		}
	}
	for _, name := range []string{"forward_update", "forward_create", "forward_remove"} {
		if !strings.Contains(agentInstructions, name) {
			t.Fatalf("the agent instructions do not mention %s", name)
		}
	}
}

func TestHeadlessForwardsCreateAndRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	database := savedForward{ID: 1, Label: "Database", HostLabel: "Production", HostAddress: "prod.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 15432, DestinationHost: "10.0.0.5", DestinationPort: 5432}
	if err := saveState(path, savedState{Forwards: []savedForward{database}}); err != nil {
		t.Fatal(err)
	}
	forwards := newHeadlessForwards(path)
	t.Cleanup(forwards.Close)
	host := Host{Label: "Staging", Address: "staging.example.com", User: "deploy", Port: 22}
	create := func(a tools.ForwardCreateArgs) forwardUpdateReply {
		t.Helper()
		out, err := forwards.Create(a, host)
		if err != nil {
			t.Fatal(err)
		}
		var reply forwardUpdateReply
		if err := json.Unmarshal([]byte(out), &reply); err != nil {
			t.Fatalf("create reply %q: %v", out, err)
		}
		return reply
	}
	reply := create(tools.ForwardCreateArgs{Label: "Proxy", Mode: portforward.ModeSOCKS5, LocalPort: 1080, BindAddress: "0.0.0.0", AutoStart: true})
	if reply.Status != "saved" || reply.Forward.ID != 2 || reply.Forward.Label != "Proxy" || reply.Forward.Mode != "socks5" ||
		reply.Forward.HostAddress != "staging.example.com" || reply.Forward.BindAddress != "0.0.0.0" || reply.Forward.LocalPort != 1080 || !reply.Forward.AutoStart {
		t.Fatalf("created forward = %+v", reply)
	}
	reloaded, entries := loadSavedForwards(t, path)
	if forwardCount(entries) != 2 {
		t.Fatalf("forward records after create = %d, want 2", forwardCount(entries))
	}
	var stored savedForward
	for _, entry := range reloaded.Forwards {
		if entry.Label == "Proxy" {
			stored = entry
		}
	}
	if stored.ID != 2 || stored.HostPort != 22 || reloaded.ForwardBindAddresses[savedForwardBindKey(stored)] != "0.0.0.0" {
		t.Fatalf("stored forward = %+v, bind addresses = %v", stored, reloaded.ForwardBindAddresses)
	}

	// A repeated name and a record with the same configuration identity are refused.
	if out, err := forwards.Create(tools.ForwardCreateArgs{Label: "database", Mode: portforward.ModeLocal, LocalPort: 8080, DestinationHost: "10.0.0.1", DestinationPort: 80}, host); err != nil {
		t.Fatal(err)
	} else if reply := parseForwardReply(t, out); reply.Status != "validation_error" || reply.Message == "" {
		t.Fatalf("duplicate label reply = %+v", reply)
	}
	if out, err := forwards.Create(tools.ForwardCreateArgs{Label: "Database copy", Mode: portforward.ModeLocal, LocalPort: 5432, DestinationHost: "10.0.0.5", DestinationPort: 5432}, Host{Label: "Production", Address: "prod.example.com", User: "deploy", Port: 22}); err != nil {
		t.Fatal(err)
	} else if reply := parseForwardReply(t, out); reply.Status != "saved" {
		t.Fatalf("distinct forward reply = %+v", reply)
	}
	// The same host and destination with a repeated name is refused before saving.
	if out, err := forwards.Create(tools.ForwardCreateArgs{Label: "Proxy 2", Mode: portforward.ModeSOCKS5, LocalPort: 1080}, host); err != nil {
		t.Fatal(err)
	} else if reply := parseForwardReply(t, out); reply.Status != "validation_error" {
		t.Fatalf("duplicate identity reply = %+v", reply)
	}

	removed, err := forwards.Remove(tools.ForwardRemoveArgs{ForwardID: 2})
	if err != nil {
		t.Fatal(err)
	}
	removedReply := parseForwardReply(t, removed)
	if removedReply.Status != "saved" || removedReply.Forward.ID != 2 || removedReply.Forward.Label != "Proxy" {
		t.Fatalf("removed forward = %+v", removedReply)
	}
	reloaded, entries = loadSavedForwards(t, path)
	if forwardCount(entries) != 2 {
		t.Fatalf("forward records after remove = %d, want 2", forwardCount(entries))
	}
	if len(reloaded.ForwardBindAddresses) != 0 {
		t.Fatalf("bind addresses after remove = %v", reloaded.ForwardBindAddresses)
	}
	for _, entry := range reloaded.Forwards {
		if entry.Label == "Proxy" {
			t.Fatal("removed forward is still saved")
		}
	}
	out, err := forwards.Remove(tools.ForwardRemoveArgs{ForwardID: 99})
	if err != nil {
		t.Fatal(err)
	}
	if reply := parseForwardReply(t, out); reply.Status != "not_found" {
		t.Fatalf("unknown remove reply = %+v", reply)
	}
}

func TestHeadlessForwardsCreateIgnoresStaleBindAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	stale := forwardRecord{
		Label: "Proxy", Mode: portforward.ModeSOCKS5,
		HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 1080,
	}
	if err := saveState(path, savedState{
		ForwardBindAddresses: map[string]string{
			forwardBindKey(stale):        "0.0.0.0",
			labeledForwardBindKey(stale): "::1",
		},
	}); err != nil {
		t.Fatal(err)
	}
	forwards := newHeadlessForwards(path)
	t.Cleanup(forwards.Close)

	host := Host{Label: "Staging", Address: "staging.example.com", User: "deploy", Port: 22}
	out, err := forwards.Create(tools.ForwardCreateArgs{Label: "Proxy", Mode: portforward.ModeSOCKS5, LocalPort: 1080}, host)
	if err != nil {
		t.Fatal(err)
	}
	if reply := parseForwardReply(t, out); reply.Status != "saved" || reply.Forward.BindAddress != defaultForwardBindAddress {
		t.Fatalf("created forward = %+v", reply)
	}
	reloaded, _ := loadSavedForwards(t, path)
	if len(reloaded.ForwardBindAddresses) != 0 {
		t.Fatalf("stale bind addresses survived create: %v", reloaded.ForwardBindAddresses)
	}
}

func parseForwardReply(t *testing.T, raw string) forwardUpdateReply {
	t.Helper()
	var reply forwardUpdateReply
	if err := json.Unmarshal([]byte(raw), &reply); err != nil {
		t.Fatalf("forward reply %q: %v", raw, err)
	}
	return reply
}
