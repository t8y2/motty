package workbench

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/portforward"
	"motty/internal/sshconn"
)

// defaultForwardBindAddress keeps a newly created forward private to this
// computer. A record without an address means the same.
const defaultForwardBindAddress = "127.0.0.1"

type forwardStatus uint8

const (
	forwardStopped forwardStatus = iota
	forwardWaiting
	forwardStarting
	forwardRunning
	forwardRunningError
	forwardStoppedError
	forwardHostUnavailable
)

type forwardRecord struct {
	ID uint32
	// UID is the record's identity in the saved store; a record saved before the
	// field existed has none and is identified by its connection settings.
	UID         string
	Label       string
	Mode        portforward.Mode
	HostLabel   string
	HostAddress string
	HostUser    string
	HostPort    uint16
	// BindAddress is the address this device's listener binds to. Empty means
	// defaultForwardBindAddress; a non-loopback address comes only from this
	// device's ForwardBindAddresses or the user editing the dialog here.
	BindAddress     string
	LocalPort       uint16
	DestinationHost string
	DestinationPort uint16
	// Resume makes the forward wait through an automatic reconnect of its tab
	// and start again once it is connected, instead of stopping.
	Resume bool
	// AutoStart starts the forward whenever a tab connects to its host, so it
	// does not have to be opened by hand from the forwards page.
	AutoStart bool
	// ViaShell carries each connection through a relay program run in a shell on
	// the host, for a server that refuses forwarded channels: the shell becomes
	// the TCP stream. Relay is that program, with the tokens of a proxy command;
	// empty means defaultRelayCommand.
	ViaShell bool
	Relay    string

	runner        *portforward.Forward
	runnerVersion uint64
	sessionID     uint32
	pending       bool
	starting      bool
	startID       uint64
	// reviveSessionID remembers the tab session whose automatic reconnect
	// exhausted its attempts while this Resume forward was waiting, so a later
	// network recovery that revives that tab re-attaches the forward too.
	reviveSessionID uint32
	lastError       string
	refusedNotified bool
	status          forwardStatus
	detail          string
	cells           [4]string
}

type forwardStartResult struct {
	forwardID uint32
	startID   uint64
	runner    *portforward.Forward
	err       error
}

// initForwardList names the forward list's rows by their forward numbers, so a
// row keeps its place, and its scroll, as rules open above it or are removed.
// The list is a tree: a rule is a branch, and its ports are the children it
// shows while it is expanded.
func (state *State) initForwardList() {
	state.forwardTree.Node = state.forwardRowNode
	// The indent is the room the tree gives a branch's chevron, so a port's
	// columns start under its rule's instead of after it.
	state.forwardTree.Indent = forwardTreeIndent
	// A rule and the first of its ports carry the same record number, so the
	// tree tells them apart by an even key for the rule and an odd one for the
	// port: siblings must not share a key. A host carries no record number, so
	// its key counts from forwardHostKeyBase, where no record number reaches.
	state.forwardTree.Key = func(row int) int {
		if row >= 0 && row < len(state.forwardRows) {
			view := state.forwardRows[row]
			switch view.Kind {
			case forwardRowPort:
				return 2*int(view.Port.ID) + 1
			case forwardRowPortHeading:
				return forwardPortHeadingKeyBase + int(view.Rule.primaryID())
			case forwardRowHost:
				for index := range state.forwardHosts {
					if state.forwardHosts[index].Key == view.Host.Key {
						return forwardHostKeyBase + index
					}
				}
				return forwardHostKeyBase
			case forwardRowBrowser:
				return forwardBrowserKeyBase + int(view.Browser.sessionID&forwardBrowserKeyMask)
			}
			return 2 * int(view.Rule.primaryID())
		}
		return row
	}
	state.forwardClosed = make(map[string]bool)
	state.forwardHostClosed = make(map[string]bool)
	state.forwardTreeLabel = state.forwardRowLabel
	state.forwardTreeContent = state.declareForwardRowContent
}

// forwardRowLabel names a row of the forwards tree for assistive technology.
func (state *State) forwardRowLabel(row int) string {
	if row < 0 || row >= len(state.forwardRows) {
		return ""
	}
	return state.forwardRows[row].label(state.messages)
}

// syncForwardList makes the tree show the forward the application selected,
// opening the rule that holds it when it is one of several ports.
func (state *State) syncForwardList() {
	row := -1
	for index := range state.forwardRows {
		if state.forwardRows[index].id() == state.selectedForwardID {
			row = index
			break
		}
	}
	if row < 0 {
		for index := range state.forwardRows {
			view := state.forwardRows[index]
			if view.Kind == forwardRowPort && view.Rule.primaryID() == state.selectedForwardID {
				row = index
				break
			}
		}
	}
	state.forwardTree.Select(row)
}

// takeForwardListSelection adopts the row a click or a key moved the tree to.
func (state *State) takeForwardListSelection() {
	if row, ok := state.forwardTree.Chosen(); ok && row >= 0 && row < len(state.forwardRows) {
		if view := state.forwardRows[row]; view.Kind == forwardRowHost {
			state.toggleForwardRow(row)
		} else {
			state.selectForward(view.id())
		}
	}
	if row, ok := state.forwardTree.Toggled(); ok && row >= 0 && row < len(state.forwardRows) {
		state.toggleForwardRow(row)
	}
}

// listenHost is the address the listener binds to, with older records that
// saved no address kept on loopback.
func (forward *forwardRecord) listenHost() string {
	if forward.BindAddress == "" {
		return defaultForwardBindAddress
	}
	return forward.BindAddress
}

func (forward *forwardRecord) listenAddress() string {
	return net.JoinHostPort(forward.listenHost(), strconv.Itoa(int(forward.LocalPort)))
}

// listenerURL returns the HTTP address a browser on this machine can use.
// A proxy listener is not an HTTP origin, and remote loopback (or wildcard)
// does not identify a browser destination on this machine.
func (forward *forwardRecord) listenerURL() string {
	if forward.LocalPort == 0 || forward.runner == nil || !forward.runner.Status().Listening {
		return ""
	}
	host := forward.listenHost()
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	switch forward.Mode {
	case portforward.ModeLocal:
		if ip.IsUnspecified() {
			if ip.To4() != nil {
				host = defaultForwardBindAddress
			} else {
				host = "::1"
			}
		}
	case portforward.ModeRemote:
		if ip.IsLoopback() || ip.IsUnspecified() {
			return ""
		}
	default:
		return ""
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(int(forward.LocalPort)))
}

// forwardBindKey names a forward in the device-local listener map. It is the
// identity the shared records carry (see the "forwards" record key), so renaming a
// forward on another device does not detach this device's address from it. A
// record that carries a uid is that uid, which keeps two copies of a rule, whose
// connection settings are equal, from sharing the one address entry.
func forwardBindKey(forward forwardRecord) string {
	if forward.UID != "" {
		return joinKey("uid", forward.UID)
	}
	return forwardBindKeyLegacy(forward)
}

// forwardBindKeyLegacy names a forward saved before records carried a uid. It
// stays the fallback for the address entries written back then.
func forwardBindKeyLegacy(forward forwardRecord) string {
	return joinKey(forward.savedMode(), forward.HostAddress, forward.HostUser,
		strconv.Itoa(int(forward.HostPort)), strconv.Itoa(int(forward.LocalPort)),
		forward.DestinationHost, strconv.Itoa(int(forward.DestinationPort)))
}

