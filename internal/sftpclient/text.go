package sftpclient

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/pkg/sftp"
)

const MaxEditFileBytes = 1 << 20

// MaxExternalEditBytes bounds a file opened in the system's editor as bytes,
// for formats such as spreadsheets that are not text. The built-in editor keeps
// MaxEditFileBytes.
const MaxExternalEditBytes = 32 << 20

// MaxOpenDocumentBytes bounds the read behind "open a local copy", which never
// sends anything back: the copy streams to a temporary file, so the limit only
// keeps one copy from consuming all of the disk and can sit far above the
// external edit's 32 MiB.
const MaxOpenDocumentBytes = 1 << 30

var ErrPreviewFileTooLarge = errors.New("file exceeds the preview size limit")
var ErrNotRegularFile = errors.New("sftp: preview requires a regular file")

var (
	ErrEditFileTooLarge     = errors.New("sftp: remote text file exceeds 1 MiB")
	ErrExternalEditTooLarge = errors.New("sftp: remote file exceeds 32 MiB")
	ErrOpenDocumentTooLarge = errors.New("sftp: remote file exceeds the 1 GiB open-as-copy limit")
	ErrUnsupportedEncoding  = errors.New("sftp: remote file is not UTF-8 text")
	ErrRemoteChanged        = errors.New("sftp: remote file changed since it was opened")
	ErrEndpointChanged      = errors.New("sftp: remote endpoint changed")
)

// errReadLimit stops a revision read at the bound its document was opened
// under; for a save it means the remote file changed past that bound.
var errReadLimit = errors.New("sftp: remote file exceeds the document read limit")

// documentRead says how one bounded read reports a file past its bound or not a
// regular file. The operation owns these errors rather than deriving them from
// limit: a preview limit may numerically equal another operation's bound.
type documentRead struct {
	limit      int
	tooLarge   error
	notRegular error
}

// errEditOwnerUnpreserved marks a save that cannot give the replacement the
// original file's owner. The caller then writes in place, which keeps the
// original inode instead of replacing it with one owned by the session account.
var errEditOwnerUnpreserved = errors.New("sftp: cannot preserve the file owner")

var utf8ByteOrderMark = []byte{0xef, 0xbb, 0xbf}

// Revision is the content and endpoint identity captured when a remote file is
// opened. Epoch identifies the worker's opened subsystem instance so writes
// with unknown (empty) endpoint identity are allowed only on the original
// unchanged connection.
type Revision struct {
	Hash       [sha256.Size]byte
	EndpointID string
	Epoch      uint64
}

// NewRevision returns a Revision binding data's SHA-256 hash to endpointID.
func NewRevision(data []byte, endpointID string) Revision {
	return Revision{Hash: sha256.Sum256(data), EndpointID: endpointID}
}

// TextDocument is a bounded UTF-8 remote file prepared for an application-owned
// editor. UTF8BOM preserves an existing byte-order mark without exposing it as
// editable text.
type TextDocument struct {
	Text     string
	Revision Revision
	UTF8BOM  bool
}

func (worker *Worker) openText(client Remote, remotePath string, generation uint64) (TextDocument, error) {
	content, err := worker.readEditBytes(client, remotePath, generation)
	if err != nil {
		return TextDocument{}, err
	}
	doc, err := decodeTextDocument(content)
	if err != nil {
		return TextDocument{}, err
	}
	doc.Revision.EndpointID = endpointIdentity(client)
	doc.Revision.Epoch = worker.currentClientEpoch()
	return doc, nil
}

func (worker *Worker) saveText(client Remote, remotePath, value string, revision Revision, utf8BOM bool, generation uint64) (TextDocument, error) {
	content, err := encodeTextDocument(value, utf8BOM)
	if err != nil {
		return TextDocument{}, err
	}
	if err = worker.replaceDocumentBytes(client, remotePath, content, revision, MaxEditFileBytes, generation); err != nil {
		return TextDocument{}, err
	}
	doc, err := decodeTextDocument(content)
	if err != nil {
		return TextDocument{}, err
	}
	doc.Revision.EndpointID = endpointIdentity(client)
	doc.Revision.Epoch = worker.currentClientEpoch()
	return doc, nil
}

