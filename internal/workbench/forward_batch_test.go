package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/text"
)

// addForwardRuleWithPorts saves a rule whose one port row asks for every local
// port in the list, the way the dialog's port field takes them.
func addForwardRuleWithPorts(t testing.TB, state *State, label, locals, destination, destinationPort string) {
	t.Helper()
	openForwardEditor(t, state)
	replaceForwardField(state, hitForwardDialogLabel, label)
	replaceForwardField(state, hitForwardPortLocal.At(0), locals)
	replaceForwardField(state, hitForwardPortDestination.At(0), destination)
	replaceForwardField(state, hitForwardPortDestinationPort.At(0), destinationPort)
	state.submitForwardDialog()
	if state.modal != modalNone || state.forwardDialogError != "" {
		t.Fatalf("forward submit modal=%d error=%q", state.modal, state.forwardDialogError)
	}
}

// TestForwardBatchStartsAndStopsCheckedRules checks the batch switches: the boxes
// check rules, start opens every port of them over the tab's connection, stop
// closes them again, and clearing the selection leaves the rules alone.
func TestForwardBatchStartsAndStopsCheckedRules(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprintf("%d", freePort(t)), "web.internal", "80")
	addForwardRuleWithPorts(t, state, "Data", fmt.Sprintf("%d,%d", freePort(t), freePort(t)), "db.internal", "5432")
	if len(state.forwards) != 3 {
		t.Fatalf("forwards = %d, want three ports", len(state.forwards))
	}

	rules := state.forwardRules()
	if len(rules) != 2 {
		t.Fatalf("rules = %d, want two", len(rules))
	}
	for _, rule := range rules {
		state.Click(hitForwardRowCheckList.At(int(rule.primaryID())))
	}
	if state.forwardCheckedCount() != 2 {
		t.Fatalf("checked = %d, want both rules", state.forwardCheckedCount())
	}

	state.Click(hitForwardBatchStartAll)
	for index := range state.forwards {
		if state.forwards[index].runner == nil {
			t.Fatalf("port %d did not start: %+v", state.forwards[index].ID, state.forwards[index])
		}
	}
	if want := fmt.Sprintf(state.messages.ForwardBatchStartedFmt, 3); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}

	state.Click(hitForwardBatchStopAll)
	for index := range state.forwards {
		if forwardRunnerActive(&state.forwards[index]) {
			t.Fatalf("port %d still runs after the batch stop", state.forwards[index].ID)
		}
	}
	if want := fmt.Sprintf(state.messages.ForwardBatchStoppedFmt, 3); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}

	// The selection outlives the batch action, and clearing it leaves the rules.
	if state.forwardCheckedCount() != 2 {
		t.Fatalf("checked after the batch = %d, want both rules still checked", state.forwardCheckedCount())
	}
	state.Click(hitForwardBatchClearSelection)
	if state.forwardCheckedCount() != 0 || len(state.forwards) != 3 {
		t.Fatalf("checked = %d, forwards = %d, want the rules alone", state.forwardCheckedCount(), len(state.forwards))
	}
}

// TestForwardBatchSetsReconnectSwitches checks the batch settings dialog: it
// starts from the first checked rule, writes both switches onto every port of
// every checked rule, and leaves a running listener running.
func TestForwardBatchSetsReconnectSwitches(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprintf("%d", freePort(t)), "web.internal", "80")
	addForwardRuleWithPorts(t, state, "Data", fmt.Sprintf("%d,%d", freePort(t), freePort(t)), "db.internal", "5432")
	rules := state.forwardRules()
	for _, rule := range rules {
		state.Click(hitForwardRowCheckList.At(int(rule.primaryID())))
	}

	// A rule that is already running keeps its listener through the change.
	state.Click(hitForwardRowToggleList.At(int(rules[0].primaryID())))
	if state.forwards[0].runner == nil {
		t.Fatal("the first rule did not start")
	}

	state.Click(hitForwardBatchSettings)
	if state.modal != modalForwardBatchSettings {
		t.Fatalf("modal = %d, want the batch settings dialog", state.modal)
	}
	state.Click(hitForwardBatchResume)
	state.Click(hitForwardBatchAutoStart)
	state.Click(hitForwardBatchApply)

	if state.modal != modalNone {
		t.Fatalf("modal = %d after applying", state.modal)
	}
	for index := range state.forwards {
		if !state.forwards[index].Resume || !state.forwards[index].AutoStart {
			t.Fatalf("port %d = %+v, want both switches on", state.forwards[index].ID, state.forwards[index])
		}
	}
	if state.forwards[0].runner == nil {
		t.Fatal("applying the switches stopped a running listener")
	}
	if want := fmt.Sprintf(state.messages.ForwardBatchAppliedFmt, 2); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}

	// Cancel closes the dialog without writing anything.
	state.Click(hitForwardBatchSettings)
	state.Click(hitForwardBatchResume)
	state.Click(hitForwardBatchAutoStart)
	state.Click(hitForwardBatchCancel)
	if state.modal != modalNone || !state.forwards[0].Resume || !state.forwards[0].AutoStart {
		t.Fatalf("cancel changed the rules: modal=%d forward=%+v", state.modal, state.forwards[0])
	}
}

