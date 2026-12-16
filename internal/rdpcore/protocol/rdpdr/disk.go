package rdpdr

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// Windows FILETIME epoch: January 1, 1601 UTC
// Difference between Unix epoch (1970-01-01) and Windows epoch (1601-01-01) in 100ns intervals.
const windowsEpochDiff = 116444736000000000

// maxReadLength bounds the data one read request returns. The server's Length
// is untrusted: upstream allocated whatever it asked for, up to 4 GiB. A
// shorter read is a valid answer. Motty.
const maxReadLength = 16 << 20

// errNotADirectory is returned when FILE_DIRECTORY_FILE names a file. Motty:
// upstream built a fresh errors.New("not a directory") and compared it with
// errors.Is, which never matched, so the server got STATUS_UNSUCCESSFUL.
var errNotADirectory = errors.New("not a directory")

// DiskDevice represents a redirected local directory.
//
// Motty: every path is opened through an os.Root, which confines it, symlinks
// included, to the shared directory at the moment of the system call.
// Upstream resolved symlinks with filepath.EvalSymlinks and then opened the
// path by name, so a link swapped in between could lead outside the share,
// and a path whose parent did not exist yet was checked only lexically.
type DiskDevice struct {
	id       uint32
	name     string
	root     *os.Root // nil when the directory could not be opened
	dir      string   // the shared directory, for its volume's free space
	readOnly bool
	log      *slog.Logger

	mu      sync.Mutex
	files   map[uint32]*openFile
	nextID  uint32
	readBuf []byte // reusable read buffer (avoids per-read allocation)
	closed  bool   // Close was called: no file is kept open any more
}

// openFile tracks an open file handle.
type openFile struct {
	f             *os.File
	path          string // slash-separated, relative to the root ("." is the root)
	flag          int    // the flags f was opened with, to reopen it after a rename
	isDir         bool
	deleteOnClose bool
	// rwErr is why the file opened read-only after read-write failed, nil
	// otherwise. Motty.
	rwErr error

	// Directory enumeration state
	dirEntries []fs.DirEntry
	dirIndex   int
	dirPattern string
	dirStarted bool
}

// ID returns the device ID.
func (d *DiskDevice) ID() uint32 { return d.id }

// Type returns DeviceTypeDisk.
func (d *DiskDevice) Type() uint32 { return DeviceTypeDisk }

// Name returns the device display name.
func (d *DiskDevice) Name() string { return d.name }

// HandleIRP dispatches an I/O request to the appropriate handler.
func (d *DiskDevice) HandleIRP(h *Handler, req *IORequest) {
	switch req.MajorFn {
	case IrpCreate:
		d.handleCreate(h, req)
	case IrpClose:
		d.handleClose(h, req)
	case IrpRead:
		d.handleRead(h, req)
	case IrpWrite:
		d.handleWrite(h, req)
	case IrpQueryInfo:
		d.handleQueryInfo(h, req)
	case IrpSetInfo:
		d.handleSetInfo(h, req)
	case IrpQueryVolume:
		d.handleQueryVolumeInfo(h, req)
	case IrpDirControl:
		switch req.MinorFn {
		case IrpMnQueryDir:
			d.handleQueryDirectory(h, req)
		case IrpMnNotifyDir:
			var notifyOut [4]byte
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, notifyOut[:])
		default:
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, emptyResponse(req.MajorFn))
		}
	case IrpLockControl:
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, emptyResponse(req.MajorFn))
	case IrpDeviceControl:
		var ioCtl uint32
		if len(req.Payload) >= 12 {
			ioCtl = binary.LittleEndian.Uint32(req.Payload[8:12])
			d.log.LogAttrs(context.Background(), slog.LevelDebug, "DeviceControl",
				slog.String("ioctl", fmt.Sprintf("0x%X", ioCtl)),
				slog.Int("fileID", int(req.FileID)))
		}
		var ctlOut [4]byte // OutputBufferLength = 0
		switch ioCtl {
		case 0x900A8: // FSCTL_GET_REPARSE_POINT — not a reparse point
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotAReparsePoint, ctlOut[:])
		default:
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, ctlOut[:])
		}
	default:
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, emptyResponse(req.MajorFn))
	}
}

// NewDiskDevice creates a new disk device.
func NewDiskDevice(id uint32, name, localPath string, readOnly bool, log *slog.Logger) *DiskDevice {
	log = log.With("device", name)
	root, err := os.OpenRoot(localPath)
	if err != nil {
		// The drive is still announced; every open on it fails.
		log.LogAttrs(context.Background(), slog.LevelWarn, "shared directory unavailable", slog.Any("err", err))
		root = nil
	}
	return &DiskDevice{
		id:       id,
		name:     name,
		root:     root,
		dir:      localPath,
		readOnly: readOnly,
		log:      log,
		files:    make(map[uint32]*openFile),
		nextID:   1,
	}
}

// Close closes every file the server has open on the drive, and the drive's
// root. Motty.
func (d *DiskDevice) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	for id, of := range d.files {
		if of.f != nil {
			of.f.Close()
		}
		delete(d.files, id)
	}
	if d.root != nil {
		d.root.Close()
	}
}

// writeAccess is the access (MS-SMB2 2.2.13.1.1) that needs a file
// writable: FILE_WRITE_DATA, FILE_APPEND_DATA, FILE_WRITE_EA, GENERIC_ALL and
// GENERIC_WRITE. Motty.
const writeAccess uint32 = 0x00000002 | 0x00000004 | 0x00000010 | 0x10000000 | 0x40000000

// maxNameLength is the longest file name a search pattern may be (MS-FSCC:
// 255 characters). Motty.
const maxNameLength = 255

// The allocation unit the drive reports: 8 sectors of 512 bytes.
const (
	sectorsPerUnit = 8
	bytesPerSector = 512
	unitBytes      = sectorsPerUnit * bytesPerSector
)

// volumeUnits is the size and free space of the shared directory's volume in
// allocation units. Motty: upstream reported a fixed 4 GiB with 2 GiB free (its
// comments said 1 TB), so Windows refused to copy anything larger onto the
// drive. Where the space cannot be read, a large volume is reported.
func (d *DiskDevice) volumeUnits() (total, free uint64) {
	if totalBytes, freeBytes, ok := diskSpace(d.dir); ok {
		return totalBytes / unitBytes, freeBytes / unitBytes
	}
	return 1 << 40 / unitBytes, 1 << 39 / unitBytes
}