// replaceDocumentBytes saves content over a remote file the user opened at
// revision. It replaces the file atomically through a sibling temporary file,
// which needs write access to the directory, and gives that file the original
// owner and mode before the rename so the save does not hand the file to the
// account the session runs as. Where the directory refuses that but the file
// itself is writable (a root-owned /etc/app with a group-writable config), or
// the server refuses the owner change, it writes the file in place instead, as
// vim does under backupcopy=auto. In-place writing also keeps the original
// inode, ACLs and hard links, at the cost of atomicity.
func (worker *Worker) checkDocumentEndpoint(client Remote, remotePath string, revision Revision) error {
	currentEndpoint := endpointIdentity(client)
	if revision.EndpointID != "" || currentEndpoint != "" {
		if revision.EndpointID != currentEndpoint {
			return fmt.Errorf("%w: %s", ErrEndpointChanged, remotePath)
		}
		return nil
	}
	// When both endpoint IDs are empty (identity unknown), allow saving only
	// on the exact same unchanged worker client epoch.
	if revision.Epoch != 0 && worker.currentClientEpoch() != revision.Epoch {
		return fmt.Errorf("%w: %s", ErrEndpointChanged, remotePath)
	}
	return nil
}

func (worker *Worker) replaceDocumentBytes(client Remote, remotePath string, content []byte, revision Revision, limit int, generation uint64) error {
	if err := worker.checkDocumentEndpoint(client, remotePath, revision); err != nil {
		return err
	}
	advanced, ok := client.(transferRemote)
	if !ok {
		if scp, ok := client.(*scpRemote); ok {
			return worker.replaceSCPDocument(scp, remotePath, content, revision, limit, generation)
		}
		return fmt.Errorf("sftp: atomic remote file replacement is not supported")
	}
	// A save through a symbolic link writes the file it names and keeps the
	// link, as a system editor does.
	target, err := resolveRemotePath(client, remotePath)
	if err != nil {
		return err
	}
	remotePath = target
	if err := worker.checkDocumentRevision(client, remotePath, revision, limit, generation); err != nil {
		return err
	}
	info, exists, err := remoteLstat(advanced, remotePath)
	if err != nil {
		return err
	}
	if !exists || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s", ErrRemoteChanged, remotePath)
	}
	err = worker.replaceDocumentAtomically(client, advanced, remotePath, content, revision, limit, info, generation)
	if !errors.Is(err, errEditOwnerUnpreserved) && !errors.Is(err, os.ErrPermission) {
		return err
	}
	// Nothing was changed: the temporary file could not be created or given the
	// original owner, or could not be moved over the original, and a leftover is
	// removed. Try the file itself; if that is refused too the permission error is
	// the real answer.
	return worker.replaceDocumentInPlace(client, advanced, remotePath, content, revision, limit, generation)
}

// checkDocumentRevision reports ErrEndpointChanged when the write reaches a
// different remote host than revision recorded, or ErrRemoteChanged unless the
// remote file still has the content the editor opened. limit is the bound the
// document was opened under, so a file that grew past it is a change rather
// than a read.
func (worker *Worker) checkDocumentRevision(client Remote, remotePath string, revision Revision, limit int, generation uint64) error {
	if err := worker.checkDocumentEndpoint(client, remotePath, revision); err != nil {
		return err
	}
	current, err := worker.readFileBytes(client, remotePath, generation, documentRead{
		limit: limit, tooLarge: errReadLimit, notRegular: ErrNotRegularFile,
	})
	if err != nil {
		if editReadMeansConflict(err) {
			return fmt.Errorf("%w: %s", ErrRemoteChanged, remotePath)
		}
		return err
	}
	if sha256.Sum256(current) != revision.Hash {
		return fmt.Errorf("%w: %s", ErrRemoteChanged, remotePath)
	}
	return nil
}

