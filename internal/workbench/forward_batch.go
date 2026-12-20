package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// The forwards page acts on several rules at once: the checkbox every rule row
// carries puts a rule in the page's checked set, and the header's buttons then
// start, stop or delete every checked rule, or rewrite the switches its ports
// reconnect with. A rule is checked as a whole, so a batch action never leaves
// half of a rule's ports set differently from the other half.

// forwardBatchSettings is what the batch dialog edits: the two switches every
// port of the checked rules takes.
type forwardBatchSettings struct {
	resume    bool
	autoStart bool
}

// forwardDelete is the question the delete dialog asks: one rule, named by the
// record number of its row, or every checked rule.
type forwardDelete struct {
	// primaryID names the rule a row's own button asked for; checked says the
	// question came from the batch toolbar and covers every checked rule.
	primaryID uint32
	checked   bool
	name      string
	rules     int
	ports     int
}

// forwardSearchQuery is the page's search text, folded for matching.
func (state *State) forwardSearchQuery() string {
	return strings.ToLower(strings.TrimSpace(state.forwardSearch.String()))
}

// forwardRuleMatchesSearch says whether a rule names what the search box holds:
// its own name, the host it travels through, the way it listens, or any of its
// ports' listeners and destinations.
func (rule forwardRule) matchesSearch(query string) bool {
	if query == "" {
		return true
	}
	if foldContains(rule.Label, query) || foldContains(rule.Share.HostLabel, query) ||
		foldContains(rule.Share.HostAddress, query) || foldContains(forwardModeName(rule.Share.Mode), query) {
		return true
	}
	for _, forward := range rule.Entries {
		if foldContains(forward.DestinationHost, query) || foldContains(forward.listenHost(), query) ||
			portMatchesSearch(forward.LocalPort, query) || portMatchesSearch(forward.DestinationPort, query) {
			return true
		}
	}
	return false
}

// foldContains reports whether haystack holds needle, ignoring the case of ASCII
// letters. It folds as it compares, so a page that filters on every frame builds
// no lowercased copy of what it searches.
func foldContains(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	for at := 0; at+len(needle) <= len(haystack); at++ {
		if strings.EqualFold(haystack[at:at+len(needle)], needle) {
			return true
		}
	}
	return false
}

// portMatchesSearch says whether a port's number holds the search text, so
// typing 8080 finds the rule listening there.
func portMatchesSearch(port uint16, query string) bool {
	if port == 0 || len(query) > 5 {
		return false
	}
	var digits [5]byte
	number := strconv.AppendUint(digits[:0], uint64(port), 10)
	if len(query) > len(number) {
		return false
	}
	for at := 0; at+len(query) <= len(number); at++ {
		if strings.EqualFold(string(number[at:at+len(query)]), query) {
			return true
		}
	}
	return false
}

