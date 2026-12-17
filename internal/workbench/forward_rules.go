package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/i18n"
	"motty/internal/portforward"
)

// newForwardUID names a forward record in the saved store. It is generated once,
// when the record is created, and copied with it: a record saved before the field
// existed carries none and is identified by its connection settings.
func newForwardUID() string { return uuid.NewString() }

// forwardShare is what the ports of one rule have in common: the host they travel
// through, the way they listen, and the switches that apply to all of them. The
// ports themselves are separate records, so each keeps its own listener, status
// and reconnect state.
type forwardShare struct {
	Mode        portforward.Mode
	HostLabel   string
	HostAddress string
	HostUser    string
	HostPort    uint16
	BindAddress string
	Resume      bool
	AutoStart   bool
	ViaShell    bool
	Relay       string
}

func forwardShareOf(forward forwardRecord) forwardShare {
	return forwardShare{
		Mode: forward.Mode, HostLabel: forward.HostLabel, HostAddress: forward.HostAddress,
		HostUser: forward.HostUser, HostPort: forward.HostPort, BindAddress: forward.listenHost(),
		Resume: forward.Resume, AutoStart: forward.AutoStart, ViaShell: forward.ViaShell,
		Relay: forward.relayCommand(),
	}
}

// key names what the ports of a rule share, so a label that was hand-edited into
// two different rules is two rules here rather than one with mixed settings.
func (share forwardShare) key() string {
	viashell, relay := "", ""
	if share.ViaShell {
		viashell, relay = "1", share.Relay
	}
	resume, autoStart := "0", "0"
	if share.Resume {
		resume = "1"
	}
	if share.AutoStart {
		autoStart = "1"
	}
	return joinKey(forwardModeName(share.Mode), share.HostAddress, share.HostUser,
		strconv.Itoa(int(share.HostPort)), share.BindAddress, resume, autoStart, viashell, relay)
}

// connectionKey names what a port connects through: a change to any of it means
// the rule's listeners must be opened again. The switches under Resume and
// AutoStart are not part of it, so changing them leaves a running listener alone.
func (share forwardShare) connectionKey() string {
	viashell, relay := "", ""
	if share.ViaShell {
		viashell, relay = "1", share.Relay
	}
	return joinKey(forwardModeName(share.Mode), share.HostAddress, share.HostUser,
		strconv.Itoa(int(share.HostPort)), share.BindAddress, viashell, relay)
}

func forwardModeName(mode portforward.Mode) string {
	switch mode {
	case portforward.ModeRemote:
		return "remote"
	case portforward.ModeSOCKS5:
		return "socks5"
	case portforward.ModeHTTPConnect:
		return "http-connect"
	default:
		return "local"
	}
}

// forwardRuleKey names the rule a record belongs to: its name, and the settings
// its ports share. Records with the same label and share are one rule.
func forwardRuleKey(forward forwardRecord) string {
	return joinKey(strings.ToLower(forward.Label), forwardShareOf(forward).key())
}

// forwardRule is one saved rule: a name and the ports saved under it.
type forwardRule struct {
	Label   string
	Share   forwardShare
	Entries []*forwardRecord
}

// forwardRules groups the saved forwards into rules, in the order their first
// port appears.
func (state *State) forwardRules() []forwardRule {
	rules := make([]forwardRule, 0, len(state.forwards))
	index := make(map[string]int, len(state.forwards))
	for position := range state.forwards {
		forward := &state.forwards[position]
		key := forwardRuleKey(*forward)
		if at, ok := index[key]; ok {
			rules[at].Entries = append(rules[at].Entries, forward)
			continue
		}
		index[key] = len(rules)
		rules = append(rules, forwardRule{Label: forward.Label, Share: forwardShareOf(*forward), Entries: []*forwardRecord{forward}})
	}
	return rules
}

// forwardRuleEntries lists the records saved under the rule forward belongs to,
// in the order they appear.
func (state *State) forwardRuleEntries(forward forwardRecord) []*forwardRecord {
	key := forwardRuleKey(forward)
	entries := make([]*forwardRecord, 0, 1)
	for position := range state.forwards {
		entry := &state.forwards[position]
		if forwardRuleKey(*entry) == key {
			entries = append(entries, entry)
		}
	}
	return entries
}

// forwardRowKind says what a row of the forwards tree shows: a rule, or one of
// the ports of a rule that is open.
type forwardRowKind uint8

const (
	forwardRowRule forwardRowKind = iota
	// forwardRowPortHeading heads the ports of an open rule: the ports are a
	// table of their own under it, with their own columns.
	forwardRowPortHeading
	forwardRowPort
	// forwardRowBrowser is a running SSH browser, listed after the rules: it is
	// never saved, never selected, and its one button stops the browser.
	forwardRowBrowser
)

