package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"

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
		if row.recordID != before[index].ID {
			t.Fatalf("row %d remembers record %d, want %d", index, row.recordID, before[index].ID)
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

// TestForwardEditRefusesARuleThatChangedMeanwhile checks a rule edited while one
// of its ports is removed elsewhere (MCP, sync): saving would bring the removed
// port back as a new record, so the dialog refuses and keeps the list as it is.
// MCP itself refuses to touch any port of the rule while the dialog is open.
func TestForwardEditRefusesARuleThatChangedMeanwhile(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprintf("%d,%d", freePort(t), freePort(t)), "web.internal", "80")
	if len(state.forwards) != 2 {
		t.Fatalf("forwards = %d, want two ports", len(state.forwards))
	}
	first, second := state.forwards[0], state.forwards[1]
	state.Click(hitForwardRowEditList.At(int(first.ID)))
	if !state.forwardDialogEdits(second.ID) {
		t.Fatal("the dialog does not claim the rule's second port")
	}
	if _, err := state.desktopMCPRemoveForward(second); err == nil {
		t.Fatal("MCP removed a port of the rule the dialog is editing")
	}

	// A removal that reached the list anyway (a sync reload) is not undone.
	state.forwards = state.forwards[:1]
	state.Click(hitForwardDialogSubmit)
	if state.forwardDialogError != state.messages.ErrForwardEditChanged {
		t.Fatalf("submit error = %q, want the changed-rule error", state.forwardDialogError)
	}
	if len(state.forwards) != 1 || state.forwards[0].ID != first.ID {
		t.Fatalf("forwards = %+v, want the one port left", state.forwards)
	}
}

// TestForwardHostSwitchUsesTheCurrentRecords checks the host row's switch after
// the records were replaced since the page was declared (a sync reload does
// that): the switch must act on the records in the list, not on the ones the
// page captured.
func TestForwardHostSwitchUsesTheCurrentRecords(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionForwards
	state.forwards = []forwardRecord{
		{ID: 1, Label: "Web", Mode: portforward.ModeLocal, HostLabel: "Staging", HostAddress: "staging.example.com",
			HostUser: "deploy", HostPort: 22, LocalPort: 8080, DestinationHost: "web.internal", DestinationPort: 80},
	}
	state.rebuildForwardRows()
	// The list is replaced after the declare; the new record is pending.
	state.forwards = []forwardRecord{state.forwards[0]}
	state.forwards[0].pending = true
	state.toggleForwardHost(0)
	if state.forwards[0].pending {
		t.Fatal("the host switch stopped a captured copy instead of the record in the list")
	}
}

// TestForwardCopyNameCountsOn checks that copying a rule whose name already ends
// in a number counts on from it.
func TestForwardCopyNameCountsOn(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.forwards = []forwardRecord{{ID: 1, Label: "Web"}, {ID: 2, Label: "Web 2"}}
	for base, want := range map[string]string{"Web": "Web 3", "Web 2": "Web 3", "Web 9": "Web 10", "2": "2 2"} {
		if got := state.freeForwardLabel(base); got != want {
			t.Fatalf("copy of %q = %q, want %q", base, got, want)
		}
	}
}

// TestForwardSyncRestoreReleasesTheTunnel checks a reload that drops a forward
// running over its own tunnel: the forward stops and the tunnel closes, instead
// of the connection staying open with nothing on it.
func TestForwardSyncRestoreReleasesTheTunnel(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	tunnel := &forwardTunnel{id: 4243, connected: true}
	state.forwardTunnels = append(state.forwardTunnels, tunnel)
	state.forwards = []forwardRecord{{ID: 1, UID: "web", Label: "Web", Mode: portforward.ModeLocal,
		HostAddress: "staging.example.com", HostUser: "deploy", HostPort: 22, LocalPort: 8080,
		DestinationHost: "web.internal", DestinationPort: 80, sessionID: tunnel.id, pending: true}}
	state.restoreForwardsWithBindAddresses(nil, nil)
	if len(state.forwards) != 0 {
		t.Fatalf("forwards = %d, want none", len(state.forwards))
	}
	if !tunnel.closed {
		t.Fatal("the dropped forward's tunnel is still open")
	}
}

