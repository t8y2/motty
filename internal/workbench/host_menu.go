package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// hostMenuHits is the place of the controls this file paints.
var hostMenuHits = tree.Feature("host-menu")

// The host menu's hit identities, beside the tab menu's.
var (
	hitHostMenuDismiss      = tree.ID(hostMenuHits, "host-menu-dismiss")
	hitHostMenuConnect      = tree.ID(hostMenuHits, "host-menu-connect")
	hitHostMenuSFTP         = tree.ID(hostMenuHits, "host-menu-sftp")
	hitHostMenuMirror       = tree.ID(hostMenuHits, "host-menu-mirror")
	hitHostMenuWake         = tree.ID(hostMenuHits, "host-menu-wake")
	hitHostMenuAddress      = tree.ID(hostMenuHits, "host-menu-copy-address")
	hitHostMenuName         = tree.ID(hostMenuHits, "host-menu-copy-name")
	hitHostMenuCopySSH      = tree.ID(hostMenuHits, "host-menu-copy-ssh")
	hitHostMenuCopyInfo     = tree.ID(hostMenuHits, "host-menu-copy-info")
	hitHostMenuCopyPassword = tree.ID(hostMenuHits, "host-menu-copy-password")
	hitHostMenuEdit         = tree.ID(hostMenuHits, "host-menu-edit")
	hitHostMenuCopy         = tree.ID(hostMenuHits, "host-menu-copy")
	hitHostMenuCopyTo       = tree.ID(hostMenuHits, "host-menu-copy-to")
	hitHostMenuCopyEdit     = tree.ID(hostMenuHits, "host-menu-copy-edit")
	hitHostMenuPaste        = tree.ID(hostMenuHits, "host-menu-paste")
	hitHostMenuMove         = tree.ID(hostMenuHits, "host-menu-move")
	hitHostMenuSetJump      = tree.ID(hostMenuHits, "host-menu-set-jump")
	hitHostMenuAddDashboard = tree.ID(hostMenuHits, "host-menu-add-dashboard")
	hitHostMenuDelete       = tree.ID(hostMenuHits, "host-menu-delete")
)

// hostMenu is the right-click menu of a host, in the list or the cards: which
// host, and where it was asked for. Closed, it costs nothing.
type hostMenu struct {
	open       bool
	host       uint32
	checked    bool
	newTab     bool
	at         gfx.Point
	panelBatch bool
}

// groupMenuAnchor is where the Move group picker opens: under the button of the
// action row over the list, or at the point a host's own menu was opened at,
// where the picker takes that menu's place.
type groupMenuAnchor struct {
	button gfx.Rect  // the action row's button
	point  gfx.Point // the point of the host menu that handed over
	menu   bool      // that menu asked, so the point counts, not the button
}

// openHostOn is called while painting a host row: when this paint is the event
// pass of a double click on it, the host is connected. Consuming the press keeps
// its release from clicking whatever the new page put under the pointer.
func (state *State) openHostOn(canvas *gfx.Canvas, id gfx.ID, host Host) {
	event, ok := canvas.PointerOn(id)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary || event.ClickCount != 2 || state.modal != modalNone || state.activeSection != sectionHosts {
		return
	}
	state.selectedHostID = host.ID
	state.openHostSession(host)
	canvas.Consume()
}

// openHostMenuOn is called while painting a host row: when this paint is the event
// pass of a secondary press on that row it opens the host's menu there — in the
// host list, or on the new tab page, whose rows hand it their host too. A right
// click never checks a host: an unchecked host is the menu's temporary target,
// while a checked host keeps the checked set as the target of group actions.
func (state *State) openHostMenuOn(canvas *gfx.Canvas, id gfx.ID, host Host) {
	event, ok := canvas.PointerOn(id)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone {
		return
	}
	state.selectedHostID = host.ID
	state.hostBlankMenu.open = false
	state.hostMenu = hostMenu{open: true, host: host.ID, checked: state.hostSelected(host.ID), newTab: id.Scope() == hitNewTabHostList, at: gfx.Point{X: event.X, Y: event.Y}}
	canvas.Consume()
}

// hostRowEvents is what a host row does with the pointer events aimed at it.
func (state *State) hostRowEvents(canvas *gfx.Canvas, id gfx.ID, host Host) {
	if state.hostSort.enabled {
		return
	}
	state.openHostMenuOn(canvas, id, host)
	state.openHostOn(canvas, id, host)
}

