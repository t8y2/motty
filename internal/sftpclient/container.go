package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"motty/internal/scpclient"
)

// ContainerRunner executes one script inside a container and offers one
// stream in each direction. The caller builds the script with quoted paths;
// the transport wraps it as `docker exec` through the host connection.
type ContainerRunner interface {
	Run(ctx context.Context, script string) ([]byte, error)
	OpenRead(ctx context.Context, script string) (io.ReadCloser, error)
	OpenWrite(ctx context.Context, script string) (io.WriteCloser, error)
}

// OpenContainer returns a file backend that browses and streams files inside a
// running container. Listings come from `ls`, so they are approximate like the
// SCP and adb backends; transfers stream `cat` in both directions.
func OpenContainer(runner ContainerRunner) Remote {
	ctx, cancel := context.WithCancel(context.Background())
	return &containerRemote{runner: runner, ctx: ctx, cancel: cancel}
}

// IsContainer reports whether remote is the container file backend.
func IsContainer(remote Remote) bool {
	_, ok := remote.(*containerRemote)
	return ok
}

// containerCommandTimeout bounds the short commands (listing, stat, mkdir) run
// inside a container. Streams live as long as their transfer does.
const containerCommandTimeout = 30 * time.Second

type containerRemote struct {
	runner ContainerRunner
	ctx    context.Context
	cancel context.CancelFunc
}

func (remote *containerRemote) runScript(script string) ([]byte, error) {
	if remote.runner == nil {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(remote.ctx, containerCommandTimeout)
	defer cancel()
	return remote.runner.Run(ctx, script)
}

// Getwd is the container's working directory, falling back to the root.
func (remote *containerRemote) Getwd() (string, error) {
	out, err := remote.runScript("pwd")
	if err != nil {
		return "", mapContainerError(err, "/")
	}
	directory := strings.TrimSpace(string(out))
	if !path.IsAbs(directory) {
		return "/", nil
	}
	return directory, nil
}

// containerPath normalizes a path inside the container. The container's root is
// the boundary of the backend, so a cleaned absolute path can never leave it;
// control characters that could split shell commands are refused.
func containerPath(name string) (string, error) {
	if strings.ContainsAny(name, "\x00\n\r") {
		return "", fmt.Errorf("%s: %w", name, os.ErrInvalid)
	}
	if name == "" {
		return "/", nil
	}
	if !path.IsAbs(name) {
		name = "/" + name
	}
	cleaned := path.Clean(name)
	if !strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("%s: %w", name, os.ErrInvalid)
	}
	return cleaned, nil
}

// ReadDir lists a folder with `ls`. A trailing slash asks `ls` to list the
// directory a symbolic link points at rather than printing the link itself,
// matching other `ls` based backends.
func (remote *containerRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	target, err := containerPath(directory)
	if err != nil {
		return nil, err
	}
	if target != "/" && !strings.HasSuffix(target, "/") {
		target += "/"
	}
	command, err := scpclient.Command("LC_ALL=C ls -lA -- {}", target)
	if err != nil {
		return nil, err
	}
	out, err := remote.runScript(command)
	if err != nil {
		return nil, mapContainerError(err, directory)
	}
	return parseDeviceListing(out), nil
}

// Open streams one file out of the container.
func (remote *containerRemote) Open(name string) (io.ReadCloser, error) {
	target, err := containerPath(name)
	if err != nil {
		return nil, err
	}
	info, err := remote.Lstat(target)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
	}
	reader, err := remote.openRead(name, target)
	if err != nil {
		return nil, err
	}
	return &containerFile{remote: remote, path: name, target: target, reader: reader}, nil
}

func (remote *containerRemote) openRead(name, target string) (io.ReadCloser, error) {
	return remote.openReadAt(name, target, 0)
}

// openReadAt streams a file from an offset. A container has no range reads, so
// the stream is `cat` from the start or `tail -c +N` for a later position; a
// resumed download reopens the file this way after a pause.
func (remote *containerRemote) openReadAt(name, target string, offset int64) (io.ReadCloser, error) {
	if remote.runner == nil {
		return nil, ErrUnsupported
	}
	format := "exec cat -- {}"
	if offset > 0 {
		format = fmt.Sprintf("exec tail -c +%d -- {}", offset+1)
	}
	command, err := scpclient.Command(format, target)
	if err != nil {
		return nil, err
	}
	reader, err := remote.runner.OpenRead(remote.ctx, command)
	if err != nil {
		return nil, mapContainerError(err, name)
	}
	return reader, nil
}

