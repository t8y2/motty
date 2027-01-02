package workbench

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

// terminalMenuHits is the place of the controls this file paints.
var terminalMenuHits = tree.Feature("terminal-menu")

// Two more rows of the menu, outside the range the window's other menus use.
var (
	hitTerminalMenuFolder        = tree.ID(terminalMenuHits, "terminal-menu-folder")
	hitTerminalMenuSave          = tree.ID(terminalMenuHits, "terminal-menu-save")
	hitTerminalMenuLog           = tree.ID(terminalMenuHits, "terminal-menu-log")
	hitTerminalMenuSearch        = tree.ID(terminalMenuHits, "terminal-menu-search")
	hitTerminalMenuHistory       = tree.ID(terminalMenuHits, "terminal-menu-history")
	hitTerminalMenuRename        = tree.ID(terminalMenuHits, "terminal-menu-rename")
	hitTerminalMenuQuickSave     = tree.ID(terminalMenuHits, "save-snippet")
	hitTerminalMenuCopyBlock     = tree.ID(terminalMenuHits, "terminal-menu-copy-block")
	hitTerminalMenuCopySessionID = tree.ID(terminalMenuHits, "terminal-menu-copy-session-id")
	hitTerminalMenuSwitch        = tree.ID(terminalMenuHits, "terminal-menu-switch-connection")
	// hits of the gutter the terminal paints beside its columns.
	hitTerminalMenuGutterNumbers  = tree.ID(terminalMenuHits, "terminal-menu-gutter-numbers")
	hitTerminalMenuGutterTime     = tree.ID(terminalMenuHits, "terminal-menu-gutter-time")
	hitTerminalMenuGutterDate     = tree.ID(terminalMenuHits, "terminal-menu-gutter-date")
	hitTerminalMenuGutterMillis   = tree.ID(terminalMenuHits, "terminal-menu-gutter-millis")
	hitTerminalMenuWordWrap       = tree.ID(terminalMenuHits, "terminal-menu-word-wrap")
	hitTerminalMenuCollapseBlocks = tree.ID(terminalMenuHits, "terminal-menu-collapse-commands")
	hitTerminalMenuExpandBlocks   = tree.ID(terminalMenuHits, "terminal-menu-expand-commands")
)

// maxMenuActions bounds what the menu offers for the text under the pointer.
const maxMenuActions = 4

// hitTerminalMenuAction is the row of one detected action.
var hitTerminalMenuAction = [maxMenuActions]gfx.ID{
	tree.ID(terminalMenuHits, "terminal-menu-action-0"), tree.ID(terminalMenuHits, "terminal-menu-action-1"),
	tree.ID(terminalMenuHits, "terminal-menu-action-2"), tree.ID(terminalMenuHits, "terminal-menu-action-3"),
}

// maxSearchQuery bounds what a web search is sent.
const maxSearchQuery = 300

// terminalMenu is the right-click menu of a terminal: where it was asked for and
// which session it acts on. Closed, it costs nothing.
type terminalMenu struct {
	open    bool
	session uint32
	dismiss gfx.ID    // Viva's full-window backdrop hit for outside presses
	block   uint64    // completed command under the pointer, independent of later scrolling
	at      gfx.Point // window coordinates of the press that opened it
	pointer gfx.Point // window coordinates of the latest pointer event
	// found is what can be done with the text the menu was opened on.
	found [maxMenuActions]detected
	count int
}

func (state *State) openTerminalMenu(session *Session) {
	state.ghostMenu.open = false
	state.terminalMenu = terminalMenu{open: true, session: session.ID, at: state.terminalMenu.pointer, pointer: state.terminalMenu.pointer}
}