// declareHostMenu declares the host's menu while it is open.
func (state *State) declareHostMenu() {
	if !state.hostMenu.open {
		return
	}
	if state.hostMenu.panelBatch {
		if state.modal != modalNone || !state.hostsPanelVisible() || len(state.hostsPanel.batch.ids) == 0 {
			state.hostMenu.open = false
			return
		}
		state.declareHostsPanelActions()
		return
	}
	host, ok := state.hostByID(state.hostMenu.host)
	if !ok || state.modal != modalNone {
		state.hostMenu.open = false
		return
	}
	messages := state.messages
	several := state.hostMenu.checked && len(state.hostSelections) > 1
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	live, busy := state.rdpHostMenuSessions(host)
	connectLabel := messages.Connect
	if host.isWeb() {
		connectLabel = messages.OpenLink
	} else if host.Protocol.filesOnly() {
		connectLabel = messages.SFTPWindow.Open
		busy = !state.sftpManagersAvailable()
	}
	rows.add(components.ContextMenuItem{ID: hitHostMenuConnect, Label: connectLabel, Icon: icon(iconPlug), Disabled: several || busy})
	if host.Protocol == protocolRDP {
		state.addRDPDisconnectRow(&rows, live, several)
	}
	if host.isSSH() && !host.bootTerminal() {
		rows.add(components.ContextMenuItem{ID: hitHostMenuSFTP, Label: messages.SFTPWindow.Open, Icon: icon(iconSFTPTransfer), Disabled: several || !state.sftpManagersAvailable()})
	}
	if host.Protocol == protocolADB {
		rows.add(components.ContextMenuItem{ID: hitHostMenuMirror, Label: messages.Tools.ADBMirror, Icon: icon(iconDesktop), Disabled: several})
	}
	if waking := state.hostMenuWakeHosts(host); len(waking) > 0 {
		rows.add(components.ContextMenuItem{ID: hitHostMenuWake, Label: messages.WakeHost, Icon: icon(iconSun)})
	}
	rows.separate()
	address, addressLabel := connectionAddressAndPort(host), messages.CopyAddressAndPort
	if host.Protocol == protocolADB {
		addressLabel = messages.Tools.CopyADBSerial
	}
	if host.isWeb() {
		addressLabel = messages.CopyWebAddress
	}
	rows.add(components.ContextMenuItem{ID: hitHostMenuAddress, Label: addressLabel, Icon: icon(iconCopy), Disabled: several || address == ""})
	rows.add(components.ContextMenuItem{ID: hitHostMenuName, Label: messages.CopyConnectionName, Icon: icon(iconCopy), Disabled: several || host.Label == ""})
	if state.hostMenu.newTab && host.isSSH() {
		rows.add(components.ContextMenuItem{ID: hitHostMenuCopySSH, Label: messages.CopySSHConnectionInfo, Icon: icon(iconCopy), Disabled: several || address == ""})
	}
	if state.hostSupportsPasswordCopy(host) {
		rows.add(components.ContextMenuItem{ID: hitHostMenuCopyInfo, Label: messages.CopyConnectionInfoWithPassword, Icon: icon(iconKey), Disabled: several})
		rows.add(components.ContextMenuItem{ID: hitHostMenuCopyPassword, Label: messages.CopyPassword, Icon: icon(iconKey), Disabled: several})
	}
	rows.add(components.ContextMenuItem{ID: hitHostMenuCopy, Label: messages.CopyHost, Icon: icon(iconCopy)})
	rows.add(components.ContextMenuItem{ID: hitHostMenuPaste, Label: messages.PasteHost, Icon: icon(iconPaste), Disabled: len(state.hostClipboard) == 0})
	rows.add(components.ContextMenuItem{ID: hitHostMenuCopyTo, Label: messages.CopyHostTo, Icon: icon(iconFolderOpen)})
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitHostMenuEdit, Label: messages.EditHost, Icon: icon(iconPencil), Disabled: several})
	rows.add(components.ContextMenuItem{ID: hitHostMenuCopyEdit, Label: messages.CopyHostAndEdit, Icon: icon(iconPencil), Disabled: several})
	if host.Protocol != protocolADB {
		rows.add(components.ContextMenuItem{ID: hitHostMenuSetJump, Label: messages.HostMenuSetJump, Icon: icon(iconGlobe)})
	}
	rows.add(components.ContextMenuItem{ID: hitHostMenuMove, Label: messages.MoveHostGroup, Icon: icon(iconFolderOpen)})
	rows.add(components.ContextMenuItem{ID: hitHostMenuAddDashboard, Label: messages.Dashboard.AddHosts, Icon: icon(iconGauge), Disabled: !dashboardHostEligible(host)})
	rows.add(components.ContextMenuItem{ID: hitHostMenuDelete, Label: messages.DeleteHost, Icon: icon(iconTrash), Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(&state.hostMenu.open, state.hostMenu.at, hitHostMenuDismiss, &rows, state.chooseHostMenu)
}

// chooseHostMenu runs a choice of the menu, which closed with it.
func (state *State) chooseHostMenu(id gfx.ID) {
	host, ok := state.hostByID(state.hostMenu.host)
	if !ok {
		return
	}
	if (id == hitHostMenuConnect || id == hitHostMenuDisconnect) && state.hostMenu.checked && len(state.hostSelections) > 1 {
		return
	}
	switch id {
	case hitHostMenuConnect:
		if _, busy := state.rdpHostMenuSessions(host); busy {
			return
		}
		state.selectedHostID = host.ID
		if state.hostMenu.newTab {
			state.pendingWorkspace = state.deck.ActiveWorkspace()
			state.pendingPane = state.deck.ActivePane(state.pendingWorkspace)
			state.newHostSession(host)
		} else {
			state.openHostSession(host)
		}
	case hitHostMenuDisconnect:
		if live, _ := state.rdpHostMenuSessions(host); len(live) == 1 {
			state.confirmRDPMenuTarget(live[0])
		}
	case hitHostMenuSFTP:
		state.openHostSFTPWindow(host)
	case hitHostMenuMirror:
		state.launchADBMirror(host)
	case hitHostMenuWake:
		state.wakeHosts(state.hostMenuWakeHosts(host))
	case hitHostMenuAddress:
		state.copyConnectionText(connectionAddressAndPort(host))
	case hitHostMenuName:
		state.copyConnectionText(host.Label)
	case hitHostMenuCopySSH:
		if state.hostMenu.newTab && host.isSSH() && host.Address != "" && host.Port != 0 {
			destination := host.Address
			if login := state.login(host); login != "" {
				destination = login + "@" + destination
			}
			state.copyConnectionText(shellWord(destination) + " -p " + strconv.Itoa(int(host.Port)))
		}
	case hitHostMenuCopyInfo:
		if state.hostSupportsPasswordCopy(host) {
			state.askCopyCredentialConfirm(host, credentialCopyInfo)
		}
	case hitHostMenuCopyPassword:
		if state.hostSupportsPasswordCopy(host) {
			state.askCopyCredentialConfirm(host, credentialCopyPassword)
		}
	case hitHostMenuEdit:
		state.openEditHostID(host.ID)
	case hitHostMenuCopy:
		state.captureHostMenuActionIDs(host.ID)
		state.copyHostsToClipboard(state.hostActionIDs)
	case hitHostMenuPaste:
		state.pasteHostsInto(strings.TrimSpace(host.Group))
	case hitHostMenuCopyTo:
		state.captureHostMenuActionIDs(host.ID)
		state.groupMenu = groupMenuAnchor{point: state.hostMenu.at, menu: true}
		state.openCopyHostGroupMenu()
	case hitHostMenuCopyEdit:
		state.openCopyHostID(host.ID)
	case hitHostMenuMove:
		state.captureHostMenuActionIDs(host.ID)
		// The picker replaces this menu in place: it opens where the menu did,
		// not under the action row the host list may not even be showing.
		state.groupMenu = groupMenuAnchor{point: state.hostMenu.at, menu: true}
		state.openMoveHostGroupMenu()
	case hitHostMenuSetJump:
		state.captureHostMenuActionIDs(host.ID)
		targets := slices.Clone(state.hostActionIDs)
		state.openProxyBatchAssignForSelectedHosts(targets)
	case hitHostMenuAddDashboard:
		ids := slices.Clone(state.hostSelections)
		if !slices.Contains(ids, host.ID) {
			ids = append(ids, host.ID)
		}
		var hosts []string
		for _, id := range ids {
			if h, ok := state.hostByID(id); ok && dashboardHostEligible(h) {
				hosts = append(hosts, h.CatalogID)
			}
		}
		if len(hosts) == 0 {
			return
		}
		d := &state.dashboard
		if len(d.panels) == 0 {
			state.newDashboardFromHosts(hosts)
		} else {
			d.addHosts = hosts
			d.addAnchor = gfx.Rect{X: state.hostMenu.at.X, Y: state.hostMenu.at.Y}
			state.modal = modalDashboardAdd
		}
	case hitHostMenuDelete:
		state.captureHostMenuActionIDs(host.ID)
		state.openDeleteCapturedHosts()
	}
}

func (state *State) captureHostMenuActionIDs(hostID uint32) {
	if state.hostMenu.checked {
		state.captureHostActionIDs()
		return
	}
	state.hostActionIDs = state.hostActionIDs[:0]
	if _, ok := state.hostByID(hostID); ok {
		state.hostActionIDs = append(state.hostActionIDs, hostID)
	}
}
