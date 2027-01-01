package workbench

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

type proxyHop struct {
	ID      uint32
	Label   string
	Address string
}

// rebuildProxyFilter 依据当前选中的跳板中枢重新构建可见路由索引切片（复用底层数组，零额外分配）
func (state *State) rebuildProxyFilter() {
	state.proxyFilteredIndices = state.proxyFilteredIndices[:0]
	for i := range state.proxies {
		if state.selectedBastionJumpID == 0 || state.proxies[i].JumpID == state.selectedBastionJumpID {
			state.proxyFilteredIndices = append(state.proxyFilteredIndices, i)
		}
	}
	// A removed or reassigned route may leave the product selection outside
	// the current hub. Actions and the list must still refer to one visible
	// route; preserve an existing visible selection by identity.
	if state.selectedProxyID != 0 {
		for _, index := range state.proxyFilteredIndices {
			if state.proxies[index].ID == state.selectedProxyID {
				return
			}
		}
		state.selectedProxyID = 0
		if len(state.proxyFilteredIndices) > 0 {
			state.selectedProxyID = state.proxies[state.proxyFilteredIndices[0]].ID
		}
	}
}

// visibleProxyCount 返回当前中枢过滤视图下的路由总数
func (state *State) visibleProxyCount() int {
	if state.selectedBastionJumpID == 0 {
		return len(state.proxies)
	}
	return len(state.proxyFilteredIndices)
}

// visibleProxyAt 返回当前中枢过滤视图中第 row 行的实际路由指针
func (state *State) visibleProxyAt(row int) (*proxyRecord, bool) {
	if row < 0 {
		return nil, false
	}
	if state.selectedBastionJumpID == 0 {
		if row >= len(state.proxies) {
			return nil, false
		}
		return &state.proxies[row], true
	}
	if row >= len(state.proxyFilteredIndices) {
		return nil, false
	}
	idx := state.proxyFilteredIndices[row]
	if idx < 0 || idx >= len(state.proxies) {
		return nil, false
	}
	return &state.proxies[idx], true
}

// initProxyList names the route list's rows by their route numbers, so a row
// keeps its keyboard place as routes are filtered.
func (state *State) initProxyList() {
	state.proxyRowDecl = state.declareProxyRow
	state.proxyList.Key = func(row int) int {
		if route, ok := state.visibleProxyAt(row); ok {
			return int(route.ID)
		}
		return row
	}
	state.proxyList.Label = func(row int) string {
		if route, ok := state.visibleProxyAt(row); ok {
			return route.label
		}
		return ""
	}
}

// syncProxyList makes the list follow the selected route in the visible view.
func (state *State) syncProxyList() {
	row := -1
	for index := range state.visibleProxyCount() {
		if route, ok := state.visibleProxyAt(index); ok && route.ID == state.selectedProxyID {
			row = index
			break
		}
	}
	state.proxyList.Select(row)
}

// takeProxyListSelection adopts the row a key moved the list to.
func (state *State) takeProxyListSelection() {
	row := state.proxyList.Selected()
	if route, ok := state.visibleProxyAt(row); ok {
		state.selectProxy(route.ID)
	}
}

// proxyListKey moves the route list's keyboard row: the arrows, Home and End and
// Page Up and Down, from a row that has the keyboard, as the canvas table did.
func (state *State) proxyListKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionProxies || state.modal != modalNone {
		return gfx.EventResult{}, false
	}
	if event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta|gfx.ModifierAlt) != 0 {
		return gfx.EventResult{}, false
	}
	row, ok := event.Target.In(hitProxyRowList)
	if !ok {
		return gfx.EventResult{}, false
	}
	last := state.visibleProxyCount() - 1
	if last < 0 {
		return gfx.EventResult{}, false
	}
	first, lastVisible := state.proxyList.Visible()
	page := max(lastVisible-first, 1)
	switch event.Key {
	case gfx.KeyUp:
		row--
	case gfx.KeyDown:
		row++
	case gfx.KeyPageUp:
		row -= page
	case gfx.KeyPageDown:
		row += page
	case gfx.KeyHome:
		row = 0
	case gfx.KeyEnd:
		row = last
	default:
		return gfx.EventResult{}, false
	}
	row = min(max(row, 0), last)
	state.proxyList.Select(row)
	state.proxyList.ScrollIntoView(row)
	state.takeProxyListSelection()
	return gfx.EventResult{
		Handled: true, Repaint: true,
		Focus: hitProxyRowList.At(row), FocusVisible: true,
	}, true
}

type proxyRecord struct {
	ID       uint32
	TargetID uint32
	JumpID   uint32
	// Stopped keeps the route configured but out of Motty's own connections, which
	// then go straight to the target. It is not part of what is synced with the
	// SSH config, which keeps describing the route, and does not touch sessions
	// that are already open.
	Stopped bool
	// ViaShell carries the connection to the target through a relay program run in
	// a shell on the jump host, instead of a forwarded channel: for a jump host
	// that only offers a shell, such as a bastion that has the user switch
	// accounts first. The jump host's own command after login is typed first.
	ViaShell bool
	// Relay is the relay program of a ViaShell route, with the tokens of a proxy
	// command; empty means defaultRelayCommand.
	Relay string
	// RelayUnconfirmed marks a ViaShell relay command imported from a host
	// catalog. The route stays unavailable until reviewed and saved locally.
	RelayUnconfirmed bool
	label            string
	cells            [4]string
	hops             []proxyHop
}

