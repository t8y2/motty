package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
	layoutcore "motty/internal/workspace"
)

// tabMenuHits is the place of the controls this file paints.
var tabMenuHits = tree.Feature("tab-menu")

// The tab menu's hit identities: a block of their own, beside the terminal menu's.
var (
	hitTabMenuDismiss       = tree.ID(tabMenuHits, "tab-menu-dismiss")
	hitTabMenuClose         = tree.ID(tabMenuHits, "tab-menu-close")
	hitReopenLocalTab       = tree.ID(tabMenuHits, "reopen-local-tab")
	hitTabMenuCloseOthers   = tree.ID(tabMenuHits, "tab-menu-close-others")
	hitTabMenuCloseRight    = tree.ID(tabMenuHits, "tab-menu-close-right")
	hitTabMenuDuplicate     = tree.ID(tabMenuHits, "tab-menu-duplicate")
	hitTabMenuBrowserOpen   = tree.ID(tabMenuHits, "tab-menu-open-ssh-browser")
	hitTabMenuBrowserClose  = tree.ID(tabMenuHits, "tab-menu-close-ssh-browser")
	hitTabMenuEditHost      = tree.ID(tabMenuHits, "tab-menu-edit-host")
	hitTabMenuSaveHost      = tree.ID(tabMenuHits, "tab-menu-save-host")
	hitTabMenuNewWindow     = tree.ID(tabMenuHits, "tab-menu-new-window")
	hitTabMenuLocateHost    = tree.ID(tabMenuHits, "tab-menu-locate-host")
	hitTabMenuCopyHost      = tree.ID(tabMenuHits, "tab-menu-copy-host")
	hitTabMenuCopyAddress   = tree.ID(tabMenuHits, "tab-menu-copy-address")
	hitTabMenuCopyName      = tree.ID(tabMenuHits, "tab-menu-copy-name")
	hitTabMenuCopySessionID = tree.ID(tabMenuHits, "tab-menu-copy-session-id")
	hitTabMenuCopyInfo      = tree.ID(tabMenuHits, "tab-menu-copy-info")
	hitTabMenuCopyPassword  = tree.ID(tabMenuHits, "tab-menu-copy-password")
	hitTabMenuReconnect     = tree.ID(tabMenuHits, "tab-menu-reconnect")
	hitTabMenuRestart       = tree.ID(tabMenuHits, "tab-menu-restart")
	hitTabMenuDisconnect    = tree.ID(tabMenuHits, "tab-menu-disconnect")
	hitTabMenuReconnectAll  = tree.ID(tabMenuHits, "tab-menu-reconnect-all")
	hitTabMenuDisconnectAll = tree.ID(tabMenuHits, "tab-menu-disconnect-all")
	hitTabMenuRename        = tree.ID(tabMenuHits, "tab-menu-rename")
	hitTabMenuLock          = tree.ID(tabMenuHits, "tab-menu-lock")
	hitTabMenuSaveWorkspace = tree.ID(tabMenuHits, "tab-menu-save-workspace")
)

var hitTabMenuDuplicateTerminal = tree.ID(tabMenuHits, "tab-menu-duplicate-terminal")

// duplicateTabLabel names the regular tab copy action.
func (state *State) duplicateTabLabel() string {
	return state.messages.MenuDuplicateTabNewConnection
}

func (state *State) duplicateTerminalLabel() string {
	return state.messages.MenuDuplicateTerminalShared
}

// The desktop rows of the menu, below the tab's own: the controls a desktop
// page's bar holds, for a host that hid its bars — and reachable without them.
var (
	hitTabMenuFit        = tree.ID(tabMenuHits, "tab-menu-fit")
	hitTabMenuActual     = tree.ID(tabMenuHits, "tab-menu-actual")
	hitTabMenuCtrlAltDel = tree.ID(tabMenuHits, "tab-menu-ctrl-alt-del")
	hitTabMenuLogin      = tree.ID(tabMenuHits, "tab-menu-type-login-password")
	hitTabMenuReadOnly   = tree.ID(tabMenuHits, "tab-menu-read-only")
	hitTabMenuHideBars   = tree.ID(tabMenuHits, "tab-menu-hide-bars")
	hitTabMenuFullscreen = tree.ID(tabMenuHits, "tab-menu-fullscreen")
	hitTabMenuLatency    = tree.ID(tabMenuHits, "tab-menu-latency")
	hitTabMenuCapture    = tree.ID(tabMenuHits, "tab-menu-capture")
	hitTabMenuSecurity   = tree.ID(tabMenuHits, "tab-menu-security")
)

