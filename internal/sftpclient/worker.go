package sftpclient

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/vivaui/viva/leaks"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pkg/sftp"
)

const (
	maxQueuedRequests  = 32
	maxTransferItems   = 100_000
	maxTransferDepth   = 128
	remoteScanParallel = 4
)

var (
	// ErrCanceled reports an operation interrupted by Cancel, CancelTransfer, or Close.
	ErrCanceled = errors.New("sftp: operation canceled")
	// ErrDestinationExists reports that an explicit overwrite decision is required.
	ErrDestinationExists = errors.New("sftp: destination exists")
	// ErrDownloadDirectory reports a folder at a picked file's destination.
	ErrDownloadDirectory = errors.New("sftp: destination is a directory, choose another file name")
	// ErrPathTraversal reports an unsafe name returned by a remote server.
	ErrPathTraversal = errors.New("sftp: path escapes transfer root")
	// ErrSymbolicLink reports a symbolic link that a recursive transfer refuses to follow.
	ErrSymbolicLink = errors.New("sftp: symbolic links are not transferred")
	// ErrDownloadSymlink identifies a link at a picked local destination.
	ErrDownloadSymlink = fmt.Errorf("%w: download destination", ErrSymbolicLink)
	// ErrResumeMismatch reports that an existing partial file is not a prefix of the source.
	ErrResumeMismatch = errors.New("sftp: partial file does not match source")
	// ErrUploadFinalizeTimeout reports that the server stopped answering while
	// an upload was being committed. The partial file is kept for a resume.
	ErrUploadFinalizeTimeout = errors.New("sftp: upload finalization timed out")
	// ErrInterrupted reports a transfer a lost connection stopped. Its partial
	// file is kept, and a worker opened on the same server can continue it.
	ErrInterrupted = errors.New("sftp: connection interrupted the transfer")
)

// DestinationConflict records which decision is pending for this attempt.
type DestinationConflict uint8

const (
	NoConflict DestinationConflict = iota
	DestinationExists
	DestinationChanged
	DestinationRemoved
)

type ConflictError struct {
	kind                DestinationConflict
	Path                string
	source, destination os.FileInfo
	downloadTarget      *DownloadTarget
}

func (err *ConflictError) Error() string {
	switch err.kind {
	case DestinationChanged:
		return "sftp: destination changed: " + err.Path
	case DestinationRemoved:
		return "sftp: destination removed: " + err.Path
	}
	return fmt.Sprintf("%s: %s", ErrDestinationExists, err.Path)
}

func (err *ConflictError) Is(target error) bool {
	return target == ErrDestinationExists && err.kind != DestinationRemoved
}

// DestinationConflictOf also recognizes backends that only return the
// destination-exists sentinel, without a path or file details.
func DestinationConflictOf(err error) DestinationConflict {
	if conflict, ok := errors.AsType[*ConflictError](err); ok && conflict.kind != NoConflict {
		return conflict.kind
	}
	if errors.Is(err, ErrDestinationExists) {
		return DestinationExists
	}
	return NoConflict
}

func (err *ConflictError) uploadDetails() *UploadConflictDetails {
	if err.source == nil || err.destination == nil || !err.source.Mode().IsRegular() || !err.destination.Mode().IsRegular() {
		return nil
	}
	return &UploadConflictDetails{
		RemotePath:    err.Path,
		LocalSize:     err.source.Size(),
		RemoteSize:    err.destination.Size(),
		LocalModTime:  err.source.ModTime(),
		RemoteModTime: err.destination.ModTime(),
	}
}

// Operation identifies the request that produced a Result.
type Operation uint8

const (
	OperationList Operation = iota + 1
	OperationDownload
	OperationUpload
	OperationCreateDirectory
	OperationCreateFile
	OperationRename
	OperationRemoveFile
	OperationRemoveDirectory
	OperationChmod
	OperationChown
	OperationOpenText
	OperationSaveText
	OperationSymlink
	OperationOpenDocument
	OperationSaveDocument
	OperationReadDocument
	OperationMoveSelection
	// OperationOpenBinary and OperationSaveBinary carry a file the system's
	// editor opens as bytes, within MaxExternalEditBytes.
	OperationOpenBinary
	OperationSaveBinary
	// OperationRemoteCopy copies files from another server into this worker's
	// server. The source is read through its own subsystem opener; the data
	// never goes through this computer's disk.
	OperationRemoteCopy
	// OperationDirectCopy is a server-to-server copy the servers run between
	// themselves, so not even the bytes travel over this computer. The work of
	// one runs in the workbench-provided DirectJob.Run of the request.
	OperationDirectCopy
	// OperationChmodSelection changes permissions on selected paths, and can
	// also walk every folder below a selected directory.
	OperationChmodSelection
	OperationReadLink
	OperationSaveLinkAs
)

// ExistingPolicy controls what a transfer does when its final destination or
// same-directory partial file already exists.
type ExistingPolicy uint8

const (
	ExistingFail ExistingPolicy = iota
	ExistingReplace
	ExistingResume
	// ExistingSkip leaves files that are already there alone and merges
	// folders: what is missing is copied, what exists is kept.
	ExistingSkip
	// ExistingKeepBoth retries a single-file upload under a numbered name.
	ExistingKeepBoth
)

type TransferState uint8

const (
	TransferQueued TransferState = iota + 1
	TransferRunning
	TransferCompleted
	TransferFailed
	TransferCanceled
	// TransferPaused is a transfer the user stopped, started or not; it keeps its
	// place and resumes where it was.
	TransferPaused
	// TransferInterrupted is a transfer a lost connection stopped. Its partial
	// file stays, and a worker on the same server continues it.
	TransferInterrupted
	// TransferSkipped is a folder detail whose destination was left intact.
	TransferSkipped
)

// UploadSkips counts skipped files. Uploads count their sizes toward progress.
// Skipping a picked download leaves the destination untouched and reads no bytes.
type UploadSkips struct {
	Files int
	Bytes int64
}

// UploadConflictDetails compares the two regular files at the time of a conflict.
type UploadConflictDetails struct {
	RemotePath                  string
	LocalSize, RemoteSize       int64
	LocalModTime, RemoteModTime time.Time
}

type TransferSnapshot struct {
	ID          uint64
	Operation   Operation
	Source      string
	Destination string
	Recursive   bool
	State       TransferState
	Conflict    DestinationConflict
	FilesDone   int
	FilesTotal  int
	Files       *TransferFiles // regular files of this folder transfer attempt
	BytesDone   int64
	BytesTotal  int64
	// ArchiveStage tracks a compressed transfer across retries and reconnects.
	ArchiveStage ArchiveStage
	// ArchiveFallback lets an automatic compressed upload continue as an
	// ordinary upload when the server cannot run tar and gzip.
	ArchiveFallback bool
	// SourceModTime is the local source's modification time when this attempt
	// read it. A resume adopts the acknowledged prefix only while the source is
	// still that file: the size alone cannot tell an in-place edit apart.
	SourceModTime time.Time
	// UploadConflict is a read-only comparison for this attempt, when available.
	UploadConflict *UploadConflictDetails
	// keepBothBase is the original conflicting path, even after Destination
	// starts showing the numbered copy. A reconnect must keep that choice.
	keepBothBase string
	// A reconnect must retain the destination the user agreed to replace.
	downloadTarget *DownloadTarget
	// BytesPerSecond is the recent speed of a running transfer, smoothed; zero
	// until there is something to measure and while paused.
	BytesPerSecond int64
	Resumed        int64
	Skipped        UploadSkips
	Error          string
	Retryable      bool
	QueuedAt       time.Time
	// QueueOrder breaks timestamp ties across workers. A retry enters again.
	QueueOrder uint64
	StartedAt  time.Time
	FinishedAt time.Time
}

var transferQueueOrder atomic.Uint64

// Entry is one remote directory item prepared for presentation.
type Entry struct {
	Name        string
	Size        int64
	Mode        os.FileMode
	CreatedTime time.Time
	ModTime     time.Time
	// UID and GID are the numeric owner and group when the server sent them
	// (HasOwner); Owner and Group are their names when the server's account
	// files had them.
	UID, GID     uint32
	HasOwner     bool
	Owner, Group string
	// For a symbolic link, LinkTarget is what it points at and LinkDir says the
	// target is a folder, so the link is opened like one. LinkBroken says the
	// target does not exist. Resolved only for the first maxLinkLookups links of
	// a folder.
	LinkTarget string
	LinkDir    bool
	LinkBroken bool
	LinkMode   os.FileMode
}

// IsDir reports a folder, or a link that points at one.
func (entry Entry) IsDir() bool { return entry.Mode.IsDir() || entry.LinkDir }

// IsLink reports a symbolic link.
func (entry Entry) IsLink() bool { return entry.Mode&os.ModeSymlink != 0 }

// maxLinkLookups bounds the round trips a listing spends on resolving links.
const maxLinkLookups = 200

// Result is the immutable completion of one worker request.
type Result struct {
	// ListID echoes the caller's opaque listing token, including deferred links.
	// Legacy List/Prefetch calls use zero; transfer task identity is independent.
	ListID           uint64
	Data             []byte // immutable bounded bytes for independent document windows
	EndpointIdentity string // verified host identity of the client that handled the operation
	ClientEpoch      uint64 // unique subsystem epoch of the client that handled the operation
	// Background marks the result of Prefetch: a listing the caller asked for in
	// advance. It is the caller's to cache, not to show as the outcome of an
	// action, and its failure is not worth reporting.
	Background bool
	// NamesOnly marks a listing made by ListNames: owner names and link targets
	// were not resolved.
	NamesOnly   bool
	Operation   Operation
	TransferID  uint64
	Recursive   bool
	Path        string
	Entries     []Entry
	LocalPath   string
	Destination string
	Mode        os.FileMode
	// Owner and Group echo the user and group an ownership change was asked
	// for, as the caller named them.
	Owner, Group string
	Bytes        int64
	Files        int
	// Removed and Failures describe a removal: how many entries left the
	// server, and how many a forced removal could not delete. A forced
	// removal keeps going after a failure, so both can be non-zero.
	Removed  int
	Failures int
	Resumed  int64
	Skipped  UploadSkips
	Document TextDocument
	// Approximate marks a listing read from `ls` output because the server has
	// no SFTP: names are exact, times and link details may not be.
	Approximate bool
	// LinksPending marks a listing sent before its symbolic links were resolved;
	// a FollowUp result with the same Path carries the resolved entries.
	LinksPending bool
	// FollowUp marks that later listing. It is the same directory as an earlier
	// result; the caller updates what it shows without moving the selection.
	FollowUp bool
	Err      error

	// links is the deferred resolution run publishes after this result, so the
	// first listing always reaches the caller before the follow-up.
	links *linkJob
}

// linkJob is the symbolic-link resolution one listing defers to its own
// goroutine. entries is a clone: the first result may be read by the caller
// while this mutates the clone.
type linkJob struct {
	listID      uint64
	client      Remote
	directory   string
	entries     []Entry
	generation  uint64
	background  bool
	approximate bool
}

// RemoteSource opens one file subsystem on the server a remote copy reads from.
// Every attempt opens its own subsystem, so a transfer history never keeps a
// connection open. Closing it must end a read that is waiting on the network.
type RemoteSource func() (Remote, error)

// RemoteCopyRequest is one batch of source paths copied into a folder on this
// worker's server. Sources are absolute paths under SourceRoot, which names the
// folder the transfer's description speaks of.
type RemoteCopyRequest struct {
	Source      RemoteSource
	SourceRoot  string
	Sources     []string
	Destination string
	Recursive   bool
	Policy      ExistingPolicy
}

type request struct {
	sources       []string
	listID        uint64
	data          []byte
	id            uint64
	background    bool // a listing nobody is waiting on: its Result says so
	startupFolder bool
	fallback      string // the folder a startup folder listing falls back to, empty for the server's working directory
	namesOnly     bool   // a listing for path completion: names and the directory bit
	operation     Operation
	remote        string
	// archiveCommand runs on the connection that owns this transfer.
	archiveCommand ArchiveCommand
	// archiveFallback falls back to an ordinary upload when compression is
	// unavailable on the server; explicit compressed uploads leave it false.
	archiveFallback bool
	// force makes a removal keep going after an entry fails and treat an
	// entry that was already gone as removed. It is the panel's forced
	// delete, not a permission bypass: the server still decides every unlink.
	force          bool
	local          string
	destination    string
	mode           os.FileMode
	owner          string
	group          string
	text           string
	revision       Revision
	utf8BOM        bool
	recursive      bool
	policy         ExistingPolicy
	downloadTarget *DownloadTarget
	isolatedUpload bool
	contentParents bool
	// limit is how many bytes a document read may return; the caller sizes it
	// from the preview setting.
	limit int
	// trusted is how many leading bytes of an interrupted upload's partial
	// file this process wrote in an earlier attempt. The worker resumes from
	// there without reading those bytes back to verify them.
	trusted int64
	// trustedTotal is the source size the trusted prefix was recorded against,
	// checked when the upload starts so a source that changed size meanwhile
	// is verified instead.
	trustedTotal int64
	// trustedModTime is the source modification time the trusted prefix was
	// recorded against. The size check cannot see an in-place edit, so the
	// time is compared as well.
	trustedModTime time.Time
	// copySource opens a subsystem on the server to read from, and
	// copySources/copyRoot name the batch copied into destination.
	copySource  RemoteSource
	copySources []string
	copyRoot    string
	// direct is the server-run job of an OperationDirectCopy request.
	direct DirectJob
	// contentOpen, contentInfo and contentIdentity carry an upload whose bytes
	// come from the page rather than a local path: a browser grants a picked
	// file's contents, not a path the worker could reopen.
	contentOpen     func() (io.ReadCloser, error)
	contentInfo     os.FileInfo
	contentIdentity string
	// sink is a download's destination when the page owns it, as a browser's
	// save dialog does. sinkDone runs once when the transfer ends, so the page
	// can commit or abandon what it wrote.
	sink     io.Writer
	sinkDone func(error)
	// zip packs a folder selected for a page's download into one archive.
	zip bool
	// removalEpoch is the worker's removal epoch when a removal was asked
	// for; CancelRemovals moves the epoch on and so stops it.
	removalEpoch uint64
}

type transferRecord struct {
	request  request
	snapshot TransferSnapshot
	settled  bool
	// paused holds the transfer back; active says a goroutine is running it.
	paused, active bool
	// executing is true while runTransfer is inside execute; overlapped is set
	// when two or more transfers execute on the subsystem at once; probing is
	// true while waiting for exclusive subsystem access to probe a failed item
	// serially so schedule does not start new concurrent transfers mid-probe.
	executing, overlapped, probing bool
	// canceledByUser is set by CancelTransfer, the user's own decision to give
	// the transfer up. Cancel and Close end a transfer too, but they are about
	// the connection, and what the transfer left behind is kept for a retry.
	canceledByUser bool
	// interrupted is set by Interrupt, which a lost connection calls before it
	// closes the worker. The goroutine that was running the transfer finishes
	// without overwriting the state, so a new worker can continue it.
	interrupted bool
	// The target shown in the pending prompt. Only explicit approval adopts it.
	conflictTarget *DownloadTarget
	// source is the live subsystem of a remote copy, so a cancel can close the
	// read it is waiting on. It is nil for every other operation, and for a
	// remote copy between attempts.
	source io.Closer
	// The speed is measured over at least rateWindow, then smoothed.
	rateAt        time.Time
	rateBytes     int64
	rate          float64
	lastTrafficAt time.Time
}

// rateWindow is the shortest interval a transfer's speed is measured over.
const rateWindow = 400 * time.Millisecond

// A rate is no longer representative after three seconds without a new byte.
const rateIdleTimeout = 3 * time.Second

// Progress counters remain exact for every chunk. UI notifications need at
// most one wake per display frame, even when a fast download writes thousands
// of 32 KiB chunks per second. State changes bypass this limit.
const progressFrameInterval = time.Second / 60

// DefaultParallel is how many transfers run at once unless told otherwise;
// MaxParallel is the most that can be asked for.
const (
	DefaultParallel = 2
	MaxParallel     = 6
)

// bufferPool holds the copy buffers, so a transfer borrows 64 KiB while it runs
// and nothing is kept between transfers.
var bufferPool = sync.Pool{New: func() any { return new([2][32 * 1024]byte) }}

type remoteCreator interface {
	Create(path string) (io.WriteCloser, error)
}

type remoteDirectoryCreator interface {
	Mkdir(path string) error
}

type remoteRenamer interface {
	Rename(oldPath, newPath string) error
}

type remoteFileRemover interface {
	Remove(path string) error
}

type remoteDirectoryRemover interface {
	RemoveDirectory(path string) error
}

// remoteLinker reports what a path itself is, rather than what a link at it
// points to, so a link to a folder is not emptied through the link.
type remoteLinker interface {
	Lstat(path string) (os.FileInfo, error)
}

type remoteChmod interface {
	Chmod(path string, mode os.FileMode) error
}

type remoteChown interface {
	Chown(path string, uid, gid uint32) error
}

type remoteLinks interface {
	ReadLink(path string) (string, error)
	Stat(path string) (os.FileInfo, error)
	Symlink(target, link string) error
}

type remoteChtimes interface {
	Chtimes(path string, atime, mtime time.Time) error
}

// Worker runs SFTP operations on one explicitly opened subsystem. Everything but
// transfers goes through one goroutine and one fixed-capacity request queue, in
// order. A transfer runs on a goroutine of its own, at most Parallel of them at a
// time, which exists only while the transfer does; an idle worker has no timer.
// The subsystem is opened only after an explicit request.
type Worker struct {
	open     func() (Remote, error)
	notify   func()
	requests chan request
	results  chan Result
	done     chan struct{}
	finished chan struct{}
	close    sync.Once

	mu           sync.Mutex
	client       Remote
	clientEpoch  uint64
	lastEndpoint EndpointVerifier
	generation   uint64
	nextID       uint64
	transfers    []transferRecord
	parallel     int
	// resume is closed and replaced whenever a paused transfer may go on or be
	// stopped, which wakes those waiting in a copy loop.
	resume chan struct{}
	// serial latches for serialGen (the active subsystem generation) once a
	// serial probe of a concurrent SSH_FX_FAILURE succeeds, proving the server
	// refused concurrency rather than the item itself. schedule caps active
	// transfers at one while latched or probing, and folder uploads move one
	// item at a time. serialWait wakes waiters when a transfer yields/finishes.
	serial     bool
	serialGen  uint64
	serialWait chan struct{}
	// transferGroup counts the goroutines running transfers.
	transferGroup sync.WaitGroup
	// linksGroup counts the goroutines resolving a listing's symbolic links after
	// the listing itself was published.
	linksGroup sync.WaitGroup
	clock      func() time.Time
	progressAt time.Time   // last progress-only notification, protected by mu
	rateTimer  *time.Timer // one deadline for all published speeds, protected by mu
	// cancelGrace is how long a canceled upload may take to stop on its own
	// before the connection is dropped (uploadCancelGrace).
	cancelGrace time.Duration
	// finalizeTimeout bounds each request that commits an upload: close, chmod,
	// times and rename. A server that never answers one of them must not leave
	// the transfer at "finishing" forever.
	finalizeTimeout time.Duration
	// commitGrace caps the wait for a rename reply that missed its deadline and
	// is the window of each directory query that then confirms the commit.
	commitGrace time.Duration
	// ids are the user and group names the server's account files gave, read
	// once, on the first listing.
	ids          IDNames
	idsTried     bool
	dropTimes    bool        // the zero value keeps times
	symlinkMode  SymlinkMode // the zero value preserves symbolic links
	handles      *handleBudget
	largeUploads *largeUploadBudget
	// filenames is the encoding the server's file names are in, set by
	// SetFilenameEncoding; nil or "" means UTF-8.
	filenames atomic.Pointer[string]
	// removalGroup counts the goroutines running removals beside the queue.
	removalGroup sync.WaitGroup
	// removalEpoch moves on with every CancelRemovals; removalProgress counts
	// the entries the running removal deleted, and removalNotifyAt is when
	// the owner was last woken for that count (Unix nanoseconds).
	removalEpoch    atomic.Uint64
	removalProgress atomic.Int64
	removalNotifyAt atomic.Int64
}

func NewWorker(open func() (Remote, error), notify func()) *Worker {
	worker := &Worker{
		open: open, notify: notify,
		requests: make(chan request, maxQueuedRequests),
		results:  make(chan Result, maxQueuedRequests),
		done:     make(chan struct{}), finished: make(chan struct{}),
		parallel: DefaultParallel, resume: make(chan struct{}), clock: time.Now,
		cancelGrace:     uploadCancelGrace,
		finalizeTimeout: uploadFinalizeTimeout,
		commitGrace:     uploadCommitGrace,
		handles:         newHandleBudget(defaultInitialOpenHandles, defaultMaxOpenHandles),
		largeUploads:    newLargeUploadBudget(uploadLargeFilesLimit),
	}
	liveWorkers.Acquire()
	go worker.run()
	return worker
}

// liveWorkers counts workers that were created and not yet closed.
var liveWorkers = leaks.New("sftp workers")

func (worker *Worker) List(remotePath string) bool {
	return worker.ListWithID(remotePath, 0)
}

// ListNames asks for a directory listing for path completion: names and the
// directory bit only. Owner names and symbolic-link targets are not resolved,
// so the listing costs one round trip however many links the directory holds.
// Its Result says NamesOnly.
func (worker *Worker) ListNames(remotePath string) bool {
	return worker.enqueue(request{operation: OperationList, remote: remotePath, namesOnly: true})
}

func (worker *Worker) ListWithID(remotePath string, id uint64) bool {
	return worker.enqueue(request{operation: OperationList, remote: remotePath, listID: id})
}

// ListStartupFolder lists the configured startup folder, and falls back to
// fallback when that folder cannot be read; an empty fallback is the server's
// working directory.
func (worker *Worker) ListStartupFolder(remotePath, fallback string, id uint64) bool {
	return worker.enqueue(request{operation: OperationList, remote: remotePath, listID: id, startupFolder: true, fallback: fallback})
}

// Prefetch lists a directory ahead of need, for a caller that keeps what it
// learns: it runs in the same order as every other request and its Result is
// marked Background.
func (worker *Worker) Prefetch(remotePath string) bool {
	return worker.PrefetchWithID(remotePath, 0)
}

func (worker *Worker) PrefetchWithID(remotePath string, id uint64) bool {
	return worker.enqueue(request{operation: OperationList, remote: remotePath, background: true, listID: id})
}

// Download preserves the original single-file API. It still stages and
// atomically commits the destination, while retaining the historical replace
// behavior for callers that already made their own overwrite decision.
func (worker *Worker) Download(remotePath, localPath string) bool {
	_, queued := worker.QueueDownload(remotePath, localPath, false, ExistingReplace)
	return queued
}

// Upload preserves the original single-file API with safe staged replacement.
func (worker *Worker) Upload(localPath, remotePath string) bool {
	_, queued := worker.QueueUpload(localPath, remotePath, false, ExistingReplace)
	return queued
}

func (worker *Worker) QueueDownload(remotePath, localPath string, recursive bool, policy ExistingPolicy) (uint64, bool) {
	return worker.enqueueTransfer(request{
		operation: OperationDownload, remote: remotePath, local: localPath,
		recursive: recursive, policy: policy,
	})
}

// QueuePickedDownload binds a single-file download to the local file shown
// in the conflict prompt, or to an unused name for a new or numbered copy.
func (worker *Worker) QueuePickedDownload(remotePath, localPath string, policy ExistingPolicy, target *DownloadTarget) (uint64, bool) {
	if target == nil {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationDownload, remote: remotePath, local: localPath,
		policy: policy, downloadTarget: target,
	})
}

// ContinueDownload keeps an interrupted download's original destination
// check when its partial file is resumed by a new worker.
func (worker *Worker) ContinueDownload(snapshot TransferSnapshot) (uint64, bool) {
	if snapshot.ArchiveStage != 0 {
		return 0, false // Needs the reconnected session's command runner.
	}
	if snapshot.downloadTarget != nil {
		return worker.QueuePickedDownload(snapshot.Source, snapshot.Destination, ExistingResume, snapshot.downloadTarget)
	}
	return worker.QueueDownload(snapshot.Source, snapshot.Destination, snapshot.Recursive, ExistingResume)
}

func (worker *Worker) QueueUpload(localPath, remotePath string, recursive bool, policy ExistingPolicy) (uint64, bool) {
	return worker.enqueueTransfer(request{
		operation: OperationUpload, local: localPath, remote: remotePath,
		recursive: recursive, policy: policy,
	})
}

// QueueIsolatedUpload stages a non-resumable single-file upload under a new
// name. A prior canceled operation may still have a write on its old handle.
func (worker *Worker) QueueIsolatedUpload(localPath, remotePath string, policy ExistingPolicy) (uint64, bool) {
	if policy != ExistingFail && policy != ExistingReplace {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationUpload, local: localPath, remote: remotePath,
		policy: policy, isolatedUpload: true,
	})
}

// contentInfo is the os.FileInfo of a file the page holds. A browser tells the
// page a picked file's name, size and modification time; it grants the
// contents, never a path or the permission bits a desktop file has.
type contentInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (info contentInfo) Name() string       { return info.name }
func (info contentInfo) Size() int64        { return info.size }
func (info contentInfo) Mode() os.FileMode  { return 0o644 }
func (info contentInfo) ModTime() time.Time { return info.modTime }
func (info contentInfo) IsDir() bool        { return false }
func (info contentInfo) Sys() any           { return nil }

// QueueUploadContent queues one file whose bytes come from open, not from a
// local path. openSource runs once the destination rules are settled, so a
// conflict costs no read. The transfer otherwise runs as an ordinary upload:
// conflict policy, staged partial, progress, pause and cancel all apply. A
// caller that cannot reproduce the bytes after the pick (a browser cannot
// reopen a chosen file) still retries from the same request while it lives.
func (worker *Worker) QueueUploadContent(name, remotePath string, size int64, modTime time.Time, open func() (io.ReadCloser, error), policy ExistingPolicy) (uint64, bool) {
	if name == "" || remotePath == "" || size < 0 || open == nil {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationUpload, remote: remotePath, policy: policy,
		contentOpen: open, contentInfo: contentInfo{name: name, size: size, modTime: modTime},
		contentIdentity: name,
	})
}

// QueueDownloadTo queues one remote file whose bytes go to sink, a destination
// the page owns (a browser's save dialog), instead of a local path. Only a
// single file is supported: a folder has no counterpart in a browser save
// dialog. sinkDone runs once when the transfer ends, with its error.
// QueueUploadContentTree queues one file of a folder tree whose bytes come
// from open. The folder parts of remotePath are created before the upload, so
// a page can send a picked folder's files without paths of its own.
func (worker *Worker) QueueUploadContentTree(name, remotePath string, size int64, modTime time.Time, open func() (io.ReadCloser, error), policy ExistingPolicy) (uint64, bool) {
	if name == "" || remotePath == "" || size < 0 || open == nil {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationUpload, remote: remotePath, policy: policy,
		contentOpen: open, contentInfo: contentInfo{name: name, size: size, modTime: modTime},
		contentIdentity: name, contentParents: true,
	})
}

func (worker *Worker) QueueDownloadTo(remotePath string, sink io.Writer, sinkDone func(error)) (uint64, bool) {
	if remotePath == "" || sink == nil {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationDownload, remote: remotePath, sink: sink, sinkDone: sinkDone,
	})
}

// QueueZipDownload packs one remote folder, with its own name as the archive's
// top directory, into sink. A browser cannot save a folder tree; the save
// dialog writes one zip file instead.
func (worker *Worker) QueueZipDownload(remotePath string, sink io.Writer, sinkDone func(error)) (uint64, bool) {
	if remotePath == "" || sink == nil {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationDownload, remote: remotePath, sink: sink, sinkDone: sinkDone, zip: true, recursive: true,
	})
}

// QueueUploadResume continues an upload over the partial file an interrupted
// attempt left. trusted is the length of the prefix that attempt wrote and had
// acknowledged on the server; those bytes are already on the server and are not
// read back to be compared, so a resume starts sending at once. trustedTotal is
// the source size that prefix was recorded against, and sourceModTime the
// source's modification time; if the source is no longer that file the upload
// verifies the partial instead.
func (worker *Worker) QueueUploadResume(localPath, remotePath string, trusted, trustedTotal int64, sourceModTime time.Time) (uint64, bool) {
	if trusted <= 0 || trustedTotal <= 0 || trusted > trustedTotal || sourceModTime.IsZero() {
		// Nothing pins the prefix to a known source, so let the upload verify
		// the partial instead of adopting it.
		return worker.QueueUpload(localPath, remotePath, false, ExistingResume)
	}
	return worker.enqueueTransfer(request{
		operation: OperationUpload, local: localPath, remote: remotePath,
		policy: ExistingResume, trusted: trusted, trustedTotal: trustedTotal,
		trustedModTime: sourceModTime,
	})
}

// ContinueUpload requeues a disconnected upload, preserving the chosen conflict action.
func (worker *Worker) ContinueUpload(snapshot TransferSnapshot) (uint64, bool) {
	if snapshot.ArchiveStage != 0 {
		return 0, false // Needs a command runner on the new connection.
	}
	worker.mu.Lock()
	if index := worker.transferIndexLocked(snapshot.ID); index >= 0 {
		if record := &worker.transfers[index]; record.request.contentOpen != nil {
			// The page's file has no path to ask for again; its request still
			// holds the opener that reads it.
			next := record.request
			next.policy = ExistingResume
			next.trusted = 0
			next.trustedTotal = 0
			next.trustedModTime = time.Time{}
			worker.mu.Unlock()
			return worker.enqueueTransfer(next)
		}
	}
	worker.mu.Unlock()
	if snapshot.keepBothBase != "" {
		return worker.QueueUpload(snapshot.Source, snapshot.keepBothBase, false, ExistingKeepBoth)
	}
	if !snapshot.Recursive {
		return worker.QueueUploadResume(snapshot.Source, snapshot.Destination, snapshot.BytesDone, snapshot.BytesTotal, snapshot.SourceModTime)
	}
	return worker.QueueUpload(snapshot.Source, snapshot.Destination, true, ExistingResume)
}

// QueueRemoteCopy queues one batch that reads files from another server and
// writes them into the destination folder of this worker's server. The data is
// relayed through memory; no local file is part of the transfer.
func (worker *Worker) QueueRemoteCopy(copy RemoteCopyRequest) (uint64, bool) {
	if copy.Source == nil || copy.SourceRoot == "" || len(copy.Sources) == 0 || copy.Destination == "" {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationRemoteCopy, copySource: copy.Source, copyRoot: copy.SourceRoot,
		copySources: slices.Clone(copy.Sources), destination: copy.Destination,
		recursive: copy.Recursive, policy: copy.Policy,
	})
}

func (worker *Worker) CreateDirectory(remotePath string) bool {
	return worker.enqueue(request{operation: OperationCreateDirectory, remote: remotePath})
}

// CreateFile creates an empty file at remotePath.
func (worker *Worker) CreateFile(remotePath string) bool {
	return worker.enqueue(request{operation: OperationCreateFile, remote: remotePath})
}

// CreateDirectories creates a matching navigation path, including missing
// parents. It is queued only after the application confirms that creation.
func (worker *Worker) CreateDirectories(remotePath string) bool {
	return worker.enqueue(request{operation: OperationCreateDirectory, remote: remotePath, recursive: true})
}

func (worker *Worker) Rename(oldPath, newPath string) bool {
	return worker.enqueue(request{operation: OperationRename, remote: oldPath, destination: newPath})
}

// MoveSelection moves each source into the destination folder using Rename.
func (worker *Worker) MoveSelection(sources []string, folder string) bool {
	return worker.enqueue(request{operation: OperationMoveSelection, sources: slices.Clone(sources), destination: folder})
}

func (worker *Worker) RemoveFile(remotePath string) bool {
	return worker.enqueueRemoval(request{operation: OperationRemoveFile, remote: remotePath})
}

// RemoveFileForce removes one file with the semantics of rm -f: a file that is
// already gone is not an error. Other failures are still reported.
func (worker *Worker) RemoveFileForce(remotePath string) bool {
	return worker.enqueueRemoval(request{operation: OperationRemoveFile, remote: remotePath, force: true})
}

func (worker *Worker) RemoveDirectory(remotePath string) bool {
	return worker.enqueueRemoval(request{operation: OperationRemoveDirectory, remote: remotePath})
}

// RemoveDirectoryForce removes a folder with the semantics of rm -rf: the walk
// keeps going after an entry fails, and entries that are already gone are not
// errors. The result says how many entries were removed and how many failed.
func (worker *Worker) RemoveDirectoryForce(remotePath string) bool {
	return worker.enqueueRemoval(request{operation: OperationRemoveDirectory, remote: remotePath, force: true})
}

// enqueueRemoval queues a removal under the current removal epoch, so a
// CancelRemovals that comes before it starts still stops it.
func (worker *Worker) enqueueRemoval(next request) bool {
	next.removalEpoch = worker.removalEpoch.Load()
	// The count starts over when the next removal is asked for, so a caller
	// that has already added up the last result does not count it twice.
	worker.removalProgress.Store(0)
	return worker.enqueue(next)
}