// Install the mnemonics outside ui.Configure: the page's own menu typeahead
// gets printable keys before the base handlers and can consume C or E.
func (state *State) configureTerminalMenuKeys(config *app.Config) {
	config.CaptureMenuKeys = func() bool { return state.terminalMenu.open && state.modal == modalNone }
	keys, shortcuts := config.OnKey, config.OnShortcut
	menu := func(event gfx.KeyEvent) gfx.EventResult {
		if result, ok := state.terminalMenuKey(event); ok {
			state.afterEvent(&result)
			return result
		}
		if result, ok := state.windowPage().MenuKey(event); ok {
			return result
		}
		// The runtime activates a focused row on Enter or Space. Other keys
		// left unclaimed by the menu must not reach an underlying shell.
		return gfx.EventResult{Handled: event.Key != gfx.KeyEnter && event.Key != gfx.KeySpace}
	}
	config.OnShortcut = func(event gfx.KeyEvent) gfx.EventResult {
		if state.terminalMenu.open && state.modal == modalNone {
			return menu(event)
		}
		return shortcuts(event)
	}
	config.OnKey = func(event gfx.KeyEvent) gfx.EventResult {
		if state.terminalMenu.open && state.modal == modalNone {
			return menu(event)
		}
		return keys(event)
	}
}

// offerActionsAt lets the open menu offer what can be done with the text at a
// cell: connect to an address, show a path in the file browser, unpack an archive.
func (state *State) offerActionsAt(session *Session, position term.Position) {
	menu := &state.terminalMenu
	user := ""
	if !session.isLocal() {
		user = session.host.User
	}
	token := session.term.screen.TokenAt(position)
	found := classifyToken(token, user)
	if link, ok, _ := session.term.screen.LinksAt(terminalLinkPosition(session.term.screen, position)); ok {
		// A link says what it points at; plain text is read for what it looks like.
		found = state.linkActions(session, link.Target)
	} else if name, ok := underlinedFileTarget(session, position); ok {
		found = state.fileActions(name, true)
	} else if session.isLocal() && session.wslDistro() == "" && !offersPlace(found) {
		// A path in a local terminal is an entry of this computer, so the
		// system's file manager shows it where the text says it is; the file
		// panel stays the transfer surface it is, one menu row away.
		if target, ok := state.localRevealTarget(session, token); ok {
			label := pathLine.ReplaceAllString(token, "")
			found = append([]detected{{kind: actionReveal, target: target, label: label}}, found...)
		}
	}
	for _, item := range found {
		if menu.count == maxMenuActions {
			break
		}
		if !state.actionAvailable(session, item) {
			continue
		}
		menu.found[menu.count] = item
		menu.count++
	}
}

// offersPlace reports whether the text already reads as an address to reach
// rather than as a path to look at.
func offersPlace(found []detected) bool {
	for _, item := range found {
		if item.kind == actionSSH || item.kind == actionBrowser {
			return true
		}
	}
	return false
}

// localRevealTarget resolves text under the pointer against the folder the
// local shell reported, falling back to where the shell started.
func (state *State) localRevealTarget(session *Session, token string) (string, bool) {
	home, _ := os.UserHomeDir()
	return localFilePath(token, localShellDirectory(session), home)
}

// actionAvailable is whether an action can be taken from this session now.
func (state *State) actionAvailable(session *Session, item detected) bool {
	switch item.kind {
	case actionFiles:
		return state.filesReachable(session)
	case actionReveal:
		return session.isLocal() && session.wslDistro() == ""
	case actionDownload:
		return !session.isLocal() && state.filesReachable(session)
	case actionExtract:
		// extractLine generates a POSIX command, including its path quoting.
		if session.term.shell == nil || session.host.System == sshconn.SystemWindows || session.isLocal() && runtime.GOOS == "windows" {
			return false
		}
		kind := session.term.shellKind()
		return kind == shellkind.POSIX || kind == shellkind.Unknown
	}
	return true
}

// maxActionLabel is how many characters of a row the menu shows before it cuts.
const maxActionLabel = 30