// resolvePath maps an RDP-style path (either separator) to a slash-separated
// path relative to the root, "." for the root itself. It refuses "." and ".."
// components; the root confines the rest. Motty: Windows clients get ':' (an
// alternate data stream) refused too.
func (d *DiskDevice) resolvePath(rdpPath string) (string, bool) {
	p := strings.ReplaceAll(rdpPath, "\\", "/")
	var parts []string
	for _, part := range strings.Split(p, "/") {
		switch {
		case part == "":
			continue
		case part == "." || part == "..":
			return "", false
		case runtime.GOOS == "windows" && strings.ContainsRune(part, ':'):
			return "", false
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return ".", true
	}
	return path.Join(parts...), true
}

// allocFileID returns the next available file handle ID.
// Caller must hold d.mu.
func (d *DiskDevice) allocFileID() uint32 {
	id := d.nextID
	d.nextID++
	return id
}

// handleCreate processes IRP_MJ_CREATE.
func (d *DiskDevice) handleCreate(h *Handler, req *IORequest) {
	// DR_CREATE_RSP always requires FileId(4) + Information(1) even on error
	var createOut [5]byte

	// MS-RDPEFS 2.2.1.4.1: DR_CREATE_REQ
	// desiredAccess(4) + allocationSize(8) + fileAttributes(4) + sharedAccess(4) +
	// createDisposition(4) + createOptions(4) + pathLength(4) + path(variable)
	if len(req.Payload) < 32 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, createOut[:])
		return
	}

	desiredAccess := binary.LittleEndian.Uint32(req.Payload[0:4])
	// allocationSize at [4:12]
	// fileAttributes at [12:16]
	// sharedAccess at [16:20]
	createDisposition := binary.LittleEndian.Uint32(req.Payload[20:24])
	createOptions := binary.LittleEndian.Uint32(req.Payload[24:28])
	pathLen := binary.LittleEndian.Uint32(req.Payload[28:32])

	if uint32(len(req.Payload)-32) < pathLen {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, createOut[:])
		return
	}

	rdpPath := decodeUTF16LE(req.Payload[32 : 32+pathLen])

	d.log.LogAttrs(context.Background(), slog.LevelDebug, "Create",
		slog.String("path", rdpPath),
		slog.String("desiredAccess", fmt.Sprintf("0x%X", desiredAccess)),
		slog.String("disposition", fmt.Sprintf("0x%X", createDisposition)),
		slog.String("options", fmt.Sprintf("0x%X", createOptions)),
		slog.Bool("deleteOnClose", createOptions&FileDeleteOnClose != 0))

	// Resolve path safely
	localPath, ok := d.resolvePath(rdpPath)
	if !ok {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusAccessDenied, createOut[:])
		return
	}
	if d.root == nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusObjectPathNotFound, createOut[:])
		return
	}

	isDir := createOptions&FileDirectoryFile != 0
	deleteOnClose := createOptions&FileDeleteOnClose != 0
	if deleteOnClose && d.readOnly {
		// Motty: upstream deleted the file at close even on a read-only drive.
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusAccessDenied, createOut[:])
		return
	}

	// When neither FILE_DIRECTORY_FILE nor FILE_NON_DIRECTORY_FILE is set,
	// detect the actual type from the filesystem (MS-FSCC behavior).
	if !isDir && createOptions&FileNonDirectoryFile == 0 {
		if fi, serr := d.root.Stat(localPath); serr == nil && fi.IsDir() {
			isDir = true
		}
	}

	// FILE_NON_DIRECTORY_FILE on a directory must fail with STATUS_FILE_IS_A_DIRECTORY.
	if createOptions&FileNonDirectoryFile != 0 {
		if fi, serr := d.root.Stat(localPath); serr == nil && fi.IsDir() {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusFileIsADirectory, createOut[:])
			return
		}
	}

	var f *os.File
	var info uint8
	var flag int
	var err, rwErr error

	if isDir {
		info, err = d.createDirectory(localPath, createDisposition)
		if err == nil {
			flag = os.O_RDONLY
			f, err = d.root.Open(localPath)
		}
	} else {
		// A file that cannot be opened read-write here (read-only, on a
		// read-only mount, in use) opens read-only only for a request that
		// will not write it. Motty.
		mayFallBack := desiredAccess&writeAccess == 0
		// A read-only file may still be deleted, as on Unix, where only its
		// directory decides: xrdp's rm never clears the attribute first.
		f, flag, info, err = d.createFile(localPath, createDisposition, mayFallBack, &rwErr)
		if err == nil && deleteOnClose && !d.deletable(localPath, rwErr) {
			f.Close()
			h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(rwErr), createOut[:])
			return
		}
	}

	if err != nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), createOut[:])
		return
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		f.Close()
		return
	}
	// Cap open file handles to prevent fd exhaustion from a buggy/malicious server.
	const maxOpenFiles = 4096
	if len(d.files) >= maxOpenFiles {
		d.mu.Unlock()
		f.Close()
		d.log.LogAttrs(context.Background(), slog.LevelWarn, "open file limit reached", slog.Int("limit", maxOpenFiles))
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusTooManyOpenedFiles, createOut[:])
		return
	}
	fileID := d.allocFileID()
	d.files[fileID] = &openFile{
		f:             f,
		path:          localPath,
		flag:          flag,
		isDir:         isDir,
		deleteOnClose: deleteOnClose,
		rwErr:         rwErr,
	}
	d.mu.Unlock()

	// Response: fileID(4) + information(1)
	binary.LittleEndian.PutUint32(createOut[0:4], fileID)
	createOut[4] = info
	h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, createOut[:])
}