// CancelRemovals stops every removal asked for so far and leaves everything
// else alone: transfers, listings and the subsystem itself go on. A folder
// walk stops between entries, so the requests already on the wire still
// finish, and the removal's result reports ErrCanceled with what it removed.
func (worker *Worker) CancelRemovals() {
	worker.removalEpoch.Add(1)
	worker.changed()
}

// RemovalProgress is how many entries the running removal has deleted so far.
// A folder of thousands of entries takes as many round trips, and the count
// is what tells the user it is moving.
func (worker *Worker) RemovalProgress() int {
	return int(worker.removalProgress.Load())
}

func (worker *Worker) removalCanceled(epoch uint64) bool {
	return worker.removalEpoch.Load() != epoch
}

// noteRemoved counts one deleted entry and wakes the owner at most once per
// display frame, like a transfer's progress.
func (worker *Worker) noteRemoved() {
	worker.removalProgress.Add(1)
	now := worker.clock().UnixNano()
	last := worker.removalNotifyAt.Load()
	if now-last >= int64(progressFrameInterval) && worker.removalNotifyAt.CompareAndSwap(last, now) {
		worker.changed()
	}
}

// isRemoval reports whether an operation is a removal. Removals run beside the
// request queue rather than in it: a large folder takes minutes, and listings
// and other requests asked for meanwhile must not wait behind it.
func isRemoval(operation Operation) bool {
	return operation == OperationRemoveFile || operation == OperationRemoveDirectory
}

// ReadLink fetches the stored target, including for a dangling link.
func (worker *Worker) ReadLink(name string) bool {
	return worker.enqueue(request{operation: OperationReadLink, remote: name})
}

// SaveLinkAs creates a fresh link at name using the target shown in the dialog.
// A shell backend's ln may interpret an occupied directory as a destination folder.
func (worker *Worker) SaveLinkAs(name, target string) bool {
	return worker.enqueue(request{operation: OperationSaveLinkAs, remote: name, destination: target})
}

// Symlink creates a symbolic link at linkPath that points at target.
func (worker *Worker) Symlink(linkPath, target string) bool {
	return worker.enqueue(request{operation: OperationSymlink, remote: linkPath, destination: target})
}

// SetPreserveTimes chooses whether a transferred file keeps its modification
// time (permissions are always kept). Takes effect for files not yet started.
func (worker *Worker) SetPreserveTimes(keep bool) {
	worker.mu.Lock()
	worker.dropTimes = !keep
	worker.mu.Unlock()
}

func (worker *Worker) preserveTimes() bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return !worker.dropTimes
}

// SetSymlinkMode chooses how transfers handle symbolic links. Takes effect for
// transfers that start after the call.
func (worker *Worker) SetSymlinkMode(mode SymlinkMode) {
	worker.mu.Lock()
	worker.symlinkMode = mode
	worker.mu.Unlock()
}

func (worker *Worker) getSymlinkMode() SymlinkMode {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.symlinkMode
}

func (worker *Worker) Chmod(remotePath string, mode os.FileMode) bool {
	return worker.enqueue(request{operation: OperationChmod, remote: remotePath, mode: mode})
}

// ChmodSelection changes each selected path's permissions. With recursive set,
// a directory also receives the mode on every entry below it. Symbolic links
// inside a walked tree are left alone so their targets are never changed.
func (worker *Worker) ChmodSelection(paths []string, mode os.FileMode, recursive bool) bool {
	return worker.enqueue(request{operation: OperationChmodSelection, sources: slices.Clone(paths), mode: mode, recursive: recursive})
}

// Chown changes a remote path's owner and group. owner and group are names the
// server's account files list or numeric ids; names are resolved on the worker,
// where reading those files costs no round trip the caller has to wait for.
func (worker *Worker) Chown(remotePath, owner, group string) bool {
	return worker.enqueue(request{operation: OperationChown, remote: remotePath, owner: owner, group: group})
}

// OpenText reads one explicitly selected remote file into the bounded UTF-8
// editor path. It does not start work until called.
func (worker *Worker) OpenText(remotePath string) bool {
	return worker.enqueue(request{operation: OperationOpenText, remote: remotePath})
}

// OpenDocument reads bounded raw bytes without treating an image as UTF-8.
// limit is the caller's bound on the document.
func (worker *Worker) OpenDocument(remotePath string, limit int) bool {
	return worker.enqueue(request{operation: OperationOpenDocument, remote: remotePath, limit: limit})
}

// ReadDocument reads the current bounded text bytes for comparison without
// replacing the editor's revision or content. The caller remains responsible
// for decoding and for presenting the result.
func (worker *Worker) ReadDocument(remotePath string) bool {
	return worker.enqueue(request{operation: OperationReadDocument, remote: remotePath})
}

// SaveDocument replaces a revision-checked document without reinterpreting its
// bytes. Encoding and image/text policy belong to the document editor; limit is
// the bound its window was opened under, checked when the server copy is read
// back for the revision comparison.
func (worker *Worker) SaveDocument(remotePath string, data []byte, revision Revision, limit int) bool {
	return worker.enqueue(request{operation: OperationSaveDocument, remote: remotePath, data: append([]byte(nil), data...), revision: revision, limit: limit})
}

// OpenBinary reads one remote file as bytes, for the system's editor, when it
// is not text the built-in editor takes. The file's revision is the SHA-256 of
// the bytes returned.
func (worker *Worker) OpenBinary(remotePath string) bool {
	return worker.enqueue(request{operation: OperationOpenBinary, remote: remotePath})
}

// SaveBinary replaces a file opened with OpenBinary when the server's copy still
// has revision. The result carries the bytes that were saved.
func (worker *Worker) SaveBinary(remotePath string, data []byte, revision Revision) bool {
	return worker.enqueue(request{operation: OperationSaveBinary, remote: remotePath, data: append([]byte(nil), data...), revision: revision})
}

// SaveText atomically replaces one previously opened remote text file when its
// contents still match revision. The caller keeps ownership of the editor text.
func (worker *Worker) SaveText(remotePath, value string, revision Revision, utf8BOM bool) bool {
	return worker.enqueue(request{
		operation: OperationSaveText, remote: remotePath, text: value,
		revision: revision, utf8BOM: utf8BOM,
	})
}

func (worker *Worker) enqueueTransfer(next request) (uint64, bool) {
	var keepBothBase string
	if next.policy == ExistingKeepBoth {
		if (next.operation != OperationUpload && next.operation != OperationRemoteCopy) || next.recursive {
			return 0, false
		}
		if next.operation == OperationUpload {
			keepBothBase = next.remote
		}
	}
	worker.mu.Lock()
	// Every transfer asked for is kept: a selection may queue any number of
	// them, and the scheduler limits how many run. Ended transfers stay until
	// the owner forgets them (ForgetTransfer), so the list it shows, retries and
	// resumes from is the worker's own.
	if worker.closedLocked() {
		worker.mu.Unlock()
		return 0, false
	}
	worker.nextID++
	next.id = worker.nextID
	source, destination := next.remote, next.local
	switch next.operation {
	case OperationUpload:
		source, destination = next.local, next.remote
		if next.contentOpen != nil {
			source = next.contentInfo.Name()
		}
	case OperationRemoteCopy, OperationDirectCopy:
		source, destination = next.copyRoot, next.destination
	}
	if next.sink != nil {
		destination = path.Base(next.remote)
	}
	var stage ArchiveStage
	if next.archiveCommand != nil {
		stage = ArchivePacking
	}
	worker.transfers = append(worker.transfers, transferRecord{
		request: next,
		snapshot: TransferSnapshot{
			ID: next.id, Operation: next.operation, Source: source, ArchiveStage: stage,
			ArchiveFallback: next.archiveFallback,
			Destination:     destination, Recursive: next.recursive, State: TransferQueued, keepBothBase: keepBothBase,
			downloadTarget: next.downloadTarget,
			QueuedAt:       worker.clock(), QueueOrder: transferQueueOrder.Add(1),
		},
	})
	worker.mu.Unlock()
	worker.schedule()
	worker.changed()
	return next.id, true
}

// SetParallel sets how many transfers may run at once (1 to MaxParallel).
func (worker *Worker) SetParallel(count int) {
	worker.mu.Lock()
	worker.parallel = min(max(count, 1), MaxParallel)
	worker.mu.Unlock()
	worker.schedule()
}

// schedule starts queued transfers while there is room for them.
func (worker *Worker) schedule() {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.closedLocked() {
		return
	}
	limit := worker.parallel
	if worker.isSerialLocked(worker.generation) || worker.anyProbingLocked() {
		limit = 1
	}
	running := 0
	for index := range worker.transfers {
		if worker.transfers[index].active {
			running++
		}
	}
	for index := range worker.transfers {
		if running >= limit {
			return
		}
		record := &worker.transfers[index]
		if record.snapshot.State != TransferQueued || record.paused || record.active || record.settled {
			continue
		}
		record.active = true
		record.snapshot.State = TransferRunning
		record.snapshot.StartedAt = worker.clock()
		record.rateAt, record.rateBytes, record.rate = worker.clock(), 0, 0
		record.lastTrafficAt = time.Time{}
		running++
		worker.transferGroup.Add(1)
		go worker.runTransfer(record.request)
	}
}

// runTransfer is the goroutine of one transfer.
//
// An inner stage (ensureRemoteDirectories, uploadPlanned, download, remoteCopy)
// that already ran a serial probe clears record.overlapped via acquireSerialSlot,
// so retryOverlapped here only re-runs execute when the failure happened before
// any sub-item probe ran (for example, a single-file transfer or pre-transfer
// directory/scan error).
func (worker *Worker) runTransfer(next request) {
	defer worker.transferGroup.Done()
	generation := worker.snapshot()
	worker.enterExecute(next.id)
	result := worker.execute(next)
	if err := worker.retryOverlapped(generation, next.id, result.Err, func() {
		worker.resetTransferProgress(next.id)
	}, func() error {
		result = worker.execute(next)
		return result.Err
	}); err != nil {
		result.Err = err
	}
	worker.leaveExecute(next.id)
	worker.finishTransfer(next.id, result)
	worker.publish(result)
	worker.schedule()
}

func (worker *Worker) isSerialLocked(generation uint64) bool {
	return worker.serial && worker.serialGen == generation
}

func (worker *Worker) isSerial(generation uint64) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.isSerialLocked(generation)
}

func (worker *Worker) anyProbingLocked() bool {
	for index := range worker.transfers {
		if worker.transfers[index].active && worker.transfers[index].probing {
			return true
		}
	}
	return false
}

func (worker *Worker) uploadInFlightLimit(generation uint64) int {
	if worker.isSerial(generation) {
		return 1
	}
	return uploadFilesInFlight
}

func (worker *Worker) latchSerial(generation uint64) {
	worker.mu.Lock()
	if worker.generation == generation {
		worker.serial = true
		worker.serialGen = generation
	}
	worker.mu.Unlock()
}

func (worker *Worker) serialWaitLocked() <-chan struct{} {
	if worker.serialWait == nil {
		worker.serialWait = make(chan struct{})
	}
	return worker.serialWait
}

func (worker *Worker) wakeSerialLocked() {
	if worker.serialWait != nil {
		close(worker.serialWait)
		worker.serialWait = nil
	}
}

func (worker *Worker) enterExecute(id uint64) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if record := worker.transferLocked(id); record != nil {
		record.executing = true
	}
	executing := 0
	for index := range worker.transfers {
		if worker.transfers[index].executing {
			executing++
		}
	}
	if executing > 1 {
		for index := range worker.transfers {
			if worker.transfers[index].executing {
				worker.transfers[index].overlapped = true
			}
		}
	}
}

func (worker *Worker) leaveExecute(id uint64) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.executing = false
		record.overlapped = false
		record.probing = false
	}
	worker.wakeSerialLocked()
	worker.mu.Unlock()
}

func (worker *Worker) isOverlapped(id uint64) bool {
	if id == 0 {
		return false
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	record := worker.transferLocked(id)
	return record != nil && record.overlapped
}

func (worker *Worker) otherExecutingLocked(id uint64) bool {
	for index := range worker.transfers {
		record := &worker.transfers[index]
		if record.executing && !record.paused && record.snapshot.ID != id {
			return true
		}
	}
	return false
}

// acquireSerialSlot clears id's overlapped flag and waits until no other
// transfer is executing on the subsystem before resuming id alone to probe
// whether the failure was caused by concurrency. While probing is set,
// schedule caps new transfers at one so nothing else overlaps the probe.
func (worker *Worker) acquireSerialSlot(generation, id uint64) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if record := worker.transferLocked(id); record != nil {
		record.executing = false
		record.overlapped = false
		record.probing = true
	}
	worker.wakeSerialLocked()
	for {
		if worker.closedLocked() || worker.generation != generation {
			if record := worker.transferLocked(id); record != nil {
				record.probing = false
			}
			return false
		}
		record := worker.transferLocked(id)
		if record == nil || record.snapshot.State == TransferCanceled {
			if record != nil {
				record.probing = false
			}
			return false
		}
		if !worker.otherExecutingLocked(id) {
			record.executing = true
			return true
		}
		wait := worker.serialWaitLocked()
		worker.mu.Unlock()
		select {
		case <-wait:
		case <-worker.done:
			worker.mu.Lock()
			if record := worker.transferLocked(id); record != nil {
				record.probing = false
			}
			return false
		}
		worker.mu.Lock()
	}
}

func (worker *Worker) finishSerialProbe(id uint64) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.probing = false
	}
	worker.mu.Unlock()
}

func (worker *Worker) retryOverlapped(generation, id uint64, err error, beforeRetry func(), action func() error) error {
	if err == nil || !worker.isOverlapped(id) || worker.stopped(generation, id) || !isConcurrentSFTPFailure(err) {
		return err
	}
	if !worker.acquireSerialSlot(generation, id) {
		return ErrCanceled
	}
	defer worker.finishSerialProbe(id)
	if beforeRetry != nil {
		beforeRetry()
	}
	retryErr := action()
	if retryErr == nil {
		worker.latchSerial(generation)
	}
	return retryErr
}

// isConcurrentSFTPFailure reports a generic SSH_FX_FAILURE status, which
// bastion proxies and concurrency-limited SFTP servers return when multiple
// files or directory requests run concurrently on one session.
func isConcurrentSFTPFailure(err error) bool {
	if errors.Is(err, sftp.ErrSSHFxFailure) {
		return true
	}
	var status *sftp.StatusError
	return errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxFailure
}

func (worker *Worker) resetTransferProgress(id uint64) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		now := worker.clock()
		record.snapshot.FilesDone = 0
		record.snapshot.Files = nil
		record.snapshot.BytesDone = 0
		record.snapshot.Resumed = 0
		record.snapshot.BytesPerSecond = 0
		record.rate = 0
		record.rateBytes = 0
		record.rateAt = now
		record.lastTrafficAt = time.Time{}
	}
	worker.mu.Unlock()
	worker.changed()
}

// Pause holds a transfer back: one that has not started stays where it is, and
// one that is running drains in-flight writes, closes its open remote file
// handles so other transfers can use the shared handle and large-upload
// budgets, and reopens at the confirmed offset when resumed. A server-run
// direct copy cannot be paused: the transfer lives on another machine once it
// starts, so the job offers no pause rather than one that only changes the
// label while the copy goes on.
func (worker *Worker) Pause(id uint64) bool {
	worker.mu.Lock()
	record := worker.transferLocked(id)
	if record == nil || record.settled || record.paused || record.snapshot.Operation == OperationDirectCopy ||
		(record.snapshot.State != TransferQueued && record.snapshot.State != TransferRunning) {
		worker.mu.Unlock()
		return false
	}
	record.paused = true
	record.snapshot.State = TransferPaused
	record.snapshot.BytesPerSecond, record.rate = 0, 0
	worker.wakeLocked()
	worker.wakeSerialLocked()
	worker.mu.Unlock()
	worker.changed()
	return true
}

// Resume lets a paused transfer go on.
func (worker *Worker) Resume(id uint64) bool {
	worker.mu.Lock()
	record := worker.transferLocked(id)
	if record == nil || record.settled || !record.paused {
		worker.mu.Unlock()
		return false
	}
	record.paused = false
	if record.active {
		record.snapshot.State = TransferRunning
		record.rateAt, record.rateBytes = worker.clock(), record.snapshot.BytesDone
		record.lastTrafficAt = time.Time{}
	} else {
		record.snapshot.State = TransferQueued
	}
	worker.wakeLocked()
	worker.mu.Unlock()
	worker.schedule()
	worker.changed()
	return true
}

// wakeLocked wakes every transfer waiting while paused.
func (worker *Worker) wakeLocked() {
	close(worker.resume)
	worker.resume = make(chan struct{})
}

// wakeChannel returns the channel closed by the next wakeLocked. Take it before
// looking at the state it announces a change of.
func (worker *Worker) wakeChannel() <-chan struct{} {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.resume
}

// canceledByUser reports whether the user gave up transfer id with
// CancelTransfer, as opposed to the connection being discarded under it.
func (worker *Worker) canceledByUser(id uint64) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	record := worker.transferLocked(id)
	return record != nil && record.canceledByUser
}

// interruptIfAlone discards the subsystem of generation when transfer id is the
// only thing using it, which is what ends requests that wait on a link that no
// longer answers, and reports whether the subsystem is gone. A subsystem other
// transfers share is left alone.
//
// The subsystem is closed on a goroutine of its own: pkg/sftp's Close waits for
// the lock a blocked write holds, so on a stalled link it does not return until
// the connection gives up, and the caller must not be held by it.
func (worker *Worker) interruptIfAlone(generation, id uint64) bool {
	worker.mu.Lock()
	if worker.generation != generation {
		worker.mu.Unlock()
		return true
	}
	for index := range worker.transfers {
		if record := &worker.transfers[index]; record.active && record.snapshot.ID != id {
			worker.mu.Unlock()
			return false
		}
	}
	worker.generation++
	client := worker.client
	worker.client = nil
	worker.mu.Unlock()
	if client != nil {
		closeDetached(client)
	}
	return true
}

// stopped reports whether work should end: the subsystem was discarded, or the
// transfer (id, when not zero) was cancelled.
func (worker *Worker) stopped(generation, id uint64) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.generation != generation {
		return true
	}
	if id != 0 {
		if record := worker.transferLocked(id); record != nil && record.snapshot.State == TransferCanceled {
			return true
		}
	}
	return false
}

// isPaused reports whether transfer id is currently paused.
func (worker *Worker) isPaused(id uint64) bool {
	if id == 0 {
		return false
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	record := worker.transferLocked(id)
	return record != nil && record.paused
}

// holdWhilePaused blocks a transfer's copy loop while it is paused. It reports
// false when the transfer was stopped instead.
func (worker *Worker) holdWhilePaused(generation, id uint64) bool {
	for {
		worker.mu.Lock()
		record := worker.transferLocked(id)
		paused := record != nil && record.paused
		wait := worker.resume
		worker.mu.Unlock()
		if !paused {
			return !worker.stopped(generation, id)
		}
		select {
		case <-wait:
		case <-worker.done:
			return false
		}
		if worker.stopped(generation, id) {
			return false
		}
	}
}

func (worker *Worker) enqueue(next request) bool {
	select {
	case <-worker.done:
		return false
	default:
	}
	select {
	case worker.requests <- next:
		return true
	default:
		return false
	}
}

func (worker *Worker) Results() <-chan Result { return worker.results }
func (worker *Worker) Done() <-chan struct{}  { return worker.finished }

// ForgetTransfer removes an ended task from history, never its files. An active
// copy keeps its record until its goroutine has settled.
func (worker *Worker) ForgetTransfer(id uint64) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	for index := range worker.transfers {
		record := &worker.transfers[index]
		if record.snapshot.ID == id {
			if record.active || (record.snapshot.State != TransferCompleted && record.snapshot.State != TransferFailed && record.snapshot.State != TransferCanceled && record.snapshot.State != TransferInterrupted) {
				return false
			}
			worker.transfers = slices.Delete(worker.transfers, index, index+1)
			return true
		}
	}
	return false
}

// Transfers copies the pending transfers and the ended ones not yet forgotten
// (ForgetTransfer) into dst.
func (worker *Worker) Transfers(dst []TransferSnapshot) []TransferSnapshot {
	worker.mu.Lock()
	count := len(worker.transfers)
	if cap(dst) < count {
		dst = make([]TransferSnapshot, count)
	} else {
		dst = dst[:count]
	}
	for index := range worker.transfers {
		dst[index] = worker.transfers[index].snapshot
	}
	worker.mu.Unlock()
	return dst
}

// Retry requeues a failed or canceled transfer with an explicit destination policy.
func (worker *Worker) Retry(id uint64, policy ExistingPolicy) bool {
	worker.mu.Lock()
	index := worker.transferIndexLocked(id)
	if index < 0 {
		worker.mu.Unlock()
		return false
	}
	record := &worker.transfers[index]
	if worker.closedLocked() || !record.settled || (record.snapshot.State != TransferFailed && record.snapshot.State != TransferCanceled) {
		worker.mu.Unlock()
		return false
	}
	if record.snapshot.keepBothBase != "" && policy == ExistingResume {
		policy = ExistingKeepBoth
	}
	if policy == ExistingKeepBoth {
		if (record.request.operation != OperationUpload && record.request.operation != OperationRemoteCopy) ||
			record.request.recursive || (record.snapshot.Conflict == NoConflict && record.request.operation == OperationUpload && record.snapshot.keepBothBase == "") {
			worker.mu.Unlock()
			return false
		}
		if record.request.operation == OperationUpload {
			record.snapshot.keepBothBase = record.request.remote
		}
	} else if record.snapshot.keepBothBase != "" {
		record.request.remote = record.snapshot.Destination
		record.snapshot.keepBothBase = ""
	}
	if policy == ExistingReplace && record.conflictTarget != nil {
		record.request.downloadTarget = record.conflictTarget
		record.snapshot.downloadTarget = record.conflictTarget
	}
	record.conflictTarget = nil
	record.request.policy = policy
	record.request.trusted = 0
	record.request.trustedTotal = 0
	record.request.trustedModTime = time.Time{}
	if record.request.operation == OperationDirectCopy && (record.snapshot.Conflict != NoConflict || policy != ExistingFail) {
		worker.mu.Unlock()
		return false
	}
	if record.request.archiveCommand != nil {
		record.snapshot.ArchiveStage = ArchivePacking
		record.snapshot.ArchiveFallback = record.request.archiveFallback
		record.snapshot.BytesTotal = 0
		if policy == ExistingResume {
			record.request.policy = ExistingFail
			if record.request.operation == OperationDownload {
				record.request.policy = archiveDownloadRetry(record.request.downloadTarget)
			}
		}
	} else if policy == ExistingResume && record.request.operation == OperationUpload && !record.request.recursive {
		// The bytes this attempt acknowledged are on the server and came from
		// this source, so the continuation need not read them back — but only
		// while the source is still the file that was being sent. A source
		// changed since then, even to the same size, must fall back to the
		// verification the partial normally gets. The size and modification
		// time are rechecked when the upload starts, where the source is
		// already stat'd, so this does no file I/O under the lock.
		record.request.trusted = record.snapshot.BytesDone
		record.request.trustedTotal = record.snapshot.BytesTotal
		record.request.trustedModTime = record.snapshot.SourceModTime
	}
	record.snapshot.State = TransferQueued
	record.snapshot.Error = ""
	record.snapshot.UploadConflict = nil
	record.snapshot.Skipped = UploadSkips{}
	record.snapshot.FilesDone = 0
	record.snapshot.BytesDone = 0
	record.snapshot.Resumed = 0
	record.snapshot.Retryable = false
	record.snapshot.QueuedAt = worker.clock()
	record.snapshot.QueueOrder = transferQueueOrder.Add(1)
	record.snapshot.StartedAt, record.snapshot.FinishedAt = time.Time{}, time.Time{}
	record.snapshot.Files = nil
	record.snapshot.BytesPerSecond, record.rate = 0, 0
	record.settled = false
	record.paused = false
	record.canceledByUser = false
	record.snapshot.Conflict = NoConflict
	// schedule walks this slice in order. Keep a retry behind tasks that
	// were already waiting rather than letting its old slot cut the queue.
	retried := *record
	copy(worker.transfers[index:], worker.transfers[index+1:])
	worker.transfers[len(worker.transfers)-1] = retried
	worker.mu.Unlock()
	worker.schedule()
	worker.changed()
	return true
}

func (worker *Worker) CancelTransfer(id uint64) bool {
	worker.mu.Lock()
	record := worker.transferLocked(id)
	if record == nil || record.snapshot.State == TransferCompleted || record.snapshot.State == TransferCanceled {
		worker.mu.Unlock()
		return false
	}
	record.snapshot.State = TransferCanceled
	record.snapshot.FinishedAt = worker.clock()
	record.snapshot.Error = ErrCanceled.Error()
	record.snapshot.Retryable = false
	record.snapshot.BytesPerSecond, record.rate = 0, 0
	record.paused = false
	record.canceledByUser = true
	active, operation := record.active, record.request.operation
	if !active {
		// A queued task has no copy goroutine to finish its cancellation.
		record.settled, record.snapshot.Retryable = true, true
	}
	others := 0
	for index := range worker.transfers {
		if worker.transfers[index].active && worker.transfers[index].snapshot.ID != id {
			others++
		}
	}
	// A remote copy reads from another server: closing that subsystem is what
	// ends a read waiting on the network.
	source := worker.takeSourceLocked(id)
	// Packing has a cancellable SSH command and extraction only reads
	// local files. Neither has a blocked SFTP read to interrupt. Do keep
	// interrupting real network reads during the scan and archive download.
	localOrCommand := operation == OperationDownload && (source != nil || record.snapshot.ArchiveStage == ArchiveExtracting)
	worker.wakeLocked()
	worker.wakeSerialLocked()
	worker.mu.Unlock()
	if source != nil {
		closeDetached(source)
	}
	if active && others == 0 && !localOrCommand && operation != OperationUpload && operation != OperationRemoteCopy {
		// Nothing else is using the subsystem, and a read that is waiting on the
		// network only ends when it goes. An upload is given a moment to stop on
		// its own first, because the subsystem is also what removes its partial
		// file (see uploadPipelined). A remote copy needs the same moment, for the
		// same partial file, on its destination side.
		if client := worker.invalidate(); client != nil {
			closeDetached(client)
		}
	}
	worker.changed()
	return true
}

// Interrupt marks the uploads and downloads a lost connection is about to stop
// as interrupted instead of canceled. Their partial files stay where they are,
// and a worker opened on the same server later continues them.
//
// A transfer the user gave up on is left canceled, and a failure that needs an
// overwrite decision is left failed: both are decisions, not accidents of the
// connection. Server-to-server copies are not marked: continuing one needs both
// endpoints, which is outside what a single reconnected worker can promise.
//
// Call it before Close. Close discards the subsystem, and the goroutine of a
// transfer that was running ends soon after; finishTransfer keeps the
// interrupted state rather than turning it into a cancellation.
func (worker *Worker) Interrupt() {
	worker.mu.Lock()
	now := worker.clock()
	for index := range worker.transfers {
		record := &worker.transfers[index]
		if record.canceledByUser || record.interrupted {
			continue
		}
		if operation := record.request.operation; operation != OperationUpload && operation != OperationDownload {
			continue
		}
		switch record.snapshot.State {
		case TransferQueued, TransferRunning, TransferPaused:
		case TransferFailed:
			if !record.snapshot.Retryable || record.snapshot.Conflict != NoConflict {
				continue
			}
		default:
			continue
		}
		record.interrupted = true
		record.snapshot.State = TransferInterrupted
		record.snapshot.Error = ErrInterrupted.Error()
		record.snapshot.Retryable = false
		record.snapshot.BytesPerSecond, record.rate = 0, 0
		record.snapshot.FinishedAt = now
		record.paused = false
	}
	worker.mu.Unlock()
	worker.changed()
}

// Cancel interrupts everything under way and discards the current subsystem.
func (worker *Worker) Cancel() {
	worker.mu.Lock()
	var sources []io.Closer
	for index := range worker.transfers {
		record := &worker.transfers[index]
		if record.active && record.snapshot.State != TransferCanceled && record.snapshot.State != TransferInterrupted {
			record.snapshot.State = TransferCanceled
			record.snapshot.FinishedAt = worker.clock()
			record.snapshot.Error = ErrCanceled.Error()
			record.snapshot.Retryable = true
			record.snapshot.BytesPerSecond, record.rate = 0, 0
			record.paused = false
		}
		if record.source != nil {
			sources = append(sources, record.source)
			record.source = nil
		}
	}
	worker.wakeLocked()
	worker.mu.Unlock()
	for _, source := range sources {
		closeDetached(source)
	}
	if client := worker.invalidate(); client != nil {
		closeDetached(client)
	}
	worker.changed()
}

// closeDetached ends a subsystem the worker has already let go of without
// waiting for it to be gone. pkg/sftp's Close sends the end of input and then
// waits for the server to end the channel, behind whatever the link still
// carries, and for the lock a blocked write holds: on a slow link that is a round
// trip and more, and on a stalled one it lasts until the connection gives up.
// Cancel, CancelTransfer and Close are called from the window thread, as when a
// tab closes, and must not wait on the network. The goroutine ends with the
// close: at the latest when the connection under the subsystem ends, which the
// caller closing a tab does next.
func closeDetached(closer io.Closer) {
	go func() { _ = closer.Close() }()
}

func (worker *Worker) Close() {
	worker.close.Do(func() {
		liveWorkers.Release()
		close(worker.done)
		worker.mu.Lock()
		if worker.rateTimer != nil {
			worker.rateTimer.Stop()
			worker.rateTimer = nil
		}
		for index := range worker.transfers {
			state := worker.transfers[index].snapshot.State
			if state == TransferQueued || state == TransferRunning || state == TransferPaused {
				worker.transfers[index].snapshot.State = TransferCanceled
				worker.transfers[index].snapshot.Error = ErrCanceled.Error()
				worker.transfers[index].snapshot.FinishedAt = worker.clock()
				worker.transfers[index].snapshot.BytesPerSecond = 0
			}
		}
		worker.mu.Unlock()
		worker.Cancel()
	})
}

func (worker *Worker) transferLocked(id uint64) *transferRecord {
	if index := worker.transferIndexLocked(id); index >= 0 {
		return &worker.transfers[index]
	}
	return nil
}

func (worker *Worker) transferIndexLocked(id uint64) int {
	for index := range worker.transfers {
		if worker.transfers[index].snapshot.ID == id {
			return index
		}
	}
	return -1
}

func (worker *Worker) closedLocked() bool {
	select {
	case <-worker.done:
		return true
	default:
		return false
	}
}

func (worker *Worker) changed() {
	if worker.notify != nil {
		worker.notify()
	}
}

func (worker *Worker) invalidate() Remote {
	worker.mu.Lock()
	worker.generation++
	client := worker.client
	worker.client = nil
	worker.wakeSerialLocked()
	worker.mu.Unlock()
	return client
}

// DropIdleClient closes and clears any cached subsystem when no transfer is
// currently active on it, so the next request re-opens the backend.
func (worker *Worker) DropIdleClient() bool {
	if worker == nil {
		return false
	}
	worker.mu.Lock()
	for index := range worker.transfers {
		if worker.transfers[index].active {
			worker.mu.Unlock()
			return false
		}
	}
	client := worker.client
	worker.client = nil
	worker.mu.Unlock()
	if client != nil {
		closeDetached(client)
	}
	return true
}

var nextClientEpoch atomic.Uint64

func (worker *Worker) currentClientEpoch() uint64 {
	if worker == nil {
		return 0
	}
	worker.mu.Lock()
	epoch := worker.clientEpoch
	worker.mu.Unlock()
	return epoch
}