// The rename dialog's identities, after the menu's.
var (
	hitTabRenameClose  = tree.ID(tabMenuHits, "tab-rename-close")
	hitTabRenameCancel = tree.ID(tabMenuHits, "tab-rename-cancel")
	hitTabRenameSubmit = tree.ID(tabMenuHits, "tab-rename-submit")
	hitTabRenameField  = tree.ID(tabMenuHits, "tab-rename-field")
)

// The confirmation before closing several tabs at once.
var (
	hitTabsCloseDismiss = tree.ID(tabMenuHits, "tabs-close-dismiss")
	hitTabsCloseClose   = tree.ID(tabMenuHits, "tabs-close-close")
	hitTabsCloseCancel  = tree.ID(tabMenuHits, "tabs-close-cancel")
	hitTabsCloseConfirm = tree.ID(tabMenuHits, "tabs-close-confirm")
	hitTabsCloseQuiet   = tree.ID(tabMenuHits, "tabs-close-quiet")

	hitSettingsCloseConfirmToggle          = tree.ID(tabMenuHits, "settings-close-confirm")
	hitSettingsCloseWindowConfirmToggle    = tree.ID(tabMenuHits, "settings-close-window-confirm")
	hitSettingsCopyCredentialConfirmToggle = tree.ID(tabMenuHits, "settings-copy-credential-confirm")
)

// tabMenu is the right-click menu of a tab: which tab, and where it was asked for.
// Closed, it costs nothing.
type tabMenu struct {
	open      bool
	workspace layoutcore.WorkspaceID
	at        gfx.Point
}

// openTabMenuOn is called while painting a tab and its close button: when this
// paint is the event pass of a secondary press on either, it opens the tab's menu.
func (state *State) openTabMenuOn(canvas *gfx.Canvas, workspace layoutcore.WorkspaceID, tab, closeButton gfx.ID) {
	event, ok := canvas.PointerOn(tab)
	if !ok {
		event, ok = canvas.PointerOn(closeButton)
	}
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone {
		return
	}
	if _, ok := state.workspaceTab(workspace); !ok {
		return
	}
	state.tabMenu = tabMenu{open: true, workspace: workspace, at: gfx.Point{X: event.X, Y: event.Y}}
	canvas.Consume()
}

// workspaceTab finds a tab by workspace, with its position among the tabs.
func (state *State) workspaceTab(id layoutcore.WorkspaceID) (int, bool) {
	for index, tab := range state.workspaceTabs {
		if tab.ID == id {
			return index, true
		}
	}
	return 0, false
}

// tabMenuSession is the session shown in the menu's tab, if it has one.
func (state *State) tabMenuSession() (*Session, bool) {
	return state.tabSessionForWorkspace(state.tabMenu.workspace)
}

func (state *State) tabMenuHost(session *Session) (Host, bool) {
	// A typed target can share a catalog ID with a host whose address
	// changed. Moving the tab can remap HostID, but not its original host.
	if session == nil || session.host.ID == 0 || session.host.ID == localHostID {
		return Host{}, false
	}
	return state.hostByCatalogID(session.savedCatalogID())
}

func (state *State) canSaveTabHost(session *Session) bool {
	return !state.terminalOnly && session != nil && session.host.ID == 0 && session.host.quickConnect
}