func (worker *Worker) replaceDocumentAtomically(client Remote, advanced transferRemote, remotePath string, content []byte, revision Revision, limit int, original os.FileInfo, generation uint64) (err error) {
	temporary, target, err := openEditTemporary(advanced, remotePath)
	if err != nil {
		return err
	}
	committed := false
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, temporary.Close())
		}
		// A replacement that left the original only under its aside name keeps
		// the new content too: removing it would leave neither at the path.
		if !committed && !errors.Is(err, errDocumentStagedKept) {
			_ = advanced.Remove(target)
		}
	}()
	if err = temporary.Truncate(0); err != nil {
		return err
	}
	if _, err = temporary.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err = worker.copy(temporary, bytes.NewReader(content), generation, 0, 0, 0, 0); err != nil {
		return err
	}
	// Close and rename publish the new bytes; the save does not ask the server
	// to fsync. fsync@openssh.com is optional and a gateway can advertise it
	// without answering, which would stall this worker with no request to
	// cancel, as it did for uploads.
	if err = temporary.Close(); err != nil {
		return err
	}
	closed = true
	if err = preserveDocumentOwner(client, advanced, target, original); err != nil {
		return err
	}
	if err = advanced.Chmod(target, original.Mode().Perm()); err != nil {
		return err
	}
	if err = worker.checkDocumentRevision(client, remotePath, revision, limit, generation); err != nil {
		return err
	}
	if worker.canceled(generation) {
		return ErrCanceled
	}
	if err = commitDocument(advanced, target, remotePath); err != nil {
		return err
	}
	committed = true
	return nil
}

// commitDocument moves a saved document's staged copy over the original. A
// server that replaces in one step (posix-rename) and refuses is the answer:
// moving the original aside to try again with plain renames would only put the
// user's file at risk, since a refused move back leaves it under another name.
// The aside renames are for servers that cannot replace in one step at all,
// which includes one that advertises posix-rename but answers that it does not
// support it: that answer means it touched neither file.
func commitDocument(client transferRemote, staged, final string) error {
	if supportsPosixRename(client) {
		err := client.PosixRename(staged, final)
		if !isUnsupportedSFTP(err) {
			return err
		}
		return replaceDocumentAside(client, staged, final, err)
	}
	return replaceDocumentAside(client, staged, final, nil)
}

// errDocumentStagedKept marks a save that moved the original aside and could
// neither put the new content in its place nor move the original back. Both
// files are kept, and the error names them.
var errDocumentStagedKept = errors.New("sftp: the saved content is kept")

// replaceDocumentAside replaces final with staged by moving final aside first,
// for a server that cannot replace in one step. Unlike an upload's replacement
// it never creates final: an original that is gone was deleted since the
// revision check, which is a change the save must report, not cover up.
//
// A failure that leaves both files where they were keeps its cause, so a
// refused rename can still fall back to writing the file in place. One that
// leaves the original only under its aside name does not wrap the cause: there
// is no file at final to write in place, and the error names where it is.
func replaceDocumentAside(client transferRemote, staged, final string, atomicErr error) error {
	aside := remoteAsideName(final)
	if err := client.Rename(final, aside); err != nil {
		if IsPathNotFound(err) {
			return fmt.Errorf("%w: %s", ErrRemoteChanged, final)
		}
		return errors.Join(atomicErr, fmt.Errorf("sftp: move existing file aside: %w", err))
	}
	if err := client.Rename(staged, final); err != nil {
		if restoreErr := client.Rename(aside, final); restoreErr != nil {
			cause := err.Error()
			if atomicErr != nil {
				cause = atomicErr.Error() + "; then " + cause
			}
			return fmt.Errorf("sftp: replace %s: %s; the previous file is kept as %s: %v; %w as %s", final, cause, aside, restoreErr, errDocumentStagedKept, staged)
		}
		return errors.Join(atomicErr, err)
	}
	// The new file is in place. A sibling the server will not delete is only
	// clutter; the save itself succeeded.
	_ = client.Remove(aside)
	return nil
}

