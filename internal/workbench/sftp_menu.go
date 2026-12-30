package workbench

import (
	"path"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sftpclient"
)

// sftpMenuHits is the place of the controls this file paints.
var sftpMenuHits = tree.Feature("sftp-menu")

// The file panel's right-click menu. Each row stands for a button of the bar under
// the list and runs the same action; it has its own identity because both are on
// the screen at once.
var (
	hitSFTPMenuDismiss            = tree.ID(sftpMenuHits, "sftp-menu-dismiss")
	hitSFTPMenuOpen               = tree.ID(sftpMenuHits, "sftp-menu-open")
	hitSFTPMenuSlurm              = tree.ID(sftpMenuHits, "sftp-menu-slurm")
	hitSFTPMenuExecute            = tree.ID(sftpMenuHits, "sftp-menu-execute")
	hitSFTPMenuDownload           = tree.ID(sftpMenuHits, "sftp-menu-download")
	hitSFTPMenuDownloadTo         = tree.ID(sftpMenuHits, "sftp-menu-download-to")
	hitSFTPMenuSend               = tree.ID(sftpMenuHits, "sftp-menu-send")
	hitSFTPMenuInsertPath         = tree.ID(sftpMenuHits, "sftp-menu-insert-path")
	hitSFTPMenuEdit               = tree.ID(sftpMenuHits, "sftp-menu-edit")
	hitSFTPEditCopy               = tree.ID(sftpMenuHits, "sftp-edit-copy")
	hitSFTPMenuReveal             = tree.ID(sftpMenuHits, "sftp-menu-reveal")
	hitSFTPMenuOpenFolder         = tree.ID(sftpMenuHits, "sftp-menu-open-folder")
	hitSFTPMenuRename             = tree.ID(sftpMenuHits, "sftp-menu-rename")
	hitSFTPMenuMove               = tree.ID(sftpMenuHits, "sftp-menu-move")
	hitSFTPMenuChmod              = tree.ID(sftpMenuHits, "sftp-menu-chmod")
	hitSFTPMenuChown              = tree.ID(sftpMenuHits, "sftp-menu-chown")
	hitSFTPMenuExtract            = tree.ID(sftpMenuHits, "sftp-menu-extract")
	hitSFTPMenuCompress           = tree.ID(sftpMenuHits, "sftp-menu-compress")
	hitSFTPMenuDelete             = tree.ID(sftpMenuHits, "sftp-menu-delete")
	hitSFTPMenuSudo               = tree.ID(sftpMenuHits, "sftp-menu-sudo")
	hitSFTPMenuCopyFiles          = tree.ID(sftpMenuHits, "sftp-menu-copy-files")
	hitSFTPMenuCutFiles           = tree.ID(sftpMenuHits, "sftp-menu-cut-files")
	hitSFTPMenuPasteFiles         = tree.ID(sftpMenuHits, "sftp-menu-paste-files")
	hitSFTPMenuGoToLink           = tree.ID(sftpMenuHits, "sftp-menu-go-to-link")
	hitSFTPMenuLocateFromTerminal = tree.ID(sftpMenuHits, "sftp-menu-locate-from-terminal")
	hitSFTPMenuLocateTerminal     = tree.ID(sftpMenuHits, "sftp-menu-locate-terminal")
	hitSFTPMenuRefresh            = tree.ID(sftpMenuHits, "sftp-menu-refresh")
	hitSFTPMenuAskAI              = tree.ID(sftpMenuHits, "sftp-menu-ask-ai")
)