func (state *State) declareTabMenu() {
	if !state.tabMenu.open {
		return
	}
	_, ok := state.workspaceTab(state.tabMenu.workspace)
	if !ok {
		state.tabMenu.open = false
		return
	}
	messages := state.messages
	session, hasSession := state.tabMenuSession()
	reconnect := hasSession && state.canReconnect(session)
	restart := hasSession && state.canReconnectLive(session)
	disconnect := hasSession && state.canDisconnect(session)
	reconnectAll, disconnectAll := false, false
	if state.workspaceHasMultipleSessions(state.tabMenu.workspace) {
		reconnectAll = len(state.workspaceLinkSessionIDs(state.tabMenu.workspace, false)) > 0
		disconnectAll = len(state.workspaceLinkSessionIDs(state.tabMenu.workspace, true)) > 0
	}
	var keys [6]string
	closeKeys := state.shortcuts.chords.Chord(shortcutCloseTab).Keycaps(keys[:0])
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	address, hostAddress, name := "", "", ""
	var copyHost Host
	hasHost := false
	if hasSession {
		address, name = connectionAddressAndPort(session.host), session.host.Label
		hostAddress = connectionHostAddress(session.host)
		copyHost = session.host
		if saved, ok := state.tabMenuHost(session); ok {
			copyHost, hasHost = saved, true
		}
	}
	rows.add(components.ContextMenuItem{ID: hitTabMenuRename, Label: messages.MenuRenameTab, Icon: icon(iconRename)})
	lockLabel := messages.MenuLockTab
	if state.deck.Locked(state.tabMenu.workspace) {
		lockLabel = messages.MenuUnlockTab
	}
	rows.add(components.ContextMenuItem{ID: hitTabMenuLock, Label: lockLabel, Icon: icon(iconLock)})
	rows.add(components.ContextMenuItem{ID: hitTabMenuDuplicateTerminal, Label: state.duplicateTerminalLabel(), Icon: icon(iconDuplicateTerminal), Disabled: !hasSession || !hasTerminalSource(session)})
	rows.add(components.ContextMenuItem{ID: hitTabMenuDuplicate, Label: state.duplicateTabLabel(), Icon: icon(iconDuplicateTab), Disabled: !hasSession})
	if !state.terminalOnly {
		rows.add(components.ContextMenuItem{ID: hitTabMenuLocateHost, Label: messages.MenuLocateHost, Icon: icon(iconLocateHost), Disabled: !hasHost})
	}
	if state.canSaveTabHost(session) {
		rows.add(components.ContextMenuItem{ID: hitTabMenuSaveHost, Label: messages.SaveHost, Icon: icon(iconPlus)})
	} else {
		rows.add(components.ContextMenuItem{ID: hitTabMenuEditHost, Label: messages.EditHostTitle, Icon: icon(iconPencil), Disabled: !hasHost})
	}
	rows.add(components.ContextMenuItem{ID: hitTabMenuNewWindow, Label: messages.MenuMoveTabToNewWindow, Icon: icon(iconMoveToNewWindow), Disabled: !state.canTearOffTab()})
	rows.separate()
	rows.addSubmenu(components.ContextMenuItem{Label: messages.CopyInfo, Icon: icon(iconCopy), Disabled: !hasSession}, func(sub *ui.MenuItems) {
		sub.RowHeight(contextMenuRow)
		copyItem := func(label string, kind uint8, disabled bool, id gfx.ID) {
			if sub.Item(label).Icon(icon(kind)).Disabled(disabled).Clicked() {
				ui.After(func() { state.chooseTabMenu(id) })
			}
		}
		copyItem(messages.CopyHostAddress, iconCopy, hostAddress == "", hitTabMenuCopyHost)
		copyItem(messages.CopyAddressAndPort, iconCopy, address == "", hitTabMenuCopyAddress)
		copyItem(messages.CopyConnectionName, iconCopy, name == "", hitTabMenuCopyName)
		if state.desktopMCPSessionID(session) != "" {
			copyItem(messages.CopySessionID, iconCopy, false, hitTabMenuCopySessionID)
		}
		if hasSession && state.hostSupportsPasswordCopy(copyHost) {
			copyItem(messages.CopyConnectionInfoWithPassword, iconKey, false, hitTabMenuCopyInfo)
			copyItem(messages.CopyPassword, iconKey, false, hitTabMenuCopyPassword)
		}
	})
	if hasSession {
		if source, ok := session.conn.(connectionTimer); ok && len(source.ConnectionTimings()) > 0 {
			rows.add(components.ContextMenuItem{ID: hitConnectionTimings, Label: messages.ConnectionTimings.Title, Icon: icon(iconLatency)})
		}
	}
	if hasSession && session.canOpenSSHBrowser() {
		if session.browser != nil && session.browser.Running() {
			rows.add(components.ContextMenuItem{ID: hitTabMenuBrowserClose, Label: messages.MenuCloseSSHBrowser, Icon: icon(iconGlobe)})
		} else {
			rows.add(components.ContextMenuItem{ID: hitTabMenuBrowserOpen, Label: messages.MenuOpenSSHBrowser, Icon: icon(iconGlobe)})
		}
	}
	rows.separate()
	// A remote desktop keeps its scaling and keyboard controls in the page's
	// bar, which a host may have asked to hide: the menu holds them either way.
	if hasSession && session.desk != nil {
		desktop := messages.Desktop
		if session.host.Protocol == protocolVNC {
			rows.add(components.ContextMenuItem{ID: hitTabMenuSecurity, Label: desktop.SecurityDetails, Icon: icon(iconDesktop)})
		}
		rows.add(components.ContextMenuItem{ID: hitTabMenuFit, Label: desktop.Fit, Icon: icon(iconDesktop), Kind: components.ContextMenuRadio, Selected: session.desk.fit})
		rows.add(components.ContextMenuItem{ID: hitTabMenuActual, Label: desktop.Actual, Icon: icon(iconGrid2x2), Kind: components.ContextMenuRadio, Selected: !session.desk.fit})
		rows.add(components.ContextMenuItem{ID: hitTabMenuCtrlAltDel, Label: desktop.CtrlAltDel, Icon: icon(iconKeyboard), Disabled: session.desk.ended || session.desk.readOnly})
		if session.desk.account != nil {
			rows.add(components.ContextMenuItem{ID: hitTabMenuLogin, Label: desktop.TypeLoginPassword, Icon: icon(iconKey), Disabled: session.desk.ended || session.desk.readOnly})
		}
		if session.host.Protocol == protocolVNC {
			rows.add(components.ContextMenuItem{ID: hitTabMenuReadOnly, Label: desktop.ReadOnly, Icon: icon(iconLock), Kind: components.ContextMenuCheckbox, Checked: session.desk.readOnly, Disabled: session.desk.ended})
		}
		rows.add(components.ContextMenuItem{ID: hitTabMenuCapture, Label: desktop.CaptureKeyboard, Icon: icon(iconKeyboard), Kind: components.ContextMenuCheckbox,
			Checked: !session.desk.released && !session.desk.ended && !session.desk.readOnly, Keys: desktopEscapeKeys, Disabled: session.desk.ended || session.desk.readOnly})
		rows.add(components.ContextMenuItem{ID: hitTabMenuHideBars, Label: messages.Desktop.HideBars, Icon: icon(iconEyeOff), Kind: components.ContextMenuCheckbox, Checked: session.desk.chromeless})
		rows.add(components.ContextMenuItem{ID: hitTabMenuFullscreen, Label: desktop.Fullscreen, Icon: icon(iconDesktop), Keys: []string{"Ctrl", "Alt", "Enter"}, Disabled: session.desk.ended})
		if session.host.Protocol == protocolRDP {
			rows.add(components.ContextMenuItem{ID: hitTabMenuLatency, Label: desktop.ShowLatency, Icon: icon(iconLatency), Kind: components.ContextMenuCheckbox, Checked: state.terminalShowLatency})
		}
		rows.separate()
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitTabMenuClose, Label: messages.LabelCloseTab, Icon: icon(iconClose), Keys: closeKeys})
	rows.add(components.ContextMenuItem{ID: hitTabMenuCloseOthers, Label: messages.MenuCloseOtherTabs, Icon: icon(iconCloseOthers), Disabled: len(state.workspaceTabs) < 2})
	closeFollowing, closeIcon := messages.MenuCloseTabsToRight, uint8(iconCloseRight)
	if state.tabOrientation == tabsVertical {
		closeFollowing, closeIcon = messages.MenuCloseTabsBelow, iconChevronDown
	}
	following := state.paintedWorkspaceTabsAfter(state.tabMenu.workspace)
	rows.add(components.ContextMenuItem{ID: hitTabMenuCloseRight, Label: closeFollowing, Icon: icon(closeIcon), Disabled: len(following) == 0})
	if len(state.closedLocalTabs) > 0 {
		rows.add(components.ContextMenuItem{ID: hitReopenLocalTab, Label: messages.ReopenLocalTab, Icon: icon(iconHistory)})
	}
	if reconnect || restart || disconnect || reconnectAll || disconnectAll {
		rows.separate()
	}
	if reconnect {
		rows.add(components.ContextMenuItem{ID: hitTabMenuReconnect, Label: messages.SessionReconnect, Icon: icon(iconRefresh)})
	}
	if restart {
		rows.add(components.ContextMenuItem{ID: hitTabMenuRestart, Label: messages.MenuReconnect, Icon: icon(iconRefresh)})
	}
	if disconnect {
		rows.add(components.ContextMenuItem{ID: hitTabMenuDisconnect, Label: messages.MenuDisconnect, Icon: icon(iconDisconnect)})
		rows.chord(state.shortcuts.chords.Chord(shortcutDisconnect))
	}
	if reconnectAll {
		rows.add(components.ContextMenuItem{ID: hitTabMenuReconnectAll, Label: messages.MenuReconnectAll, Icon: icon(iconRefresh)})
	}
	if disconnectAll {
		rows.add(components.ContextMenuItem{ID: hitTabMenuDisconnectAll, Label: messages.MenuDisconnectAll, Icon: icon(iconDisconnect)})
	}
	if state.canSaveWorkspace(state.tabMenu.workspace) {
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitTabMenuSaveWorkspace, Label: messages.WorkspaceSaveMenu, Icon: icon(iconArchive)})
	}
	rows.separate()
	rows.addPageContent(tabColorFooterHeight, state.declareTabColorRow)
	state.declareRowsMenu(&state.tabMenu.open, state.tabMenu.at, hitTabMenuDismiss, &rows, state.chooseTabMenu)
}

