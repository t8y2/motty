package workbench

import (
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

var sftpWindowActionIDs = [...]gfx.ID{hitSFTPOpenEntry, hitSFTPDownload, hitSFTPDownloadHere, hitSFTPSend, hitSFTPEditExternal, hitSFTPReveal, hitSFTPOpenFolder, hitSFTPGoToLink, hitSFTPRename, hitSFTPMove, hitSFTPChmod, hitSFTPChown, hitSFTPExtract, hitSFTPCompress, hitSFTPDelete, hitSFTPNewFile, hitSFTPNewDirectory, hitSFTPUpload, hitSFTPUploadDirectory, hitSFTPNewLink, hitSFTPProperties, hitSFTPCalculateDirectorySize, hitSFTPSaveLinkAs}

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

func (w *sftpWindow) selection(local bool) sftpWindowSelection {
	cache := &w.ui.selection[sideIndex(local)]
	if !cache.valid {
		cache.count, cache.index = 0, -1
		cache.hasDirectory = false
		rows := w.folder(local).rows
		for i := range rows {
			if rows[i].selected {
				cache.count++
				cache.index = i
				cache.hasDirectory = cache.hasDirectory || rows[i].entry.IsDir()
			}
		}
		cache.valid = true
	}
	return *cache
}

func (w *sftpWindow) selectionChanged(local bool) { w.ui.selection[sideIndex(local)].valid = false }

func (w *sftpWindow) selectionActions(local bool) []sftpWindowAction {
	var actions []sftpWindowAction
	m := w.owner.messages
	folder := w.folder(local)
	selection := w.selection(local)
	count, selected := selection.count, selection.index
	add := func(id gfx.ID, glyph uint8, label string) {
		actions = append(actions, sftpWindowAction{sftpWindowActionIndex(id), glyph, label})
	}
	if count == 1 {
		add(hitSFTPOpenEntry, iconFolderOpen, m.SFTPOpen)
	}
	if local {
		if count == 1 && folder.rows[selected].entry.Mode.IsRegular() {
			add(hitSFTPEditExternal, iconExternal, m.Tools.ExtEditButton)
		}
		add(hitSFTPSend, iconSFTPUpload, m.Tools.SendToServer)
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
	add(hitSFTPDownloadHere, iconFileDown, m.Tools.DownloadHere)
	if count > 0 && !selection.hasDirectory {
		add(hitSFTPEditExternal, iconExternal, m.Tools.ExtEditButton)
	}
	if count == 1 {
		entry := folder.rows[selected].entry
		add(hitSFTPRename, iconPencil, m.SFTPRename)
		if sftpOwnershipAvailable(&w.session, w.view) {
			add(hitSFTPChown, iconWrench, m.SFTPOwnership)
		}
		if !entry.IsDir() && archiveKindOf(entry.Name) != archiveNone && w.session.host.System != sshconn.SystemWindows {
			add(hitSFTPExtract, iconArchive, m.Tools.Extract)
		}
		if !w.view.approximate && entry.IsLink() {
			add(hitSFTPSaveLinkAs, iconCopy, m.Tools.LinkSaveAs)
		}
	}
	if count > 0 && w.session.host.System != sshconn.SystemWindows && sftpSelectionCompressible(folder) {
		add(hitSFTPCompress, iconArchive, m.Tools.Compress)
	}
	if count > 0 {
		add(hitSFTPChmod, iconLock, m.SFTPPermissions)
		add(hitSFTPMove, iconFolderOpen, m.SFTPMove)
		add(hitSFTPDelete, iconTrash, m.SFTPDelete)
	}
	return actions
}

func (w *sftpWindow) fileAction(local bool, id gfx.ID) {
	defer w.invalidate()
	w.selectionChanged(local)
	w.activeLocal, w.view.local = local, local
	if id == hitSFTPCalculateDirectorySize {
		w.owner.calculateSFTPDirectorySize(w.view)
		return
	}
	if id == hitSFTPProperties {
		folder := w.folder(local)
		properties, ok := captureSFTPProperties(folder, local)
		if !ok {
			return
		}
		w.fileProperties.close()
		w.fileProperties = properties
		w.owner.calculateSFTPPropertiesSize(w.view, folder, &w.fileProperties)
		return
	}
	if w.browse.pending != nil || w.pendingLocal != "" || local && w.view.localBusy || !local && (w.view.busy || !w.connected()) {
		return
	}
	w.cancelDrag()
	switch id {
	case hitSFTPOpenEntry:
		for i := range w.folder(local).rows {
			if w.folder(local).rows[i].selected {
				w.openEntry(local, i)
				break
			}
		}
	case hitSFTPSend:
		w.queueSelection(true)
	case hitSFTPDownloadHere:
		w.queueSelection(false)
	case hitSFTPDownload:
		if !local {
			w.owner.downloadSFTP(w.view)
			w.localRefresh = true
		}
	case hitSFTPUpload:
		if !local {
			w.owner.uploadSFTP(w.view)
		}
	case hitSFTPUploadDirectory:
		if !local {
			w.owner.uploadSFTPDirectory(w.view)
		}
	case hitSFTPNewFile:
		w.owner.openSFTPDialog(w.view, sftpDialogCreateFile)
	case hitSFTPNewDirectory:
		w.owner.openSFTPDialog(w.view, sftpDialogCreateDirectory)
	case hitSFTPNewLink:
		if !local {
			w.owner.openSFTPLinkDialog(w.view)
		}
	case hitSFTPSaveLinkAs:
		w.owner.openSFTPSaveLinkAs(w.view)
	case hitSFTPEditExternal:
		if local {
			w.owner.openLocalExternal(w.view)
		} else {
			w.owner.startExternalEdit(&w.session, w.view)
		}
	case hitSFTPReveal:
		if local {
			w.owner.revealLocalSelected(w.view)
		}
	case hitSFTPOpenFolder:
		if local && validLocalDirectory(w.view.lfolder.path) {
			w.owner.openLocalFolder(w.view.lfolder.path)
		}
	case hitSFTPGoToLink:
		if !local {
			for _, row := range w.folder(false).rows {
				if row.selected && sftpLinkJumpable(row.entry) {
					w.navigate(false, sftpLinkDestination(w.folder(false).path, row.entry))
					break
				}
			}
		}
	case hitSFTPRename:
		w.owner.beginSFTPRename(w.view)
	case hitSFTPMove:
		if !local {
			w.owner.openSFTPDialog(w.view, sftpDialogMove)
		}
	case hitSFTPChmod:
		if !local || localChmodEnabled() {
			w.owner.openSFTPDialog(w.view, sftpDialogChmod)
		}
	case hitSFTPChown:
		if !local && sftpOwnershipAvailable(&w.session, w.view) {
			w.owner.openSFTPDialog(w.view, sftpDialogChown)
		}
	case hitSFTPDelete:
		w.owner.openSFTPDialog(w.view, sftpDialogDelete)
	case hitSFTPExtract:
		if !local {
			w.owner.openSFTPExtractDialog(w.view)
		}
	case hitSFTPCompress:
		if !w.view.extracting && !(local && w.view.localBusy) {
			w.owner.openSFTPCompressDialog(w.view)
		}
	}
}