// forwardKey handles the forwards page's keys the tree does not: Escape clears
// the search box while it holds text, so the list shows every rule again.
func (state *State) forwardKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionForwards || event.Repeat || state.modal != modalNone {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape && event.Target == hitForwardSearch && state.forwardSearch.RuneCount() > 0 {
		state.forwardSearch = text.Editor{}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// toggleForwardChecked checks a rule or unchecks it, by the record number that
// names its row.
func (state *State) toggleForwardChecked(primaryID uint32) {
	if state.forwardChecked == nil {
		state.forwardChecked = make(map[uint32]bool)
	}
	if state.forwardChecked[primaryID] {
		delete(state.forwardChecked, primaryID)
		return
	}
	state.forwardChecked[primaryID] = true
}

// clearForwardChecked unchecks every rule.
func (state *State) clearForwardChecked() {
	clear(state.forwardChecked)
}

// forwardCheckedCount is how many rules the page has checked.
func (state *State) forwardCheckedCount() int {
	count := 0
	for _, rule := range state.forwardRules() {
		if state.forwardChecked[rule.primaryID()] {
			count++
		}
	}
	return count
}

// forwardCheckedRules lists the checked rules in the order the page shows them.
func (state *State) forwardCheckedRules() []forwardRule {
	rules := state.forwardRules()
	checked := rules[:0]
	for _, rule := range rules {
		if state.forwardChecked[rule.primaryID()] {
			checked = append(checked, rule)
		}
	}
	return checked
}

// forwardVisibleChecked counts the rules the list shows and how many of those are
// checked, so the heading's checkbox can say "every one of them" and a press on
// it can turn them all on or all off.
func (state *State) forwardVisibleChecked() (shown, checked int) {
	query := state.forwardSearchQuery()
	for _, rule := range state.forwardRules() {
		if !rule.matchesSearch(query) {
			continue
		}
		shown++
		if state.forwardChecked[rule.primaryID()] {
			checked++
		}
	}
	return shown, checked
}

// toggleForwardCheckedAll checks every rule the search shows, or unchecks them
// when they all are checked already.
func (state *State) toggleForwardCheckedAll() {
	query := state.forwardSearchQuery()
	shown, checked := state.forwardVisibleChecked()
	if shown == 0 {
		return
	}
	if state.forwardChecked == nil {
		state.forwardChecked = make(map[uint32]bool)
	}
	all := checked == shown
	for _, rule := range state.forwardRules() {
		if !rule.matchesSearch(query) {
			continue
		}
		id := rule.primaryID()
		if all {
			delete(state.forwardChecked, id)
			continue
		}
		state.forwardChecked[id] = true
	}
}

// syncForwardChecked drops the numbers of rules that are gone, so a rule that was
// removed, renamed away or replaced leaves no stale check behind. It runs
// wherever the page is declared, after the rows are made again.
func (state *State) syncForwardChecked() {
	if len(state.forwardChecked) == 0 {
		return
	}
	for id := range state.forwardChecked {
		if _, ok := state.forwardRuleByID(id); !ok {
			delete(state.forwardChecked, id)
		}
	}
}

// batchStartCheckedForwards starts every stopped port of every checked rule. Ports
// already running keep running; one status line reports what happened, so a host
// that cannot be reached does not open a notice per port.
func (state *State) batchStartCheckedForwards() {
	checked := state.forwardCheckedRules()
	if len(checked) == 0 {
		return
	}
	started, failed := 0, 0
	for _, rule := range checked {
		for _, forward := range rule.Entries {
			if forwardRunnerActive(forward) {
				continue
			}
			state.beginForwardStart(forward)
			if forwardRunnerActive(forward) {
				started++
				continue
			}
			failed++
		}
	}
	if started == 0 && failed == 0 {
		return
	}
	if failed > 0 {
		state.status = fmt.Sprintf(state.messages.ForwardBatchStartedFailedFmt, started, failed)
	} else {
		state.status = fmt.Sprintf(state.messages.ForwardBatchStartedFmt, started)
	}
	state.syncLinkWatch()
	state.save()
}

// batchStopCheckedForwards stops every running port of every checked rule.
func (state *State) batchStopCheckedForwards() {
	checked := state.forwardCheckedRules()
	if len(checked) == 0 {
		return
	}
	stopped := 0
	for _, rule := range checked {
		for _, forward := range rule.Entries {
			if !forwardRunnerActive(forward) {
				continue
			}
			state.stopForwardRecord(forward)
			stopped++
		}
	}
	if stopped == 0 {
		return
	}
	state.status = fmt.Sprintf(state.messages.ForwardBatchStoppedFmt, stopped)
	state.save()
}

// openForwardBatchSettings opens the dialog that rewrites the reconnect switches
// of every checked rule. It starts from the first checked rule's own switches, so
// a batch of rules that already agree applies nothing new.
func (state *State) openForwardBatchSettings() {
	checked := state.forwardCheckedRules()
	if len(checked) == 0 {
		return
	}
	first := checked[0].primary()
	state.forwardBatch = forwardBatchSettings{resume: first.Resume, autoStart: first.AutoStart}
	state.modal = modalForwardBatchSettings
}

// applyForwardBatchSettings writes the dialog's switches onto every port of every
// checked rule. Neither switch is part of what a port connects through, so a
// running listener is left alone.
func (state *State) applyForwardBatchSettings() {
	checked := state.forwardCheckedRules()
	state.modal = modalNone
	if len(checked) == 0 {
		return
	}
	for _, rule := range checked {
		for _, forward := range rule.Entries {
			forward.Resume, forward.AutoStart = state.forwardBatch.resume, state.forwardBatch.autoStart
			forward.refresh(state.messages, state.forwardHostAvailable(*forward))
		}
	}
	state.status = fmt.Sprintf(state.messages.ForwardBatchAppliedFmt, len(checked))
	state.save()
}

// duplicateForwardRuleByID saves a second rule with the same ports and settings
// under the first free name. The copy is stopped and carries fresh identities, so
// the two rules sync apart and either can be started on its own.
func (state *State) duplicateForwardRuleByID(id uint32) {
	rule, ok := state.forwardRuleByID(id)
	if !ok {
		return
	}
	label := state.freeForwardLabel(rule.Label)
	firstID := uint32(0)
	for _, forward := range rule.Entries {
		copied := *forward
		copied.ID = state.nextForwardID
		state.nextForwardID++
		copied.UID = newForwardUID()
		copied.Label = label
		// A copy keeps nothing of the original's listener: it waits to be started.
		copied.runner, copied.runnerVersion = nil, 0
		copied.sessionID, copied.startID, copied.reviveSessionID = 0, 0, 0
		copied.pending, copied.starting, copied.refusedNotified = false, false, false
		copied.lastError, copied.detail = "", ""
		copied.refresh(state.messages, state.forwardHostAvailable(copied))
		state.forwards = append(state.forwards, copied)
		if firstID == 0 {
			firstID = copied.ID
		}
	}
	state.selectedForwardID = firstID
	state.refreshForwardCount()
	state.status = fmt.Sprintf(state.messages.ForwardCopiedFmt, label)
	state.save()
}

// freeForwardLabel is the name a copy of a rule takes: the rule's own name with
// the first number that no rule uses, since a rule's name is what tells it from
// the others. A name that already ends in a number counts on from it, so a copy
// of "Web 2" is "Web 3" rather than "Web 2 2".
func (state *State) freeForwardLabel(base string) string {
	taken := func(name string) bool {
		for _, forward := range state.forwards {
			if strings.EqualFold(forward.Label, name) {
				return true
			}
		}
		return false
	}
	first := 2
	if cut := strings.LastIndexByte(base, ' '); cut > 0 {
		if number, err := strconv.Atoi(base[cut+1:]); err == nil && number > 0 && strings.TrimSpace(base[:cut]) != "" {
			base, first = base[:cut], number+1
		}
	}
	for number := first; ; number++ {
		candidate := fmt.Sprintf("%s %d", base, number)
		if !taken(candidate) {
			return candidate
		}
	}
}

// askDeleteForwardRuleByID asks before a rule and its ports are removed.
func (state *State) askDeleteForwardRuleByID(id uint32) {
	rule, ok := state.forwardRuleByID(id)
	if !ok {
		return
	}
	state.forwardDelete = forwardDelete{primaryID: rule.primaryID(), name: rule.Label, rules: 1, ports: len(rule.Entries)}
	state.modal = modalForwardDelete
}

// askDeleteCheckedForwards asks before every checked rule is removed.
func (state *State) askDeleteCheckedForwards() {
	checked := state.forwardCheckedRules()
	if len(checked) == 0 {
		return
	}
	ports := 0
	for _, rule := range checked {
		ports += len(rule.Entries)
	}
	state.forwardDelete = forwardDelete{checked: true, rules: len(checked), ports: ports}
	state.modal = modalForwardDelete
}

// closeForwardDelete dismisses the question without removing anything.
func (state *State) closeForwardDelete() {
	state.modal = modalNone
	state.forwardDelete = forwardDelete{}
}

// confirmForwardDelete removes what the question named: one rule, or every rule
// that was checked when it was asked.
func (state *State) confirmForwardDelete() {
	ask := state.forwardDelete
	state.closeForwardDelete()
	var ids [1]uint32
	remove := ids[:0]
	if ask.checked {
		for _, rule := range state.forwardCheckedRules() {
			remove = append(remove, rule.primaryID())
		}
	} else if ask.primaryID != 0 {
		remove = append(remove, ask.primaryID)
	}
	removed := state.removeForwardRules(remove)
	if removed == 0 {
		return
	}
	state.status = fmt.Sprintf(state.messages.ForwardDeletedFmt, removed)
	state.save()
}

// removeForwardRules removes the rules these numbers name, every port of each,
// and returns how many rules went. The selection stays on the rule it was on, or
// moves to the record that took the place of the first removed one.
func (state *State) removeForwardRules(ids []uint32) int {
	if len(ids) == 0 {
		return 0
	}
	drop := make(map[uint32]bool, len(ids))
	rules := 0
	for _, id := range ids {
		rule, ok := state.forwardRuleByID(id)
		if !ok {
			continue
		}
		rules++
		state.forgetForwardCheck(id)
		for _, forward := range rule.Entries {
			drop[forward.ID] = true
		}
	}
	if rules == 0 {
		return 0
	}
	selectedGone := drop[state.selectedForwardID]
	firstGone := len(state.forwards)
	for index := range state.forwards {
		if drop[state.forwards[index].ID] && index < firstGone {
			firstGone = index
		}
	}
	kept := make([]forwardRecord, 0, len(state.forwards))
	fallbackID := uint32(0)
	for index := range state.forwards {
		record := &state.forwards[index]
		if !drop[record.ID] {
			kept = append(kept, *record)
			if fallbackID == 0 && index >= firstGone {
				fallbackID = record.ID
			}
			continue
		}
		// Stop the record where it sits, while the list still holds it: release
		// looks for its tunnel among these records, and a copy would leave the
		// list naming the tunnel so it never closed.
		state.stopForwardRecord(record)
	}
	if fallbackID == 0 && len(kept) > 0 {
		fallbackID = kept[len(kept)-1].ID
	}
	state.forwards = kept
	state.rebuildForwardRows()
	if selectedGone {
		state.selectedForwardID = fallbackID
	}
	state.refreshForwardCount()
	state.syncLinkWatch()
	return rules
}

// forgetForwardCheck takes a rule out of the checked set, by the number that named
// it while it existed.
func (state *State) forgetForwardCheck(primaryID uint32) {
	delete(state.forwardChecked, primaryID)
}

// declareForwardDeleteDialog declares the question before a rule, or every
// checked rule, is removed.
func (state *State) declareForwardDeleteDialog() {
	messages, ask := state.messages, state.forwardDelete
	description := fmt.Sprintf(messages.ForwardDeleteDescriptionFmt, ask.name)
	if ask.checked {
		description = fmt.Sprintf(messages.ForwardDeleteCheckedFmt, ask.rules, ask.ports)
	}
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 480, description, 0)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: messages.ForwardDeleteTitle, Description: description, Width: 480, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitForwardDeleteDismiss, CloseID: hitForwardDeleteClose, InitialFocusID: hitForwardDeleteCancel,
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitForwardDeleteCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitForwardDeleteConfirm, Label: messages.ForwardDeleteConfirm, Variant: components.ButtonDanger},
		)
	})
}