// LastEndpoint returns the EndpointVerifier captured for this worker's active
// or most recently opened subsystem, or nil when none was attached.
func (worker *Worker) LastEndpoint() EndpointVerifier {
	if worker == nil {
		return nil
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.client != nil {
		if ep, ok := worker.client.(EndpointVerifier); ok {
			return ep
		}
	}
	return worker.lastEndpoint
}

// NeedsReverify reports whether this worker's active or most recently opened
// subsystem requires endpoint re-verification.
func (worker *Worker) NeedsReverify(atInitialHome bool) bool {
	ep := worker.LastEndpoint()
	return ep != nil && ep.NeedsReverify(atInitialHome)
}

// LastEndpointIdentity returns the verified host identity fingerprint of this
// worker's active or most recently opened subsystem, or empty when unavailable.
func (worker *Worker) LastEndpointIdentity() string {
	ep := worker.LastEndpoint()
	if ep == nil {
		return ""
	}
	return ep.EndpointIdentity()
}

func (worker *Worker) snapshot() uint64 {
	worker.mu.Lock()
	generation := worker.generation
	worker.mu.Unlock()
	return generation
}

func (worker *Worker) canceled(generation uint64) bool {
	worker.mu.Lock()
	canceled := worker.generation != generation
	worker.mu.Unlock()
	return canceled
}

func (worker *Worker) run() {
	defer close(worker.finished)
	defer close(worker.results)
	defer worker.transferGroup.Wait() // runs before the results close: transfers publish there
	defer worker.linksGroup.Wait()    // and so do the deferred link resolutions
	defer worker.removalGroup.Wait()  // and the removals running beside the queue
	defer worker.Cancel()
	for {
		select {
		case <-worker.done:
			return
		case next := <-worker.requests:
			if isRemoval(next.operation) {
				// A removal of a large folder is thousands of round trips.
				// It runs on a goroutine of its own, as a transfer does, so
				// the listings and edits asked for meanwhile are served.
				worker.removalGroup.Add(1)
				go func() {
					defer worker.removalGroup.Done()
					worker.publish(worker.execute(next))
				}()
				continue
			}
			result := worker.execute(next)
			worker.publish(result)
			if result.links != nil {
				job := *result.links
				worker.linksGroup.Add(1)
				go func() {
					defer worker.linksGroup.Done()
					worker.resolveLinks(job)
				}()
			}
		}
	}
}

func (worker *Worker) publish(result Result) {
	select {
	case worker.results <- result:
		worker.changed()
	case <-worker.done:
	}
}

func (worker *Worker) finishTransfer(id uint64, result Result) {
	worker.mu.Lock()
	record := worker.transferLocked(id)
	if record != nil {
		record.snapshot.FilesDone = result.Files
		record.snapshot.BytesDone = result.Bytes
		record.snapshot.Resumed = result.Resumed
		record.snapshot.Skipped = result.Skipped
		switch {
		case record.interrupted:
			// The connection ended the transfer after Interrupt already told the
			// caller to keep it; the reason it stopped here is the lost link.
			record.snapshot.State = TransferInterrupted
			record.snapshot.Error = ErrInterrupted.Error()
			record.snapshot.Retryable = false
		case errors.Is(result.Err, ErrCanceled):
			record.snapshot.State = TransferCanceled
			record.snapshot.Error = ErrCanceled.Error()
			record.snapshot.Retryable = true
		case result.Err != nil:
			record.snapshot.State = TransferFailed
			record.snapshot.Error = result.Err.Error()
			record.snapshot.Retryable = true
			record.snapshot.Conflict = DestinationConflictOf(result.Err)
			if result.Operation == OperationDirectCopy && record.snapshot.Conflict != NoConflict {
				// A direct copy has already run its one server-side attempt;
				// the conflict is resolved by retrying the relayed copy that
				// takes over, never by running the direct job again.
				record.snapshot.Retryable = false
			}
			var conflict *ConflictError
			if errors.As(result.Err, &conflict) {
				if result.Operation == OperationUpload {
					record.snapshot.UploadConflict = conflict.uploadDetails()
				}
				record.conflictTarget = conflict.downloadTarget
			}
		default:
			record.snapshot.State = TransferCompleted
			record.snapshot.Retryable = false
		}
		record.settled = true
		record.snapshot.FinishedAt = worker.clock()
		record.active, record.paused = false, false
		record.snapshot.BytesPerSecond, record.rate = 0, 0
	}
	worker.mu.Unlock()
	worker.changed()
}

func (worker *Worker) setTotals(id uint64, files int, bytes int64) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.snapshot.FilesTotal = files
		record.snapshot.BytesTotal = bytes
	}
	worker.mu.Unlock()
	worker.changed()
}

// setSourceModTime records the local source's modification time when an upload
// starts, so a later resume can tell whether the source is still that file.
func (worker *Worker) setSourceModTime(id uint64, mod time.Time) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.snapshot.SourceModTime = mod
	}
	worker.mu.Unlock()
}

// expireTransferRates runs even when no copy loop is making progress. Publish
// zero through the same snapshot and notification used for fresh measurements.
func (worker *Worker) expireTransferRates() {
	worker.mu.Lock()
	worker.rateTimer = nil
	if worker.closedLocked() {
		worker.mu.Unlock()
		return
	}
	now := worker.clock()
	var next time.Time
	changed := false
	for index := range worker.transfers {
		record := &worker.transfers[index]
		if record.snapshot.State != TransferRunning || record.snapshot.BytesPerSecond == 0 {
			continue
		}
		deadline := record.lastTrafficAt.Add(rateIdleTimeout)
		if !now.Before(deadline) {
			record.clearStalledRate()
			changed = true
		} else if next.IsZero() || deadline.Before(next) {
			next = deadline
		}
	}
	if !next.IsZero() {
		worker.rateTimer = time.AfterFunc(next.Sub(now), worker.expireTransferRates)
	}
	worker.mu.Unlock()
	if changed {
		worker.changed()
	}
}

func (record *transferRecord) clearStalledRate() {
	record.snapshot.BytesPerSecond, record.rate = 0, 0
	record.rateAt = record.lastTrafficAt
	record.rateBytes = record.snapshot.BytesDone
}

func (worker *Worker) setProgress(id uint64, files int, bytes, resumed int64) {
	notify := false
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil && (record.snapshot.State == TransferRunning || record.snapshot.State == TransferPaused) {
		fileChanged := record.snapshot.FilesDone != files
		previousBytes := record.snapshot.BytesDone
		changed := fileChanged || previousBytes != bytes || record.snapshot.Resumed != resumed
		now := worker.clock()
		stalled := !record.lastTrafficAt.IsZero() && now.Sub(record.lastTrafficAt) >= rateIdleTimeout
		if stalled {
			notify = record.snapshot.BytesPerSecond != 0
			record.clearStalledRate()
		}
		record.snapshot.FilesDone = files
		record.snapshot.BytesDone = bytes
		record.snapshot.Resumed = resumed
		if bytes < previousBytes {
			record.rateAt, record.rateBytes, record.rate = now, bytes, 0
			record.lastTrafficAt = time.Time{}
			record.snapshot.BytesPerSecond = 0
		}
		if record.snapshot.State == TransferRunning && bytes > previousBytes && record.snapshot.ArchiveStage != ArchiveExtracting {
			record.lastTrafficAt = now
			elapsed := now.Sub(record.rateAt)
			switch {
			case record.rateAt.IsZero():
				record.rateAt, record.rateBytes = now, bytes
			case elapsed >= rateWindow:
				instant := float64(bytes-record.rateBytes) / elapsed.Seconds()
				if record.rate == 0 {
					record.rate = instant
				} else {
					record.rate = 0.6*record.rate + 0.4*instant
				}
				record.rateAt, record.rateBytes = now, bytes
				record.snapshot.BytesPerSecond = int64(max(record.rate, 0))
				if stalled {
					record.rate = 0
				}
			}
		}
		if record.snapshot.BytesPerSecond > 0 && worker.rateTimer == nil && !worker.closedLocked() {
			worker.rateTimer = time.AfterFunc(record.lastTrafficAt.Add(rateIdleTimeout).Sub(now), worker.expireTransferRates)
		}
		finishedBytes := record.snapshot.BytesTotal > 0 && bytes >= record.snapshot.BytesTotal
		if changed && (worker.progressAt.IsZero() || now.Sub(worker.progressAt) >= progressFrameInterval || fileChanged || finishedBytes) {
			notify = true
			worker.progressAt = now
		}
	}
	worker.mu.Unlock()
	if notify {
		worker.changed()
	}
}

func (worker *Worker) execute(next request) Result {
	result := Result{
		ListID:     next.listID,
		Background: next.background,
		Operation:  next.operation, TransferID: next.id, Recursive: next.recursive, Path: next.remote,
		LocalPath: next.local, Destination: next.destination, Mode: next.mode,
		Owner: next.owner, Group: next.group,
	}
	// Skip declines the entire picked file, even if the destination has
	// disappeared. Folder merges still need to download missing children.
	if next.operation == OperationDownload && next.downloadTarget != nil && next.policy == ExistingSkip {
		result.Files = 1
		result.Skipped.Files = 1
		return result
	}
	generation := worker.snapshot()
	client, err := worker.remote(generation)
	if err != nil {
		result.Err = err
		return result
	}
	switch next.operation {
	case OperationList:
		result.NamesOnly = next.namesOnly
		if next.namesOnly {
			result.Path, result.Entries, result.Err = worker.listNames(client, next.remote, generation)
		} else if next.startupFolder {
			result.Path, result.Entries, result.Err = worker.listStartupFolder(client, next.remote, next.fallback, generation)
		} else {
			result.Path, result.Entries, result.Err = worker.list(client, next.remote, generation)
		}
		result.Approximate = IsApproximate(client)
		if result.Err == nil && !next.namesOnly && hasLinks(result.Entries) {
			if _, ok := client.(remoteLinks); ok {
				result.LinksPending = true
				result.links = &linkJob{
					listID: next.listID,
					client: client, directory: result.Path, entries: slices.Clone(result.Entries),
					generation: generation, background: next.background, approximate: result.Approximate,
				}
			}
		}
	case OperationDownload:
		result.Files, result.Bytes, result.Resumed, result.Err = worker.download(client, next, generation, &result.Skipped)
	case OperationUpload:
		if next.policy == ExistingKeepBoth {
			worker.uploadKeepBoth(client, next, generation, &result)
		} else {
			result.Files, result.Bytes, result.Resumed, result.Err = worker.upload(client, next, generation, &result.Skipped)
		}
	case OperationRemoteCopy:
		result.Files, result.Bytes, result.Resumed, result.Err = worker.remoteCopy(client, next, generation, &result.Skipped)
		result.Path = next.destination
	case OperationDirectCopy:
		// The job runs between the two servers; this worker's subsystem is
		// not opened for it, only kept for the listings that show the result.
		result.Files, result.Bytes, result.Err = worker.directCopy(next, generation)
		result.Path = next.destination
	case OperationCreateDirectory:
		if next.recursive {
			result.Err = createDirectories(client, next.remote)
		} else {
			result.Err = createDirectory(client, next.remote)
		}
	case OperationCreateFile:
		result.Err = createFile(client, next.remote)
	case OperationRename:
		result.Err = rename(client, next.remote, next.destination)
	case OperationMoveSelection:
		var failures []error
		for _, source := range next.sources {
			if worker.canceled(generation) {
				break
			}
			destination := path.Join(next.destination, path.Base(source))
			if err := rename(client, source, destination); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", source, err))
				continue
			}
			result.Files++
		}
		result.Err = errors.Join(failures...)
	case OperationRemoveFile:
		if worker.removalCanceled(next.removalEpoch) {
			result.Err = ErrCanceled
			break
		}
		removed, err := removeFile(client, next.remote, next.force)
		if removed {
			result.Removed = 1
			worker.noteRemoved()
		}
		if err != nil {
			result.Failures = 1
		}
		result.Err = err
	case OperationRemoveDirectory:
		removed, err := worker.removeDirectory(client, next.remote, next.force, generation, next.removalEpoch)
		result.Removed = removed
		var partial *PartialRemoveError
		if errors.As(err, &partial) {
			result.Failures = partial.Failed
		} else if err != nil {
			result.Failures = 1
		}
		result.Err = err
	case OperationChmod:
		result.Err = chmod(client, next.remote, next.mode)
	case OperationChmodSelection:
		result.Files, result.Failures, result.Err = worker.chmodSelection(client, next.sources, next.mode, next.recursive, generation)
	case OperationChown:
		result.Err = worker.chown(client, next.remote, next.owner, next.group, generation)
	case OperationSymlink, OperationSaveLinkAs:
		if next.operation == OperationSaveLinkAs && IsApproximate(client) {
			result.Err = ErrUnsupported
		} else {
			result.Err = symlink(client, next.remote, next.destination)
		}
	case OperationReadLink:
		if target, supported, err := readRemoteLink(client, next.remote); supported {
			result.Destination, result.Err = target, err
		} else {
			result.Err = ErrUnsupported
		}
	case OperationOpenText:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Document, result.Err = worker.openText(client, next.remote, generation)
	case OperationSaveText:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Document, result.Err = worker.saveText(client, next.remote, next.text, next.revision, next.utf8BOM, generation)
	case OperationOpenDocument:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Data, result.Err = worker.readFileBytes(client, next.remote, generation, next.limit)
	case OperationReadDocument:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Data, result.Err = worker.readFileBytes(client, next.remote, generation, MaxEditFileBytes)
	case OperationOpenBinary:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Data, result.Err = worker.readFileBytes(client, next.remote, generation, MaxExternalEditBytes)
	case OperationSaveBinary:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Err = worker.replaceDocumentBytes(client, next.remote, next.data, next.revision, MaxExternalEditBytes, generation)
		if result.Err == nil {
			result.Data = next.data
		}
	case OperationSaveDocument:
		result.EndpointIdentity = endpointIdentity(client)
		result.ClientEpoch = worker.currentClientEpoch()
		result.Err = worker.replaceDocumentBytes(client, next.remote, next.data, next.revision, next.limit, generation)
		if result.Err == nil {
			result.Data = next.data
		}
	default:
		result.Err = fmt.Errorf("sftp: unknown operation %d", next.operation)
	}
	if result.Err != nil && !worker.canceled(generation) && isDeadRemote(client, result.Err) {
		worker.dropClient(client)
		if next.operation == OperationList {
			// An auxiliary file transport may have disconnected while the
			// terminal remained alive. Re-open once so an open file panel or
			// window recovers transparently on browse/refresh.
			if fresh, reopenErr := worker.remote(generation); reopenErr == nil {
				result.Err = nil
				result.LinksPending = false
				result.links = nil
				if next.namesOnly {
					result.Path, result.Entries, result.Err = worker.listNames(fresh, next.remote, generation)
				} else {
					result.Path, result.Entries, result.Err = worker.list(fresh, next.remote, generation)
				}
				result.Approximate = IsApproximate(fresh)
				if result.Err == nil && !next.namesOnly && hasLinks(result.Entries) {
					if _, ok := fresh.(remoteLinks); ok {
						result.LinksPending = true
						result.links = &linkJob{
							listID: next.listID,
							client: fresh, directory: result.Path, entries: slices.Clone(result.Entries),
							generation: generation, background: next.background, approximate: result.Approximate,
						}
					}
				}
				if result.Err != nil && isDeadRemote(fresh, result.Err) {
					worker.dropClient(fresh)
				}
			}
		}
	}
	if worker.canceled(generation) {
		// A finalization timeout invalidates the subsystem itself; that must not
		// turn the reason the user saw into a user cancellation. An explicit
		// cancellation still wins over the timeout.
		if !errors.Is(result.Err, ErrUploadFinalizeTimeout) || worker.canceledByUser(result.TransferID) {
			result.Err = ErrCanceled
		}
	}
	return result
}

func isDeadRemote(client Remote, err error) bool {
	return !IsAlive(client) || errors.Is(err, sftp.ErrSSHFxConnectionLost)
}

func (worker *Worker) dropClient(stale Remote) {
	if stale == nil {
		return
	}
	worker.mu.Lock()
	matched := worker.client == stale
	if matched {
		worker.client = nil
	}
	worker.mu.Unlock()
	if matched {
		_ = stale.Close()
	}
}

func (worker *Worker) remote(generation uint64) (Remote, error) {
	worker.mu.Lock()
	client := worker.client
	worker.mu.Unlock()
	if client != nil {
		if IsAlive(client) {
			return client, nil
		}
		worker.dropClient(client)
	}
	client, err := worker.open()
	if err != nil {
		return nil, err
	}
	worker.mu.Lock()
	if worker.generation != generation {
		worker.mu.Unlock()
		_ = client.Close()
		return nil, ErrCanceled
	}
	worker.client = client
	worker.clientEpoch = nextClientEpoch.Add(1)
	if ep, ok := client.(EndpointVerifier); ok {
		worker.lastEndpoint = ep
	} else {
		worker.lastEndpoint = nil
	}
	worker.mu.Unlock()
	return client, nil
}

func (worker *Worker) listStartupFolder(client Remote, directory, fallback string, generation uint64) (string, []Entry, error) {
	suffix, fromHome := StartupHomeSuffix(directory)
	if fromHome || !path.IsAbs(directory) {
		cwd, err := client.Getwd()
		if err != nil {
			return "", nil, err
		}
		if fromHome {
			directory = suffix
		}
		directory = path.Join(cwd, directory)
	}
	resolved, entries, err := worker.list(client, directory, generation)
	if err == nil || worker.canceled(generation) {
		return resolved, entries, err
	}
	return worker.list(client, fallback, generation)
}

// Only browsing and path completion can use the safe siblings of an
// unsupported FTP name. Never present an entirely rejected folder as empty.
func readDirForDisplay(client Remote, directory string) ([]os.FileInfo, error) {
	infos, err := client.ReadDir(directory)
	if err == errInvalidFTPName && len(infos) > 0 {
		return infos, nil
	}
	return infos, err
}

func (worker *Worker) list(client Remote, remotePath string, generation uint64) (string, []Entry, error) {
	if remotePath == "" {
		resolved, err := client.Getwd()
		if err != nil {
			return "", nil, err
		}
		remotePath = resolved
	}
	infos, err := readDirForDisplay(client, remotePath)
	if err != nil {
		return remotePath, nil, err
	}
	if worker.canceled(generation) {
		return remotePath, nil, ErrCanceled
	}
	entries := entriesFrom(infos)
	worker.describeOwners(client, entries)
	return remotePath, entries, nil
}

// maxNameEntries bounds a names-only listing. Completion holds a bounded set of
// rows, and a directory past this is not worth the memory.
const maxNameEntries = 2048

// listNames is list for path completion. It reads the directory once and keeps
// only what a candidate row needs: a name and whether it is a folder. A
// symbolic link is not followed, so it is offered as a name without a trailing
// slash; opening it after typing the slash still works.
func (worker *Worker) listNames(client Remote, remotePath string, generation uint64) (string, []Entry, error) {
	if remotePath == "" {
		resolved, err := client.Getwd()
		if err != nil {
			return "", nil, err
		}
		remotePath = resolved
	}
	infos, err := readDirForDisplay(client, remotePath)
	if err != nil {
		return remotePath, nil, err
	}
	if worker.canceled(generation) {
		return remotePath, nil, ErrCanceled
	}
	entries := entriesFrom(infos)
	if len(entries) > maxNameEntries {
		entries = entries[:maxNameEntries]
	}
	for index := range entries {
		entries[index].UID, entries[index].GID, entries[index].HasOwner = 0, 0, false
		entries[index].Owner, entries[index].Group = "", ""
		entries[index].LinkTarget, entries[index].LinkDir, entries[index].LinkBroken = "", false, false
	}
	return remotePath, entries, nil
}

// describeOwners fills in the names of the owners and groups a listing carries
// as numbers. It reads the account files once, on the first listing.
func (worker *Worker) describeOwners(client Remote, entries []Entry) {
	needsIDs := false
	for index := range entries {
		entry := &entries[index]
		if entry.HasOwner && (entry.Owner == "" || entry.Group == "") {
			needsIDs = true
			break
		}
	}
	if !needsIDs {
		return
	}
	ids := worker.idNames(client)
	for index := range entries {
		if entry := &entries[index]; entry.HasOwner {
			if entry.Owner == "" {
				entry.Owner = ids.Users[entry.UID]
			}
			if entry.Group == "" {
				entry.Group = ids.Groups[entry.GID]
			}
		}
	}
}

// Accounts returns the user and group names the server's account files gave,
// for a picker that offers them. It is the same snapshot the listing used for
// displaying owners; the maps are read-only and empty until a listing read the
// files.
func (worker *Worker) Accounts() IDNames {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.ids
}

// idNames returns the account files' user and group names, reading them on
// first use. A server that does not expose them leaves the maps empty, and
// numeric ids keep working.
func (worker *Worker) idNames(client Remote) IDNames {
	worker.mu.Lock()
	tried, ids := worker.idsTried, worker.ids
	worker.mu.Unlock()
	if tried {
		return ids
	}
	ids = loadIDNames(client)
	worker.mu.Lock()
	worker.ids, worker.idsTried = ids, true
	worker.mu.Unlock()
	return ids
}

// resolveLinks resolves the symbolic links of a published listing and then
// publishes the same directory once more, as a FollowUp. It runs after the
// listing went out, so a directory with hundreds of links opens at once instead
// of waiting two round trips per link.
func (worker *Worker) resolveLinks(job linkJob) {
	worker.describeLinks(job.client, job.directory, job.entries, job.generation)
	if worker.canceled(job.generation) {
		return
	}
	// Resolving a link can reveal that it points at a folder. The listing's
	// order puts folders first, so the follow-up has to be ordered again now
	// that those links are known.
	SortEntries(job.entries)
	worker.publish(Result{
		ListID:     job.listID,
		Background: job.background, Operation: OperationList, Path: job.directory,
		Entries: job.entries, Approximate: job.approximate, FollowUp: true,
	})
}

// describeLinks resolves up to maxLinkLookups links of a listing, in place.
func (worker *Worker) describeLinks(client Remote, directory string, entries []Entry, generation uint64) {
	links, canLink := client.(remoteLinks)
	if !canLink {
		return
	}
	lookups := 0
	for index := range entries {
		entry := &entries[index]
		if !entry.IsLink() || lookups >= maxLinkLookups || worker.canceled(generation) {
			continue
		}
		lookups++
		linkPath := path.Join(directory, entry.Name)
		if target, err := links.ReadLink(linkPath); err == nil {
			entry.LinkTarget = target
		}
		if info, err := links.Stat(linkPath); err == nil {
			entry.LinkDir = info.IsDir()
			entry.LinkMode = info.Mode()
		} else if errors.Is(err, os.ErrNotExist) {
			entry.LinkBroken = true
		}
	}
}

// hasLinks reports whether a listing has anything for describeLinks to do.
func hasLinks(entries []Entry) bool {
	for index := range entries {
		if entries[index].IsLink() {
			return true
		}
	}
	return false
}

func entriesFrom(infos []os.FileInfo) []Entry {
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		if info == nil || info.Name() == "." || info.Name() == ".." {
			continue
		}
		entry := Entry{Name: info.Name(), Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime()}
		switch stat := info.Sys().(type) {
		case *sftp.FileStat:
			if stat != nil {
				entry.UID, entry.GID, entry.HasOwner = stat.UID, stat.GID, true
			}
		case deviceInfo:
			if stat.hasOwner {
				entry.Owner, entry.Group, entry.HasOwner = stat.owner, stat.group, true
			}
		}
		entries = append(entries, entry)
	}
	SortEntries(entries)
	return entries
}

// SortOrder returns the indices of entries in the order the file panel shows
// them: folders first, then by name (case-insensitive, with exact name as
// tie-breaker). A symbolic link counts as a folder once its target is known to
// be one. Names are folded once rather than in every comparison, which a large
// folder would pay hundreds of thousands of times.
func SortOrder(entries []Entry) []int {
	type sortKey struct {
		name string
		dir  bool
	}
	keys := make([]sortKey, len(entries))
	order := make([]int, len(entries))
	for index := range entries {
		keys[index] = sortKey{strings.ToLower(entries[index].Name), entries[index].IsDir()}
		order[index] = index
	}
	slices.SortFunc(order, func(left, right int) int {
		a, b := keys[left], keys[right]
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		if cmp := strings.Compare(a.name, b.name); cmp != 0 {
			return cmp
		}
		return strings.Compare(entries[left].Name, entries[right].Name)
	})
	return order
}

// SortEntries orders entries in place by SortOrder.
func SortEntries(entries []Entry) {
	if len(entries) < 2 {
		return
	}
	// order maps destinations to sources. Move each cycle through one
	// saved entry, marking finished positions in the permutation itself.
	order := SortOrder(entries)
	for start, source := range order {
		if start == source {
			continue
		}
		saved := entries[start]
		i := start
		for order[i] != start {
			next := order[i]
			entries[i] = entries[next]
			order[i] = i
			i = next
		}
		entries[i], order[i] = saved, i
	}
}

func (worker *Worker) upload(client Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	if next.archiveCommand != nil {
		files, bytes, resumed, err = worker.uploadCompressed(client, next, generation, skipped)
		// A joined error means cleanup failed too, so do not hide that behind
		// a fallback upload.
		if err == nil || !next.archiveFallback || err != ErrArchiveUnavailable {
			return files, bytes, resumed, err
		}
		worker.setArchiveStage(next.id, 0)
		next.archiveCommand, next.archiveFallback = nil, false
		return worker.upload(client, next, generation, skipped)
	}
	if next.contentOpen != nil {
		if next.remote == "" {
			return 0, 0, 0, fmt.Errorf("sftp: upload requires a remote path")
		}
		if _, isSCP := client.(*scpRemote); isSCP {
			return 0, 0, 0, fmt.Errorf("sftp: a picked file cannot be uploaded over SCP")
		}
		advanced, ok := client.(transferRemote)
		if !ok {
			return 0, 0, 0, fmt.Errorf("sftp: safe upload is not supported by the remote")
		}
		if next.contentParents {
			if err := createDirectories(advanced, path.Dir(next.remote)); err != nil {
				return 0, 0, 0, err
			}
		}
		info := next.contentInfo
		worker.setTotals(next.id, 1, info.Size())
		worker.setSourceModTime(next.id, info.ModTime())
		sink := newFileSink(worker, next.id, 0, 0)
		bytes, resumed, err = worker.uploadStreamWithOptions(advanced, next.contentOpen, info, next.contentIdentity, next.remote, next.policy, generation, next.id, 0, sink, uploadStreamOptions{skipped: skipped})
		if err == nil {
			files = 1
		}
		return files, bytes, resumed, err
	}
	if next.local == "" || next.remote == "" {
		return 0, 0, 0, fmt.Errorf("sftp: upload requires local and remote paths")
	}
	if remote, isSCP := client.(*scpRemote); isSCP && !next.isolatedUpload {
		return worker.scpUpload(remote, next, generation, skipped)
	}
	advanced, ok := client.(transferRemote)
	if !ok {
		if next.isolatedUpload || next.recursive || next.policy != ExistingReplace {
			return 0, 0, 0, fmt.Errorf("sftp: safe upload is not supported by the remote")
		}
		sourceLocal := next.local
		if linfo, lerr := os.Lstat(next.local); lerr == nil {
			if _, isLink, _ := ReadLocalLink(next.local, linfo); isLink {
				switch worker.getSymlinkMode() {
				case SymlinkSkip:
					worker.setTotals(next.id, 1, 0)
					if skipped != nil {
						skipped.Files++
					}
					worker.setProgress(next.id, 1, 0, 0)
					return 1, 0, 0, nil
				case SymlinkPreserve:
					return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, next.local)
				default: // SymlinkFollow
					resolved, targetInfo, resolveErr := resolveLocalTarget(next.local)
					if resolveErr != nil {
						return 0, 0, 0, resolveErr
					}
					if targetInfo.IsDir() {
						return 0, 0, 0, fmt.Errorf("sftp: directory upload requires recursive mode")
					}
					sourceLocal = resolved
				}
			}
		}
		written, fallbackErr := worker.legacyUpload(client, sourceLocal, next.remote, generation)
		return boolInt(fallbackErr == nil), written, 0, fallbackErr
	}
	info, plan, err := planLocal(next.local, next.recursive, worker.getSymlinkMode())
	if err != nil {
		return 0, 0, 0, err
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].skipped {
		worker.setTotals(next.id, 1, 0)
		if skipped != nil {
			skipped.Files++
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].link != "" {
		if next.isolatedUpload {
			return 0, 0, 0, errors.New("sftp: isolated upload requires a single file")
		}
		worker.setTotals(next.id, 1, 0)
		target, err := worker.remoteRelative(plan[0].link)
		if err != nil {
			return 0, 0, 0, err
		}
		if err := putRemoteLink(advanced, next.remote, target, next.policy); err != nil {
			return 0, 0, 0, err
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	totalFiles, totalBytes := planTotals(plan)
	worker.setTotals(next.id, totalFiles, totalBytes)
	if !info.IsDir() {
		worker.setSourceModTime(next.id, info.ModTime())
		trusted := next.trusted
		if trusted > 0 && next.trustedTotal > 0 &&
			(info.Size() != next.trustedTotal || !info.ModTime().Equal(next.trustedModTime)) {
			// The source is not the file the trusted prefix was measured on,
			// so the partial is verified rather than adopted.
			trusted = 0
		}
		sourceLocal := next.local
		if len(plan) == 1 && plan[0].local != "" {
			sourceLocal = plan[0].local
		}
		sink := newFileSink(worker, next.id, 0, 0)
		opts := uploadStreamOptions{isolated: next.isolatedUpload, skipped: skipped}
		bytes, resumed, err = worker.uploadFileWithOptions(advanced, sourceLocal, next.remote, info, next.policy, generation, next.id, trusted, sink, opts)
		if err == nil {
			files = 1
		}
		return files, bytes, resumed, err
	}
	if next.isolatedUpload {
		return 0, 0, 0, errors.New("sftp: isolated upload requires a single file")
	}
	details := worker.beginTransferFiles(next.id, localTransferPaths(plan, totalFiles))
	rootFresh, rootInfo, err := ensureRemoteRootState(advanced, next.remote, next.policy)
	if err != nil {
		return 0, 0, 0, err
	}
	if !rootFresh {
		openRemoteDirectoryForWriting(advanced, next.remote, rootInfo)
	}
	// Directories are made one depth at a time, the ones at a depth together: a
	// parent always exists before its children, and the file workers that follow
	// find every directory they need. Newly created folders are known to be
	// empty, and existing folders that hold planned items are listed once so
	// links and files below do not pay two Lstat round trips apiece.
	var (
		levels         [][]string
		links          []plannedLink
		filesPlan      = make([]plannedUpload, 0, len(plan))
		activeDirs     = make(map[string]bool)
		skippedReasons []string
		// dirSources keeps each folder's source mode until prepareRemoteDirectories
		// has decided whether that folder already existed. An existing folder keeps
		// the mode it already had; only a folder the upload creates takes the
		// source mode.
		dirSources = []directoryMode{{path: next.remote, mode: info.Mode()}}
	)
	for _, item := range plan {
		if worker.stopped(generation, next.id) {
			return 0, 0, 0, ErrCanceled
		}
		if item.skipped {
			skippedReasons = append(skippedReasons, item.skipReason)
			continue
		}
		relative, err := worker.remoteRelative(item.relative)
		if err != nil {
			return 0, 0, 0, err
		}
		remotePath, err := joinRemoteWithin(next.remote, relative)
		if err != nil {
			return 0, 0, 0, err
		}
		activeDirs[path.Clean(path.Dir(remotePath))] = true
		switch {
		case item.directory:
			depth := pathDepth(item.relative)
			for len(levels) <= depth {
				levels = append(levels, nil)
			}
			levels[depth] = append(levels[depth], remotePath)
			dirSources = append(dirSources, directoryMode{path: remotePath, mode: item.info.Mode()})
		case item.link != "":
			target, err := worker.remoteRelative(item.link)
			if err != nil {
				return 0, 0, 0, err
			}
			links = append(links, plannedLink{remote: remotePath, target: target})
		default:
			filesPlan = append(filesPlan, plannedUpload{local: item.local, remote: remotePath, info: item.info})
		}
	}
	if len(skippedReasons) > 0 {
		for i, reason := range skippedReasons {
			details.skipWithReason(len(filesPlan)+i, reason)
		}
		worker.changed()
	}
	gate := newAdaptiveGate(uploadFilesInFlight, uploadMinFilesInFlight, uploadMaxFilesInFlight)
	dirStates, err := worker.prepareRemoteDirectories(advanced, next.remote, rootFresh, levels, activeDirs, next.id, generation, gate)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := worker.putPlannedLinks(advanced, next, generation, links, dirStates, gate); err != nil {
		return 0, 0, 0, err
	}
	if len(filesPlan) > 0 {
		for index := range filesPlan {
			task := &filesPlan[index]
			parent := dirStates[path.Clean(path.Dir(task.remote))]
			task.finalInfo, task.finalExists, task.finalKnown = parent.lookup(path.Base(task.remote))
			partial := remotePartialPath(task.remote, task.local)
			task.partialInfo, task.partialExists, task.partialKnown = parent.lookup(path.Base(partial))
		}
		progress := &transferProgress{worker: worker, id: next.id}
		err = worker.uploadPlanned(advanced, next, generation, filesPlan, progress, gate, details)
		var uploadSkipped UploadSkips
		files, bytes, resumed, uploadSkipped = progress.counts()
		if skipped != nil {
			*skipped = uploadSkipped
		}
		if err != nil {
			return files, bytes, resumed, err
		}
	}
	if len(skippedReasons) > 0 {
		files += len(skippedReasons)
		if skipped != nil {
			skipped.Files += len(skippedReasons)
		}
		worker.setProgress(next.id, files, bytes, resumed)
	}
	// The contents are in place, so the folders can take their final mode last:
	// a read-only source folder, or one the destination already had read-only,
	// would otherwise keep the upload out of itself. A folder the destination
	// already had keeps the mode it had before the upload opened it for
	// writing; only folders this upload created take the source mode.
	rootPath := path.Clean(next.remote)
	dirModes := make([]directoryMode, 0, len(dirSources))
	sourceModes := localPermissionBits()
	for _, dir := range dirSources {
		mode := dir.mode
		skip := false
		clean := path.Clean(dir.path)
		switch {
		case clean == rootPath:
			if rootFresh {
				skip = !sourceModes
			} else {
				mode = rootInfo.Mode()
			}
		default:
			if state, ok := dirStates[clean]; ok && !state.fresh {
				mode = state.mode
			} else if ok && state.fresh {
				skip = !sourceModes
			}
		}
		dirModes = append(dirModes, directoryMode{path: dir.path, mode: mode, skip: skip})
	}
	return files, bytes, resumed, worker.applyRemoteDirectoryModes(advanced, generation, next.id, dirModes)
}

// plannedUpload is one file of a directory upload, with the remote path its
// plan already validated and any existence facts its parent folder's creation
// or listing already settled.
type plannedUpload struct {
	local         string
	remote        string
	info          os.FileInfo
	finalInfo     os.FileInfo
	finalExists   bool
	finalKnown    bool
	partialInfo   os.FileInfo
	partialExists bool
	partialKnown  bool
}

// plannedLink is one symbolic link of a directory upload, with the remote path
// its plan already validated.
type plannedLink struct {
	remote string
	target string
}

// uploadFilesInFlight keeps 32 as the baseline concurrency for a directory
// transfer. Before any rejection, an adaptive gate ramps +1 per clean
// completion (doubling per RTT wave) up to uploadMaxFilesInFlight (256); if
// the server throttles or rejects, it halves toward uploadMinFilesInFlight (4)
// and switches to linear AIMD recovery.
//
// handleBudget starts at defaultInitialOpenHandles (64, matching pkg/sftp's
// default per-file request window) and is shared across every upload, download,
// and remote copy on the Worker. When pressure approaches the ceiling on a
// healthy server, slow-start scales up to defaultMaxOpenHandles (192, still well
// below standard OpenSSH RLIMIT_NOFILE ceilings of 1024+); if a stricter server
// rejects an open with a handle-limit error while multiple handles are active,
// it halves immediately, retries up to maxHandleOpenRetries times after waiting
// for in-flight handles to close, and switches to exponential-backoff recovery.
const (
	uploadFilesInFlight       = 32
	uploadMinFilesInFlight    = 4
	uploadMaxFilesInFlight    = 256
	defaultInitialOpenHandles = 64
	defaultMaxOpenHandles     = 192
	uploadLargeFilesLimit     = 8
	maxHandleOpenRetries      = 3
)

// handleBudget bounds simultaneous open remote TransferFile handles across all
// operations on one Worker (uploads, downloads, and remote copies), backing off
// adaptively if the server rejects an open due to handle limits while other
// handles are in flight.
type handleBudget struct {
	mu               sync.Mutex
	inFlight         int
	limit            int
	maxLimit         int
	successes        int
	recoveryInterval int
	throttled        bool
	changed          chan struct{}
}

func newHandleBudget(initialLimit, maxLimit int) *handleBudget {
	return &handleBudget{
		limit:            initialLimit,
		maxLimit:         maxLimit,
		recoveryInterval: 16,
		changed:          make(chan struct{}),
	}
}

func (b *handleBudget) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *handleBudget) isThrottled() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.throttled
}