// bindAddressForSave keeps the default out of the device document, so a forward
// that never changed the setting needs no local entry.
func bindAddressForSave(address string) string {
	if address == defaultForwardBindAddress {
		return ""
	}
	return address
}

// validForwardBindAddress reports whether address is a literal IP address, the
// only form the listener accepts. An empty address means the default.
func validForwardBindAddress(address string) bool {
	return address == "" || net.ParseIP(address) != nil
}

func (forward *forwardRecord) destination() string {
	if forward.Mode != portforward.ModeLocal && forward.Mode != portforward.ModeRemote {
		return ""
	}
	return net.JoinHostPort(forward.DestinationHost, strconv.Itoa(int(forward.DestinationPort)))
}

func (forward *forwardRecord) displayListener(messages i18n.Messages) string {
	address := forward.listenAddress()
	if forward.Mode == portforward.ModeRemote {
		return fmt.Sprintf(messages.ForwardRemoteListenerFmt, address)
	}
	return address
}

func (forward *forwardRecord) displayDestination(messages i18n.Messages) string {
	switch forward.Mode {
	case portforward.ModeSOCKS5:
		return messages.ForwardModeSOCKS5
	case portforward.ModeHTTPConnect:
		return messages.ForwardModeHTTPConnect
	default:
		return forward.destination()
	}
}

func (forward *forwardRecord) savedMode() string {
	switch forward.Mode {
	case portforward.ModeRemote:
		return "remote"
	case portforward.ModeSOCKS5:
		return "socks5"
	case portforward.ModeHTTPConnect:
		return "http-connect"
	default:
		return ""
	}
}

func (forward forwardRecord) matchesHost(host Host) bool {
	return forward.HostAddress == host.Address && forward.HostUser == host.User && forward.HostPort == host.Port
}

// relayCommand is the program a ViaShell forward runs on the host.
func (forward *forwardRecord) relayCommand() string {
	if command := strings.TrimSpace(forward.Relay); command != "" {
		return command
	}
	return defaultRelayCommand
}

func (forward *forwardRecord) refresh(messages i18n.Messages, hostAvailable bool) {
	forward.status = forwardStopped
	forward.detail = forward.lastError
	switch {
	case !hostAvailable:
		forward.status = forwardHostUnavailable
		forward.detail = ""
	case forward.pending:
		forward.status = forwardWaiting
		forward.detail = ""
	case forward.starting:
		forward.status = forwardStarting
		forward.detail = ""
	case forward.runner != nil:
		runtime := forward.runner.Status()
		forward.runnerVersion = runtime.Version
		if runtime.LastError != nil {
			forward.lastError = runtime.LastError.Error()
			forward.detail = forwardFailureText(messages, *forward, runtime.LastError)
			forward.status = forwardRunningError
		} else {
			forward.lastError = ""
			forward.refusedNotified = false
			forward.detail = fmt.Sprintf(messages.ForwardTrafficFmt, runtime.Active, runtime.Accepted, runtime.Uploaded, runtime.Downloaded)
			forward.status = forwardRunning
		}
	case forward.lastError != "":
		forward.status = forwardStoppedError
	}
	forward.cells = [4]string{forward.Label, forward.HostLabel, forward.displayListener(messages), forward.displayDestination(messages)}
}

// forwardFailureText is what a failed connection says in the page: a server
// that refuses the channel gets an explanation naming the way out instead of
// the protocol's own words.
func forwardFailureText(messages i18n.Messages, forward forwardRecord, err error) string {
	if !sshconn.IsChannelRefused(err) {
		return err.Error()
	}
	if forward.ViaShell {
		return messages.ForwardRelayRefused
	}
	return messages.ForwardRefusedHint
}

func (forward *forwardRecord) stop() {
	if forward.runner != nil {
		runner := forward.runner
		if forward.Mode == portforward.ModeRemote {
			go runner.Close()
		} else {
			runner.CloseAsync()
		}
	}
	forward.runner = nil
	forward.runnerVersion = 0
	forward.sessionID = 0
	forward.pending = false
	forward.starting = false
	forward.startID = 0
	forward.reviveSessionID = 0
	forward.refusedNotified = false
}

// hold closes what the forward runs and leaves it waiting for its session to
// connect again, as it waits for a session that is still connecting.
func (forward *forwardRecord) hold() {
	sessionID := forward.sessionID
	forward.stop()
	forward.sessionID = sessionID
	forward.pending = true
	forward.lastError = ""
}

type forwardEditor struct {
	label       text.Editor
	bindAddress text.Editor
	relay       text.Editor
	// ports are the rule's port rows: what differs between the listeners one
	// rule opens. The host, the type and the switches below apply to every row.
	// Rows are pointers because a declared field keeps a pointer to its editor:
	// growing or shrinking the slice must not move the editor under it.
	ports       []*forwardPortEditor
	hostID      uint32
	hostChoice  uint32
	hostChoices []uint32
	hostRow     ui.FormFieldState
	mode        portforward.Mode
	resume      bool
	autoStart   bool
	viaShell    bool
	editing     bool
	// ruleLabel is the label the edited rule is saved under; empty for a new
	// rule. Renaming renames every one of its ports.
	ruleLabel string
	// forwardID is the record the dialog was opened on, so the page selects a
	// port of this rule after saving.
	forwardID uint32
	// recordIDs are the records of the rule the dialog was opened on, in the
	// order it listed them, and loaded what each held then. Saving refuses when
	// the rule no longer holds those records as they were (an MCP edit or a
	// sync changed, added or removed a port meanwhile), and MCP refuses to
	// change any of them while the dialog is open.
	recordIDs []uint32
	loaded    []forwardLoadedRecord
	// modeHelpOpen is the type's explanation: a press on the help icon opens it,
	// a press anywhere else closes it.
	modeHelpOpen bool
	// dialogBody is where the dialog body laid out the controls painted by hand.
	dialogBody forwardDialogBody
	rows       [3]ui.FormFieldState
	texts      [3]ui.Field
	bound      [3]bool
}

// forwardDialogBody is where the forward editor's body put each control it
// paints by hand.
type forwardDialogBody struct {
	viaShell, viaShellHelp   ui.Box
	resume, resumeHelp       ui.Box
	autoStart, autoStartHelp ui.Box
}

// The editor's shared fields, in the fixed rows of forwardEditor.rows and
// forwardEditor.texts: the name, the listener address and the relay command.
const (
	forwardSharedLabel = iota
	forwardSharedBind
	forwardSharedRelay
)

// forwardPortField names the text fields of one port row.
type forwardPortField uint8

const (
	forwardPortFieldLocal forwardPortField = iota
	forwardPortFieldDestination
	forwardPortFieldDestinationPort
	forwardPortFieldCount
)

// forwardPortEditor is one port row of the dialog: the listener port, and for a
// forward that ends somewhere, the destination its traffic reaches.
type forwardPortEditor struct {
	values [forwardPortFieldCount]text.Editor
	rows   [forwardPortFieldCount]ui.FormFieldState
	texts  [forwardPortFieldCount]ui.Field
	bound  bool
	// recordID names the saved record this row was opened from, so saving an
	// edit keeps that record (its number, its uid and its place in the sync
	// stream) when its port changes, including a record saved before uids that
	// was given one meanwhile. Rows added, duplicated or expanded from a range
	// carry none and become records of their own.
	recordID uint32
}

