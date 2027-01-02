package workbench

import (
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

var sftpWindowActionIDs = [...]gfx.ID{hitSFTPOpenEntry, hitSFTPExecute, hitSFTPDownload, hitSFTPDownloadTo, hitSFTPCompressedDownload, hitSFTPSend, hitSFTPEditExternal, hitSFTPReveal, hitSFTPOpenFolder, hitSFTPGoToLink, hitSFTPRename, hitSFTPMove, hitSFTPChmod, hitSFTPChown, hitSFTPExtract, hitSFTPCompress, hitSFTPDelete, hitSFTPNewFile, hitSFTPNewDirectory, hitSFTPUpload, hitSFTPUploadDirectory, hitSFTPCompressedFile, hitSFTPCompressedFolder, hitSFTPCompressedSend, hitSFTPNewLink, hitSFTPProperties, hitSFTPCalculateDirectorySize, hitSFTPSaveLinkAs, hitSFTPEditCopy, hitSFTPMenuSlurm}

func sftpWindowActionIndex(id gfx.ID) int {
	for i, action := range sftpWindowActionIDs {
		if action == id {
			return i
		}
	}
	return -1
}

type sftpWindowAction struct {
	index int
	glyph uint8
	label string
}

type sftpWindowSelection struct {
	valid        bool
	count, index int
	hasDirectory bool
}

func (w *sftpWindow) selectionActions(side int) []sftpWindowAction {
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		return nil
	}
	var actions []sftpWindowAction
	m := w.owner.messages
	folder := tab.folder()
	selection := w.sideSelection(side)
	count, selected := selection.count, selection.index
	local := tab.isLocal()
	add := func(id gfx.ID, glyph uint8, label string) {
		if !tab.supportsFileAction(id) {
			return
		}
		actions = append(actions, sftpWindowAction{sftpWindowActionIndex(id), glyph, label})
	}
	if count == 1 {
		add(hitSFTPOpenEntry, iconFolderOpen, m.SFTPOpen)
	}
	other := w.visibleTabOn(1 - side)
	if local {
		if count == 1 && folder.rows[selected].entry.Mode.IsRegular() {
			add(hitSFTPEditExternal, iconExternal, m.Tools.ExtEditButton)
		}
		if other != nil && other.ready() {
			add(hitSFTPSend, iconSFTPUpload, w.transferButtonLabel(side))
		}
		if count > 0 {
			if count == 1 {
				add(hitSFTPRename, iconPencil, m.SFTPRename)
			}
			if localChmodEnabled() {
				add(hitSFTPChmod, iconLock, m.SFTPPermissions)
			}
			if sftpSelectionCompressible(folder) {
				add(hitSFTPCompress, iconArchive, m.Tools.Compress)
			}
			add(hitSFTPDelete, iconTrash, m.SFTPDelete)
		}
		return actions
	}
	add(hitSFTPDownload, iconDownload, m.SFTPDownload)
	if other != nil && other.ready() && !other.isLocal() {
		add(hitSFTPSend, iconCopy, w.transferButtonLabel(side))
	}
	if !browserPlatform() && count > 0 && !selection.hasDirectory {
		add(hitSFTPEditExternal, iconExternal, m.Tools.ExtEditButton)
	}
	if count == 1 {
		entry := folder.rows[selected].entry
		add(hitSFTPRename, iconPencil, m.SFTPRename)
		if sftpOwnershipAvailable(&tab.session, tab.view) {
			add(hitSFTPChown, iconWrench, m.SFTPOwnership)
		}
		if !entry.IsDir() && archiveKindOf(entry.Name) != archiveNone && tab.session.host.System != sshconn.SystemWindows {
			add(hitSFTPExtract, iconArchive, m.Tools.Extract)
		}
		if !tab.view.approximate && entry.IsLink() {
			add(hitSFTPSaveLinkAs, iconCopy, m.Tools.LinkSaveAs)
		}
	}
	if count > 0 && tab.session.host.System != sshconn.SystemWindows && sftpSelectionCompressible(folder) {
		add(hitSFTPCompress, iconArchive, m.Tools.Compress)
	}
	if count > 0 {
		add(hitSFTPChmod, iconLock, m.SFTPPermissions)
		add(hitSFTPMove, iconFolderOpen, m.SFTPMove)
		add(hitSFTPDelete, iconTrash, m.SFTPDelete)
	}
	return actions
}

// FTP has no shell, ownership API or atomic no-replace rename.
func (tab *sftpPaneTab) supportsFileAction(id gfx.ID) bool {
	if tab.isLocal() || tab.session.host.Protocol != protocolFTP {
		return true
	}
	switch id {
	case hitSFTPRename, hitSFTPMove, hitSFTPChown, hitSFTPNewLink, hitSFTPExecute, hitSFTPMenuSlurm, hitSFTPCutFiles, hitSFTPCompress, hitSFTPExtract, hitSFTPCompressedSend, hitSFTPCompressedDownload, hitSFTPCompressedFile, hitSFTPCompressedFolder:
		return false
	}
	return true
}

