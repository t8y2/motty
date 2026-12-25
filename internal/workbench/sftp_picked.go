package workbench

import (
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/sftpclient"
)

// pickedFile is a file the page picked through its own dialog. It has no path:
// a browser grants the chosen contents, and the transfer engine reads them
// through this adapter as if they were a local file.
type pickedFile struct {
	file app.FileRef
}

// pickedFileChunk is one read request. Large enough to keep the number of
// Promise round trips small, small enough not to hold a big file twice.
const pickedFileChunk = 1 << 20

func (picked *pickedFile) open() (io.ReadCloser, error) {
	return &pickedFileReader{file: picked.file}, nil
}

type pickedFileReader struct {
	file   app.FileRef
	offset int64
	buffer []byte
}

func (reader *pickedFileReader) Read(p []byte) (int, error) {
	for len(reader.buffer) == 0 {
		if reader.offset >= reader.file.Size() {
			return 0, io.EOF
		}
		length := int64(pickedFileChunk)
		if remaining := reader.file.Size() - reader.offset; remaining < length {
			length = remaining
		}
		done := make(chan struct{})
		var data []byte
		var readErr error
		if err := reader.file.Read(reader.offset, int(length), func(chunk []byte, err error) {
			data, readErr = chunk, err
			close(done)
		}); err != nil {
			return 0, err
		}
		// A browser answers through a Promise on the page's event loop; the
		// transfer runs on the worker's goroutine, so waiting here leaves the
		// loop free to settle it.
		<-done
		if readErr != nil {
			return 0, readErr
		}
		if len(data) == 0 {
			return 0, io.EOF
		}
		reader.buffer = data
	}
	n := copy(p, reader.buffer)
	reader.buffer = reader.buffer[n:]
	reader.offset += int64(n)
	return n, nil
}

func (reader *pickedFileReader) Close() error { return nil }

// pickedSinkWriter is a save destination the page chose. The transfer writes
// through it; writes are sequential, and each waits for the browser's Promise
// so a failure reaches the transfer instead of being dropped.
type pickedSinkWriter struct {
	sink *app.FileSink
}

func (writer *pickedSinkWriter) Write(p []byte) (int, error) {
	done := make(chan struct{})
	var writeErr error
	if err := writer.sink.Write(p, func(err error) {
		writeErr = err
		close(done)
	}); err != nil {
		return 0, err
	}
	<-done
	if writeErr != nil {
		return 0, writeErr
	}
	return len(p), nil
}

// pickSFTPUpload asks the page's file dialog for files to upload.
func (state *State) pickSFTPUpload(view *sftpView) {
	messages := state.messages
	err := state.options.PickFiles(app.OpenFileOptions{Title: messages.SFTPUploadTitle, AllowMultiple: true}, func(files []app.FileRef, err error) {
		state.aiPost(func(state *State) {
			state.queuePickedPageUploads(view, files, err)
		})
	})
	if state.handleSFTPPickerError(view, err, messages.SFTPUploadCanceled) {
		return
	}
}

func (state *State) queuePickedPageUploads(view *sftpView, files []app.FileRef, err error) {
	if state.handleSFTPPickerError(view, err, state.messages.SFTPUploadCanceled) {
		return
	}
	if len(files) == 0 {
		view.status = state.messages.SFTPUploadCanceled
		return
	}
	state.queuePickedPageUploadsNow(view, files)
}

func (state *State) queuePickedPageUploadsNow(view *sftpView, files []app.FileRef) {
	var firstError string
	var batch []uint64
	for _, file := range files {
		if file.IsDir() {
			if firstError == "" {
				firstError = state.messages.SFTPUploadDirectoryInBrowser
			}
			continue
		}
		if id := state.queuePickedSFTPUpload(view, file); id == 0 && firstError == "" {
			firstError = view.errorText
		} else if id != 0 {
			batch = append(batch, id)
		}
	}
	view.recordUploadBatch(batch)
	view.errorText = firstError
}