// actionLabel is a menu row for a detected action, in the current language. The
// text it names is shortened, in the middle, until the whole row fits the menu.
func (state *State) actionLabel(item detected) string {
	m := state.messages.Tools
	format := m.ActionCopyFmt
	switch item.kind {
	case actionSSH:
		format = m.ActionSSHFmt
	case actionBrowser:
		format = m.ActionBrowserFmt
	case actionFiles:
		format = m.ActionFilesFmt
	case actionReveal:
		format = m.ActionRevealFmt
	case actionDownload:
		format = m.ActionDownloadFmt
	case actionExtract:
		format = m.ActionExtractFmt
	}
	label := []rune(item.label)
	if over := len([]rune(fmt.Sprintf(format, item.label))) - maxActionLabel; over > 0 && len(label) > over+1 {
		keep := len(label) - over - 1 // one rune goes to the ellipsis
		head := (keep + 1) / 2
		label = append(append(label[:head:head], '…'), label[len(label)-(keep-head):]...)
	}
	return fmt.Sprintf(format, string(label))
}

// runAction takes the action the user chose from the menu.
func (state *State) runAction(session *Session, item detected) {
	switch item.kind {
	case actionSSH:
		parsed, err := parseConnection(item.target)
		if err != nil {
			state.status = fmt.Sprintf(state.messages.ErrBadTargetFmt, redactLaunchText(item.target))
			return
		}
		state.connectParsed(parsed)
	case actionBrowser:
		state.openExternal(item.target)
	case actionCopy:
		state.copyConnectionText(item.target)
	case actionFiles:
		state.showInFiles(session, item.target, sftpReveal{search: item.search, shellStays: item.link})
	case actionReveal:
		m := state.messages.Tools
		state.revealLocalPath(item.target, m.ActionReveal, m.ActionRevealFailed, m.ActionRevealMissing)
	case actionDownload:
		state.showInFiles(session, item.target, sftpReveal{download: true, shellStays: item.link})
	case actionExtract:
		// The shell may have changed since the menu opened.
		if state.actionAvailable(session, item) {
			state.typed(session, []byte(item.target))
		}
	}
}

// showInFiles opens the file panel on the folder that holds a path and selects
// the path there. how says what else to do once it is listed: download it, or
// search the subfolders for its name when it is not there. A path that ends in
// a slash is a folder to open rather than an entry to select.
func (state *State) showInFiles(session *Session, target string, how sftpReveal) {
	// Showing a folder only ever opens the panel: a panel that is already up
	// keeps the view it has, and the navigation below runs on it.
	state.showFilesPanel(session)
	view := session.files
	if view == nil {
		return
	}
	if session.term != nil {
		session.term.followPath = "" // the panel goes where it was sent, not to the shell's folder
	}
	folder := &view.sftpFolder
	if view.localOnly {
		folder = &view.lfolder
	} else if view.local {
		state.toggleSFTPPane(view) // the path is on the server
	}
	how.dir, how.name = revealPlace(target, view.localOnly)
	state.revealSFTPEntry(view, folder, how)
}

// revealPlace is the folder a path is shown in and the entry to select there,
// on a server or on this computer. A path that ends in a separator, or a root,
// is a folder to open.
func revealPlace(target string, local bool) (dir, name string) {
	clean, dirOf, baseOf := path.Clean, path.Dir, path.Base
	trailing := strings.HasSuffix(target, "/")
	if local {
		clean, dirOf, baseOf = filepath.Clean, filepath.Dir, filepath.Base
		target = filepath.FromSlash(target)
		trailing = strings.HasSuffix(target, string(filepath.Separator))
	}
	target = clean(target)
	if trailing || dirOf(target) == target {
		return target, ""
	}
	return dirOf(target), baseOf(target)
}

// terminalMenuSession is the session an open menu acts on, if it is still there.
func (state *State) terminalMenuSession() (*Session, bool) {
	if !state.terminalMenu.open {
		return nil, false
	}
	return state.terminalMenuTarget()
}

// terminalMenuTarget is the session the menu was opened on, while the terminal is
// still the page: a choice is run once the menu has closed.
func (state *State) terminalMenuTarget() (*Session, bool) {
	if state.activeSection != sectionTerminal || state.modal != modalNone {
		return nil, false
	}
	session, ok := state.sessionByIDPointer(state.terminalMenu.session)
	return session, ok && session.term != nil
}

