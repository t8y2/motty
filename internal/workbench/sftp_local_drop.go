package workbench

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

var errLocalCopyInside = errors.New("cannot copy a directory into itself")

// copyLocalDrop keeps the destination the user saw at drop time. The platform
// owns the paths slice and the panel can change folders while the disk is busy.
func (state *State) copyLocalDrop(view *sftpView, paths []string, dir string) {
	paths = slices.Clone(paths)
	view.localBusy = true
	view.errorText = ""
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPCopyingCountFmt, len(paths))}
	go func() {
		copied := 0
		var failed string
		var firstErr error
		for _, source := range paths {
			if err := copyDroppedPath(source, dir); err != nil {
				if firstErr == nil {
					failed, firstErr = filepath.Base(source), err
				}
				continue
			}
			copied++
		}
		state.aiPost(func(state *State) {
			if _, ok := state.sftpSession(view); !ok {
				return
			}
			view.localBusy = false
			if view.local && view.lfolder.navigation.id == 0 && sameSFTPPath(true, view.lfolder.path, dir) {
				state.refreshLocalDirectory(view)
			}
			view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPCopiedCountFmt, copied, dir)}
			if firstErr != nil {
				view.errorText = failed + ": " + state.localFileError(firstErr)
				state.fileOpenNotice(nil, state.messages.SFTPWindow.CopyFiles, view.errorText, components.ToastError)
			}
		})
	}()
}

// Create each entry exclusively, including the top folder. A drop must never
// merge into an existing tree or follow a link in place of a regular file.
func copyDroppedPath(source, dir string) error {
	source = filepath.Clean(source)
	name := filepath.Base(source)
	if !filepath.IsLocal(name) || name == "." {
		return os.ErrInvalid
	}
	dst, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer dst.Close()
	var created []string
	err = filepath.WalkDir(source, func(location string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(filepath.Dir(source), location)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			if location == source {
				target, err := filepath.EvalSymlinks(dir)
				if err != nil {
					return err
				}
				if sameDirectoryTreeLocation(true, source, target) || isSFTPSubpath(true, source, target) {
					return errLocalCopyInside
				}
			}
			if err := dst.Mkdir(relative, info.Mode().Perm()|0o700); err != nil {
				return err
			}
			created = append(created, relative)
			return nil
		case info.Mode()&os.ModeSymlink != 0:
			return sftpclient.ErrSymbolicLink
		case !info.Mode().IsRegular():
			return sftpclient.ErrNotRegularFile
		}
		in, err := os.Open(location)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := dst.OpenFile(relative, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		created = append(created, relative)
		_, copyErr := io.Copy(out, in)
		return errors.Join(copyErr, out.Close())
	})
	if err != nil {
		// Remove children before parents, and only entries this drop created.
		// A recursive delete could also remove files added by another writer.
		for _, path := range slices.Backward(created) {
			_ = dst.Remove(path)
		}
	}
	return err
}
