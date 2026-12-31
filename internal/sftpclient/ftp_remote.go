package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"motty/internal/charset"
	"motty/internal/ftpclient"
)

// FTPAccount is the FTP session a file backend drives: the commands of
// internal/ftpclient this package uses, named at the point of use so a test can
// hand it a deterministic server the same way Remote does for SFTP.
//
// One account is one control connection, and an FTP server takes one command at a
// time on it, which is why a transfer runs on an account of its own.
type FTPAccount interface {
	Getwd() (string, error)
	ReadDir(directory string) ([]ftpclient.Entry, error)
	Stat(name string) (ftpclient.Entry, error)
	Mkdir(directory string) error
	Remove(name string) error
	RemoveDirectory(name string) error
	Rename(oldPath, newPath string) error
	Chmod(name string, mode uint32) error
	OpenRead(name string, offset int64) (io.ReadCloser, error)
	OpenWrite(name string, appendMode bool) (io.WriteCloser, error)
	Close() error
}

// FTPOpener dials one FTP session. The transport hands over a dialer rather than
// a client, because an FTP server takes one command at a time on its control
// connection: a panel that lists a folder while a file uploads needs a session
// for each, which is how every FTP client has worked since the protocol began.
type FTPOpener func() (FTPAccount, error)

// OpenFTP returns the file backend for an FTP or FTPS server. Its listing is
// MLSD where the server speaks it and ls-style text where it does not, so a size
// or a time is as exact as the server chooses to be, and an account has no owner
// to name. encoding is the charset of the server's file names, one of
// charset.Encodings; empty is UTF-8.
func OpenFTP(open FTPOpener, encoding string) Remote {
	return &ftpRemote{open: open, encoding: encoding}
}

// IsFTP reports the FTP backend, so the panel leaves out what FTP cannot do:
// ownership, links and the times a server never reports.
func IsFTP(remote Remote) bool {
	_, ok := remote.(*ftpRemote)
	return ok
}

// ftpRemote is one FTP account as the file panel sees it: a session for its
// commands and one session per transfer in flight.
type ftpRemote struct {
	open     FTPOpener
	encoding string

	mu        sync.Mutex
	session   FTPAccount
	transfers map[*ftpFile]struct{}
	closed    bool
}

// do runs one command on the account's session, dialing it when nothing has
// asked the server yet. A session the server closed between two of the panel's
// requests is opened again rather than reported as broken, because an FTP server
// ends an idle control connection whenever it likes.
func (remote *ftpRemote) do(run func(FTPAccount) error) error { return remote.doRetry(run, true) }

func (remote *ftpRemote) doOnce(run func(FTPAccount) error) error { return remote.doRetry(run, false) }

func (remote *ftpRemote) doRetry(run func(FTPAccount) error, retry bool) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.closed {
		return net.ErrClosed
	}
	for {
		session, err := remote.sessionLocked()
		if err != nil {
			return err
		}
		err = run(session)
		if errors.Is(err, ftpclient.ErrDirectoryState) {
			// The failure concerns the session's original directory, not
			// the requested path. Do not replay the request or map its text.
			_ = session.Close()
			remote.session = nil
			return err
		}
		if !retry || err == nil || !brokenFTP(err) {
			return mapFTPError(err)
		}
		_ = session.Close()
		remote.session = nil
		retry = false
	}
}

func (remote *ftpRemote) sessionLocked() (FTPAccount, error) {
	if remote.session == nil {
		session, err := remote.open()
		if err != nil {
			return nil, err
		}
		remote.session = session
	}
	return remote.session, nil
}

// Close gives up the account's session and every transfer still running on it.
func (remote *ftpRemote) Close() error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.closed {
		return nil
	}
	remote.closed = true
	var ending []*ftpFile
	for file := range remote.transfers {
		ending = append(ending, file)
	}
	remote.transfers = nil
	session := remote.session
	remote.session = nil
	var err error
	if session != nil {
		err = session.Close()
	}
	for _, file := range ending {
		err = errors.Join(err, file.abandon())
	}
	return err
}

// Getwd is the account's own directory, which is the root of what it can show:
// an FTP server commonly confines an account to one tree.
func (remote *ftpRemote) Getwd() (string, error) {
	var directory string
	err := remote.do(func(session FTPAccount) error {
		cwd, err := session.Getwd()
		directory = cwd
		return err
	})
	if err != nil {
		return "", err
	}
	if directory == "" {
		return "/", nil
	}
	return directory, nil
}

var errInvalidFTPName = errors.New("ftp: invalid file name in directory listing")

