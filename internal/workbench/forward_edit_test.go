package workbench

import (
	"fmt"
	"testing"

	"motty/internal/portforward"
)

// TestForwardEditKeepsRunningListeners checks the rule a default-bind save must
// not disturb: renaming it, or changing Resume or AutoStart, keeps every running
// listener and the record identities, because none of that changes how a port
// connects. The dialog's bind address and a record's are stored the same way, so
// the default address does not read as a connection change.
func TestForwardEditKeepsRunningListeners(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprint(freePort(t)), "web.internal", "80")
	if len(state.forwards) != 1 {
		t.Fatalf("forwards = %d, want one port", len(state.forwards))
	}
	id, uid := state.forwards[0].ID, state.forwards[0].UID
	state.Click(hitForwardRowToggleList.At(int(id)))
	if state.forwards[0].runner == nil {
		t.Fatal("the rule did not start")
	}

	state.Click(hitForwardRowEditList.At(int(id)))
	replaceForwardField(state, hitForwardDialogLabel, "Web secure")
	state.Click(hitForwardDialogResume)
	state.Click(hitForwardDialogAutoStart)
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 1 {
		t.Fatalf("forwards = %d after the edit, want one port", len(state.forwards))
	}
	edited := state.forwards[0]
	if edited.Label != "Web secure" || !edited.Resume || !edited.AutoStart {
		t.Fatalf("edited = %+v, want the new name and both switches", edited)
	}
	if edited.ID != id || edited.UID != uid {
		t.Fatalf("identity = %d/%q, want %d/%q", edited.ID, edited.UID, id, uid)
	}
	if edited.runner == nil {
		t.Fatal("a settings change stopped the running listener")
	}
}

// TestForwardPortChangeKeepsTheRecord checks that typing another local port into
// a row keeps its record: the port's listener is closed, the record keeps its uid
// and number, so sync sees an edit rather than a delete and an add.
func TestForwardPortChangeKeepsTheRecord(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	first := fmt.Sprint(freePort(t))
	addForwardRuleWithPorts(t, state, "Web", first, "web.internal", "80")
	id, uid := state.forwards[0].ID, state.forwards[0].UID
	state.Click(hitForwardRowToggleList.At(int(id)))
	if state.forwards[0].runner == nil {
		t.Fatal("the rule did not start")
	}

	second := freePort(t)
	state.Click(hitForwardRowEditList.At(int(id)))
	replaceForwardField(state, hitForwardPortLocal.At(0), fmt.Sprint(second))
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 1 {
		t.Fatalf("forwards = %d, want the one edited port", len(state.forwards))
	}
	edited := state.forwards[0]
	if edited.ID != id || edited.UID != uid {
		t.Fatalf("identity = %d/%q, want %d/%q", edited.ID, edited.UID, id, uid)
	}
	if edited.LocalPort != second {
		t.Fatalf("local port = %d, want %d", edited.LocalPort, second)
	}
	if forwardRunnerActive(&edited) {
		t.Fatal("the port kept running on the number it no longer listens on")
	}
}

// TestForwardDestinationPortsPairInOrder checks a destination list that repeats a
// port: local 18092-18094 with destination 80,80,443 pairs in order instead of
// collapsing the repeats and failing the count.
func TestForwardDestinationPortsPairInOrder(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", "18092-18094", "web.internal", "80,80,443")
	if len(state.forwards) != 3 {
		t.Fatalf("forwards = %d, want three ports", len(state.forwards))
	}
	for index, want := range []struct {
		local       uint16
		destination uint16
	}{{18092, 80}, {18093, 80}, {18094, 443}} {
		got := state.forwards[index]
		if got.LocalPort != want.local || got.DestinationPort != want.destination {
			t.Fatalf("port %d = %d->%d, want %d->%d", index, got.LocalPort, got.DestinationPort, want.local, want.destination)
		}
	}
}

// TestForwardDeleteReleasesTheTunnel checks that removing a rule stops its records
// while the list still holds them: the release looks for the tunnel among the
// records, and a copy would leave the list naming it, keeping the dedicated
// forward connection open until the app exits.
func TestForwardDeleteReleasesTheTunnel(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprint(freePort(t)), "web.internal", "80")
	id := state.forwards[0].ID
	tunnel := &forwardTunnel{id: 4242, connected: true}
	state.forwardTunnels = append(state.forwardTunnels, tunnel)
	state.forwards[0].sessionID = tunnel.id
	state.selectedForwardID = id

	if removed := state.removeForwardRules([]uint32{id}); removed != 1 {
		t.Fatalf("removed = %d, want the one rule", removed)
	}
	if len(state.forwards) != 0 {
		t.Fatalf("forwards = %d, want none", len(state.forwards))
	}
	if !tunnel.closed {
		t.Fatal("the rule's dedicated tunnel is still open")
	}
}