// declareForwardBatchDialog declares the switches the batch action sets on every
// port of the checked rules.
func (state *State) declareForwardBatchDialog() {
	messages, batch := state.messages, &state.forwardBatch
	bodyHeight := float32(2*dialogCheckRowHeight + 16)
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), dialogViewport(), 520, messages.ForwardBatchSettingsNote, bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: messages.ForwardBatchSettings, Description: messages.ForwardBatchSettingsNote,
		Width: 520, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitForwardBatchDismiss, CloseID: hitForwardBatchClose, InitialFocusID: hitForwardBatchApply,
	})
	dialog.Body(func() {
		ui.Column().Fill().PadSides(2, 4, 0, 4).Children(func() {
			state.declareDialogCheck(hitForwardBatchResume, messages.ForwardFieldResume, batch.resume, dialogCheckGapAbove, dialogCheckGapBelow)
			state.declareDialogCheck(hitForwardBatchAutoStart, messages.ForwardFieldAutoStart, batch.autoStart, dialogCheckGapAbove, dialogCheckGapBelow)
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitForwardBatchCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitForwardBatchApply, Label: messages.ForwardBatchApply, Variant: components.ButtonPrimary},
		)
	})
}

// clickForwardDialogs routes a press to the forwards page's own dialogs: the
// delete question and the batch switches. It reports whether it handled the press.
func (state *State) clickForwardDialogs(id gfx.ID) bool {
	switch state.modal {
	case modalForwardDelete:
		switch id {
		case hitForwardDeleteConfirm:
			state.confirmForwardDelete()
		case hitForwardDeleteCancel, hitForwardDeleteClose, hitForwardDeleteDismiss:
			state.closeForwardDelete()
		}
		return true
	case modalForwardBatchSettings:
		switch id {
		case hitForwardBatchResume:
			state.forwardBatch.resume = !state.forwardBatch.resume
		case hitForwardBatchAutoStart:
			state.forwardBatch.autoStart = !state.forwardBatch.autoStart
		case hitForwardBatchApply:
			state.applyForwardBatchSettings()
		case hitForwardBatchCancel, hitForwardBatchClose, hitForwardBatchDismiss:
			state.modal = modalNone
		}
		return true
	}
	return false
}
