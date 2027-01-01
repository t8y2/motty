package workbench

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

// Dragging a row out of the application hands the files to the desktop: the
// file manager writes them where the user lets go. A remote row does not exist
// on this computer yet, so its content is promised and produced only when the
// target copies it; a local row's paths are offered as they are. Either way a
// drag out copies and never deletes what it came from.
//
// The drag starts when the pointer leaves every Motty window. Until then the
// gesture belongs to the panes, which move, copy and download inside the
// application.

// pointOutsideViewport reports whether a pointer event is outside the content
// area of the window it reached. A captured press keeps reporting moves out
// there, which is how a drag sees that it left the application.
func pointOutsideViewport(event gfx.PointerEvent) bool {
	return event.X < 0 || event.Y < 0 || event.X >= event.Viewport.Width || event.Y >= event.Viewport.Height
}

// ownWindowAt reports whether a screen point is over one of this process's
// windows, other than exclude. A drag that is merely over another Motty window
// must not become the system's drag: the panes handle their own targets.
func (state *State) ownWindowAt(at gfx.Point, exclude *sftpWindow) bool {
	for _, member := range state.dropStates() {
		if member == nil || member.closed {
			continue
		}
		if member.windowVisible != nil && !member.windowVisible() {
			continue
		}
		if member.frame != nil {
			if frame, ok := member.frame(); ok && pointInRect(at.X, at.Y, frame) {
				return true
			}
		}
	}
	return false
}

// dragFilesOut hands entries from the folder at directory to the desktop. The
// window is the detached file-manager window when the gesture started there,
// nil for the docked panel.
func (state *State) dragFilesOut(window *sftpWindow, view *sftpView, entries []sftpclient.Entry, directory string, fromLocal bool) {
	if view == nil || len(entries) == 0 || !app.Supports(app.CapabilityFileDrag) {
		return
	}
	if fromLocal {
		paths := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.LinkBroken {
				continue
			}
			paths = append(paths, filepath.Join(directory, entry.Name))
		}
		if len(paths) == 0 {
			return
		}
		if err := app.StartFileDrag(paths, app.FileDragCopy); err != nil {
			state.dragOutFailed(window, err)
		}
		return
	}
	promises := remotePromises(view.openFiles, directory, entries, view.filenameEncoding, state.dragOutFailedFor(window))
	if len(promises) == 0 {
		return
	}
	if err := app.StartFilePromiseDrag(promises); err != nil {
		state.dragOutFailed(window, err)
	}
}

func (state *State) dragOutFailedFor(window *sftpWindow) func(error) {
	return func(err error) {
		state.aiPost(func(state *State) {
			state.dragOutFailed(window, err)
		})
	}
}

// dragOutFailed tells the user why the drag never reached the desktop. The
// target's own copy failure is the platform's to show; this is the case where
// the application could not prepare what it promised.
func (state *State) dragOutFailed(window *sftpWindow, err error) {
	if err == nil {
		return
	}
	messages := state.messages
	state.fileOpenNotice(window, messages.SFTPWindow.DragOutFailed, err.Error(), components.ToastError)
}

// remotePromises maps the entries of a remote folder to the promises a drag
// offers. Names follow the download's rules so dragging a file out and
// downloading it give the same local name.
//
// A symbolic link is followed to the content it names, because that is what the
// file panel shows and what the user dragged: an absolute remote link copied as
// a link would be broken on this computer, and a folder of links would arrive
// empty. A link that points nowhere or back at a folder already being copied is
// left out; one whose target cannot be read is reported through failed.
func remotePromises(openFiles func() (sftpclient.Remote, error), directory string, entries []sftpclient.Entry, encoding string, failed func(error)) []app.FilePromise {
	if openFiles == nil {
		return nil
	}
	promises := make([]app.FilePromise, 0, len(entries))
	for _, entry := range entries {
		if entry.LinkBroken {
			continue
		}
		name := safeLocalName(charset.DecodeFilename(entry.Name, encoding))
		remotePath := path.Join(directory, entry.Name)
		if entry.IsLink() {
			target := entry.LinkTarget
			if target == "" {
				if !entry.LinkDir {
					continue
				}
				// The panel did not resolve this link; list it through the
				// link path, which the server follows.
				target = remotePath
			} else if !path.IsAbs(target) {
				target = path.Join(directory, target)
			}
			target = path.Clean(target)
			if entry.LinkDir {
				promises = append(promises, remoteDirectoryPromise(openFiles, name, target, nil, encoding, failed))
				continue
			}
			// The size is the length of the link text, not of what it names.
			promises = append(promises, remoteFilePromise(openFiles, name, target, -1, failed))
			continue
		}
		if entry.IsDir() {
			promises = append(promises, remoteDirectoryPromise(openFiles, name, remotePath, nil, encoding, failed))
			continue
		}
		promises = append(promises, remoteFilePromise(openFiles, name, remotePath, entry.Size, failed))
	}
	return promises
}

func remoteFilePromise(openFiles func() (sftpclient.Remote, error), name, remotePath string, size int64, failed func(error)) app.FilePromise {
	return app.FilePromise{Name: name, Size: size, Open: func() (io.ReadCloser, error) {
		remote, err := openFiles()
		if err != nil {
			failed(err)
			return nil, err
		}
		reader, err := remote.Open(remotePath)
		if err != nil {
			remote.Close()
			failed(err)
			return nil, err
		}
		return &promiseReader{ReadCloser: reader, remote: remote, path: remotePath, size: size}, nil
	}}
}