// TestForwardSearchTakesTypedText checks the search box through the path the
// desktop and web input resolvers take: they ask EditorFor which editor backs
// the focused field, so a field it does not name takes no keys at all.
func TestForwardSearchTakesTypedText(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprint(freePort(t)), "web.internal", "80")
	addForwardRuleWithPorts(t, state, "Data", fmt.Sprint(freePort(t)), "db.internal", "5432")
	visibleRules := func() []string {
		state.rebuildForwardRows()
		var labels []string
		for _, row := range state.forwardRows {
			if row.Kind == forwardRowRule {
				labels = append(labels, row.Rule.Label)
			}
		}
		return labels
	}

	state.Click(hitForwardSearch)
	if state.EditorFor(hitForwardSearch) == nil {
		t.Fatal("the search box has no editor, so typed text never reaches it")
	}
	typeInto(state, hitForwardSearch, "db.int")
	if got := visibleRules(); len(got) != 1 || got[0] != "Data" {
		t.Fatalf("rules after typing = %v, want only Data", got)
	}
	state.Key(gfx.KeyEvent{Target: hitForwardSearch, Key: gfx.KeyEscape})
	if got := visibleRules(); len(got) != 2 {
		t.Fatalf("rules after Esc = %v, want both", got)
	}
	state.activeSection = sectionHosts
	if state.EditorFor(hitForwardSearch) != nil {
		t.Fatal("the search box takes text while another page is shown")
	}
}

// TestForwardEditRefusesASyncChangeUnderTheSameNumber checks a port changed by a
// sync while the dialog is open, keeping its number: saving would write the
// value the dialog loaded back over it, so the save is refused.
func TestForwardEditRefusesASyncChangeUnderTheSameNumber(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprint(freePort(t)), "web.internal", "80")
	id := state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(id)))
	state.forwards[0].DestinationPort = 8081
	state.Click(hitForwardDialogSubmit)
	if state.forwardDialogError != state.messages.ErrForwardEditChanged {
		t.Fatalf("submit error = %q, want the changed-rule error", state.forwardDialogError)
	}
	if got := state.forwards[0].DestinationPort; got != 8081 {
		t.Fatalf("destination port = %d, want the synced 8081 kept", got)
	}

	// Another uid under the same number is another record: refused too.
	state.closeForwardDialog()
	state.Click(hitForwardRowEditList.At(int(id)))
	state.forwards[0].UID = "replaced-elsewhere"
	state.Click(hitForwardDialogSubmit)
	if state.forwardDialogError != state.messages.ErrForwardEditChanged {
		t.Fatalf("submit error after a uid change = %q, want the changed-rule error", state.forwardDialogError)
	}
}

// TestForwardEditKeepsALegacyRecordGivenAUID checks a record saved before uids
// that a sync gives one while the dialog is open: it is the same record, so
// saving keeps its number, the uid it was given and its running listener.
func TestForwardEditKeepsALegacyRecordGivenAUID(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprint(freePort(t)), "web.internal", "80")
	id := state.forwards[0].ID
	state.forwards[0].UID = ""
	state.Click(hitForwardRowToggleList.At(int(id)))
	if state.forwards[0].runner == nil {
		t.Fatal("the rule did not start")
	}
	state.Click(hitForwardRowEditList.At(int(id)))
	state.forwards[0].UID = "given-by-sync"
	replaceForwardField(state, hitForwardDialogLabel, "Web secure")
	state.Click(hitForwardDialogSubmit)
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
	if len(state.forwards) != 1 {
		t.Fatalf("forwards = %d, want the one record", len(state.forwards))
	}
	got := state.forwards[0]
	if got.ID != id || got.UID != "given-by-sync" || got.Label != "Web secure" {
		t.Fatalf("record = %d/%q/%q, want %d/%q renamed", got.ID, got.UID, got.Label, id, "given-by-sync")
	}
	if got.runner == nil {
		t.Fatal("saving a rename stopped the listener")
	}
}

// TestForwardDuplicateRowKeepsPortExpressions checks that duplicating a row
// copies its fields as typed: a destination list such as 80,443 is not read as
// one number and dropped.
func TestForwardDuplicateRowKeepsPortExpressions(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardPortLocal.At(0), "18092,18093")
	replaceForwardField(state, hitForwardPortDestination.At(0), "web.internal")
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), "80,443")
	state.Click(hitForwardPortDuplicate.At(0))
	if len(state.forwardEditor.ports) != 2 {
		t.Fatalf("rows = %d, want the copy under the first", len(state.forwardEditor.ports))
	}
	copied := state.forwardEditor.ports[1]
	for field, want := range map[forwardPortField]string{
		forwardPortFieldLocal: "18092,18093", forwardPortFieldDestination: "web.internal", forwardPortFieldDestinationPort: "80,443",
	} {
		if got := copied.value(field); got != want {
			t.Fatalf("copied field %d = %q, want %q", field, got, want)
		}
	}
}