// forwardRowView is one visible row of the forwards tree. A rule row carries its
// rule; a port row carries the rule it belongs to and the record it shows. The
// records are the saved slice's, so the rows are made again wherever the page is
// declared, after any record may have moved.
type forwardRowView struct {
	Kind    forwardRowKind
	Rule    forwardRule
	Port    *forwardRecord
	Browser forwardBrowserRow
}

// id is the record a row shows: a rule row is its first port, which is what the
// page selects, opens and lists by. A heading or a browser stands for no record.
func (view forwardRowView) id() uint32 {
	if view.Port != nil {
		return view.Port.ID
	}
	if view.Kind == forwardRowPortHeading || view.Kind == forwardRowBrowser {
		return 0
	}
	return view.Rule.primaryID()
}

// label names the row for assistive technology.
func (view forwardRowView) label(messages i18n.Messages) string {
	if view.Port != nil {
		return view.Port.displayListener(messages) + " → " + view.Port.displayDestination(messages)
	}
	switch view.Kind {
	case forwardRowPortHeading:
		return ""
	case forwardRowBrowser:
		return messages.ForwardSSHBrowser
	}
	return view.Rule.Label
}

// rebuildForwardRows is what the page shows: each rule, in the order the rules'
// first ports appear, and the ports of the rules that are open. A rule of one
// port is a leaf that shows the port's own cells, so one-forward rules read as
// they always have. The running SSH browsers follow the rules.
func (state *State) rebuildForwardRows() {
	state.syncForwardChecked()
	query := state.forwardSearchQuery()
	rules := state.forwardRules()
	rows := state.forwardRows[:0]
	for _, rule := range rules {
		if !rule.matchesSearch(query) {
			continue
		}
		rows = append(rows, forwardRowView{Kind: forwardRowRule, Rule: rule})
		if len(rule.Entries) < 2 {
			continue
		}
		if state.forwardClosed[forwardRuleKey(*rule.primary())] {
			continue
		}
		rows = append(rows, forwardRowView{Kind: forwardRowPortHeading, Rule: rule})
		for _, port := range rule.Entries {
			rows = append(rows, forwardRowView{Kind: forwardRowPort, Rule: rule, Port: port})
		}
	}
	for _, browser := range state.forwardBrowsers {
		if !browser.matchesSearch(state.messages, query) {
			continue
		}
		rows = append(rows, forwardRowView{Kind: forwardRowBrowser, Browser: browser})
	}
	state.forwardRows = rows
}

// forwardRowNode describes a visible row to the tree: a rule of several ports is
// a branch its ports hang under, and every other row is a leaf.
func (state *State) forwardRowNode(row int) ui.TreeNode {
	if row < 0 || row >= len(state.forwardRows) {
		return ui.TreeNode{}
	}
	view := state.forwardRows[row]
	node := ui.TreeNode{Depth: 0, Selected: view.Kind != forwardRowPortHeading && view.id() == state.selectedForwardID}
	switch view.Kind {
	case forwardRowBrowser:
		return ui.TreeNode{}
	case forwardRowPort:
		node.Depth = 1
		return node
	case forwardRowPortHeading:
		// The heading is a caption, not a row: the keyboard and the pointer pass
		// it by, and it is short so the table it heads stays compact.
		return ui.TreeNode{Depth: 1, Height: forwardPortHeadingHeight, Disabled: true}
	}
	if len(view.Rule.Entries) > 1 {
		node.Branch = true
		node.Expanded = !state.forwardClosed[forwardRuleKey(*view.Rule.primary())]
	}
	return node
}

// toggleForwardRow opens or closes a rule's ports.
func (state *State) toggleForwardRow(row int) {
	if row < 0 || row >= len(state.forwardRows) {
		return
	}
	view := state.forwardRows[row]
	if view.Kind != forwardRowRule || len(view.Rule.Entries) < 2 {
		return
	}
	key := forwardRuleKey(*view.Rule.primary())
	if state.forwardClosed == nil {
		state.forwardClosed = make(map[string]bool)
	}
	state.forwardClosed[key] = !state.forwardClosed[key]
	state.rebuildForwardRows()
}

// primary is the port whose number names the rule's row.
func (rule forwardRule) primary() *forwardRecord {
	if len(rule.Entries) == 0 {
		return nil
	}
	return rule.Entries[0]
}

func (rule forwardRule) primaryID() uint32 {
	if first := rule.primary(); first != nil {
		return first.ID
	}
	return 0
}

// active reports whether any of the rule's ports runs, waits or starts, which is
// when the row's button stops the rule instead of starting it.
func (rule forwardRule) active() bool {
	for _, forward := range rule.Entries {
		if forwardRunnerActive(forward) {
			return true
		}
	}
	return false
}