// defaultRelayCommand connects its standard input and output to the target.
const defaultRelayCommand = "nc %h %p"

// relayCommand is the program a ViaShell route runs on the jump host.
func (route proxyRecord) relayCommand() string {
	if command := strings.TrimSpace(route.Relay); command != "" {
		return command
	}
	return defaultRelayCommand
}

// proxyHostRole is which end of the route a host created from the route
// dialog fills.
type proxyHostRole uint8

const (
	proxyRoleNone proxyHostRole = iota
	proxyRoleTarget
	proxyRoleJump
)

type proxyEditor struct {
	targetID uint32
	jumpID   uint32
	// targetChoice and jumpChoice are the page comboboxes' values: when the
	// user picks a host they change, and the dialog adopts the choice through
	// applyProxyTargetChoice or applyProxyJumpChoice.
	targetChoice uint32
	jumpChoice   uint32
	// targetChoices and jumpChoices are the choices the comboboxes offer,
	// rebuilt when the dialog is declared.
	targetChoices, jumpChoices []uint32
	// takenTargets is the set of hosts another route already reaches, which the
	// target picker does not offer. It is built once for the dialog, which the
	// picker asks for every host in every paint, and refreshProxies clears it
	// when a route changes behind the dialog.
	takenTargets map[uint32]bool
	// focusTarget asks the next declaration to put the keyboard in the target
	// combobox, as the hand-painted dialog did when it opened.
	focusTarget      bool
	viaShell         bool
	relayUnconfirmed bool
	relay            text.Editor
	editing          bool
	routeID          uint32
	// fromHostForm remembers that the host form opened this route dialog, so
	// closing it returns to the form instead of to the page.
	fromHostForm bool
	// newHostRole and newHostID track the host form opened from this dialog to
	// create the target or jump host: newHostID is the ID the host takes if it is
	// saved, and the dialog adopts it into the role when the form closes.
	newHostRole proxyHostRole
	newHostID   uint32
	// dialogBody is where the dialog body laid out the controls painted by hand.
	dialogBody proxyDialogBody
	// The target and jump hosts are page comboboxes in labelled rows.
	targetRow, jumpRow ui.FormFieldState
	// The relay command is a page field: a labelled row and a text bound to relay, which the
	// dialog binds when it is first declared.
	relayRow   ui.FormFieldState
	relayText  ui.Field
	relayBound bool
}

// proxyDialogBody is where the route dialog's body put each control it paints
// by hand.
type proxyDialogBody struct {
	viaHelp ui.Box
}

func (editor *proxyEditor) reset(targetID, jumpID uint32) {
	*editor = proxyEditor{targetID: targetID, jumpID: jumpID, focusTarget: true}
	editor.relay.Insert(defaultRelayCommand)
	editor.syncChoices()
}

func (editor *proxyEditor) load(route proxyRecord) {
	*editor = proxyEditor{
		targetID:         route.TargetID,
		jumpID:           route.JumpID,
		focusTarget:      true,
		viaShell:         route.ViaShell,
		relayUnconfirmed: route.ViaShell && route.RelayUnconfirmed,
		editing:          true,
		routeID:          route.ID,
	}
	relay := route.Relay
	if relay == "" {
		relay = defaultRelayCommand
	}
	editor.relay.Insert(relay)
	editor.syncChoices()
}

// syncChoices shows the hosts the editor holds in the page comboboxes.
func (editor *proxyEditor) syncChoices() {
	editor.targetChoice, editor.jumpChoice = editor.targetID, editor.jumpID
}

// takenProxyTargets is the set of hosts a route other than the one the dialog
// edits already reaches. A route takes one target, so the target picker offers
// none of them. The picker asks for every host in every paint, so the set is
// built once for the dialog rather than searched route by route for each host;
// refreshProxies clears it so a route changed behind the dialog is still seen.
func (state *State) takenProxyTargets() map[uint32]bool {
	editor := &state.proxyEditor
	if editor.takenTargets == nil {
		editor.takenTargets = make(map[uint32]bool, len(state.proxies))
		for _, route := range state.proxies {
			if route.ID != editor.routeID {
				editor.takenTargets[route.TargetID] = true
			}
		}
	}
	return editor.takenTargets
}

// proxyTargetChoices are the hosts a route can reach: route targets that no
// other route has taken.
func (state *State) proxyTargetChoices() []uint32 {
	editor := &state.proxyEditor
	choices := editor.targetChoices[:0]
	taken := state.takenProxyTargets()
	for _, host := range state.hosts {
		if host.isRouteTarget() && !taken[host.ID] {
			choices = append(choices, host.ID)
		}
	}
	editor.targetChoices = choices
	return choices
}

// proxyJumpChoices are the hosts a route can jump through: the SSH hosts.
func (state *State) proxyJumpChoices() []uint32 {
	editor := &state.proxyEditor
	choices := editor.jumpChoices[:0]
	for _, host := range state.hosts {
		if host.isSSH() {
			choices = append(choices, host.ID)
		}
	}
	editor.jumpChoices = choices
	return choices
}