// createDirectory handles directory creation for IRP_MJ_CREATE.
func (d *DiskDevice) createDirectory(path string, disposition uint32) (uint8, error) {
	switch disposition {
	case FileOpen:
		fi, err := d.root.Stat(path)
		if err != nil {
			return 0, err
		}
		if !fi.IsDir() {
			return 0, errNotADirectory
		}
		return FileOpened, nil
	case FileCreate:
		if d.readOnly {
			return 0, os.ErrPermission
		}
		if err := d.root.Mkdir(path, 0755); err != nil {
			return 0, err
		}
		return FileCreated, nil
	case FileOpenIf:
		fi, err := d.root.Stat(path)
		if err == nil && fi.IsDir() {
			return FileOpened, nil
		}
		if d.readOnly {
			return 0, os.ErrPermission
		}
		// Motty: Mkdir, not MkdirAll; a missing parent is an error, as on
		// Windows.
		if err := d.root.Mkdir(path, 0755); err != nil {
			return 0, err
		}
		return FileCreated, nil
	default:
		return FileOpened, nil
	}
}

// createFile handles file creation for IRP_MJ_CREATE. It returns the flags the
// file was opened with.
//
// rwErr, when not nil, receives why a read-only open was taken instead.
func (d *DiskDevice) createFile(path string, disposition uint32, mayFallBack bool, rwErr *error) (*os.File, int, uint8, error) {
	// open opens read-write, or read-only when that is refused and the
	// request may have a read-only file.
	open := func(flag int) (*os.File, int, error) {
		f, err := d.root.OpenFile(path, os.O_RDWR|flag, 0)
		if err == nil || !mayFallBack {
			return f, os.O_RDWR, err
		}
		if rwErr != nil {
			*rwErr = err
		}
		f, err = d.root.OpenFile(path, os.O_RDONLY, 0)
		return f, os.O_RDONLY, err
	}
	switch disposition {
	case FileOpen:
		f, flag, err := open(0)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, flag, FileOpened, nil
	case FileCreate:
		if d.readOnly {
			return nil, 0, 0, os.ErrPermission
		}
		f, err := d.root.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, os.O_RDWR, FileCreated, nil
	case FileOpenIf:
		if d.readOnly {
			f, err := d.root.Open(path)
			if err != nil {
				return nil, 0, 0, os.ErrPermission
			}
			return f, os.O_RDONLY, FileOpened, nil
		}
		_, err := d.root.Stat(path)
		if err == nil {
			// A file that is read-only here opens read-only, as with
			// FILE_OPEN, rather than refusing the open.
			f, flag, err := open(0)
			if err != nil {
				return nil, 0, 0, err
			}
			return f, flag, FileOpened, nil
		}
		f, err := d.root.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, os.O_RDWR, FileCreated, nil
	case FileOverwrite, FileOverwriteIf:
		if d.readOnly {
			return nil, 0, 0, os.ErrPermission
		}
		flag := os.O_RDWR | os.O_TRUNC
		if disposition == FileOverwriteIf {
			// Motty: FILE_OVERWRITE needs the file to exist; upstream
			// created it.
			flag |= os.O_CREATE
		}
		f, err := d.root.OpenFile(path, flag, 0644)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, os.O_RDWR, FileOverwritten, nil
	case FileSupersede:
		if d.readOnly {
			return nil, 0, 0, os.ErrPermission
		}
		_ = d.root.Remove(path)
		f, err := d.root.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, os.O_RDWR, FileSuperseded, nil
	default:
		f, flag, err := open(0)
		if err != nil {
			return nil, 0, 0, err
		}
		return f, flag, FileOpened, nil
	}
}

// handleClose processes IRP_MJ_CLOSE.
func (d *DiskDevice) handleClose(h *Handler, req *IORequest) {
	d.mu.Lock()
	of, ok := d.files[req.FileID]
	if ok {
		delete(d.files, req.FileID)
	}
	d.mu.Unlock()

	if ok {
		// Motty: the deletion runs even when the handle has lost its file
		// (a reopen after a rename failed); upstream skipped it then.
		if of.f != nil {
			of.f.Close()
		}
		d.log.LogAttrs(context.Background(), slog.LevelDebug, "Close",
			slog.String("path", of.path),
			slog.Bool("deleteOnClose", of.deleteOnClose),
			slog.Int("fileID", int(req.FileID)))
		if of.deleteOnClose {
			// Motty: Remove, not RemoveAll. Upstream removed a directory
			// marked for deletion with everything in it, so rmdir on a
			// non-empty directory deleted its contents on this computer.
			if err := d.root.Remove(of.path); err != nil {
				d.log.LogAttrs(context.Background(), slog.LevelWarn, "delete on close failed",
					slog.String("path", of.path), slog.Any("err", err))
			} else {
				d.log.LogAttrs(context.Background(), slog.LevelInfo, "deleted",
					slog.String("path", of.path))
			}
		}
	}

	// Response: padding(5)
	var pad [5]byte
	h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, pad[:])
}

// handleRead processes IRP_MJ_READ.
func (d *DiskDevice) handleRead(h *Handler, req *IORequest) {
	// Motty: every answer carries its Length field, failures included.
	var empty [4]byte
	if len(req.Payload) < 20 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
		return
	}

	length := min(binary.LittleEndian.Uint32(req.Payload[0:4]), maxReadLength)
	offset := binary.LittleEndian.Uint64(req.Payload[4:12])

	d.mu.Lock()
	of, ok := d.files[req.FileID]
	d.mu.Unlock()

	if !ok || of.f == nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidHandle, empty[:])
		return
	}
	if offset > 1<<62 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
		return
	}

	// Reuse read buffer to avoid per-read allocation.
	// Layout: length(4) + data, so read directly at offset 4.
	need := 4 + int(length)
	if cap(d.readBuf) < need {
		d.readBuf = make([]byte, need)
	}
	out := d.readBuf[:need]

	n, err := of.f.ReadAt(out[4:], int64(offset))
	if err != nil && !errors.Is(err, io.EOF) {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), empty[:])
		return
	}
	// Motty: a read at or past the end is a success with no data, as FreeRDP
	// answers; upstream answered STATUS_END_OF_FILE without a Length.

	// Response: length(4) + data
	binary.LittleEndian.PutUint32(out[0:4], uint32(n))
	h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:4+n])
}