// forwardLoadedRecord is a record of the edited rule as the dialog loaded it:
// its uid, and what the dialog would write back over.
type forwardLoadedRecord struct {
	UID      string
	contents string
}

// forwardEditContents names what the dialog loads from a record and saves back
// onto it: the rule's name and shared settings, the listener port and where it
// goes. The host's label is not part of it, since saving takes the label the
// host catalog has now.
func forwardEditContents(forward forwardRecord) string {
	return joinKey(forward.Label, forwardShareOf(forward).key(), strconv.Itoa(int(forward.LocalPort)),
		forward.DestinationHost, strconv.Itoa(int(forward.DestinationPort)))
}

const (
	// forwardPortRowVisible is how many port rows the dialog shows before they
	// scroll, so its switches and actions stay on screen for a rule with many
	// ports.
	forwardPortRowVisible  = 5
	forwardPortRowHeight   = float32(34)
	forwardPortCaptionLine = float32(18)
	forwardPortAddLine     = float32(34)
	// forwardPortActionsWidth is the room a port row's duplicate and remove
	// buttons take at its end.
	forwardPortActionsWidth = float32(54)
)

func (row *forwardPortEditor) field(field forwardPortField) *text.Editor {
	return &row.values[field]
}

func (row *forwardPortEditor) value(field forwardPortField) string {
	return strings.TrimSpace(row.values[field].String())
}

func (row *forwardPortEditor) port(field forwardPortField) (uint16, bool) {
	value, err := strconv.Atoi(row.value(field))
	if err != nil || value < 1 || value > 65535 {
		return 0, false
	}
	return uint16(value), true
}

// newPortRow makes one row of a rule: a listener port, and the destination its
// traffic reaches unless the client chooses one.
func (editor *forwardEditor) newPortRow(localPort, destination string, destinationPort uint16) *forwardPortEditor {
	row := &forwardPortEditor{}
	row.values[forwardPortFieldLocal].Insert(localPort)
	if destination != "" {
		row.values[forwardPortFieldDestination].Insert(destination)
	}
	if destinationPort != 0 {
		row.values[forwardPortFieldDestinationPort].Insert(strconv.Itoa(int(destinationPort)))
	}
	// A field takes the list and range syntax as it is typed: "8080,8081" and
	// "8090-8095" become the rows the rule saves.
	portText := func(value rune) bool {
		return value >= '0' && value <= '9' || value == ',' || value == '-' || value == ' '
	}
	row.values[forwardPortFieldLocal].Restrict(portText, 64)
	row.values[forwardPortFieldDestinationPort].Restrict(portText, 64)
	return row
}

// addPortRow appends a row with nothing filled in.
func (editor *forwardEditor) addPortRow() {
	editor.ports = append(editor.ports, editor.newPortRow("", "", 0))
}

// duplicatePortRow inserts a copy of a row under it. The copy keeps the fields
// as typed, lists and ranges included, so the dialog's validation says which
// row must change before the rule can be saved.
func (editor *forwardEditor) duplicatePortRow(index int) {
	if index < 0 || index >= len(editor.ports) {
		return
	}
	source := editor.ports[index]
	row := editor.newPortRow(source.value(forwardPortFieldLocal), source.value(forwardPortFieldDestination), 0)
	row.values[forwardPortFieldDestinationPort].Insert(source.value(forwardPortFieldDestinationPort))
	editor.ports = slices.Insert(editor.ports, index+1, row)
}

// removePortRow drops a row; a rule keeps at least one.
func (editor *forwardEditor) removePortRow(index int) {
	if len(editor.ports) <= 1 || index < 0 || index >= len(editor.ports) {
		return
	}
	editor.ports = slices.Delete(editor.ports, index, index+1)
}

func (editor *forwardEditor) reset(hostID uint32) {
	*editor = forwardEditor{hostID: hostID, hostChoice: hostID}
	editor.bindAddress.Insert(defaultForwardBindAddress)
	editor.relay.Insert(defaultRelayCommand)
	editor.ports = append(editor.ports, editor.newPortRow("8080", "", 80))
}

func (editor *forwardEditor) load(forward forwardRecord, entries []*forwardRecord, hostID uint32) {
	*editor = forwardEditor{
		hostID:     hostID,
		hostChoice: hostID,
		mode:       forward.Mode,
		resume:     forward.Resume,
		autoStart:  forward.AutoStart,
		viaShell:   forward.ViaShell,
		editing:    true,
		forwardID:  forward.ID,
		ruleLabel:  forward.Label,
	}
	editor.label.Insert(forward.Label)
	editor.bindAddress.Insert(forward.listenHost())
	editor.relay.Insert(forward.relayCommand())
	editor.ports = make([]*forwardPortEditor, 0, len(entries))
	editor.recordIDs = make([]uint32, 0, len(entries))
	editor.loaded = make([]forwardLoadedRecord, 0, len(entries))
	for _, entry := range entries {
		row := editor.newPortRow(strconv.Itoa(int(entry.LocalPort)), entry.DestinationHost, entry.DestinationPort)
		row.recordID = entry.ID
		editor.ports = append(editor.ports, row)
		editor.recordIDs = append(editor.recordIDs, entry.ID)
		editor.loaded = append(editor.loaded, forwardLoadedRecord{UID: entry.UID, contents: forwardEditContents(*entry)})
	}
	if len(editor.ports) == 0 {
		editor.ports = append(editor.ports, editor.newPortRow("8080", "", 80))
	}
}

func (editor *forwardEditor) usesClientDestination() bool {
	return modeUsesClientDestination(editor.mode)
}

// relayCommand is the program a ViaShell forward runs on the host, as typed.
func (editor *forwardEditor) relayCommand() string {
	if command := strings.TrimSpace(editor.relay.String()); command != "" {
		return command
	}
	return defaultRelayCommand
}

// modeUsesClientDestination reports whether a forward of this kind ends at the
// client, so the destination fields are not shown.
func modeUsesClientDestination(mode portforward.Mode) bool {
	return mode == portforward.ModeSOCKS5 || mode == portforward.ModeHTTPConnect
}

// modeListensOnServer reports whether a forward of this kind opens its listener
// on the server, which is what a remote forward does: its port field and its
// listen address are the server's, not this computer's.
func modeListensOnServer(mode portforward.Mode) bool {
	return mode == portforward.ModeRemote
}

// modeUsesServerDestination reports whether a forward of this kind dials its
// destination through the SSH server, which is when relaying through the host's
// shell can stand in for a forwarded channel. A remote forward listens on the
// server and dials locally, so it cannot.
func modeUsesServerDestination(mode portforward.Mode) bool {
	return mode != portforward.ModeRemote
}

// bindHost is the address the editor will bind to, with an empty field falling
// back to the private default.
func (editor *forwardEditor) bindHost() string {
	if value := strings.TrimSpace(editor.bindAddress.String()); value != "" {
		return value
	}
	return defaultForwardBindAddress
}

// bindExposed reports whether the chosen address reaches beyond this computer
// (or beyond the SSH server, for a remote forward), which is what the dialog
// warns about.
func (editor *forwardEditor) bindExposed() bool {
	ip := net.ParseIP(editor.bindHost())
	return ip != nil && !ip.IsLoopback()
}

