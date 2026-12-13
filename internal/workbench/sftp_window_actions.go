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
	// A pane can swap folders without a selection change of its own: the left
	// pane moves between this computer and a server. Drop an index past the
	// rows it was counted on instead of indexing out of range.
	if cache.valid && (cache.index >= len(w.folder(local).rows) || cache.index < -1) {
		cache.valid = false
	}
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
	remote, view := w.paneRemote(local), w.paneView(local)
	selection := w.selection(local)
	count, selected := selection.count, selection.index
	add := func(id gfx.ID, glyph uint8, label string) {
		actions = append(actions, sftpWindowAction{sftpWindowActionIndex(id), glyph, label})
	}
	if count == 1 {
		add(hitSFTPOpenEntry, iconFolderOpen, m.SFTPOpen)
	}
	if !remote {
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
	if !w.paneRemote(!local) {
		add(hitSFTPDownload, iconDownload, m.SFTPDownload)
		add(hitSFTPDownloadHere, iconFileDown, m.Tools.DownloadHere)
	}
	if count > 0 && !selection.hasDirectory {
		add(hitSFTPEditExternal, iconExternal, m.Tools.ExtEditButton)
	}
	if count == 1 {
		entry := folder.rows[selected].entry
		add(hitSFTPRename, iconPencil, m.SFTPRename)
		if sftpOwnershipAvailable(w.paneSession(local), view) {
			add(hitSFTPChown, iconWrench, m.SFTPOwnership)
		}
		if !entry.IsDir() && archiveKindOf(entry.Name) != archiveNone && w.paneSession(local).host.System != sshconn.SystemWindows {
			add(hitSFTPExtract, iconArchive, m.Tools.Extract)
		}
		if !w.view.approximate && entry.IsLink() {
			add(hitSFTPSaveLinkAs, iconCopy, m.Tools.LinkSaveAs)
		}
	}
	if count > 0 && w.paneSession(local).host.System != sshconn.SystemWindows && sftpSelectionCompressible(folder) {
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
	remote, view, session := w.paneRemote(local), w.paneView(local), w.paneSession(local)
	w.selectionChanged(local)
	w.setActivePane(local)
	if id == hitSFTPCalculateDirectorySize {
		w.owner.calculateSFTPDirectorySize(view)
		return
	}
	if id == hitSFTPProperties {
		folder := w.folder(local)
		properties, ok := captureSFTPProperties(folder, !remote)
		if !ok {
			return
		}
		w.fileProperties.close()
		w.fileProperties = properties
		w.owner.calculateSFTPPropertiesSize(view, folder, &w.fileProperties)
		return
	}
	if w.browse.pending != nil || !remote && w.pendingLocal != "" || remote && (view.busy || !w.paneConnected(local)) {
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
		w.queueSelection(local)
	case hitSFTPDownloadHere:
		w.queueSelection(local)
	case hitSFTPDownload:
		if remote && !w.paneRemote(!local) {
			w.owner.downloadSFTP(view)
			w.localRefresh = true
		}
	case hitSFTPUpload:
		if remote && view.worker != nil {
			w.owner.uploadSFTP(view)
		}
	case hitSFTPUploadDirectory:
		if remote && view.worker != nil {
			w.owner.uploadSFTPDirectory(view)
		}
	case hitSFTPNewFile:
		w.owner.openSFTPDialog(view, sftpDialogCreateFile)
	case hitSFTPNewDirectory:
		w.owner.openSFTPDialog(view, sftpDialogCreateDirectory)
	case hitSFTPNewLink:
		if remote {
			w.owner.openSFTPLinkDialog(view)
		}
	case hitSFTPSaveLinkAs:
		w.owner.openSFTPSaveLinkAs(w.view)
	case hitSFTPEditExternal:
		if !remote {
			w.owner.openLocalExternal(view)
		} else {
			w.owner.startExternalEdit(session, view)
		}
	case hitSFTPReveal:
		if !remote {
			w.owner.revealLocalSelected(view)
		}
	case hitSFTPOpenFolder:
		if !remote && validLocalDirectory(view.lfolder.path) {
			w.owner.openLocalFolder(view.lfolder.path)
		}
	case hitSFTPGoToLink:
		if remote {
			for _, row := range w.folder(local).rows {
				if row.selected && sftpLinkJumpable(row.entry) {
					w.navigate(local, sftpLinkDestination(w.folder(local).path, row.entry))
					break
				}
			}
		}
	case hitSFTPRename:
		w.owner.beginSFTPRename(view)
	case hitSFTPMove:
		if remote {
			w.owner.openSFTPDialog(view, sftpDialogMove)
		}
	case hitSFTPChmod:
		if remote || localChmodEnabled() {
			w.owner.openSFTPDialog(view, sftpDialogChmod)
		}
	case hitSFTPChown:
		if remote && sftpOwnershipAvailable(session, view) {
			w.owner.openSFTPDialog(view, sftpDialogChown)
		}
	case hitSFTPDelete:
		w.owner.openSFTPDialog(view, sftpDialogDelete)
	case hitSFTPExtract:
		if remote {
			w.owner.openSFTPExtractDialog(view)
		}
	case hitSFTPCompress:
		if !view.extracting && (remote || !view.localBusy) {
			w.owner.openSFTPCompressDialog(view)
		}
	}
}