// preserveDocumentOwner gives the staged replacement the original file's owner
// and group before the rename publishes it. A save replaces the inode, so
// without this the file would end up owned by the account the session runs as.
// A server that does not report ownership has no claim the save could break;
// one that refuses the change (not root, or a group the account may not use) is
// reported, so the caller writes in place and keeps the original inode.
func preserveDocumentOwner(client Remote, advanced transferRemote, staged string, original os.FileInfo) error {
	wanted, ok := documentOwner(original)
	if !ok {
		return nil
	}
	stagedInfo, exists, err := remoteLstat(advanced, staged)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("sftp: staged file disappeared: %s", staged)
	}
	current, ok := documentOwner(stagedInfo)
	if !ok {
		return nil
	}
	if current.UID == wanted.UID && current.GID == wanted.GID {
		return nil
	}
	changer, ok := client.(interface {
		Chown(string, uint32, uint32) error
	})
	if !ok {
		return fmt.Errorf("%w: the server cannot change ownership", errEditOwnerUnpreserved)
	}
	if err := changer.Chown(staged, wanted.UID, wanted.GID); err != nil {
		return fmt.Errorf("%w: %w", errEditOwnerUnpreserved, err)
	}
	return nil
}

// documentOwner returns the numeric owner the server reported, if it did.
func documentOwner(info os.FileInfo) (*sftp.FileStat, bool) {
	stat, ok := info.Sys().(*sftp.FileStat)
	if !ok || stat == nil {
		return nil, false
	}
	return stat, true
}

// replaceDocumentInPlace truncates and rewrites the file itself. The revision is
// checked once more right before the truncation, the last point at which a
// concurrent change can still be told apart from our own write.
func (worker *Worker) replaceDocumentInPlace(client Remote, advanced transferRemote, remotePath string, content []byte, revision Revision, limit int, generation uint64) (err error) {
	if err = worker.checkDocumentRevision(client, remotePath, revision, limit, generation); err != nil {
		return err
	}
	if worker.canceled(generation) {
		return ErrCanceled
	}
	file, err := advanced.OpenTransferFile(remotePath, os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if _, err = worker.copy(file, bytes.NewReader(content), generation, 0, 0, 0, 0); err != nil {
		return err
	}
	return nil
}

func editReadMeansConflict(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, errReadLimit) || errors.Is(err, ErrEditFileTooLarge) || errors.Is(err, ErrExternalEditTooLarge) || errors.Is(err, ErrPreviewFileTooLarge) || errors.Is(err, ErrUnsupportedEncoding) || errors.Is(err, ErrNotRegularFile)
}

func (worker *Worker) readEditBytes(client Remote, remotePath string, generation uint64) ([]byte, error) {
	return worker.readFileBytes(client, remotePath, generation, documentRead{
		limit: MaxEditFileBytes, tooLarge: ErrEditFileTooLarge, notRegular: ErrUnsupportedEncoding,
	})
}

func openDocumentRead(client Remote, remotePath string, read documentRead) (io.ReadCloser, int, bool, error) {
	if remotePath == "" {
		return nil, 0, false, fmt.Errorf("sftp: remote text path is empty")
	}
	const packetSize = 32 << 10
	capacity := min(read.limit, packetSize)
	var singlePacket bool
	if advanced, ok := client.(transferRemote); ok {
		// Stat follows a symbolic link to the regular file it names: opening a
		// selected link reads its target, as the system's editor does.
		info, err := statRemote(advanced, remotePath)
		if err != nil {
			return nil, 0, false, err
		}
		if !info.Mode().IsRegular() {
			return nil, 0, false, fmt.Errorf("%w: %s", read.notRegular, remotePath)
		}
		if info.Size() > int64(read.limit) {
			return nil, 0, false, read.tooLarge
		}
		// WriteTo stats the path again just to choose sequential reads for
		// files that fit in one packet. We already have that hint. Still
		// read to EOF and enforce the limit in case the file has grown.
		if size := info.Size(); size >= 0 && size <= packetSize {
			capacity, singlePacket = int(size), true
		}
	}
	source, err := client.Open(remotePath)
	if err != nil {
		return nil, 0, false, err
	}
	return source, capacity, singlePacket, nil
}