// share is what every port of the edited rule has in common.
func (editor *forwardEditor) share(host Host) forwardShare {
	share := forwardShare{
		Mode: editor.mode, HostLabel: host.Label, HostAddress: host.Address,
		HostUser: host.User, HostPort: host.Port, BindAddress: bindAddressForSave(editor.bindHost()),
		Resume: editor.resume, AutoStart: editor.autoStart,
	}
	if editor.viaShell && modeUsesServerDestination(editor.mode) {
		share.ViaShell, share.Relay = true, editor.relayCommand()
	}
	return share
}

// label is the rule's name as typed.
func (editor *forwardEditor) labelText() string {
	return strings.TrimSpace(editor.label.String())
}

func (editor *forwardEditor) validate(state *State) string {
	messages := state.messages
	if editor.labelText() == "" {
		return messages.ErrForwardNameRequired
	}
	if _, ok := state.hostByID(editor.hostID); !ok {
		if editor.editing {
			return messages.ErrForwardHostMissing
		}
		return messages.ErrForwardHostRequired
	}
	if !validForwardBindAddress(strings.TrimSpace(editor.bindAddress.String())) {
		return messages.ErrForwardBindInvalid
	}
	if len(editor.ports) == 0 {
		return messages.ErrForwardPortsRequired
	}
	if !editor.destinationHostValid() {
		return messages.ErrForwardDestinationRequired
	}
	if _, problem := editor.entries(messages); problem != "" {
		return problem
	}
	if editor.viaShell && modeUsesServerDestination(editor.mode) {
		if err := sshconn.CheckRelay(sshconn.Relay{Command: editor.relayCommand()}); err != nil {
			return fmt.Sprintf(messages.ErrForwardRelayFmt, err.Error())
		}
	}
	// A rule's name is unique: the ports saved under it share it. Renaming keeps
	// every port of the rule, so only a name used by another rule is a clash.
	if !editor.editing || !strings.EqualFold(editor.labelText(), editor.ruleLabel) {
		for _, forward := range state.forwards {
			if strings.EqualFold(forward.Label, editor.labelText()) {
				return messages.ErrForwardNameTaken
			}
		}
	}
	return ""
}

// record builds the saved record of one listener the rule opens.
func (editor *forwardEditor) record(id uint32, host Host, entry forwardEntry) forwardRecord {
	share := editor.share(host)
	forward := forwardRecord{
		ID: id, UID: newForwardUID(), Label: editor.labelText(), Mode: share.Mode,
		HostLabel: share.HostLabel, HostAddress: share.HostAddress, HostUser: share.HostUser, HostPort: share.HostPort,
		BindAddress: share.BindAddress, Resume: share.Resume, AutoStart: share.AutoStart,
		ViaShell: share.ViaShell, Relay: share.Relay,
		LocalPort: entry.LocalPort,
	}
	if !editor.usesClientDestination() {
		forward.DestinationHost = entry.DestinationHost
		forward.DestinationPort = entry.DestinationPort
	}
	return forward
}

// applyShare writes the rule's shared settings onto a port record it keeps.
func (editor *forwardEditor) applyShare(forward *forwardRecord, share forwardShare) {
	forward.Label = editor.labelText()
	forward.Mode = share.Mode
	forward.HostLabel, forward.HostAddress = share.HostLabel, share.HostAddress
	forward.HostUser, forward.HostPort = share.HostUser, share.HostPort
	forward.BindAddress = share.BindAddress
	forward.Resume, forward.AutoStart = share.Resume, share.AutoStart
	forward.ViaShell, forward.Relay = share.ViaShell, share.Relay
}

// forwardHostChoices are the hosts a forward can travel through: the SSH hosts
// that start their own connection rather than a mosh one.
func (state *State) forwardHostChoices() []uint32 {
	editor := &state.forwardEditor
	choices := editor.hostChoices[:0]
	for _, host := range state.hosts {
		if host.isSSH() && !host.bootTerminal() {
			choices = append(choices, host.ID)
		}
	}
	editor.hostChoices = choices
	return choices
}

// applyForwardHostChoice commits a host chosen in the page combobox.
func (state *State) applyForwardHostChoice(id uint32) {
	if _, ok := state.hostByID(id); !ok {
		return
	}
	state.forwardEditor.hostID = id
}

func (state *State) openForwardDialog() {
	if len(state.hosts) == 0 {
		state.showActionWarning(state.messages.ForwardDialogTitle, state.messages.ErrForwardHostRequired)
		return
	}
	hostID := state.selectedHostID
	if host, ok := state.hostByID(hostID); !ok || !host.isSSH() || host.bootTerminal() {
		hostID = 0
		for _, host := range state.hosts {
			if host.isSSH() && !host.bootTerminal() {
				hostID = host.ID
				break
			}
		}
	}
	if hostID == 0 {
		state.showActionWarning(state.messages.ForwardDialogTitle, state.messages.ErrForwardHostRequired)
		return
	}
	state.forwardEditor.reset(hostID)
	state.forwardDialogError = ""
	state.modal = modalNewForward
}

func (state *State) openEditForwardID(id uint32) {
	forward, ok := state.forwardByID(id)
	if !ok {
		return
	}
	state.selectedForwardID = id
	// The host the forward travels through is chosen explicitly: falling back to
	// the first SSH host would move the tunnel to another machine as soon as the
	// original one was removed, while the user only meant to change a port.
	hostID := uint32(0)
	if host, ok := state.forwardHost(forward); ok {
		hostID = host.ID
	}
	state.forwardEditor.load(forward, state.forwardRuleEntries(forward), hostID)
	state.forwardDialogError = ""
	state.modal = modalNewForward
}

func (state *State) clickForwardDialog(id gfx.ID) {
	switch {
	case id == hitForwardDialogModeHelp:
		state.forwardEditor.modeHelpOpen = !state.forwardEditor.modeHelpOpen
		return
	case id == hitForwardPortAdd:
		state.forwardEditor.addPortRow()
		state.forwardDialogError = ""
		return
	case id.Scope() == hitForwardPortDuplicate:
		if index, ok := id.In(hitForwardPortDuplicate); ok {
			state.forwardEditor.duplicatePortRow(index)
			state.forwardDialogError = ""
		}
		return
	case id.Scope() == hitForwardPortRemove:
		if index, ok := id.In(hitForwardPortRemove); ok {
			state.forwardEditor.removePortRow(index)
			state.forwardDialogError = ""
		}
		return
	}
	switch id {
	case hitForwardDialogClose, hitForwardDialogCancel:
		state.closeForwardDialog()
		state.status = state.messages.StatusEditCanceled
	case hitForwardDialogResume:
		state.forwardEditor.resume = !state.forwardEditor.resume
	case hitForwardDialogAutoStart:
		state.forwardEditor.autoStart = !state.forwardEditor.autoStart
	case hitForwardDialogViaShell:
		state.forwardEditor.viaShell = !state.forwardEditor.viaShell
	case hitForwardDialogSubmit:
		state.submitForwardDialog()
	}
}