// TestForwardDeleteAsksBeforeRemoving checks the two delete questions: a row's
// own button asks about its rule and removes every port of it, the batch button
// asks about the checked rules, and either cancel leaves them saved.
func TestForwardDeleteAsksBeforeRemoving(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	addForwardRuleWithPorts(t, state, "Web", fmt.Sprintf("%d,%d", freePort(t), freePort(t)), "web.internal", "80")
	addForwardRuleWithPorts(t, state, "Data", fmt.Sprintf("%d", freePort(t)), "db.internal", "5432")
	addForwardRuleWithPorts(t, state, "Cache", fmt.Sprintf("%d", freePort(t)), "cache.internal", "6379")

	rules := state.forwardRules()
	if len(rules) != 3 || len(state.forwards) != 4 {
		t.Fatalf("rules = %d, forwards = %d, want three rules of four ports", len(rules), len(state.forwards))
	}

	// The row's own button asks, and cancelling keeps the rule.
	web := rules[0].primaryID()
	state.Click(hitForwardRowRemoveList.At(int(web)))
	if state.modal != modalForwardDelete {
		t.Fatalf("modal = %d, want the delete question", state.modal)
	}
	state.Click(hitForwardDeleteCancel)
	if state.modal != modalNone || len(state.forwards) != 4 {
		t.Fatalf("cancel removed something: modal=%d forwards=%d", state.modal, len(state.forwards))
	}

	// Confirming removes the rule's two ports and nothing else.
	state.Click(hitForwardRowRemoveList.At(int(web)))
	state.Click(hitForwardDeleteConfirm)
	if len(state.forwards) != 2 {
		t.Fatalf("forwards after the rule went = %d, want the other two rules", len(state.forwards))
	}
	if want := fmt.Sprintf(state.messages.ForwardDeletedFmt, 1); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}

	// The batch question removes exactly the checked rules.
	for _, rule := range state.forwardRules() {
		state.Click(hitForwardRowCheckList.At(int(rule.primaryID())))
	}
	state.Click(hitForwardBatchDelete)
	if state.modal != modalForwardDelete || !state.forwardDelete.checked {
		t.Fatalf("batch question = %+v, modal=%d", state.forwardDelete, state.modal)
	}
	if state.forwardDelete.rules != 2 || state.forwardDelete.ports != 2 {
		t.Fatalf("question = %+v, want two rules of two ports", state.forwardDelete)
	}
	state.Click(hitForwardDeleteConfirm)
	if len(state.forwards) != 0 || state.forwardCheckedCount() != 0 {
		t.Fatalf("forwards = %d, checked = %d, want both gone", len(state.forwards), state.forwardCheckedCount())
	}
}