// sftpMenuAction is the button of the bar that a menu row stands for.
func sftpMenuAction(id gfx.ID) (gfx.ID, bool) {
	switch id {
	case hitSFTPMenuOpen:
		return hitSFTPOpenEntry, true
	case hitSFTPMenuSlurm:
		return hitSFTPMenuSlurm, true
	case hitSFTPMenuExecute:
		return hitSFTPExecute, true
	case hitSFTPMenuDownload:
		return hitSFTPDownload, true
	case hitSFTPCompressedDownload:
		return hitSFTPCompressedDownload, true
	case hitSFTPMenuDownloadTo:
		return hitSFTPDownloadTo, true
	case hitSFTPMenuSend:
		return hitSFTPSend, true
	case hitSFTPMenuInsertPath:
		return hitSFTPInsertPath, true
	case hitSFTPMenuEdit:
		return hitSFTPEditExternal, true
	case hitSFTPMenuReveal:
		return hitSFTPReveal, true
	case hitSFTPMenuOpenFolder:
		return hitSFTPOpenFolder, true
	case hitSFTPMenuGoToLink:
		return hitSFTPGoToLink, true
	case hitSFTPMenuRename:
		return hitSFTPRename, true
	case hitSFTPMenuMove:
		return hitSFTPMove, true
	case hitSFTPMenuChmod:
		return hitSFTPChmod, true
	case hitSFTPMenuChown:
		return hitSFTPChown, true
	case hitSFTPMenuExtract:
		return hitSFTPExtract, true
	case hitSFTPMenuCompress:
		return hitSFTPCompress, true
	case hitSFTPMenuDelete:
		return hitSFTPDelete, true
	case hitSFTPMenuSudo:
		return hitSFTPMenuSudo, true
	case hitSFTPMenuCopyFiles:
		return hitSFTPCopyFiles, true
	case hitSFTPMenuCutFiles:
		return hitSFTPCutFiles, true
	case hitSFTPMenuPasteFiles:
		return hitSFTPPasteFiles, true
	case hitSFTPMenuLocateFromTerminal:
		return hitSFTPLocateFromTerminal, true
	case hitSFTPMenuLocateTerminal:
		return hitSFTPLocateTerminal, true
	case hitSFTPMenuRefresh:
		return hitSFTPRefresh, true
	case hitSFTPMenuAskAI:
		return hitSFTPMenuAskAI, true
	case hitSFTPNewFile, hitSFTPNewDirectory, hitSFTPUpload, hitSFTPUploadDirectory, hitSFTPCompressedFile, hitSFTPCompressedFolder, hitSFTPCompressedSend, hitSFTPNewLink, hitSFTPSaveLinkAs, hitSFTPEditCopy,
		hitSFTPCopyName, hitSFTPCopyPath, hitSFTPCopyCurrentPath, hitSFTPProperties, hitSFTPCopyFiles, hitSFTPPasteFiles:
		return id, true
	}
	return gfx.ID{}, false
}

// sftpMenu is the right-click menu of the file list: which session's panel it was
// asked in, and where. Closed, it costs nothing.
type sftpMenu struct {
	open    bool
	session uint32
	at      gfx.Point
}