// ReadDir returns the usable entries alongside an error if any name was
// unsafe. A recursive transfer or removal needs to know the list is partial.
func (remote *ftpRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	var entries []ftpclient.Entry
	err := remote.do(func(session FTPAccount) error {
		listed, err := session.ReadDir(directory)
		entries = listed
		return err
	})
	if err != nil {
		return nil, err
	}
	infos := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		if !validFTPName(entry.Name, remote.encoding) {
			err = errInvalidFTPName
			continue
		}
		infos = append(infos, ftpEntryInfo(entry))
	}
	return infos, err
}

// validFTPName reports whether a listed name is one path component under the
// server's filename encoding. A legacy multibyte encoding such as GBK or
// Shift_JIS can use 0x5C as a character's trailing byte, so raw bytes are
// judged only after decoding the name the way the panel displays it; a real
// separator or control byte remains in the decoded text and is refused.
func validFTPName(name, encoding string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(charset.DecodeFilename(name, encoding), "/\\\x00\r\n")
}

// Lstat describes one name itself. FTP resolves nothing on the client's behalf,
// so Lstat and Stat are the same reading.
func (remote *ftpRemote) Lstat(name string) (os.FileInfo, error) {
	entry, err := remote.stat(name)
	if err != nil {
		return nil, err
	}
	return ftpEntryInfo(entry), nil
}

// Stat is Lstat.
func (remote *ftpRemote) Stat(name string) (os.FileInfo, error) { return remote.Lstat(name) }

func (remote *ftpRemote) stat(name string) (ftpclient.Entry, error) {
	var entry ftpclient.Entry
	err := remote.do(func(session FTPAccount) error {
		info, err := session.Stat(name)
		entry = info
		return err
	})
	return entry, err
}

// Open starts a download.
func (remote *ftpRemote) Open(name string) (io.ReadCloser, error) {
	return remote.openFile(name, os.O_RDONLY)
}

// Create starts an upload of a file the panel is making.
func (remote *ftpRemote) Create(name string) (io.WriteCloser, error) {
	return remote.openFile(name, os.O_WRONLY|os.O_TRUNC)
}

// CreateFile makes an empty file, so a new document has a name before it holds
// anything. It fails if the name already exists.
// Note: FTP has no atomic exclusive-create; this is stat-then-STOR and a race
// with another client can overwrite. Callers that need atomicity must not rely on it.
func (remote *ftpRemote) CreateFile(name string) error {
	file, err := remote.openFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	return file.Close()
}

// Mkdir makes one folder.
func (remote *ftpRemote) Mkdir(name string) error {
	return remote.doOnce(func(session FTPAccount) error { return session.Mkdir(name) })
}

// MkdirAll makes a chain of folders, which is what a transfer carrying a tree
// asks for.
func (remote *ftpRemote) MkdirAll(name string) error {
	return remote.doOnce(func(session FTPAccount) error { return makeFTPDirectories(session, name) })
}

// makeFTPDirectories walks the chain one name at a time, ignoring the folders
// that already exist: FTP has no mkdir -p, and a server answers a repeat with an
// error of its own wording.
func makeFTPDirectories(session FTPAccount, name string) error {
	name = path.Clean("/" + name)
	if name == "/" {
		return nil
	}
	for index := 1; index <= len(name); index++ {
		if index < len(name) && name[index] != '/' {
			continue
		}
		if err := session.Mkdir(name[:index]); err != nil && !alreadyExistsFTP(err) {
			return err
		}
	}
	info, err := session.Stat(name)
	if err != nil {
		return err
	}
	if !info.IsDir {
		return fmt.Errorf("%s: %w", name, os.ErrExist)
	}
	return nil
}

// Remove deletes a file.
func (remote *ftpRemote) Remove(name string) error {
	return remote.doOnce(func(session FTPAccount) error { return session.Remove(name) })
}

// RemoveDirectory deletes a folder, which FTP allows only once it is empty.
func (remote *ftpRemote) RemoveDirectory(name string) error {
	return remote.doOnce(func(session FTPAccount) error { return session.RemoveDirectory(name) })
}

// Rename refuses rather than replace: FTP's RNFR/RNTO always overwrites, and a
// Stat before it still races another client that creates the name in between.
// The panel asks for this one when a name is being chosen, so the answer has to
// be no rather than a maybe; PosixRename is the call for putting a file over
// another. A server that guards the name itself would lift this.
func (remote *ftpRemote) Rename(oldPath, newPath string) error {
	return fmt.Errorf("ftp: rename to %s: %w", newPath, ErrUnsupported)
}

// PosixRename replaces whatever stands at the destination, which is all an FTP
// rename has ever done.
func (remote *ftpRemote) PosixRename(oldPath, newPath string) error {
	return remote.doOnce(func(session FTPAccount) error { return session.Rename(oldPath, newPath) })
}