func (b *handleBudget) currentLimit() int {
	if b == nil {
		return defaultInitialOpenHandles
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limit
}

// capAt keeps the budget within what the backend behind the worker can hold
// open, so an open waits here, where a paused or canceled transfer is still
// heard, instead of blocking inside the backend.
func (b *handleBudget) capAt(capacity int) {
	if b == nil || capacity <= 0 {
		return
	}
	b.mu.Lock()
	if capacity < b.limit {
		b.limit = capacity
	}
	if capacity < b.maxLimit {
		b.maxLimit = capacity
	}
	b.mu.Unlock()
}

func (b *handleBudget) acquire(worker *Worker, stop <-chan struct{}, generation, transferID uint64) (release func(success bool), active int, ok bool) {
	if b == nil {
		if transferID != 0 && !worker.holdWhilePaused(generation, transferID) {
			return nil, 0, false
		}
		if worker.stopped(generation, transferID) {
			return nil, 0, false
		}
		return func(bool) {}, 1, true
	}
	for {
		if transferID != 0 && !worker.holdWhilePaused(generation, transferID) {
			return nil, 0, false
		}
		wake := worker.wakeChannel()
		if worker.stopped(generation, transferID) {
			return nil, 0, false
		}
		b.mu.Lock()
		if b.inFlight < b.limit {
			b.inFlight++
			active := b.inFlight
			b.mu.Unlock()
			var once sync.Once
			return func(success bool) {
				once.Do(func() { b.release(success, active) })
			}, active, true
		}
		wait := b.changed
		b.mu.Unlock()
		select {
		case <-wait:
		case <-wake:
		case <-stop:
			return nil, 0, false
		case <-worker.done:
			return nil, 0, false
		}
	}
}

func (b *handleBudget) release(success bool, activeAtAcquire int) {
	b.mu.Lock()
	if b.inFlight > 0 {
		b.inFlight--
	}
	if success && b.limit < b.maxLimit {
		if !b.throttled {
			// Slow-start: only raise the handle cap when pressure actually
			// approaches it, keeping small transfers at <=64 open handles.
			if activeAtAcquire >= b.limit/2 {
				b.limit = min(b.maxLimit, b.limit+1)
			}
		} else {
			b.successes++
			if b.successes >= b.recoveryInterval {
				b.limit = min(b.maxLimit, b.limit+1)
				b.successes = 0
			}
		}
	}
	b.notifyLocked()
	b.mu.Unlock()
}

func (b *handleBudget) backoff(otherActive int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	next := max(1, min(b.limit/2, max(1, otherActive)))
	if next < b.limit {
		b.limit = next
	} else if b.limit > 1 {
		b.limit--
	}
	b.throttled = true
	b.successes = 0
	// Double the recovery interval on repeated rejections so a server's hard
	// handle cap is not probed frequently once found.
	b.recoveryInterval = min(256, max(16, b.recoveryInterval*2))
	b.notifyLocked()
	b.mu.Unlock()
}

// adaptiveGate dynamically scales directory operation concurrency between
// minLimit and maxLimit: slow-start doubles concurrency per RTT wave from the
// 32 baseline when clean, while rejections halve it and switch to linear AIMD.
type adaptiveGate struct {
	mu        sync.Mutex
	inFlight  int
	limit     int
	minLimit  int
	maxLimit  int
	throttled bool
	successes int
	changed   chan struct{}
}

func newAdaptiveGate(initial, minLimit, maxLimit int) *adaptiveGate {
	return &adaptiveGate{
		limit:    initial,
		minLimit: minLimit,
		maxLimit: maxLimit,
		changed:  make(chan struct{}),
	}
}

func (g *adaptiveGate) notifyLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

func (g *adaptiveGate) acquire(worker *Worker, stop <-chan struct{}, generation, transferID uint64) (func(ok bool), bool) {
	for {
		if transferID != 0 && !worker.holdWhilePaused(generation, transferID) {
			return nil, false
		}
		wake := worker.wakeChannel()
		if worker.stopped(generation, transferID) {
			return nil, false
		}
		g.mu.Lock()
		if g.inFlight < g.limit {
			g.inFlight++
			g.mu.Unlock()
			var once sync.Once
			return func(success bool) {
				once.Do(func() { g.release(success) })
			}, true
		}
		wait := g.changed
		g.mu.Unlock()
		select {
		case <-wait:
		case <-wake:
		case <-stop:
			return nil, false
		case <-worker.done:
			return nil, false
		}
	}
}

func (g *adaptiveGate) release(success bool) {
	g.mu.Lock()
	if g.inFlight > 0 {
		g.inFlight--
	}
	if success && g.limit < g.maxLimit {
		if !g.throttled {
			g.limit = min(g.maxLimit, g.limit+1)
		} else {
			g.successes++
			if g.successes >= g.limit {
				g.limit = min(g.maxLimit, g.limit+1)
				g.successes = 0
			}
		}
	}
	g.notifyLocked()
	g.mu.Unlock()
}

func (g *adaptiveGate) backoff() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.limit = max(g.minLimit, g.limit/2)
	g.throttled = true
	g.successes = 0
	g.notifyLocked()
	g.mu.Unlock()
}

func (g *adaptiveGate) currentLimit() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit
}

// isHandleLimitError reports errors that indicate the remote server rejected an
// open because too many file handles or descriptors are open. Generic bare
// SSH_FX_FAILURE (which belongs to the bastion serial probe-then-latch path),
// disk/quota errors, permission/not-found errors, and connection drops return
// false so they fail through the normal error path without shrinking the shared
// handle budget.
func isHandleLimitError(err error) bool {
	if err == nil ||
		errors.Is(err, ErrCanceled) ||
		DestinationConflictOf(err) != NoConflict ||
		errors.Is(err, ErrSymbolicLink) ||
		errors.Is(err, ErrSymlinkPrivilege) ||
		errors.Is(err, ErrSymlinkLoop) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, os.ErrClosed) ||
		errors.Is(err, sftp.ErrSSHFxConnectionLost) ||
		errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		IsPathNotFound(err) ||
		isUnsupportedSFTP(err) {
		return false
	}
	if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) {
		return true
	}
	if !isConcurrentSFTPFailure(err) {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, token := range []string{
		"too many open",
		"open handle",
		"handle limit",
		"file descriptor",
		"file table",
		"max open",
		"emfile",
		"enfile",
		"resource temporarily unavailable",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// openCapacity reports how many files a backend can hold open at once. A
// backend that streams through a bounded transport (the container backend)
// answers, so the worker queues its opens instead of blocking inside it.
type openCapacity interface {
	OpenCapacity() int
}

func openCapacityOf(client transferRemote) int {
	capacity, ok := client.(openCapacity)
	if !ok {
		return 0
	}
	return capacity.OpenCapacity()
}

func (worker *Worker) openRemoteTransferFile(client transferRemote, remotePath string, flags int, stop <-chan struct{}, generation, transferID uint64, onBackoff func()) (TransferFile, func(bool), error) {
	worker.handles.capAt(openCapacityOf(client))
	for attempt := 0; ; attempt++ {
		release, active, ok := worker.handles.acquire(worker, stop, generation, transferID)
		if !ok {
			return nil, nil, ErrCanceled
		}
		file, err := client.OpenTransferFile(remotePath, flags)
		if err == nil {
			return file, release, nil
		}
		if attempt < maxHandleOpenRetries && active > 1 && isHandleLimitError(err) {
			worker.handles.backoff(active - 1)
			release(false)
			if onBackoff != nil {
				onBackoff()
			}
			continue
		}
		release(false)
		return nil, nil, err
	}
}

// runConcurrentBounded runs items either serially (when serial is true, gate is
// nil, or only one item remains) or across adaptive concurrency governed by
// gate, stopping new starts on the first failure and returning its item index
// alongside the error.
func runConcurrentBounded[T any](
	worker *Worker,
	generation, transferID uint64,
	items []T,
	serial bool,
	gate *adaptiveGate,
	fn func(index int, item T, stop <-chan struct{}) (grow bool, err error),
) (int, error) {
	if len(items) == 0 {
		return -1, nil
	}
	if serial || gate == nil || len(items) == 1 {
		for index, item := range items {
			if !worker.holdWhilePaused(generation, transferID) {
				return index, ErrCanceled
			}
			if _, err := fn(index, item, nil); err != nil {
				return index, err
			}
		}
		return -1, nil
	}
	var (
		group     sync.WaitGroup
		stop      = make(chan struct{})
		once      sync.Once
		fail      error
		failIndex = -1
	)
	stopWith := func(index int, err error) {
		once.Do(func() {
			fail = err
			failIndex = index
			close(stop)
		})
	}
	for index, item := range items {
		select {
		case <-stop:
			group.Wait()
			return failIndex, fail
		default:
		}
		if !worker.holdWhilePaused(generation, transferID) {
			stopWith(index, ErrCanceled)
			break
		}
		release, ok := gate.acquire(worker, stop, generation, transferID)
		if !ok {
			select {
			case <-stop:
			default:
				stopWith(index, ErrCanceled)
			}
			break
		}
		group.Add(1)
		go func(index int, item T) {
			defer group.Done()
			grow := false
			defer func() { release(grow) }()
			var err error
			grow, err = fn(index, item, stop)
			if err != nil {
				stopWith(index, err)
			}
		}(index, item)
	}
	group.Wait()
	return failIndex, fail
}

// remoteDirState records what is already inside one remote folder before a
// directory upload writes into it: either the folder was just created empty
// (fresh), its entries were read once with ReadDir, or listing failed (unknown)
// and callers fall back to Lstat per child.
type remoteDirState struct {
	fresh   bool
	unknown bool
	// mode is the existing folder's own permission bits, so a transfer can
	// restore them after opening the folder for writing. It is zero for a
	// folder the transfer just created.
	mode    os.FileMode
	entries map[string]os.FileInfo
	folded  map[string]struct{}
}

func newListedDirState(infos []os.FileInfo) remoteDirState {
	entries := make(map[string]os.FileInfo, len(infos))
	folded := make(map[string]struct{}, len(infos))
	for _, info := range infos {
		if info == nil {
			continue
		}
		name := info.Name()
		if name == "" || name == "." || name == ".." {
			continue
		}
		entries[name] = info
		folded[strings.ToLower(name)] = struct{}{}
	}
	return remoteDirState{entries: entries, folded: folded}
}

// lookup reports whether name exists in this directory when that can be answered
// without a server round trip. If an exact match is absent but a case-folded
// match exists, known is false so a case-insensitive remote server still
// decides through Lstat.
func (state remoteDirState) lookup(name string) (info os.FileInfo, exists, known bool) {
	if state.unknown {
		return nil, false, false
	}
	if state.fresh {
		return nil, false, true
	}
	if state.entries == nil {
		return nil, false, false
	}
	if info, ok := state.entries[name]; ok {
		return info, true, true
	}
	if _, clash := state.folded[strings.ToLower(name)]; clash {
		return nil, false, false
	}
	return nil, false, true
}

func ensureRemoteRootState(client transferRemote, remotePath string, policy ExistingPolicy) (fresh bool, info os.FileInfo, err error) {
	info, exists, err := remoteLstat(client, remotePath)
	if err != nil {
		return false, nil, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
		}
		if !info.IsDir() || policy == ExistingFail {
			return false, nil, &ConflictError{Path: remotePath}
		}
		return false, info, nil
	}
	if err := client.Mkdir(remotePath); err != nil {
		return false, nil, err
	}
	return true, nil, nil
}

// prepareRemoteDirectories creates missing remote folders level by level and
// reads existing folders that contain planned children once, using gate's
// adaptive concurrency per depth (or serial mode when latched).
func (worker *Worker) prepareRemoteDirectories(client transferRemote, root string, rootFresh bool, levels [][]string, activeDirs map[string]bool, transferID, generation uint64, gate *adaptiveGate) (map[string]remoteDirState, error) {
	cleanRoot := path.Clean(root)
	states := make(map[string]remoteDirState, len(activeDirs)+1)
	if rootFresh {
		states[cleanRoot] = remoteDirState{fresh: true}
	} else if activeDirs[cleanRoot] {
		if infos, err := client.ReadDir(root); err == nil {
			states[cleanRoot] = newListedDirState(infos)
		} else {
			states[cleanRoot] = remoteDirState{unknown: true}
		}
	}
	for _, paths := range levels {
		if len(paths) == 0 {
			continue
		}
		if err := worker.prepareRemoteDirectoryLevel(client, transferID, generation, paths, activeDirs, states, gate); err != nil {
			return nil, err
		}
	}
	return states, nil
}

// prepareRemoteDirectoryLevel prepares one depth of directories, falling back
// to a single-directory serial probe on concurrent SSH_FX_FAILURE and latching
// serial mode for the active subsystem generation only if that probe succeeds.
func (worker *Worker) prepareRemoteDirectoryLevel(client transferRemote, transferID, generation uint64, paths []string, activeDirs map[string]bool, states map[string]remoteDirState, gate *adaptiveGate) error {
	serial := worker.uploadInFlightLimit(generation) <= 1
	done := make([]bool, len(paths))
	outcomes := make([]remoteDirState, len(paths))
	prepareOne := func(index int, remotePath string, retrying bool) (bool, error) {
		if done[index] {
			return false, nil
		}
		if worker.stopped(generation, transferID) {
			return false, ErrCanceled
		}
		clean := path.Clean(remotePath)
		var (
			info          os.FileInfo
			exists, known bool
		)
		if !retrying {
			parent := states[path.Clean(path.Dir(remotePath))]
			info, exists, known = parent.lookup(path.Base(remotePath))
		}
		var state remoteDirState
		switch {
		case known && !exists:
			if err := client.Mkdir(remotePath); err != nil {
				return false, err
			}
			state = remoteDirState{fresh: true}
		case known && exists:
			if info.Mode()&os.ModeSymlink != 0 {
				return false, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
			}
			if !info.IsDir() {
				return false, &ConflictError{Path: remotePath}
			}
			openRemoteDirectoryForWriting(client, remotePath, info)
			if activeDirs[clean] {
				if infos, err := client.ReadDir(remotePath); err == nil {
					state = newListedDirState(infos)
				} else {
					state = remoteDirState{unknown: true}
				}
			} else {
				state = remoteDirState{unknown: true}
			}
			state.mode = info.Mode()
		default:
			lstatInfo, lstatExists, err := remoteLstat(client, remotePath)
			if err != nil {
				return false, err
			}
			if lstatExists {
				if lstatInfo.Mode()&os.ModeSymlink != 0 {
					return false, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
				}
				if !lstatInfo.IsDir() {
					return false, &ConflictError{Path: remotePath}
				}
				openRemoteDirectoryForWriting(client, remotePath, lstatInfo)
				if activeDirs[clean] {
					if infos, readErr := client.ReadDir(remotePath); readErr == nil {
						state = newListedDirState(infos)
					} else {
						state = remoteDirState{unknown: true}
					}
				} else {
					state = remoteDirState{unknown: true}
				}
				state.mode = lstatInfo.Mode()
			} else {
				if err := client.Mkdir(remotePath); err != nil {
					return false, err
				}
				state = remoteDirState{fresh: true}
			}
		}
		outcomes[index] = state
		done[index] = true
		return true, nil
	}
	failIndex, err := runConcurrentBounded(worker, generation, transferID, paths, serial, gate, func(index int, remotePath string, _ <-chan struct{}) (bool, error) {
		return prepareOne(index, remotePath, false)
	})
	if err != nil && ((!serial && len(paths) > 1) || worker.isOverlapped(transferID)) && !worker.stopped(generation, transferID) && isConcurrentSFTPFailure(err) {
		if !worker.acquireSerialSlot(generation, transferID) {
			return ErrCanceled
		}
		defer worker.finishSerialProbe(transferID)
		if _, probeErr := prepareOne(failIndex, paths[failIndex], true); probeErr != nil {
			return probeErr
		}
		worker.latchSerial(generation)
		_, err = runConcurrentBounded(worker, generation, transferID, paths, true, nil, func(index int, remotePath string, _ <-chan struct{}) (bool, error) {
			return prepareOne(index, remotePath, true)
		})
	}
	if err != nil {
		return err
	}
	for index, remotePath := range paths {
		if done[index] {
			states[path.Clean(remotePath)] = outcomes[index]
		}
	}
	return nil
}

// putPlannedLinks writes a directory's symbolic links concurrently once every
// parent directory exists, preserving the single-item serial probe-then-latch
// fallback on concurrent SSH_FX_FAILURE.
func (worker *Worker) putPlannedLinks(client transferRemote, next request, generation uint64, links []plannedLink, states map[string]remoteDirState, gate *adaptiveGate) error {
	if len(links) == 0 {
		return nil
	}
	serial := worker.uploadInFlightLimit(generation) <= 1
	done := make([]bool, len(links))
	putOne := func(index int, link plannedLink, retrying bool) (bool, error) {
		if done[index] {
			return false, nil
		}
		if worker.stopped(generation, next.id) {
			return false, ErrCanceled
		}
		var (
			info          os.FileInfo
			exists, known bool
		)
		if !retrying {
			parent := states[path.Clean(path.Dir(link.remote))]
			info, exists, known = parent.lookup(path.Base(link.remote))
		}
		if err := putRemoteLinkKnown(client, link.remote, link.target, next.policy, info, exists, known); err != nil {
			return false, err
		}
		done[index] = true
		return true, nil
	}
	failIndex, err := runConcurrentBounded(worker, generation, next.id, links, serial, gate, func(index int, link plannedLink, _ <-chan struct{}) (bool, error) {
		return putOne(index, link, false)
	})
	if err != nil && ((!serial && len(links) > 1) || worker.isOverlapped(next.id)) && !worker.stopped(generation, next.id) && isConcurrentSFTPFailure(err) {
		if !worker.acquireSerialSlot(generation, next.id) {
			return ErrCanceled
		}
		defer worker.finishSerialProbe(next.id)
		if _, probeErr := putOne(failIndex, links[failIndex], true); probeErr != nil {
			return probeErr
		}
		worker.latchSerial(generation)
		_, err = runConcurrentBounded(worker, generation, next.id, links, true, nil, func(index int, link plannedLink, _ <-chan struct{}) (bool, error) {
			return putOne(index, link, true)
		})
	}
	return err
}

// largeUploadBudget bounds simultaneous large-file uploads across all transfers
// on one Worker, distributes freed slots fairly across active transfers (least
// active slots first), and yields slots while a transfer is paused so paused
// transfers never starve running ones.
type largeUploadBudget struct {
	mu          sync.Mutex
	limit       int
	inFlight    int
	perTransfer map[uint64]int
	waiters     map[uint64]int
	changed     chan struct{}
}

func newLargeUploadBudget(limit int) *largeUploadBudget {
	return &largeUploadBudget{
		limit:       max(limit, 1),
		perTransfer: make(map[uint64]int),
		waiters:     make(map[uint64]int),
		changed:     make(chan struct{}),
	}
}

func (b *largeUploadBudget) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *largeUploadBudget) inUse() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.inFlight
}

func (b *largeUploadBudget) mayAcquireLocked(transferID uint64) bool {
	mine := b.perTransfer[transferID]
	for otherID, count := range b.waiters {
		if count > 0 && otherID != transferID && b.perTransfer[otherID] < mine {
			return false
		}
	}
	return true
}

func (b *largeUploadBudget) removeWaiter(transferID uint64) {
	b.mu.Lock()
	if b.waiters[transferID] > 1 {
		b.waiters[transferID]--
	} else {
		delete(b.waiters, transferID)
		if b.inFlight < b.limit {
			b.notifyLocked()
		}
	}
	b.mu.Unlock()
}

func (b *largeUploadBudget) release(transferID uint64) {
	b.mu.Lock()
	if b.inFlight > 0 {
		b.inFlight--
	}
	if b.perTransfer[transferID] > 1 {
		b.perTransfer[transferID]--
	} else {
		delete(b.perTransfer, transferID)
	}
	b.notifyLocked()
	b.mu.Unlock()
}

func (b *largeUploadBudget) acquireSlot(worker *Worker, stop <-chan struct{}, generation, transferID uint64) bool {
	if b == nil {
		if transferID != 0 && !worker.holdWhilePaused(generation, transferID) {
			return false
		}
		return !worker.stopped(generation, transferID)
	}
	for {
		if transferID != 0 && !worker.holdWhilePaused(generation, transferID) {
			return false
		}
		wake := worker.wakeChannel()
		if worker.stopped(generation, transferID) {
			return false
		}
		select {
		case <-stop:
			return false
		default:
		}
		b.mu.Lock()
		if b.inFlight < b.limit && b.mayAcquireLocked(transferID) {
			b.inFlight++
			b.perTransfer[transferID]++
			b.mu.Unlock()
			return true
		}
		b.waiters[transferID]++
		wait := b.changed
		b.mu.Unlock()
		select {
		case <-wait:
		case <-wake:
		case <-stop:
			b.removeWaiter(transferID)
			return false
		case <-worker.done:
			b.removeWaiter(transferID)
			return false
		}
		b.removeWaiter(transferID)
	}
}

type largeUploadLease struct {
	budget     *largeUploadBudget
	worker     *Worker
	stop       <-chan struct{}
	generation uint64
	transferID uint64

	mu   sync.Mutex
	held bool
}

func (b *largeUploadBudget) acquire(worker *Worker, stop <-chan struct{}, generation, transferID uint64) (*largeUploadLease, bool) {
	if !b.acquireSlot(worker, stop, generation, transferID) {
		return nil, false
	}
	return &largeUploadLease{
		budget:     b,
		worker:     worker,
		stop:       stop,
		generation: generation,
		transferID: transferID,
		held:       true,
	}, true
}

func (l *largeUploadLease) release() {
	if l == nil || l.budget == nil {
		return
	}
	l.mu.Lock()
	if !l.held {
		l.mu.Unlock()
		return
	}
	l.held = false
	l.mu.Unlock()
	l.budget.release(l.transferID)
}

func (l *largeUploadLease) yield() {
	l.release()
}

func (l *largeUploadLease) reacquire() bool {
	if l == nil || l.budget == nil {
		return true
	}
	l.mu.Lock()
	if l.held {
		l.mu.Unlock()
		return true
	}
	l.mu.Unlock()
	if !l.budget.acquireSlot(l.worker, l.stop, l.generation, l.transferID) {
		return false
	}
	l.mu.Lock()
	l.held = true
	l.mu.Unlock()
	return true
}

// uploadPlanned uploads a directory's files with adaptive concurrency. If a
// concurrent upload returns SSH_FX_FAILURE, only the failed file is probed
// serially; serial mode latches for the active subsystem generation only if
// that single-file probe succeeds, leaving already-committed files untouched
// and uploading only the remaining files one at a time.
func (worker *Worker) uploadPlanned(client transferRemote, next request, generation uint64, files []plannedUpload, progress *transferProgress, gate *adaptiveGate, details *TransferFiles) error {
	serial := worker.uploadInFlightLimit(generation) <= 1
	completed := make([]bool, len(files))
	resumedBytes := make([]int64, len(files))
	uploadOne := func(index int, task plannedUpload, stop <-chan struct{}, retrying bool) (bool, error) {
		if completed[index] {
			return false, nil
		}
		if worker.stopped(generation, next.id) {
			return false, ErrCanceled
		}
		var largeLease *largeUploadLease
		if task.info.Size() > uploadChunkSize {
			var ok bool
			largeLease, ok = worker.largeUploads.acquire(worker, stop, generation, next.id)
			if !ok {
				return false, ErrCanceled
			}
		}
		if next.id != 0 && worker.isPaused(next.id) {
			largeLease.yield()
			if !worker.holdWhilePaused(generation, next.id) || (largeLease != nil && !largeLease.reacquire()) {
				largeLease.release()
				return false, ErrCanceled
			}
		}
		opts := uploadStreamOptions{
			stop:       stop,
			largeLease: largeLease,
		}
		if !retrying {
			if gate != nil {
				opts.onBackoff = gate.backoff
			}
			opts.finalInfo = task.finalInfo
			opts.finalExists = task.finalExists
			opts.finalKnown = task.finalKnown
			opts.partialInfo = task.partialInfo
			opts.partialExists = task.partialExists
			opts.partialKnown = task.partialKnown
		}
		details.start(index)
		worker.changed()
		if next.policy == ExistingSkip {
			opts.skipped = new(UploadSkips)
		}
		_, resumed, err := worker.uploadFileWithOptions(client, task.local, task.remote, task.info, next.policy, generation, next.id, 0, progress, opts)
		if opts.skipped != nil && opts.skipped.Files != 0 {
			details.skip(index)
		} else {
			err = worker.finishTransferFile(generation, next.id, details, index, err)
		}
		largeLease.release()
		if err != nil {
			return false, err
		}
		completed[index] = true
		resumedBytes[index] = resumed
		progress.fileFinished(opts.skipped)
		return !worker.handles.isThrottled(), nil
	}
	failIndex, err := runConcurrentBounded(worker, generation, next.id, files, serial, gate, func(index int, task plannedUpload, stop <-chan struct{}) (bool, error) {
		return uploadOne(index, task, stop, false)
	})
	if err != nil && ((!serial && len(files) > 1) || worker.isOverlapped(next.id)) && !worker.stopped(generation, next.id) && isConcurrentSFTPFailure(err) {
		if !worker.acquireSerialSlot(generation, next.id) {
			return ErrCanceled
		}
		defer worker.finishSerialProbe(next.id)
		resetProgress := func() {
			var doneFiles int
			var doneBytes, doneResumed int64
			for index, ok := range completed {
				if ok {
					doneFiles++
					doneBytes += files[index].info.Size()
					doneResumed += resumedBytes[index]
				}
			}
			progress.reset(doneFiles, doneBytes, doneResumed)
		}
		resetProgress()
		if _, probeErr := uploadOne(failIndex, files[failIndex], nil, true); probeErr != nil {
			resetProgress()
			return probeErr
		}
		worker.latchSerial(generation)
		_, err = runConcurrentBounded(worker, generation, next.id, files, true, nil, func(index int, task plannedUpload, stop <-chan struct{}) (bool, error) {
			return uploadOne(index, task, stop, true)
		})
	}
	return err
}

// transferProgress counts one directory transfer from the several file uploads
// that move it. Every update is an increment under the lock, so the snapshot it
// reports never goes backwards when files finish out of order.
type transferProgress struct {
	worker *Worker
	id     uint64

	mu      sync.Mutex
	files   int
	bytes   int64
	resumed int64
	skipped UploadSkips
}

func (progress *transferProgress) addResumed(n int64) {
	progress.add(n, true)
}

func (progress *transferProgress) addBytes(n int64) {
	progress.add(n, false)
}

func (progress *transferProgress) add(n int64, resumed bool) {
	if n == 0 {
		return
	}
	progress.mu.Lock()
	defer progress.mu.Unlock()
	progress.bytes += n
	if resumed {
		progress.resumed += n
	}
	progress.reportLocked()
}

func (progress *transferProgress) fileFinished(skipped *UploadSkips) {
	progress.mu.Lock()
	defer progress.mu.Unlock()
	progress.files++
	if skipped != nil {
		progress.skipped.Files += skipped.Files
		progress.skipped.Bytes += skipped.Bytes
		progress.bytes += skipped.Bytes
	}
	progress.reportLocked()
}

// reportLocked publishes the counters under the lock, so two files finishing
// out of order cannot leave an older snapshot showing.
func (progress *transferProgress) reportLocked() {
	if progress.id != 0 {
		progress.worker.setProgress(progress.id, progress.files, progress.bytes, progress.resumed)
	}
}

func (progress *transferProgress) counts() (files int, bytes, resumed int64, skipped UploadSkips) {
	progress.mu.Lock()
	defer progress.mu.Unlock()
	return progress.files, progress.bytes, progress.resumed, progress.skipped
}

func (progress *transferProgress) reset(files int, bytes, resumed int64) {
	progress.mu.Lock()
	defer progress.mu.Unlock()
	progress.files = files
	progress.bytes = bytes
	progress.resumed = resumed
	progress.reportLocked()
}

func (worker *Worker) legacyUpload(client Remote, localPath, remotePath string, generation uint64) (written int64, err error) {
	creator, ok := client.(remoteCreator)
	if !ok {
		return 0, fmt.Errorf("sftp: upload is not supported by the remote")
	}
	source, err := os.Open(localPath)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	destination, err := creator.Create(remotePath)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, destination.Close()) }()
	return worker.uploadCopy(destination, source, generation, 0, 0, 0, 0)
}

// localPlanItem is one entry a local directory upload will move, with the
// local path and the slash-separated path it takes below the transfer root. A
// directory's plan is in walk order, so a parent precedes its children. A
// symbolic link inside the directory carries its target text in link.
type localPlanItem struct {
	local      string
	relative   string
	info       os.FileInfo
	directory  bool
	link       string
	skipped    bool
	skipReason string
}

// localPermissionBits reports whether this machine's file modes carry Unix
// permission bits. Windows reports a synthetic 0666 for every file and 0777 for
// every directory, so sending those to a server would widen new entries to
// world-writable instead of leaving the server's own defaults in place.
func localPermissionBits() bool { return runtime.GOOS != "windows" }

// planLocal validates a local source and lists what an upload moves. A single
// file is a plan of one item; a directory holds every entry below it but the
// root itself.
func planLocal(localPath string, recursive bool, symlinkMode SymlinkMode) (os.FileInfo, []localPlanItem, error) {
	return planLocalChecked(localPath, recursive, symlinkMode, nil)
}