// sftpMenuPointer opens the file list menu on a secondary press. On the
// background the menu acts on the current directory.
func (state *State) sftpMenuPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Kind != gfx.PointerDown {
		return gfx.EventResult{}, false
	}
	background := event.Target == hitSFTPListBackground
	if background && event.Button == gfx.PointerButtonPrimary {
		// The list's background is a focus target: the press itself moves the
		// keyboard there, out of the path field or the terminal, and Ctrl+V then
		// pastes into the folder the list shows.
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Button != gfx.PointerButtonSecondary {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || state.activeSection != sectionTerminal || state.modalBlocksPanel() || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	folder := view.active()
	index, listRow := folder.listRow(event.Target)
	if !listRow && !background {
		if event.Target.Scope() != hitSFTPEntryList {
			return gfx.EventResult{}, false
		}
		index = folder.first + item(event.Target)
	}
	if view.dialog != sftpDialogNone || !background && index >= len(folder.shownRows()) || view.busy && !view.local {
		return gfx.EventResult{Handled: true}, true
	}
	if folder.searching() {
		if background {
			return gfx.EventResult{}, false
		}
		// The actions in the menu are the folder's; a result is not in it.
		folder.search.selectRow(index)
		folder.listNeedsSeed = true
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if background {
		folder.clearSelection()
		view.setItemCountStatus(sftpItems, 0)
	} else if !folder.rows[index].selected {
		folder.selectRow(index, 0)
		view.setItemCountStatus(sftpItems, selectedSFTPCount(view))
	}
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: state.terminalMenu.pointer}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// sftpMenuView is the panel an open menu acts on, if it is still there to act on.
func (state *State) sftpMenuView() (*Session, *sftpView, bool) {
	if !state.sftpMenu.open || state.activeSection != sectionTerminal || state.modalBlocksPanel() || state.sftpMenu.session != state.activeSessionID {
		return nil, nil, false
	}
	session, ok := state.sessionByIDPointer(state.sftpMenu.session)
	if !ok || session.files == nil || session.files.dialogOpen() {
		return nil, nil, false
	}
	return session, session.files, true
}

func (state *State) declareSFTPMenu() {
	if !state.sftpMenu.open {
		return
	}
	if state.sftpMenu.session != state.activeSessionID {
		if _, ok := state.sessionByIDPointer(state.sftpMenu.session); !ok || !state.sidePanelDetachedForSession(sidePanelFiles, state.sftpMenu.session) {
			state.sftpMenu.open = false
		}
		return
	}
	if !state.moduleWindows.detachedInput && state.sidePanelDetachedForSession(sidePanelFiles, state.sftpMenu.session) {
		return
	}
	session, view, ok := state.sftpMenuView()
	if !ok {
		state.sftpMenu.open = false
		return
	}
	rows := state.sftpMenuRows(session, view)
	state.declareRowsMenu(&state.sftpMenu.open, state.sftpMenu.at, hitSFTPMenuDismiss, &rows, state.chooseSFTPMenu)
}

func (state *State) sftpMenuRows(session *Session, view *sftpView) menuRows {
	messages := state.messages
	count, selected := selectedSFTP(view)
	one, local := count == 1, view.local
	busy := view.busy && !local || local && view.localBusy
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows
	addDownloads := func(localDir string) {
		label := messages.SFTPDownload
		if state.sftpDefaultLocalDownloadDirectory(view) != "" {
			label = messages.Tools.DownloadHere
		}
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuDownload, Label: label, Icon: icon(iconDownload), Disabled: busy})
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuDownloadTo, Label: messages.Tools.DownloadTo, Icon: icon(iconFileDown), Disabled: busy})
		if state.canTransferArchive(session, view) {
			rows.add(components.ContextMenuItem{ID: hitSFTPCompressedDownload, Label: messages.SFTPCompressedDownload, Description: localDir, Value: localDir, Hint: localDir, Disabled: busy})
		}
	}
	if one {
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuOpen, Label: messages.SFTPOpen, Icon: icon(iconFolderOpen), Disabled: busy})
		if !local && sftpEntryExecutable(session, selected) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuExecute, Label: messages.SFTPExecute, Icon: icon(iconPlay), Disabled: busy || !state.canExecuteRemoteSFTP(session, view)})
		}
		if !local && slurmScript(session, view) != "" {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuSlurm, Label: state.slurmText().SFTPSubmit, Icon: icon(iconPlay), Disabled: busy || view.slurmSending})
		}
		if local && selected.Mode.IsRegular() {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuEdit, Label: messages.Tools.ExtEditButton, Icon: icon(iconExternal), Disabled: busy})
		}
		if local && validLocalDirectory(view.lfolder.path) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuReveal, Label: messages.Tools.ActionReveal, Icon: icon(iconFolderOpen), Disabled: busy || state.revealBusy})
		}
		if !local && !view.approximate && selected.IsLink() {
			rows.add(components.ContextMenuItem{ID: hitSFTPSaveLinkAs, Label: messages.Tools.LinkSaveAs, Icon: icon(iconCopy), Disabled: busy})
		}
		if !local && sftpLinkJumpable(selected) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuGoToLink, Label: messages.Tools.GoToLinkTarget, Icon: icon(iconLink), Disabled: busy})
		}
		rows.separate()
	} else if count == 0 && local && validLocalDirectory(view.lfolder.path) {
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuOpenFolder, Label: messages.ShortcutTerminalFolder, Icon: icon(iconFolderOpen), Disabled: busy || state.revealBusy})
		rows.separate()
	}
	if count > 0 {
		switch {
		case view.detached != nil && view.paneTab != nil:
			w := view.detached
			side, _ := w.sideOfTab(view.paneTab)
			other := w.visibleTabOn(1 - side)
			otherPath := ""
			if other != nil && other.ready() && other.folder() != nil {
				otherPath = other.folder().path
			}
			if local {
				rows.add(components.ContextMenuItem{ID: hitSFTPMenuSend, Label: w.transferButtonLabel(side),
					Description: otherPath, Value: otherPath, Hint: otherPath, Icon: icon(iconSFTPUpload), Disabled: otherPath == "" || busy})
				if other.ready() && !other.isLocal() && state.canTransferArchive(&other.session, other.view) {
					rows.add(components.ContextMenuItem{ID: hitSFTPCompressedSend, Label: messages.SFTPCompressedUpload, Disabled: otherPath == "" || busy})
				}
			} else {
				localDir := ""
				if other.ready() && other.isLocal() {
					localDir = otherPath
				}
				addDownloads(localDir)
				if other != nil && other.ready() && !other.isLocal() {
					rows.add(components.ContextMenuItem{ID: hitSFTPMenuSend, Label: w.transferButtonLabel(side),
						Description: otherPath, Value: otherPath, Hint: otherPath, Icon: icon(iconCopy), Disabled: otherPath == "" || busy})
				}
			}
		case view.localOnly:
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuInsertPath, Label: messages.SFTPInsertPath, Icon: icon(iconTerminal), Disabled: session.term == nil || session.term.shell == nil || busy})
		case local:
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuSend, Label: messages.Tools.SendToServer,
				Description: view.path, Value: view.path, Hint: view.path, Icon: icon(iconSFTPUpload), Disabled: view.path == "" || busy})
			if state.canTransferArchive(session, view) {
				rows.add(components.ContextMenuItem{ID: hitSFTPCompressedSend, Label: messages.SFTPCompressedUpload, Disabled: view.path == "" || busy})
			}
		default:
			addDownloads("")
		}
	}
	if !local && count > 0 {
		if !browserPlatform() && view.sftpFolder.selectedFilesOnly() {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuEdit, Label: messages.Tools.ExtEditButton, Icon: icon(iconExternal), Disabled: busy || !state.externalEditReady()})
			if one && selected.Mode.IsRegular() {
				rows.add(components.ContextMenuItem{ID: hitSFTPEditCopy, Label: messages.Tools.ExtEditCopy, Icon: icon(iconCopy), Disabled: busy})
			}
		}
		rows.separate()
		if one {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuRename, Label: messages.SFTPRename, Icon: icon(iconPencil), Disabled: busy})
		}
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuMove, Label: messages.SFTPMove, Icon: icon(iconFolderOpen), Disabled: busy})
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuChmod, Label: messages.SFTPPermissions, Icon: icon(iconLock), Disabled: busy})
		if one && sftpOwnershipAvailable(session, view) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuChown, Label: messages.SFTPOwnership, Icon: icon(iconWrench), Disabled: busy})
		}
		if _, archive := state.selectedArchive(session, view); archive {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuExtract, Label: messages.Tools.Extract, Icon: icon(iconArchive), Disabled: busy})
		}
		if state.canCompressSFTP(session, view) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuCompress, Label: messages.Tools.Compress, Icon: icon(iconArchive), Disabled: busy || view.extracting})
		}
		rows.separate()
	}
	if local && count > 0 {
		// This computer's files are renamed and read the same way; only their
		// permissions are a platform question.
		if one {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuRename, Label: messages.SFTPRename, Icon: icon(iconPencil), Disabled: busy})
		}
		if localChmodEnabled() {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuChmod, Label: messages.SFTPPermissions, Icon: icon(iconLock), Disabled: busy})
		}
		if state.canCompressSFTP(session, view) {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuCompress, Label: messages.Tools.Compress, Icon: icon(iconArchive), Disabled: busy})
		}
		rows.separate()
	}
	if count > 0 {
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuDelete, Label: messages.SFTPDelete, Icon: icon(iconTrash), Variant: components.ContextMenuItemDestructive, Disabled: busy})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitSFTPNewFile, Label: messages.SFTPNewFile, Icon: icon(iconSFTPNewFile), Disabled: busy})
	rows.add(components.ContextMenuItem{ID: hitSFTPNewDirectory, Label: messages.SFTPNewDirectory, Icon: icon(iconSFTPNewDirectory), Disabled: busy})
	if !local {
		rows.add(components.ContextMenuItem{ID: hitSFTPUpload, Label: messages.SFTPUpload, Icon: icon(iconSFTPUpload), Disabled: busy})
		rows.add(components.ContextMenuItem{ID: hitSFTPUploadDirectory, Label: messages.SFTPUploadDirectory, Icon: icon(iconSFTPUploadDirectory), Disabled: busy})
		if state.canTransferArchive(session, view) {
			state.addCompressedUploads(&rows, busy)
		}
		rows.add(components.ContextMenuItem{ID: hitSFTPNewLink, Label: messages.Tools.TipNewLink, Icon: icon(iconLink), Disabled: busy})
	}
	if count > 0 {
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuCopyFiles, Label: messages.SFTPWindow.CopyFiles, Icon: icon(iconCopy), Disabled: busy || view.active().searching()})
		// Cutting moves this computer's files on the next paste. A server's
		// rows keep the move dialog they always had: a cut there would promise
		// an operation the worker cannot complete on a paste.
		if local {
			rows.add(components.ContextMenuItem{ID: hitSFTPMenuCutFiles, Label: messages.SFTPWindow.CutFiles, Icon: icon(iconScissors), Disabled: busy || view.active().searching()})
		}
	}
	paste := state.sftpPasteReady(view)
	rows.add(components.ContextMenuItem{ID: hitSFTPMenuPasteFiles, Label: messages.SFTPWindow.PasteFiles, Icon: icon(iconPaste), Disabled: busy || view.busy || !paste || view.active().searching() || !local && view.worker == nil})
	if count > 0 {
		rows.add(components.ContextMenuItem{ID: hitSFTPCopyName, Label: messages.SFTPWindow.CopyName, Icon: icon(iconCopy)})
		rows.add(components.ContextMenuItem{ID: hitSFTPCopyPath, Label: messages.SFTPWindow.CopyPath, Icon: icon(iconCopy)})
	} else if view.active().path != "" {
		rows.add(components.ContextMenuItem{ID: hitSFTPCopyCurrentPath, Label: messages.SFTPWindow.CopyCurrentPath, Icon: icon(iconCopy)})
	}
	if !state.elevated && (count > 0 || view.active().path != "") {
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuAskAI, Label: messages.AIPanel.MenuAskFiles, Icon: icon(iconBot)})
	}
	if count > 0 {
		// The dialog describes one entry, or a whole selection by its counts and
		// its total size.
		rows.add(components.ContextMenuItem{ID: hitSFTPProperties, Label: messages.SFTPWindow.PropertiesTitle, Icon: icon(iconInfo)})
	}
	rows.separate()
	if count == 0 && view.detached == nil && (!local || view.localOnly) {
		rows.add(components.ContextMenuItem{
			ID:       hitSFTPMenuLocateFromTerminal,
			Label:    messages.Tools.FilesLocateFromTerminal,
			Icon:     icon(iconLocateFromTerminal),
			Disabled: !state.canLocateSFTPFromTerminal(view),
		})
		rows.add(components.ContextMenuItem{
			ID:       hitSFTPMenuLocateTerminal,
			Label:    messages.Tools.FilesLocateTerminal,
			Icon:     icon(iconTerminal),
			Disabled: !state.canLocateSFTPTerminal(view),
		})
	}
	rows.add(components.ContextMenuItem{ID: hitSFTPMenuRefresh, Label: messages.SFTPRefresh, Icon: icon(iconRefresh), Disabled: busy})
	// The dual-pane manager uses F5 for transfers. In the main window,
	// application and snippet bindings get the key before the file panel.
	refresh := keymap.Chord{Key: gfx.KeyF5}
	if view.detached == nil && (state.moduleWindows.detachedInput || state.chordOwner(refresh, -1) == "") {
		rows.chord(refresh)
	}
	if sudoSFTPAvailable(session, view) {
		label := messages.SFTPSudoEnable
		if view.sudo {
			label = messages.SFTPSudoDisable
		}
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitSFTPMenuSudo, Label: label, Icon: icon(iconLock)})
	}

	if view.extracting {
		protected := view.compressionProtectsSelection(local)
		for index := range rows.count {
			item := &rows.entry(index).item
			if action, ok := sftpMenuAction(item.ID); ok && view.archiveBlocksAction(action, protected) {
				item.Disabled = true
			}
		}
	}
	return rows
}

// chooseSFTPMenu runs a choice of the menu, which closed with it.
func (state *State) chooseSFTPMenu(id gfx.ID) {
	if action, ok := sftpMenuAction(id); ok {
		state.clickSFTP(action)
	}
}

// sftpLinkJumpable reports whether an entry is a symbolic link whose target is
// known and exists, so the menu can offer to leave the link for its target.
func sftpLinkJumpable(entry sftpclient.Entry) bool {
	return entry.IsLink() && !entry.LinkBroken && entry.LinkTarget != ""
}

// sftpLinkDestination is the folder to show for a link in directory: the
// target itself when it is a folder, else the folder that holds it. A relative
// target is relative to the folder of the link.
func sftpLinkDestination(directory string, entry sftpclient.Entry) string {
	target := entry.LinkTarget
	if !path.IsAbs(target) {
		target = path.Join(directory, target)
	}
	target = path.Clean(target)
	if entry.LinkDir {
		return target
	}
	return path.Dir(target)
}