// terminalMenuSplits reports whether the session is one pane of a split tab, so
// closing it takes away a pane rather than the whole tab.
func (state *State) terminalMenuSplits(session *Session) bool {
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return ok && len(state.deck.Panes(workspaceID, nil)) > 1
}

func (state *State) declareTerminalMenu() {
	if !state.terminalMenu.open {
		return
	}
	session, ok := state.terminalMenuSession()
	if !ok {
		state.terminalMenu.open = false
		return
	}
	messages := state.messages
	live := session.term.shell != nil
	hasSelection := session.term.selection.selected
	chord := func(action shortcutAction) keymap.Chord { return state.shortcuts.chords.Chord(action) }
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	for index := 0; index < state.terminalMenu.count; index++ {
		found := state.terminalMenu.found[index]
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuAction[index], Label: state.actionLabel(found), Icon: icon(actionIcon(found.kind))})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuCopy, Label: messages.MenuCopy, Mnemonic: "C", Icon: icon(iconCopy), Disabled: !hasSelection})
	rows.chord(chord(shortcutCopy))
	if hasSelection {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuQuickSave, Label: messages.Tools.SaveAsSnippet, Icon: icon(iconSnippets)})
	}
	if state.terminalMenu.block != 0 {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuCopyBlock, Label: messages.CopyCommandBlock, Icon: icon(iconCopy)})
	}
	if state.desktopMCPSessionID(session) != "" {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuCopySessionID, Label: messages.CopySessionID, Icon: icon(iconCopy)})
	}
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuPaste, Label: messages.MenuPaste, Icon: icon(iconPaste), Disabled: !live})
	rows.chord(state.terminalPasteChord())
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuPasteSelection, Label: messages.MenuPasteSelection, Mnemonic: "E", Icon: icon(iconPaste), Disabled: !live || !hasSelection})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSelectAll, Label: messages.MenuSelectAll, Icon: icon(iconSelectAll)})
	rows.chord(chord(shortcutSelectAll))
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuClearScreen, Label: messages.MenuClearScreen, Icon: icon(iconEraser), Disabled: session.term.screen.Modes().AltScreen})
	rows.chord(chord(shortcutClearScreen))
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuClear, Label: messages.MenuClearScrollback, Icon: icon(iconEraser), Disabled: session.term.screen.Scrollback() == 0})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSave, Label: messages.Tools.MenuSaveOutput, Icon: icon(iconSave)})
	if !browserPlatform() {
		logLabel := messages.MenuOutputLogFile
		if session.term.outputLog.active {
			logLabel = messages.MenuOutputLogStop
		}
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuLog, Label: logLabel, Icon: icon(iconFilePen), Disabled: !live})
	}
	rows.add(components.ContextMenuItem{
		ID: hitTerminalMenuWordWrap, Label: messages.Tools.MenuWordWrap, Icon: icon(iconWrapText), Kind: components.ContextMenuCheckbox,
		Checked: !session.term.unwrapped.enabled, Disabled: session.term.programOwnsGrid(),
	})
	rows.chord(chord(shortcutWordWrap))
	// The gutter beside the columns is one window-wide choice, and its parts
	// are checkboxes that keep whatever the others ask for. Date and
	// milliseconds turn the timestamps on when they were hidden, so choosing
	// either always shows a time.
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuGutterNumbers, Label: messages.Tools.MenuGutterNumbers, Icon: icon(iconListTree), Kind: components.ContextMenuCheckbox, Checked: state.terminalGutter.numbers()})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuGutterTime, Label: messages.Tools.MenuGutterTime, Icon: icon(iconClock), Kind: components.ContextMenuCheckbox, Checked: state.terminalGutter.times()})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuGutterDate, Label: messages.Tools.MenuGutterDate, Icon: icon(iconClock), Kind: components.ContextMenuCheckbox, Checked: state.terminalGutterDate})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuGutterMillis, Label: messages.Tools.MenuGutterMillis, Icon: icon(iconClock), Kind: components.ContextMenuCheckbox, Checked: state.terminalGutterMillis})
	if state.terminalCommandBlocks && session.term.commandBlocksActive() {
		blocks := session.term.screen.CommandBlocks()
		foldable := false
		for _, block := range blocks {
			foldable = foldable || block.Foldable && block.Finished
		}
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuCollapseBlocks, Label: messages.SettingsTerminalCollapseAll, Icon: icon(iconRows2), Disabled: !foldable})
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuExpandBlocks, Label: messages.SettingsTerminalExpandAll, Icon: icon(iconChevronDown), Disabled: len(session.term.commandView.collapsed) == 0})
	}
	if state.sessionSupportsEncoding(session) {
		rows.addSubmenu(components.ContextMenuItem{
			Label: state.encodingToolHint(session),
			Icon:  icon(iconTerminalEncoding),
		}, func(sub *ui.MenuItems) {
			state.declareEncodingSubmenu(sub, session)
		})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSplitRight, Label: messages.PaneSplitHorizontal, Icon: icon(iconColumns2)})
	rows.chord(chord(shortcutPaneSplitHorizontal))
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSplitDown, Label: messages.PaneSplitVertical, Icon: icon(iconRows2)})
	rows.chord(chord(shortcutPaneSplitVertical))
	// The terminal-only window has no host management to pick another host from.
	if !state.terminalOnly {
		rows.addSubmenu(components.ContextMenuItem{Label: messages.PaneSplitOtherHost, Icon: icon(iconColumns2)}, func(sub *ui.MenuItems) {
			sub.RowHeight(contextMenuRow)
			if sub.Item(messages.PaneSplitHorizontal).Icon(icon(iconColumns2)).Clicked() {
				ui.After(func() { state.splitToOtherHost(layoutcore.Horizontal) })
			}
			if sub.Item(messages.PaneSplitVertical).Icon(icon(iconRows2)).Clicked() {
				ui.After(func() { state.splitToOtherHost(layoutcore.Vertical) })
			}
		})
	}
	// The terminal-only window has no rail, so this row is its way to switch;
	// there it offers local shells only, like the window's other pickers.
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSwitch, Label: messages.SwitchConnection, Icon: icon(iconSwitchConnection)})
	// A tab of one pane closes as a tab, which this menu does not offer: closing
	// its only pane would look like the same thing under a narrower name.
	if state.terminalMenuSplits(session) {
		// The tab's own Rename names a one-terminal tab; in a split tab each
		// terminal needs a name of its own for the assistant to be told apart.
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuRename, Label: messages.MenuRenameTerminal, Icon: icon(iconPencil)})
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuClosePane, Label: messages.PaneClose, Icon: icon(iconClose)})
		rows.chord(chord(shortcutPaneClose))
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuFolder, Label: messages.ShortcutTerminalFolder, Icon: icon(iconFolderOpen), Disabled: !canOpenSessionFolder(session)})
	rows.chord(chord(shortcutTerminalFolder))
	// The terminal-only window has no files panel.
	if !state.terminalOnly {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuFiles, Label: messages.SFTPFiles, Icon: icon(iconFolderOpen), Kind: components.ContextMenuCheckbox, Checked: state.filesPanelShown(), Disabled: !session.isLocal() && (session.conn == nil || !session.canBrowseFiles())})
	}
	if !browserPlatform() {
		// The packet-transfer protocols read and write local files a page does not have.
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuTransfer, Label: messages.Tools.XYMenu, Icon: icon(iconTransfer), Disabled: !live || session.transferBusy()})
	}
	rows.separate()
	if hasSelection && !state.elevated {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuAddToAI, Label: messages.AIPanel.MenuAddSelection, Icon: icon(iconBot), Disabled: state.ai.panel.editRow != 0})
		rows.chord(chord(shortcutAddSelectionToAI))
	}
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuAsk, Label: messages.AIPanel.MenuAskSelection, Icon: icon(iconBot), Disabled: !hasSelection})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuExplain, Label: messages.AIPanel.MenuExplainOutput, Icon: icon(iconSparkles)})
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuHistory, Label: messages.History.Title, Icon: icon(iconHistory), Disabled: !state.historyAvailable(session)})
	rows.chord(chord(shortcutHistory))
	rows.add(components.ContextMenuItem{ID: hitTerminalMenuSearch, Label: messages.Tools.MenuSearchSelection, Icon: icon(iconSearch), Disabled: !hasSelection})
	if _, _, monitor := state.remoteStatsToggle(session); monitor {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuStats, Label: messages.MenuResourceMonitor, Icon: icon(iconGauge), Kind: components.ContextMenuCheckbox, Checked: session.stats != nil})
	}
	if state.remoteToolsOffered(session) {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuTools, Label: messages.Tools.RemoteContainersMenu, Icon: icon(iconDocker)})
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuProcesses, Label: messages.Tools.RemoteProcessesMenu, Icon: icon(iconProcess)})
	}
	reconnect, restart, disconnect := state.canReconnect(session), state.canReconnectLive(session), state.canDisconnect(session)
	if reconnect || restart || disconnect {
		rows.separate()
	}
	if reconnect {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuReconnect, Label: messages.SessionReconnect, Icon: icon(iconRefresh)})
	}
	if restart {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuRestart, Label: messages.MenuReconnect, Icon: icon(iconRefresh)})
	}
	if disconnect {
		rows.add(components.ContextMenuItem{ID: hitTerminalMenuDisconnect, Label: messages.MenuDisconnect, Icon: icon(iconPlug)})
		rows.chord(chord(shortcutDisconnect))
	}
	if state.appLockEnabled() {
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitAppLock, Label: messages.AppLock.Lock, Icon: icon(iconLock)})
		rows.chord(chord(shortcutAppLock))
	}

	state.declareRowsMenuWithDismiss(&state.terminalMenu.open, state.terminalMenu.at, hitTerminalMenuDismiss, &rows, state.chooseTerminalMenu, &state.terminalMenu.dismiss)
}