// cells is what the rule's row shows: the name and host its ports share, and
// how many ports they are and where they listen when there is more than one.
func (rule forwardRule) cells(messages i18n.Messages) [4]string {
	first := rule.primary()
	if first == nil {
		return [4]string{rule.Label, rule.Share.HostLabel, "", ""}
	}
	listener, destination := first.displayListener(messages), first.displayDestination(messages)
	if extra := len(rule.Entries) - 1; extra > 0 {
		listener = fmt.Sprintf("%s +%d", listener, extra)
		if !modeUsesClientDestination(rule.Share.Mode) {
			destination = fmt.Sprintf("%s +%d", destination, extra)
		}
	}
	return [4]string{rule.Label, rule.Share.HostLabel, listener, destination}
}

// badge is the row's status: the error of a port that failed, the rule's own
// count while its ports start and run, and Stopped when none of them does.
func (rule forwardRule) badge(messages i18n.Messages, pal *palette) (string, gfx.Color) {
	var failed, working *forwardRecord
	running := 0
	for _, forward := range rule.Entries {
		switch forward.status {
		case forwardRunning:
			running++
		case forwardRunningError, forwardStoppedError, forwardHostUnavailable:
			if failed == nil {
				failed = forward
			}
		case forwardWaiting, forwardStarting:
			if working == nil {
				working = forward
			}
		}
	}
	if failed != nil {
		return failed.status.badge(messages, pal)
	}
	if total := len(rule.Entries); running == total && total > 0 {
		return messages.ForwardRunning, pal.success
	}
	if running > 0 {
		return fmt.Sprintf(messages.ForwardRuleProgressFmt, running, len(rule.Entries)), pal.warning
	}
	if working != nil {
		return working.status.badge(messages, pal)
	}
	return messages.ForwardStopped, pal.muted
}

// forwardRuleByID finds the rule a record's number belongs to, so a press on a
// row's buttons acts on the whole rule.
func (state *State) forwardRuleByID(id uint32) (forwardRule, bool) {
	for _, rule := range state.forwardRules() {
		for _, forward := range rule.Entries {
			if forward.ID == id {
				return rule, true
			}
		}
	}
	return forwardRule{}, false
}

// hasError reports whether any of the rule's ports failed or cannot reach its
// host, which the page shows in the rule's colour and status.
func (rule forwardRule) hasError() bool {
	for _, forward := range rule.Entries {
		switch forward.status {
		case forwardHostUnavailable, forwardStoppedError, forwardRunningError:
			return true
		}
	}
	return false
}

// detail is the first message a port of the rule has for the page's footer: the
// traffic a running port carries, or the error that stopped one.
func (rule forwardRule) detail() string {
	for _, forward := range rule.Entries {
		if forward.detail != "" {
			return forward.detail
		}
	}
	return ""
}

// removeForwardRuleByID removes every port of the rule the record belongs to.
// A rule that is not the selected one leaves the selection where it is.
func (state *State) removeForwardRuleByID(id uint32) {
	rule, ok := state.forwardRuleByID(id)
	if !ok {
		return
	}
	key := forwardRuleKey(*rule.primary())
	row := -1
	for index, other := range state.forwardRules() {
		if forwardRuleKey(*other.primary()) == key {
			row = index
			break
		}
	}
	selected := false
	for _, forward := range rule.Entries {
		if forward.ID == state.selectedForwardID {
			selected = true
		}
	}
	kept := make([]forwardRecord, 0, len(state.forwards))
	for index := range state.forwards {
		forward := state.forwards[index]
		if forwardRuleKey(forward) != key {
			kept = append(kept, forward)
			continue
		}
		state.stopForwardRecord(&forward)
	}
	state.forwards = kept
	state.rebuildForwardRows()
	if selected {
		state.selectedForwardID = 0
		if len(state.forwardRows) > 0 {
			state.selectedForwardID = state.forwardRows[min(max(row, 0), len(state.forwardRows)-1)].id()
		}
	}
	state.refreshForwardCount()
	state.status = state.messages.ForwardRemoved + rule.Label
	state.save()
}

// toggleForwardEntryByID starts one port of a rule, or stops it when it runs,
// waits or starts: the button a port's own row carries.
func (state *State) toggleForwardEntryByID(id uint32) {
	forward, ok := state.forwardByIDPointer(id)
	if !ok {
		return
	}
	if forwardRunnerActive(forward) {
		state.stopForwardRecord(forward)
		state.status = state.messages.ForwardStoppedStatus + forward.Label
		return
	}
	if state.beginForwardStart(forward) {
		state.save()
	}
}

// toggleForwardRuleByID starts every port of the rule, or stops every port of it
// when any of them runs, so one row's button is the whole rule's switch.
func (state *State) toggleForwardRuleByID(id uint32) {
	rule, ok := state.forwardRuleByID(id)
	if !ok {
		return
	}
	if rule.active() {
		for _, forward := range rule.Entries {
			state.stopForwardRecord(forward)
		}
		state.status = state.messages.ForwardStoppedStatus + rule.Label
		return
	}
	started := false
	for _, forward := range rule.Entries {
		if state.beginForwardStart(forward) {
			started = true
		}
	}
	if started {
		state.save()
	}
}