// TestForwardCopyDuplicatesTheRule checks the row's copy button: the copy holds
// the same ports under the first free name, carries its own identities, and waits
// stopped so the original keeps running alone.
func TestForwardCopyDuplicatesTheRule(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	locals := fmt.Sprintf("%d,%d", freePort(t), freePort(t))
	addForwardRuleWithPorts(t, state, "Web", locals, "web.internal", "80")
	rules := state.forwardRules()
	if len(rules) != 1 || len(rules[0].Entries) != 2 {
		t.Fatalf("rules = %+v, want one of two ports", rules)
	}
	original := append([]forwardRecord(nil), state.forwards...)

	state.Click(hitForwardCopyList.At(int(original[0].ID)))
	if len(state.forwards) != 4 {
		t.Fatalf("forwards = %d, want the rule and its copy", len(state.forwards))
	}
	copied := state.forwardRules()[1]
	if copied.Label != "Web 2" {
		t.Fatalf("copy label = %q, want the first free name", copied.Label)
	}
	if len(copied.Entries) != 2 {
		t.Fatalf("copy ports = %d, want both", len(copied.Entries))
	}
	for index, port := range copied.Entries {
		if port.LocalPort != original[index].LocalPort || port.DestinationHost != original[index].DestinationHost {
			t.Fatalf("copied port = %+v, want the original's listener and destination", *port)
		}
		if port.UID == original[index].UID {
			t.Fatal("a copied port shares its original's record identity")
		}
		if port.ID == original[index].ID {
			t.Fatal("a copied port shares its original's number")
		}
		if forwardRunnerActive(port) {
			t.Fatalf("copied port %d started on its own", port.ID)
		}
	}
	if state.selectedForwardID != copied.primaryID() {
		t.Fatalf("selected = %d, want the copy's row", state.selectedForwardID)
	}
	if want := fmt.Sprintf(state.messages.ForwardCopiedFmt, "Web 2"); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}

	// A second copy takes the next free name.
	state.Click(hitForwardCopyList.At(int(original[0].ID)))
	if got := state.forwardRules()[2].Label; got != "Web 3" {
		t.Fatalf("second copy label = %q, want Web 3", got)
	}
}

// TestForwardSearchNarrowsTheRules checks the page's search box: it matches a
// rule by name, host, listener port or destination, hides the rest, says so when
// nothing matches, and select-all then covers only what the search shows.
func TestForwardSearchNarrowsTheRules(t *testing.T) {
	state, _, _, _ := reconnectingSession(t, reconnectOff)
	state.Click(hitPortForwarding)
	webPort := fmt.Sprint(freePort(t))
	addForwardRuleWithPorts(t, state, "Web", webPort, "web.internal", "80")
	addForwardRuleWithPorts(t, state, "Data", fmt.Sprint(freePort(t)), "db.internal", "5432")

	labels := func() []string {
		state.rebuildForwardRows()
		var shown []string
		for _, row := range state.forwardRows {
			if row.Kind == forwardRowRule {
				shown = append(shown, row.Rule.Label)
			}
		}
		return shown
	}
	if got := labels(); len(got) != 2 {
		t.Fatalf("rows = %v, want both rules", got)
	}

	for query, want := range map[string]string{
		"data":     "Data",
		"WEB.INT":  "Web",
		"5432":     "Data",
		webPort:    "Web",
		"internal": "Web",
	} {
		state.forwardSearch.Insert(query)
		got := labels()
		state.forwardSearch = text.Editor{}
		if want == "Web" && query == "internal" {
			// Both destinations hold it, so both rules stay.
			if len(got) != 2 {
				t.Fatalf("search %q = %v, want both rules", query, got)
			}
			continue
		}
		if len(got) != 1 || !strings.EqualFold(got[0], want) {
			t.Fatalf("search %q = %v, want %s alone", query, got, want)
		}
	}

	// Select-all covers the rules the search shows, not the hidden ones.
	state.forwardSearch.Insert("web")
	state.rebuildForwardRows()
	state.Click(hitForwardSelectAll)
	shown, checked := state.forwardVisibleChecked()
	if shown != 1 || checked != 1 || state.forwardCheckedCount() != 1 {
		t.Fatalf("shown = %d, checked = %d, all checked = %d, want the one shown rule",
			shown, checked, state.forwardCheckedCount())
	}
	if !state.forwardChecked[state.forwardRules()[0].primaryID()] {
		t.Fatal("select-all checked the rule the search hid")
	}

	// A search that matches nothing leaves the page with no rows, and its rules
	// are still saved: the empty state belongs to a page with no rules at all.
	state.forwardSearch.Insert("nothing-here")
	if got := labels(); len(got) != 0 {
		t.Fatalf("rows = %v, want none", got)
	}
	if len(state.forwards) != 2 {
		t.Fatalf("forwards = %d, want both saved", len(state.forwards))
	}
}