func planLocalChecked(localPath string, recursive bool, symlinkMode SymlinkMode, check func() bool) (os.FileInfo, []localPlanItem, error) {
	info, err := os.Lstat(localPath)
	if err != nil {
		return nil, nil, err
	}
	scanPath := filepath.Clean(localPath)
	if target, isLink, linkErr := ReadLocalLink(localPath, info); isLink {
		switch symlinkMode {
		case SymlinkSkip:
			return info, []localPlanItem{{local: scanPath, relative: ".", info: info, skipped: true}}, nil
		case SymlinkFollow:
			resolved, targetInfo, resolveErr := resolveLocalTarget(scanPath)
			if resolveErr != nil {
				return nil, nil, resolveErr
			}
			scanPath = resolved
			info = targetInfo
		default: // SymlinkPreserve
			if linkErr != nil {
				return nil, nil, linkErr
			}
			remoteTarget, targetErr := remoteLinkTargetFromLocal(scanPath, scanPath, target, info)
			if targetErr != nil {
				return nil, nil, targetErr
			}
			return info, []localPlanItem{{local: scanPath, relative: ".", info: info, link: remoteTarget}}, nil
		}
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("sftp: unsupported local file type: %s", localPath)
		}
		return info, []localPlanItem{{local: scanPath, relative: ".", info: info}}, nil
	}
	if !recursive {
		return nil, nil, fmt.Errorf("sftp: directory upload requires recursive mode")
	}
	var plan []localPlanItem
	items := 1 // root counts as the first item, matching WalkDir
	var walk func(dir, relPrefix string, depth int, ancestors []string) error
	walk = func(dir, relPrefix string, depth int, ancestors []string) error {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return readErr
		}
		slices.SortFunc(entries, func(a, b os.DirEntry) int {
			return strings.Compare(a.Name(), b.Name())
		})
		for _, entry := range entries {
			if check != nil && !check() {
				return ErrCanceled
			}
			items++
			if items > maxTransferItems {
				return fmt.Errorf("sftp: directory exceeds %d transfer items", maxTransferItems)
			}
			if depth > maxTransferDepth {
				return fmt.Errorf("sftp: directory exceeds transfer depth %d", maxTransferDepth)
			}
			current := filepath.Join(dir, entry.Name())
			relative := entry.Name()
			if relPrefix != "" {
				relative = relPrefix + "/" + entry.Name()
			}
			entryInfo, infoErr := entry.Info()
			if infoErr != nil {
				return infoErr
			}
			if target, isLink, linkErr := ReadLocalLink(current, entryInfo); isLink {
				switch symlinkMode {
				case SymlinkSkip:
					plan = append(plan, localPlanItem{
						local:    current,
						relative: relative,
						info:     entryInfo,
						skipped:  true,
					})
				case SymlinkFollow:
					resolved, targetInfo, resolveErr := resolveLocalTarget(current)
					if resolveErr != nil {
						if isLocalBrokenLinkError(resolveErr) || errors.Is(resolveErr, ErrSymlinkLoop) {
							reason := ErrSymlinkBroken.Error()
							if errors.Is(resolveErr, ErrSymlinkLoop) {
								reason = ErrSymlinkLoop.Error()
							}
							plan = append(plan, localPlanItem{
								local:      current,
								relative:   relative,
								info:       entryInfo,
								skipped:    true,
								skipReason: reason,
							})
							continue
						}
						return resolveErr
					}
					if targetInfo.IsDir() {
						if isLocalCycleTarget(ancestors, resolved) {
							plan = append(plan, localPlanItem{
								local:      current,
								relative:   relative,
								info:       entryInfo,
								skipped:    true,
								skipReason: ErrSymlinkLoop.Error(),
							})
							continue
						}
						plan = append(plan, localPlanItem{
							local:     resolved,
							relative:  relative,
							info:      targetInfo,
							directory: true,
						})
						if err := walk(resolved, relative, depth+1, append(slices.Clone(ancestors), resolved)); err != nil {
							return err
						}
						continue
					}
					if !targetInfo.Mode().IsRegular() {
						plan = append(plan, localPlanItem{
							local:    current,
							relative: relative,
							info:     entryInfo,
							skipped:  true,
						})
						continue
					}
					plan = append(plan, localPlanItem{
						local:    resolved,
						relative: relative,
						info:     targetInfo,
					})
				default: // SymlinkPreserve
					if linkErr != nil {
						return linkErr
					}
					remoteTarget, targetErr := remoteLinkTargetFromLocal(scanPath, current, target, entryInfo)
					if targetErr != nil {
						return targetErr
					}
					plan = append(plan, localPlanItem{
						local:    current,
						relative: relative,
						info:     entryInfo,
						link:     remoteTarget,
					})
				}
				continue
			}
			if !entryInfo.IsDir() && !entryInfo.Mode().IsRegular() {
				return fmt.Errorf("sftp: unsupported local file type: %s", current)
			}
			plan = append(plan, localPlanItem{local: current, relative: relative, info: entryInfo, directory: entryInfo.IsDir()})
			if entryInfo.IsDir() {
				childCanonical := filepath.Join(ancestors[len(ancestors)-1], entry.Name())
				if err := walk(current, relative, depth+1, append(slices.Clone(ancestors), childCanonical)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(scanPath, "", 1, []string{canonicalLocalPath(scanPath)}); err != nil {
		return nil, nil, err
	}
	return info, plan, nil
}

// planTotals counts the files and bytes a plan moves. Directories, links, and
// skipped entries take no bytes of their own.
func planTotals(plan []localPlanItem) (files int, bytes int64) {
	for _, item := range plan {
		if !item.directory && item.link == "" {
			files++
			if !item.skipped {
				bytes += item.info.Size()
			}
		}
	}
	return files, bytes
}

type uploadStreamOptions struct {
	isolated   bool
	skipped    *UploadSkips // per local file, including zero-length files
	stop       <-chan struct{}
	onBackoff  func()
	largeLease *largeUploadLease
	// sourceModeKnown says the source's permission bits are real Unix bits and
	// may be applied to a newly created destination file. A remote source is
	// always known; a local Windows source is not.
	sourceModeKnown bool
	// releaseSourceOnPause closes the source while the transfer waits, and opens
	// it again from the offset it resumes at. A copy's source is a stream on the
	// server it reads from, and a paused transfer must not keep holding one of
	// the few handles that server allows.
	releaseSourceOnPause bool
	finalInfo            os.FileInfo
	finalExists          bool
	finalKnown           bool
	partialInfo          os.FileInfo
	partialExists        bool
	partialKnown         bool
}

func (worker *Worker) uploadFileWithOptions(client transferRemote, localPath, remotePath string, sourceInfo os.FileInfo, policy ExistingPolicy, generation, transferID uint64, trusted int64, sink progressSink, opts uploadStreamOptions) (written, resumed int64, err error) {
	opts.sourceModeKnown = localPermissionBits()
	return worker.uploadStreamWithOptions(client, func() (io.ReadCloser, error) { return os.Open(localPath) }, sourceInfo, localPath, remotePath, policy, generation, transferID, trusted, sink, opts)
}

func (worker *Worker) uploadStream(client transferRemote, openSource func() (io.ReadCloser, error), sourceInfo os.FileInfo, sourceIdentity, remotePath string, policy ExistingPolicy, generation, transferID uint64, trusted int64, sink progressSink) (written, resumed int64, err error) {
	return worker.uploadStreamWithOptions(client, openSource, sourceInfo, sourceIdentity, remotePath, policy, generation, transferID, trusted, sink,
		uploadStreamOptions{sourceModeKnown: true, releaseSourceOnPause: true})
}

// uploadStreamWithOptions writes sourceInfo's content into remotePath through a
// staged partial file, as uploadFile does for a local file. openSource runs
// once the destination rules are settled, so a conflict costs no read; a remote
// copy passes the source server's file handle here.
func (worker *Worker) uploadStreamWithOptions(client transferRemote, openSource func() (io.ReadCloser, error), sourceInfo os.FileInfo, sourceIdentity, remotePath string, policy ExistingPolicy, generation, transferID uint64, trusted int64, sink progressSink, opts uploadStreamOptions) (written, resumed int64, err error) {
	finalInfo, finalExists := opts.finalInfo, opts.finalExists
	if !opts.finalKnown {
		finalInfo, finalExists, err = remoteLstat(client, remotePath)
		if err != nil {
			return 0, 0, err
		}
	}
	if finalExists {
		if finalInfo.Mode()&os.ModeSymlink != 0 {
			return 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
		}
		if finalInfo.IsDir() {
			return 0, 0, &ConflictError{Path: remotePath}
		}
		if policy == ExistingFail {
			return 0, 0, &ConflictError{Path: remotePath, source: sourceInfo, destination: finalInfo}
		}
		if policy == ExistingSkip {
			if opts.skipped != nil {
				*opts.skipped = UploadSkips{Files: 1, Bytes: sourceInfo.Size()}
				return sourceInfo.Size(), 0, nil
			}
			// Already there: counted as done, not copied.
			sink.addResumed(sourceInfo.Size())
			return sourceInfo.Size(), sourceInfo.Size(), nil
		}
	}
	// A file the destination already had keeps its permissions; only a file
	// this transfer creates takes the source's. Overwriting a deployed file
	// must not silently widen or narrow what its owner gave it. A local source
	// without Unix permission bits leaves the server's default alone.
	finalMode := sourceInfo.Mode()
	if finalExists {
		finalMode = finalInfo.Mode()
	}
	setMode := finalExists || opts.sourceModeKnown
	partial := remotePartialPath(remotePath, sourceIdentity)
	partialInfo, partialExists := opts.partialInfo, opts.partialExists
	if opts.isolated {
		partial = path.Join(path.Dir(remotePath), transferPartialName(path.Base(remotePath)+"."+rand.Text(), false))
		partialExists = false
	} else if !opts.partialKnown {
		partialInfo, partialExists, err = remoteLstat(client, partial)
		if err != nil {
			return 0, 0, err
		}
	}
	if partialExists && (partialInfo.IsDir() || partialInfo.Mode()&os.ModeSymlink != 0) {
		return 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, partial)
	}
	// Only a resume keeps what a partial already holds. Every other upload
	// starts from an empty file, which O_TRUNC gives in the open request itself
	// instead of a separate truncate round trip per file. The partial is opened
	// write-only, as OpenSSH's sftp opens a put, unless a resume must read its
	// prefix back to compare it with the source: audit gateways in front of a
	// host can refuse a read-write open with a bare SSH_FX_FAILURE.
	resuming := policy == ExistingResume && partialExists
	flags := os.O_WRONLY | os.O_CREATE
	if opts.isolated {
		flags |= os.O_EXCL
	} else if !resuming {
		flags |= os.O_TRUNC
	} else if trusted <= 0 || trusted > partialInfo.Size() {
		flags = os.O_RDWR | os.O_CREATE
	}
	destination, releaseHandle, err := worker.openRemoteTransferFile(client, partial, flags, opts.stop, generation, transferID, opts.onBackoff)
	if err != nil {
		return 0, 0, nameFailedRequest("open", err)
	}
	defer func() {
		if releaseHandle != nil {
			releaseHandle(false)
		}
	}()
	// The source is opened once the destination's handle is held: waiting for a
	// place to write never holds a read stream, which is the next scarce thing on
	// a server that allows only a few. It is still after the conflict rules, so a
	// conflict costs no read.
	source, err := openSource()
	if err != nil {
		// Nothing will be read, so the destination's handle goes back before the
		// error does. A partial this upload emptied is not worth a resume, and an
		// isolated upload's name is one no resume would ever find.
		closeErr := destination.Close()
		releaseHandle(closeErr == nil)
		releaseHandle = nil
		destination = nil
		if opts.isolated || !resuming {
			worker.removeRemotePartial(client, generation, partial)
		}
		return 0, 0, nameFailedRequest("open", err)
	}
	// A paused transfer closes the source and opens it again on resume, so this
	// closes whichever one is live when the copy ends.
	defer func() {
		if source != nil {
			err = errors.Join(err, source.Close())
		}
	}()
	closed := false
	// A partial file is only worth keeping for a resume. One the user gave up
	// on, and that they did not ask to continue, is removed; one a failure or a
	// lost connection left behind stays, as does every partial under
	// ExistingResume, however the transfer ended.
	discard := false
	defer func() {
		// An abandoned upload has requests in flight on the handle, and closing
		// it would wait for them; it goes with the connection. The same is true
		// when a finalization request timed out: the goroutine inside it still
		// owns the handle until the discarded subsystem releases it.
		if errors.Is(err, errUploadAbandoned) {
			// The handle goes with the connection, but the place it holds in the
			// container goes back now: a stream nobody can end must not keep every
			// later open of that container waiting.
			if holder, ok := destination.(openPlaceHolder); ok {
				holder.releaseOpenPlace()
			}
			err = ErrCanceled
			return
		}
		if destination == nil || closed || errors.Is(err, ErrUploadFinalizeTimeout) {
			if discard {
				worker.removeRemotePartial(client, generation, partial)
			}
			return
		}
		cleanup := func() error {
			closeErr := destination.Close()
			if releaseHandle != nil {
				releaseHandle(closeErr == nil)
			}
			if discard {
				worker.removeRemotePartial(client, generation, partial)
			}
			return closeErr
		}
		if errors.Is(err, ErrCanceled) {
			// No write was in flight when the upload stopped, so it was not
			// abandoned, but the link may be the very thing that stalled: closing
			// the handle and removing the partial are requests it never answers.
			err = errors.Join(err, worker.settleCanceled(generation, transferID, cleanup))
			return
		}
		err = errors.Join(err, cleanup())
	}()
	if resuming {
		if partialInfo.Size() > sourceInfo.Size() {
			return 0, 0, fmt.Errorf("%w: %s", ErrResumeMismatch, partial)
		}
		resumed = partialInfo.Size()
		if trusted <= 0 || trusted > partialInfo.Size() {
			// Nothing proves the partial continues this source: read it back
			// and compare it with the source before going on from its end.
			if verifyErr := worker.verifyPrefix(source, destination, partialInfo.Size(), generation, transferID); verifyErr != nil {
				return 0, 0, resumeVerifyFailure(partial, verifyErr)
			}
			// The comparison read the destination through a second stream. A
			// container lends only a few, so the stream goes back now instead of
			// staying held for the rest of the upload.
			if reader, ok := destination.(prefixReader); ok {
				reader.releasePrefixReader()
			}
		} else {
			// The first trusted bytes were written and acknowledged by an
			// earlier attempt of this very upload, so they are a prefix of the
			// source already on the server. Reading them back would mean
			// downloading the whole prefix again; instead drop anything past
			// them and start the copy at trusted.
			if partialInfo.Size() > trusted {
				if err := destination.Truncate(trusted); err != nil {
					return 0, 0, err
				}
			}
			// The copy starts at trusted on both sides. A source that cannot
			// seek would be sent from its start while the writes land at
			// trusted, corrupting the result, so it must not reach here.
			sourceSeek, ok := source.(io.Seeker)
			if !ok {
				return 0, 0, fmt.Errorf("sftp: resume requires a seekable source: %s", remotePath)
			}
			if _, err := sourceSeek.Seek(trusted, io.SeekStart); err != nil {
				return 0, 0, err
			}
			if _, err := destination.Seek(trusted, io.SeekStart); err != nil {
				return 0, 0, err
			}
			resumed = trusted
		}
	} else {
		// The open above truncated the partial, so the copy starts at its start.
		if _, err := destination.Seek(0, io.SeekStart); err != nil {
			return 0, 0, err
		}
	}
	sink.addResumed(resumed)
	sourceSeek, canReopen := source.(io.Seeker)
	stopOnPause := transferID != 0 && canReopen
	offset := resumed
	for {
		var newBytes int64
		newBytes, err = worker.uploadCopyToPausable(destination, source, generation, transferID, offset, sink, stopOnPause)
		offset += newBytes
		written = offset
		if err == nil {
			break
		}
		if !errors.Is(err, errTransferPaused) {
			err = nameFailedRequest("write", err)
			if errors.Is(err, errUploadAbandoned) {
				return written, resumed, err
			}
			if policy != ExistingResume && worker.canceledByUser(transferID) {
				discard = true
			} else {
				// Writes after the one that failed may have landed, leaving
				// zero-filled gaps that the next resume could not verify. Keep only
				// the bytes that are known to be there.
				_ = destination.Truncate(written)
			}
			return written, resumed, err
		}
		// Pause: trim any unconfirmed writes past offset, close the remote
		// handle, and release both handleBudget and largeUploadBudget slots so
		// other transfers can make progress without exceeding server limits. The
		// source goes the same way: while the transfer waits on the user it must
		// not hold a stream the server it reads from counts, or the transfers
		// still running there can run out of handles waiting for it.
		if opts.releaseSourceOnPause {
			closing := source
			source = nil
			if sourceErr := closing.Close(); sourceErr != nil {
				return written, resumed, nameFailedRequest("close", sourceErr)
			}
		}
		if truncErr := destination.Truncate(offset); truncErr != nil {
			return written, resumed, nameFailedRequest("truncate", truncErr)
		}
		closeErr := destination.Close()
		destination = nil
		closed = true
		releaseHandle(closeErr == nil)
		releaseHandle = nil
		if closeErr != nil {
			return written, resumed, nameFailedRequest("close", closeErr)
		}
		opts.largeLease.yield()

		if !worker.holdWhilePaused(generation, transferID) {
			if policy != ExistingResume && worker.canceledByUser(transferID) {
				discard = true
			}
			return written, resumed, ErrCanceled
		}
		if opts.largeLease != nil && !opts.largeLease.reacquire() {
			if policy != ExistingResume && worker.canceledByUser(transferID) {
				discard = true
			}
			return written, resumed, ErrCanceled
		}
		// The source paused with the transfer; it is opened again once the
		// destination holds its place, so waiting for one never needs the other.
		reopenInfo, reopenExists, statErr := remoteLstat(client, partial)
		if statErr != nil {
			return written, resumed, statErr
		}
		if !reopenExists || reopenInfo.IsDir() || reopenInfo.Mode()&os.ModeSymlink != 0 || reopenInfo.Size() < offset {
			return written, resumed, fmt.Errorf("%w: %s", ErrResumeMismatch, partial)
		}
		destination, releaseHandle, err = worker.openRemoteTransferFile(client, partial, os.O_WRONLY|os.O_CREATE, opts.stop, generation, transferID, opts.onBackoff)
		if err != nil {
			return written, resumed, nameFailedRequest("open", err)
		}
		closed = false
		if reopenInfo.Size() > offset {
			if truncErr := destination.Truncate(offset); truncErr != nil {
				return written, resumed, nameFailedRequest("truncate", truncErr)
			}
		}
		// The source comes back after the destination's handle is held: the
		// handle budget is waited for without a source stream in hand, and the
		// source stream is taken once the place to write it to is settled.
		if source == nil {
			source, err = openSource()
			if err != nil {
				return written, resumed, nameFailedRequest("open", err)
			}
			seeker, ok := source.(io.Seeker)
			if !ok {
				return written, resumed, fmt.Errorf("sftp: resume requires a seekable source: %s", remotePath)
			}
			sourceSeek = seeker
		}
		if pos, seekErr := sourceSeek.Seek(offset, io.SeekStart); seekErr != nil || pos != offset {
			if seekErr == nil {
				seekErr = fmt.Errorf("sftp: failed to seek source to %d", offset)
			}
			return written, resumed, seekErr
		}
		if pos, seekErr := destination.Seek(offset, io.SeekStart); seekErr != nil || pos != offset {
			if seekErr == nil {
				seekErr = fmt.Errorf("sftp: failed to seek partial to %d", offset)
			}
			return written, resumed, seekErr
		}
	}
	var finalizeTimer *time.Timer
	defer func() {
		if finalizeTimer != nil {
			finalizeTimer.Stop()
		}
	}()
	// The upload commits with close and rename; it does not ask the server to
	// fsync. OpenSSH's sftp does not fsync a put either, and fsync@openssh.com
	// is an optional extension a gateway can advertise without ever answering:
	// pkg/sftp waits for that reply with no way to cancel only that request, so
	// asking for it turns a completed upload into a finalization timeout whose
	// only escape is discarding the whole subsystem.
	if err := worker.finalizeUploadTimer(&finalizeTimer, generation, transferID, "close", destination.Close); err != nil {
		return written, resumed, err
	}
	closed = true
	releaseHandle(true)
	// The bytes are already on the server. Carrying the final permissions and
	// modification time over is best-effort, and sending both SETSTAT packets
	// together overlaps their network round trip into one flight unless serial
	// mode is latched for a bastion that rejects concurrent requests.
	timer, keepTimes := client.(remoteChtimes)
	keepTimes = keepTimes && worker.preserveTimes()
	// The time the partial was asked to carry, when it was asked at all: the
	// final name must show it once a replacement is confirmed from the directory.
	var committedTime time.Time
	if keepTimes {
		committedTime = sourceInfo.ModTime()
	}
	if keepTimes && !worker.isSerial(generation) {
		if err := worker.finalizeUploadTimer(&finalizeTimer, generation, transferID, "chmod", func() error {
			timesDone := make(chan struct{})
			go func() {
				_ = timer.Chtimes(partial, sourceInfo.ModTime(), sourceInfo.ModTime())
				close(timesDone)
			}()
			var chmodErr error
			if setMode {
				chmodErr = client.Chmod(partial, finalMode.Perm())
			}
			<-timesDone
			return chmodErr
		}); errors.Is(err, ErrUploadFinalizeTimeout) {
			return written, resumed, err
		}
	} else {
		if err := worker.finalizeUploadTimer(&finalizeTimer, generation, transferID, "chmod", func() error {
			if !setMode {
				return nil
			}
			return client.Chmod(partial, finalMode.Perm())
		}); errors.Is(err, ErrUploadFinalizeTimeout) {
			return written, resumed, err
		}
		if keepTimes {
			if err := worker.finalizeUploadTimer(&finalizeTimer, generation, transferID, "times", func() error {
				return timer.Chtimes(partial, sourceInfo.ModTime(), sourceInfo.ModTime())
			}); errors.Is(err, ErrUploadFinalizeTimeout) {
				return written, resumed, err
			}
		}
	}
	if err := worker.commitUpload(&finalizeTimer, client, generation, transferID, partial, remotePath, finalExists, commitProof{size: written, modTime: committedTime}); err != nil {
		return written, resumed, err
	}
	return written, resumed, nil
}

// plannedFileInfo is the metadata a remote copy's plan carries for one source
// file, in the shape uploadStream asks for.
type plannedFileInfo struct {
	name    string
	size    int64
	mode    os.FileMode
	modTime time.Time
}

func (info plannedFileInfo) Name() string       { return info.name }
func (info plannedFileInfo) Size() int64        { return info.size }
func (info plannedFileInfo) Mode() os.FileMode  { return info.mode }
func (info plannedFileInfo) ModTime() time.Time { return info.modTime }
func (info plannedFileInfo) IsDir() bool        { return info.mode.IsDir() }
func (info plannedFileInfo) Sys() any           { return nil }

// closeOnce keeps a remote copy's source from being closed twice: a cancel and
// the transfer's own cleanup both end it.
type closeOnce struct{ close func() error }

func (source closeOnce) Close() error { return source.close() }

// remoteCopy reads each source from the source server's subsystem and writes it
// into the destination folder of this worker's server. The source is opened
// once per attempt; a cancel closes it so a read waiting on the network ends.
func (worker *Worker) remoteCopy(destination Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	client, ok := destination.(transferRemote)
	if !ok || IsSCP(destination) {
		return 0, 0, 0, fmt.Errorf("sftp: server-to-server copy requires SFTP on both servers")
	}
	if next.copySource == nil || len(next.copySources) == 0 || next.destination == "" {
		return 0, 0, 0, fmt.Errorf("sftp: server-to-server copy requires a source and a destination")
	}
	source, err := next.copySource()
	if err != nil {
		return 0, 0, 0, err
	}
	tracked := closeOnce{close: sync.OnceValue(source.Close)}
	if !worker.holdSource(next.id, tracked) {
		_ = tracked.Close()
		return 0, 0, 0, ErrCanceled
	}
	defer func() {
		worker.releaseSource(next.id)
		err = errors.Join(err, tracked.Close())
	}()
	remoteSource, ok := source.(transferRemote)
	if !ok || IsSCP(source) {
		return 0, 0, 0, fmt.Errorf("sftp: server-to-server copy requires SFTP on both servers")
	}
	type copyPlan struct {
		root  string
		items []remotePlanItem
	}
	plans := make([]copyPlan, 0, len(next.copySources))
	hasFolder := false
	var totalBytes int64
	var totalFiles, totalItems int
	for _, root := range next.copySources {
		items, size, err := worker.scanRemote(remoteSource, root, next.recursive, generation, next.id, false)
		if err != nil {
			return 0, 0, 0, err
		}
		totalItems += len(items)
		hasFolder = hasFolder || items[0].directory
		if totalItems > maxTransferItems {
			return 0, 0, 0, fmt.Errorf("sftp: transfer exceeds %d items", maxTransferItems)
		}
		totalBytes += size
		plans = append(plans, copyPlan{root: root, items: items})
	}
	for _, plan := range plans {
		for _, item := range plan.items {
			if (!item.directory && item.link == "") || (!hasFolder && item.link != "") {
				totalFiles++
			}
		}
	}
	worker.setTotals(next.id, totalFiles, totalBytes)
	var details *TransferFiles
	var dirModes []directoryMode
	if hasFolder {
		paths := make([]string, 0, totalFiles)
		for _, plan := range plans {
			var prefix string
			if len(plans) > 1 {
				prefix = path.Base(plan.root)
			}
			paths = worker.appendRemoteFilePaths(paths, plan.items, prefix)
		}
		details = worker.beginTransferFiles(next.id, paths)
	}
	for _, plan := range plans {
		// A name a server made up must not move the target out of the folder
		// the user chose.
		name := path.Base(plan.root)
		if !safeRemoteName(name) {
			return files, bytes, resumed, fmt.Errorf("%w: %q", ErrPathTraversal, name)
		}
		target := path.Join(next.destination, name)
		if plan.items[0].directory {
			existing, info, err := ensureRemoteRoot(client, target, next.policy)
			if err != nil {
				return files, bytes, resumed, err
			}
			mode := plan.items[0].mode
			if existing {
				mode = info.Mode()
			}
			dirModes = append(dirModes, directoryMode{path: target, mode: mode})
		}
		for _, item := range plan.items {
			if !worker.holdWhilePaused(generation, next.id) {
				return files, bytes, resumed, ErrCanceled
			}
			if item.skipped {
				if details != nil {
					details.skipWithReason(files, item.skipReason)
					worker.changed()
				}
				if skipped != nil {
					skipped.Files++
				}
				files++
				worker.setProgress(next.id, files, bytes, resumed)
				continue
			}
			targetPath, err := joinRemoteWithin(target, item.relative)
			if err != nil {
				return files, bytes, resumed, err
			}
			if item.directory {
				if item.relative != "." {
					existing, info, err := ensureRemoteDirectory(client, targetPath)
					if err != nil {
						return files, bytes, resumed, err
					}
					mode := item.mode
					if existing {
						mode = info.Mode()
					}
					dirModes = append(dirModes, directoryMode{path: targetPath, mode: mode})
				}
				continue
			}
			if item.link != "" {
				linkPolicy := next.policy
				if linkPolicy == ExistingKeepBoth {
					candidate, candidateErr := nextRemoteFreeName(client, targetPath)
					if candidateErr != nil {
						return files, bytes, resumed, candidateErr
					}
					targetPath = candidate
					linkPolicy = ExistingFail
				}
				if err := putRemoteLink(client, targetPath, item.link, linkPolicy); err != nil {
					return files, bytes, resumed, err
				}
				if !hasFolder {
					files++
					worker.setProgress(next.id, files, bytes, resumed)
				}
				continue
			}
			sourcePath := item.remote
			open := func() (io.ReadCloser, error) {
				return remoteSource.OpenTransferFile(sourcePath, os.O_RDONLY)
			}
			info := plannedFileInfo{name: path.Base(sourcePath), size: item.size, mode: item.mode, modTime: item.modTime}
			bytesBefore, resumedBefore := bytes, resumed
			sink := newFileSink(worker, next.id, files, bytes)
			if details != nil {
				details.start(files)
				worker.changed()
			}
			uploadPath := targetPath
			uploadPolicy := next.policy
			if uploadPolicy == ExistingKeepBoth {
				candidate, candidateErr := nextRemoteFreeName(client, uploadPath)
				if candidateErr != nil {
					return files, bytes, resumed, candidateErr
				}
				uploadPath = candidate
				uploadPolicy = ExistingFail
			}
			written, continued, copyErr := worker.uploadStream(client, open, info, sourcePath, uploadPath, uploadPolicy, generation, next.id, 0, sink)
			copyErr = worker.retryOverlapped(generation, next.id, copyErr, func() {
				worker.setProgress(next.id, files, bytesBefore, resumedBefore)
			}, func() error {
				retrySink := newFileSink(worker, next.id, files, bytesBefore)
				written, continued, copyErr = worker.uploadStream(client, open, info, sourcePath, uploadPath, uploadPolicy, generation, next.id, 0, retrySink)
				return copyErr
			})
			bytes += written
			resumed += continued
			if details != nil {
				copyErr = worker.finishTransferFile(generation, next.id, details, files, copyErr)
			} else if copyErr != nil && worker.canceledByUser(next.id) {
				copyErr = ErrCanceled
			}
			if copyErr != nil {
				return files, bytes, resumed, copyErr
			}
			files++
			worker.setProgress(next.id, files, bytes, resumed)
		}
	}
	if worker.stopped(generation, next.id) {
		return files, bytes, resumed, ErrCanceled
	}
	// The copy is complete, so every folder it made can take the source mode
	// now, deepest first, without closing itself off to its own contents.
	return files, bytes, resumed, worker.applyRemoteDirectoryModes(client, generation, next.id, dirModes)
}

// holdSource puts a remote copy's live source where a cancel can close it. It
// reports false when the transfer was already given up, so no read starts.
func (worker *Worker) holdSource(id uint64, source io.Closer) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	record := worker.transferLocked(id)
	if record == nil || record.settled || record.snapshot.State == TransferCanceled || worker.closedLocked() {
		return false
	}
	record.source = source
	return true
}

// releaseSource forgets the source of a remote copy that is finishing itself.
func (worker *Worker) releaseSource(id uint64) {
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.source = nil
	}
	worker.mu.Unlock()
}

// takeSourceLocked removes and returns the live source of transfer id. The
// caller closes it outside the lock.
func (worker *Worker) takeSourceLocked(id uint64) io.Closer {
	record := worker.transferLocked(id)
	if record == nil {
		return nil
	}
	source := record.source
	record.source = nil
	return source
}

// settleCanceled runs the requests that tidy up after a canceled transfer, and
// gives them cancelGrace to answer. The user has already given up, so a link that
// does not answer must not hold the transfer: when the upload is the only user of
// the subsystem it is discarded, which is what ends a request that cannot return,
// and the cleanup is left to finish or fail with the connection.
func (worker *Worker) settleCanceled(generation, transferID uint64, action func() error) error {
	done := make(chan error, 1)
	go func() { done <- action() }()
	timer := time.NewTimer(worker.cancelGrace)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		worker.interruptIfAlone(generation, transferID)
		return nil
	}
}

// finalizeUpload bounds one request of the upload commit. pkg/sftp waits for a
// reply without a deadline, so an extension the server silently ignores would
// otherwise keep the copy at "finishing" for the life of the connection. When
// the upload is the only user of the subsystem it is discarded so the blocked
// request can end; a shared subsystem is left to the other transfers.
func (worker *Worker) finalizeUpload(generation, transferID uint64, stage string, action func() error) error {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	return worker.finalizeUploadTimer(&timer, generation, transferID, stage, action)
}

// nameFailedRequest prefixes a server status with the upload request it
// answered. A gateway's generic SSH_FX_FAILURE carries no hint of which step
// it refused, and the open, the writes and the commit fail for different
// reasons. Local and cancellation errors already say what happened.
func nameFailedRequest(stage string, err error) error {
	var status *sftp.StatusError
	if !errors.As(err, &status) {
		return err
	}
	return fmt.Errorf("sftp %s: %w", stage, err)
}

func (worker *Worker) finalizeWindow() time.Duration {
	timeout := worker.finalizeTimeout
	if timeout <= 0 {
		timeout = uploadFinalizeTimeout
	}
	return timeout
}

// armFinalizeTimer restarts the shared finalize deadline for one stage.
func armFinalizeTimer(shared **time.Timer, timeout time.Duration) *time.Timer {
	timer := *shared
	if timer == nil {
		timer = time.NewTimer(timeout)
		*shared = timer
		return timer
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(timeout)
	return timer
}

func (worker *Worker) finalizeUploadTimer(shared **time.Timer, generation, transferID uint64, stage string, action func() error) error {
	timeout := worker.finalizeWindow()
	done := make(chan error, 1)
	go func() { done <- action() }()
	select {
	case err := <-done:
		if err != nil {
			// Name the request that failed: a gateway's generic failure status
			// otherwise cannot be told apart between close, rename and the rest.
			return fmt.Errorf("sftp %s: %w", stage, err)
		}
		return nil
	case <-armFinalizeTimer(shared, timeout).C:
		worker.interruptIfAlone(generation, transferID)
		return fmt.Errorf("%w: %s did not answer within %s", ErrUploadFinalizeTimeout, stage, timeout)
	}
}

// commitUpload renames the finished partial onto its final name, the one
// finalize step decided on evidence rather than on the clock alone. A gateway
// can execute the rename and lose or hold back the reply; the bytes are then
// on the server under the final name while a bare deadline would record the
// upload as failed. When the request misses its deadline the upload waits one
// short grace for the late reply, then asks the directory itself. A rename
// answered with "no such file" is asked the same question before it is
// believed: a gateway that replays a rename whose reply it lost gets that
// error for the copy the first execution already moved onto the final name,
// and hands it back as the answer. Only a commit that cannot be proven is a
// failure: the final name must hold a regular file of exactly the uploaded
// size, the partial must be gone, and a replacement must carry the time
// preserved onto the partial. The rename is the only step that removes the
// partial, so a rename that never ran leaves it behind and cannot be mistaken
// for one that did, while a replacement whose final name still looks exactly
// as before is still proven by the consumed partial.
func (worker *Worker) commitUpload(shared **time.Timer, client transferRemote, generation, transferID uint64, partial, final string, finalExists bool, proof commitProof) error {
	timeout := worker.finalizeWindow()
	confirm := func() bool {
		grace := worker.commitGrace
		if grace <= 0 {
			grace = uploadCommitGrace
		}
		return worker.confirmRemoteCommit(client, partial, final, finalExists, proof, grace)
	}
	done := make(chan error, 1)
	go func() { done <- commitRemote(client, partial, final, finalExists) }()
	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		if errors.Is(err, os.ErrNotExist) && confirm() {
			return nil
		}
		return fmt.Errorf("sftp rename: %w", err)
	case <-armFinalizeTimer(shared, timeout).C:
	}
	// The deadline passed with the commit still unanswered. A late reply is
	// the cheapest proof, so wait for it briefly before querying the server.
	grace := worker.commitGrace
	if grace <= 0 {
		grace = uploadCommitGrace
	}
	select {
	case late := <-done:
		if late == nil {
			return nil
		}
		if errors.Is(late, os.ErrNotExist) && confirm() {
			// The replayed rename's "no such file" says the copy is gone
			// because the commit already consumed it, not that it never ran.
			return nil
		}
		// Any other refusal means nothing was committed and the subsystem
		// is healthy, exactly as for any answered error.
		return fmt.Errorf("sftp rename: %w", late)
	case <-time.After(grace):
	}
	if confirm() {
		// The commit landed even though its reply did not. The request that
		// is still unanswered keeps waiting on the subsystem like any other
		// orphaned response and ends with it; the connection itself answered
		// the confirmation and stays in use.
		return nil
	}
	worker.interruptIfAlone(generation, transferID)
	return fmt.Errorf("%w: rename did not answer within %s and the commit could not be confirmed", ErrUploadFinalizeTimeout, timeout)
}