// Close ends the backend and cancels any stream still running for it.
func (remote *containerRemote) Close() error {
	remote.cancel()
	return nil
}

// Lstat describes a path inside the container without following a symbolic link.
func (remote *containerRemote) Lstat(name string) (os.FileInfo, error) {
	return remote.stat("LC_ALL=C ls -ld -- {}", name)
}

// Stat follows symbolic links to their final target.
func (remote *containerRemote) Stat(name string) (os.FileInfo, error) {
	info, err := remote.stat("LC_ALL=C ls -ldL -- {}", name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	return info, nil
}

func (remote *containerRemote) stat(format, name string) (os.FileInfo, error) {
	target, err := containerPath(name)
	if err != nil {
		return nil, err
	}
	command, err := scpclient.Command(format, target)
	if err != nil {
		return nil, err
	}
	out, err := remote.runScript(command)
	if err != nil {
		return nil, mapContainerError(err, name)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if info, ok := parseDeviceLine(strings.TrimRight(line, "\r")); ok {
			info.name = path.Base(target)
			return info, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", name, os.ErrNotExist)
}

// ReadLink is the target text of a symbolic link.
func (remote *containerRemote) ReadLink(name string) (string, error) {
	target, err := containerPath(name)
	if err != nil {
		return "", err
	}
	command, err := scpclient.Command("readlink -- {}", target)
	if err != nil {
		return "", err
	}
	out, err := remote.runScript(command)
	if err != nil {
		return "", mapContainerError(err, name)
	}
	return strings.TrimSpace(string(out)), nil
}

func (remote *containerRemote) Mkdir(name string) error {
	target, err := containerPath(name)
	if err != nil {
		return err
	}
	return remote.runOn("mkdir -p -- {}", name, target)
}

// CreateFile makes an empty file and fails when the name is taken.
func (remote *containerRemote) CreateFile(name string) error {
	target, err := containerPath(name)
	if err != nil {
		return err
	}
	return remote.runOn(`sh -c 'set -C; : > "$1"' sh {}`, name, target)
}

func (remote *containerRemote) Remove(name string) error {
	target, err := containerPath(name)
	if err != nil {
		return err
	}
	return remote.runOn("rm -f -- {}", name, target)
}

func (remote *containerRemote) RemoveDirectory(name string) error {
	target, err := containerPath(name)
	if err != nil {
		return err
	}
	return remote.runOn("rmdir -- {}", name, target)
}

func (remote *containerRemote) Symlink(target, link string) error {
	linkPath, err := containerPath(link)
	if err != nil {
		return err
	}
	command, err := scpclient.Command("ln -s -- {} {}", target, linkPath)
	if err != nil {
		return err
	}
	return mapContainerError(remote.runRaw(command), link)
}

// Rename never replaces, like SFTP's rename: the destination must be free.
func (remote *containerRemote) Rename(oldPath, newPath string) error {
	oldTarget, err := containerPath(oldPath)
	if err != nil {
		return err
	}
	newTarget, err := containerPath(newPath)
	if err != nil {
		return err
	}
	command, err := scpclient.Command(
		`if [ -e {} ] || [ -L {} ]; then echo "rename: destination exists" >&2; exit 1; fi; mv -- {} {}`,
		newTarget, newTarget, oldTarget, newTarget)
	if err != nil {
		return err
	}
	return mapContainerError(remote.runRaw(command), newPath)
}

// PosixRename replaces the destination atomically in one `mv`.
func (remote *containerRemote) PosixRename(oldPath, newPath string) error {
	oldTarget, err := containerPath(oldPath)
	if err != nil {
		return err
	}
	newTarget, err := containerPath(newPath)
	if err != nil {
		return err
	}
	command, err := scpclient.Command("mv -f -- {} {}", oldTarget, newTarget)
	if err != nil {
		return err
	}
	return mapContainerError(remote.runRaw(command), newPath)
}

func (remote *containerRemote) Chmod(name string, mode os.FileMode) error {
	target, err := containerPath(name)
	if err != nil {
		return err
	}
	command, err := scpclient.Command(fmt.Sprintf("chmod %04o -- {}", mode.Perm()), target)
	if err != nil {
		return err
	}
	return mapContainerError(remote.runRaw(command), name)
}

func (remote *containerRemote) runOn(format, name, target string) error {
	command, err := scpclient.Command(format, target)
	if err != nil {
		return err
	}
	return mapContainerError(remote.runRaw(command), name)
}

func (remote *containerRemote) runRaw(command string) error {
	if remote.runner == nil {
		return ErrUnsupported
	}
	_, err := remote.runScript(command)
	return err
}

// OpenTransferFile opens a stream in the direction the flags ask for. A write
// without O_TRUNC appends, which is how a resume continues a partial upload:
// the stream cannot seek, so it starts at the size the file already had.
func (remote *containerRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	target, err := containerPath(name)
	if err != nil {
		return nil, err
	}
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		appendMode := flags&os.O_TRUNC == 0
		var base int64
		if appendMode {
			info, err := remote.Lstat(target)
			switch {
			case err == nil:
				if info.IsDir() {
					return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
				}
				base = info.Size()
			case !errors.Is(err, os.ErrNotExist):
				return nil, err
			}
		}
		format := "exec cat > {}"
		if appendMode {
			format = "exec cat >> {}"
		}
		command, err := scpclient.Command(format, target)
		if err != nil {
			return nil, err
		}
		if remote.runner == nil {
			return nil, ErrUnsupported
		}
		writer, err := remote.runner.OpenWrite(remote.ctx, command)
		if err != nil {
			return nil, mapContainerError(err, name)
		}
		return &containerFile{remote: remote, path: name, target: target, writer: writer, base: base}, nil
	}
	info, err := remote.Lstat(target)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
	}
	reader, err := remote.openRead(name, target)
	if err != nil {
		return nil, err
	}
	return &containerFile{remote: remote, path: name, target: target, reader: reader}, nil
}

// containerFile is a file inside a container as a stream. Reads and writes
// reach the container as they happen; seeks are only the ones a fresh transfer
// needs.
type containerFile struct {
	remote *containerRemote
	path   string
	target string
	reader io.ReadCloser
	writer io.WriteCloser
	// base is how many bytes the file already held when an appending write
	// opened it; a resume starts there and can see no other position.
	base   int64
	offset int64
	closed bool
}

// Read on a write stream opens a reader for the bytes already in the container:
// that is what a resume compares before appending to them.
func (file *containerFile) Read(p []byte) (int, error) {
	if file.reader == nil && file.writer != nil && file.base > 0 {
		reader, err := file.remote.openRead(file.path, file.target)
		if err != nil {
			return 0, err
		}
		file.reader = reader
	}
	if file.reader == nil {
		return 0, os.ErrInvalid
	}
	count, err := file.reader.Read(p)
	file.offset += int64(count)
	return count, err
}

func (file *containerFile) Write(p []byte) (int, error) {
	if file.writer == nil {
		return 0, os.ErrInvalid
	}
	count, err := file.writer.Write(p)
	file.offset += int64(count)
	return count, err
}

// Seek answers the positions a transfer asks for: the current one, the start
// of a fresh stream, and the size an appending write already holds.
func (file *containerFile) Seek(offset int64, whence int) (int64, error) {
	switch {
	case whence == io.SeekCurrent && offset == 0:
		return file.offset, nil
	case whence == io.SeekStart && offset == file.offset:
		return file.offset, nil
	case whence == io.SeekStart && file.writer != nil && offset == file.base:
		file.offset = offset
		return offset, nil
	case whence == io.SeekStart && file.reader != nil && offset >= 0:
		reader, err := file.remote.openReadAt(file.path, file.target, offset)
		if err != nil {
			return 0, err
		}
		old := file.reader
		file.reader = reader
		file.offset = offset
		_ = old.Close()
		return offset, nil
	case whence == io.SeekStart && offset == 0 && file.offset == 0:
		return 0, nil
	}
	return 0, fmt.Errorf("container: seeking a stream is not supported")
}

// Truncate is the best effort a stream has: a fresh upload starts from an
// empty file, and a resume that would have to drop bytes cannot be expressed.
func (file *containerFile) Truncate(size int64) error {
	if size == 0 {
		return nil
	}
	return ErrUnsupported
}

func (file *containerFile) Stat() (os.FileInfo, error) { return file.remote.Lstat(file.path) }

// Sync lets Close do the waiting: the container shell is that buffer.
func (file *containerFile) Sync() error { return nil }

func (file *containerFile) Close() error {
	if file.closed {
		return nil
	}
	file.closed = true
	var err error
	if file.reader != nil {
		err = file.reader.Close()
	}
	if file.writer != nil {
		err = errors.Join(err, file.writer.Close())
	}
	return err
}

func mapContainerError(err error, name string) error {
	return mapDeviceError(err, name)
}