func (state *State) submitForwardDialog() {
	editor := &state.forwardEditor
	if state.forwardDialogError = editor.validate(state); state.forwardDialogError != "" {
		return
	}
	host, _ := state.hostByID(editor.hostID)
	if editor.editing {
		state.submitEditedForwardRule(host)
		return
	}
	entries, problem := editor.entries(state.messages)
	if problem != "" {
		state.forwardDialogError = problem
		return
	}
	firstID := uint32(0)
	for _, entry := range entries {
		forward := editor.record(state.nextForwardID, host, entry)
		state.nextForwardID++
		if firstID == 0 {
			firstID = forward.ID
		}
		forward.refresh(state.messages, state.forwardHostAvailable(forward))
		state.forwards = append(state.forwards, forward)
	}
	state.selectedForwardID = firstID
	state.refreshForwardCount()
	state.status = state.messages.ForwardAdded + editor.labelText()
	state.closeForwardDialog()
	state.save()
}

// submitEditedForwardRule saves a rule's port rows back onto the records the
// dialog was opened on. A row keeps the record it was opened from, so editing
// its port (or the shared settings) keeps its uid and its place in the sync
// stream; a row that asks for several ports keeps the record for the first one
// and opens the rest as records of their own. A row nothing claims stops and
// goes, a row without a record is added, and the shared settings rewrite every
// port. A change to what the ports connect through (host, type, listener
// address, shell relay) stops the rule's listeners, as editing one forward
// always did; changing only a port stops that one listener.
func (state *State) submitEditedForwardRule(host Host) {
	editor := &state.forwardEditor
	original, ok := state.forwardByID(editor.forwardID)
	if !ok {
		state.forwardDialogError = state.messages.ErrForwardEditMissing
		return
	}
	ruleKey := forwardRuleKey(original)
	share := editor.share(host)
	entries, entryRows, problem := editor.entriesWithRows(state.messages)
	if problem != "" {
		state.forwardDialogError = problem
		return
	}
	// The records of this rule, by their position in the list, and whether any
	// of them still connects the way the dialog now says.
	positions := make([]int, 0, len(entries))
	connectionChanged := false
	for position := range state.forwards {
		forward := &state.forwards[position]
		if forwardRuleKey(*forward) != ruleKey {
			continue
		}
		positions = append(positions, position)
		if forwardShareOf(*forward).connectionKey() != share.connectionKey() {
			connectionChanged = true
		}
	}
	if len(positions) == 0 {
		// The rule this dialog was opened on is gone: saving must not quietly
		// become a second copy of it under new numbers.
		state.forwardDialogError = state.messages.ErrForwardEditMissing
		return
	}
	// The rows describe the records the dialog was opened on, as they were. A
	// port that went away meanwhile would come back as a new record, one that
	// arrived would be dropped, and one whose settings changed would be written
	// back to what the dialog loaded, so a rule that changed is not saved over.
	if !state.forwardRuleUnchanged(positions, editor) {
		state.forwardDialogError = state.messages.ErrForwardEditChanged
		return
	}
	// A row names the record it was opened from by its number; the first
	// listener it asks for keeps that record. Rows without one (added,
	// duplicated, or expanded from a range) leave their listeners unclaimed.
	claimedBy := make(map[int]int, len(positions)) // position -> entry index
	claimed := make([]bool, len(entries))
	for index := range entries {
		recordID := editor.ports[entryRows[index]].recordID
		if recordID == 0 {
			continue
		}
		for _, position := range positions {
			if state.forwards[position].ID != recordID {
				continue
			}
			if _, taken := claimedBy[position]; !taken {
				claimedBy[position] = index
				claimed[index] = true
			}
			break
		}
	}
	updated := make([]forwardRecord, 0, len(state.forwards)+len(entries))
	firstID := uint32(0)
	keepFirst := func(id uint32) {
		if firstID == 0 {
			firstID = id
		}
	}
	for position := range state.forwards {
		record := &state.forwards[position]
		if forwardRuleKey(*record) != ruleKey {
			updated = append(updated, *record)
			continue
		}
		index, kept := claimedBy[position]
		if !kept {
			state.stopForwardRecord(record)
			continue
		}
		entry := entries[index]
		moved := record.LocalPort != entry.LocalPort
		if !editor.usesClientDestination() {
			moved = moved || record.DestinationHost != entry.DestinationHost || record.DestinationPort != entry.DestinationPort
		}
		if connectionChanged || moved {
			// Stop the record where it sits: a copy would leave the list still
			// naming the tunnel, and the tunnel would never be released.
			state.stopForwardRecord(record)
		}
		if record.UID == "" {
			record.UID = newForwardUID()
		}
		editor.applyShare(record, share)
		record.LocalPort = entry.LocalPort
		if editor.usesClientDestination() {
			record.DestinationHost, record.DestinationPort = "", 0
		} else {
			record.DestinationHost, record.DestinationPort = entry.DestinationHost, entry.DestinationPort
		}
		record.refresh(state.messages, state.forwardHostAvailable(*record))
		updated = append(updated, *record)
		keepFirst(record.ID)
	}
	for index := range entries {
		if claimed[index] {
			continue
		}
		record := editor.record(state.nextForwardID, host, entries[index])
		state.nextForwardID++
		record.refresh(state.messages, state.forwardHostAvailable(record))
		updated = append(updated, record)
		keepFirst(record.ID)
	}
	state.forwards = updated
	state.selectedForwardID = firstID
	state.refreshForwardCount()
	state.syncLinkWatch()
	state.status = state.messages.ForwardUpdated + editor.labelText()
	state.closeForwardDialog()
	state.save()
}

func (state *State) closeForwardDialog() {
	state.modal = modalNone
	state.forwardDialogError = ""
	state.forwardEditor = forwardEditor{}
}

// forwardRuleUnchanged reports whether the records at these positions are the
// records the dialog loaded, no more and no fewer, each still holding what the
// dialog loaded from it. A record saved before uids that was given one meanwhile
// is the same record: the save keeps that uid.
func (state *State) forwardRuleUnchanged(positions []int, editor *forwardEditor) bool {
	if len(positions) != len(editor.recordIDs) || len(editor.loaded) != len(editor.recordIDs) {
		return false
	}
	for _, position := range positions {
		record := &state.forwards[position]
		at := slices.Index(editor.recordIDs, record.ID)
		if at < 0 {
			return false
		}
		loaded := editor.loaded[at]
		if loaded.UID != "" && record.UID != loaded.UID {
			return false
		}
		if forwardEditContents(*record) != loaded.contents {
			return false
		}
	}
	return true
}

// forwardDialogEdits reports whether the open dialog edits the rule this record
// belongs to, which is when MCP must leave the record alone: the dialog saves
// every port of the rule back from what it loaded.
func (state *State) forwardDialogEdits(id uint32) bool {
	editor := &state.forwardEditor
	return state.modal == modalNewForward && editor.editing && slices.Contains(editor.recordIDs, id)
}