// hostPickerName is how a host combobox names a choice: its label, which is
// what the hand-painted picker showed.
func (state *State) hostPickerName(id uint32) string {
	if host, ok := state.hostByID(id); ok {
		return host.Label
	}
	return ""
}

// hostPickerOption describes a host combobox choice. The muted detail carries
// the group and the address, so hosts that share a name stay distinguishable in
// the list and in the closed field, and a search by either finds the host.
func (state *State) hostPickerOption(id uint32) ui.ComboboxOption {
	host, ok := state.hostByID(id)
	if !ok {
		return ui.ComboboxOption{}
	}
	detail := host.Address
	if group := strings.TrimSpace(host.Group); group != "" {
		detail = group + " / " + detail
	}
	return ui.ComboboxOption{Label: host.Label, Detail: detail}
}

func (editor *proxyEditor) relayCommand() string {
	return strings.TrimSpace(editor.relay.String())
}

func (editor *proxyEditor) validate(state *State) string {
	target, ok := state.hostByID(editor.targetID)
	if !ok || !target.isRouteTarget() {
		return state.messages.ErrProxyTargetRequired
	}
	jump, ok := state.hostByID(editor.jumpID)
	if !ok || !jump.isSSH() {
		// Only an SSH host can be a jump: the route signs in to it.
		return state.messages.ErrProxyJumpRequired
	}
	if editor.targetID == editor.jumpID {
		return state.messages.ErrProxySameHost
	}
	for _, route := range state.proxies {
		if (!editor.editing || route.ID != editor.routeID) && route.TargetID == editor.targetID {
			return state.messages.ErrProxyTargetTaken
		}
	}
	if state.proxyWouldCycleExcluding(editor.targetID, editor.jumpID, editor.routeID) {
		return state.messages.ErrProxyCycle
	}
	if editor.viaShell && sshconn.CheckRelay(sshconn.Relay{Command: editor.relayCommand()}) != nil {
		return state.messages.ErrProxyRelay
	}
	return ""
}

// hostJumpRouteUsable reports whether a route can be made for host now: it is
// a host a route can reach, it has none yet, and enough SSH hosts exist to jump
// through. An SSH target needs a second SSH host for the jump; a remote desktop
// needs the jump alone.
func (state *State) hostJumpRouteUsable(host Host) bool {
	if !host.isRouteTarget() || state.proxyTargetConfigured(host.ID) {
		return false
	}
	if host.isSSH() {
		return state.sshHostCount() >= 2
	}
	return state.sshHostCount() >= 1
}

// canBatchAssociateProxies reports whether the batch dialog has a jump host and
// at least one other host to associate with it.
func (state *State) canBatchAssociateProxies() bool {
	return state.sshHostCount() >= 1 && state.routeTargetCount() >= 2
}

// openProxyDialog opens the route dialog from the routes page. Hosts missing
// for either end are created from the dialog itself, so it opens whatever is
// saved.
func (state *State) openProxyDialog() {
	targetID := state.selectedHostID
	if host, ok := state.hostByID(targetID); !ok || !state.proxyTargetSelectable(host.ID) {
		targetID = 0
		for _, host := range state.hosts {
			if state.proxyTargetSelectable(host.ID) {
				targetID = host.ID
				break
			}
		}
	}
	jumpID := uint32(0)
	for _, host := range state.hosts {
		if host.ID != targetID && host.isSSH() {
			jumpID = host.ID
			break
		}
	}
	state.proxyEditor.reset(targetID, jumpID)
	state.proxyDialogError = ""
	state.modal = modalNewProxy
}

// openHostFromProxyDialog opens the new-host form over the route dialog to
// create the host for one end of the route. Closing the form returns to the
// dialog, which adopts the host if it was saved.
func (state *State) openHostFromProxyDialog(role proxyHostRole) {
	editor := &state.proxyEditor
	editor.newHostRole, editor.newHostID = role, state.nextHostID
	state.openHostDialog()
}

// adoptNewProxyHost returns from the host form to the route dialog and puts the
// host the form saved, if it did, into the end it was opened for.
func (state *State) adoptNewProxyHost() bool {
	editor := &state.proxyEditor
	role, id := editor.newHostRole, editor.newHostID
	if role == proxyRoleNone {
		return false
	}
	editor.newHostRole, editor.newHostID = proxyRoleNone, 0
	if _, saved := state.hostByID(id); saved {
		switch role {
		case proxyRoleTarget:
			state.chooseProxyTarget(id)
		case proxyRoleJump:
			state.chooseProxyJump(id)
		}
		editor.syncChoices()
	}
	state.modal = modalNewProxy
	return true
}

// openProxyDialogForHost opens the route dialog on a chosen target. The host
// form calls it for the host it edits and asks for the dialog to return there.
func (state *State) openProxyDialogForHost(targetID uint32, fromHostForm bool) {
	host, ok := state.hostByID(targetID)
	if !ok || !host.isRouteTarget() {
		state.showActionWarning(state.messages.ProxyDialogTitle, state.messages.ErrProxyTargetRequired)
		return
	}
	if state.sshHostCount() == 0 || (host.isSSH() && state.sshHostCount() < 2) {
		state.showActionWarning(state.messages.ProxyDialogTitle, state.messages.ErrProxyHostsRequired)
		return
	}
	jumpID := uint32(0)
	for _, host := range state.hosts {
		if host.ID != targetID && host.isSSH() {
			jumpID = host.ID
			break
		}
	}
	state.proxyEditor.reset(targetID, jumpID)
	state.proxyEditor.fromHostForm = fromHostForm
	state.proxyDialogError = ""
	state.modal = modalNewProxy
}

