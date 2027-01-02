package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"motty/internal/device"
	"motty/internal/scpclient"
)

// DeviceRunner is what a device connection offers the file backend: one shell
// command, and one file stream in each direction. The process handling stays
// with the transport package. A runner that also has OpenReadContext and
// OpenWriteMode receives each transfer's context and distinguishes creating,
// exclusively creating and appending; see deviceContextReader and
// deviceModeWriter.
type DeviceRunner interface {
	// Run returns what the command printed as well when it exits non-zero.
	Run(command string) ([]byte, error)
	OpenRead(path string) (io.ReadCloser, error)
	OpenWrite(path string, append bool) (io.WriteCloser, error)
}

// OpenDevice returns the file backend for an Android device reached through
// adb. Its listing comes from `ls`, so it is approximate like the SCP backend;
// transfers stream `cat` in both directions instead of using SFTP.
func OpenDevice(runner DeviceRunner) Remote {
	return &deviceRemote{runner: runner}
}

// IsDevice reports whether remote is the adb file backend.
func IsDevice(remote Remote) bool {
	_, ok := remote.(*deviceRemote)
	return ok
}

// IsApproximate reports a backend whose listing is `ls` output rather than a
// protocol's own metadata.
func IsApproximate(remote Remote) bool {
	return IsSCP(remote) || IsDevice(remote) || IsContainer(remote)
}

type deviceRemote struct {
	runner DeviceRunner
}

func (remote *deviceRemote) run(format string, args ...string) error {
	command, err := scpclient.Command(format, args...)
	if err != nil {
		return err
	}
	_, err = remote.runner.Run(command)
	return err
}

// Getwd is the device shell's working directory.
func (remote *deviceRemote) Getwd() (string, error) {
	out, err := remote.runner.Run("pwd")
	if err != nil {
		return "", err
	}
	directory := strings.TrimSpace(string(out))
	if !path.IsAbs(directory) {
		return "/", nil
	}
	return directory, nil
}

// listFolder is the end of a folder listing. `ls` exits non-zero when it could
// not read a single entry, although it printed all the others. The last line
// says that `ls` ran to its end, which a dropped connection does not print.
const listFolder = "ls -lA -- {} || { status=$?; echo \"exit $status\"; exit $status; }"

// parseFolderListing reads the output of listFolder. The entries `ls` could not
// read are left out, like in the listing of an OpenSSH server. A folder it
// could read nothing of is still an error.
func parseFolderListing(out []byte, err error) ([]os.FileInfo, error) {
	if err == nil {
		return parseDeviceListing(out), nil
	}
	text := strings.TrimRight(string(out), "\r\n")
	if last := text[strings.LastIndexByte(text, '\n')+1:]; !strings.HasPrefix(last, "exit ") {
		return nil, err
	}
	infos := parseDeviceListing(out)
	if len(infos) == 0 {
		return nil, err
	}
	return infos, nil
}

// ReadDir lists a folder with `ls`. Android's toolbox prints a date the same
// way a desktop coreutils does, and both forms are read here. A trailing slash
// asks `ls` to list the directory a symbolic link points at (such as /sdcard)
// rather than printing the link itself, while leaving child links unresolved.
func (remote *deviceRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	target := directory
	if target != "" && !strings.HasSuffix(target, "/") {
		target += "/"
	}
	command, err := scpclient.Command(scpclient.PlainListEnv+" "+listFolder, target)
	if err != nil {
		return nil, err
	}
	infos, err := parseFolderListing(remote.runner.Run(command))
	if err != nil {
		return nil, mapDeviceError(err, directory)
	}
	return infos, nil
}

// Open streams one file from the device.
func (remote *deviceRemote) Open(name string) (io.ReadCloser, error) {
	return remote.OpenContext(context.Background(), name)
}