func (state *State) clickForwards(id gfx.ID) {
	if state.activeSection != sectionForwards {
		return
	}
	if state.clickForwardDialogs(id) {
		return
	}
	if state.modal != modalNone {
		return
	}
	switch {
	case id == hitForwardAdd:
		state.openForwardDialog()
	case id == hitForwardSearch:
		return
	case id == hitForwardSelectAll:
		state.toggleForwardCheckedAll()
	case id == hitForwardBatchClearSelection:
		state.clearForwardChecked()
	case id == hitForwardBatchStartAll:
		state.batchStartCheckedForwards()
	case id == hitForwardBatchStopAll:
		state.batchStopCheckedForwards()
	case id == hitForwardBatchSettings:
		state.openForwardBatchSettings()
	case id == hitForwardBatchDelete:
		state.askDeleteCheckedForwards()
	case id.Scope() == hitForwardRowCheckList:
		if forwardID, ok := id.In(hitForwardRowCheckList); ok {
			state.toggleForwardChecked(uint32(forwardID))
		}
	case id.Scope() == hitForwardCopyList:
		if forwardID, ok := id.In(hitForwardCopyList); ok {
			state.duplicateForwardRuleByID(uint32(forwardID))
		}
	case id.Scope() == hitForwardListenerLinks:
		if forwardID, ok := id.In(hitForwardListenerLinks); ok {
			if forward, found := state.forwardByIDPointer(uint32(forwardID)); found {
				if target := forward.listenerURL(); target != "" {
					state.openExternal(target)
				}
			}
		}
	case id.Scope() == hitForwardRowEditList:
		if forwardID, ok := id.In(hitForwardRowEditList); ok {
			state.openEditForwardID(uint32(forwardID))
		}
	case id.Scope() == hitForwardRowToggleList:
		if forwardID, ok := id.In(hitForwardRowToggleList); ok {
			state.toggleForwardRuleByID(uint32(forwardID))
		}
	case id.Scope() == hitForwardPortToggle:
		if forwardID, ok := id.In(hitForwardPortToggle); ok {
			state.toggleForwardEntryByID(uint32(forwardID))
		}
	case id.Scope() == hitForwardHostStartStop:
		if index, ok := id.In(hitForwardHostStartStop); ok {
			state.toggleForwardHost(index)
		}
	case id.Scope() == hitForwardRowRemoveList:
		if forwardID, ok := id.In(hitForwardRowRemoveList); ok {
			state.askDeleteForwardRuleByID(uint32(forwardID))
		}
	case id.Scope() == hitForwardBrowserStopList:
		if sessionID, ok := id.In(hitForwardBrowserStopList); ok {
			state.stopForwardBrowser(uint32(sessionID))
		}
	}
}

// selectForward makes a forward the selected one. The list calls it from the
// paint that delivers the click on its row.
func (state *State) selectForward(id uint32) {
	if _, ok := state.forwardByID(id); ok {
		state.selectedForwardID = id
		state.status = state.messages.ForwardSelected + state.forwardLabel(id)
	}
}

// forwardRunnerActive reports whether a forward currently runs, waits for a
// connection or asks the server for its listener.
func forwardRunnerActive(forward *forwardRecord) bool {
	return forward.runner != nil || forward.pending || forward.starting
}

// stopForwardRecord stops whatever a forward is doing and clears its error,
// leaving the saved record in place.
func (state *State) stopForwardRecord(forward *forwardRecord) {
	tunnelID := forward.sessionID
	forward.stop()
	forward.lastError = ""
	forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	state.releaseForwardTunnel(tunnelID)
	state.syncLinkWatch()
}

// beginForwardStart starts a stopped forward over a tab or forward tunnel to
// its host, or dials one in the background when no connection is open. It
// reports whether the forward became pending, which is when the caller saves.
func (state *State) beginForwardStart(forward *forwardRecord) bool {
	forward.reviveSessionID = 0
	host, ok := state.forwardHost(*forward)
	if !ok {
		forward.lastError = state.messages.ForwardHostUnavailable
		forward.refresh(state.messages, false)
		state.status = state.messages.ForwardHostUnavailable
		return false
	}
	// A running forward already holds the port: say so before dialing anything.
	if message := state.forwardPortConflict(*forward); message != "" {
		state.failForward(forward, message)
		return false
	}
	if session := state.connectedSessionForHost(host); session != nil {
		state.startForward(forward, session)
		return false
	}
	if tunnel := state.connectedForwardTunnel(host); tunnel != nil {
		state.startForward(forward, &tunnel.session)
		return false
	}
	// No tab carries a connection to this host: dial one for the forwards alone,
	// so a tunnel never costs a terminal window.
	tunnel := state.forwardTunnelForHost(host)
	fresh := tunnel == nil
	if fresh {
		tunnel = state.newForwardTunnel(host)
	}
	forward.pending = true
	forward.lastError = ""
	forward.sessionID = tunnel.id
	forward.refresh(state.messages, true)
	state.status = fmt.Sprintf(state.messages.ForwardConnectingFmt, host.Label)
	if fresh {
		state.dialForwardTunnel(tunnel)
		state.syncLinkWatch()
	}
	return true
}

// forwardPortConflict reports the message of a running forward that already
// listens on this forward's port, or "" when the port is free. A port can be
// saved on several forwards; the listener decides which of them runs, so the
// second one to start is told which port it lost.
func (state *State) forwardPortConflict(forward forwardRecord) string {
	for index := range state.forwards {
		other := &state.forwards[index]
		if other.ID == forward.ID || other.runner == nil || !forwardListenersOverlap(*other, forward) {
			continue
		}
		if forward.Mode == portforward.ModeRemote {
			if other.Mode == portforward.ModeRemote &&
				other.HostAddress == forward.HostAddress && other.HostUser == forward.HostUser && other.HostPort == forward.HostPort {
				return state.messages.ErrForwardRemoteTaken
			}
			continue
		}
		if other.Mode != portforward.ModeRemote {
			return state.messages.ErrForwardLocalTaken
		}
	}
	return ""
}

// forwardListenersOverlap reports whether two listeners compete for one socket:
// they share a port, and either bind the same address or one binds every
// interface.
func forwardListenersOverlap(one, other forwardRecord) bool {
	if one.LocalPort != other.LocalPort {
		return false
	}
	oneHost, otherHost := one.listenHost(), other.listenHost()
	if oneHost == otherHost {
		return true
	}
	oneIP, otherIP := net.ParseIP(oneHost), net.ParseIP(otherHost)
	return oneIP == nil || otherIP == nil || oneIP.IsUnspecified() || otherIP.IsUnspecified()
}

// failForward leaves a forward that could not start stopped, with the reason on
// its row and the status line.
func (state *State) failForward(forward *forwardRecord, message string) {
	tunnelID := forward.sessionID
	forward.sessionID = 0
	forward.pending = false
	forward.starting = false
	forward.startID = 0
	forward.reviveSessionID = 0
	forward.lastError = message
	forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	state.releaseForwardTunnel(tunnelID)
	state.status = fmt.Sprintf(state.messages.ForwardStartFailedFmt, message)
}

func (state *State) startForward(forward *forwardRecord, session *Session) {
	forward.pending = false
	forward.reviveSessionID = 0
	forward.lastError = ""
	forward.refusedNotified = false
	if message := state.forwardPortConflict(*forward); message != "" {
		state.failForward(forward, message)
		return
	}
	if forward.Mode == portforward.ModeRemote {
		state.startRemoteForward(forward, session)
		return
	}
	dial := session.conn.DialContext
	if forward.ViaShell {
		// The server refuses forwarded channels but gives a shell: each accepted
		// connection starts the relay program there, and that shell's input and
		// output are the stream.
		command := forward.relayCommand()
		dial = func(ctx context.Context, network, address string) (net.Conn, error) {
			return session.conn.DialShellContext(ctx, command, address)
		}
	}
	runner, err := portforward.Start(portforward.Config{
		ListenAddress:    forward.listenAddress(),
		Destination:      forward.destination(),
		Mode:             forward.Mode,
		AllowNonLoopback: true,
		ListenLocal:      state.options.ListenLocal,
		Dial:             dial,
		Notify:           state.options.Invalidate,
	})
	if err != nil {
		state.failForward(forward, err.Error())
		return
	}
	forward.runner = runner
	forward.sessionID = session.ID
	forward.refresh(state.messages, true)
	state.status = fmt.Sprintf(state.messages.ForwardStartedFmt, forward.displayListener(state.messages), forward.displayDestination(state.messages))
}