// proxyRouteForTarget returns the route that makes a host reachable through
// another, if one is configured. A host is the target of at most one route.
func (state *State) proxyRouteForTarget(targetID uint32) (proxyRecord, bool) {
	return state.hostCatalog.proxyRouteForTarget(targetID, 0)
}

type relayApprovalError string

func (err relayApprovalError) Error() string { return string(err) }

func (state *State) relayApprovalError(target string) relayApprovalError {
	return relayApprovalError(fmt.Sprintf(state.messages.ProxyRelayUnconfirmedStatusFmt, state.messages.ProxyTitle, target))
}

// hostCopyRoute resolves the route a copy will inherit. It has no route ID
// until saved and carries no reference to the original target or its UI state.
func (state *State) hostCopyRoute(target Host) (proxyRecord, bool) {
	if state.hostDialogMode != hostDialogCopy || !target.isRouteTarget() {
		return proxyRecord{}, false
	}
	source, ok := state.hostByID(state.hostDialogID)
	if !ok || !source.isRouteTarget() {
		return proxyRecord{}, false
	}
	route, ok := state.proxyRouteForTarget(source.ID)
	if !ok {
		return proxyRecord{}, false
	}
	jump, ok := state.hostByID(route.JumpID)
	if !ok || !jump.isSSH() {
		return proxyRecord{}, false
	}
	copied := proxyRecord{TargetID: target.ID, JumpID: jump.ID, Stopped: route.Stopped, ViaShell: route.ViaShell}
	if route.ViaShell {
		copied.Relay = route.Relay
		copied.RelayUnconfirmed = route.RelayUnconfirmed
	}
	return copied, true
}

func (state *State) openEditProxy() {
	if state.selectedProxyID == 0 {
		return
	}
	state.openEditProxyID(state.selectedProxyID)
}

func (state *State) openEditProxyID(id uint32) {
	route, ok := state.proxyByID(id)
	if !ok {
		return
	}
	state.selectedProxyID = id
	state.proxyEditor.load(route)
	state.proxyDialogError = ""
	state.modal = modalNewProxy
}

// applyProxyTargetChoice commits a target choice and keeps the two pickers
// distinct: choosing the host that is currently the jump swaps the two.
func (state *State) applyProxyTargetChoice(id uint32) {
	if !state.chooseProxyTarget(id) {
		return
	}
	state.proxyEditor.syncChoices()
}

func (state *State) applyProxyJumpChoice(id uint32) {
	if !state.chooseProxyJump(id) {
		return
	}
	state.proxyEditor.syncChoices()
}

func (state *State) clickProxyDialog(id gfx.ID) {
	switch id {
	case hitProxyDialogClose, hitProxyDialogCancel:
		state.closeProxyDialog()
		state.status = state.messages.StatusEditCanceled
	case hitProxyDialogNewTarget:
		state.openHostFromProxyDialog(proxyRoleTarget)
	case hitProxyDialogNewJump:
		state.openHostFromProxyDialog(proxyRoleJump)
	case hitProxyDialogViaShell:
		state.proxyEditor.viaShell = !state.proxyEditor.viaShell
	case hitProxyDialogSubmit:
		state.submitProxyDialog()
	}
}

func (state *State) submitProxyDialog() {
	if state.proxyDialogError = state.proxyEditor.validate(state); state.proxyDialogError != "" {
		return
	}
	if state.proxyEditor.editing {
		for index := range state.proxies {
			if state.proxies[index].ID != state.proxyEditor.routeID {
				continue
			}
			route := &state.proxies[index]
			route.TargetID = state.proxyEditor.targetID
			route.JumpID = state.proxyEditor.jumpID
			if state.proxyEditor.viaShell {
				route.ViaShell, route.Relay = true, state.proxyEditor.relayCommand()
			} else {
				route.ViaShell, route.Relay = false, ""
			}
			route.RelayUnconfirmed = false
			state.sshSyncMark()
			state.refreshProxies()
			state.status = state.messages.ProxyUpdated + route.label
			state.closeProxyDialog()
			state.save()
			return
		}
		// The route this dialog was opened on is gone: saving must not quietly
		// become a second copy of it under a new number.
		state.proxyDialogError = state.messages.ErrProxyEditMissing
		return
	}
	route := proxyRecord{ID: state.nextProxyID, TargetID: state.proxyEditor.targetID, JumpID: state.proxyEditor.jumpID}
	if state.proxyEditor.viaShell {
		route.ViaShell, route.Relay = true, state.proxyEditor.relayCommand()
	}
	state.nextProxyID++
	state.proxies = append(state.proxies, route)
	state.selectedProxyID = route.ID
	state.sshSyncMark()
	state.refreshProxies()
	state.status = state.messages.ProxyAdded + state.proxies[len(state.proxies)-1].label
	state.closeProxyDialog()
	state.save()
}

func (state *State) closeProxyDialog() {
	returnToHostForm := state.proxyEditor.fromHostForm
	state.proxyDialogError = ""
	state.proxyEditor = proxyEditor{}
	if returnToHostForm {
		state.modal = modalNewHost
		return
	}
	state.modal = modalNone
}