// remoteResolver is what a remote implements when it can read a symbolic
// link's target and stat the path it names. Both the SFTP and the SCP backend
// do. A remote that cannot leaves a link resolved only by the server's own
// Open and ReadDir, which follow links too.
type remoteResolver interface {
	ReadLink(path string) (string, error)
	Stat(path string) (os.FileInfo, error)
}

// maxRemoteLinks bounds how many symbolic links one path may cross before it is
// refused as a loop, so an alias chain cannot walk forever.
const maxRemoteLinks = 32

// resolveRemotePath follows symbolic links from remotePath to the path whose
// content the server would serve for it. A relative target is resolved against
// the link's folder. A path that is not a link, or one whose target cannot be
// read, is returned as it is; the caller's ReadDir or Open then reports the real
// error. A chain longer than maxRemoteLinks is a loop and is refused.
func resolveRemotePath(remote sftpclient.Remote, remotePath string) (string, error) {
	resolver, ok := remote.(remoteResolver)
	if !ok {
		return remotePath, nil
	}
	for hops := 0; hops < maxRemoteLinks; hops++ {
		target, err := resolver.ReadLink(remotePath)
		if err != nil || target == "" {
			return remotePath, nil
		}
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(remotePath), target)
		}
		remotePath = path.Clean(target)
	}
	return "", fmt.Errorf("sftp: the symbolic link %q points back at itself", remotePath)
}

// errRemoteCannotStat is the answer from a remote that can name a link's target
// but cannot stat the path it names. The link is then read through its target,
// as a file.
var errRemoteCannotStat = errors.New("sftp: the remote cannot resolve symbolic links")

// statRemotePath reports what a path resolves to. A remote that cannot stat
// (a test double, an unusual backend) is handled by the caller.
func statRemotePath(remote sftpclient.Remote, remotePath string) (os.FileInfo, error) {
	resolver, ok := remote.(remoteResolver)
	if !ok {
		return nil, errRemoteCannotStat
	}
	return resolver.Stat(remotePath)
}

// remoteDirectoryPromise promises a folder's children, following links inside
// it. ancestors is the resolved chain of folders above it, so a link back at
// one of them is not walked again.
func remoteDirectoryPromise(openFiles func() (sftpclient.Remote, error), name, remotePath string, ancestors []string, encoding string, failed func(error)) app.FilePromise {
	return app.FilePromise{Name: name, Directory: true, List: func() ([]app.FilePromise, error) {
		remote, err := openFiles()
		if err != nil {
			return nil, err
		}
		defer remote.Close()
		resolved, err := resolveRemotePath(remote, remotePath)
		if err != nil {
			failed(err)
			return nil, err
		}
		// The chain of folders above this one is what a link may point back at.
		// A link to a folder already in it would copy out forever.
		chain := ancestors
		if !slices.Contains(chain, resolved) {
			chain = append(slices.Clone(chain), resolved)
		}
		infos, err := remote.ReadDir(resolved)
		if err != nil {
			return nil, err
		}
		children := make([]app.FilePromise, 0, len(infos))
		for _, info := range infos {
			if info == nil {
				continue
			}
			name := safeLocalName(charset.DecodeFilename(info.Name(), encoding))
			childPath := path.Join(resolved, info.Name())
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := resolveRemotePath(remote, childPath)
				if err != nil {
					failed(err)
					continue
				}
				stat, err := statRemotePath(remote, target)
				if errors.Is(err, errRemoteCannotStat) {
					children = append(children, remoteFilePromise(openFiles, name, target, -1, failed))
					continue
				}
				if err != nil {
					// A dangling link has nothing to promise. Any other
					// failure would otherwise drop a file without a word.
					if !errors.Is(err, os.ErrNotExist) {
						failed(fmt.Errorf("sftp: read the link %q: %w", childPath, err))
					}
					continue
				}
				if stat.IsDir() {
					if slices.Contains(chain, target) {
						continue
					}
					children = append(children, remoteDirectoryPromise(openFiles, name, target, chain, encoding, failed))
					continue
				}
				children = append(children, remoteFilePromise(openFiles, name, target, stat.Size(), failed))
				continue
			}
			if info.IsDir() {
				if slices.Contains(chain, childPath) {
					continue
				}
				children = append(children, remoteDirectoryPromise(openFiles, name, childPath, chain, encoding, failed))
				continue
			}
			children = append(children, remoteFilePromise(openFiles, name, childPath, info.Size(), failed))
		}
		return children, nil
	}}
}

// promiseReader closes the file channel with the file it served.
type promiseReader struct {
	io.ReadCloser
	remote sftpclient.Remote
	path   string
	size   int64
	read   int64
}

func (reader *promiseReader) Read(buffer []byte) (int, error) {
	n, err := reader.ReadCloser.Read(buffer)
	reader.read += int64(n)
	if err == io.EOF && sftpclient.IsFTP(reader.remote) {
		if closeErr := reader.Close(); closeErr != nil {
			err = closeErr
		}
	}
	return n, err
}

func (reader *promiseReader) Close() error {
	var err error
	if sftpclient.IsFTP(reader.remote) {
		err = sftpclient.FinishFTPRead(reader.remote, reader.ReadCloser, reader.path, reader.read, reader.size)
	} else {
		err = reader.ReadCloser.Close()
	}
	if reader.remote != nil {
		reader.remote.Close()
		reader.remote = nil
	}
	return err
}