// handleWrite processes IRP_MJ_WRITE.
func (d *DiskDevice) handleWrite(h *Handler, req *IORequest) {
	// Response: length(4) + padding(1), failures included (Motty).
	var out [5]byte
	if d.readOnly {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusAccessDenied, out[:])
		return
	}

	if len(req.Payload) < 32 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, out[:])
		return
	}

	length := binary.LittleEndian.Uint32(req.Payload[0:4])
	offset := binary.LittleEndian.Uint64(req.Payload[4:12])
	// padding at [12:32]
	writeData := req.Payload[32:]
	if uint32(len(writeData)) < length {
		length = uint32(len(writeData))
	}

	d.mu.Lock()
	of, ok := d.files[req.FileID]
	d.mu.Unlock()

	if !ok || of.f == nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidHandle, out[:])
		return
	}
	if offset > 1<<62 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, out[:])
		return
	}

	n, err := of.f.WriteAt(writeData[:length], int64(offset))
	if err != nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), out[:])
		return
	}

	binary.LittleEndian.PutUint32(out[0:4], uint32(n))
	h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])
}

// handleQueryVolumeInfo processes IRP_MJ_QUERY_VOLUME_INFORMATION.
func (d *DiskDevice) handleQueryVolumeInfo(h *Handler, req *IORequest) {
	var empty [4]byte
	if len(req.Payload) < 4 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
		return
	}

	infoClass := binary.LittleEndian.Uint32(req.Payload[0:4])

	d.log.LogAttrs(context.Background(), slog.LevelDebug, "QueryVolume",
		slog.String("infoClass", fmt.Sprintf("0x%X", infoClass)),
		slog.Int("fileID", int(req.FileID)))

	switch infoClass {
	case FileFsVolumeInformation:
		// MS-FSCC 2.5.9: Length(4) + VolumeCreationTime(8) + VolumeSerialNumber(4) +
		// VolumeLabelLength(4) + SupportsObjects(1) + VolumeLabel(variable)
		label := encodeUTF16LE(d.name)
		const hdr = 17 // no padding between SupportsObjects and VolumeLabel
		out := make([]byte, 4+hdr+len(label))
		binary.LittleEndian.PutUint32(out[0:4], uint32(hdr+len(label)))
		binary.LittleEndian.PutUint32(out[12:16], 0x12345678) // serial
		binary.LittleEndian.PutUint32(out[16:20], uint32(len(label)))
		copy(out[4+hdr:], label)
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out)

	case FileFsSizeInformation:
		// MS-FSCC 2.5.8: Length(4) + TotalAllocationUnits(8) + AvailableAllocationUnits(8) +
		// SectorsPerAllocationUnit(4) + BytesPerSector(4)
		total, free := d.volumeUnits()
		var out [4 + 24]byte
		binary.LittleEndian.PutUint32(out[0:4], 24)
		binary.LittleEndian.PutUint64(out[4:12], total)
		binary.LittleEndian.PutUint64(out[12:20], free)
		binary.LittleEndian.PutUint32(out[20:24], sectorsPerUnit)
		binary.LittleEndian.PutUint32(out[24:28], bytesPerSector)
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	case FileFsFullSizeInformation:
		// MS-FSCC 2.5.4: Length(4) + TotalAllocationUnits(8) + CallerAvailable(8) +
		// ActualAvailable(8) + SectorsPerAllocationUnit(4) + BytesPerSector(4)
		total, free := d.volumeUnits()
		var out [4 + 32]byte
		binary.LittleEndian.PutUint32(out[0:4], 32)
		binary.LittleEndian.PutUint64(out[4:12], total)
		binary.LittleEndian.PutUint64(out[12:20], free)
		binary.LittleEndian.PutUint64(out[20:28], free)
		binary.LittleEndian.PutUint32(out[28:32], sectorsPerUnit)
		binary.LittleEndian.PutUint32(out[32:36], bytesPerSector)
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	case FileFsAttributeInformation:
		// MS-FSCC 2.5.1: Length(4) + FileSystemAttributes(4) + MaxComponentNameLen(4) +
		// FileSystemNameLength(4) + FileSystemName(variable)
		// Motty: "NTFS", as mstsc reports. Upstream said FAT32, and
		// Windows refuses a file of 4 GiB or more on a FAT32 volume.
		fsName := encodeUTF16LE("NTFS")
		const hdr = 12
		out := make([]byte, 4+hdr+len(fsName))
		binary.LittleEndian.PutUint32(out[0:4], uint32(hdr+len(fsName)))
		// CASE_SENSITIVE_SEARCH | CASE_PRESERVED_NAMES | UNICODE_ON_DISK
		binary.LittleEndian.PutUint32(out[4:8], 0x00000007)
		binary.LittleEndian.PutUint32(out[8:12], 260) // max component name length
		binary.LittleEndian.PutUint32(out[12:16], uint32(len(fsName)))
		copy(out[4+hdr:], fsName)
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out)

	case FileFsDeviceInformation:
		// MS-FSCC 2.5.10: Length(4) + DeviceType(4) + Characteristics(4)
		var out [4 + 8]byte
		binary.LittleEndian.PutUint32(out[0:4], 8)
		binary.LittleEndian.PutUint32(out[4:8], 0x00000007) // FILE_DEVICE_DISK
		// Characteristics = 0 (no FILE_REMOTE_DEVICE)
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	default:
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, empty[:])
	}
}

