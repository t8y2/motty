package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

type aiUploadFile struct {
	path     string
	name     string
	size     int64
	modified time.Time
	info     os.FileInfo
	// picked is a browser file chosen for upload; its bytes have no path.
	picked *app.FileRef
}

var _ gate.SelectedUploader = (*aiBackend)(nil)

func (backend *aiBackend) SelectedFileName(id string) (string, bool) {
	file, ok := backend.uploads[id]
	return file.name, ok
}

func (backend *aiBackend) UploadSelected(ctx context.Context, args tools.SelectedUploadArgs) (gate.Transfer, error) {
	file, ok := backend.uploads[args.FileID]
	if !ok {
		return gate.Transfer{}, errors.New("file was not selected for this request")
	}
	if file.picked == nil {
		info, err := os.Lstat(file.path)
		if err != nil {
			return gate.Transfer{}, err
		}
		if file.info == nil || !info.Mode().IsRegular() || info.Size() != file.size || !info.ModTime().Equal(file.modified) || !os.SameFile(info, file.info) {
			return gate.Transfer{}, errors.New("selected local file changed; select it again")
		}
	} else if file.picked.Size() != file.size {
		return gate.Transfer{}, errors.New("selected local file changed; select it again")
	}
	type connection struct {
		conn     Connection
		transfer transferMode
	}
	target, err := aiCall(backend.state, ctx, func() (connection, error) {
		session, err := backend.session(args.Session)
		if err != nil {
			return connection{}, err
		}
		if !session.hasServer() || session.conn == nil || session.phase != sshconn.PhaseConnected {
			return connection{}, errors.New(errSFTPNeedsSSH)
		}
		return connection{conn: session.conn, transfer: session.host.Transfer}, nil
	})
	if err != nil {
		return gate.Transfer{}, err
	}
	policy := sftpclient.ExistingFail
	switch args.Existing {
	case "replace":
		policy = sftpclient.ExistingReplace
	case "resume":
		policy = sftpclient.ExistingResume
	}
	var worker *sftpclient.Worker
	var id uint64
	worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		return openRemoteFiles(target.conn, target.transfer)
	}, func() {
		if backend.uploadRun == nil {
			return
		}
		for _, snapshot := range worker.Transfers(nil) {
			// A transfer that is running before its size is known reports no
			// progress: "0 B" without a total is not what the user is waiting for,
			// and the first sized snapshot follows.
			if snapshot.State != sftpclient.TransferRunning || snapshot.BytesTotal <= 0 {
				continue
			}
			progress := formatBytes(snapshot.BytesDone) + " / " + formatBytes(snapshot.BytesTotal)
			backend.state.aiPost(func(state *State) {
				state.withAIRunSlot(backend.uploadRun, func() {
					if state.ai.run != backend.uploadRun {
						return
					}
					for index := len(state.ai.items) - 1; index >= 0; index-- {
						item := &state.ai.items[index]
						if item.kind == aiTool && item.call.Name == tools.NameUploadSelected && item.status == aiToolRunning {
							item.result = progress
							break
						}
					}
				})
			})
			break
		}
	})
	defer worker.Close()
	var queued bool
	if file.picked != nil {
		picked := &pickedFile{file: *file.picked}
		id, queued = worker.QueueUploadContent(file.name, args.RemotePath, file.size, file.modified, picked.open, policy)
	} else {
		id, queued = worker.QueueUpload(file.path, args.RemotePath, false, policy)
	}
	if !queued {
		return gate.Transfer{}, errors.New("upload queue is unavailable")
	}
	for {
		select {
		case <-ctx.Done():
			worker.CancelTransfer(id)
			return gate.Transfer{}, ctx.Err()
		case result := <-worker.Results():
			if result.TransferID != id {
				continue
			}
			if result.Err != nil {
				return gate.Transfer{}, result.Err
			}
			return gate.Transfer{ID: strconv.FormatUint(id, 10), Session: args.Session, Direction: "upload", LocalPath: file.name, RemotePath: args.RemotePath, State: "completed", BytesDone: result.Bytes, BytesTotal: result.Bytes, FilesDone: 1, FilesTotal: 1}, nil
		}
	}
}

func (state *State) aiPickUploads() {
	if state.ai.mode != agent.ModeAgent {
		state.ai.notice = state.messages.AIPanel.UploadNeedsAgent
		return
	}
	if state.options.PickFiles != nil {
		state.aiPickUploadFiles()
		return
	}
	paths, err := state.options.OpenFiles(app.OpenFileOptions{Title: state.messages.AIPanel.UploadPickerTitle, AllowMultiple: true})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		return
	}
	if err != nil {
		state.ai.notice = fmt.Sprintf(state.messages.AIPanel.AttachFailedFmt, state.messages.AIPanel.Upload, err)
		return
	}
	room := state.aiAttachRoom(len(paths))
	if room == 0 {
		return
	}
	paths = append([]string(nil), paths[:room]...)
	slotUID := state.ensureActiveAISlotUID()
	state.ai.attaching += len(paths)
	go func() {
		loaded := make([]aiLoaded, len(paths))
		for index, path := range paths {
			loaded[index].path, loaded[index].upload = path, true
			info, err := os.Lstat(path)
			if err == nil && !info.Mode().IsRegular() {
				err = errors.New("only regular files can be uploaded")
			}
			loaded[index].err = err
			if err == nil {
				loaded[index].file.Name = filepath.Base(path)
				loaded[index].size, loaded[index].modified = info.Size(), info.ModTime()
				loaded[index].info = info
			}
		}
		state.aiPost(func(state *State) { state.aiAttachedInSlot(slotUID, loaded) })
	}()
}

// aiPickUploadFiles picks files for upload in a page, which grants their
// contents rather than a path. The transfer engine reads them through a
// FileRef adapter; an upload never reopens them after the page is gone.
func (state *State) aiPickUploadFiles() {
	m := state.messages.AIPanel
	slotUID := state.ensureActiveAISlotUID()
	err := state.options.PickFiles(app.OpenFileOptions{Title: m.UploadPickerTitle, AllowMultiple: true}, func(files []app.FileRef, err error) {
		state.aiPost(func(state *State) {
			state.withAISlotUID(slotUID, func() {
				if errors.Is(err, app.ErrCanceled) || err == nil && len(files) == 0 {
					return
				}
				if err != nil {
					state.ai.notice = fmt.Sprintf(m.AttachFailedFmt, m.Upload, err)
					return
				}
				room := state.aiAttachRoom(len(files))
				if room == 0 {
					return
				}
				files = files[:room]
				loaded := make([]aiLoaded, len(files))
				for index, file := range files {
					ref := file
					loaded[index] = aiLoaded{upload: true, size: file.Size(), modified: time.Now(), picked: &ref}
					loaded[index].file.Name = file.Name()
					if file.IsDir() {
						loaded[index].err = errors.New("only regular files can be uploaded")
					}
				}
				state.ai.attaching += len(loaded)
				state.aiAttached(loaded)
			})
		})
	})
	if err != nil {
		state.ai.notice = fmt.Sprintf(m.AttachFailedFmt, m.Upload, err)
	}
}