func (worker *Worker) readFileBytes(client Remote, remotePath string, generation uint64, read documentRead) ([]byte, error) {
	source, capacity, singlePacket, err := openDocumentRead(client, remotePath, read)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	if writerTo, ok := source.(io.WriterTo); ok && !singlePacket {
		// One request at a time costs a round trip per 32 KiB, which a distant
		// server turns into seconds for a few megabytes. WriteTo keeps a window
		// of reads in flight and delivers them in order, as downloads do.
		sink := &boundedBytes{worker: worker, generation: generation, limit: read.limit, tooLarge: read.tooLarge}
		_, err := writerTo.WriteTo(sink)
		switch {
		case sink.err != nil:
			return nil, sink.err
		case err == nil:
			return append([]byte{}, sink.data...), nil
		case sink.started:
			return nil, err
		}
		// A server that refuses a stat on an open file still reads fine one
		// request at a time; nothing was delivered, so the source is untouched.
	}
	pair := bufferPool.Get().(*[2][32 * 1024]byte)
	defer bufferPool.Put(pair)
	buffer := pair[0][:]
	content := make([]byte, 0, capacity)
	for {
		if worker.canceled(generation) {
			return nil, ErrCanceled
		}
		count, readErr := source.Read(buffer)
		if count > 0 {
			if len(content)+count > read.limit {
				return nil, read.tooLarge
			}
			content = append(content, buffer[:count]...)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return content, nil
			}
			return nil, readErr
		}
		if count == 0 {
			return nil, io.ErrNoProgress
		}
	}
}

// writeCopyFile streams a remote file into localPath for "open a local copy".
// The caller owns the temporary file once it succeeds; on any error it is
// removed, including one that happens after writing started. No remote bytes
// are kept in memory between the worker and the save dialog.
func (worker *Worker) writeCopyFile(client Remote, remotePath, localPath string, generation uint64) (written int64, err error) {
	if localPath == "" {
		return 0, fmt.Errorf("sftp: local copy path is empty")
	}
	defer func() {
		if err != nil {
			_ = os.Remove(localPath)
		}
	}()
	read := documentRead{
		limit: MaxOpenDocumentBytes, tooLarge: ErrOpenDocumentTooLarge, notRegular: ErrNotRegularFile,
	}
	source, _, singlePacket, err := openDocumentRead(client, remotePath, read)
	if err != nil {
		return 0, err
	}
	defer source.Close()
	if worker.canceled(generation) {
		return 0, ErrCanceled
	}
	file, err := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer func() {
		closeErr := file.Close()
		if err == nil && closeErr != nil {
			err = closeErr
		} else if err != nil && closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		if err != nil {
			_ = os.Remove(localPath)
		}
	}()
	if writerTo, ok := source.(io.WriterTo); ok && !singlePacket {
		sink := &boundedFile{
			worker: worker, generation: generation, limit: read.limit, tooLarge: read.tooLarge, file: file,
		}
		_, writeErr := writerTo.WriteTo(sink)
		switch {
		case sink.err != nil:
			return sink.written, sink.err
		case writeErr == nil:
			return sink.written, nil
		case sink.started:
			return sink.written, writeErr
		}
		// The server refused a stat on the open file and delivered nothing, so
		// the source is untouched and can be read one request at a time.
	}
	pair := bufferPool.Get().(*[2][32 * 1024]byte)
	defer bufferPool.Put(pair)
	buffer := pair[0][:]
	for {
		if worker.canceled(generation) {
			return written, ErrCanceled
		}
		count, readErr := source.Read(buffer)
		if count > 0 {
			if written+int64(count) > int64(read.limit) {
				return written, read.tooLarge
			}
			n, writeErr := file.Write(buffer[:count])
			written += int64(n)
			if writeErr != nil {
				return written, writeErr
			}
			if n != count {
				return written, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) && !isSubsystemLost(readErr) {
				return written, nil
			}
			return written, readErr
		}
		if count == 0 {
			return written, io.ErrNoProgress
		}
	}
}