// handleQueryInfo processes IRP_MJ_QUERY_INFORMATION.
func (d *DiskDevice) handleQueryInfo(h *Handler, req *IORequest) {
	var empty [4]byte
	if len(req.Payload) < 4 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
		return
	}

	infoClass := binary.LittleEndian.Uint32(req.Payload[0:4])

	d.log.LogAttrs(context.Background(), slog.LevelDebug, "QueryInfo",
		slog.String("infoClass", fmt.Sprintf("0x%X", infoClass)),
		slog.Int("fileID", int(req.FileID)))

	d.mu.Lock()
	of, ok := d.files[req.FileID]
	var deletePending bool
	var filePath string
	if ok {
		deletePending, filePath = of.deleteOnClose, of.path
	}
	d.mu.Unlock()

	if !ok {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidHandle, empty[:])
		return
	}

	fi, err := d.root.Stat(filePath)
	if err != nil {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), empty[:])
		return
	}

	switch infoClass {
	case FileBasicInformation:
		// MS-FSCC 2.4.7: CreationTime(8) + LastAccessTime(8) + LastWriteTime(8) +
		// ChangeTime(8) + FileAttributes(4) = 36 bytes
		const basicInfoLen = 36
		var out [4 + basicInfoLen]byte
		binary.LittleEndian.PutUint32(out[0:4], basicInfoLen)
		ft := timeToFiletime(fi.ModTime())
		binary.LittleEndian.PutUint64(out[4:12], ft)  // creation time
		binary.LittleEndian.PutUint64(out[12:20], ft) // last access
		binary.LittleEndian.PutUint64(out[20:28], ft) // last write
		binary.LittleEndian.PutUint64(out[28:36], ft) // change time
		binary.LittleEndian.PutUint32(out[36:40], fileInfoToAttributes(fi))
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	case FileStandardInformation:
		// MS-FSCC 2.4.41: AllocationSize(8) + EndOfFile(8) + NumberOfLinks(4) +
		// DeletePending(1) + Directory(1) = 22 bytes
		const stdInfoLen = 22
		var out [4 + stdInfoLen]byte
		binary.LittleEndian.PutUint32(out[0:4], stdInfoLen)
		if !fi.IsDir() {
			size := fi.Size()
			allocSize := (size + 4095) &^ 4095
			binary.LittleEndian.PutUint64(out[4:12], uint64(allocSize))
			binary.LittleEndian.PutUint64(out[12:20], uint64(size))
		}
		binary.LittleEndian.PutUint32(out[20:24], 1) // number of links
		if deletePending {
			out[24] = 1
		}
		if fi.IsDir() {
			out[25] = 1
		}
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	case FileAttributeTagInformation:
		// MS-FSCC 2.4.6: Length(4) + FileAttributes(4) + ReparseTag(4)
		var out [4 + 8]byte
		binary.LittleEndian.PutUint32(out[0:4], 8)
		binary.LittleEndian.PutUint32(out[4:8], fileInfoToAttributes(fi))
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out[:])

	default:
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, empty[:])
	}
}

// handleSetInfo processes IRP_MJ_SET_INFORMATION.
func (d *DiskDevice) handleSetInfo(h *Handler, req *IORequest) {
	var empty [4]byte
	if len(req.Payload) < 8 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
		return
	}

	infoClass := binary.LittleEndian.Uint32(req.Payload[0:4])
	setLen := binary.LittleEndian.Uint32(req.Payload[4:8])
	// padding at [8:32], SetBuffer at [32:]
	var setData []byte
	if len(req.Payload) > 32 {
		setData = req.Payload[32:]
	}

	d.log.LogAttrs(context.Background(), slog.LevelDebug, "SetInfo",
		slog.String("infoClass", fmt.Sprintf("0x%X", infoClass)),
		slog.Int("setLen", int(setLen)),
		slog.Int("setDataLen", len(setData)),
		slog.Int("fileID", int(req.FileID)))

	d.mu.Lock()
	of, ok := d.files[req.FileID]
	d.mu.Unlock()

	if !ok {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidHandle, empty[:])
		return
	}

	// Motty: the response's Length is the request's (MS-RDPEFS 2.2.3.4.9);
	// upstream answered 0.
	var done [4]byte
	binary.LittleEndian.PutUint32(done[:], setLen)

	if d.readOnly && infoClass != FileBasicInformation {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusAccessDenied, empty[:])
		return
	}

	switch infoClass {
	case FileEndOfFileInformation, FileAllocationInformation:
		if len(setData) < 8 {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
			return
		}
		if of.f == nil || of.isDir {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
			return
		}
		newSize := int64(binary.LittleEndian.Uint64(setData[0:8]))
		if newSize < 0 {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
			return
		}
		if infoClass == FileAllocationInformation {
			// Motty: upstream refused FileAllocationInformation, which
			// Windows sends when it copies a file. An allocation shorter
			// than the file cuts it; a longer one only reserves space,
			// which is nothing to do here.
			fi, err := of.f.Stat()
			if err != nil {
				h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), empty[:])
				return
			}
			if newSize >= fi.Size() {
				h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, done[:])
				return
			}
		}
		if err := of.f.Truncate(newSize); err != nil {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), empty[:])
			return
		}
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, done[:])

	case FileDispositionInformation:
		deletePending := true // an empty SetBuffer means "mark for deletion"
		if len(setData) >= 1 {
			deletePending = setData[0] != 0
		}
		if deletePending && !d.deletable(of.path, of.rwErr) {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(of.rwErr), empty[:])
			return
		}
		if deletePending && of.isDir {
			// Motty: a directory with anything in it cannot be deleted
			// (STATUS_DIRECTORY_NOT_EMPTY), so the server deletes its
			// contents first or gives up.
			isEmpty, err := d.dirIsEmpty(of.path)
			if err != nil {
				h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), empty[:])
				return
			}
			if !isEmpty {
				h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusDirectoryNotEmpty, empty[:])
				return
			}
		}
		d.mu.Lock()
		of.deleteOnClose = deletePending
		d.mu.Unlock()
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, done[:])

	case FileRenameInformation:
		// MS-FSCC 2.4.34: ReplaceIfExists(1) + RootDirectory(1) + FileNameLength(4) + FileName(variable)
		if len(setData) < 6 {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
			return
		}
		replaceIfExists := setData[0] != 0
		nameLen := binary.LittleEndian.Uint32(setData[2:6])
		if uint32(len(setData)-6) < nameLen {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, empty[:])
			return
		}
		newRdpPath := decodeUTF16LE(setData[6 : 6+nameLen])
		newPath, ok := d.resolvePath(newRdpPath)
		if !ok || newPath == "." {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusAccessDenied, empty[:])
			return
		}
		if status := d.rename(of, newPath, replaceIfExists); status != StatusSuccess {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, status, empty[:])
			return
		}
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, done[:])

	case FileBasicInformation:
		// MS-FSCC 2.4.7: CreationTime(8) + LastAccessTime(8) +
		// LastWriteTime(8) + ChangeTime(8) + FileAttributes(4).
		// Motty: the access and write times are applied, so a copied file
		// keeps its date; upstream acknowledged and dropped them. 0 and -1
		// leave a time as it is.
		if len(setData) >= 24 && !d.readOnly {
			atime := setTime(binary.LittleEndian.Uint64(setData[8:16]))
			mtime := setTime(binary.LittleEndian.Uint64(setData[16:24]))
			if !atime.IsZero() || !mtime.IsZero() {
				if err := d.root.Chtimes(of.path, atime, mtime); err != nil {
					d.log.LogAttrs(context.Background(), slog.LevelDebug, "set times failed",
						slog.String("path", of.path), slog.Any("err", err))
				}
			}
		}
		if len(setData) >= 36 && !d.readOnly && !of.isDir {
			// Motty: the read-only attribute is the owner's write
			// permission, so Explorer can clear it before it deletes
			// the file. 0 leaves the attributes as they are.
			if attrs := binary.LittleEndian.Uint32(setData[32:36]); attrs != 0 {
				// Like the times, an attribute that cannot be set (a
				// file of another owner) does not fail the request.
				if err := d.setReadOnly(of.path, attrs&FileAttrReadOnly != 0); err != nil {
					d.log.LogAttrs(context.Background(), slog.LevelDebug, "set read-only failed",
						slog.String("path", of.path), slog.Any("err", err))
				}
			}
		}
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, done[:])

	default:
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNotSupported, empty[:])
	}
}