// OpenContext streams one file from the device and cancels its transport when
// ctx ends. A transport that cannot take a context falls back to Open.
func (remote *deviceRemote) OpenContext(ctx context.Context, name string) (io.ReadCloser, error) {
	reader, err := remote.openRead(ctx, name)
	if err != nil {
		return nil, mapDeviceError(err, name)
	}
	return reader, nil
}

type deviceContextReader interface {
	OpenReadContext(ctx context.Context, path string) (io.ReadCloser, error)
}

type deviceModeWriter interface {
	OpenWriteMode(ctx context.Context, path string, mode device.WriteMode) (io.WriteCloser, error)
}

func (remote *deviceRemote) openRead(ctx context.Context, name string) (io.ReadCloser, error) {
	if runner, ok := remote.runner.(deviceContextReader); ok {
		return runner.OpenReadContext(ctx, name)
	}
	return remote.runner.OpenRead(name)
}

func (remote *deviceRemote) openWrite(ctx context.Context, name string, mode device.WriteMode) (io.WriteCloser, error) {
	if runner, ok := remote.runner.(deviceModeWriter); ok {
		return runner.OpenWriteMode(ctx, name, mode)
	}
	return remote.runner.OpenWrite(name, mode == device.WriteAppend)
}

// Close ends the backend. Every command owns its own process, so there is
// nothing left running to stop.
func (remote *deviceRemote) Close() error { return nil }

// Lstat describes a path without following a symbolic link.
func (remote *deviceRemote) Lstat(name string) (os.FileInfo, error) {
	return remote.stat(scpclient.PlainListEnv+" ls -ld -- {}", name)
}