// commitProof is what a committed upload must look like under its final name.
type commitProof struct {
	size int64
	// modTime is the modification time the partial was given before the
	// rename; zero when none was set.
	modTime time.Time
}

// confirmRemoteCommit checks the directory for the outcome of a commit whose
// reply was lost: the final name must hold a regular file of exactly the
// uploaded size, a replacement must carry the time preserved onto the
// partial, and the partial must be gone. The partial is the decisive
// witness: only the rename under test consumes it, so its absence proves the
// commit ran even when the final name cannot be told apart from what it held
// before — replacing an identical file with its time preserved leaves exactly
// that ambiguity, and rejecting it would report an upload that did commit as
// failed. Each query is bounded; a subsystem that stopped answering never
// confirms a commit.
func (worker *Worker) confirmRemoteCommit(client transferRemote, partial, final string, finalExists bool, proof commitProof, window time.Duration) bool {
	query := func(action func() error) bool {
		done := make(chan error, 1)
		go func() { done <- action() }()
		select {
		case err := <-done:
			return err == nil
		case <-time.After(window):
			return false
		}
	}
	var info os.FileInfo
	var exists bool
	if !query(func() error {
		var err error
		info, exists, err = remoteLstat(client, final)
		return err
	}) {
		return false
	}
	if !exists || !info.Mode().IsRegular() || info.Size() != proof.size {
		return false
	}
	var partialExists bool
	if !query(func() error {
		var err error
		_, partialExists, err = remoteLstat(client, partial)
		return err
	}) {
		return false
	}
	if partialExists {
		// The rename never consumed it, so nothing was committed no matter
		// what the final name shows.
		return false
	}
	if finalExists && !proof.modTime.IsZero() && info.ModTime().Unix() != proof.modTime.Unix() {
		// The consumed partial says the commit ran, yet the final file does
		// not carry the time it was given; someone else wrote that name
		// afterwards and the upload cannot vouch for its content. SFTP v3
		// times have one-second resolution.
		return false
	}
	return true
}

func (worker *Worker) setSkipped(id uint64, skipped UploadSkips) {
	if id == 0 {
		return
	}
	worker.mu.Lock()
	if record := worker.transferLocked(id); record != nil {
		record.snapshot.Skipped = skipped
	}
	worker.mu.Unlock()
}

func (worker *Worker) download(client Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes, resumed int64, err error) {
	if next.sink != nil {
		defer func() {
			if next.sinkDone != nil {
				next.sinkDone(err)
			}
		}()
		if next.remote == "" {
			return 0, 0, 0, fmt.Errorf("sftp: download requires a remote path")
		}
		if next.zip {
			return worker.downloadZip(client, next, generation, skipped)
		}
		if next.recursive {
			return 0, 0, 0, fmt.Errorf("sftp: a folder has no save destination in the page")
		}
		symlinkMode := worker.getSymlinkMode()
		sourcePath := path.Clean(next.remote)
		var info os.FileInfo
		if linker, hasLstat := client.(remoteLinker); hasLstat {
			linfo, lerr := linker.Lstat(sourcePath)
			if lerr != nil {
				return 0, 0, 0, lerr
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				switch symlinkMode {
				case SymlinkSkip:
					worker.setTotals(next.id, 1, 0)
					if skipped != nil {
						skipped.Files++
						worker.setSkipped(next.id, *skipped)
					}
					worker.setProgress(next.id, 1, 0, 0)
					return 1, 0, 0, nil
				case SymlinkFollow:
					if scanner, ok := client.(remoteScanner); ok {
						resolved, targetInfo, resolveErr := resolveRemoteSymlink(scanner, sourcePath)
						if resolveErr != nil {
							return 0, 0, 0, resolveErr
						}
						sourcePath = resolved
						info = targetInfo
					} else {
						targetInfo, statErr := statRemote(client, sourcePath)
						if statErr != nil {
							return 0, 0, 0, statErr
						}
						if targetInfo.Mode()&os.ModeSymlink != 0 {
							return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, sourcePath)
						}
						info = targetInfo
					}
				default: // SymlinkPreserve
					return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, next.remote)
				}
			} else {
				info = linfo
			}
		} else {
			var statErr error
			info, statErr = statRemote(client, sourcePath)
			if statErr != nil {
				return 0, 0, 0, statErr
			}
		}
		if info.IsDir() {
			return 0, 0, 0, fmt.Errorf("sftp: %s is a folder", next.remote)
		}
		worker.setTotals(next.id, 1, info.Size())
		source, openErr := client.Open(sourcePath)
		if openErr != nil {
			return 0, 0, 0, openErr
		}
		defer source.Close()
		written, copyErr := worker.copy(next.sink, source, generation, next.id, 0, 0, 0)
		if copyErr != nil {
			return 0, written, 0, copyErr
		}
		return 1, written, 0, nil
	}
	if next.remote == "" || next.local == "" {
		return 0, 0, 0, fmt.Errorf("sftp: download requires remote and local paths")
	}
	if next.archiveCommand != nil {
		if _, ok := client.(transferRemote); !ok || IsApproximate(client) {
			return 0, 0, 0, ErrArchivePacking
		}
	}
	if remote, isSCP := client.(*scpRemote); isSCP {
		return worker.scpDownload(remote, next, generation, skipped)
	}
	advanced, ok := client.(transferRemote)
	if !ok {
		if next.recursive || next.policy != ExistingReplace {
			return 0, 0, 0, fmt.Errorf("sftp: safe download is not supported by the remote")
		}
		sourcePath := next.remote
		if linker, hasLstat := client.(remoteLinker); hasLstat {
			linfo, lerr := linker.Lstat(sourcePath)
			if lerr != nil {
				return 0, 0, 0, lerr
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				switch worker.getSymlinkMode() {
				case SymlinkSkip:
					worker.setTotals(next.id, 1, 0)
					if skipped != nil {
						skipped.Files++
					}
					worker.setProgress(next.id, 1, 0, 0)
					return 1, 0, 0, nil
				case SymlinkFollow:
					if scanner, ok := client.(remoteScanner); ok {
						resolved, targetInfo, resolveErr := resolveRemoteSymlink(scanner, sourcePath)
						if resolveErr != nil {
							return 0, 0, 0, resolveErr
						}
						if targetInfo.IsDir() {
							return 0, 0, 0, fmt.Errorf("sftp: directory download requires recursive mode")
						}
						sourcePath = resolved
					} else {
						targetInfo, statErr := statRemote(client, sourcePath)
						if statErr != nil {
							return 0, 0, 0, statErr
						}
						if targetInfo.Mode()&os.ModeSymlink != 0 || targetInfo.IsDir() {
							return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, sourcePath)
						}
					}
				default: // SymlinkPreserve
					links, hasLinks := client.(remoteLinkStore)
					if !hasLinks {
						return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, next.remote)
					}
					target, _, readErr := readRemoteLink(links, sourcePath)
					if readErr != nil {
						return 0, 0, 0, readErr
					}
					worker.setTotals(next.id, 1, 0)
					if err := putLocalLink(next.local, worker.localRelative(target), next.policy); err != nil {
						return 0, 0, 0, err
					}
					worker.setProgress(next.id, 1, 0, 0)
					return 1, 0, 0, nil
				}
			}
		}
		written, fallbackErr := worker.legacyDownload(client, sourcePath, next.local, next.downloadTarget, generation)
		return boolInt(fallbackErr == nil), written, 0, fallbackErr
	}
	plan, totalBytes, err := worker.scanRemote(advanced, next.remote, next.recursive, generation, next.id, true)
	if err != nil {
		return 0, 0, 0, err
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].skipped {
		worker.setTotals(next.id, 1, 0)
		if skipped != nil {
			skipped.Files++
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	if len(plan) == 1 && plan[0].relative == "." && plan[0].link != "" {
		worker.setTotals(next.id, 1, 0)
		if err := putLocalLink(next.local, worker.localRelative(plan[0].link), next.policy); err != nil {
			return 0, 0, 0, err
		}
		worker.setProgress(next.id, 1, 0, 0)
		return 1, 0, 0, nil
	}
	rootIsDirectory := plan[0].directory
	var paths []string
	totalFiles := 1
	if rootIsDirectory {
		paths = worker.appendRemoteFilePaths(nil, plan, "")
		totalFiles = len(paths)
	}
	var staged []string
	if next.archiveCommand != nil && !planMatchesArchive(plan, next.remote) {
		worker.setArchiveStage(next.id, 0)
		next.archiveCommand = nil
	}
	if next.archiveCommand != nil {
		var dir string
		dir, err = os.MkdirTemp(filepath.Dir(next.local), ".motty-download-*")
		if err != nil {
			return 0, 0, 0, err
		}
		defer func() {
			if cleanErr := os.RemoveAll(dir); cleanErr != nil {
				err = errors.Join(err, cleanErr)
			}
		}()
		archive := filepath.Join(dir, "files.tar.gz")
		if err := worker.fetchDownloadArchive(advanced, next, generation, archive, plan[0].followedLink); err != nil {
			return 0, 0, 0, err
		}
		worker.setArchiveStage(next.id, ArchiveExtracting)
		staged, err = unpackDownloadArchive(archive, path.Base(next.remote), plan, func() bool { return worker.holdWhilePaused(generation, next.id) })
		if err != nil {
			return 0, 0, 0, err
		}
		worker.resetTransferProgress(next.id)
	}
	worker.setTotals(next.id, totalFiles, totalBytes)
	var details *TransferFiles
	var dirModes []directoryMode
	if rootIsDirectory {
		details = worker.beginTransferFiles(next.id, paths)
		existing, info, err := ensureLocalRoot(next.local, next.policy)
		if err != nil {
			return 0, 0, 0, err
		}
		mode := plan[0].mode
		if existing {
			mode = info.Mode()
		}
		dirModes = append(dirModes, directoryMode{path: next.local, mode: mode})
	}
	// Restore directory modes deepest first. In particular a merge must not
	// leave an existing directory writable when a later entry conflicts.
	if rootIsDirectory {
		defer func() { applyLocalDirectoryModes(dirModes) }()
	}
	type deferredLocalLink struct {
		localPath string
		relative  string
		target    string
	}
	var deferredLinks []deferredLocalLink
	for index, item := range plan {
		if !worker.holdWhilePaused(generation, next.id) {
			return files, bytes, resumed, ErrCanceled
		}
		if item.skipped {
			if details != nil {
				details.skipWithReason(files, item.skipReason)
				worker.changed()
			}
			if skipped != nil {
				skipped.Files++
			}
			files++
			worker.setProgress(next.id, files, bytes, resumed)
			continue
		}
		localPath := next.local
		if rootIsDirectory && item.relative != "." {
			localPath, err = joinLocalWithin(next.local, worker.localRelative(item.relative))
			if err != nil {
				return files, bytes, resumed, err
			}
		}
		if item.directory {
			existing, info, err := ensureLocalDirectory(localPath, item.mode)
			if err != nil {
				return files, bytes, resumed, err
			}
			if item.relative != "." {
				mode := item.mode
				if existing {
					mode = info.Mode()
				}
				dirModes = append(dirModes, directoryMode{path: localPath, mode: mode})
			}
			continue
		}
		if item.link != "" {
			deferredLinks = append(deferredLinks, deferredLocalLink{
				localPath: localPath,
				relative:  worker.localRelative(item.relative),
				target:    worker.localRelative(item.link),
			})
			continue
		}
		bytesBefore, resumedBefore := bytes, resumed
		if details != nil {
			details.start(files)
			worker.changed()
		}
		var extracted string
		if staged != nil {
			extracted = staged[index]
		}
		written, continued, err := worker.downloadFile(advanced, item, localPath, extracted, next.policy, next.downloadTarget, generation, next.id, files, bytes)
		err = worker.retryOverlapped(generation, next.id, err, func() {
			worker.setProgress(next.id, files, bytesBefore, resumedBefore)
		}, func() error {
			written, continued, err = worker.downloadFile(advanced, item, localPath, extracted, next.policy, next.downloadTarget, generation, next.id, files, bytesBefore)
			return err
		})
		bytes += written
		resumed += continued
		if details != nil {
			err = worker.finishTransferFile(generation, next.id, details, files, err)
		}
		if err != nil {
			return files, bytes, resumed, err
		}
		files++
		worker.setProgress(next.id, files, bytes, resumed)
	}
	// Create local symlinks after directories and files are in place so
	// Windows os.Symlink can detect directory targets within the tree, and
	// before the deferred applyLocalDirectoryModes restores read-only folder
	// modes. Preserve mode is strict: a failure to create a link (including
	// Windows missing symlink privilege) fails the transfer and records the
	// failing link in TransferFiles.
	for _, link := range deferredLinks {
		if !worker.holdWhilePaused(generation, next.id) {
			return files, bytes, resumed, ErrCanceled
		}
		if err := putLocalLink(link.localPath, link.target, next.policy); err != nil {
			if details != nil {
				details.appendFailed(link.relative, err.Error())
				worker.changed()
			}
			return files, bytes, resumed, err
		}
	}
	return files, bytes, resumed, nil
}

type remotePlanItem struct {
	remote    string
	relative  string
	mode      os.FileMode
	modTime   time.Time
	size      int64
	directory bool
	// link is the target text of a symbolic link recreated at the other end
	// when SymlinkPreserve is active.
	link string
	// skipped marks a symbolic link omitted under SymlinkSkip or a broken/cyclic
	// link skipped inside a folder under SymlinkFollow.
	skipped    bool
	skipReason string
	// followedLink is true when the selected root path was a symbolic link
	// resolved to a regular file under SymlinkFollow, so compressed downloads
	// dereference it with tar -h.
	followedLink bool
}

func (worker *Worker) scanRemote(client remoteScanner, remotePath string, recursive bool, generation, transferID uint64, latchSerial bool) ([]remotePlanItem, int64, error) {
	// latchSerial says the server scanned is the one this worker's subsystem is
	// connected to, so its serial latch applies and a failed concurrent scan
	// sets it. A server-to-server copy scans the source over its own client,
	// which says nothing about the latch of this worker's subsystem.
	parallel := remoteScanParallel
	if latchSerial && worker.isSerial(generation) {
		parallel = 1
	}
	// Listing the adb or SCP backends runs a command per directory, so
	// overlapping them multiplies processes instead of hiding latency.
	if IsApproximate(client) {
		parallel = 1
	}
	symlinkMode := worker.getSymlinkMode()
	proceed := func() bool {
		return worker.holdWhilePaused(generation, transferID)
	}
	plan, bytes, err := scanRemoteTree(client, remotePath, recursive, symlinkMode, parallel, proceed)
	if err != nil && parallel > 1 && isConcurrentSFTPFailure(err) && !worker.stopped(generation, transferID) {
		plan, bytes, err = scanRemoteTree(client, remotePath, recursive, symlinkMode, 1, proceed)
		if err == nil && latchSerial {
			worker.latchSerial(generation)
		}
	}
	return plan, bytes, err
}

func scanRemoteTree(client remoteScanner, remotePath string, recursive bool, symlinkMode SymlinkMode, parallel int, proceed func() bool) ([]remotePlanItem, int64, error) {
	if proceed != nil && !proceed() {
		return nil, 0, ErrCanceled
	}
	info, exists, err := remoteLstat(client, remotePath)
	if err != nil {
		return nil, 0, err
	}
	if !exists {
		return nil, 0, os.ErrNotExist
	}
	scanPath := path.Clean(remotePath)
	followedLink := false
	if info.Mode()&os.ModeSymlink != 0 {
		switch symlinkMode {
		case SymlinkSkip:
			return []remotePlanItem{{remote: scanPath, relative: ".", mode: info.Mode(), modTime: info.ModTime(), skipped: true}}, 0, nil
		case SymlinkFollow:
			resolved, targetInfo, resolveErr := resolveRemoteSymlink(client, scanPath)
			if resolveErr != nil {
				return nil, 0, resolveErr
			}
			scanPath = resolved
			info = targetInfo
			followedLink = !info.IsDir()
		default: // SymlinkPreserve
			target, supported, readErr := readRemoteLink(client, scanPath)
			if !supported {
				return nil, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
			}
			if readErr != nil {
				return nil, 0, readErr
			}
			return []remotePlanItem{{remote: scanPath, relative: ".", mode: info.Mode(), modTime: info.ModTime(), link: target}}, 0, nil
		}
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, 0, fmt.Errorf("sftp: unsupported remote file type: %s", remotePath)
		}
		return []remotePlanItem{{remote: scanPath, relative: ".", mode: info.Mode(), modTime: info.ModTime(), size: info.Size(), followedLink: followedLink}}, info.Size(), nil
	}
	if !recursive {
		return nil, 0, fmt.Errorf("sftp: directory download requires recursive mode")
	}
	root := scanPath
	plan := []remotePlanItem{{remote: root, relative: ".", mode: info.Mode(), directory: true}}
	var bytes int64
	type scanDir struct {
		remote    string
		relative  string
		ancestors []string
	}
	rootCanonical := canonicalRemotePath(client, root)
	level := []scanDir{{remote: root, relative: "", ancestors: []string{rootCanonical}}}
	batchSize := max(parallel, 1)
	for depth := 1; len(level) > 0; depth++ {
		if depth > maxTransferDepth {
			return nil, 0, fmt.Errorf("sftp: directory exceeds transfer depth %d", maxTransferDepth)
		}
		var next []scanDir
		for start := 0; start < len(level); start += batchSize {
			if proceed != nil && !proceed() {
				return nil, 0, ErrCanceled
			}
			batch := level[start:min(len(level), start+batchSize)]
			infos := make([][]os.FileInfo, len(batch))
			errs := make([]error, len(batch))
			if len(batch) == 1 {
				infos[0], errs[0] = client.ReadDir(batch[0].remote)
			} else {
				var group sync.WaitGroup
				for index, dir := range batch {
					group.Add(1)
					go func(i int, current string) {
						defer group.Done()
						infos[i], errs[i] = client.ReadDir(current)
					}(index, dir.remote)
				}
				group.Wait()
			}
			for index, dir := range batch {
				if proceed != nil && !proceed() {
					return nil, 0, ErrCanceled
				}
				if errs[index] != nil {
					return nil, 0, errs[index]
				}
				for _, child := range infos[index] {
					if child == nil {
						continue
					}
					name := child.Name()
					if !safeRemoteName(name) {
						return nil, 0, fmt.Errorf("%w: %q", ErrPathTraversal, name)
					}
					childRelative := path.Join(dir.relative, name)
					childRemote, err := joinRemoteWithin(dir.remote, name)
					if err != nil {
						return nil, 0, err
					}
					if child.Mode()&os.ModeSymlink != 0 {
						if proceed != nil && !proceed() {
							return nil, 0, ErrCanceled
						}
						switch symlinkMode {
						case SymlinkSkip:
							plan = append(plan, remotePlanItem{
								remote:   childRemote,
								relative: childRelative,
								mode:     child.Mode(),
								modTime:  child.ModTime(),
								skipped:  true,
							})
						case SymlinkFollow:
							resolved, targetInfo, resolveErr := resolveRemoteSymlink(client, childRemote)
							if resolveErr != nil {
								if isRemoteBrokenLinkError(resolveErr) || errors.Is(resolveErr, ErrSymlinkLoop) {
									reason := ErrSymlinkBroken.Error()
									if errors.Is(resolveErr, ErrSymlinkLoop) {
										reason = ErrSymlinkLoop.Error()
									}
									plan = append(plan, remotePlanItem{
										remote:     childRemote,
										relative:   childRelative,
										mode:       child.Mode(),
										modTime:    child.ModTime(),
										skipped:    true,
										skipReason: reason,
									})
									break
								}
								return nil, 0, resolveErr
							}
							if targetInfo.IsDir() {
								targetCanonical := canonicalRemotePath(client, resolved)
								if isRemoteCycleTarget(dir.ancestors, targetCanonical) {
									plan = append(plan, remotePlanItem{
										remote:     childRemote,
										relative:   childRelative,
										mode:       child.Mode(),
										modTime:    child.ModTime(),
										skipped:    true,
										skipReason: ErrSymlinkLoop.Error(),
									})
									break
								}
								plan = append(plan, remotePlanItem{
									remote:    resolved,
									relative:  childRelative,
									mode:      targetInfo.Mode(),
									modTime:   targetInfo.ModTime(),
									directory: true,
								})
								next = append(next, scanDir{
									remote:    resolved,
									relative:  childRelative,
									ancestors: append(slices.Clone(dir.ancestors), targetCanonical),
								})
								break
							}
							if !targetInfo.Mode().IsRegular() {
								plan = append(plan, remotePlanItem{
									remote:   childRemote,
									relative: childRelative,
									mode:     child.Mode(),
									modTime:  child.ModTime(),
									skipped:  true,
								})
								break
							}
							plan = append(plan, remotePlanItem{
								remote:   resolved,
								relative: childRelative,
								mode:     targetInfo.Mode(),
								modTime:  targetInfo.ModTime(),
								size:     targetInfo.Size(),
							})
							bytes += targetInfo.Size()
						default: // SymlinkPreserve
							target, supported, readErr := readRemoteLink(client, childRemote)
							if !supported {
								return nil, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, childRemote)
							}
							if readErr != nil {
								return nil, 0, readErr
							}
							plan = append(plan, remotePlanItem{
								remote:   childRemote,
								relative: childRelative,
								mode:     child.Mode(),
								modTime:  child.ModTime(),
								link:     target,
							})
						}
						if len(plan) > maxTransferItems {
							return nil, 0, fmt.Errorf("sftp: directory exceeds %d transfer items", maxTransferItems)
						}
						continue
					}
					if !child.IsDir() && !child.Mode().IsRegular() {
						return nil, 0, fmt.Errorf("sftp: unsupported remote file type: %s", childRemote)
					}
					plan = append(plan, remotePlanItem{
						remote: childRemote, relative: childRelative, mode: child.Mode(), modTime: child.ModTime(),
						size: child.Size(), directory: child.IsDir(),
					})
					if len(plan) > maxTransferItems {
						return nil, 0, fmt.Errorf("sftp: directory exceeds %d transfer items", maxTransferItems)
					}
					if child.IsDir() {
						childCanonical := path.Join(dir.ancestors[len(dir.ancestors)-1], name)
						next = append(next, scanDir{
							remote:    childRemote,
							relative:  childRelative,
							ancestors: append(slices.Clone(dir.ancestors), childCanonical),
						})
					} else {
						bytes += child.Size()
					}
				}
			}
		}
		level = next
	}
	return plan, bytes, nil
}

func (worker *Worker) legacyDownload(client Remote, remotePath, localPath string, target *DownloadTarget, generation uint64) (written int64, err error) {
	source, err := client.Open(remotePath)
	if err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if closeErr := source.Close(); !committed && !errors.Is(closeErr, io.EOF) {
			err = errors.Join(err, closeErr)
		}
	}()
	temporary, err := os.CreateTemp(filepath.Dir(localPath), "."+filepath.Base(localPath)+".motty-*")
	if err != nil {
		return 0, err
	}
	temporaryPath := temporary.Name()
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, temporary.Close())
		}
		if !committed {
			_ = os.Remove(temporaryPath)
		}
	}()
	written, err = worker.downloadCopy(temporary, source, generation, 0, 0, 0, 0)
	if err != nil {
		return written, err
	}
	if err := temporary.Sync(); err != nil {
		return written, err
	}
	if err := temporary.Close(); err != nil {
		return written, err
	}
	closed = true
	if err := target.commit(temporaryPath, localPath); err != nil {
		return written, err
	}
	committed = true
	return written, nil
}

func (worker *Worker) downloadFile(client transferRemote, item remotePlanItem, localPath, extracted string, policy ExistingPolicy, target *DownloadTarget, generation, transferID uint64, filesDone int, bytesBefore int64) (written, resumed int64, err error) {
	remotePath, mode, modTime, size := item.remote, item.mode, item.modTime, item.size
	finalInfo, finalExists, err := localLstat(localPath)
	if err != nil {
		return 0, 0, err
	}
	if finalExists {
		if err := target.check(localPath, finalInfo); err != nil && policy != ExistingSkip {
			return 0, 0, err
		}
		if finalInfo.Mode()&os.ModeSymlink != 0 {
			return 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, localPath)
		}
		if finalInfo.IsDir() || policy == ExistingFail {
			return 0, 0, &ConflictError{Path: localPath}
		}
		if policy == ExistingSkip {
			worker.setProgress(transferID, filesDone, bytesBefore+size, size)
			return size, size, nil
		}
	}
	// A local file that is already there keeps its permissions; only a file
	// this download creates takes the remote source's.
	finalMode := mode
	if finalExists {
		finalMode = finalInfo.Mode()
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return 0, 0, err
	}
	if extracted != "" {
		if err := os.Chmod(extracted, finalMode.Perm()); err != nil {
			return 0, 0, err
		}
		if !finalExists && target == nil && policy == ExistingFail {
			target = &DownloadTarget{}
		}
		if err := worker.commitDownload(target, extracted, localPath, modTime); err != nil {
			return 0, 0, err
		}
		return size, 0, nil
	}
	partial := localPartialPath(localPath)
	partialInfo, partialExists, err := localLstat(partial)
	if err != nil {
		return 0, 0, err
	}
	if partialExists && (partialInfo.IsDir() || partialInfo.Mode()&os.ModeSymlink != 0) {
		return 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, partial)
	}
	source, releaseHandle, err := worker.openRemoteTransferFile(client, remotePath, os.O_RDONLY, nil, generation, transferID, nil)
	if err != nil {
		return 0, 0, err
	}
	committed := false
	defer func() {
		if source != nil {
			closeErr := source.Close()
			if releaseHandle != nil {
				releaseHandle(closeErr == nil || errors.Is(closeErr, io.EOF))
			}
			// Once the local file is committed, a close failure on the
			// read-only remote handle (or io.EOF when the channel ended)
			// must not report a finished download as failed.
			if !committed && !errors.Is(closeErr, io.EOF) {
				err = errors.Join(err, closeErr)
			}
		} else if releaseHandle != nil {
			releaseHandle(false)
		}
	}()
	flags := os.O_RDWR | os.O_CREATE
	destination, err := os.OpenFile(partial, flags, 0o600)
	if err != nil {
		return 0, 0, err
	}
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, destination.Close())
		}
	}()
	if policy == ExistingResume && partialExists {
		if partialInfo.Size() > size {
			return 0, 0, fmt.Errorf("%w: %s", ErrResumeMismatch, partial)
		}
		if verifyErr := worker.verifyPrefix(source, destination, partialInfo.Size(), generation, transferID); verifyErr != nil {
			return 0, 0, resumeVerifyFailure(partial, verifyErr)
		}
		resumed = partialInfo.Size()
	} else {
		if err := destination.Truncate(0); err != nil {
			return 0, 0, err
		}
		if _, err := destination.Seek(0, io.SeekStart); err != nil {
			return 0, 0, err
		}
	}
	worker.setProgress(transferID, filesDone, bytesBefore+resumed, resumed)
	sink := newFileSink(worker, transferID, filesDone, bytesBefore)
	sink.addResumed(resumed)
	offset := resumed
	for {
		var newBytes int64
		newBytes, err = worker.downloadCopyToPausable(destination, source, generation, transferID, sink, transferID != 0)
		offset += newBytes
		written = offset
		if err == nil {
			break
		}
		if !errors.Is(err, errTransferPaused) {
			return written, resumed, err
		}
		// Pause: close the remote handle to release real handleBudget capacity,
		// then reopen and seek to the confirmed local offset on resume.
		closeErr := source.Close()
		source = nil
		releaseHandle(closeErr == nil)
		releaseHandle = nil
		if closeErr != nil {
			return written, resumed, closeErr
		}
		if !worker.holdWhilePaused(generation, transferID) {
			return written, resumed, ErrCanceled
		}
		source, releaseHandle, err = worker.openRemoteTransferFile(client, remotePath, os.O_RDONLY, nil, generation, transferID, nil)
		if err != nil {
			return written, resumed, err
		}
		if pos, seekErr := source.Seek(offset, io.SeekStart); seekErr != nil || pos != offset {
			if seekErr == nil {
				seekErr = fmt.Errorf("sftp: failed to seek remote file to %d", offset)
			}
			return written, resumed, seekErr
		}
		if pos, seekErr := destination.Seek(offset, io.SeekStart); seekErr != nil || pos != offset {
			if seekErr == nil {
				seekErr = fmt.Errorf("sftp: failed to seek local partial to %d", offset)
			}
			return written, resumed, seekErr
		}
	}
	if err := destination.Sync(); err != nil {
		return written, resumed, err
	}
	if err := destination.Chmod(finalMode.Perm()); err != nil {
		return written, resumed, err
	}
	if err := destination.Close(); err != nil {
		return written, resumed, err
	}
	closed = true
	if err := worker.commitDownload(target, partial, localPath, modTime); err != nil {
		return written, resumed, err
	}
	committed = true
	return written, resumed, nil
}

func (worker *Worker) commitDownload(target *DownloadTarget, partial, localPath string, modTime time.Time) error {
	if err := target.commit(partial, localPath); err != nil {
		return err
	}
	if worker.preserveTimes() && !modTime.IsZero() {
		_ = os.Chtimes(localPath, modTime, modTime)
	}
	return nil
}

// uploadChunkSize is the payload of one SFTP write: the packet size pkg/sftp
// uses unless told otherwise, so a chunk is exactly one request.
const uploadChunkSize = 32 * 1024

// uploadWindow is how many chunks one file keeps unacknowledged: 2 MiB, the
// receive window an SSH channel starts with. More could not be sent before the
// first acknowledgements return anyway, and the window is what bounds the
// memory of an upload.
const uploadWindow = 64

// uploadCancelGrace is how long a canceled upload gets to finish its writes in
// flight before the connection is dropped under them. Writes that are only
// waiting for acknowledgements end in a round trip, and ending them leaves the
// subsystem usable to remove the partial file; writes on a link that no longer
// answers would hold the transfer for as long as the link takes to give up.
const uploadCancelGrace = 3 * time.Second

// uploadFinalizeTimeout bounds every request that turns a completed partial
// file into the final one. The requests carry tiny payloads after the data was
// acknowledged, so a server that needs longer than this is not making progress;
// without the bound an unadvertised or ignored rename extension holds the
// transfer at "finishing" indefinitely.
const uploadFinalizeTimeout = 30 * time.Second

// uploadCommitGrace caps the wait for a rename reply that missed its deadline,
// and is the window each directory query gets when the outcome of such a
// commit is confirmed against the final name. A reply that was merely late
// proves the commit as it is; the queries only speak for a reply that never
// comes.
const uploadCommitGrace = 10 * time.Second

const posixRenameExtension = "posix-rename@openssh.com"

// errUploadAbandoned accompanies ErrCanceled when an upload was left with
// writes still in flight: the file handle cannot be used or closed safely.
var errUploadAbandoned = errors.New("sftp: upload left with requests in flight")

// errTransferPaused is an internal sentinel returned by pausable copy loops so
// the caller can drain in-flight requests, close the remote file handle to
// release real handleBudget capacity, and reopen at the confirmed offset on resume.
var errTransferPaused = errors.New("sftp: transfer paused")

var uploadChunkPool = sync.Pool{New: func() any { return new([uploadChunkSize]byte) }}

// uploadChunk travels from the reader to a writer as a request and back as its
// acknowledgement.
type uploadChunk struct {
	seq    int64
	offset int64
	buffer *[uploadChunkSize]byte
	n      int
	err    error
	landed bool
}

// uploadPipeline is one file's upload: a reader cuts the source into numbered
// chunks, up to uploadWindow writers send them to explicit offsets, and the
// goroutine that owns the pipeline counts acknowledgements in order.
type uploadPipeline struct {
	worker      *Worker
	destination io.WriterAt
	source      io.Reader
	generation  uint64
	transferID  uint64
	resumed     int64
	stopOnPause bool

	tasks chan uploadChunk
	acks  chan uploadChunk
	// free holds buffers whose chunk was acknowledged in order. A buffer comes
	// back only then, so no more than uploadWindow chunks are ever between
	// being read and being counted, which is also what lets run keep their
	// results in a ring of uploadWindow slots.
	free chan *[uploadChunkSize]byte
	stop chan struct{}
	once sync.Once

	writers    sync.WaitGroup
	readerDone chan struct{}

	// The reader owns these until readerDone is closed.
	dispatched int64
	atEOF      bool
	readErr    error
	buffers    [uploadWindow]*[uploadChunkSize]byte
	taken      int
}

