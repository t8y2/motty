package sftpclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/scpclient"
)

// ContainerRunner executes one script inside a container and offers one
// stream in each direction. The caller builds the script with quoted paths;
// the transport wraps it as `docker exec` through the host connection.
type ContainerRunner interface {
	// Run returns what the script printed as well when it exits non-zero.
	Run(ctx context.Context, script string) ([]byte, error)
	OpenRead(ctx context.Context, script string) (io.ReadCloser, error)
	OpenWrite(ctx context.Context, script string) (io.WriteCloser, error)
	// AcquireWrite takes one of the places the transport keeps for files written
	// through this container, and returns the function that gives it back. The
	// transport bounds them across every view it carries, so the stream a resumed
	// write reads its prefix through always finds room beside the one it holds.
	// Reads take no place: one holds a stream and nothing else waits behind it.
	AcquireWrite(ctx context.Context) (func(), error)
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

// OpenCapacity is how many files this backend can have open at once; the worker
// keeps its opens within it.
func (remote *containerRemote) OpenCapacity() int {
	return ContainerStreams
}

// acquireOpen takes one of the places the container keeps for written files. The
// runner holds the count, because it is the transport that owns the channels a
// resumed write's second stream would take.
func (remote *containerRemote) acquireOpen() (func(), error) {
	if remote.runner == nil {
		return nil, ErrUnsupported
	}
	remote.mu.Lock()
	closed := remote.closed
	remote.mu.Unlock()
	if closed {
		return nil, ErrCanceled
	}
	return remote.runner.AcquireWrite(remote.ctx)
}

// containerCommandTimeout bounds the short commands (listing, stat, mkdir) run
// inside a container. Streams live as long as their transfer does.
const containerCommandTimeout = 30 * time.Second

// containerTrimTimeout bounds a command that copies a file to shorten it, which
// takes as long as reading and writing those bytes does.
const containerTrimTimeout = 5 * time.Minute

// containerReadWait bounds the stream a write opens to read back the prefix it
// appends to. That stream is one of the few a container lends, and a transfer
// holding its write stream while every other stream is taken would otherwise wait
// for good; the answer is an error the transfer can retry.
const containerReadWait = time.Minute

// containerTrimPrefix starts the name of the copy a trim writes beside the file.
// Its name is fixed-length, so it fits in a directory whose file names are
// already as long as the filesystem allows.
const containerTrimPrefix = ".motty-trim-"

// trimName is the random part of a trim's sibling name. It is random rather than
// a counter so two Motty instances trimming in the same directory cannot name
// their copy the same, and long enough that it does not meet a name a user made.
func trimName() string {
	var suffix [8]byte
	_, _ = rand.Read(suffix[:])
	return hex.EncodeToString(suffix[:])
}

// ContainerStreams is how many files one container backend streams at once. The
// transport behind it bounds the host connection's channels to this many, and
// the worker opens no more files than this, so an open waits where a paused or
// canceled transfer can still be heard instead of blocking on a channel.
const ContainerStreams = 3

type containerRemote struct {
	runner ContainerRunner
	ctx    context.Context
	cancel context.CancelFunc
	// mu guards openFiles, the files this backend holds a place for. A file a
	// transfer abandons is never closed, so the backend gives its place back when
	// it ends: a place held by a stream nobody can end would stop every later
	// open.
	mu        sync.Mutex
	closed    bool
	openFiles map[*containerFile]struct{}
}

// holdOpen records that file holds a place in the container. A file that opens as
// the backend closes gives its place straight back, so a closed backend never
// starts collecting places again.
func (remote *containerRemote) holdOpen(file *containerFile) {
	remote.mu.Lock()
	if remote.closed {
		remote.mu.Unlock()
		file.releaseOpenPlace()
		return
	}
	if remote.openFiles == nil {
		remote.openFiles = make(map[*containerFile]struct{})
	}
	remote.openFiles[file] = struct{}{}
	remote.mu.Unlock()
}

// releaseOpen gives back the place file holds, once, whoever asks first.
func (remote *containerRemote) releaseOpen(file *containerFile) {
	remote.mu.Lock()
	release := file.release
	file.release = nil
	delete(remote.openFiles, file)
	remote.mu.Unlock()
	if release != nil {
		release()
	}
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
	command, err := scpclient.Command(scpclient.PlainListEnv+" "+listFolder, target)
	if err != nil {
		return nil, err
	}
	infos, err := parseFolderListing(remote.runScript(command))
	if err != nil {
		return nil, mapContainerError(err, directory)
	}
	return infos, nil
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
	// A read holds a stream and nothing else waits behind it, so it takes no
	// write place.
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
	return remote.openReadAtContext(remote.ctx, name, target, offset)
}

// openReadAtContext is openReadAt on a context of its own, so a stream opened
// beside another can end its wait on its own terms.
func (remote *containerRemote) openReadAtContext(ctx context.Context, name, target string, offset int64) (io.ReadCloser, error) {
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
	reader, err := remote.runner.OpenRead(ctx, command)
	if err != nil {
		return nil, mapContainerError(err, name)
	}
	return reader, nil
}

// Close ends the backend and cancels any stream still running for it. The places
// its open files hold go back with it, including a file a transfer gave up on.
func (remote *containerRemote) Close() error {
	remote.cancel()
	remote.mu.Lock()
	remote.closed = true
	files := remote.openFiles
	remote.openFiles = nil
	remote.mu.Unlock()
	for file := range files {
		file.releaseOpenPlace()
	}
	return nil
}

// Lstat describes a path inside the container without following a symbolic link.
func (remote *containerRemote) Lstat(name string) (os.FileInfo, error) {
	return remote.stat(scpclient.PlainListEnv+" ls -ld -- {}", name)
}

// Stat follows symbolic links to their final target.
func (remote *containerRemote) Stat(name string) (os.FileInfo, error) {
	info, err := remote.stat(scpclient.PlainListEnv+" ls -ldL -- {}", name)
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
	return mapContainerError(remote.runRawLong(command), newPath)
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
	return mapContainerError(remote.runRawLong(command), newPath)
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

// runRawLong runs a command that may take as long as moving a whole file does,
// such as the rename that commits an upload. Its timeout has to outlast the
// transfer's own finalization timeout, which is what decides the outcome.
func (remote *containerRemote) runRawLong(command string) error {
	if remote.runner == nil {
		return ErrUnsupported
	}
	_, err := remote.runLongScript(command)
	return err
}

// OpenTransferFile opens a stream in the direction the flags ask for. A write
// without O_TRUNC appends, which is how a resume continues a partial upload:
// the stream cannot seek, so it starts at the size the file already had.
// O_EXCL is honoured, so a caller that reserves a new name never appends to a
// file an earlier attempt left behind.
func (remote *containerRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	target, err := containerPath(name)
	if err != nil {
		return nil, err
	}
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		appendMode := flags&os.O_TRUNC == 0
		exclusive := flags&os.O_EXCL != 0
		var base int64
		if appendMode || exclusive {
			info, err := remote.Lstat(target)
			switch {
			case err == nil:
				if info.IsDir() {
					return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
				}
				if exclusive {
					return nil, fmt.Errorf("%s: %w", name, os.ErrExist)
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
		if exclusive {
			// The redirection itself refuses a name that appeared after the
			// check, so a concurrent create is never truncated or appended to.
			format = "set -C; exec cat > {}"
		}
		release, err := remote.acquireOpen()
		if err != nil {
			return nil, err
		}
		writer, err := remote.openWriter(target, format)
		if err != nil {
			release()
			return nil, mapContainerError(err, name)
		}
		file := &containerFile{remote: remote, path: name, target: target, writer: writer, base: base, offset: base, release: release}
		remote.holdOpen(file)
		return file, nil
	}
	info, err := remote.Lstat(target)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
	}
	// A read holds a stream and nothing else waits behind it, so it takes no
	// write place.
	reader, err := remote.openRead(name, target)
	if err != nil {
		return nil, err
	}
	return &containerFile{remote: remote, path: name, target: target, reader: reader}, nil
}

// openWriter starts one stream inside the container for a write command, with
// the path quoted by scpclient.Command.
func (remote *containerRemote) openWriter(target, format string) (io.WriteCloser, error) {
	if remote.runner == nil {
		return nil, ErrUnsupported
	}
	command, err := scpclient.Command(format, target)
	if err != nil {
		return nil, err
	}
	return remote.runner.OpenWrite(remote.ctx, command)
}

// truncateEmpty cuts a file back to nothing. The shell's own redirection is the
// one truncation a stream destination can promise without another tool.
func (remote *containerRemote) truncateEmpty(target string) error {
	command, err := scpclient.Command(": > {}", target)
	if err != nil {
		return err
	}
	_, err = remote.runLongScript(command)
	return err
}

// trimTo cuts a file back to size inside the container. A stream cannot seek, so
// a file the container can shorten in place is cut with `truncate`; otherwise
// the bytes that stay are copied to a sibling and renamed over the file, which
// leaves either the whole old file or the whole trimmed one. The copy's name is
// fixed-length and random, so it fits beside a name the filesystem already
// fills, two instances cannot pick the same one, and it is removed on every
// failure.
//
// The file must already hold at least size bytes: `truncate` and a short copy
// both write past their input, which would fill a file something else shortened
// with zeroes. Growing a file is no trim, so it is refused.
func (remote *containerRemote) trimTo(target string, size int64) error {
	directory := path.Dir(target)
	temporary := path.Join(directory, containerTrimPrefix+trimName())
	length := strconv.FormatInt(size, 10)
	command, err := scpclient.Command(
		"t={}; s=$(stat -c %s -- {} 2>/dev/null); case \"$s\" in ''|*[!0-9]*) exit 1;; esac; "+
			"[ \"$s\" -ge "+length+" ] || exit 1; "+
			"if truncate -s "+length+" {} 2>/dev/null; then exit 0; fi; "+
			"if head -c "+length+" -- {} > \"$t\"; then "+
			"m=$(stat -c %a {} 2>/dev/null) && chmod \"$m\" \"$t\" 2>/dev/null; "+
			"if mv -f -- \"$t\" {}; then exit 0; fi; rm -f -- \"$t\"; exit 1; "+
			"fi; rm -f -- \"$t\"; exit 1",
		temporary, target, target, target, target, target)
	if err != nil {
		return err
	}
	_, err = remote.runLongScript(command)
	if err != nil {
		// A command cut off by its timeout never reaches the script's own cleanup,
		// and the copy it was writing is a whole file: remove it here.
		if cleanup, cleanupErr := scpclient.Command("rm -f -- {}", temporary); cleanupErr == nil {
			_, _ = remote.runScript(cleanup)
		}
	}
	return err
}

// runLongScript runs a command that may copy a whole file inside the container,
// which the short command timeout would cut off.
func (remote *containerRemote) runLongScript(script string) ([]byte, error) {
	if remote.runner == nil {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(remote.ctx, containerTrimTimeout)
	defer cancel()
	return remote.runner.Run(ctx, script)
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
	// release gives back the place this file holds open in the container; it is
	// taken once, when the file is closed.
	release func()
	// base is how many bytes the file already held when an appending write
	// opened it; a resume starts there and can see no other position.
	base int64
	// offset is the stream's position in the file: the bytes read so far, or,
	// on a write stream, the bytes the file now holds (base plus what was
	// written), which is where a pause trims it.
	offset int64
	closed bool
}

// Read on a write stream opens a reader for the bytes already in the container:
// that is what a resume compares before appending to them. The read does not
// move the stream, whose position is where its writes land.
func (file *containerFile) Read(p []byte) (int, error) {
	if file.reader == nil && file.writer != nil && file.base > 0 {
		// This stream is opened beside the write stream the transfer already
		// holds; if every stream of the container is taken, the wait ends here
		// with an error instead of holding the transfer for good.
		ctx, cancel := context.WithTimeout(file.remote.ctx, containerReadWait)
		defer cancel()
		reader, err := file.remote.openReadAtContext(ctx, file.path, file.target, 0)
		if err != nil {
			return 0, err
		}
		file.reader = reader
	}
	if file.reader == nil {
		return 0, os.ErrInvalid
	}
	count, err := file.reader.Read(p)
	if file.writer == nil {
		file.offset += int64(count)
	}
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
		// The old stream ends first: a container lends only a few, and taking the
		// new one while holding the old could wait on the slot the old one is.
		old := file.reader
		file.reader = nil
		if err := old.Close(); err != nil {
			return 0, err
		}
		reader, err := file.remote.openReadAt(file.path, file.target, offset)
		if err != nil {
			return 0, err
		}
		file.reader = reader
		file.offset = offset
		return offset, nil
	case whence == io.SeekStart && offset == 0 && file.offset == 0:
		return 0, nil
	}
	return 0, fmt.Errorf("container: seeking a stream is not supported")
}

// Truncate answers the sizes an appending stream can express: the position it
// already reports needs nothing, and a shorter file is cut with a copy beside
// it, because a stream cannot seek.
func (file *containerFile) Truncate(size int64) error {
	if size == file.offset && size >= file.base {
		return nil
	}
	if file.writer == nil || size > file.base || size < 0 {
		return ErrUnsupported
	}
	return file.cutTo(size)
}

// cutTo closes the appending stream, trims the file and opens a new stream at
// its new end. Closing first gives the trim its own channel: a stream that
// waited for one while holding another would stall every transfer behind it.
func (file *containerFile) cutTo(size int64) error {
	err := file.writer.Close()
	file.writer = nil
	if err != nil {
		return err
	}
	if size == 0 {
		err = file.remote.truncateEmpty(file.target)
	} else {
		err = file.remote.trimTo(file.target, size)
	}
	if err != nil {
		return mapContainerError(err, file.path)
	}
	file.base, file.offset = size, size
	writer, err := file.remote.openWriter(file.target, "exec cat >> {}")
	if err != nil {
		return mapContainerError(err, file.path)
	}
	file.writer = writer
	return nil
}

// prefixReader is a transfer file that read back what it appends to through a
// second stream, which it can give back once the prefix is verified.
type prefixReader interface{ releasePrefixReader() }

// openPlaceHolder is a transfer file that holds a place open in its backend; one
// a transfer gives up on gives the place back without closing its stream.
type openPlaceHolder interface{ releaseOpenPlace() }

// releasePrefixReader lets go of the stream a write opened to read back the
// bytes it appends to. A resume needs it only while the prefix is compared, and
// holding it would keep a second channel of the container busy for the whole
// upload.
func (file *containerFile) releasePrefixReader() {
	if file.reader == nil || file.writer == nil {
		return
	}
	_ = file.reader.Close()
	file.reader = nil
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
		file.reader = nil
	}
	if file.writer != nil {
		err = errors.Join(err, file.writer.Close())
		file.writer = nil
	}
	// The place, if this file has one, goes back here or with the backend,
	// whichever comes first.
	file.remote.releaseOpen(file)
	return err
}

// releaseOpenPlace gives back the place this file holds without closing its
// streams, for a file a transfer abandons to a connection that is going away.
func (file *containerFile) releaseOpenPlace() { file.remote.releaseOpen(file) }

func mapContainerError(err error, name string) error {
	return mapDeviceError(err, name)
}
