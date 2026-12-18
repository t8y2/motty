package workbench

import (
	"encoding/json"
	"fmt"
	"testing"

	"motty/internal/portforward"
)

// TestForwardRecordIdentityPrefersUID checks the identity a saved forward carries
// into the shared store: a record that has a uid is that uid, so two records with
// the same listener and destination stay distinct, while a record saved before the
// field existed keeps the identity its connection settings give it.
func TestForwardRecordIdentityPrefersUID(t *testing.T) {
	base := savedForward{
		Label: "Web", HostLabel: "Staging", HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22,
		LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80,
	}
	copied := base
	base.UID = newForwardUID()
	copied.UID = newForwardUID()
	if base.UID == copied.UID {
		t.Fatal("two generated record identities are equal")
	}
	if savedForwardRecordID(base) == savedForwardRecordID(copied) {
		t.Fatal("records with different uids share a configuration key")
	}
	legacy := base
	legacy.UID = ""
	legacyCopy := legacy
	if savedForwardRecordID(legacy) != savedForwardRecordID(legacyCopy) {
		t.Fatal("a record saved before uid does not keep its connection-settings key")
	}
	if savedForwardRecordID(legacy) == savedForwardRecordID(base) {
		t.Fatal("a legacy record and a uid record share a configuration key")
	}
}