func (state *State) clickProxies(id gfx.ID) {
	if state.activeSection != sectionProxies {
		return
	}
	if state.modal == modalProxyBatchDeleteConfirm {
		switch id {
		case hitProxyBatchDeleteConfirmSubmit:
			state.batchDeleteCheckedProxies()
		case hitProxyBatchDeleteConfirmClose, hitProxyBatchDeleteConfirmCancel:
			state.modal = modalNone
		}
		return
	}

	if state.modal != modalNone {
		return
	}

	switch {
	case id == hitProxyAdd:
		state.openProxyDialog()
	case id == hitProxyBatchAdd:
		state.openProxyBatchAssociate(state.selectedBastionJumpID)
	case id == hitProxyEdit:
		state.openEditProxy()
	case id == hitProxyStartStop:
		state.toggleSelectedProxy()
	case id == hitProxyRemove:
		state.removeSelectedProxy()
	case id == hitProxyCheckAll:
		state.toggleProxyCheckAll()
	case id == hitProxyBatchDelete:
		state.openProxyBatchDeleteConfirm()
	case id == hitProxyBatchStartAll:
		state.batchToggleCheckedProxies(false)
	case id == hitProxyBatchStopAll:
		state.batchToggleCheckedProxies(true)
	case id == hitProxyBatchToggleAll:
		if hub, ok := state.selectedBastionHub(); ok {
			state.toggleBastionHub(hub.JumpHost.ID)
		}
	case id == hitProxyBatchRemove:
		if hub, ok := state.selectedBastionHub(); ok {
			targets := make([]uint32, 0, len(hub.Targets))
			for _, host := range hub.Targets {
				targets = append(targets, host.ID)
			}
			state.batchRemoveProxiesForTargets(targets)
		}
	case id == hitProxyBatchClearSel:
		state.clearProxyChecked()
	case id.Scope() == hitProxyRowList:
		if index, ok := id.In(hitProxyRowList); ok {
			if route, found := state.visibleProxyAt(index); found {
				state.selectProxy(route.ID)
			}
		}
	case id.Scope() == hitProxyRowCheckList:
		if index, ok := id.In(hitProxyRowCheckList); ok {
			state.toggleProxyCheck(uint32(index))
		}
	case id.Scope() == hitProxyRowSwitchList:
		if index, ok := id.In(hitProxyRowSwitchList); ok {
			state.toggleProxyByID(uint32(index))
		}
	case id.Scope() == hitProxyRowEditList:
		if index, ok := id.In(hitProxyRowEditList); ok {
			state.openEditProxyID(uint32(index))
		}
	case id.Scope() == hitProxyRowDeleteList:
		if index, ok := id.In(hitProxyRowDeleteList); ok {
			state.openProxyDeleteConfirm(uint32(index), false)
		}
	case id.Scope() == hitProxyHubTabList:
		if index, ok := id.In(hitProxyHubTabList); ok {
			hubs := state.bastionHubList()
			if index == 0 {
				state.selectedBastionJumpID = 0
			} else if index-1 < len(hubs) {
				state.selectedBastionJumpID = hubs[index-1].JumpHost.ID
			}
			state.rebuildProxyFilter()
			if view := &state.sectionBodies.proxies; view.listScroll != nil {
				view.listScroll.ScrollTo(0)
			}
			state.proxyList.Select(-1)
			if state.visibleProxyCount() > 0 {
				if first, found := state.visibleProxyAt(0); found {
					state.selectedProxyID = first.ID
				}
			}
		}
	}
}

// selectProxy makes a route the selected one. The table calls it from the paint
// that delivers the click on its row.
func (state *State) selectProxy(id uint32) {
	if route, ok := state.proxyByID(id); ok {
		state.selectedProxyID = id
		state.status = state.messages.ProxySelected + state.proxyLabel(route)
	}
}

func (state *State) removeSelectedProxy() {
	if state.selectedProxyID != 0 {
		state.removeProxyByID(state.selectedProxyID)
	}
}

// removeProxyByID 删除指定跳板路由
func (state *State) removeProxyByID(routeID uint32) {
	for index := range state.proxies {
		if state.proxies[index].ID != routeID {
			continue
		}
		removed := state.proxies[index]
		state.proxies = slices.Delete(state.proxies, index, index+1)
		if state.proxyChecked != nil {
			delete(state.proxyChecked, routeID)
		}
		if state.selectedProxyID == routeID {
			state.selectedProxyID = 0
			if len(state.proxies) > 0 {
				state.selectedProxyID = state.proxies[min(index, len(state.proxies)-1)].ID
			}
		}
		state.sshSyncMark()
		state.refreshProxies()
		state.status = state.messages.ProxyRemoved + state.proxyLabel(removed)
		state.save()
		return
	}
}