// deletable reports whether the file name, which opened read-only because
// read-write failed with rwErr, can be deleted: when it was only refused
// permission to be written (or is a running executable), its directory
// decides, as on Unix, so the directory must let this user remove it; a read-only file
// system or a file in use elsewhere cannot lose it. A file that opened
// read-write is left to the delete. Motty.
func (d *DiskDevice) deletable(name string, rwErr error) bool {
	if rwErr == nil {
		return true
	}
	if !errors.Is(rwErr, fs.ErrPermission) && !errors.Is(rwErr, syscall.ETXTBSY) {
		return false
	}
	// Only a check: the delete itself goes through the root.
	return canUnlink(filepath.Join(d.dir, filepath.FromSlash(path.Dir(name))), filepath.Join(d.dir, filepath.FromSlash(name)))
}

// setReadOnly gives the file at path the read-only attribute, by taking away
// its write permissions, or clears it, by giving its owner write permission.
// Motty.
func (d *DiskDevice) setReadOnly(path string, readOnly bool) error {
	fi, err := d.root.Stat(path)
	if err != nil {
		return err
	}
	// The setuid, setgid and sticky bits stay.
	mode := fi.Mode() & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
	switch {
	case readOnly && mode&0200 != 0:
		return d.root.Chmod(path, mode&^0222)
	case !readOnly && mode&0200 == 0:
		return d.root.Chmod(path, mode|0200)
	}
	return nil
}

// rename moves an open file or directory to newPath. Motty: upstream ignored
// ReplaceIfExists and replaced whatever was there; and Windows refuses to
// rename a file that is open, so the file is closed for the rename and
// reopened after it.
func (d *DiskDevice) rename(of *openFile, newPath string, replaceIfExists bool) uint32 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if newPath == of.path {
		return StatusSuccess
	}
	if target, err := d.root.Lstat(newPath); err == nil {
		// On a case-insensitive file system "Foo" finds "foo" itself: a
		// change of case is a rename, not a collision.
		source, serr := d.root.Lstat(of.path)
		if !replaceIfExists && (serr != nil || !os.SameFile(source, target)) {
			return StatusObjectNameCollision
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return osErrToNTStatus(err)
	}
	// Every handle on the renamed file, or under the renamed directory, is
	// closed for the rename (Windows refuses to rename what is open) and
	// follows it to the new name.
	oldPath := oldPathPrefix(of.path)
	var moved []*openFile
	for _, other := range d.files {
		if other == of || other.path == of.path || strings.HasPrefix(other.path, oldPath) {
			moved = append(moved, other)
		}
	}
	if !slices.Contains(moved, of) {
		moved = append(moved, of)
	}
	for _, m := range moved {
		if m.f != nil {
			m.f.Close()
			m.f = nil
		}
	}
	from := of.path
	renameErr := d.root.Rename(from, newPath)
	for _, m := range moved {
		if renameErr == nil {
			m.path = newPath + strings.TrimPrefix(m.path, from)
		}
		// A handle whose file cannot be reopened keeps no file; later
		// requests on it fail. One whose file was made read-only while it
		// was open (FileBasicInformation) reopens read-only.
		f, err := d.root.OpenFile(m.path, m.flag, 0)
		if err != nil && m.flag != os.O_RDONLY {
			if f, err = d.root.OpenFile(m.path, os.O_RDONLY, 0); err == nil {
				m.flag = os.O_RDONLY
			}
		}
		if err == nil {
			m.f = f
		}
		m.dirEntries, m.dirStarted = nil, false
	}
	if renameErr != nil {
		return osErrToNTStatus(renameErr)
	}
	return StatusSuccess
}

// oldPathPrefix is what the paths under p begin with.
func oldPathPrefix(p string) string {
	if p == "." {
		return ""
	}
	return p + "/"
}