// actionIcon is the icon of the menu row of a detected action.
func actionIcon(kind actionKind) uint8 {
	switch kind {
	case actionSSH:
		return iconPlug
	case actionBrowser:
		return iconGlobe
	case actionFiles:
		return iconFolderOpen
	case actionReveal:
		return iconFolderOpen
	case actionDownload:
		return iconDownload
	case actionExtract:
		return iconArchive
	}
	return iconCopy
}

// chooseTerminalMenu runs a choice of the menu, which closed with it.
func (state *State) chooseTerminalMenu(id gfx.ID) {
	session, ok := state.terminalMenuTarget()
	if !ok {
		return
	}
	for index := 0; index < state.terminalMenu.count; index++ {
		if id == hitTerminalMenuAction[index] {
			state.runAction(session, state.terminalMenu.found[index])
			return
		}
	}
	switch id {
	case hitTerminalMenuCopy:
		if selection := session.term.selection; selection.selected {
			state.copyConnectionText(selection.visibleText(session.term))
		}
	case hitTerminalMenuQuickSave:
		if sel := session.term.selection; sel.selected {
			state.openQuickSave(session, sel.visibleText(session.term), false)
		}
	case hitTerminalMenuCopyBlock:
		state.copyConnectionText(session.term.commandBlockText(state.terminalMenu.block))
	case hitTerminalMenuCopySessionID:
		state.copyConnectionText(state.desktopMCPSessionID(session))
	case hitTerminalMenuPaste:
		state.pasteIntoTerminal(session)
	case hitTerminalMenuPasteSelection:
		state.pasteSelectionIntoTerminal(session)
	case hitTerminalMenuSelectAll:
		state.selectAllTerminal(session)
	case hitTerminalMenuClearScreen:
		session.term.clearScreen(state.messages)
	case hitTerminalMenuClear:
		session.term.screen.ClearScrollback()
		session.term.selection.trim(session.term.screen)
	case hitTerminalMenuSave:
		state.saveTerminalOutput(session)
	case hitTerminalMenuLog:
		state.toggleTerminalOutputLog(session)
	case hitTerminalMenuWordWrap:
		state.toggleTerminalWordWrap()
	case hitTerminalMenuGutterNumbers:
		state.toggleTerminalGutterNumbers()
	case hitTerminalMenuGutterTime:
		state.toggleTerminalGutterTime()
	case hitTerminalMenuGutterDate:
		state.toggleTerminalGutterDate()
	case hitTerminalMenuGutterMillis:
		state.toggleTerminalGutterMillis()
	case hitTerminalMenuCollapseBlocks:
		state.collapseAllTerminalCommands(session.term)
	case hitTerminalMenuExpandBlocks:
		state.expandTerminalCommands(session.term)
	case hitTerminalMenuSearch:
		state.searchSelection(session)
	case hitTerminalMenuHistory:
		state.showHistoryPanel()
		if state.historyPanelVisible() {
			state.pendingFocus = hitHistoryPanelSearch
		}
	case hitTerminalMenuSplitRight:
		state.Click(hitPaneSplitHorizontal)
	case hitTerminalMenuSplitDown:
		state.Click(hitPaneSplitVertical)
	case hitTerminalMenuRename:
		state.openTerminalRename(session)
	case hitTerminalMenuSwitch:
		state.openSwitchConnectionPicker(session.ID)
	case hitTerminalMenuClosePane:
		// The session the menu was opened on, not whichever pane has the
		// keyboard: a right click does not move focus.
		state.requestCloseSession(session.ID)
	case hitTerminalMenuFolder:
		state.openSessionFolder(session)
	case hitTerminalMenuFiles:
		state.Click(hitSFTPOpen)
	case hitTerminalMenuAddToAI:
		state.addTerminalSelectionToAI(session)
	case hitTerminalMenuAsk:
		state.aiAskAboutSelection(session)
	case hitTerminalMenuExplain:
		state.aiExplainOutput(session)
	case hitTerminalMenuTransfer:
		state.openXYSetup(session)
	case hitTerminalMenuTools:
		state.openContainerToolsWindow(session)
	case hitTerminalMenuProcesses:
		state.openProcessToolsWindow(session)
	case hitTerminalMenuStats:
		state.Click(hitRemoteStats)
	case hitTerminalMenuReconnect:
		state.reconnect(session)
	case hitTerminalMenuRestart:
		state.askSessionLink(session, false)
	case hitTerminalMenuDisconnect:
		state.askSessionLink(session, true)
	case hitAppLock:
		state.lockApplication()
	}
}