func (w *sftpWindow) fileAction(side int, id gfx.ID) {
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil || !tab.supportsFileAction(id) {
		return
	}
	defer w.invalidate()
	w.markSideSelectionChanged(side)
	w.setActiveSide(side)
	local := tab.isLocal()
	view := tab.view
	view.local = local

	if id == hitSFTPCalculateDirectorySize {
		w.owner.calculateSFTPDirectorySize(view)
		return
	}
	if id == hitSFTPProperties {
		folder := tab.folder()
		properties, ok := captureSFTPProperties(folder, local)
		if !ok {
			return
		}
		w.fileProperties.close()
		w.fileProperties = properties
		w.owner.calculateSFTPPropertiesSize(view, folder, &w.fileProperties)
		return
	}
	if w.browse.pending != nil || tab.pendingLocal != "" || (local && view.localBusy) || (!local && (view.busy || !tab.connected())) {
		return
	}
	w.cancelDrag()
	switch id {
	case hitSFTPOpenEntry:
		folder := tab.folder()
		for i := range folder.rows {
			if folder.rows[i].selected {
				w.openEntry(side, i)
				break
			}
		}
	case hitSFTPMenuSlurm:
		w.owner.askSlurmSFTP(&tab.session, view)
	case hitSFTPExecute:
		if !local {
			w.owner.executeRemoteSFTP(&tab.session, view)
		}
	case hitSFTPSend:
		w.queueSelectionFromSide(side)
	case hitSFTPDownloadTo:
		if !local {
			w.owner.downloadSFTPTo(view)
		}
	case hitSFTPCompressedDownload:
		if local {
			return
		}
		run := w.owner.archiveTransferCommand(&tab.session, view)
		if run == nil {
			view.errorText = w.owner.messages.SFTPUnavailable
			return
		}
		if dst := w.visibleTabOn(1 - side); dst.ready() && dst.isLocal() {
			if w.canTransferFrom(side) {
				w.queueSelectionWith(side, run)
			}
		} else {
			w.owner.downloadSFTPWith(view, run)
		}
	case hitSFTPDownload:
		if !local {
			w.owner.downloadSFTP(view)
		}
	case hitSFTPCompressedSend:
		dst := w.visibleTabOn(1 - side)
		if local && dst.ready() && !dst.isLocal() && w.canTransferFrom(side) {
			if run := w.owner.archiveTransferCommand(&dst.session, dst.view); run != nil {
				w.queueSelectionWith(side, run)
			}
		}
	case hitSFTPCompressedFile, hitSFTPCompressedFolder:
		if !local {
			w.owner.pickCompressedUpload(&tab.session, view, id == hitSFTPCompressedFolder)
		}
	case hitSFTPUpload:
		if !local {
			w.owner.uploadSFTP(view)
		}
	case hitSFTPUploadDirectory:
		if !local {
			w.owner.uploadSFTPDirectory(view)
		}
	case hitSFTPNewFile:
		w.owner.openSFTPDialog(view, sftpDialogCreateFile)
	case hitSFTPNewDirectory:
		w.owner.openSFTPDialog(view, sftpDialogCreateDirectory)
	case hitSFTPNewLink:
		if !local {
			w.owner.openSFTPLinkDialog(view)
		}
	case hitSFTPSaveLinkAs:
		w.owner.openSFTPSaveLinkAs(view)
	case hitSFTPEditCopy:
		w.owner.startSFTPEditCopy(view)
	case hitSFTPEditExternal:
		if local {
			w.owner.openLocalExternal(view)
		} else {
			w.owner.startExternalEdit(&tab.session, view)
		}
	case hitSFTPReveal:
		if local {
			w.owner.revealLocalSelected(view)
		}
	case hitSFTPOpenFolder:
		if local && validLocalDirectory(view.lfolder.path) {
			w.owner.openLocalFolder(view.lfolder.path)
		}
	case hitSFTPGoToLink:
		if !local {
			folder := tab.folder()
			for _, row := range folder.rows {
				if row.selected && sftpLinkJumpable(row.entry) {
					w.navigateTab(tab, sftpLinkDestination(folder.path, row.entry))
					break
				}
			}
		}
	case hitSFTPRename:
		w.owner.beginSFTPRename(view)
	case hitSFTPMove:
		if !local {
			w.owner.openSFTPDialog(view, sftpDialogMove)
		}
	case hitSFTPChmod:
		if !local || localChmodEnabled() {
			w.owner.openSFTPDialog(view, sftpDialogChmod)
		}
	case hitSFTPChown:
		if !local && sftpOwnershipAvailable(&tab.session, view) {
			w.owner.openSFTPDialog(view, sftpDialogChown)
		}
	case hitSFTPDelete:
		w.owner.openSFTPDialog(view, sftpDialogDelete)
	case hitSFTPExtract:
		if !local {
			w.owner.openSFTPExtractDialog(view)
		}
	case hitSFTPCompress:
		if !view.extracting && !(local && view.localBusy) {
			w.owner.openSFTPCompressDialog(view)
		}
	}
}
