package workbench

import (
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
		session.host.System != sshconn.SystemWindows && session.host.Transfer != transferSCP &&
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

func (view *sftpView) enqueueUpload(local, remote string, recursive bool, run sftpclient.ArchiveCommand) (uint64, bool) {
	if run != nil {
		return view.worker.QueueCompressedUpload(local, remote, recursive, run)
	}
	return view.worker.QueueUpload(local, remote, recursive, sftpclient.ExistingFail)
}

func (state *State) addCompressedUploads(rows *menuRows, disabled bool) {
	rows.add(components.ContextMenuItem{ID: hitSFTPCompressedFile, Label: state.messages.SFTPCompressedFile, Icon: lucideIcons[iconSFTPUpload], Disabled: disabled})
	rows.add(components.ContextMenuItem{ID: hitSFTPCompressedFolder, Label: state.messages.SFTPCompressedFolder, Icon: lucideIcons[iconSFTPUploadDirectory], Disabled: disabled})
}

func (state *State) uploadMenuRows(view *sftpView) menuRows {
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitSFTPUpload, Label: state.messages.SFTPUploadFile, Icon: lucideIcons[iconSFTPUpload], Disabled: view.busy})
	rows.add(components.ContextMenuItem{ID: hitSFTPUploadDirectory, Label: state.messages.SFTPUploadDirectory + "…", Icon: lucideIcons[iconSFTPUploadDirectory], Disabled: view.busy})
	rows.separate()
	state.addCompressedUploads(&rows, view.busy)
	return rows
}