// Stat follows symbolic links to their final target.
func (remote *deviceRemote) Stat(name string) (os.FileInfo, error) {
	info, err := remote.stat(scpclient.PlainListEnv+" ls -ldL -- {}", name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		// Android's toybox `ls -L` falls back to printing a dangling symlink
		// itself instead of exiting with ENOENT.
		return nil, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	return info, nil
}

func (remote *deviceRemote) stat(format, name string) (os.FileInfo, error) {
	command, err := scpclient.Command(format, name)
	if err != nil {
		return nil, err
	}
	out, err := remote.runner.Run(command)
	if err != nil {
		return nil, mapDeviceError(err, name)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if info, ok := parseDeviceLine(strings.TrimRight(line, "\r")); ok {
			info.name = path.Base(name)
			return info, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", name, os.ErrNotExist)
}

// ReadLink is the target text of a symbolic link.
func (remote *deviceRemote) ReadLink(name string) (string, error) {
	command, err := scpclient.Command("readlink -- {}", name)
	if err != nil {
		return "", err
	}
	out, err := remote.runner.Run(command)
	if err != nil {
		return "", mapDeviceError(err, name)
	}
	return strings.TrimSpace(string(out)), nil
}

func (remote *deviceRemote) Mkdir(name string) error {
	return mapDeviceError(remote.run("mkdir -p -- {}", name), name)
}

// CreateFile makes an empty file and fails when the name is taken. The
// redirection runs under sh with noclobber.
func (remote *deviceRemote) CreateFile(name string) error {
	return mapDeviceError(remote.run(`sh -c 'set -C; : > "$1"' sh {}`, name), name)
}

func (remote *deviceRemote) Remove(name string) error {
	return mapDeviceError(remote.run("rm -f -- {}", name), name)
}

func (remote *deviceRemote) RemoveDirectory(name string) error {
	return mapDeviceError(remote.run("rmdir -- {}", name), name)
}

func (remote *deviceRemote) Symlink(target, link string) error {
	return mapDeviceError(remote.run("ln -s -- {} {}", target, link), link)
}

// Rename never replaces, like SFTP's rename: the destination must be free.
func (remote *deviceRemote) Rename(oldPath, newPath string) error {
	err := remote.run(`if [ -e {} ] || [ -L {} ]; then echo "rename: destination exists" >&2; exit 1; fi; mv -- {} {}`,
		newPath, newPath, oldPath, newPath)
	return mapDeviceError(err, newPath)
}

// PosixRename replaces the destination atomically in one `mv`.
func (remote *deviceRemote) PosixRename(oldPath, newPath string) error {
	return mapDeviceError(remote.run("mv -f -- {} {}", oldPath, newPath), newPath)
}

func (remote *deviceRemote) Chmod(name string, mode os.FileMode) error {
	command, err := scpclient.Command(fmt.Sprintf("chmod %04o -- {}", mode.Perm()), name)
	if err != nil {
		return err
	}
	_, err = remote.runner.Run(command)
	return mapDeviceError(err, name)
}

// OpenTransferFile opens a stream in the direction the flags ask for. A write
// without O_TRUNC appends, which is how a resume continues the partial file
// left on the device; O_EXCL is a create that refuses an existing file; and
// O_TRUNC creates or replaces the file.
func (remote *deviceRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	return remote.OpenTransferFileContext(context.Background(), name, flags)
}

// OpenTransferFileContext is OpenTransferFile with the transfer's own context,
// so canceling the transfer cancels the device process it is waiting on.
func (remote *deviceRemote) OpenTransferFileContext(ctx context.Context, name string, flags int) (TransferFile, error) {
	if flags&(os.O_WRONLY|os.O_RDWR) != 0 {
		mode := device.WriteTruncate
		switch {
		case flags&os.O_EXCL != 0:
			mode = device.WriteExclusive
		case flags&os.O_TRUNC == 0:
			mode = device.WriteAppend
		}
		var base int64
		if mode != device.WriteTruncate {
			info, err := remote.Lstat(name)
			switch {
			case err == nil:
				if info.IsDir() {
					return nil, fmt.Errorf("%s: %w", name, os.ErrInvalid)
				}
				if mode == device.WriteExclusive {
					return nil, fmt.Errorf("%s: %w", name, os.ErrExist)
				}
				base = info.Size()
			case errors.Is(err, os.ErrNotExist):
				// Appending and exclusive creation both start from an empty
				// file when the destination is not there yet.
			default:
				return nil, err
			}
		}
		writer, err := remote.openWrite(ctx, name, mode)
		if err != nil {
			return nil, mapDeviceError(err, name)
		}
		return &deviceFile{remote: remote, path: name, writer: writer, base: base}, nil
	}
	reader, err := remote.openRead(ctx, name)
	if err != nil {
		return nil, mapDeviceError(err, name)
	}
	return &deviceFile{remote: remote, path: name, reader: reader}, nil
}

// deviceFile is a file on the device as a stream. Reads and writes reach the
// device as they happen; seeks are only the ones a fresh transfer needs.
type deviceFile struct {
	remote *deviceRemote
	path   string
	reader io.ReadCloser
	writer io.WriteCloser
	// base is how many bytes the file already held when an appending write
	// opened it; a resume starts there and can see no other position.
	base   int64
	offset int64
	closed bool
}

// Read on a write stream opens a reader for the bytes already on the device:
// that is what a resume compares before appending to them.
func (file *deviceFile) Read(p []byte) (int, error) {
	if file.reader == nil && file.writer != nil && file.base > 0 {
		reader, err := file.remote.runner.OpenRead(file.path)
		if err != nil {
			return 0, mapDeviceError(err, file.path)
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

func (file *deviceFile) Write(p []byte) (int, error) {
	if file.writer == nil {
		return 0, os.ErrInvalid
	}
	count, err := file.writer.Write(p)
	file.offset += int64(count)
	return count, err
}

// Seek answers the positions a transfer asks for: the current one, the start
// of a fresh stream, and the size an appending write already holds. A random
// position is not something adb streams can reach.
func (file *deviceFile) Seek(offset int64, whence int) (int64, error) {
	switch {
	case whence == io.SeekCurrent && offset == 0:
		return file.offset, nil
	case whence == io.SeekStart && offset == file.offset:
		return file.offset, nil
	case whence == io.SeekStart && file.writer != nil && offset == file.base:
		file.offset = offset
		return offset, nil
	case whence == io.SeekStart && offset == 0 && file.offset == 0:
		return 0, nil
	}
	return 0, fmt.Errorf("adb: seeking a stream is not supported")
}

// Truncate is the best effort a stream has. The backend never asks for one on
// a fresh transfer; an upload that failed keeps the bytes it wrote. A resume
// that would have to drop bytes already on the device cannot be expressed.
func (file *deviceFile) Truncate(size int64) error {
	if size == 0 {
		return nil
	}
	return ErrUnsupported
}

func (file *deviceFile) Stat() (os.FileInfo, error) { return file.remote.Lstat(file.path) }

// Sync lets Close do the waiting: the device shell is that buffer.
func (file *deviceFile) Sync() error { return nil }

func (file *deviceFile) Close() error {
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

// mapDeviceError turns the device shells' messages into the errors the panel
// matches, so a file that is not there reads as missing, not as a broken command.
func mapDeviceError(err error, name string) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s: %w", name, os.ErrNotExist)
	case errors.Is(err, os.ErrExist):
		return fmt.Errorf("%s: %w", name, os.ErrExist)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("%s: %w", name, os.ErrPermission)
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "no such file"):
		return fmt.Errorf("%s: %w", name, os.ErrNotExist)
	case strings.Contains(text, "permission denied"):
		return fmt.Errorf("%s: %w", name, os.ErrPermission)
	case strings.Contains(text, "not a directory"):
		return fmt.Errorf("%s: %w", name, os.ErrInvalid)
	case strings.Contains(text, "file exists"):
		return fmt.Errorf("%s: %w", name, os.ErrExist)
	}
	return err
}

type deviceInfo struct {
	name     string
	size     int64
	mode     os.FileMode
	modTime  time.Time
	owner    string
	group    string
	hasOwner bool
}

func (info deviceInfo) Name() string       { return info.name }
func (info deviceInfo) Size() int64        { return info.size }
func (info deviceInfo) Mode() os.FileMode  { return info.mode }
func (info deviceInfo) ModTime() time.Time { return info.modTime }
func (info deviceInfo) IsDir() bool        { return info.mode.IsDir() }
func (info deviceInfo) Sys() any           { return info }

// parseDeviceListing reads the rows of `ls -lA`. Rows it cannot read are
// skipped: a device shell prints what it can, and one odd name must not hide
// the folder.
func parseDeviceListing(out []byte) []os.FileInfo {
	var infos []os.FileInfo
	for _, raw := range bytes.Split(out, []byte{'\n'}) {
		line := strings.TrimRight(string(raw), "\r")
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		if info, ok := parseDeviceLine(line); ok {
			infos = append(infos, info)
		}
	}
	return infos
}

func nextDeviceField(s string) (field, rest string) {
	s = strings.TrimLeft(s, " \t")
	end := strings.IndexAny(s, " \t")
	if end < 0 {
		return s, ""
	}
	return s[:end], s[end+1:]
}

// parseDeviceLine reads one `ls -l` row: the mode, three columns, a size, a
// date and the name. Both toolbox's "2026-12-06 11:00" and coreutils' "Dec 6
// 11:00" (or a year) are accepted.
func parseDeviceLine(line string) (deviceInfo, bool) {
	modeText, rest := nextDeviceField(line)
	if len(modeText) < 10 {
		return deviceInfo{}, false
	}
	mode, ok := parseDeviceMode(modeText)
	if !ok {
		return deviceInfo{}, false
	}
	var columns [3]string // links, owner, group
	for index := range columns {
		columns[index], rest = nextDeviceField(rest)
	}
	sizeText, rest := nextDeviceField(rest)
	if sizeText == "" || columns[0] == "" {
		return deviceInfo{}, false
	}
	var size int64
	if strings.HasSuffix(sizeText, ",") { // a device: "major, minor"
		_, rest = nextDeviceField(rest)
	} else if parsed, err := strconv.ParseInt(sizeText, 10, 64); err == nil && parsed >= 0 {
		size = parsed
	} else {
		return deviceInfo{}, false
	}
	stamp, after := nextDeviceField(rest)
	if stamp == "" {
		return deviceInfo{}, false
	}
	var (
		modTime time.Time
		name    string
	)
	if strings.Contains(stamp, "-") {
		// toolbox: YYYY-MM-DD HH:MM [name]
		clock, tail := nextDeviceField(after)
		parsed, err := time.ParseInLocation("2006-01-02 15:04", stamp+" "+clock, time.UTC)
		if err != nil {
			parsed, err = time.ParseInLocation("2006-01-02 15:04:05", stamp+" "+clock, time.UTC)
		}
		if err != nil {
			return deviceInfo{}, false
		}
		modTime, name = parsed, tail
	} else if month, known := deviceMonths[stamp]; known {
		dayText, afterDay := nextDeviceField(after)
		clock, tail := nextDeviceField(afterDay)
		day, err := strconv.Atoi(dayText)
		if err != nil {
			return deviceInfo{}, false
		}
		if hour, minute, isClock := strings.Cut(clock, ":"); isClock {
			h, hErr := strconv.Atoi(hour)
			m, mErr := strconv.Atoi(minute)
			if hErr != nil || mErr != nil {
				return deviceInfo{}, false
			}
			now := time.Now().UTC()
			modTime = time.Date(now.Year(), month, day, h, m, 0, 0, time.UTC)
			if modTime.After(now.Add(48 * time.Hour)) {
				modTime = modTime.AddDate(-1, 0, 0)
			}
		} else if year, err := strconv.Atoi(clock); err == nil {
			modTime = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
		} else {
			return deviceInfo{}, false
		}
		name = tail
	} else {
		return deviceInfo{}, false
	}
	if mode&os.ModeSymlink != 0 {
		if before, _, found := strings.Cut(name, " -> "); found {
			name = before
		}
	}
	if name == "" || strings.ContainsRune(name, 0) {
		return deviceInfo{}, false
	}
	return deviceInfo{
		name: name, size: size, mode: mode, modTime: modTime,
		owner: columns[1], group: columns[2],
		hasOwner: columns[1] != "" && columns[2] != "",
	}, true
}

var deviceMonths = map[string]time.Month{
	"Jan": time.January, "Feb": time.February, "Mar": time.March,
	"Apr": time.April, "May": time.May, "Jun": time.June,
	"Jul": time.July, "Aug": time.August, "Sep": time.September,
	"Oct": time.October, "Nov": time.November, "Dec": time.December,
}

// parseDeviceMode reads the ten-character type and permission column.
func parseDeviceMode(text string) (os.FileMode, bool) {
	var mode os.FileMode
	switch text[0] {
	case '-', 'f':
	case 'd':
		mode |= os.ModeDir
	case 'l':
		mode |= os.ModeSymlink
	case 'p':
		mode |= os.ModeNamedPipe
	case 's':
		mode |= os.ModeSocket
	case 'c':
		mode |= os.ModeDevice | os.ModeCharDevice
	case 'b':
		mode |= os.ModeDevice
	default:
		return 0, false
	}
	perms := text[1:10]
	for index, char := range perms {
		bit := os.FileMode(0o400 >> index)
		switch char {
		case 'r', 'w', 'x':
			mode |= bit
		case 's':
			mode |= bit | os.ModeSetuid
		case 'S':
			mode |= os.ModeSetuid
		case 't':
			mode |= bit | os.ModeSticky
		case 'T':
			mode |= os.ModeSticky
		case '-':
		default:
			return 0, false
		}
	}
	return mode, true
}