// dirIsEmpty reports whether the directory at p holds nothing.
func (d *DiskDevice) dirIsEmpty(p string) (bool, error) {
	dir, err := d.root.Open(p)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = dir.ReadDir(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

// setTime converts a FILETIME the server sets. 0, -1 and -2 (MS-FSCC
// 2.4.7: unchanged, stop and resume updating it) leave the time as it is,
// which a zero time.Time is to Chtimes; so does any other negative value.
func setTime(ft uint64) time.Time {
	if ft == 0 || ft >= 1<<63 {
		return time.Time{}
	}
	return filetimeToTime(ft)
}

// handleQueryDirectory processes IRP_MJ_DIRECTORY_CONTROL / IRP_MN_QUERY_DIRECTORY.
// Returns one entry per call (MS-RDPEFS 2.2.3.4.10). The server sends repeated
// requests with InitialQuery=0 until we return STATUS_NO_MORE_FILES.
func (d *DiskDevice) handleQueryDirectory(h *Handler, req *IORequest) {
	// Length(4)=0 + Padding(1)=0 per MS-RDPEFS 2.2.3.4.10, for every
	// failure (Motty).
	var noMore [5]byte
	// MS-RDPEFS 2.2.3.3.10: FsInformationClass(4) + InitialQuery(1) + PathLength(4) + Padding(23) + Path(variable)
	if len(req.Payload) < 32 {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidParameter, noMore[:])
		return
	}

	infoClass := binary.LittleEndian.Uint32(req.Payload[0:4])
	initialQuery := req.Payload[4] != 0
	pathLen := binary.LittleEndian.Uint32(req.Payload[5:9])
	// padding at [9:32]

	d.log.LogAttrs(context.Background(), slog.LevelDebug, "QueryDirectory",
		slog.String("infoClass", fmt.Sprintf("0x%X", infoClass)),
		slog.Bool("initial", initialQuery),
		slog.Int("fileID", int(req.FileID)),
		slog.Int("pathLen", int(pathLen)))

	d.mu.Lock()
	of, ok := d.files[req.FileID]
	d.mu.Unlock()

	if !ok {
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusInvalidHandle, noMore[:])
		return
	}

	if initialQuery {
		var pattern string
		if uint32(len(req.Payload)-32) >= pathLen && pathLen > 0 {
			pattern = decodeUTF16LE(req.Payload[32 : 32+pathLen])
			// Extract just the filename part for matching
			if idx := strings.LastIndexAny(pattern, "\\/"); idx >= 0 {
				pattern = pattern[idx+1:]
			}
		}
		if utf8.RuneCountInString(pattern) > maxNameLength {
			// Motty: no file name is longer, and matching costs the
			// pattern's length times each name's.
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusObjectNameInvalid, noMore[:])
			return
		}

		d.log.LogAttrs(context.Background(), slog.LevelDebug, "QueryDirectory pattern",
			slog.String("pattern", pattern),
			slog.Int("fileID", int(req.FileID)))

		entries, err := d.readDir(of.path)
		if err != nil {
			h.sendIOCompletion(req.DeviceID, req.CompletionID, osErrToNTStatus(err), noMore[:])
			return
		}

		d.mu.Lock()
		of.dirEntries = entries
		of.dirIndex = 0
		of.dirPattern = pattern
		of.dirStarted = true
		d.mu.Unlock()
	}

	// Determine whether "." and ".." should be included.
	// Only include them for wildcard patterns that match everything.
	d.mu.Lock()
	pattern := of.dirPattern
	includeMetaDirs := pattern == "" || pattern == "*" || pattern == "*.*"
	totalEntries := len(of.dirEntries) + 2 // +2 for "." and ".."
	for {
		idx := of.dirIndex
		if !of.dirStarted || idx >= totalEntries {
			d.mu.Unlock()
			h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusNoMoreFiles, noMore[:])
			return
		}
		of.dirIndex++
		dirPath := of.path
		var entry fs.DirEntry
		if idx >= 2 {
			entry = of.dirEntries[idx-2]
		}
		d.mu.Unlock()

		var name string
		var info fs.FileInfo
		var err error

		switch {
		case idx == 0: // "."
			if !includeMetaDirs {
				d.mu.Lock()
				continue
			}
			name = "."
			info, err = d.root.Stat(dirPath)
		case idx == 1: // ".."
			if !includeMetaDirs || dirPath == "." {
				// Motty: the root's parent is outside the share; it is
				// left out rather than described.
				d.mu.Lock()
				continue
			}
			name = ".."
			info, err = d.root.Stat(path.Dir(dirPath))
		default:
			name = entry.Name()
			if !includeMetaDirs && !matchPattern(pattern, name) {
				d.mu.Lock()
				continue
			}
			// Stat (not entry.Info/Lstat) so symlinks report target
			// attributes; a link leading out of the share fails and is
			// skipped.
			info, err = d.root.Stat(path.Join(dirPath, name))
		}
		if err != nil {
			// Skip this entry (broken symlink, etc.) and try the next one.
			d.mu.Lock()
			continue
		}

		out := buildDirInfo(infoClass, name, info)
		d.log.LogAttrs(context.Background(), slog.LevelDebug, "QueryDirectory entry",
			slog.String("name", name),
			slog.String("pattern", pattern),
			slog.Int("outLen", len(out)))
		h.sendIOCompletion(req.DeviceID, req.CompletionID, StatusSuccess, out)
		return
	}
}

