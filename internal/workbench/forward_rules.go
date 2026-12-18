package workbench

import (
	"fmt"
	"slices"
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
		HostUser: forward.HostUser, HostPort: forward.HostPort,
		// The bind address is stored the way a save writes it, so the share the
		// dialog produces and the one a saved record produces compare equal when
		// both mean the default address. Comparing the effective address here
		// made every save of a default-bind rule look like a connection change,
		// which stopped its listeners.
		BindAddress: bindAddressForSave(forward.listenHost()),
		Resume:      forward.Resume, AutoStart: forward.AutoStart, ViaShell: forward.ViaShell,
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

// forwardHost groups the rules that travel through one SSH host, so the page
// lists that host once and its rules underneath instead of repeating it on
// every row.
type forwardHost struct {
	// Key names the host the rules share: its address, user and port. The label
	// is what the page shows, so a host renamed in the catalog reads as renamed.
	Key   string
	Label string
	Share forwardShare
	Rules []forwardRule
}

// hostKey names the host a share travels through.
func (share forwardShare) hostKey() string {
	return joinKey(share.HostAddress, share.HostUser, strconv.Itoa(int(share.HostPort)), share.HostLabel)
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
	// forwardRowHost heads the group of rules that travel through one host: the
	// host is a branch, and its rules hang under it.
	forwardRowHost forwardRowKind = iota
	forwardRowRule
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
	Host    forwardHost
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
	if view.Kind == forwardRowPortHeading || view.Kind == forwardRowHost || view.Kind == forwardRowBrowser {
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
	case forwardRowHost:
		return view.Host.Label
	case forwardRowBrowser:
		return messages.ForwardSSHBrowser
	}
	return view.Rule.Label
}

// rebuildForwardRows is what the page shows: a host that carries one or more
// rules, those rules under it while the host is open, and the ports of the rules
// that are open. A rule of one port is a leaf that shows the port's own cells, so
// one-forward rules read as they always have. The running SSH browsers follow
// the hosts.
//
// Hosts and the rules inside them are sorted by name, so a saved order that
// followed the order the rules were added does not scatter one host's rules
// through the list.
func (state *State) rebuildForwardRows() {
	state.syncForwardChecked()
	query := state.forwardSearchQuery()
	rows := state.forwardRows[:0]
	hosts := state.forwardHosts[:0]
	for _, rule := range state.forwardRules() {
		if !rule.matchesSearch(query) {
			continue
		}
		key := rule.Share.hostKey()
		at := -1
		for index := range hosts {
			if hosts[index].Key == key {
				at = index
				break
			}
		}
		if at < 0 {
			hosts = append(hosts, forwardHost{Key: key, Label: rule.Share.HostLabel, Share: rule.Share})
			at = len(hosts) - 1
		}
		hosts[at].Rules = append(hosts[at].Rules, rule)
	}
	slices.SortStableFunc(hosts, func(one, other forwardHost) int { return compareFolded(one.Label, other.Label) })
	for index := range hosts {
		slices.SortStableFunc(hosts[index].Rules, func(one, other forwardRule) int {
			return compareFolded(one.Label, other.Label)
		})
	}
	state.forwardHosts = hosts
	for _, host := range hosts {
		rows = append(rows, forwardRowView{Kind: forwardRowHost, Host: host})
		if state.forwardHostClosed[host.Key] {
			continue
		}
		for _, rule := range host.Rules {
			rows = append(rows, forwardRowView{Kind: forwardRowRule, Rule: rule, Host: host})
			if len(rule.Entries) < 2 || state.forwardClosed[forwardRuleKey(*rule.primary())] {
				continue
			}
			rows = append(rows, forwardRowView{Kind: forwardRowPortHeading, Rule: rule, Host: host})
			for _, port := range rule.Entries {
				rows = append(rows, forwardRowView{Kind: forwardRowPort, Rule: rule, Port: port, Host: host})
			}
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

// compareFolded orders two names by letter, ignoring the case of ASCII letters,
// and falls back to the exact text so names differing only in case keep a stable
// order between rebuilds.
func compareFolded(one, other string) int {
	if order := strings.Compare(strings.ToLower(one), strings.ToLower(other)); order != 0 {
		return order
	}
	return strings.Compare(one, other)
}

// forwardRowNode describes a visible row to the tree: a rule of several ports is
// a branch its ports hang under, and every other row is a leaf.
func (state *State) forwardRowNode(row int) ui.TreeNode {
	if row < 0 || row >= len(state.forwardRows) {
		return ui.TreeNode{}
	}
	view := state.forwardRows[row]
	node := ui.TreeNode{Selected: view.Kind != forwardRowPortHeading && view.Kind != forwardRowHost && view.id() == state.selectedForwardID}
	switch view.Kind {
	case forwardRowBrowser:
		return ui.TreeNode{}
	case forwardRowHost:
		node.Branch = true
		node.Expanded = !state.forwardHostClosed[view.Host.Key]
		return node
	case forwardRowPort:
		node.Depth = 2
		return node
	case forwardRowPortHeading:
		// The heading is a caption, not a row: the keyboard and the pointer pass
		// it by, and it is short so the table it heads stays compact.
		return ui.TreeNode{Depth: 2, Height: forwardPortHeadingHeight, Disabled: true}
	}
	node.Depth = 1
	if len(view.Rule.Entries) > 1 {
		node.Branch = true
		node.Expanded = !state.forwardClosed[forwardRuleKey(*view.Rule.primary())]
	}
	return node
}

// toggleForwardRow opens or closes a host's rules, or a rule's ports.
func (state *State) toggleForwardRow(row int) {
	if row < 0 || row >= len(state.forwardRows) {
		return
	}
	view := state.forwardRows[row]
	if view.Kind == forwardRowHost {
		if state.forwardHostClosed == nil {
			state.forwardHostClosed = make(map[string]bool)
		}
		state.forwardHostClosed[view.Host.Key] = !state.forwardHostClosed[view.Host.Key]
		state.rebuildForwardRows()
		return
	}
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

// toggleForwardHost starts every port of every rule that travels through the
// host, or stops them all when any of them runs: the host row's own switch.
func (state *State) toggleForwardHost(index int) {
	if index < 0 || index >= len(state.forwardHosts) {
		return
	}
	host := state.forwardHosts[index]
	if host.active() {
		for _, rule := range host.Rules {
			for _, forward := range rule.Entries {
				state.stopForwardRecord(forward)
			}
		}
		state.status = state.messages.ForwardStoppedStatus + host.Label
		return
	}
	started := false
	for _, rule := range host.Rules {
		for _, forward := range rule.Entries {
			if state.beginForwardStart(forward) {
				started = true
			}
		}
	}
	if started {
		state.save()
	}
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
	var tally forwardTally
	for _, forward := range rule.Entries {
		tally.add(forward)
	}
	return tally.badge(messages, pal)
}

// badge is the host's status across every port of every rule under it: one
// failed port is what the row reports, otherwise how much of the host runs.
func (host forwardHost) badge(messages i18n.Messages, pal *palette) (string, gfx.Color) {
	var tally forwardTally
	for _, rule := range host.Rules {
		for _, forward := range rule.Entries {
			tally.add(forward)
		}
	}
	return tally.badge(messages, pal)
}

// ports is how many listeners the host's rules carry together.
func (host forwardHost) ports() int {
	ports := 0
	for _, rule := range host.Rules {
		ports += len(rule.Entries)
	}
	return ports
}

// active reports whether any port under the host runs, waits or starts.
func (host forwardHost) active() bool {
	for _, rule := range host.Rules {
		if rule.active() {
			return true
		}
	}
	return false
}

// forwardTally counts a row's ports by the state their statuses are in, so a
// rule's badge and a host's badging read one set of rules.
type forwardTally struct {
	total   int
	running int
	failed  *forwardRecord
	working *forwardRecord
}

func (tally *forwardTally) add(forward *forwardRecord) {
	tally.total++
	switch forward.status {
	case forwardRunning:
		tally.running++
	case forwardRunningError, forwardStoppedError, forwardHostUnavailable:
		if tally.failed == nil {
			tally.failed = forward
		}
	case forwardWaiting, forwardStarting:
		if tally.working == nil {
			tally.working = forward
		}
	}
}

func (tally forwardTally) badge(messages i18n.Messages, pal *palette) (string, gfx.Color) {
	if tally.failed != nil {
		return tally.failed.status.badge(messages, pal)
	}
	if tally.total > 0 && tally.running == tally.total {
		return messages.ForwardRunning, pal.success
	}
	if tally.running > 0 {
		return fmt.Sprintf(messages.ForwardRuleProgressFmt, tally.running, tally.total), pal.warning
	}
	if tally.working != nil {
		return tally.working.status.badge(messages, pal)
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
	selected := false
	for _, forward := range rule.Entries {
		if forward.ID == state.selectedForwardID {
			selected = true
		}
	}
	firstGone := len(state.forwards)
	for index := range state.forwards {
		if forwardRuleKey(state.forwards[index]) == key && index < firstGone {
			firstGone = index
		}
	}
	kept := make([]forwardRecord, 0, len(state.forwards))
	fallbackID := uint32(0)
	for index := range state.forwards {
		record := &state.forwards[index]
		if forwardRuleKey(*record) != key {
			kept = append(kept, *record)
			if fallbackID == 0 && index >= firstGone {
				fallbackID = record.ID
			}
			continue
		}
		// Stop the record where it sits so its tunnel is released against the
		// list that still names it.
		state.stopForwardRecord(record)
	}
	if fallbackID == 0 && len(kept) > 0 {
		fallbackID = kept[len(kept)-1].ID
	}
	state.forwards = kept
	state.rebuildForwardRows()
	if selected {
		state.selectedForwardID = fallbackID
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