// queuePickedSFTPUpload queues one picked file into the folder the view shows.
func (state *State) queuePickedSFTPUpload(view *sftpView, file app.FileRef) uint64 {
	name, err := view.remoteFilename(file.Name())
	if err != nil {
		view.errorText = state.sftpNameEncodingError(view, file.Name())
		return 0
	}
	remotePath := path.Join(view.path, name)
	picked := &pickedFile{file: file}
	id, queued := view.worker.QueueUploadContent(name, remotePath, file.Size(), time.Now(), picked.open, sftpclient.ExistingFail)
	if !queued {
		view.errorText = state.messages.SFTPUnavailable
		return 0
	}
	view.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, file.Name())
	view.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(view)
	return id
}

// downloadSFTPToPage saves the selection through the page's save dialog. A
// browser has no folder destination, so a folder in the selection is refused
// before anything is asked.
func (state *State) downloadSFTPToPage(view *sftpView, selected []sftpRow) {
	folders := 0
	for index := range selected {
		if selected[index].entry.IsDir() {
			folders++
		}
	}
	if folders > 0 && len(selected) > 1 {
		// One browser save dialog saves one file; several selected items with a
		// folder among them have no single archive name.
		view.errorText = state.messages.SFTPDownloadDirectoryInBrowser
		return
	}
	messages := state.messages
	if folders == 1 {
		state.downloadSFTPFolderToPage(view, selected[0])
		return
	}
	for index := range selected {
		entry := selected[index].entry
		name := selected[index].filenameLabel()
		extension := ""
		if dot := path.Ext(name); len(dot) > 1 {
			extension = dot[1:]
		}
		err := state.options.SaveTo(app.SaveFileOptions{
			Title: messages.SFTPSaveTitle, SuggestedName: name, DefaultExtension: extension,
		}, func(sink *app.FileSink, err error) {
			if sink == nil || err != nil {
				state.aiPost(func(state *State) {
					state.handleSFTPPickerError(view, err, messages.SFTPSaveCanceled)
				})
				return
			}
			state.aiPost(func(state *State) {
				state.queuePickedSFTPDownload(view, entry, sink)
			})
		})
		if state.handleSFTPPickerError(view, err, messages.SFTPSaveCanceled) {
			return
		}
	}
}

// downloadSFTPFolderToPage saves a remote folder as one zip archive through
// the page's save dialog.
func (state *State) downloadSFTPFolderToPage(view *sftpView, row sftpRow) {
	messages := state.messages
	name := row.filenameLabel() + ".zip"
	err := state.options.SaveTo(app.SaveFileOptions{
		Title: messages.SFTPSaveTitle, SuggestedName: name, DefaultExtension: "zip",
	}, func(sink *app.FileSink, err error) {
		if sink == nil || err != nil {
			state.aiPost(func(state *State) {
				state.handleSFTPPickerError(view, err, messages.SFTPSaveCanceled)
			})
			return
		}
		state.aiPost(func(state *State) {
			state.queuePickedSFTPFolderDownload(view, row.entry, sink)
		})
	})
	if state.handleSFTPPickerError(view, err, messages.SFTPSaveCanceled) {
		return
	}
}

// queuePickedSFTPFolderDownload streams a remote folder as an archive into the
// sink the user chose.
func (state *State) queuePickedSFTPFolderDownload(view *sftpView, entry sftpclient.Entry, sink *app.FileSink) {
	writer := &pickedSinkWriter{sink: sink}
	var id uint64
	ready := make(chan struct{})
	id, queued := view.worker.QueueZipDownload(path.Join(view.path, entry.Name), writer, func(err error) {
		<-ready
		skipped := isPickedDownloadSkipped(view.worker, id)
		state.aiPost(func(state *State) {
			state.finishPickedSFTPDownload(view, sink, err, skipped)
		})
	})
	close(ready)
	if !queued {
		_ = sink.Abort(func(error) {})
		view.errorText = state.messages.SFTPUnavailable
		return
	}
	view.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, view.displayFilename(entry.Name))
	view.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(view)
}

