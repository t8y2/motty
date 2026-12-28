package workbench

import (
	"fmt"
	"path/filepath"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/components"
)

var (
	hitSFTPUploadMenu         = tree.ID(sftpHits, "sftp-upload-menu")
	hitSFTPCompressedFile     = tree.ID(sftpHits, "sftp-compressed-file")
	hitSFTPCompressedFolder   = tree.ID(sftpHits, "sftp-compressed-folder")
	hitSFTPCompressedDownload = tree.ID(sftpHits, "sftp-compressed-download")
	hitSFTPCompressedSend     = tree.ID(sftpHits, "sftp-compressed-send")
)

// The command and SFTP sessions must address the same filesystem as the
// same user. A browser picker also has no native path to pack.
func (state *State) canTransferArchive(session *Session, view *sftpView) bool {
	return session != nil && view != nil && session.hasServer() && !view.localOnly && !view.container && !view.sudo &&
		!session.interactiveOnly && !session.host.interactiveOnly() && session.host.System != sshconn.SystemWindows && session.host.Transfer != transferSCP &&
		state.options.SaveTo == nil && state.options.PickFiles == nil && state.options.PickDirectoryFiles == nil
}

func (state *State) archiveTransferCommand(session *Session, view *sftpView) sftpclient.ArchiveCommand {
	if state.canTransferArchive(session, view) && view.worker != nil {
		if conn := view.fileConnection(session); conn != nil {
			return conn.RunCommand
		}
	}
	return nil
}

func (state *State) pickCompressedUpload(session *Session, view *sftpView, directory bool) {
	run := state.archiveTransferCommand(session, view)
	if run == nil {
		view.errorText = state.messages.SFTPUnavailable
		return
	}
	state.pickNativeUpload(view, directory, run)
}

// automaticArchiveUpload selects folder compression for ordinary uploads when
// the user enabled it. Explicit compressed uploads call archiveTransferCommand
// directly and keep failing when compression is unavailable.
func (state *State) automaticArchiveUpload(session *Session, view *sftpView, recursive bool) (sftpclient.ArchiveCommand, bool) {
	if !state.sftpCompressFolders || !recursive {
		return nil, false
	}
	run := state.archiveTransferCommand(session, view)
	if run == nil {
		return nil, false
	}
	return run, true
}

func (state *State) automaticArchiveUploadForView(view *sftpView, recursive bool) (sftpclient.ArchiveCommand, bool) {
	session, ok := state.sftpSession(view)
	if !ok {
		return nil, false
	}
	return state.automaticArchiveUpload(session, view, recursive)
}

func (view *sftpView) enqueueUpload(local, remote string, recursive bool, run sftpclient.ArchiveCommand) (uint64, bool) {
	return view.enqueueUploadWithFallback(local, remote, recursive, run, false)
}

func (view *sftpView) enqueueUploadWithFallback(local, remote string, recursive bool, run sftpclient.ArchiveCommand, fallback bool) (uint64, bool) {
	if run != nil {
		if fallback {
			if id, ok := view.worker.QueueCompressedUploadWithFallback(local, remote, recursive, run); ok {
				return id, true
			}
		} else {
			return view.worker.QueueCompressedUpload(local, remote, recursive, run)
		}
	}
	return view.worker.QueueUpload(local, remote, recursive, sftpclient.ExistingFail)
}

// queueCompressedUploadBundle queues several local roots as one archive that
// is extracted into remoteDir.
func (state *State) queueCompressedUploadBundle(view *sftpView, locals []string, recursive bool, remoteDir string, run sftpclient.ArchiveCommand) uint64 {
	if view == nil || view.worker == nil || len(locals) < 2 {
		return 0
	}
	for _, local := range locals {
		base := filepath.Base(filepath.Clean(local))
		if _, err := view.remoteFilename(base); err != nil {
			view.errorText = state.sftpNameEncodingError(view, base)
			return 0
		}
	}
	id, queued := view.worker.QueueCompressedUploads(locals, remoteDir, recursive, run)
	if !queued {
		view.errorText = state.messages.SFTPUnavailable
		return 0
	}
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, fmt.Sprintf(state.messages.SFTPItemsFmt, len(locals)))}
	view.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(view)
	return id
}

func (state *State) addCompressedUploads(rows *menuRows, disabled bool) {
	rows.add(components.ContextMenuItem{ID: hitSFTPCompressedFile, Label: state.messages.SFTPCompressedFile, Icon: lucideIcons[iconSFTPUpload], Disabled: disabled})
	rows.add(components.ContextMenuItem{ID: hitSFTPCompressedFolder, Label: state.messages.SFTPCompressedFolder, Icon: lucideIcons[iconSFTPUploadDirectory], Disabled: disabled})
}

func (state *State) uploadMenuRows(view *sftpView) menuRows {
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitSFTPUpload, Label: state.messages.SFTPUploadFile, Icon: lucideIcons[iconSFTPUpload], Disabled: view.busy})
	rows.add(components.ContextMenuItem{ID: hitSFTPUploadDirectory, Label: state.messages.SFTPUploadDirectory + "…", Icon: lucideIcons[iconSFTPUploadDirectory], Disabled: view.busy})
	session, _ := state.sftpSession(view)
	if state.canTransferArchive(session, view) {
		rows.separate()
		state.addCompressedUploads(&rows, view.busy)
	}
	return rows
}