// readDir lists the directory at p in name order.
func (d *DiskDevice) readDir(p string) ([]fs.DirEntry, error) {
	dir, err := d.root.Open(p)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

// buildDirInfo builds a directory information entry with a Length(4) prefix
// for use in DR_DRIVE_QUERY_DIRECTORY_RSP. Supports FileDirectoryInformation (1),
// FileFullDirectoryInformation (2), FileBothDirectoryInformation (3), and
// FileNamesInformation (12).
func buildDirInfo(infoClass uint32, name string, info fs.FileInfo) []byte {
	nameUTF16 := encodeUTF16LE(name)
	ft := timeToFiletime(info.ModTime())
	var fileSize uint64
	if !info.IsDir() {
		fileSize = uint64(info.Size())
	}
	attrs := fileInfoToAttributes(info)
	allocSize := (fileSize + 4095) &^ 4095

	// FileNamesInformation (class 12): NextEntryOffset(4) + FileIndex(4) + FileNameLength(4) + FileName
	if infoClass == FileNamesInformation {
		const fixed = 12
		out := make([]byte, 4+fixed+len(nameUTF16))
		binary.LittleEndian.PutUint32(out[0:4], uint32(fixed+len(nameUTF16)))
		binary.LittleEndian.PutUint32(out[12:16], uint32(len(nameUTF16)))
		copy(out[4+fixed:], nameUTF16)
		return out
	}

	// Common base for classes 1, 2, 3: NextEntryOffset(4) + FileIndex(4) +
	// CreationTime(8) + LastAccessTime(8) + LastWriteTime(8) + ChangeTime(8) +
	// EndOfFile(8) + AllocationSize(8) + FileAttributes(4) + FileNameLength(4) = 64
	const baseFixed = 64
	var fixedLen int
	switch infoClass {
	case FileFullDirectoryInformation:
		fixedLen = baseFixed + 4 // + EaSize(4) = 68
	case FileBothDirectoryInformation:
		fixedLen = baseFixed + 4 + 25 // + EaSize(4) + ShortNameLength(1) + ShortName(24) = 93
	default: // FileDirectoryInformation or unknown — use base
		fixedLen = baseFixed
	}

	out := make([]byte, 4+fixedLen+len(nameUTF16))
	binary.LittleEndian.PutUint32(out[0:4], uint32(fixedLen+len(nameUTF16)))
	// out[4:8] = NextEntryOffset = 0 (single entry)
	// out[8:12] = FileIndex = 0
	binary.LittleEndian.PutUint64(out[12:20], ft)                     // CreationTime
	binary.LittleEndian.PutUint64(out[20:28], ft)                     // LastAccessTime
	binary.LittleEndian.PutUint64(out[28:36], ft)                     // LastWriteTime
	binary.LittleEndian.PutUint64(out[36:44], ft)                     // ChangeTime
	binary.LittleEndian.PutUint64(out[44:52], fileSize)               // EndOfFile
	binary.LittleEndian.PutUint64(out[52:60], allocSize)              // AllocationSize
	binary.LittleEndian.PutUint32(out[60:64], attrs)                  // FileAttributes
	binary.LittleEndian.PutUint32(out[64:68], uint32(len(nameUTF16))) // FileNameLength
	// EaSize, ShortNameLength, ShortName left as zero
	copy(out[4+fixedLen:], nameUTF16)
	return out
}

func timeToFiletime(t time.Time) uint64 {
	if t.IsZero() {
		return 0
	}
	return uint64(t.UnixNano()/100) + windowsEpochDiff
}

// matchPattern performs Windows-style case-insensitive filename matching, as
// FsRtlIsNameInExpression does: '*' matches any run of characters and '?' any
// one; the DOS wildcards the Windows API turns patterns into before they reach
// the drive match as there: '<' (DOS_STAR) any run up to the name's last
// '.', '>' (DOS_QM) any one character or nothing before a '.' or the end, and
// '"' (DOS_DOT) a '.' or the end. Every other character, '[' and '\\'
// included, matches itself. Motty: upstream used filepath.Match, which reads
// '[' as a character class and '\\' as an escape, and knows no DOS wildcard,
// so "dir *.txt" from cmd found nothing.
func matchPattern(pattern, name string) bool {
	if pattern == "*.*" {
		pattern = "*"
	}
	p := []rune(strings.ToLower(pattern))
	n := []rune(strings.ToLower(name))
	lastDot := -1
	for i, r := range n {
		if r == '.' {
			lastDot = i
		}
	}
	// match[i][j]: p[i:] matches n[j:]; filled from the end.
	match := make([][]bool, len(p)+1)
	for i := range match {
		match[i] = make([]bool, len(n)+1)
	}
	match[len(p)][len(n)] = true
	for i := len(p) - 1; i >= 0; i-- {
		for j := len(n); j >= 0; j-- {
			var ok bool
			switch p[i] {
			case '*':
				ok = match[i+1][j] || j < len(n) && match[i][j+1]
			case '<':
				// Any run that does not pass the last dot.
				ok = match[i+1][j] || j < len(n) && j != lastDot && match[i][j+1]
			case '?':
				ok = j < len(n) && match[i+1][j+1]
			case '>':
				ok = j < len(n) && n[j] != '.' && match[i+1][j+1] || (j == len(n) || n[j] == '.') && match[i+1][j]
			case '"':
				ok = j < len(n) && n[j] == '.' && match[i+1][j+1] || j == len(n) && match[i+1][j]
			default:
				ok = j < len(n) && n[j] == p[i] && match[i+1][j+1]
			}
			match[i][j] = ok
		}
	}
	return match[0][0]
}

// filetimeToTime converts a Windows FILETIME to time.Time.
func filetimeToTime(ft uint64) time.Time {
	if ft == 0 || ft < windowsEpochDiff || ft >= 1<<63 {
		return time.Time{}
	}
	// Motty: seconds and the 100 ns remainder apart, so a late FILETIME
	// does not overflow int64 nanoseconds.
	ticks := ft - windowsEpochDiff
	return time.Unix(int64(ticks/1e7), int64(ticks%1e7)*100)
}

// fileInfoToAttributes converts os.FileInfo to NT file attributes.
func fileInfoToAttributes(fi fs.FileInfo) uint32 {
	attrs := uint32(0)
	if fi.IsDir() {
		attrs |= FileAttrDirectory
	}
	if fi.Mode()&0200 == 0 {
		attrs |= FileAttrReadOnly
	}
	if isHidden(fi.Name(), fi) {
		attrs |= FileAttrHidden
	}
	if attrs == 0 {
		attrs = FileAttrNormal
	}
	return attrs
}

// osErrToNTStatus maps common os errors to NTSTATUS codes.
func osErrToNTStatus(err error) uint32 {
	if err == nil {
		return StatusSuccess
	}
	switch {
	case errors.Is(err, errNotADirectory), errors.Is(err, syscall.ENOTDIR):
		return StatusNotADirectory
	case errors.Is(err, os.ErrNotExist):
		// Motty: STATUS_NO_SUCH_FILE, as FreeRDP answers. xrdp reads only
		// that one as "no such file" and turns STATUS_OBJECT_NAME_NOT_FOUND,
		// upstream's answer, into EIO, so no file could be created on the
		// drive.
		return StatusNoSuchFile
	case errors.Is(err, os.ErrExist):
		return StatusObjectNameCollision
	case errors.Is(err, os.ErrPermission):
		return StatusAccessDenied
	case errors.Is(err, syscall.ENOTEMPTY):
		return StatusDirectoryNotEmpty
	case errors.Is(err, syscall.EROFS):
		return StatusAccessDenied
	case errors.Is(err, syscall.ENOSPC):
		return StatusDiskFull
	case strings.Contains(err.Error(), "path escapes from parent"):
		// os.Root refused a path or link leading out of the share.
		return StatusAccessDenied
	}
	return StatusUnsuccessful
}