// boundedFile streams what a pipelined read delivers straight to a local file,
// refusing the byte that would pass the limit and noticing a cancellation
// between chunks.
type boundedFile struct {
	worker     *Worker
	generation uint64
	limit      int
	tooLarge   error
	file       *os.File
	written    int64
	started    bool
	err        error
}

func (sink *boundedFile) Write(chunk []byte) (int, error) {
	if sink.worker.canceled(sink.generation) {
		sink.err = ErrCanceled
		return 0, sink.err
	}
	if sink.written+int64(len(chunk)) > int64(sink.limit) {
		sink.err = sink.tooLarge
		return 0, sink.err
	}
	sink.started = true
	n, err := sink.file.Write(chunk)
	sink.written += int64(n)
	if err != nil {
		sink.err = err
		return n, err
	}
	if n != len(chunk) {
		sink.err = io.ErrShortWrite
		return n, sink.err
	}
	return n, nil
}

// boundedBytes collects what a pipelined read delivers, refusing the byte that
// would pass the limit and noticing a cancellation between chunks.
type boundedBytes struct {
	worker     *Worker
	generation uint64
	limit      int
	tooLarge   error
	data       []byte
	started    bool
	err        error
}

func (sink *boundedBytes) Write(chunk []byte) (int, error) {
	if sink.worker.canceled(sink.generation) {
		sink.err = ErrCanceled
		return 0, sink.err
	}
	if len(sink.data)+len(chunk) > sink.limit {
		sink.err = sink.tooLarge
		return 0, sink.err
	}
	sink.started = true
	if sink.data == nil {
		sink.data = make([]byte, 0, min(sink.limit, max(len(chunk), 32*1024)))
	}
	sink.data = append(sink.data, chunk...)
	return len(chunk), nil
}

func decodeTextDocument(content []byte) (TextDocument, error) {
	document := TextDocument{Revision: NewRevision(content, "")}
	if bytes.HasPrefix(content, utf8ByteOrderMark) {
		document.UTF8BOM = true
		content = content[len(utf8ByteOrderMark):]
	}
	if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		return TextDocument{}, ErrUnsupportedEncoding
	}
	document.Text = string(content)
	return document, nil
}

func encodeTextDocument(value string, utf8BOM bool) ([]byte, error) {
	if !utf8.ValidString(value) || strings.IndexByte(value, 0) >= 0 {
		return nil, ErrUnsupportedEncoding
	}
	size := len(value)
	if utf8BOM {
		size += len(utf8ByteOrderMark)
	}
	if size > MaxEditFileBytes {
		return nil, ErrEditFileTooLarge
	}
	content := make([]byte, 0, size)
	if utf8BOM {
		content = append(content, utf8ByteOrderMark...)
	}
	content = append(content, value...)
	return content, nil
}

func openEditTemporary(client transferRemote, remotePath string) (TransferFile, string, error) {
	// Do not append to the source basename: it may already use NAME_MAX bytes.
	// Keep the temporary sibling short while separating simultaneous targets.
	identity := sha256.Sum256([]byte(remotePath))
	directory := path.Dir(remotePath)
	for attempt := 0; attempt < 16; attempt++ {
		target := path.Join(directory, fmt.Sprintf(".motty.edit-%x-%02x.part", identity[:8], attempt))
		file, err := client.OpenTransferFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err == nil {
			return file, target, nil
		}
		if !errors.Is(err, os.ErrExist) && !os.IsExist(err) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("sftp: cannot reserve temporary file for %s", remotePath)
}