// removeProxyRoutesUsingHosts deletes every jump route with one of the hosts at
// either end and reports how many went. Deleting a host removes the routes that
// join it to another host; the caller saves the result with the deletion.
func (state *State) removeProxyRoutesUsingHosts(ids []uint32) int {
	if len(ids) == 0 || len(state.proxies) == 0 {
		return 0
	}
	kept := state.proxies[:0]
	removed := 0
	for _, route := range state.proxies {
		if !containsHostID(ids, route.TargetID) && !containsHostID(ids, route.JumpID) {
			kept = append(kept, route)
			continue
		}
		removed++
		if state.selectedProxyID == route.ID {
			state.selectedProxyID = 0
		}
		if state.proxyChecked != nil {
			delete(state.proxyChecked, route.ID)
		}
	}
	if removed == 0 {
		return 0
	}
	clear(state.proxies[len(kept):])
	state.proxies = kept
	if state.selectedProxyID == 0 && len(state.proxies) > 0 {
		state.selectedProxyID = state.proxies[0].ID
	}
	state.sshSyncMark()
	state.refreshProxies()
	return removed
}

// toggleProxyByID 就地启停指定跳板路由
func (state *State) toggleProxyByID(routeID uint32) {
	for index := range state.proxies {
		route := &state.proxies[index]
		if route.ID != routeID {
			continue
		}
		if route.RelayUnconfirmed {
			target, _ := state.hostByID(route.TargetID)
			state.status = state.relayApprovalError(target.Label).Error()
			return
		}
		route.Stopped = !route.Stopped
		state.refreshProxies()
		state.status = state.messages.ProxyStartedStatus + route.label
		if route.Stopped {
			state.status = state.messages.ProxyStoppedStatus + route.label
		}
		state.save()
		return
	}
}

func (state *State) toggleSelectedProxy() {
	if state.selectedProxyID != 0 {
		state.toggleProxyByID(state.selectedProxyID)
	}
}

// openProxyDeleteConfirm 打开单条路由删除确认弹窗
func (state *State) openProxyDeleteConfirm(routeID uint32, fromHostForm bool) {
	if _, ok := state.proxyByID(routeID); !ok {
		return
	}
	state.proxyPendingDeleteID = routeID
	state.proxyDeleteFromForm = fromHostForm
	state.modal = modalProxyDeleteConfirm
}

func (state *State) clickProxyDeleteConfirm(id gfx.ID) {
	switch id {
	case hitProxyDeleteConfirmSubmit:
		state.removeProxyByID(state.proxyPendingDeleteID)
		state.closeProxyDeleteConfirm(true)
	case hitProxyDeleteConfirmClose, hitProxyDeleteConfirmCancel:
		state.closeProxyDeleteConfirm(false)
	}
}

func (state *State) closeProxyDeleteConfirm(removed bool) {
	fromHostForm := state.proxyDeleteFromForm
	state.proxyPendingDeleteID = 0
	state.proxyDeleteFromForm = false
	state.modal = modalNone
	if fromHostForm {
		if removed {
			state.closeProxyDialog()
		} else {
			state.modal = modalNewProxy
		}
	}
}

// openProxyBatchDeleteConfirm 打开批量删除确认弹窗
func (state *State) openProxyBatchDeleteConfirm() {
	if state.proxyCheckedCount() == 0 {
		return
	}
	state.modal = modalProxyBatchDeleteConfirm
}

// batchDeleteCheckedProxies 批量删除所有已勾选的跳板路由
func (state *State) batchDeleteCheckedProxies() int {
	if len(state.proxyChecked) == 0 {
		state.modal = modalNone
		return 0
	}
	var remaining []proxyRecord
	deleted := 0
	for _, route := range state.proxies {
		if state.proxyChecked[route.ID] {
			deleted++
			if state.selectedProxyID == route.ID {
				state.selectedProxyID = 0
			}
			continue
		}
		remaining = append(remaining, route)
	}
	if deleted > 0 {
		state.proxies = remaining
		clear(state.proxyChecked)
		if len(state.proxies) > 0 && state.selectedProxyID == 0 {
			state.selectedProxyID = state.proxies[0].ID
		}
		state.sshSyncMark()
		state.refreshProxies()
		state.status = fmt.Sprintf(state.messages.ProxyBatchUnboundCountFmt, deleted)
		state.save()
	}
	state.modal = modalNone
	return deleted
}

// batchToggleCheckedProxies 批量启动/停止已勾选的跳板路由
func (state *State) batchToggleCheckedProxies(stopped bool) {
	if len(state.proxyChecked) == 0 {
		return
	}
	changed := 0
	for index := range state.proxies {
		route := &state.proxies[index]
		if state.proxyChecked[route.ID] && !route.RelayUnconfirmed && route.Stopped != stopped {
			route.Stopped = stopped
			changed++
		}
	}
	if changed > 0 {
		state.refreshProxies()
		state.save()
	}
}

// toggleProxyCheck 切换单行勾选状态
func (state *State) toggleProxyCheck(routeID uint32) {
	if state.proxyChecked == nil {
		state.proxyChecked = make(map[uint32]bool)
	}
	if state.proxyChecked[routeID] {
		delete(state.proxyChecked, routeID)
	} else {
		state.proxyChecked[routeID] = true
	}
}

// clearProxyChecked 清空所有勾选
func (state *State) clearProxyChecked() {
	if state.proxyChecked != nil {
		clear(state.proxyChecked)
	}
}

// proxyCheckedCount 返回当前已勾选的数量
func (state *State) proxyCheckedCount() int {
	return len(state.proxyChecked)
}