// queuePickedSFTPDownload streams one remote file into the sink the user chose.
func (state *State) queuePickedSFTPDownload(view *sftpView, entry sftpclient.Entry, sink *app.FileSink) {
	writer := &pickedSinkWriter{sink: sink}
	var id uint64
	ready := make(chan struct{})
	id, queued := view.worker.QueueDownloadTo(path.Join(view.path, entry.Name), writer, func(err error) {
		<-ready
		skipped := isPickedDownloadSkipped(view.worker, id)
		state.aiPost(func(state *State) {
			state.finishPickedSFTPDownload(view, sink, err, skipped)
		})
	})
	close(ready)
	if !queued {
		_ = sink.Abort(func(error) {})
		view.errorText = state.messages.SFTPUnavailable
		return
	}
	view.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, view.displayFilename(entry.Name))
	view.errorText = ""
	state.transfers.host = nil
	state.openTransferCenterForQueued()
	state.refreshSFTPTransfers(view)
}

func isPickedDownloadSkipped(worker *sftpclient.Worker, id uint64) bool {
	if worker == nil || id == 0 {
		return false
	}
	for _, snapshot := range worker.Transfers(nil) {
		if snapshot.ID == id {
			return snapshot.Skipped.Files > 0 && snapshot.FilesTotal == 1 && snapshot.BytesTotal == 0 && snapshot.BytesDone == 0
		}
	}
	return false
}

// finishPickedSFTPDownload commits the saved file, or discards it when the
// transfer did not complete or was skipped: a stopped, broken, or skipped
// download leaves no file.
func (state *State) finishPickedSFTPDownload(view *sftpView, sink *app.FileSink, transferErr error, skipped bool) {
	settle := func(err error) {
		if err != nil {
			view.errorText = fmt.Sprintf(state.messages.SFTPErrorFmt, err)
		}
	}
	if transferErr != nil || skipped {
		settle(sink.Abort(settle))
		return
	}
	settle(sink.Close(settle))
}

// pickSFTPUploadDirectory asks the page's directory input for a folder and
// queues every file in it under the folder's own name.
func (state *State) pickSFTPUploadDirectory(view *sftpView) {
	messages := state.messages
	err := state.options.PickDirectoryFiles(app.OpenDirectoryOptions{Title: messages.SFTPUploadDirectoryTitle}, func(files []app.FileRef, err error) {
		state.aiPost(func(state *State) {
			state.queuePickedPageUploadTree(view, files, err)
		})
	})
	if state.handleSFTPPickerError(view, err, messages.SFTPUploadCanceled) {
		return
	}
}

// queuePickedPageUploadTree queues the files of a folder the page picked. Each
// file carries its relative path, starting with the folder's name, so the
// remote tree mirrors the chosen folder; the worker creates the folders.
func (state *State) queuePickedPageUploadTree(view *sftpView, files []app.FileRef, err error) {
	if state.handleSFTPPickerError(view, err, state.messages.SFTPUploadCanceled) {
		return
	}
	if len(files) == 0 {
		view.status = state.messages.SFTPUploadCanceled
		return
	}
	state.queuePickedPageUploadTreeNow(view, files)
}

func (state *State) queuePickedPageUploadTreeNow(view *sftpView, files []app.FileRef) {
	var firstError string
	var batch []uint64
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		relative := strings.ReplaceAll(file.RelPath(), "\\", "/")
		if relative == "" {
			relative = file.Name()
		}
		segments := strings.Split(relative, "/")
		encoded := make([]string, 0, len(segments))
		nameError := ""
		for _, segment := range segments {
			if segment == "" || segment == "." || segment == ".." {
				nameError = state.messages.SFTPErrRenameInvalid
				break
			}
			name, err := view.remoteFilename(segment)
			if err != nil {
				nameError = state.sftpNameEncodingError(view, segment)
				break
			}
			encoded = append(encoded, name)
		}
		if nameError != "" {
			if firstError == "" {
				firstError = nameError
			}
			continue
		}
		remotePath := path.Join(append([]string{view.path}, encoded...)...)
		picked := &pickedFile{file: file}
		id, queued := view.worker.QueueUploadContentTree(file.Name(), remotePath, file.Size(), time.Now(), picked.open, sftpclient.ExistingFail)
		if !queued {
			if firstError == "" {
				firstError = state.messages.SFTPUnavailable
			}
			continue
		}
		batch = append(batch, id)
	}
	if len(batch) > 0 {
		view.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, files[0].Name())
		state.transfers.host = nil
		state.openTransferCenterForQueued()
		state.refreshSFTPTransfers(view)
	}
	view.recordUploadBatch(batch)
	view.errorText = firstError
}