func (state *State) startRemoteForward(forward *forwardRecord, session *Session) {
	state.nextForwardStartID++
	startID := state.nextForwardStartID
	forward.startID = startID
	forward.starting = true
	forward.sessionID = session.ID
	forward.refresh(state.messages, true)
	state.status = fmt.Sprintf(state.messages.ForwardStartingFmt, forward.listenAddress())

	forwardID := forward.ID
	listenAddress := forward.listenAddress()
	destination := forward.destination()
	listen := session.conn.Listen
	// A remote forward listens on the server and dials the destination from the
	// client. A page has no stack to dial with, so its client side is the relay.
	dial := (&net.Dialer{}).DialContext
	if state.options.DialDirect != nil {
		dial = state.options.DialDirect
	}
	go func() {
		runner, err := portforward.Start(portforward.Config{
			ListenAddress:    listenAddress,
			Destination:      destination,
			Mode:             portforward.ModeRemote,
			AllowNonLoopback: true,
			Listen:           listen,
			Dial:             dial,
			Notify:           state.options.Invalidate,
		})
		state.forwardStarts <- forwardStartResult{forwardID: forwardID, startID: startID, runner: runner, err: err}
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}()
}

// startPendingForwards starts the forwards waiting for this session, and those
// set to start with their host.
func (state *State) startPendingForwards(session *Session) {
	if !session.hasServer() {
		return // a mosh, Telnet, serial or local session has no SSH server to forward through
	}
	for index := range state.forwards {
		forward := &state.forwards[index]
		if forward.pending && forward.sessionID == session.ID {
			state.startForward(forward, session)
			continue
		}
		// An idle forward that asked to follow its host starts with the first
		// tab that connects to it; one already running or waiting is left alone.
		if forward.AutoStart && forward.matchesHost(session.host) &&
			forward.runner == nil && !forward.pending && !forward.starting {
			state.startForward(forward, session)
		}
	}
}

// stopSessionForwards stops the forwards that run over a session. A connection
// that was lost (failed) while the automatic reconnect setting will dial the tab
// again leaves the forwards marked Resume waiting instead: they start again once
// the tab is connected, and stop if the retry is canceled or gives up.
func (state *State) stopSessionForwards(sessionID uint32, failed bool) {
	resume := false
	revive := false
	if failed {
		session, ok := state.sessionByIDPointer(sessionID)
		resume = ok && session.reconnectPending
		revive = ok && session.reconnectExhausted
	}
	for index := range state.forwards {
		forward := &state.forwards[index]
		if forward.sessionID != sessionID {
			continue
		}
		if resume && forward.Resume {
			forward.hold()
		} else {
			forward.stop()
			if failed {
				forward.lastError = state.messages.ForwardConnectionClosed
			}
			if revive && forward.Resume {
				forward.reviveSessionID = sessionID
			}
		}
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	}
}

// clearRevivingForwardsForSession forgets forwards that were waiting for a
// tab's exhausted reconnect to revive, as when the user cancels or closes the
// tab.
func (state *State) clearRevivingForwardsForSession(sessionID uint32) {
	for index := range state.forwards {
		if state.forwards[index].reviveSessionID == sessionID {
			state.forwards[index].reviveSessionID = 0
		}
	}
}

// clearAllRevivingForwards forgets every forward waiting for a network
// recovery, as when automatic reconnect is turned off.
func (state *State) clearAllRevivingForwards() {
	for index := range state.forwards {
		state.forwards[index].reviveSessionID = 0
	}
}

// reviveSessionForwards re-attaches Resume forwards whose tab just revived
// after a network recovery so they start again once the tab connects.
func (state *State) reviveSessionForwards(sessionID uint32) {
	for index := range state.forwards {
		forward := &state.forwards[index]
		if !forward.Resume || forward.reviveSessionID != sessionID ||
			forward.runner != nil || forward.pending || forward.starting {
			continue
		}
		forward.reviveSessionID = 0
		forward.sessionID = sessionID
		forward.pending = true
		forward.lastError = ""
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	}
}

// redialSessionForwards readies a session's forwards for a new connection of
// the same tab. Those waiting for it keep waiting, so pressing Enter during an
// automatic retry does not lose them; those running over the connection that is
// being replaced stop.
func (state *State) redialSessionForwards(sessionID uint32) {
	for index := range state.forwards {
		forward := &state.forwards[index]
		if forward.sessionID != sessionID || forward.pending {
			continue
		}
		forward.stop()
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	}
}

// releaseWaitingForwards stops the forwards that wait for a session which will
// not connect again by itself: the tab is gone, or it is closed and no
// automatic retry is planned any more.
func (state *State) releaseWaitingForwards() {
	for index := range state.forwards {
		forward := &state.forwards[index]
		if !forward.pending || forward.sessionID == 0 {
			continue
		}
		// A tunnel owns the wait for its own connection, retries included; only
		// a tunnel that is already gone leaves the forward to stop here.
		if tunnel := state.forwardTunnelByID(forward.sessionID); tunnel != nil {
			if !tunnel.closed {
				continue
			}
		}
		session, ok := state.sessionByIDPointer(forward.sessionID)
		if ok && (session.reconnectPending || session.phase != sshconn.PhaseClosed && session.phase != sshconn.PhaseFailed) {
			continue
		}
		// A tab whose retries just ran out (a stricter reconnect policy took
		// effect) is revived by the next network recovery, so its Resume
		// forwards stay attached to it, as stopSessionForwards does.
		sessionID := forward.sessionID
		revive := ok && session.reconnectExhausted && forward.Resume
		forward.stop()
		forward.lastError = state.messages.ForwardConnectionClosed
		if revive {
			forward.reviveSessionID = sessionID
		}
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
	}
}

func (state *State) pumpForwards() {
	state.pumpForwardStarts()
	state.releaseWaitingForwards()
	for index := range state.forwards {
		forward := &state.forwards[index]
		if forward.runner == nil {
			continue
		}
		status := forward.runner.Status()
		if status.Version == forward.runnerVersion {
			continue
		}
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
		if status.LastError != nil && sshconn.IsChannelRefused(status.LastError) && !forward.refusedNotified {
			forward.refusedNotified = true
			state.showActionWarning(forward.Label, forwardFailureText(state.messages, *forward, status.LastError))
		}
	}
}

func (state *State) pumpForwardStarts() {
	for {
		select {
		case result := <-state.forwardStarts:
			forward, ok := state.forwardByIDPointer(result.forwardID)
			if !ok || !forward.starting || forward.startID != result.startID {
				if result.runner != nil {
					go result.runner.Close()
				}
				continue
			}
			forward.starting = false
			forward.startID = 0
			if result.err != nil {
				message := result.err.Error()
				if sshconn.IsRemoteForwardRefused(result.err) {
					message = state.messages.ForwardRemoteRefusedHint
					state.showActionWarning(forward.Label, message)
				}
				state.failForward(forward, message)
				continue
			}
			forward.runner = result.runner
			forward.refresh(state.messages, true)
			state.status = fmt.Sprintf(state.messages.ForwardStartedFmt, forward.displayListener(state.messages), forward.displayDestination(state.messages))
		default:
			return
		}
	}
}