func (pipeline *uploadPipeline) halt() { pipeline.once.Do(func() { close(pipeline.stop) }) }

// acquire returns a buffer to read into, or nil once the pipeline has stopped.
// The pool is only asked for as many buffers as the window ever uses, so a small
// file does not borrow 2 MiB.
func (pipeline *uploadPipeline) acquire() *[uploadChunkSize]byte {
	select {
	case buffer := <-pipeline.free:
		return buffer
	default:
	}
	if pipeline.taken < uploadWindow {
		buffer := uploadChunkPool.Get().(*[uploadChunkSize]byte)
		pipeline.buffers[pipeline.taken] = buffer
		pipeline.taken++
		return buffer
	}
	select {
	case buffer := <-pipeline.free:
		return buffer
	case <-pipeline.stop:
		return nil
	}
}

func (pipeline *uploadPipeline) read() {
	defer close(pipeline.readerDone)
	defer close(pipeline.tasks)
	offset := pipeline.resumed
	for seq := int64(0); ; seq++ {
		select {
		case <-pipeline.stop:
			return
		default:
		}
		buffer := pipeline.acquire()
		if buffer == nil {
			return
		}
		worker := pipeline.worker
		if pipeline.transferID != 0 {
			if pipeline.stopOnPause {
				if worker.stopped(pipeline.generation, pipeline.transferID) {
					pipeline.readErr = ErrCanceled
					pipeline.halt()
					return
				}
				if worker.isPaused(pipeline.transferID) {
					pipeline.readErr = errTransferPaused
					return
				}
			} else if !worker.holdWhilePaused(pipeline.generation, pipeline.transferID) {
				pipeline.readErr = ErrCanceled
				pipeline.halt()
				return
			}
		} else if worker.canceled(pipeline.generation) {
			pipeline.readErr = ErrCanceled
			pipeline.halt()
			return
		}
		n, err := io.ReadFull(pipeline.source, buffer[:])
		if n > 0 {
			if seq < uploadWindow {
				// Writers are started as the chunks need them, so a file of a
				// few chunks does not start sixty-four goroutines.
				pipeline.writers.Add(1)
				go pipeline.write()
			}
			// Never blocks: at most uploadWindow chunks are outstanding.
			pipeline.tasks <- uploadChunk{seq: seq, offset: offset, buffer: buffer, n: n}
			pipeline.dispatched++
			offset += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				pipeline.atEOF = true
			} else {
				pipeline.readErr = err
				pipeline.halt()
			}
			return
		}
	}
}

func (pipeline *uploadPipeline) write() {
	defer pipeline.writers.Done()
	for chunk := range pipeline.tasks {
		// Looked at before every request. Requests already in flight cannot be
		// called back, so after a failure some later offsets can still land;
		// uploadFile cuts the file back to what was counted.
		select {
		case <-pipeline.stop:
			return
		default:
		}
		n, err := pipeline.destination.WriteAt(chunk.buffer[:chunk.n], chunk.offset)
		if err == nil && n < chunk.n {
			err = io.ErrShortWrite
		}
		chunk.err = err
		pipeline.acks <- chunk // never blocks: see free
	}
}

// run counts acknowledgements until every goroutine of the pipeline has ended
// and returns the bytes that are acknowledged without a gap before them, which
// is all that progress, resume and the partial file's length may rely on.
func (pipeline *uploadPipeline) run(sink progressSink) (int64, error) {
	worker := pipeline.worker
	go func() {
		<-pipeline.readerDone
		pipeline.writers.Wait()
		close(pipeline.acks)
	}()

	var (
		slots     [uploadWindow]uploadChunk
		next      int64
		confirmed int64
		reported  int64
		failed    error
		aborted   bool
		abandoned bool
		grace     <-chan time.Time
		abandon   <-chan time.Time
	)
	lastNotify := worker.clock()
	wake := worker.wakeChannel()
	check := true // the channel is taken before the state is looked at
	for running := true; running; {
		if check && !aborted {
			check = false
			if worker.stopped(pipeline.generation, pipeline.transferID) {
				aborted = true
				pipeline.halt()
				timer := time.NewTimer(worker.cancelGrace)
				defer timer.Stop()
				grace = timer.C
			}
		}
		select {
		case chunk, ok := <-pipeline.acks:
			if !ok {
				running = false
				break
			}
			chunk.landed = true
			slots[chunk.seq%uploadWindow] = chunk
			if chunk.err != nil && failed == nil {
				failed = chunk.err
				pipeline.halt()
			}
			advanced := false
			for {
				slot := &slots[next%uploadWindow]
				if !slot.landed || slot.seq != next || slot.err != nil {
					break
				}
				confirmed += int64(slot.n)
				pipeline.free <- slot.buffer // never blocks: at most uploadWindow buffers exist
				slot.landed = false
				next++
				advanced = true
			}
			if advanced && pipeline.transferID != 0 {
				if now := worker.clock(); now.Sub(lastNotify) >= progressFrameInterval {
					lastNotify = now
					sink.addBytes(confirmed - reported)
					reported = confirmed
				}
			}
		case <-wake:
			wake = worker.wakeChannel()
			check = true
		case <-grace:
			grace = nil
			if worker.interruptIfAlone(pipeline.generation, pipeline.transferID) {
				// Requests that still do not return are given up on below.
				timer := time.NewTimer(worker.cancelGrace)
				defer timer.Stop()
				abandon = timer.C
			}
		case <-abandon:
			abandoned = true
			running = false
		}
	}

	if pipeline.transferID != 0 {
		sink.addBytes(confirmed - reported)
	}
	if abandoned {
		// The reader never waits on the network and has been told to stop; the
		// source is closed once this returns, so wait for it.
		<-pipeline.readerDone
		// Writers are still inside requests that cannot be called back. They end
		// with the connection; until then they own their buffers, which are
		// left to the garbage collector rather than lent to the next upload.
		return confirmed, errors.Join(ErrCanceled, errUploadAbandoned)
	}
	for _, buffer := range pipeline.buffers[:pipeline.taken] {
		uploadChunkPool.Put(buffer)
	}
	switch {
	case failed == nil && pipeline.readErr == nil && pipeline.atEOF && next == pipeline.dispatched:
		return confirmed, nil
	case aborted:
		// Write errors after the user stopped it are the connection being
		// dropped, not a finding.
		return confirmed, ErrCanceled
	case failed != nil:
		return confirmed, failed
	case pipeline.readErr != nil:
		return confirmed, pipeline.readErr
	}
	return confirmed, ErrCanceled
}

// uploadPipelined sends source to destination with a sliding window of writes
// to explicit offsets. One write at a time per file costs a round trip per
// 32 KiB, and a batch that waits for its last acknowledgement before starting
// the next leaves the link idle once per batch; here the next chunk goes out as
// soon as one of the window is acknowledged.
//
// The result counts only bytes acknowledged without a gap before them. Writes
// beyond a failed one may still have landed, leaving the remote file longer than
// that and zero-filled in between; the caller truncates it to the result.
func (worker *Worker) uploadPipelined(destination io.WriterAt, source io.Reader, generation, transferID uint64, filesDone int, bytesBefore, resumed int64) (int64, error) {
	sink := newFileSink(worker, transferID, filesDone, bytesBefore)
	sink.addResumed(resumed)
	return worker.uploadPipelinedTo(destination, source, generation, transferID, resumed, sink, false)
}

// uploadPipelinedTo is uploadPipelined for a copy whose progress another file
// may be reporting at the same time: the sink counts the bytes this file moves
// as increments, so several files can share one transfer's counters.
func (worker *Worker) uploadPipelinedTo(destination io.WriterAt, source io.Reader, generation, transferID uint64, resumed int64, sink progressSink, stopOnPause bool) (int64, error) {
	pipeline := &uploadPipeline{
		worker: worker, destination: destination, source: source,
		generation: generation, transferID: transferID, resumed: resumed, stopOnPause: stopOnPause,
		tasks:      make(chan uploadChunk, uploadWindow),
		acks:       make(chan uploadChunk, uploadWindow),
		free:       make(chan *[uploadChunkSize]byte, uploadWindow),
		stop:       make(chan struct{}),
		readerDone: make(chan struct{}),
	}
	go pipeline.read()
	return pipeline.run(sink)
}

// concurrentReaderFrom is implemented by *sftp.File. Unlike calling WriteAt
// from many goroutines, ReadFromWithConcurrency dispatches every SSH_FXP_WRITE
// packet from one goroutine in strictly ascending offset order while keeping a
// sliding window of requests in flight.
type concurrentReaderFrom interface {
	ReadFromWithConcurrency(io.Reader, int) (int64, error)
}

type orderedUploadReader struct {
	worker      *Worker
	source      io.Reader
	generation  uint64
	transferID  uint64
	sink        progressSink
	stopOnPause bool
	stop        <-chan struct{}

	readMu     sync.Mutex
	readBytes  int64
	reported   int64
	lastNotify time.Time
}

func (r *orderedUploadReader) Read(p []byte) (int, error) {
	if r.transferID != 0 {
		if r.stopOnPause {
			if r.worker.stopped(r.generation, r.transferID) {
				return 0, ErrCanceled
			}
			if r.worker.isPaused(r.transferID) {
				return 0, errTransferPaused
			}
		} else if !r.worker.holdWhilePaused(r.generation, r.transferID) {
			return 0, ErrCanceled
		}
	} else if r.worker.canceled(r.generation) {
		return 0, ErrCanceled
	}
	r.readMu.Lock()
	defer r.readMu.Unlock()
	select {
	case <-r.stop:
		return 0, ErrCanceled
	default:
	}
	n, err := r.source.Read(p)
	if n > 0 {
		r.readBytes += int64(n)
		if r.transferID != 0 {
			if now := r.worker.clock(); now.Sub(r.lastNotify) >= progressFrameInterval {
				r.lastNotify = now
				delta := r.readBytes - r.reported
				r.reported = r.readBytes
				r.sink.addBytes(delta)
			}
		}
	}
	return n, err
}

var smallUploadProbePool = sync.Pool{New: func() any { return new([uploadChunkSize + 1]byte) }}

// uploadOrderedTo uploads through ReadFromWithConcurrency so SSH_FXP_WRITE
// packets leave the client in strictly ascending offset order (as FileZilla and
// OpenSSH sftp send them) while keeping uploadWindow requests pipelined. Files
// that fit in a single SFTP packet (<= 32 KiB) write directly without spinning
// up ReadFromWithConcurrency's 64 worker goroutines, and empty files skip the
// write round trip altogether.
func (worker *Worker) uploadOrderedTo(destination concurrentReaderFrom, seeker io.Seeker, source io.Reader, generation, transferID uint64, resumed int64, sink progressSink, stopOnPause bool) (int64, error) {
	stop := make(chan struct{})
	var stopOnce sync.Once
	halt := func() { stopOnce.Do(func() { close(stop) }) }
	reader := &orderedUploadReader{
		worker:      worker,
		source:      source,
		generation:  generation,
		transferID:  transferID,
		sink:        sink,
		stopOnPause: stopOnPause,
		stop:        stop,
		lastNotify:  worker.clock(),
	}
	type result struct {
		read int64
		err  error
	}
	done := make(chan result, 1)
	go func() {
		if writer, ok := destination.(io.Writer); ok && resumed == 0 {
			probe := smallUploadProbePool.Get().(*[uploadChunkSize + 1]byte)
			defer smallUploadProbePool.Put(probe)
			n, readErr := io.ReadFull(reader, probe[:])
			if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
				done <- result{read: 0, err: readErr}
				return
			}
			if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
				if n == 0 {
					done <- result{read: 0, err: nil}
					return
				}
				written, writeErr := writer.Write(probe[:n])
				if writeErr == nil && written < n {
					writeErr = io.ErrShortWrite
				}
				done <- result{read: int64(written), err: writeErr}
				return
			}
			total, err := destination.ReadFromWithConcurrency(io.MultiReader(bytes.NewReader(probe[:n]), reader), uploadWindow)
			done <- result{read: total, err: err}
			return
		}
		n, err := destination.ReadFromWithConcurrency(reader, uploadWindow)
		done <- result{read: n, err: err}
	}()

	var (
		res       result
		finished  bool
		aborted   bool
		abandoned bool
		grace     <-chan time.Time
		abandon   <-chan time.Time
	)
	wake := worker.wakeChannel()
	check := true
	for !finished && !abandoned {
		if check && !aborted {
			check = false
			if worker.stopped(generation, transferID) {
				aborted = true
				halt()
				timer := time.NewTimer(worker.cancelGrace)
				defer timer.Stop()
				grace = timer.C
			}
		}
		select {
		case res = <-done:
			finished = true
		case <-wake:
			wake = worker.wakeChannel()
			check = true
		case <-grace:
			grace = nil
			if worker.interruptIfAlone(generation, transferID) {
				timer := time.NewTimer(worker.cancelGrace)
				defer timer.Stop()
				abandon = timer.C
			}
		case <-abandon:
			abandoned = true
		}
	}
	halt()
	if abandoned {
		// Wait for any in-flight source.Read to finish before the caller closes
		// source; stop is already closed so no later Read can touch source.
		reader.readMu.Lock()
		reported := reader.reported
		reader.readMu.Unlock()
		if transferID != 0 && reported > 0 {
			sink.addBytes(-reported)
		}
		return 0, errors.Join(ErrCanceled, errUploadAbandoned)
	}
	confirmed := res.read
	if res.err != nil {
		confirmed = 0
		if seeker != nil {
			if pos, seekErr := seeker.Seek(0, io.SeekCurrent); seekErr == nil && pos >= resumed {
				confirmed = pos - resumed
			}
		}
	}
	if transferID != 0 {
		sink.addBytes(confirmed - reader.reported)
	}
	if aborted {
		return confirmed, ErrCanceled
	}
	return confirmed, res.err
}

// uploadCopy moves a local file to a remote writer. A real SFTP file uses
// ReadFromWithConcurrency so pipelined writes are dispatched in ascending
// offset order; other WriterAt destinations use the sliding window pipeline,
// and plain writers fall back to sequential copy.
func (worker *Worker) uploadCopy(destination io.Writer, source io.Reader, generation, transferID uint64, filesDone int, bytesBefore, resumed int64) (int64, error) {
	sink := newFileSink(worker, transferID, filesDone, bytesBefore)
	sink.addResumed(resumed)
	return worker.uploadCopyTo(destination, source, generation, transferID, resumed, sink)
}

func (worker *Worker) uploadCopyTo(destination io.Writer, source io.Reader, generation, transferID uint64, resumed int64, sink progressSink) (int64, error) {
	return worker.uploadCopyToPausable(destination, source, generation, transferID, resumed, sink, false)
}

func (worker *Worker) uploadCopyToPausable(destination io.Writer, source io.Reader, generation, transferID uint64, resumed int64, sink progressSink, stopOnPause bool) (int64, error) {
	if ordered, ok := destination.(concurrentReaderFrom); ok {
		seeker, _ := destination.(io.Seeker)
		return worker.uploadOrderedTo(ordered, seeker, source, generation, transferID, resumed, sink, stopOnPause)
	}
	if writerAt, ok := destination.(io.WriterAt); ok {
		return worker.uploadPipelinedTo(writerAt, source, generation, transferID, resumed, sink, stopOnPause)
	}
	return worker.copyToPausable(destination, source, generation, transferID, sink, stopOnPause)
}

// downloadCopy keeps pipelined reads when the source supports WriteTo. Fallback
// is only safe before the destination was tried; a local write failure must not
// be hidden by retrying from the source's already advanced offset.
func (worker *Worker) downloadCopy(destination io.Writer, source io.Reader, generation, transferID uint64, filesDone int, bytesBefore, resumed int64) (int64, error) {
	sink := newFileSink(worker, transferID, filesDone, bytesBefore)
	sink.addResumed(resumed)
	return worker.downloadCopyTo(destination, source, generation, transferID, sink)
}

func (worker *Worker) downloadCopyTo(destination io.Writer, source io.Reader, generation, transferID uint64, sink progressSink) (int64, error) {
	return worker.downloadCopyToPausable(destination, source, generation, transferID, sink, false)
}

func (worker *Worker) downloadCopyToPausable(destination io.Writer, source io.Reader, generation, transferID uint64, sink progressSink, stopOnPause bool) (int64, error) {
	writerTo, ok := source.(io.WriterTo)
	if !ok {
		return worker.copyToPausable(destination, source, generation, transferID, sink, stopOnPause)
	}
	progress := &copyProgress{
		worker: worker, destination: destination, generation: generation, transferID: transferID, sink: sink, stopOnPause: stopOnPause,
	}
	_, err := writerTo.WriteTo(progress)
	if err != nil && !progress.started && !errors.Is(err, errTransferPaused) {
		// A server that refuses a stat on an open file still reads fine one
		// request at a time; WriteTo gave up before moving any byte, so the
		// source is still where it started.
		return worker.copyToPausable(destination, source, generation, transferID, sink, stopOnPause)
	}
	return progress.written, err
}

// progressSink receives the bytes a copy adds to its transfer: addResumed for
// bytes already on the server (a resumed prefix or a skipped file), addBytes
// for bytes just written. A copy shared with other files adds increments, so
// one transfer's counters stay right however many files report at once.
type progressSink interface {
	addResumed(n int64)
	addBytes(n int64)
}

// fileSink is the sink of a copy that owns its transfer's counters, as a single
// file or a sequential download does.
type fileSink struct {
	worker    *Worker
	id        uint64
	filesDone int
	bytes     int64
	resumed   int64
}

func newFileSink(worker *Worker, id uint64, filesDone int, bytes int64) *fileSink {
	return &fileSink{worker: worker, id: id, filesDone: filesDone, bytes: bytes}
}

func (sink *fileSink) addResumed(n int64) {
	if n == 0 {
		return
	}
	sink.bytes += n
	sink.resumed += n
	sink.report()
}

func (sink *fileSink) addBytes(n int64) {
	if n == 0 {
		return
	}
	sink.bytes += n
	sink.report()
}

func (sink *fileSink) report() {
	if sink.id != 0 {
		sink.worker.setProgress(sink.id, sink.filesDone, sink.bytes, sink.resumed)
	}
}

// copyProgress counts a pipelined download, keeps its progress fresh on the
// window, and is the point where pause and cancel stop it.
type copyProgress struct {
	worker      *Worker
	destination io.Writer
	generation  uint64
	transferID  uint64
	sink        progressSink
	stopOnPause bool
	written     int64
	started     bool
}

func (progress *copyProgress) Write(chunk []byte) (int, error) {
	if progress.transferID != 0 {
		if progress.stopOnPause {
			if progress.worker.stopped(progress.generation, progress.transferID) {
				return 0, ErrCanceled
			}
			if progress.worker.isPaused(progress.transferID) {
				return 0, errTransferPaused
			}
		} else if !progress.worker.holdWhilePaused(progress.generation, progress.transferID) {
			return 0, ErrCanceled
		}
	} else if progress.worker.canceled(progress.generation) {
		return 0, ErrCanceled
	}
	progress.started = true
	written, err := progress.destination.Write(chunk)
	if err == nil && written < len(chunk) {
		err = io.ErrShortWrite
	}
	progress.written += int64(written)
	if progress.transferID != 0 {
		progress.sink.addBytes(int64(written))
	}
	return written, err
}

func (worker *Worker) copy(destination io.Writer, source io.Reader, generation, transferID uint64, filesDone int, bytesBefore, resumed int64) (int64, error) {
	sink := newFileSink(worker, transferID, filesDone, bytesBefore)
	sink.addResumed(resumed)
	return worker.copyTo(destination, source, generation, transferID, sink)
}

func (worker *Worker) copyTo(destination io.Writer, source io.Reader, generation, transferID uint64, sink progressSink) (int64, error) {
	return worker.copyToPausable(destination, source, generation, transferID, sink, false)
}

func (worker *Worker) copyToPausable(destination io.Writer, source io.Reader, generation, transferID uint64, sink progressSink, stopOnPause bool) (int64, error) {
	pair := bufferPool.Get().(*[2][32 * 1024]byte)
	defer bufferPool.Put(pair)
	buffer := pair[0][:]
	var written int64
	for {
		if transferID != 0 {
			if stopOnPause {
				if worker.stopped(generation, transferID) {
					return written, ErrCanceled
				}
				if worker.isPaused(transferID) {
					return written, errTransferPaused
				}
			} else if !worker.holdWhilePaused(generation, transferID) {
				return written, ErrCanceled
			}
		} else if worker.canceled(generation) {
			return written, ErrCanceled
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			offset := 0
			for offset < read {
				count, writeErr := destination.Write(buffer[offset:read])
				written += int64(count)
				offset += count
				if transferID != 0 {
					sink.addBytes(int64(count))
				}
				if writeErr != nil {
					return written, writeErr
				}
				if count == 0 {
					return written, io.ErrShortWrite
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return written, nil
			}
			return written, readErr
		}
	}
}

// resumeVerifyFailure reports why a partial could not be compared with its
// source. Only a difference of bytes is a mismatch; a read that failed because the
// server could not answer says so, instead of sending the user to the source of a
// file that is probably fine.
func resumeVerifyFailure(partial string, err error) error {
	if errors.Is(err, ErrResumeMismatch) {
		return fmt.Errorf("%w: %s: %v", ErrResumeMismatch, partial, err)
	}
	return err
}

func (worker *Worker) verifyPrefix(source, partial io.Reader, size int64, generation, transferID uint64) error {
	if size <= 0 {
		return nil
	}
	// Both sides of a resumed transfer are usually seekable files that can read
	// at an offset; comparing them concurrently turns a large prefix check from
	// one 32 KiB request per round trip into several in flight. Everything else
	// keeps the sequential path.
	sourceAt, sourceOK := source.(io.ReaderAt)
	partialAt, partialOK := partial.(io.ReaderAt)
	sourceSeek, sourceSeekOK := source.(io.Seeker)
	partialSeek, partialSeekOK := partial.(io.Seeker)
	if !sourceOK || !partialOK || !sourceSeekOK || !partialSeekOK {
		return worker.verifyPrefixSequential(source, partial, size, generation, transferID)
	}
	if err := worker.verifyPrefixParallel(sourceAt, partialAt, size, generation, transferID); err != nil {
		return err
	}
	// ReaderAt does not move the offset; the copy that follows starts after the
	// verified prefix, as the sequential loop left it.
	if _, err := sourceSeek.Seek(size, io.SeekStart); err != nil {
		return err
	}
	_, err := partialSeek.Seek(size, io.SeekStart)
	return err
}

func (worker *Worker) verifyPrefixSequential(source, partial io.Reader, size int64, generation, transferID uint64) error {
	pair := bufferPool.Get().(*[2][32 * 1024]byte)
	defer bufferPool.Put(pair)
	remaining := size
	for remaining > 0 {
		if worker.stopped(generation, transferID) {
			return ErrCanceled
		}
		count := min(int64(len(pair[0])), remaining)
		sourceRead, sourceErr := io.ReadFull(source, pair[0][:count])
		partialRead, partialErr := io.ReadFull(partial, pair[1][:count])
		if sourceRead != partialRead || !slices.Equal(pair[0][:sourceRead], pair[1][:partialRead]) {
			return ErrResumeMismatch
		}
		if sourceErr != nil || partialErr != nil {
			return errors.Join(sourceErr, partialErr)
		}
		remaining -= int64(sourceRead)
	}
	return nil
}

const (
	verifyChunk   = int64(64 << 10)
	verifyWorkers = 8
)

// verifyPrefixParallel compares a prefix in verifyChunk blocks, several blocks
// in flight, so a high latency link is no longer paid per block. It stops at
// the first mismatch, read error, pause that turns into a cancel, or cancel.
func (worker *Worker) verifyPrefixParallel(source, partial io.ReaderAt, size int64, generation, transferID uint64) error {
	chunks := (size + verifyChunk - 1) / verifyChunk
	workers := int(min(int64(verifyWorkers), chunks))
	var next atomic.Int64
	var firstErr error
	var errMu sync.Mutex
	failed := func() bool {
		errMu.Lock()
		defer errMu.Unlock()
		return firstErr != nil
	}
	fail := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
	}
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			bufferSize := int(min(verifyChunk, size))
			sourceBuffer := make([]byte, bufferSize)
			partialBuffer := make([]byte, bufferSize)
			for {
				index := next.Add(1) - 1
				if index >= chunks || failed() {
					return
				}
				if !worker.holdWhilePaused(generation, transferID) {
					fail(ErrCanceled)
					return
				}
				offset := index * verifyChunk
				count := int(min(verifyChunk, size-offset))
				sourceRead, sourceErr := source.ReadAt(sourceBuffer[:count], offset)
				partialRead, partialErr := partial.ReadAt(partialBuffer[:count], offset)
				if sourceErr != nil || partialErr != nil {
					fail(errors.Join(sourceErr, partialErr))
					return
				}
				if sourceRead != count || partialRead != count || !slices.Equal(sourceBuffer[:count], partialBuffer[:count]) {
					fail(ErrResumeMismatch)
					return
				}
			}
		}()
	}
	group.Wait()
	return firstErr
}

// directoryMode is one directory's source permission bits, applied once the
// copy has written everything below it.
type directoryMode struct {
	path string
	mode os.FileMode
	// skip leaves a newly created folder at the server's or the computer's
	// default mode, for a local source whose permission bits are synthetic.
	skip bool
}

// openRemoteDirectoryForWriting gives an existing destination folder the
// owner's write and search bits while its contents are transferred. The source
// mode is applied once they are there, so a read-only source tree, or one a
// previous copy already made read-only, can still be filled. A refusal is left
// for the write to report: carrying permissions is best-effort, as it is for a
// file, and a server that refuses SETSTAT must not stop the copy by itself.
func openRemoteDirectoryForWriting(client transferRemote, remotePath string, info os.FileInfo) {
	if info == nil || info.Mode().Perm()&0o300 == 0o300 {
		return
	}
	_ = client.Chmod(remotePath, info.Mode().Perm()|0o700)
}

// openLocalDirectoryForWriting is openRemoteDirectoryForWriting for a folder
// this computer holds.
func openLocalDirectoryForWriting(localPath string, info os.FileInfo) {
	if info == nil || info.Mode().Perm()&0o300 == 0o300 {
		return
	}
	_ = os.Chmod(localPath, info.Mode().Perm()|0o700)
}

// applyRemoteDirectoryModes sets every directory's source permission bits after
// its contents are in place, deepest first, so a mode that removes write or
// search access cannot close the transfer out of the folders below it. A refusal
// is not a transfer failure, as it is not for a file: only a request that never
// answers stops the copy.
func (worker *Worker) applyRemoteDirectoryModes(client transferRemote, generation, transferID uint64, dirs []directoryMode) error {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for index := len(dirs) - 1; index >= 0; index-- {
		if worker.stopped(generation, transferID) {
			return nil
		}
		dir := dirs[index]
		if dir.skip {
			continue
		}
		err := worker.finalizeUploadTimer(&timer, generation, transferID, "chmod", func() error {
			return client.Chmod(dir.path, dir.mode.Perm())
		})
		if errors.Is(err, ErrUploadFinalizeTimeout) {
			return err
		}
	}
	return nil
}

// applyLocalDirectoryModes is applyRemoteDirectoryModes for a downloaded tree:
// the syscall is local, so a refusal can only mean the folder is not ours and
// the contents are still complete.
func applyLocalDirectoryModes(dirs []directoryMode) {
	for index := len(dirs) - 1; index >= 0; index-- {
		if dirs[index].skip {
			continue
		}
		_ = os.Chmod(dirs[index].path, dirs[index].mode.Perm())
	}
}

func ensureRemoteRoot(client transferRemote, remotePath string, policy ExistingPolicy) (existing bool, info os.FileInfo, err error) {
	info, exists, err := remoteLstat(client, remotePath)
	if err != nil {
		return false, nil, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
		}
		if !info.IsDir() || policy == ExistingFail {
			return false, nil, &ConflictError{Path: remotePath}
		}
		openRemoteDirectoryForWriting(client, remotePath, info)
		return true, info, nil
	}
	return false, nil, client.Mkdir(remotePath)
}

func ensureRemoteDirectory(client transferRemote, remotePath string) (existing bool, info os.FileInfo, err error) {
	info, exists, err := remoteLstat(client, remotePath)
	if err != nil {
		return false, nil, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, remotePath)
		}
		if !info.IsDir() {
			return false, nil, &ConflictError{Path: remotePath}
		}
		openRemoteDirectoryForWriting(client, remotePath, info)
		return true, info, nil
	}
	return false, nil, client.Mkdir(remotePath)
}

func ensureLocalRoot(localPath string, policy ExistingPolicy) (existing bool, info os.FileInfo, err error) {
	info, exists, err := localLstat(localPath)
	if err != nil {
		return false, nil, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, localPath)
		}
		if !info.IsDir() || policy == ExistingFail {
			return false, nil, &ConflictError{Path: localPath}
		}
		openLocalDirectoryForWriting(localPath, info)
		return true, info, nil
	}
	return false, nil, os.MkdirAll(localPath, 0o755)
}

func ensureLocalDirectory(localPath string, mode os.FileMode) (existing bool, info os.FileInfo, err error) {
	info, exists, err := localLstat(localPath)
	if err != nil {
		return false, nil, err
	}
	if exists {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, nil, fmt.Errorf("%w: %s", ErrSymbolicLink, localPath)
		}
		if !info.IsDir() {
			return false, nil, &ConflictError{Path: localPath}
		}
		openLocalDirectoryForWriting(localPath, info)
		return true, info, nil
	}
	// The folder has to take its contents before it takes its final mode: a
	// read-only source folder created with that mode could not be written into.
	if err := os.MkdirAll(localPath, mode.Perm()|0o700); err != nil {
		return false, nil, err
	}
	return false, nil, os.Chmod(localPath, mode.Perm()|0o700)
}

// commitRemote moves a finished upload's partial file onto its final name.
// SFTP v3's rename refuses to replace an existing file; only the OpenSSH
// posix-rename extension does, atomically. A server that does not announce it,
// or announces it and then refuses (gateways that proxy it as a plain rename
// do), gets the replacement through replaceRemoteAside, which never removes the
// old file before the new one holds its name.
func commitRemote(client transferRemote, partial, final string, finalExists bool) error {
	if supportsPosixRename(client) {
		err := client.PosixRename(partial, final)
		if err == nil {
			return nil
		}
		if finalExists {
			return replaceRemoteAside(client, partial, final, err)
		}
	}
	if finalExists {
		return replaceRemoteAside(client, partial, final, nil)
	}
	return client.Rename(partial, final)
}

// replaceRemoteAside replaces final with partial using only plain renames:
// the old file moves to a hidden sibling, the partial takes its name, and the
// sibling is removed. Whatever fails, one of the two names still holds the old
// content: a failed second rename moves it back, and the completed partial
// stays for a resume. Between the renames final briefly does not exist; that
// is the cost of a server that cannot replace atomically. atomicErr is the
// posix-rename refusal that led here, if any, kept for the error report.
func replaceRemoteAside(client transferRemote, partial, final string, atomicErr error) error {
	aside := remoteAsideName(final)
	if err := client.Rename(final, aside); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The destination went away since it was checked: nothing to keep.
			return client.Rename(partial, final)
		}
		return errors.Join(atomicErr, fmt.Errorf("sftp: move existing file aside: %w", err))
	}
	if err := client.Rename(partial, final); err != nil {
		if restoreErr := client.Rename(aside, final); restoreErr != nil {
			return fmt.Errorf("sftp: replace %s: %w; the previous file is kept as %s: %v", final, err, aside, restoreErr)
		}
		return errors.Join(atomicErr, err)
	}
	// The new file is in place. A sibling the server will not delete is only
	// clutter; the replacement itself succeeded.
	_ = client.Remove(aside)
	return nil
}

// remoteAsideName is a fresh hidden sibling name to move final aside to.
func remoteAsideName(final string) string {
	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	return path.Join(path.Dir(final), transferStageName(fmt.Sprintf("%s.%x", path.Base(final), nonce), ".old", false))
}

// supportsPosixRename reports whether the server announced the OpenSSH
// extension. Sending it to a server that does not announce it makes some
// servers ignore the packet instead of answering with an error, which leaves
// the upload waiting forever.
func supportsPosixRename(client transferRemote) bool {
	extended, ok := client.(interface {
		HasExtension(string) (string, bool)
	})
	if !ok {
		// Minimal test and legacy remotes do not expose the negotiated map;
		// preserve their previous behavior.
		return true
	}
	version, ok := extended.HasExtension(posixRenameExtension)
	return ok && version == "1"
}

// removeRemotePartial deletes the partial file of an upload that was given up.
// It is best effort and never opens a subsystem of its own: when the connection
// was discarded the file stays, and the goroutine that ran the transfer is not
// made to wait on a link that is already gone.
func (worker *Worker) removeRemotePartial(client transferRemote, generation uint64, partial string) {
	if worker.canceled(generation) {
		return
	}
	_ = client.Remove(partial)
}