// Chmod asks the server to set a mode. SITE CHMOD is an extension: a server
// without it says so, and that refusal is the answer the panel shows.
func (remote *ftpRemote) Chmod(name string, mode os.FileMode) error {
	return remote.doOnce(func(session FTPAccount) error { return session.Chmod(name, uint32(mode.Perm())) })
}

// OpenTransferFile opens a stream in the direction the flags ask for. A write
// without O_TRUNC appends, which is how a resume continues the bytes the server
// already holds; a read may be placed at any offset, because FTP has REST for
// exactly that.
func (remote *ftpRemote) OpenTransferFile(name string, flags int) (TransferFile, error) {
	return remote.openFile(name, flags)
}

// openFile dials a session of its own for the transfer, so the panel can list a
// folder and move a file at the same time on one account.
func (remote *ftpRemote) openFile(name string, flags int) (*ftpFile, error) {
	session, err := remote.open()
	if err != nil {
		return nil, mapFTPError(err)
	}
	writing := flags&(os.O_WRONLY|os.O_RDWR) != 0
	excl := flags&os.O_EXCL != 0
	appendMode := writing && flags&os.O_TRUNC == 0 && !excl
	file := &ftpFile{name: name, session: session, writing: writing, remote: remote}
	if writing {
		// STOR cannot reserve a name atomically. Reject known conflicts before writing.
		if excl {
			if _, err := remote.stat(name); err == nil {
				_ = session.Close()
				return nil, fmt.Errorf("%s: %w", name, os.ErrExist)
			} else if !errors.Is(err, os.ErrNotExist) {
				_ = session.Close()
				return nil, err
			}
		}
		if appendMode {
			if info, err := remote.stat(name); err == nil {
				file.size, file.base = info.Size, info.Size
			} else if !errors.Is(err, os.ErrNotExist) {
				_ = session.Close()
				return nil, err
			}
		}
		stream, err := session.OpenWrite(name, appendMode)
		if err != nil {
			_ = session.Close()
			return nil, mapFTPError(err)
		}
		file.closer, file.writer = stream, stream
		if appendMode {
			file.offset = file.base
		}
	} else {
		if info, err := remote.stat(name); err == nil {
			file.size = info.Size
		} else {
			_ = session.Close()
			return nil, err
		}
		stream, err := session.OpenRead(name, 0)
		if err != nil {
			_ = session.Close()
			return nil, mapFTPError(err)
		}
		file.closer, file.reader = stream, stream
	}
	remote.mu.Lock()
	if remote.closed {
		remote.mu.Unlock()
		_ = session.Close()
		return nil, net.ErrClosed
	}
	if remote.transfers == nil {
		remote.transfers = map[*ftpFile]struct{}{}
	}
	remote.transfers[file] = struct{}{}
	remote.mu.Unlock()
	return file, nil
}

func (remote *ftpRemote) forget(file *ftpFile) {
	remote.mu.Lock()
	delete(remote.transfers, file)
	remote.mu.Unlock()
}

// ftpFile is one FTP transfer. The session it runs on belongs to it alone.
type ftpFile struct {
	name    string
	session FTPAccount
	// A transfer runs one way only: FTP has no command that reads and writes on
	// one data connection. The closer ends it and waits for the server to say the
	// bytes arrived.
	closer  io.Closer
	reader  io.Reader
	writer  io.Writer
	writing bool
	// remote gives up the file when it ends, and answers the size a seek to the
	// end of a download asks for.
	remote *ftpRemote
	size   int64
	// base is how many bytes the file already held when an appending write
	// opened it; a resume starts there and can see no other position.
	offset int64
	base   int64
	closed bool
	mu     sync.Mutex
}

func (file *ftpFile) Read(buffer []byte) (int, error) {
	file.mu.Lock()
	reader := file.reader
	file.mu.Unlock()
	if reader == nil {
		return 0, os.ErrInvalid
	}
	count, err := reader.Read(buffer)
	file.mu.Lock()
	file.offset += int64(count)
	file.mu.Unlock()
	return count, err
}

func (file *ftpFile) Write(buffer []byte) (int, error) {
	file.mu.Lock()
	writer := file.writer
	file.mu.Unlock()
	if writer == nil {
		return 0, os.ErrInvalid
	}
	count, err := writer.Write(buffer)
	file.mu.Lock()
	file.offset += int64(count)
	file.mu.Unlock()
	return count, err
}