// proxyVisibleStats 统计当前中枢过滤视图下的路由总数与已勾选数（零堆内存分配）
func (state *State) proxyVisibleStats() (total int, checked int) {
	for _, r := range state.proxies {
		if state.selectedBastionJumpID != 0 && r.JumpID != state.selectedBastionJumpID {
			continue
		}
		total++
		if state.proxyChecked != nil && state.proxyChecked[r.ID] {
			checked++
		}
	}
	return total, checked
}

// toggleProxyCheckAll 切换当前可见视图全选/反选（零堆内存分配）
func (state *State) toggleProxyCheckAll() {
	if state.proxyChecked == nil {
		state.proxyChecked = make(map[uint32]bool)
	}
	total, checked := state.proxyVisibleStats()
	if total == 0 {
		return
	}
	allChecked := total == checked
	for _, r := range state.proxies {
		if state.selectedBastionJumpID != 0 && r.JumpID != state.selectedBastionJumpID {
			continue
		}
		if allChecked {
			delete(state.proxyChecked, r.ID)
		} else {
			state.proxyChecked[r.ID] = true
		}
	}
}

func (state *State) proxyByID(id uint32) (proxyRecord, bool) {
	for _, route := range state.proxies {
		if route.ID == id {
			return route, true
		}
	}
	return proxyRecord{}, false
}

func (state *State) proxyLabel(route proxyRecord) string {
	return route.label
}

func (state *State) refreshProxy(route *proxyRecord, routeIndex map[uint32]int) {
	target, targetOK := state.hostByID(route.TargetID)
	jump, jumpOK := state.hostByID(route.JumpID)
	if !targetOK || !jumpOK {
		route.label = ""
		route.cells = [4]string{}
		route.hops = nil
		return
	}
	chain, valid := state.proxyChainIndexed(target, false, routeIndex)
	if !valid || len(chain) == 0 {
		route.label = ""
		route.cells = [4]string{}
		route.hops = nil
		return
	}
	var labels strings.Builder
	var targets strings.Builder
	var hops []proxyHop
	for index := len(chain) - 1; index >= 0; index-- {
		hop := chain[index]
		labels.WriteString(hop.Label)
		labels.WriteString(" → ")
		targets.WriteString(hop.target)
		targets.WriteString(" → ")
		addr := hop.target
		if addr == "" {
			addr = hop.Address
		}
		hops = append(hops, proxyHop{ID: hop.ID, Label: hop.Label, Address: addr})
	}
	labels.WriteString(target.Label)
	targets.WriteString(target.target)
	targetAddr := target.target
	if targetAddr == "" {
		targetAddr = target.Address
	}
	hops = append(hops, proxyHop{ID: target.ID, Label: target.Label, Address: targetAddr})
	route.hops = hops
	status := state.messages.ProxyRunning
	switch {
	case route.RelayUnconfirmed:
		status = state.messages.ProxyRelayPendingApproval
	case route.Stopped:
		status = state.messages.ProxyStopped
	}
	route.label = labels.String()
	jumpCell := jump.Label
	if route.ViaShell {
		jumpCell += " (" + state.messages.ProxyViaShellTag + ")"
	}
	route.cells = [4]string{target.Label, jumpCell, status, targets.String()}
}

func (state *State) refreshProxies() {
	// The routes changed, so what the open dialog's target picker must not offer
	// is new: let its next paint build the set again.
	state.proxyEditor.takenTargets = nil
	routeIndex := state.proxyRouteIndexByTarget()
	for index := range state.proxies {
		state.refreshProxy(&state.proxies[index], routeIndex)
	}
	state.refreshProxyCount()
	state.refreshBastionHubs()
	resetHub := false
	if state.selectedBastionJumpID != 0 {
		found := false
		for _, hub := range state.bastionHubList() {
			if hub.JumpHost.ID == state.selectedBastionJumpID {
				found = true
				break
			}
		}
		if !found {
			// The selected hub lost its last route: show all routes again
			// rather than leave the table filtered to nothing.
			state.selectedBastionJumpID = 0
			state.proxyList.Select(-1)
			resetHub = true
		}
	}
	state.rebuildProxyFilter()
	if resetHub {
		state.selectedProxyID = 0
		if state.visibleProxyCount() > 0 {
			if first, ok := state.visibleProxyAt(0); ok {
				state.selectedProxyID = first.ID
			}
		}
	}
}

func (state *State) refreshProxyCount() {
	state.proxyCountText = fmt.Sprintf(state.messages.ProxyCountFmt, len(state.proxies))
}

// bastionHub 代表一个跳板机中枢及其管辖的路由与目标设备集合
type bastionHub struct {
	JumpHost  Host
	Routes    []proxyRecord
	Targets   []Host
	Active    int
	Total     int
	ChipLabel string
	// CountLabel is the total as the segmented tab's badge shows it. It is
	// formatted when the hub is rebuilt, so painting formats nothing.
	CountLabel string
}