// forwardBindAddressFrom is the device-local address this forward should use,
// or "" when this device has no custom address for it. A value that is not a
// literal IP is ignored, so a damaged local document leaves the listener on
// loopback instead of failing to start.
func forwardBindAddressFrom(forward forwardRecord, addresses map[string]string) string {
	if len(addresses) == 0 {
		return ""
	}
	address := strings.TrimSpace(addresses[forwardBindKey(forward)])
	if address == "" && forward.UID != "" {
		// An address saved before the record carried a uid is still its own.
		address = strings.TrimSpace(addresses[forwardBindKeyLegacy(forward)])
	}
	if !validForwardBindAddress(address) || address == "" || address == defaultForwardBindAddress {
		return ""
	}
	return address
}

// restoreForwards replaces the list of forwards with the shared records alone,
// leaving every listener on loopback.
func (state *State) restoreForwards(saved []savedForward) {
	state.restoreForwardsWithBindAddresses(saved, nil)
}

// restoreForwardsWithBindAddresses replaces the list of forwards with a saved
// one, applying the addresses this device keeps. A forward that is in both
// keeps the number it was saved with and whatever it is running, so a list that
// changes under a forward that is still wanted does not stop it; one that is
// gone is stopped. A forward whose saved configuration differs from the one that
// was running under the same number is stopped and restored fresh: its tunnel
// listens on the old settings.
func (state *State) restoreForwardsWithBindAddresses(saved []savedForward, addresses map[string]string) {
	previous := state.forwards
	state.forwards = nil
	// The tunnels of the forwards this stops, released once the new list is in
	// place: release looks among the records for one still using a tunnel.
	var released []uint32
	stop := func(forward *forwardRecord) {
		if forward.sessionID != 0 {
			released = append(released, forward.sessionID)
		}
		forward.stop()
	}
	numbers := savedForwardNumbers(saved)
	for index, entry := range saved {
		forward, ok := forwardRecordFromSaved(entry, numbers[index])
		if !ok {
			continue
		}
		forward.BindAddress = forwardBindAddressFrom(forward, addresses)
		// A number tells which record this is; an older save without one falls
		// back to recognising the forward by what it listens on and where it goes.
		match := -1
		if entry.ID != 0 {
			match = slices.IndexFunc(previous, func(kept forwardRecord) bool { return kept.ID == forward.ID })
		}
		if match < 0 && entry.UID != "" {
			match = slices.IndexFunc(previous, func(kept forwardRecord) bool { return kept.UID == forward.UID })
		}
		if match < 0 {
			match = slices.IndexFunc(previous, forward.sameAs)
		}
		if match >= 0 {
			kept := previous[match]
			previous = slices.Delete(previous, match, match+1)
			if kept.sameAs(forward) {
				kept.ID, kept.UID = forward.ID, forward.UID
				kept.Label, kept.HostLabel, kept.Resume, kept.AutoStart = forward.Label, forward.HostLabel, forward.Resume, forward.AutoStart
				forward = kept
			} else {
				stop(&kept)
			}
		}
		forward.refresh(state.messages, state.forwardHostAvailable(forward))
		state.forwards = append(state.forwards, forward)
	}
	state.nextForwardID = max(state.nextForwardID, highestRecordNumber(state.forwards))
	for index := range previous {
		stop(&previous[index])
	}
	if len(released) > 0 {
		for _, id := range released {
			state.releaseForwardTunnel(id)
		}
		state.syncLinkWatch()
	}
	if _, ok := state.forwardByID(state.selectedForwardID); !ok {
		state.selectedForwardID = 0
		if len(state.forwards) > 0 {
			state.selectedForwardID = state.forwards[0].ID
		}
	}
	state.refreshForwardCount()
}

// highestRecordNumber is one past the largest number these forwards use: the
// number the next one takes.
func highestRecordNumber(forwards []forwardRecord) uint32 {
	var highest uint32
	for _, forward := range forwards {
		highest = max(highest, forward.ID)
	}
	return highest + 1
}

// sameAs says whether two records are the same forward: what is listened on and
// where it goes, whatever it is called.
func (forward forwardRecord) sameAs(other forwardRecord) bool {
	return forward.Mode == other.Mode && forward.HostAddress == other.HostAddress && forward.HostUser == other.HostUser &&
		forward.HostPort == other.HostPort && forward.listenHost() == other.listenHost() && forward.LocalPort == other.LocalPort &&
		forward.DestinationHost == other.DestinationHost && forward.DestinationPort == other.DestinationPort &&
		forward.ViaShell == other.ViaShell && forward.relayCommand() == other.relayCommand()
}

func restoreForwardMode(saved string) (portforward.Mode, bool) {
	switch saved {
	case "", "local":
		return portforward.ModeLocal, true
	case "remote":
		return portforward.ModeRemote, true
	case "socks5":
		return portforward.ModeSOCKS5, true
	case "http-connect":
		return portforward.ModeHTTPConnect, true
	default:
		return 0, false
	}
}

func (state *State) refreshForwards() {
	for index := range state.forwards {
		state.forwards[index].refresh(state.messages, state.forwardHostAvailable(state.forwards[index]))
	}
	state.refreshForwardCount()
}

// refreshForwardCount counts what the forwards page lists: its rules and their
// ports, with each running SSH browser counted as a rule of one port (it is one
// SOCKS5 listener on the list). A page with neither says it has no forwards.
func (state *State) refreshForwardCount() {
	browsers := len(state.forwardBrowsers)
	if len(state.forwards) == 0 && browsers == 0 {
		state.forwardCountText = fmt.Sprintf(state.messages.ForwardCountFmt, 0)
		return
	}
	state.forwardCountText = fmt.Sprintf(state.messages.ForwardRuleCountFmt, len(state.forwardRules())+browsers, len(state.forwards)+browsers)
}
func (state *State) forwardHost(forward forwardRecord) (Host, bool) {
	for _, host := range state.hosts {
		if forward.matchesHost(host) {
			return host, true
		}
	}
	return Host{}, false
}

func (state *State) forwardHostAvailable(forward forwardRecord) bool {
	_, ok := state.forwardHost(forward)
	return ok
}

func (state *State) connectedSessionForHost(host Host) *Session {
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.conn != nil && session.phase == sshconn.PhaseConnected && session.host.ID == host.ID {
			return session
		}
	}
	return nil
}

func (state *State) forwardByID(id uint32) (forwardRecord, bool) {
	for _, forward := range state.forwards {
		if forward.ID == id {
			return forward, true
		}
	}
	return forwardRecord{}, false
}

func (state *State) forwardByIDPointer(id uint32) (*forwardRecord, bool) {
	for index := range state.forwards {
		if state.forwards[index].ID == id {
			return &state.forwards[index], true
		}
	}
	return nil, false
}

func (state *State) forwardLabel(id uint32) string {
	forward, _ := state.forwardByID(id)
	return forward.Label
}