// Seek moves a download by restarting its transfer at an offset, which is what
// FTP's REST asks the server to do. An upload streams in one direction only: the
// single position a resume needs is the one it started at.
func (file *ftpFile) Seek(offset int64, whence int) (int64, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.closed {
		return 0, net.ErrClosed
	}
	target := offset
	switch whence {
	case io.SeekCurrent:
		target = file.offset + offset
	case io.SeekEnd:
		if file.writing {
			return 0, fmt.Errorf("ftp: seeking an upload is not supported")
		}
		target = file.end() + offset
	}
	if target < 0 {
		return 0, os.ErrInvalid
	}
	if target == file.offset {
		return target, nil
	}
	if file.writing {
		if target == file.base {
			file.offset = target
			return target, nil
		}
		return 0, fmt.Errorf("ftp: seeking an upload is not supported")
	}
	if err := file.endTransfer(); err != nil {
		return 0, err
	}
	stream, err := file.session.OpenRead(file.name, target)
	if err != nil {
		return 0, mapFTPError(err)
	}
	file.closer, file.reader, file.offset = stream, stream, target
	return target, nil
}

// end is the length a seek to the end is measured from, which is the size the
// transfer opened with: an FTP stream cannot ask the server again mid-transfer
// without waiting on a second control connection.
func (file *ftpFile) end() int64 { return file.size }

// endTransfer finishes the transfer in flight, which is where the server says the
// bytes arrived, and frees the session it was running on.
func (file *ftpFile) endTransfer() error {
	if file.closer == nil {
		return nil
	}
	err := file.closer.Close()
	file.closer, file.reader, file.writer = nil, nil, nil
	return mapFTPError(err)
}

// Truncate is the best effort a stream has: FTP writes a whole file at once, so a
// fresh upload is already empty and a resume never drops bytes.
func (file *ftpFile) Truncate(size int64) error {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.writing && (size == 0 && file.base == 0 || size == file.offset) {
		return nil
	}
	if !file.writing && size == 0 {
		return nil
	}
	return ErrUnsupported
}

// Stat reports what the server says about the name now, which is what an
// interrupted upload compares its bytes against.
func (file *ftpFile) Stat() (os.FileInfo, error) {
	if file.remote == nil {
		return nil, os.ErrInvalid
	}
	return file.remote.Lstat(file.name)
}

// Sync lets Close do the waiting: an FTP server answers only once its bytes are
// on disk.
func (file *ftpFile) Sync() error { return nil }

func (file *ftpFile) Close() error {
	file.mu.Lock()
	if file.closed {
		file.mu.Unlock()
		return nil
	}
	file.closed = true
	err := file.endTransfer()
	file.mu.Unlock()
	_ = file.session.Close()
	if owner := file.remote; owner != nil {
		owner.forget(file)
	}
	return err
}

// abandon ends a transfer the remote is going away without.
func (file *ftpFile) abandon() error {
	file.mu.Lock()
	file.closed = true
	err := file.endTransfer()
	file.mu.Unlock()
	return errors.Join(err, file.session.Close())
}

// ftpEntryInfo is one FTP name as the panel's file info.
func ftpEntryInfo(entry ftpclient.Entry) os.FileInfo {
	mode := entry.Mode
	if mode == 0 {
		mode = 0o644
	}
	if entry.IsDir {
		mode |= os.ModeDir
	}
	if entry.Link {
		mode |= os.ModeSymlink
	}
	return &ftpInfo{name: entry.Name, size: entry.Size, mode: mode, modTime: entry.ModTime}
}

type ftpInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
}

func (info *ftpInfo) Name() string       { return info.name }
func (info *ftpInfo) Size() int64        { return info.size }
func (info *ftpInfo) Mode() os.FileMode  { return info.mode }
func (info *ftpInfo) ModTime() time.Time { return info.modTime }
func (info *ftpInfo) IsDir() bool        { return info.mode.IsDir() }
func (info *ftpInfo) Sys() any           { return nil }

// mapFTPError turns a server's words into the errors the panel matches, so a
// name that is not there reads as missing rather than as a failed command.
func mapFTPError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrExist) {
		return err
	}
	if ftpclient.IsPermissionError(err) {
		return fmt.Errorf("%w: %s", os.ErrPermission, err)
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "no such file"), strings.Contains(text, "not found"),
		strings.Contains(text, "cannot find"), strings.Contains(text, "nothing to"),
		strings.Contains(text, "can't check for file existence"),
		strings.Contains(text, "cannot check for file existence"):
		return fmt.Errorf("%w: %s", os.ErrNotExist, err)
	case strings.Contains(text, "exists"), strings.Contains(text, "already"):
		return fmt.Errorf("%w: %s", os.ErrExist, err)
	}
	return err
}

func alreadyExistsFTP(err error) bool {
	return errors.Is(err, os.ErrExist) || strings.Contains(strings.ToLower(err.Error()), "cannot create")
}

// brokenFTP reports a control connection the server has already closed, which is
// ordinary in FTP: an idle session is ended at the server's pleasure.
func brokenFTP(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		strings.Contains(err.Error(), "connection reset") || strings.Contains(err.Error(), "broken pipe") ||
		strings.Contains(err.Error(), "connection was aborted")
}