// terminalMenuKey handles the two selection actions before generic menu
// typeahead. They are intentionally scoped to this menu so C and E remain
// ordinary terminal input everywhere else.
func (state *State) terminalMenuKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !state.terminalMenu.open || event.Release || event.Repeat || event.Modifiers != 0 {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.terminalMenu.open = false
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	var id gfx.ID
	switch event.Text {
	case "c", "C":
		id = hitTerminalMenuCopy
	case "e", "E":
		id = hitTerminalMenuPasteSelection
	default:
		return gfx.EventResult{}, false
	}
	if session, ok := state.terminalMenuTarget(); !ok {
		state.terminalMenu.open = false
		return gfx.EventResult{Handled: true, Repaint: true}, true
	} else if (id == hitTerminalMenuCopy && !session.term.selection.selected) ||
		(id == hitTerminalMenuPasteSelection && (session.term.shell == nil || !session.term.selection.selected)) {
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	state.chooseTerminalMenu(id)
	state.terminalMenu.open = false
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// pasteSelectionIntoTerminal sends the terminal's current selection as a
// paste payload, retaining the same review and input checks as clipboard paste.
func (state *State) pasteSelectionIntoTerminal(session *Session) {
	if session == nil || session.term == nil || session.term.shell == nil || state.modal != modalNone || !session.term.selection.selected {
		return
	}
	value := session.term.selection.visibleText(session.term)
	if value == "" {
		return
	}
	state.cancelPasteQueue(session.term)
	if state.reviewTerminalPaste(session, value) {
		return
	}
	if state.guardTerminalText(session, app.TextEvent{Kind: app.TextPaste, Text: value}) {
		return
	}
	state.pasteTerminal(session, value)
}
