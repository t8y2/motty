package workbench

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

// A copy is a single bounded read. Never register it as an externalEdit:
// that would watch local saves, send them back and remove the file on close.
// The bound sits above the external edit's: a copy is never sent back, so the
// limit only guards memory (see sftpclient.MaxOpenDocumentBytes).
func (state *State) startSFTPEditCopy(view *sftpView) {
	entry, ok := state.selectedSFTPEntry(view)
	if !ok || view.local || view.busy || !entry.Mode.IsRegular() || browserPlatform() {
		return
	}
	if view.worker == nil || !view.worker.OpenDocument(path.Join(view.path, entry.Name), sftpclient.MaxOpenDocumentBytes) {
		view.errorText = state.messages.SFTPUnavailable
		return
	}
	view.busy = true
	view.operation = sftpclient.OperationOpenDocument
	view.editCopyEditor = state.configuredFileEditor()
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPEditOpeningFmt, view.displayFilename(entry.Name))}
	view.errorText = ""
}

func (state *State) saveSFTPEditCopy(view *sftpView, remote string, data []byte) {
	editor := view.editCopyEditor
	m := &state.messages.Tools
	name, extension := state.editCopyNames.Suggest(remote, state.wallNow().Local())
	local, err := state.options.SaveFile(app.SaveFileOptions{
		Title: m.ExtEditCopySaveTitle, SuggestedName: name, DefaultExtension: extension,
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && local == "" {
		view.status = sftpStatus{text: state.messages.SFTPCanceled}
		return
	}
	fail := func(reason string) {
		view.status = sftpStatus{}
		view.errorText = fmt.Sprintf(m.ExtEditCopyFailedFmt, safeLocalName(remote), reason)
		state.fileOpenNotice(view.detached, m.ExtEditCopy, view.errorText, components.ToastError)
	}
	if err != nil {
		fail(err.Error())
		return
	}
	// Other windows can also have edits whose folders disappear on close.
	var temporary []string
	for _, member := range state.dropStates() {
		if member == nil {
			continue
		}
		for _, edit := range member.edits.list {
			temporary = append(temporary, edit.dir)
		}
	}
	go func() {
		for _, dir := range temporary {
			if isSFTPSubpath(true, dir, local) || sameDirectoryTreeLocation(true, dir, filepath.Dir(local)) {
				state.aiPost(func(*State) { fail(m.ExtEditCopyNewFile) })
				return
			}
		}
		err := writeEditCopy(local, data)
		state.aiPost(func(*State) {
			if errors.Is(err, os.ErrExist) {
				fail(fmt.Sprintf(m.ExtEditCopyExistsFmt, local))
				return
			}
			if err != nil {
				fail(err.Error())
				return
			}
			state.refreshLocalViewsForDownload(local)
			view.status = sftpStatus{text: fmt.Sprintf(m.ExtEditCopySavedFmt, local)}
			if err := state.openWithEditor(editor, local, view.detached); err != nil {
				reason := err.Error()
				if isExecutablePathError(err) {
					reason = m.ExtEditRefused
				}
				view.errorText = fmt.Sprintf(m.ExtEditOpenFailedFmt, local, reason)
				state.fileOpenNotice(view.detached, m.ExtEditCopy, view.errorText, components.ToastError)
				return
			}
			state.fileOpenNotice(view.detached, m.ExtEditCopy, view.status.text, components.ToastSuccess)
		})
	}()
}

// Create exclusively even if a file appeared while the picker was open.
func writeEditCopy(local string, data []byte) error {
	file, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	created, statErr := file.Stat()
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil && statErr == nil {
		if current, statErr := os.Lstat(local); statErr == nil && os.SameFile(created, current) {
			_ = os.Remove(local)
		}
	}
	return err
}