// clickTabMenu takes a press on one of the color swatches the menu's last row paints, which
// are hits of the application's own: the choice is made and the menu closes.
func (state *State) clickTabMenu(id gfx.ID) bool {
	if !state.tabMenu.open {
		return false
	}
	if state.clickTabColor(state.tabMenu.workspace, id) {
		state.tabMenu.open = false
		return true
	}
	return false
}

// chooseTabMenu runs a choice of the menu, which closed with it.
func (state *State) chooseTabMenu(id gfx.ID) {
	workspace := state.tabMenu.workspace
	index, ok := state.workspaceTab(workspace)
	if !ok {
		return
	}
	switch id {
	case hitTabMenuBrowserOpen:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.openSSHBrowser(session)
		}
	case hitTabMenuBrowserClose:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			session.closeSSHBrowser()
		}
	case hitTabMenuNewWindow:
		if frame, ok := state.windowFrameOnScreen(); ok && state.canTearOffTab() {
			state.tearOffTab(workspace, gfx.Point{X: frame.X + tearOffCascade, Y: frame.Y + tearOffCascade})
		}
	case hitTabMenuCopyHost:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.copyConnectionText(connectionHostAddress(session.host))
		}
	case hitTabMenuCopyAddress:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.copyConnectionText(connectionAddressAndPort(session.host))
		}
	case hitTabMenuCopyName:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.copyConnectionText(session.host.Label)
		}
	case hitTabMenuCopySessionID:
		session, _ := state.tabMenuSessionFor(workspace)
		state.copyConnectionText(state.desktopMCPSessionID(session))
	case hitTabMenuCopyInfo:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			copyHost := session.host
			if saved, ok := state.tabMenuHost(session); ok {
				copyHost = saved
			}
			if state.hostSupportsPasswordCopy(copyHost) {
				state.askCopyCredentialConfirm(copyHost, credentialCopyInfo)
			}
		}
	case hitTabMenuCopyPassword:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			copyHost := session.host
			if saved, ok := state.tabMenuHost(session); ok {
				copyHost = saved
			}
			if state.hostSupportsPasswordCopy(copyHost) {
				state.askCopyCredentialConfirm(copyHost, credentialCopyPassword)
			}
		}
	case hitConnectionTimings:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.openConnectionTimings(session)
		}
	case hitTabMenuRename:
		state.beginTabInline(workspace)
	case hitTabMenuLock:
		_ = state.deck.SetLocked(workspace, !state.deck.Locked(workspace))
		state.rebuildTabOptions()
		state.save()
	case hitTabMenuDuplicate:
		state.duplicateTab(workspace)
	case hitTabMenuDuplicateTerminal:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			state.duplicateTerminalSession(session)
		}
	case hitTabMenuLocateHost:
		if state.terminalOnly {
			return
		}
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			if host, found := state.tabMenuHost(session); found {
				state.locateHostInTree(host)
			}
		}
	case hitTabMenuSaveHost:
		if session, ok := state.tabMenuSessionFor(workspace); ok && state.canSaveTabHost(session) {
			// Copy only the endpoint. A link's password and launch options
			// belong to that one connection.
			host := session.host
			state.openHostDialog()
			for _, kind := range hostConnectionChoices {
				if kind.matches(host) {
					state.chooseHostConnection(kind)
					break
				}
			}
			state.prefillHostDialogFromConnection(connection{
				target:   target{host: host.Address, user: host.User, port: host.Port},
				protocol: host.Protocol, viaSSH: host.ViaSSH, ftpMode: host.FTPMode,
			})
		}
	case hitTabMenuEditHost:
		if session, ok := state.tabMenuSessionFor(workspace); ok {
			if host, found := state.tabMenuHost(session); found {
				state.openEditHostID(host.ID)
			}
		}
	case hitTabMenuFit, hitTabMenuActual, hitTabMenuCtrlAltDel, hitTabMenuLogin, hitTabMenuReadOnly, hitTabMenuCapture, hitTabMenuHideBars, hitTabMenuFullscreen, hitTabMenuLatency, hitTabMenuSecurity:
		session, ok := state.tabMenuSessionFor(workspace)
		if !ok || session.desk == nil {
			return
		}
		state.activateWorkspace(workspace)
		switch id {
		case hitTabMenuSecurity:
			state.openDesktopSecurity(session)
		case hitTabMenuFit:
			session.desk.fit = true
		case hitTabMenuActual:
			session.desk.fit = false
		case hitTabMenuCtrlAltDel:
			if !session.desk.ended && !session.desk.readOnly {
				session.desk.tap([]desktop.Key{desktop.KeyControl, desktop.KeyAlt}, desktop.KeyEvent{Key: desktop.KeyDelete})
			}
		case hitTabMenuLogin:
			session.desk.typeLoginPassword()
		case hitTabMenuReadOnly:
			state.setDesktopReadOnly(session, !session.desk.readOnly)
		case hitTabMenuCapture:
			if !session.desk.ended && !session.desk.readOnly {
				state.toggleCapture(session.desk)
				session.desk.focusPending = !session.desk.released
			}
		case hitTabMenuHideBars:
			state.setDesktopChromeless(session, !session.desk.chromeless)
		case hitTabMenuFullscreen:
			state.toggleDesktopFullscreen(session)
		case hitTabMenuLatency:
			state.terminalShowLatency = !state.terminalShowLatency
			state.syncLatencyToolbarEntry()
			state.save()
		}
	case hitReopenLocalTab:
		state.reopenLocalTab()
	case hitTabMenuClose:
		state.closeWorkspace(workspace)
	case hitTabMenuCloseOthers:
		state.askCloseTabs(workspace, func(position int) bool { return position != index })
	case hitTabMenuCloseRight:
		following := state.workspaceTabsAfter(workspace)
		state.askCloseTabs(workspace, func(position int) bool {
			for _, tab := range following {
				if state.workspaceTabs[position].ID == tab.ID {
					return true
				}
			}
			return false
		})
	case hitTabMenuReconnect:
		if session, ok := state.tabMenuSessionFor(workspace); ok && state.canReconnect(session) {
			state.activateWorkspace(workspace)
			state.reconnect(session)
			state.save()
		}
	case hitTabMenuRestart:
		if session, ok := state.tabMenuSessionFor(workspace); ok && state.canReconnectLive(session) {
			state.activateWorkspace(workspace)
			state.askSessionLink(session, false)
		}
	case hitTabMenuDisconnect:
		if session, ok := state.tabMenuSessionFor(workspace); ok && state.canDisconnect(session) {
			state.activateWorkspace(workspace)
			state.askSessionLink(session, true)
		}
	case hitTabMenuReconnectAll:
		state.askWorkspaceLink(workspace, false)
	case hitTabMenuDisconnectAll:
		state.askWorkspaceLink(workspace, true)
	case hitTabMenuSaveWorkspace:
		state.openWorkspaceSave(workspace)
	}
}

func (state *State) tabMenuSessionFor(workspace layoutcore.WorkspaceID) (*Session, bool) {
	state.tabMenu.workspace = workspace
	return state.tabMenuSession()
}

// closeTabs closes an already confirmed snapshot. Stable IDs keep a reorder or
// a newly opened tab from changing which tabs the confirmation applies to.
func (state *State) closeTabs(pending tabsClose) {
	if pending.count == 0 {
		return
	}
	if pending.keep != 0 {
		state.activateWorkspace(pending.keep)
	}
	for _, id := range pending.ids {
		state.closeWorkspaceNow(id)
	}
	if pending.keep != 0 && state.deck.ActiveWorkspace() != pending.keep {
		state.activateWorkspace(pending.keep)
	}
	state.save()
}