// TestForwardDeleteMovesSelectionToARecord checks that the selection that
// replaces a removed rule names a record: the list's rows carry hosts and
// headings too, so an index into them is not a forward.
func TestForwardDeleteMovesSelectionToARecord(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	for _, label := range []string{"Web", "Data", "Cache"} {
		addForwardRuleWithPorts(t, state, label, fmt.Sprint(freePort(t)), "host.internal", "80")
	}
	if len(state.forwards) != 3 {
		t.Fatalf("forwards = %d, want three rules", len(state.forwards))
	}
	first := state.forwards[0].ID
	state.selectForward(first)
	state.rebuildForwardRows()
	if removed := state.removeForwardRules([]uint32{first}); removed != 1 {
		t.Fatalf("removed = %d, want one", removed)
	}
	if state.selectedForwardID == 0 {
		t.Fatal("the selection was left empty although two rules remain")
	}
	if _, ok := state.forwardByID(state.selectedForwardID); !ok {
		t.Fatalf("selection = %d, which names no forward", state.selectedForwardID)
	}
}

// TestForwardBindKeysFollowTheRecord checks that the device-local bind address is
// kept per record: two copies of a rule share their connection settings, so a
// key built from those would let one overwrite the other, while an address saved
// before records carried a uid is still found.
func TestForwardBindKeysFollowTheRecord(t *testing.T) {
	base := forwardRecord{
		UID: "one", Mode: portforward.ModeLocal, HostAddress: "host.internal", HostUser: "me", HostPort: 22,
		LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80,
	}
	other := base
	other.UID = "two"
	if forwardBindKey(base) == forwardBindKey(other) {
		t.Fatal("two records that share their settings share one bind address entry")
	}
	legacy := base
	legacy.UID = ""
	if forwardBindKey(legacy) != forwardBindKeyLegacy(base) {
		t.Fatal("a record without a uid does not keep the key it was saved under")
	}
	addresses := map[string]string{forwardBindKeyLegacy(base): "0.0.0.0"}
	if got := forwardBindAddressFrom(base, addresses); got != "0.0.0.0" {
		t.Fatalf("address = %q, want the one saved before the uid", got)
	}
	addresses[forwardBindKey(base)] = "10.1.1.1"
	if got := forwardBindAddressFrom(base, addresses); got != "10.1.1.1" {
		t.Fatalf("address = %q, want the record's own entry", got)
	}
}

// TestForwardEditKeepsPortRowOrder checks a rule saved with several rows: opening
// it again lists one row per record, and saving it untouched keeps every record
// and its listener rather than rebuilding the rule.
func TestForwardEditKeepsPortRowOrder(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	locals := fmt.Sprintf("%d,%d", freePort(t), freePort(t))
	addForwardRuleWithPorts(t, state, "Web", locals, "web.internal", "80")
	if len(state.forwards) != 2 {
		t.Fatalf("forwards = %d, want two ports", len(state.forwards))
	}
	before := append([]forwardRecord(nil), state.forwards...)
	// The rule's switch starts every port of it at once.
	state.Click(hitForwardRowToggleList.At(int(before[0].ID)))
	for index := range state.forwards {
		if state.forwards[index].runner == nil {
			t.Fatalf("port %d did not start", state.forwards[index].ID)
		}
	}
	state.Click(hitForwardRowEditList.At(int(before[0].ID)))
	if got := len(state.forwardEditor.ports); got != 2 {
		t.Fatalf("editor rows = %d, want one per record", got)
	}
	for index, row := range state.forwardEditor.ports {
		if row.uid != before[index].UID {
			t.Fatalf("row %d remembers %q, want the record's uid", index, row.uid)
		}
	}
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("forwards = %d after an untouched save, want two", len(state.forwards))
	}
	for index := range state.forwards {
		got := state.forwards[index]
		if got.ID != before[index].ID || got.UID != before[index].UID {
			t.Fatalf("record %d = %d/%q, want %d/%q", index, got.ID, got.UID, before[index].ID, before[index].UID)
		}
		if got.runner == nil {
			t.Fatalf("record %d stopped although nothing changed", index)
		}
	}
}