// resolveRemotePath follows a symbolic link at remotePath to the path it names,
// so a document saved through a link replaces its target and keeps the link. A
// path that is not a link, or that does not exist, is returned as it is for the
// caller's own read to report.
func resolveRemotePath(client Remote, remotePath string) (string, error) {
	current := remotePath
	lstat, hasLstat := client.(interface {
		Lstat(string) (os.FileInfo, error)
	})
	if !hasLstat {
		return current, nil
	}
	links, hasLink := client.(interface {
		ReadLink(string) (string, error)
	})
	for range 40 {
		info, err := lstat.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
				return current, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return current, nil
		}
		if !hasLink {
			return "", fmt.Errorf("%w: cannot follow symbolic link %s", ErrUnsupported, remotePath)
		}
		target, err := links.ReadLink(current)
		if err != nil {
			return "", err
		}
		if target == "" {
			return "", fmt.Errorf("%w: empty symbolic link target %s", ErrUnsupported, current)
		}
		if path.IsAbs(target) {
			current = path.Clean(target)
		} else {
			current = path.Join(path.Dir(current), target)
		}
	}
	return "", fmt.Errorf("%w: too many symbolic links %s", ErrUnsupported, remotePath)
}

// statRemote describes a remote file, following a symbolic link to what it
// points at: a page's save dialog writes the target, not the link.
func statRemote(client Remote, remotePath string) (os.FileInfo, error) {
	if statter, ok := client.(interface {
		Stat(string) (os.FileInfo, error)
	}); ok {
		return statter.Stat(remotePath)
	}
	if lstat, ok := client.(transferRemote); ok {
		info, exists, err := remoteLstat(lstat, remotePath)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, os.ErrNotExist
		}
		return info, nil
	}
	return nil, fmt.Errorf("sftp: the remote cannot describe %s", remotePath)
}

func remoteLstat(client remoteScanner, remotePath string) (os.FileInfo, bool, error) {
	info, err := client.Lstat(remotePath)
	if err == nil {
		return info, true, nil
	}
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func localLstat(localPath string) (os.FileInfo, bool, error) {
	info, err := os.Lstat(localPath)
	if err == nil {
		return info, true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return nil, false, err
}

// remotePartialPath names the partial of an upload. The source identity keeps
// two different sources that target the same remote path from adopting each
// other's partial: the destination alone cannot tell them apart.
func remotePartialPath(remotePath, sourceIdentity string) string {
	name := path.Base(remotePath)
	if sourceIdentity != "" {
		digest := sha256.Sum256([]byte(sourceIdentity))
		name = fmt.Sprintf("%x.%s", digest[:4], name)
	}
	return path.Join(path.Dir(remotePath), transferPartialName(name, false))
}

func localPartialPath(localPath string) string {
	return filepath.Join(filepath.Dir(localPath), transferPartialName(filepath.Base(localPath), true))
}

func safeRemoteName(name string) bool {
	return name != "" && name != "." && name != ".." && path.Base(name) == name && !strings.ContainsRune(name, '\x00')
}

func joinRemoteWithin(root, relative string) (string, error) {
	if path.IsAbs(relative) {
		return "", fmt.Errorf("%w: %s", ErrPathTraversal, relative)
	}
	cleaned := path.Clean(relative)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%w: %s", ErrPathTraversal, relative)
	}
	joined := path.Join(root, cleaned)
	relativeToRoot, err := remoteRelative(path.Clean(root), joined)
	if err != nil || relativeToRoot == ".." || strings.HasPrefix(relativeToRoot, "../") {
		return "", fmt.Errorf("%w: %s", ErrPathTraversal, relative)
	}
	return joined, nil
}

func remoteRelative(root, target string) (string, error) {
	rootParts := strings.Split(strings.Trim(path.Clean(root), "/"), "/")
	targetParts := strings.Split(strings.Trim(path.Clean(target), "/"), "/")
	if path.IsAbs(root) != path.IsAbs(target) || len(targetParts) < len(rootParts) {
		return "..", nil
	}
	for index := range rootParts {
		if rootParts[index] != targetParts[index] {
			return "..", nil
		}
	}
	return strings.Join(targetParts[len(rootParts):], "/"), nil
}

func joinLocalWithin(root, relative string) (string, error) {
	return joinLocalWithinFor(root, relative, runtime.GOOS == "windows")
}

func joinLocalWithinFor(root, relative string, windows bool) (string, error) {
	if filepath.IsAbs(relative) {
		return "", fmt.Errorf("%w: %s", ErrPathTraversal, relative)
	}
	joined := filepath.Join(root, localRelativePath(relative, windows))
	relativeToRoot, err := filepath.Rel(filepath.Clean(root), joined)
	if err != nil || relativeToRoot == ".." || strings.HasPrefix(relativeToRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrPathTraversal, relative)
	}
	return joined, nil
}

func pathDepth(relative string) int {
	cleaned := strings.Trim(path.Clean(relative), "/")
	if cleaned == "" || cleaned == "." {
		return 0
	}
	return strings.Count(cleaned, "/") + 1
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func isUnsupportedSFTP(err error) bool {
	var status *sftp.StatusError
	return errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported
}

const sftpStatusCodeNoSuchPath = 10

// IsPathNotFound reports a missing remote path across the error forms used by
// SFTP and SCP backends. Some SFTP servers use the v4-v6 NO_SUCH_PATH status
// even though pkg/sftp only exports the v3 NO_SUCH_FILE constant.
func IsPathNotFound(err error) bool {
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return true
	}
	var status *sftp.StatusError
	return errors.As(err, &status) &&
		(status.FxCode() == sftp.ErrSSHFxNoSuchFile || status.Code == sftpStatusCodeNoSuchPath)
}

func createDirectory(client Remote, remotePath string) error {
	if remotePath == "" {
		return fmt.Errorf("sftp: create directory requires a remote path")
	}
	creator, ok := client.(remoteDirectoryCreator)
	if !ok {
		return fmt.Errorf("sftp: create directory is not supported by the remote")
	}
	err := creator.Mkdir(remotePath)
	if err != nil {
		if linker, ok := client.(remoteLinker); ok {
			if _, statErr := linker.Lstat(remotePath); statErr == nil {
				return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
			}
		} else if _, statErr := client.ReadDir(remotePath); statErr == nil {
			return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
		}
	}
	return err
}

func createFile(client Remote, remotePath string) error {
	if remotePath == "" {
		return fmt.Errorf("sftp: create file requires a remote path")
	}
	if linker, ok := client.(remoteLinker); ok {
		if _, statErr := linker.Lstat(remotePath); statErr == nil {
			return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
		}
	} else if _, statErr := client.ReadDir(remotePath); statErr == nil {
		return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
	}
	if fileCreator, ok := client.(interface{ CreateFile(string) error }); ok {
		err := fileCreator.CreateFile(remotePath)
		if err != nil {
			// The path appeared after the check above: that is an existing
			// destination, not a failure of the server.
			if linker, ok := client.(remoteLinker); ok {
				if _, statErr := linker.Lstat(remotePath); statErr == nil {
					return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
				}
			}
		}
		return err
	}
	creator, ok := client.(remoteCreator)
	if !ok {
		return fmt.Errorf("sftp: create file is not supported by the remote")
	}
	file, err := creator.Create(remotePath)
	if err != nil {
		if linker, ok := client.(remoteLinker); ok {
			if _, statErr := linker.Lstat(remotePath); statErr == nil {
				return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
			}
		}
		return err
	}
	return file.Close()
}

func createDirectories(client Remote, remotePath string) error {
	if remotePath == "" {
		return errors.New("sftp: create directories requires a remote path")
	}
	if creator, ok := client.(interface{ MkdirAll(string) error }); ok {
		err := creator.MkdirAll(remotePath)
		if err != nil {
			if linker, ok := client.(remoteLinker); ok {
				if _, statErr := linker.Lstat(remotePath); statErr == nil {
					return fmt.Errorf("%w: %s", ErrDestinationExists, remotePath)
				}
			}
		}
		return err
	}
	// SCP and minimal backends can still create a tree using their existing
	// directory primitives. Permission and non-directory errors are never
	// treated as missing paths, and existing entries are not replaced.
	var missing []string
	for current := path.Clean(remotePath); ; current = path.Dir(current) {
		if _, err := client.ReadDir(current); err == nil {
			break
		} else {
			if !IsPathNotFound(err) || path.Dir(current) == current {
				return err
			}
		}
		missing = append(missing, current)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := createDirectory(client, missing[i]); err != nil {
			if _, check := client.ReadDir(missing[i]); check != nil {
				return err
			}
		}
	}
	return nil
}

func rename(client Remote, oldPath, newPath string) error {
	if oldPath == "" || newPath == "" {
		return fmt.Errorf("sftp: rename requires source and destination paths")
	}
	renamer, ok := client.(remoteRenamer)
	if !ok {
		return fmt.Errorf("sftp: rename is not supported by the remote")
	}
	return renamer.Rename(oldPath, newPath)
}

// PartialRemoveError says a forced removal deleted what it could, but could not
// delete every entry. Failed counts entries, not only the top-level paths the
// caller selected.
type PartialRemoveError struct {
	Failed int
	First  error
}

func (err *PartialRemoveError) Error() string {
	if err.First == nil {
		return fmt.Sprintf("sftp: %d items could not be removed", err.Failed)
	}
	return fmt.Sprintf("sftp: %d items could not be removed: %v", err.Failed, err.First)
}

func (err *PartialRemoveError) Unwrap() error { return err.First }

// errRemoveLimit stops a tree walk that is larger than the worker will delete.
// Even a forced removal must not keep walking an unbounded tree or a loop.
var errRemoveLimit = errors.New("sftp: removal tree is too large")

// IsFatalRemoveError reports whether a removal error must stop a forced queue:
// cancellation, a path that escaped the selected tree, or the work limit.
func IsFatalRemoveError(err error) bool {
	return errors.Is(err, ErrCanceled) || errors.Is(err, ErrPathTraversal) || errors.Is(err, errRemoveLimit)
}

func removeFile(client Remote, remotePath string, force bool) (bool, error) {
	if remotePath == "" {
		return false, fmt.Errorf("sftp: remove file requires a remote path")
	}
	remover, ok := client.(remoteFileRemover)
	if !ok {
		return false, fmt.Errorf("sftp: remove file is not supported by the remote")
	}
	err := remover.Remove(remotePath)
	if err == nil {
		return true, nil
	}
	// rm -f treats a path that is already gone as removed. The row still has
	// to leave the listing, and the caller has nothing left to retry.
	if force && IsPathNotFound(err) {
		return true, nil
	}
	return false, err
}

// maxRemoveDepth bounds the tree a directory removal walks. A server that
// reported a folder as its own child, or a mount that loops, would otherwise
// recurse until the stack ran out.
const maxRemoveDepth = 96

// removeDirectory deletes a folder with everything in it. SFTP's own remove is a
// plain rmdir and refuses a folder that is not empty, so the tree is walked here:
// each folder on the way down is listed, its files are removed, its folders are
// emptied the same way, and the folder itself goes last.
//
// A normal removal stops at the first failure. A forced one keeps going and
// returns a PartialRemoveError that says how many entries were left behind.
func (worker *Worker) removeDirectory(client Remote, remotePath string, force bool, generation, epoch uint64) (int, error) {
	if remotePath == "" {
		return 0, fmt.Errorf("sftp: remove directory requires a remote path")
	}
	// What was asked for may be a link to a folder: a listing of it would be the
	// listing of the folder it points at, and emptying that is not what the user
	// chose. Only the link goes. A remote that cannot tell a link from a folder,
	// or fails to say, does not get the benefit of the doubt: nothing is walked.
	linker, ok := client.(remoteLinker)
	if !ok {
		return 0, fmt.Errorf("sftp: remove directory is not supported by the remote")
	}
	info, err := linker.Lstat(remotePath)
	if err != nil {
		if force && IsPathNotFound(err) {
			return 1, nil
		}
		return 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		removed, err := removeFile(client, remotePath, force)
		if removed {
			worker.noteRemoved()
			return 1, err
		}
		return 0, err
	}
	remover, ok := client.(remoteDirectoryRemover)
	if !ok {
		return 0, fmt.Errorf("sftp: remove directory is not supported by the remote")
	}
	removed, failed, firstErr := worker.removeTree(client, remotePath, remover, generation, epoch, force)
	if firstErr != nil && IsFatalRemoveError(firstErr) {
		return removed, firstErr
	}
	if failed > 0 && force {
		return removed, &PartialRemoveError{Failed: failed, First: firstErr}
	}
	if firstErr != nil {
		return removed, firstErr
	}
	return removed, nil
}

// removeInFlight is how many removal round trips run at once. Removing a file
// is one SFTP request, so a tree of thousands of entries one at a time costs
// that many round trips: a Nuxt .output of 7,000 entries took minutes over a
// 50 ms link while the panel showed only "Deleting". SFTP is a request-id
// protocol and every mature client pipelines these requests; the count is the
// one a directory upload already uses.
const removeInFlight = uploadFilesInFlight

// removalRun is the shared state of the pipelined removal of one tree. A forced
// run counts every failure and keeps going; a normal one stops starting new
// requests at the first failure, and requests already sent still finish.
type removalRun struct {
	worker     *Worker
	generation uint64
	epoch      uint64 // the removal epoch the run was asked for under
	force      bool
	inFlight   int

	mu       sync.Mutex
	removed  int
	failed   int
	firstErr error
	stopped  bool
}

func (run *removalRun) noteLocked(err error) bool {
	if err == nil {
		return false
	}
	if run.firstErr == nil {
		run.firstErr = err
	}
	if !run.force || IsFatalRemoveError(err) {
		run.stopped = true
	}
	return run.stopped
}

func (run *removalRun) halted() bool {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.stopped
}

// abort ends the run for a reason that is not one entry's failure.
func (run *removalRun) abort(err error) {
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.firstErr == nil {
		run.firstErr = err
	}
	run.stopped = true
}

// removalOutcome is what one call of removalRun.each did to its entry.
type removalOutcome int

const (
	removalPending removalOutcome = iota // nothing was removed or refused: a folder was only read
	removalDone                          // the entry left the server
	removalFailed                        // the entry stayed
)

// each calls do for every index below n with up to inFlight calls at once. do
// reports what became of the entry and why when it failed.
func (run *removalRun) each(n int, do func(index int) (removalOutcome, error)) {
	workers := min(run.inFlight, n)
	if workers == 0 {
		return
	}
	indexes := make(chan int)
	var group sync.WaitGroup
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for index := range indexes {
				// A tree of any size is started and stopped by the user, so the
				// run asks between entries rather than finishing what it no
				// longer wants.
				if run.worker.canceled(run.generation) || run.worker.removalCanceled(run.epoch) {
					run.abort(ErrCanceled)
					continue
				}
				if run.halted() {
					continue
				}
				outcome, err := do(index)
				run.mu.Lock()
				switch outcome {
				case removalDone:
					run.removed++
					run.worker.noteRemoved()
				case removalFailed:
					run.failed++
				}
				run.noteLocked(err)
				run.mu.Unlock()
			}
		}()
	}
	for index := range n {
		indexes <- index
	}
	close(indexes)
	group.Wait()
}

// removeTree removes a folder and everything in it. The tree is read first,
// level by level; then every file goes, and then the folders from the deepest
// level up, each level only after the one below it is gone, so a folder is
// removed after everything inside it. Within one step the requests are
// pipelined. removed and failed count entries that left the server and entries
// that could not; a normal removal stops at the first failure.
//
// Reading the whole tree before deleting also means a tree that is too large,
// too deep or holds an unsafe name is refused with nothing deleted.
func (worker *Worker) removeTree(client Remote, root string, remover remoteDirectoryRemover, generation, epoch uint64, force bool) (removed int, failed int, firstErr error) {
	inFlight := removeInFlight
	if IsSCP(client) {
		// Each SCP operation is an exec channel of its own, and a server
		// allows only a few sessions; running them in parallel would fail.
		inFlight = 1
	}
	run := &removalRun{worker: worker, generation: generation, epoch: epoch, force: force, inFlight: inFlight}
	var (
		files  []string
		levels [][]string // folders by depth, the root first
		items  int
	)
	level := []string{root}
	for depth := 0; len(level) > 0 && !run.halted(); depth++ {
		if depth > maxRemoveDepth {
			run.abort(fmt.Errorf("%w: %s is nested deeper than %d folders", errRemoveLimit, root, maxRemoveDepth))
			break
		}
		var (
			next   []string
			listed = make([]string, 0, len(level))
			nextMu sync.Mutex
		)
		run.each(len(level), func(index int) (removalOutcome, error) {
			folder := level[index]
			infos, err := client.ReadDir(folder)
			if err != nil {
				if IsPathNotFound(err) {
					// It vanished under us: there is nothing left to remove, and
					// the already-gone folder is one entry the removal does not
					// have to retry.
					return removalDone, nil
				}
				// The folder cannot be read, so what is in it is unknown. Report
				// why it could not be listed, not the server's "not empty" to
				// removing it anyway, and lead with the cause so a status line
				// that cuts the long path still shows it. An empty folder that
				// merely cannot be listed goes.
				if removeErr := remover.RemoveDirectory(folder); removeErr != nil {
					return removalFailed, fmt.Errorf("sftp: %w, cannot list %s", err, folder)
				}
				return removalDone, nil
			}
			var children, folders []string
			for _, info := range infos {
				if info == nil {
					continue
				}
				name := info.Name()
				if !safeRemoteName(name) {
					return removalFailed, fmt.Errorf("%w: %q", ErrPathTraversal, name)
				}
				child := path.Join(folder, name)
				// A link is removed as a link, never followed: its target is elsewhere.
				if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
					folders = append(folders, child)
				} else {
					children = append(children, child)
				}
			}
			nextMu.Lock()
			defer nextMu.Unlock()
			items += len(children) + len(folders)
			if items > maxTransferItems {
				return removalFailed, fmt.Errorf("%w: %s holds more than %d items", errRemoveLimit, root, maxTransferItems)
			}
			files = append(files, children...)
			next = append(next, folders...)
			listed = append(listed, folder)
			return removalPending, nil
		})
		levels = append(levels, listed)
		level = next
	}
	if run.halted() {
		return run.removed, run.failed, run.firstErr
	}
	run.each(len(files), func(index int) (removalOutcome, error) {
		removed, err := removeFile(client, files[index], force)
		if removed {
			return removalDone, err
		}
		return removalFailed, err
	})
	for depth := len(levels) - 1; depth >= 0 && !run.halted(); depth-- {
		folders := levels[depth]
		run.each(len(folders), func(index int) (removalOutcome, error) {
			if err := remover.RemoveDirectory(folders[index]); err != nil {
				return removalFailed, err
			}
			return removalDone, nil
		})
	}
	return run.removed, run.failed, run.firstErr
}

func chmod(client Remote, remotePath string, mode os.FileMode) error {
	if remotePath == "" {
		return fmt.Errorf("sftp: chmod requires a remote path")
	}
	changer, ok := client.(remoteChmod)
	if !ok {
		return fmt.Errorf("sftp: chmod is not supported by the remote")
	}
	return changer.Chmod(remotePath, mode)
}

// PartialChmodError says a permission change applied to some entries but not
// others. Failed counts entries, including every entry below a selected folder
// that a recursive walk could not change.
type PartialChmodError struct {
	Failed int
	First  error
}

func (err *PartialChmodError) Error() string {
	if err.First == nil {
		return fmt.Sprintf("sftp: permissions could not be changed for %d items", err.Failed)
	}
	return fmt.Sprintf("sftp: permissions could not be changed for %d items: %v", err.Failed, err.First)
}

func (err *PartialChmodError) Unwrap() error { return err.First }

// errChmodLimit stops a recursive permission change that is too deep or holds
// too many entries, just as a bounded removal must not walk an endless tree.
var errChmodLimit = errors.New("sftp: permission change tree is too large")

func (worker *Worker) chmodSelection(client Remote, paths []string, mode os.FileMode, recursive bool, generation uint64) (changed, failed int, err error) {
	items := 0
	var firstErr error
	for _, remotePath := range paths {
		if worker.canceled(generation) {
			return changed, failed, ErrCanceled
		}
		pathChanged, pathFailed, pathErr := worker.chmodPath(client, remotePath, mode, recursive, generation, &items)
		changed += pathChanged
		failed += pathFailed
		if pathErr == nil {
			continue
		}
		if errors.Is(pathErr, ErrCanceled) || errors.Is(pathErr, ErrPathTraversal) || errors.Is(pathErr, errChmodLimit) {
			return changed, failed, pathErr
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", remotePath, pathErr)
		}
	}
	if failed > 0 {
		return changed, failed, &PartialChmodError{Failed: failed, First: firstErr}
	}
	return changed, failed, nil
}

// chmodPath changes one selected path, walking plain folders below it when
// recursive is set. Links are neither changed nor followed in that mode: chmod
// follows a link on servers without lsetstat, and walking one could leave the
// selected tree. A non-recursive selection keeps the single chmod behavior.
func (worker *Worker) chmodPath(client Remote, remotePath string, mode os.FileMode, recursive bool, generation uint64, items *int) (changed, failed int, firstErr error) {
	if remotePath == "" {
		return 0, 1, fmt.Errorf("sftp: chmod requires a remote path")
	}
	if !recursive {
		if err := chmod(client, remotePath, mode); err != nil {
			return 0, 1, err
		}
		return 1, 0, nil
	}
	linker, ok := client.(remoteLinker)
	if !ok {
		return 0, 1, fmt.Errorf("sftp: recursive permission change is not supported by the remote")
	}
	info, err := linker.Lstat(remotePath)
	if err != nil {
		return 0, 1, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return 0, 0, nil
	}
	if !info.IsDir() {
		if err := chmod(client, remotePath, mode); err != nil {
			return 0, 1, err
		}
		return 1, 0, nil
	}
	return worker.chmodTree(client, remotePath, mode, generation, 0, items)
}

// chmodTree changes a directory and every entry below it. Its caller has
// already established that the root is a plain directory; ReadDir gives the
// same distinction for every child, so the walk never follows a link.
func (worker *Worker) chmodTree(client Remote, remotePath string, mode os.FileMode, generation uint64, depth int, items *int) (changed, failed int, firstErr error) {
	if depth > maxRemoveDepth {
		return 0, 1, fmt.Errorf("%w: %s is nested deeper than %d folders", errChmodLimit, remotePath, maxRemoveDepth)
	}
	if worker.canceled(generation) {
		return 0, 0, ErrCanceled
	}
	infos, err := client.ReadDir(remotePath)
	if err != nil {
		return 0, 1, err
	}
	for _, info := range infos {
		if info == nil {
			continue
		}
		if worker.canceled(generation) {
			return changed, failed, ErrCanceled
		}
		name := info.Name()
		if !safeRemoteName(name) {
			return changed, failed, fmt.Errorf("%w: %q", ErrPathTraversal, name)
		}
		*items++
		if *items > maxTransferItems {
			return changed, failed, fmt.Errorf("%w: %s holds more than %d items", errChmodLimit, remotePath, maxTransferItems)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		child := path.Join(remotePath, name)
		if info.IsDir() {
			childChanged, childFailed, childErr := worker.chmodTree(client, child, mode, generation, depth+1, items)
			changed += childChanged
			failed += childFailed
			if childErr != nil {
				if errors.Is(childErr, ErrCanceled) || errors.Is(childErr, ErrPathTraversal) || errors.Is(childErr, errChmodLimit) {
					return changed, failed, childErr
				}
				if firstErr == nil {
					firstErr = childErr
				}
			}
			continue
		}
		if err := chmod(client, child, mode); err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		changed++
	}
	if worker.canceled(generation) {
		return changed, failed, ErrCanceled
	}
	// Restrict the folder only after its children are done: a mode such as 600
	// removes the access needed to list or enter it for the rest of the walk.
	if err := chmod(client, remotePath, mode); err != nil {
		failed++
		if firstErr == nil {
			firstErr = err
		}
	} else {
		changed++
	}
	return changed, failed, firstErr
}

// chown resolves the user and group the caller named and changes one path's
// owner. SFTP carries ids, not names, so a name is looked up in the account
// files the listing already read; a numeric id needs no lookup.
func (worker *Worker) chown(client Remote, remotePath, owner, group string, generation uint64) error {
	if remotePath == "" {
		return fmt.Errorf("sftp: chown requires a remote path")
	}
	if owner == "" || group == "" {
		return fmt.Errorf("sftp: chown requires an owner and a group")
	}
	changer, ok := client.(remoteChown)
	if !ok {
		return fmt.Errorf("sftp: ownership is not supported by the remote")
	}
	ids := worker.idNames(client)
	uid, err := namedRequestID(ids.Users, owner, "user")
	if err != nil {
		return err
	}
	gid, err := namedRequestID(ids.Groups, group, "group")
	if err != nil {
		return err
	}
	if worker.canceled(generation) {
		return ErrCanceled
	}
	return changer.Chown(remotePath, uid, gid)
}

// namedRequestID accepts a numeric id as typed, or the name the account file
// lists for it.
func namedRequestID(names map[uint32]string, value, kind string) (uint32, error) {
	if id, err := strconv.ParseUint(value, 10, 32); err == nil {
		return uint32(id), nil
	}
	for id, name := range names {
		if name == value {
			return id, nil
		}
	}
	return 0, fmt.Errorf("sftp: the server has no %s named %q", kind, value)
}

func symlink(client Remote, linkPath, target string) error {
	links, ok := client.(remoteLinks)
	if !ok {
		return fmt.Errorf("sftp: symbolic links are not supported by the remote")
	}
	if target == "" || linkPath == "" {
		return fmt.Errorf("sftp: a symbolic link needs a name and a target")
	}
	return links.Symlink(target, linkPath)
}

// Removing a folder refuses to walk a remote that cannot tell a link from a
// folder, so both backends must be able to.
var (
	_ remoteLinker = remote{}
	_ remoteLinker = (*scpRemote)(nil)
)

// zipEntry is one folder, file, or symbolic link packed by downloadZip.
type zipEntry struct {
	path string
	name string
	info os.FileInfo
	link string
}

// downloadZip writes a remote folder into next.sink as a zip archive. The
// archive keeps the folder's own name at its root, mirrors its subfolders and
// stores empty folders too. The archive is committed only after every entry
// copied; a stopped or failed copy returns an error and the page discards the
// partial sink.
func (worker *Worker) downloadZip(client Remote, next request, generation uint64, skipped *UploadSkips) (files int, bytes int64, resumed int64, err error) {
	symlinkMode := worker.getSymlinkMode()
	scanner, _ := client.(remoteScanner)
	rootPath := next.remote
	rootName := path.Base(strings.TrimSuffix(next.remote, "/"))
	if rootName == "" || rootName == "." || rootName == "/" {
		rootName = "download"
	}
	var rootInfo os.FileInfo
	var entries []zipEntry
	if scanner != nil {
		linfo, exists, lerr := remoteLstat(scanner, next.remote)
		if lerr != nil {
			return 0, 0, 0, lerr
		}
		if !exists {
			return 0, 0, 0, os.ErrNotExist
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			switch symlinkMode {
			case SymlinkSkip:
				worker.setTotals(next.id, 1, 0)
				if skipped != nil {
					skipped.Files++
					worker.setSkipped(next.id, *skipped)
				}
				worker.setProgress(next.id, 1, 0, 0)
				return 1, 0, 0, nil
			case SymlinkFollow:
				resolved, targetInfo, resolveErr := resolveRemoteSymlink(scanner, next.remote)
				if resolveErr != nil {
					return 0, 0, 0, resolveErr
				}
				rootPath = resolved
				rootInfo = targetInfo
			default: // SymlinkPreserve
				target, supported, readErr := readRemoteLink(client, next.remote)
				if !supported {
					return 0, 0, 0, fmt.Errorf("%w: %s", ErrSymbolicLink, next.remote)
				}
				if readErr != nil {
					return 0, 0, 0, readErr
				}
				entries = []zipEntry{{path: next.remote, name: rootName, info: linfo, link: target}}
			}
		} else {
			rootInfo = linfo
		}
	} else {
		rootInfo, err = statRemote(client, next.remote)
		if err != nil {
			return 0, 0, 0, err
		}
	}
	if len(entries) == 0 {
		if !rootInfo.IsDir() {
			return 0, 0, 0, fmt.Errorf("sftp: %s is not a folder", next.remote)
		}
		rootCanonical := path.Clean(rootPath)
		if scanner != nil {
			rootCanonical = canonicalRemotePath(scanner, rootPath)
		}
		entries = append(entries, zipEntry{path: rootPath, name: rootName + "/", info: rootInfo})
		var walk func(directory, relative string, depth int, ancestors []string) error
		walk = func(directory, relative string, depth int, ancestors []string) error {
			if depth > maxTransferDepth {
				return fmt.Errorf("sftp: folder is nested deeper than %d levels", maxTransferDepth)
			}
			list, readErr := client.ReadDir(directory)
			if readErr != nil {
				return readErr
			}
			for _, info := range list {
				name := info.Name()
				if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
					continue
				}
				childPath := path.Join(directory, name)
				childName := relative + "/" + name
				if info.Mode()&os.ModeSymlink != 0 {
					switch symlinkMode {
					case SymlinkSkip:
						continue
					case SymlinkFollow:
						var (
							resolved   string
							targetInfo os.FileInfo
							resolveErr error
						)
						if scanner != nil {
							resolved, targetInfo, resolveErr = resolveRemoteSymlink(scanner, childPath)
						} else {
							targetInfo, resolveErr = statRemote(client, childPath)
							resolved = childPath
						}
						if resolveErr != nil {
							if isRemoteBrokenLinkError(resolveErr) || errors.Is(resolveErr, ErrSymlinkLoop) {
								continue
							}
							return resolveErr
						}
						if targetInfo.IsDir() {
							targetCanonical := path.Clean(resolved)
							if scanner != nil {
								targetCanonical = canonicalRemotePath(scanner, resolved)
							}
							if isRemoteCycleTarget(ancestors, targetCanonical) {
								continue
							}
							entries = append(entries, zipEntry{path: resolved, name: childName + "/", info: targetInfo})
							if err := walk(resolved, childName, depth+1, append(slices.Clone(ancestors), targetCanonical)); err != nil {
								return err
							}
							continue
						}
						if !targetInfo.Mode().IsRegular() {
							continue
						}
						entries = append(entries, zipEntry{path: resolved, name: childName, info: targetInfo})
						continue
					default: // SymlinkPreserve
						target, supported, readErr := readRemoteLink(client, childPath)
						if !supported {
							return fmt.Errorf("%w: %s", ErrSymbolicLink, childPath)
						}
						if readErr != nil {
							return readErr
						}
						entries = append(entries, zipEntry{path: childPath, name: childName, info: info, link: target})
						continue
					}
				}
				if info.IsDir() {
					entries = append(entries, zipEntry{path: childPath, name: childName + "/", info: info})
					childCanonical := path.Join(ancestors[len(ancestors)-1], name)
					if err := walk(childPath, childName, depth+1, append(slices.Clone(ancestors), childCanonical)); err != nil {
						return err
					}
					continue
				}
				if !info.Mode().IsRegular() {
					continue
				}
				entries = append(entries, zipEntry{path: childPath, name: childName, info: info})
			}
			return nil
		}
		if err := walk(rootPath, rootName, 1, []string{rootCanonical}); err != nil {
			return 0, 0, 0, err
		}
	}
	var totalSize int64
	fileCount := 0
	for _, entry := range entries {
		if !entry.info.IsDir() && entry.link == "" {
			totalSize += entry.info.Size()
			fileCount++
		}
	}
	worker.setTotals(next.id, fileCount, totalSize)
	archive := zip.NewWriter(next.sink)
	for _, entry := range entries {
		if worker.stopped(generation, next.id) {
			return files, bytes, 0, ErrCanceled
		}
		header, headerErr := zip.FileInfoHeader(entry.info)
		if headerErr != nil {
			return files, bytes, 0, headerErr
		}
		header.Name = entry.name
		if entry.link != "" {
			header.Method = zip.Store
			header.SetMode(os.ModeSymlink | 0o777)
			writer, createErr := archive.CreateHeader(header)
			if createErr != nil {
				return files, bytes, 0, createErr
			}
			if _, err := io.WriteString(writer, entry.link); err != nil {
				return files, bytes, 0, err
			}
			continue
		}
		if entry.info.IsDir() {
			header.Method = zip.Store
			if _, err := archive.CreateHeader(header); err != nil {
				return files, bytes, 0, err
			}
			continue
		}
		header.Method = zip.Deflate
		writer, createErr := archive.CreateHeader(header)
		if createErr != nil {
			return files, bytes, 0, createErr
		}
		source, openErr := client.Open(entry.path)
		if openErr != nil {
			return files, bytes, 0, openErr
		}
		written, copyErr := copyStoppable(worker, generation, next.id, writer, source)
		source.Close()
		bytes += written
		if copyErr != nil {
			return files, bytes, 0, copyErr
		}
		files++
		worker.setProgress(next.id, files, bytes, 0)
	}
	if err := archive.Close(); err != nil {
		return files, bytes, 0, err
	}
	return files, bytes, 0, nil
}

// copyStoppable copies a remote file into the archive until EOF, a read or
// write error, or a canceled transfer.
func copyStoppable(worker *Worker, generation, id uint64, destination io.Writer, source io.Reader) (int64, error) {
	buffer := make([]byte, 32*1024)
	var total int64
	for {
		if worker.stopped(generation, id) {
			return total, ErrCanceled
		}
		n, readErr := source.Read(buffer)
		if n > 0 {
			written, writeErr := destination.Write(buffer[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}