// TestForwardRecordKeyMatchesSavedForwardID keeps the sync encoder's key and the
// saved record's key the same value: a change to one would make a saved forward
// look like a deletion and an addition to the next computer to sync.
func TestForwardRecordKeyMatchesSavedForwardID(t *testing.T) {
	for _, entry := range []savedForward{
		{Label: "Web", HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
		{UID: "c41ab35a", Label: "Web", HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
	} {
		raw, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]json.RawMessage{}
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if got, want := forwardRecordKey(fields), savedForwardRecordID(entry); got != want {
			t.Fatalf("sync key = %q, saved record key = %q for %+v", got, want, entry)
		}
	}
}

// TestForwardRulesSplitSettingsThatDiffer groups the saved forwards by name and by
// the settings their ports share: a label hand-edited into two hosts is two rules,
// not one with mixed settings.
func TestForwardRulesSplitSettingsThatDiffer(t *testing.T) {
	state := &State{}
	state.forwards = []forwardRecord{
		{ID: 1, Label: "Web", HostAddress: "one.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
		{ID: 2, Label: "Web", HostAddress: "one.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8081, DestinationHost: "web.internal", DestinationPort: 443},
		{ID: 3, Label: "Web", HostAddress: "two.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8082, DestinationHost: "web.internal", DestinationPort: 80},
	}
	rules := state.forwardRules()
	if len(rules) != 2 {
		t.Fatalf("rules = %d, want 2: %+v", len(rules), rules)
	}
	if len(rules[0].Entries) != 2 || len(rules[1].Entries) != 1 {
		t.Fatalf("rule ports = %d and %d, want 2 and 1", len(rules[0].Entries), len(rules[1].Entries))
	}
	entries := state.forwardRuleEntries(*rules[0].Entries[0])
	if len(entries) != 2 {
		t.Fatalf("rule entries = %d, want the two ports of the first host", len(entries))
	}
}

// TestForwardRuleRowShowsEveryPortAsOneRow makes a rule of two ports: the page
// lists it once, its status counts the ports that run, and its buttons act on
// all of them.
func TestForwardRuleRowShowsEveryPortAsOneRow(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionForwards
	state.forwards = []forwardRecord{
		{ID: 1, Label: "Web", Mode: portforward.ModeLocal, HostLabel: "Staging", HostAddress: "staging.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
		{ID: 2, Label: "Web", Mode: portforward.ModeLocal, HostLabel: "Staging", HostAddress: "staging.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 8081, DestinationHost: "web.internal", DestinationPort: 443},
	}
	state.rebuildForwardRows()
	if len(state.forwardRows) != 5 {
		t.Fatalf("rows = %d, want the host, the rule, its ports' heading and two ports", len(state.forwardRows))
	}
	rule := state.forwardRows[1].Rule
	if state.forwardRows[0].Kind != forwardRowHost || state.forwardRows[1].Kind != forwardRowRule ||
		state.forwardRows[2].Kind != forwardRowPortHeading ||
		state.forwardRows[3].Kind != forwardRowPort || state.forwardRows[4].Kind != forwardRowPort {
		t.Fatalf("row kinds = %v, %v, %v, %v, %v", state.forwardRows[0].Kind, state.forwardRows[1].Kind,
			state.forwardRows[2].Kind, state.forwardRows[3].Kind, state.forwardRows[4].Kind)
	}
	if host := state.forwardRows[0].Host; host.Label != "Staging" || host.ports() != 2 || len(host.Rules) != 1 {
		t.Fatalf("host row = %+v, want Staging with one rule of two ports", host)
	}
	if node := state.forwardRowNode(0); !node.Branch || !node.Expanded || node.Depth != 0 {
		t.Fatalf("host node = %+v, want an open branch at the root", node)
	}
	if node := state.forwardRowNode(1); !node.Branch || !node.Expanded || node.Depth != 1 {
		t.Fatalf("rule node = %+v, want an open branch under the host", node)
	}
	if node := state.forwardRowNode(2); node.Depth != 2 || node.Branch || !node.Disabled {
		t.Fatalf("heading node = %+v, want a disabled caption under the rule", node)
	}
	if node := state.forwardRowNode(3); node.Depth != 2 || node.Branch {
		t.Fatalf("port node = %+v, want a leaf under the rule", node)
	}
	state.forwards[0].status, state.forwards[1].status = forwardRunning, forwardStopped
	if label, _ := rule.badge(state.messages, state.pal); label != fmt.Sprintf(state.messages.ForwardRuleProgressFmt, 1, 2) {
		t.Fatalf("rule badge = %q, want the running count", label)
	}
	state.refreshForwardCount()
	if want := fmt.Sprintf(state.messages.ForwardRuleCountFmt, 1, 2); state.forwardCountText != want {
		t.Fatalf("count text = %q, want %q", state.forwardCountText, want)
	}

	// The rule's chevron folds its ports away and shows them again.
	state.toggleForwardRow(1)
	if len(state.forwardRows) != 2 {
		t.Fatalf("rows after closing the rule = %d, want the host and the rule", len(state.forwardRows))
	}
	state.toggleForwardRow(1)
	if len(state.forwardRows) != 5 {
		t.Fatalf("rows after opening the rule = %d, want its ports again", len(state.forwardRows))
	}

	// The host's chevron folds every rule it carries away, and back.
	state.toggleForwardRow(0)
	if len(state.forwardRows) != 1 {
		t.Fatalf("rows after closing the host = %d, want the host alone", len(state.forwardRows))
	}
	state.toggleForwardRow(0)
	if len(state.forwardRows) != 5 {
		t.Fatalf("rows after opening the host = %d, want its rules again", len(state.forwardRows))
	}

	// A port's own button stops that port only.
	state.forwards[0].pending, state.forwards[1].pending = true, true
	state.Click(hitForwardPortToggle.At(1))
	if state.forwards[0].pending || !state.forwards[1].pending {
		t.Fatalf("port toggle changed both ports: %+v", state.forwards)
	}

	// One press stops every port of the rule.
	state.Click(hitForwardRowToggleList.At(1))
	if state.forwards[0].pending || state.forwards[1].pending {
		t.Fatalf("toggle left ports pending: %+v", state.forwards)
	}

	// One press asks before the rule, ports and all, is removed.
	state.Click(hitForwardRowRemoveList.At(1))
	if len(state.forwards) != 2 {
		t.Fatalf("forwards after asking = %d, want the rule still saved", len(state.forwards))
	}
	state.Click(hitForwardDeleteConfirm)
	if len(state.forwards) != 0 {
		t.Fatalf("forwards after remove = %d, want the whole rule gone", len(state.forwards))
	}
	if len(state.forwardRows) != 0 {
		t.Fatalf("rows after remove = %d, want none", len(state.forwardRows))
	}
}

// TestForwardHostRowGroupsTheRulesThatShareIt lists two hosts: each heads its
// own rules, named in order, and the host's switch starts every port under it
// while a rule's own switch touches only that rule.
func TestForwardHostRowGroupsTheRulesThatShareIt(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionForwards
	state.forwards = []forwardRecord{
		{ID: 1, Label: "Web", Mode: portforward.ModeLocal, HostLabel: "Staging", HostAddress: "staging.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
		{ID: 2, Label: "Api", Mode: portforward.ModeLocal, HostLabel: "Staging", HostAddress: "staging.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 8081, DestinationHost: "api.internal", DestinationPort: 80},
		{ID: 3, Label: "Db", Mode: portforward.ModeLocal, HostLabel: "Production", HostAddress: "prod.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 9000, DestinationHost: "db.internal", DestinationPort: 5432},
	}
	state.rebuildForwardRows()
	if len(state.forwardHosts) != 2 {
		t.Fatalf("hosts = %d, want one row per host", len(state.forwardHosts))
	}
	if state.forwardHosts[0].Label != "Production" || state.forwardHosts[1].Label != "Staging" {
		t.Fatalf("hosts = %q and %q, want them sorted by name",
			state.forwardHosts[0].Label, state.forwardHosts[1].Label)
	}
	if rules := state.forwardHosts[1].Rules; len(rules) != 2 || rules[0].Label != "Api" || rules[1].Label != "Web" {
		t.Fatalf("staging rules = %+v, want Api then Web", rules)
	}
	if rows := state.forwardRows; len(rows) != 5 || rows[0].Kind != forwardRowHost ||
		rows[1].Kind != forwardRowRule || rows[2].Kind != forwardRowHost ||
		rows[3].Kind != forwardRowRule || rows[4].Kind != forwardRowRule {
		t.Fatalf("rows = %d, want host, rule, host, rule, rule", len(rows))
	}

	// The host's own switch stops every port under it, and nothing under another.
	for index := range state.forwards {
		state.forwards[index].pending = true
	}
	state.Click(hitForwardHostStartStop.At(1))
	if state.forwards[0].pending || state.forwards[1].pending {
		t.Fatalf("host switch left a port of its own host pending: %+v", state.forwards)
	}
	if !state.forwards[2].pending {
		t.Fatalf("host switch stopped a port of another host: %+v", state.forwards)
	}
}
