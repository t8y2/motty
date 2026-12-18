package workbench

import (
	"motty/internal/sshconn"
	"os"
)

type folderSyncErrorRemote struct{ *workbenchSFTPRemote }

func (r folderSyncErrorRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	if directory == "/home/test/docs" {
		return nil, os.ErrNotExist
	}
	return r.workbenchSFTPRemote.ReadDir(directory)
}

func folderSyncInput(shell *fakeShell) string {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return string(shell.input)
}

func folderSyncMarker(session *Session, kind string) string {
	if kind == "C" {
		return string(sshconn.IntegrationCommandStartMarker(session.term.folderToken))
	}
	return "\x1b]133;" + kind + ";motty=" + session.term.folderToken + "\x07"
}