func (state *State) refreshBastionHubs() {
	state.bastionAllChipText = fmt.Sprintf("%s (%d)", state.messages.HostFilterAll, len(state.proxies))
	state.bastionAllCountText = strconv.Itoa(len(state.proxies))
	if len(state.proxies) == 0 {
		state.bastionHubs = nil
		return
	}
	jumpMap := make(map[uint32]*bastionHub)
	var orderedJumps []uint32

	for _, route := range state.proxies {
		hub, exists := jumpMap[route.JumpID]
		if !exists {
			jumpHost, ok := state.hostByID(route.JumpID)
			if !ok {
				continue
			}
			hub = &bastionHub{JumpHost: jumpHost}
			jumpMap[route.JumpID] = hub
			orderedJumps = append(orderedJumps, route.JumpID)
		}
		targetHost, ok := state.hostByID(route.TargetID)
		if !ok {
			continue
		}
		hub.Routes = append(hub.Routes, route)
		hub.Targets = append(hub.Targets, targetHost)
		hub.Total++
		if !route.Stopped && !route.RelayUnconfirmed {
			hub.Active++
		}
	}

	result := make([]bastionHub, 0, len(orderedJumps))
	for _, jid := range orderedJumps {
		hub := *jumpMap[jid]
		hub.ChipLabel = fmt.Sprintf("%s (%d)", hub.JumpHost.Label, hub.Total)
		hub.CountLabel = strconv.Itoa(hub.Total)
		result = append(result, hub)
	}
	state.bastionHubs = result
}

// bastionHubList 返回已缓存的跳板机中枢集合，保证渲染过程零分配
func (state *State) bastionHubList() []bastionHub {
	return state.bastionHubs
}

// selectedBastionHub 获取当前选中的跳板机中枢，若未指定或失效则返回 false（无副作用）
func (state *State) selectedBastionHub() (bastionHub, bool) {
	hubs := state.bastionHubs
	if len(hubs) == 0 {
		return bastionHub{}, false
	}
	if state.selectedBastionJumpID != 0 {
		for _, hub := range hubs {
			if hub.JumpHost.ID == state.selectedBastionJumpID {
				return hub, true
			}
		}
	}
	return bastionHub{}, false
}

// batchAssociateProxies 批量将多台目标设备关联至指定跳板机
func (state *State) batchAssociateProxies(jumpID uint32, targetIDs []uint32, overwrite bool, viaShell bool, relay string) (added int, updated int) {
	jumpHost, ok := state.hostByID(jumpID)
	if !ok || !jumpHost.isSSH() {
		return 0, 0
	}

	routeIndex := state.proxyRouteIndexByTarget()
	ancestors, jumpChainBroken := state.proxyJumpAncestors(jumpID, routeIndex)

	for _, targetID := range targetIDs {
		if targetID == jumpID {
			continue
		}
		targetHost, ok := state.hostByID(targetID)
		if !ok || !targetHost.isRouteTarget() {
			continue
		}

		// 环路检查
		if jumpChainBroken || ancestors[targetID] {
			continue
		}

		// 检查目标是否已有路由
		if existingIdx, hasExisting := routeIndex[targetID]; hasExisting {
			if !overwrite {
				continue
			}
			// 覆盖现有路由时仅更新跳板机，保留原有的 ViaShell 与 Relay 配置，避免静默清空造成断连
			state.proxies[existingIdx].JumpID = jumpID
			updated++
		} else {
			// 新增跳板路由
			route := proxyRecord{
				ID:       state.nextProxyID,
				TargetID: targetID,
				JumpID:   jumpID,
				ViaShell: viaShell,
				Relay:    relay,
			}
			state.nextProxyID++
			routeIndex[targetID] = len(state.proxies)
			state.proxies = append(state.proxies, route)
			added++
		}
	}

	if added > 0 || updated > 0 {
		if state.selectedBastionJumpID != 0 {
			state.selectedBastionJumpID = jumpID
		}
		state.sshSyncMark()
		state.refreshProxies()
		state.status = fmt.Sprintf(state.messages.ProxyBatchAssociatedCountFmt, added+updated, jumpHost.Label)
		state.save()
	}
	return added, updated
}

// batchRemoveProxiesForTargets 批量移除指定目标设备的跳板路由
func (state *State) batchRemoveProxiesForTargets(targetIDs []uint32) int {
	if len(targetIDs) == 0 {
		return 0
	}
	targets := make(map[uint32]bool, len(targetIDs))
	for _, id := range targetIDs {
		targets[id] = true
	}

	kept := state.proxies[:0]
	removed := 0
	for _, route := range state.proxies {
		if targets[route.TargetID] {
			removed++
			continue
		}
		kept = append(kept, route)
	}
	if removed > 0 {
		state.proxies = kept
		state.selectedProxyID = 0
		if len(state.proxies) > 0 {
			state.selectedProxyID = state.proxies[0].ID
		}
		state.sshSyncMark()
		state.refreshProxies()
		state.status = fmt.Sprintf(state.messages.ProxyBatchUnboundCountFmt, removed)
		state.save()
	}
	return removed
}

// toggleBastionHub 批量切换某个跳板机下所有路由的生效/暂停状态
func (state *State) toggleBastionHub(jumpID uint32) {
	hub, found := func() (bastionHub, bool) {
		for _, h := range state.bastionHubList() {
			if h.JumpHost.ID == jumpID {
				return h, true
			}
		}
		return bastionHub{}, false
	}()
	if !found || len(hub.Routes) == 0 {
		return
	}

	// 若当前有任何运行中的，则全部暂停；否则全部恢复运行
	newStopped := hub.Active > 0

	for i := range state.proxies {
		if state.proxies[i].JumpID == jumpID && !state.proxies[i].RelayUnconfirmed {
			state.proxies[i].Stopped = newStopped
		}
	}
	state.refreshProxies()
	state.save()
}
