package rdpdr

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// testDrive drives a DiskDevice with I/O requests the way a server does and
// keeps the completions it sends.
type testDrive struct {
	h    *Handler
	dev  *DiskDevice
	mu   sync.Mutex
	sent [][]byte
	next uint32
}

func newTestDrive(t *testing.T, root string, readOnly bool) *testDrive {
	t.Helper()
	d := &testDrive{}
	d.h = NewHandler(func(data []byte) error {
		d.mu.Lock()
		d.sent = append(d.sent, append([]byte(nil), data...))
		d.mu.Unlock()
		return nil
	}, slog.New(slog.DiscardHandler), "PC")
	d.h.AddDrive(1, "share", root, readOnly)
	d.dev = d.h.devices[1].(*DiskDevice)
	t.Cleanup(d.h.Close)
	return d
}

// do runs one request and returns its completion's status and output.
func (d *testDrive) do(t *testing.T, fileID, major, minor uint32, payload []byte) (uint32, []byte) {
	t.Helper()
	d.next++
	d.mu.Lock()
	d.sent = nil
	d.mu.Unlock()
	d.dev.HandleIRP(d.h, &IORequest{DeviceID: 1, FileID: fileID, CompletionID: d.next, MajorFn: major, MinorFn: minor, Payload: payload})
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sent) != 1 {
		t.Fatalf("request 0x%X: %d completions, want 1", major, len(d.sent))
	}
	pdu := d.sent[0]
	if binary.LittleEndian.Uint16(pdu[2:4]) != PakIDDeviceIOCompletion || binary.LittleEndian.Uint32(pdu[8:12]) != d.next {
		t.Fatalf("request 0x%X: completion %x does not answer it", major, pdu[:16])
	}
	return binary.LittleEndian.Uint32(pdu[12:16]), pdu[16:]
}

// create opens path and returns the status and the file id.
func (d *testDrive) create(t *testing.T, path string, disposition, options uint32) (uint32, uint32) {
	t.Helper()
	return d.createFor(t, 0x0012019F, path, disposition, options) // read and write
}

// createFor is create with the access the request asks for.
func (d *testDrive) createFor(t *testing.T, access uint32, path string, disposition, options uint32) (uint32, uint32) {
	t.Helper()
	name := append(encodeUTF16LE(path), 0, 0)
	payload := make([]byte, 32, 32+len(name))
	binary.LittleEndian.PutUint32(payload[0:4], access)
	binary.LittleEndian.PutUint32(payload[20:24], disposition)
	binary.LittleEndian.PutUint32(payload[24:28], options)
	binary.LittleEndian.PutUint32(payload[28:32], uint32(len(name)))
	status, out := d.do(t, 0, IrpCreate, 0, append(payload, name...))
	if len(out) != 5 {
		t.Fatalf("create %q: %d output bytes, want 5", path, len(out))
	}
	return status, binary.LittleEndian.Uint32(out[0:4])
}

func (d *testDrive) close(t *testing.T, fileID uint32) {
	t.Helper()
	if status, _ := d.do(t, fileID, IrpClose, 0, make([]byte, 32)); status != StatusSuccess {
		t.Fatalf("close: 0x%08X", status)
	}
}

func (d *testDrive) read(t *testing.T, fileID, length uint32, offset uint64) (uint32, []byte) {
	t.Helper()
	payload := make([]byte, 32)
	binary.LittleEndian.PutUint32(payload[0:4], length)
	binary.LittleEndian.PutUint64(payload[4:12], offset)
	status, out := d.do(t, fileID, IrpRead, 0, payload)
	if len(out) < 4 || int(binary.LittleEndian.Uint32(out[0:4])) != len(out)-4 {
		t.Fatalf("read: output %x has no matching Length", out)
	}
	return status, out[4:]
}

func (d *testDrive) setInfo(t *testing.T, fileID, class uint32, buffer []byte) uint32 {
	t.Helper()
	payload := make([]byte, 32, 32+len(buffer))
	binary.LittleEndian.PutUint32(payload[0:4], class)
	binary.LittleEndian.PutUint32(payload[4:8], uint32(len(buffer)))
	status, out := d.do(t, fileID, IrpSetInfo, 0, append(payload, buffer...))
	if len(out) != 4 {
		t.Fatalf("set information: %d output bytes, want 4", len(out))
	}
	if status == StatusSuccess && binary.LittleEndian.Uint32(out) != uint32(len(buffer)) {
		t.Errorf("set information: Length %d, want the request's %d", binary.LittleEndian.Uint32(out), len(buffer))
	}
	return status
}

func renameBuffer(to string, replace bool) []byte {
	name := encodeUTF16LE(to)
	buffer := make([]byte, 6, 6+len(name))
	if replace {
		buffer[0] = 1
	}
	binary.LittleEndian.PutUint32(buffer[2:6], uint32(len(name)))
	return append(buffer, name...)
}

func TestRemovingADirectoryWithFilesInItKeepsThem(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "sub", "deeper"), 0755)
	os.WriteFile(filepath.Join(root, "sub", "keep.txt"), []byte("keep"), 0644)
	d := newTestDrive(t, root, false)

	// rmdir: open the directory, mark it for deletion, close it.
	status, id := d.create(t, "\\sub", FileOpen, FileDirectoryFile)
	if status != StatusSuccess {
		t.Fatalf("open: 0x%08X", status)
	}
	if status := d.setInfo(t, id, FileDispositionInformation, nil); status != StatusDirectoryNotEmpty {
		t.Errorf("marking a non-empty directory for deletion: 0x%08X, want STATUS_DIRECTORY_NOT_EMPTY", status)
	}
	d.close(t, id)
	if _, err := os.Stat(filepath.Join(root, "sub", "keep.txt")); err != nil {
		t.Fatalf("the directory's file is gone: %v", err)
	}

	// FILE_DELETE_ON_CLOSE on the open itself must not empty it either.
	status, id = d.create(t, "\\sub", FileOpen, FileDirectoryFile|FileDeleteOnClose)
	if status != StatusSuccess {
		t.Fatalf("open: 0x%08X", status)
	}
	d.close(t, id)
	if _, err := os.Stat(filepath.Join(root, "sub", "deeper")); err != nil {
		t.Fatalf("the directory's subdirectory is gone: %v", err)
	}

	// An empty one goes.
	status, id = d.create(t, "\\sub\\deeper", FileOpen, FileDirectoryFile)
	if status != StatusSuccess {
		t.Fatalf("open: 0x%08X", status)
	}
	if status := d.setInfo(t, id, FileDispositionInformation, []byte{1}); status != StatusSuccess {
		t.Fatalf("marking an empty directory for deletion: 0x%08X", status)
	}
	d.close(t, id)
	if _, err := os.Stat(filepath.Join(root, "sub", "deeper")); !os.IsNotExist(err) {
		t.Errorf("the empty directory is still there: %v", err)
	}
}

func TestAMissingFileIsNoSuchFile(t *testing.T) {
	d := newTestDrive(t, t.TempDir(), false)
	if status, _ := d.create(t, "\\missing.txt", FileOpen, 0); status != StatusNoSuchFile {
		t.Errorf("opening a missing file: 0x%08X, want STATUS_NO_SUCH_FILE", status)
	}
	if status, _ := d.create(t, "\\missing.txt", FileOverwrite, 0); status != StatusNoSuchFile {
		t.Errorf("overwriting a missing file: 0x%08X, want STATUS_NO_SUCH_FILE", status)
	}
	if status, _ := d.create(t, "\\no\\such\\dir", FileOpenIf, FileDirectoryFile); status == StatusSuccess {
		t.Error("a directory was created under missing parents")
	}
}

func TestOpeningAFileAsADirectoryIsNotADirectory(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "file.txt"), nil, 0644)
	d := newTestDrive(t, root, false)
	if status, _ := d.create(t, "\\file.txt", FileOpen, FileDirectoryFile); status != StatusNotADirectory {
		t.Errorf("0x%08X, want STATUS_NOT_A_DIRECTORY", status)
	}
}

func TestRenameReplacesOnlyWhenAsked(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0644)
	os.WriteFile(filepath.Join(root, "b.txt"), []byte("b"), 0644)
	d := newTestDrive(t, root, false)

	status, id := d.create(t, "\\a.txt", FileOpen, 0)
	if status != StatusSuccess {
		t.Fatalf("open: 0x%08X", status)
	}
	if status := d.setInfo(t, id, FileRenameInformation, renameBuffer("\\b.txt", false)); status != StatusObjectNameCollision {
		t.Errorf("renaming over a file without ReplaceIfExists: 0x%08X, want STATUS_OBJECT_NAME_COLLISION", status)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(got) != "b" {
		t.Fatalf("b.txt holds %q after a refused rename", got)
	}
	if status := d.setInfo(t, id, FileRenameInformation, renameBuffer("\\b.txt", true)); status != StatusSuccess {
		t.Fatalf("renaming with ReplaceIfExists: 0x%08X", status)
	}
	// The handle follows the file: it reads the renamed file.
	if status, data := d.read(t, id, 10, 0); status != StatusSuccess || string(data) != "a" {
		t.Errorf("reading after the rename: 0x%08X %q, want \"a\"", status, data)
	}
	d.close(t, id)
	if got, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(got) != "a" {
		t.Errorf("b.txt holds %q, want the renamed file", got)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Errorf("a.txt is still there: %v", err)
	}
}

func TestReadAtTheEndIsAnEmptySuccessAndALengthIsCapped(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f.bin"), []byte("hello"), 0644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\f.bin", FileOpen, 0)

	if status, data := d.read(t, id, 100, 5); status != StatusSuccess || len(data) != 0 {
		t.Errorf("read at the end: 0x%08X with %d bytes, want success with none", status, len(data))
	}
	if status, data := d.read(t, id, 0xFFFFFFFF, 0); status != StatusSuccess || string(data) != "hello" {
		t.Errorf("read of 4 GiB: 0x%08X %q", status, data)
	}
	if cap(d.dev.readBuf) > 4+maxReadLength {
		t.Errorf("a 4 GiB read allocated %d bytes", cap(d.dev.readBuf))
	}
	if status, _ := d.read(t, 999, 10, 0); status != StatusInvalidHandle {
		t.Errorf("read on an unknown file: 0x%08X, want STATUS_INVALID_HANDLE", status)
	}
}

func TestAllocationShortensButNeverLengthens(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f.bin"), []byte("0123456789"), 0644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\f.bin", FileOpen, 0)
	size := func(n uint64) []byte { return binary.LittleEndian.AppendUint64(nil, n) }

	if status := d.setInfo(t, id, FileAllocationInformation, size(1<<20)); status != StatusSuccess {
		t.Fatalf("allocation: 0x%08X", status)
	}
	if fi, _ := os.Stat(filepath.Join(root, "f.bin")); fi.Size() != 10 {
		t.Errorf("a larger allocation changed the size to %d", fi.Size())
	}
	if status := d.setInfo(t, id, FileAllocationInformation, size(4)); status != StatusSuccess {
		t.Fatalf("allocation: 0x%08X", status)
	}
	if fi, _ := os.Stat(filepath.Join(root, "f.bin")); fi.Size() != 4 {
		t.Errorf("a smaller allocation left the size at %d, want 4", fi.Size())
	}
}

func TestSettingBasicInformationKeepsTheWriteTime(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f.txt"), nil, 0644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\f.txt", FileOpen, 0)

	when := time.Date(2020, 5, 17, 8, 30, 0, 0, time.UTC)
	buffer := make([]byte, 36)
	binary.LittleEndian.PutUint64(buffer[8:16], ^uint64(0)) // access time: unchanged
	binary.LittleEndian.PutUint64(buffer[16:24], timeToFiletime(when))
	if status := d.setInfo(t, id, FileBasicInformation, buffer); status != StatusSuccess {
		t.Fatalf("basic information: 0x%08X", status)
	}
	if fi, _ := os.Stat(filepath.Join(root, "f.txt")); !fi.ModTime().Equal(when) {
		t.Errorf("modification time %v, want %v", fi.ModTime(), when)
	}
}

func TestAReadOnlyDriveRefusesDeletion(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f.txt"), nil, 0644)
	d := newTestDrive(t, root, true)
	if status, _ := d.create(t, "\\f.txt", FileOpen, FileDeleteOnClose); status != StatusAccessDenied {
		t.Errorf("delete on close: 0x%08X, want STATUS_ACCESS_DENIED", status)
	}
	_, id := d.create(t, "\\f.txt", FileOpen, 0)
	if status := d.setInfo(t, id, FileDispositionInformation, []byte{1}); status != StatusAccessDenied {
		t.Errorf("disposition: 0x%08X, want STATUS_ACCESS_DENIED", status)
	}
	d.close(t, id)
	if _, err := os.Stat(filepath.Join(root, "f.txt")); err != nil {
		t.Errorf("the file is gone: %v", err)
	}
}

func TestPatternsMatchBracketsLiterally(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"*", "anything", true},
		{"*.*", "noext", true},
		{"*.TXT", "notes.txt", true},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"[x].txt", "[x].txt", true},
		{"[x].txt", "x.txt", false},
		{"a\\b", "a\\b", true},
		{"*b*", "abc", true},
		{"*b", "abc", false},
		// DOS wildcards, as cmd's "dir *.txt" and "dir file?.log" send them.
		{"<.txt", "notes.txt", true},
		{"<.txt", "notes.md", false},
		{"<.txt", "a.b.txt", true},
		{"file>.log", "file1.log", true},
		{"file>.log", "file.log", true},
		{"file>.log", "file12.log", false},
		{"name\"*", "name.txt", true}, // "name.*"
		{"name\"*", "name", true},
		{"name\"*", "names.txt", false},
		{"name\"", "name", true},
		{"name\"", "name.", true},
		{"<.<", "a.b", true},
	} {
		if got := matchPattern(tc.pattern, tc.name); got != tc.want {
			t.Errorf("matchPattern(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestTheRootHasNoParentEntry(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "sub"), 0755)
	d := newTestDrive(t, root, false)
	list := func(dir string) []string {
		_, id := d.create(t, dir, FileOpen, FileDirectoryFile)
		defer d.close(t, id)
		var names []string
		for initial := byte(1); ; initial = 0 {
			name := append(encodeUTF16LE(dir+"\\*"), 0, 0)
			payload := make([]byte, 32, 32+len(name))
			binary.LittleEndian.PutUint32(payload[0:4], FileNamesInformation)
			payload[4] = initial
			binary.LittleEndian.PutUint32(payload[5:9], uint32(len(name)))
			status, out := d.do(t, id, IrpDirControl, IrpMnQueryDir, append(payload, name...))
			if status == StatusNoMoreFiles {
				return names
			}
			if status != StatusSuccess {
				t.Fatalf("query directory: 0x%08X", status)
			}
			names = append(names, decodeUTF16LE(out[16:]))
		}
	}
	if got := list(""); join(got) != ".,sub" {
		t.Errorf("root lists %v, want [. sub]", got)
	}
	if got := list("\\sub"); join(got) != ".,.." {
		t.Errorf("sub lists %v, want [. ..]", got)
	}
}

func join(names []string) string {
	var b bytes.Buffer
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(n)
	}
	return b.String()
}

// The server's I/O requests are answered off the goroutine that delivers
// them, from a copy of their bytes.
func TestIORequestsRunOnTheirOwnGoroutine(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("data"), 0644)
	sent := make(chan []byte, 4)
	h := NewHandler(func(data []byte) error {
		sent <- append([]byte(nil), data...)
		return nil
	}, slog.New(slog.DiscardHandler), "PC")
	defer h.Close()
	h.AddDrive(1, "share", root, false)

	name := append(encodeUTF16LE("\\f.txt"), 0, 0)
	pdu := make([]byte, 4+20+32, 4+20+32+len(name))
	binary.LittleEndian.PutUint16(pdu[0:2], ComponentRDPDR)
	binary.LittleEndian.PutUint16(pdu[2:4], PakIDDeviceIORequest)
	binary.LittleEndian.PutUint32(pdu[4:8], 1)   // device
	binary.LittleEndian.PutUint32(pdu[12:16], 7) // completion
	binary.LittleEndian.PutUint32(pdu[16:20], IrpCreate)
	binary.LittleEndian.PutUint32(pdu[24+20:24+24], FileOpen)
	binary.LittleEndian.PutUint32(pdu[24+28:24+32], uint32(len(name)))
	pdu = append(pdu, name...)
	h.ProcessPDU(pdu)
	clear(pdu) // the caller's buffer is reused at once

	select {
	case reply := <-sent:
		if status := binary.LittleEndian.Uint32(reply[12:16]); status != StatusSuccess {
			t.Fatalf("create from a reused buffer: 0x%08X", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no completion")
	}
}

func TestARenameMovesTheOtherHandlesWithIt(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "dir"), 0755)
	os.WriteFile(filepath.Join(root, "dir", "a.txt"), []byte("inside"), 0644)
	d := newTestDrive(t, root, false)

	_, file := d.create(t, "\\dir\\a.txt", FileOpen, 0)
	_, dir := d.create(t, "\\dir", FileOpen, FileDirectoryFile)
	if status := d.setInfo(t, dir, FileRenameInformation, renameBuffer("\\dir2", false)); status != StatusSuccess {
		t.Fatalf("rename: 0x%08X", status)
	}
	if status, data := d.read(t, file, 10, 0); status != StatusSuccess || string(data) != "inside" {
		t.Errorf("reading through a handle under the renamed directory: 0x%08X %q", status, data)
	}
	if got := d.dev.files[file].path; got != "dir2/a.txt" {
		t.Errorf("the file's handle names %q, want dir2/a.txt", got)
	}
}

// A name that finds the file itself, as a change of case does on a
// case-insensitive file system, is no collision. A hard link stands in for
// that here.
func TestRenamingOntoTheSameFileIsNoCollision(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "foo.txt"), []byte("x"), 0644)
	if err := os.Link(filepath.Join(root, "foo.txt"), filepath.Join(root, "Foo.txt")); err != nil {
		t.Skip("hard links not supported:", err)
	}
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\foo.txt", FileOpen, 0)
	if status := d.setInfo(t, id, FileRenameInformation, renameBuffer("\\Foo.txt", false)); status != StatusSuccess {
		t.Errorf("renaming onto the same file: 0x%08X, want success", status)
	}
}

func TestUnchangedAndOutOfRangeTimesLeaveTheFileAlone(t *testing.T) {
	for _, ft := range []uint64{0, ^uint64(0), ^uint64(0) - 1, 1 << 63, 1<<63 - 1} {
		if got := setTime(ft); ft >= 1<<63 || ft == 0 {
			if !got.IsZero() {
				t.Errorf("setTime(%#x) = %v, want unchanged", ft, got)
			}
		} else if got.Year() < 1601 || got.Year() > 31000 {
			t.Errorf("setTime(%#x) = %v, an overflowed date", ft, got)
		}
	}
}

func TestTheVolumeIsTheSharedDirectorysOwn(t *testing.T) {
	root := t.TempDir()
	d := newTestDrive(t, root, false)
	query := func(class uint32) []byte {
		payload := make([]byte, 32)
		binary.LittleEndian.PutUint32(payload[0:4], class)
		status, out := d.do(t, 0, IrpQueryVolume, 0, payload)
		if status != StatusSuccess {
			t.Fatalf("volume class %d: 0x%08X", class, status)
		}
		return out[4:]
	}
	size := query(FileFsFullSizeInformation)
	totalBytes := binary.LittleEndian.Uint64(size[0:8]) * unitBytes
	if want, _, ok := diskSpace(root); ok && totalBytes != want/unitBytes*unitBytes {
		t.Errorf("total %d bytes, want the volume's %d", totalBytes, want)
	}
	if totalBytes <= 4<<30 && runtime.GOOS != "plan9" {
		t.Logf("a small volume: %d bytes", totalBytes)
	}
	attr := query(FileFsAttributeInformation)
	if name := decodeUTF16LE(attr[12:]); name != "NTFS" {
		t.Errorf("file system %q, want NTFS: FAT32 caps a file at 4 GiB", name)
	}
}

func TestNothingIsSentAfterClose(t *testing.T) {
	var sent int
	h := NewHandler(func([]byte) error { sent++; return nil }, slog.New(slog.DiscardHandler), "PC")
	h.Close()
	h.sendIOCompletion(1, 1, StatusSuccess, nil)
	if sent != 0 {
		t.Errorf("%d PDUs sent after Close", sent)
	}
}

// handshake runs the server's side of the handshake with the given minor
// version: once, or a second time after User Logged On. It returns the device
// count of the last list announced, and how many capability responses and
// device lists the last handshake (and a User Logged On after it) brought.
func handshake(t *testing.T, minor uint16, again, early bool) (devices uint32, caps, lists int) {
	t.Helper()
	var last []byte
	h := NewHandler(func(pdu []byte) error {
		switch binary.LittleEndian.Uint16(pdu[2:4]) {
		case PakIDDeviceListAnnounce:
			last = append([]byte(nil), pdu...)
			lists++
		case PakIDClientCoreCap:
			caps++
		}
		return nil
	}, slog.New(slog.DiscardHandler), "PC")
	defer h.Close()
	h.AddDrive(1, "share", t.TempDir(), false)
	header := func(id uint16, n int) []byte {
		b := make([]byte, n)
		binary.LittleEndian.PutUint16(b[0:2], ComponentRDPDR)
		binary.LittleEndian.PutUint16(b[2:4], id)
		return b
	}
	run := func() {
		announce := header(PakIDServerAnnounce, 12)
		binary.LittleEndian.PutUint16(announce[4:6], 1)
		binary.LittleEndian.PutUint16(announce[6:8], minor)
		h.ProcessPDU(announce)
		coreCap := header(PakIDServerCoreCap, 52)
		binary.LittleEndian.PutUint16(coreCap[4:6], 1)
		binary.LittleEndian.PutUint16(coreCap[8:10], CapGeneralType)
		binary.LittleEndian.PutUint16(coreCap[10:12], 44)
		binary.LittleEndian.PutUint32(coreCap[12:16], GeneralCapVersion2)
		h.ProcessPDU(coreCap)
		confirm := header(PakIDClientIDConfirm, 12)
		binary.LittleEndian.PutUint16(confirm[4:6], 1)
		binary.LittleEndian.PutUint16(confirm[6:8], minor)
		h.ProcessPDU(confirm)
	}
	loggedOn := header(PakIDUserLoggedOn, 4)
	if early {
		// Logged on already, and said again before the rerun handshake has
		// its capabilities.
		run()
		h.ProcessPDU(loggedOn)
		caps, lists = 0, 0
		announce := header(PakIDServerAnnounce, 12)
		binary.LittleEndian.PutUint16(announce[4:6], 1)
		binary.LittleEndian.PutUint16(announce[6:8], minor)
		h.ProcessPDU(announce)
		h.ProcessPDU(loggedOn)
		if lists != 0 {
			t.Errorf("a device list before the capability response")
		}
		run()
	} else if again {
		run()
		h.ProcessPDU(loggedOn)
		caps, lists = 0, 0
		run()
		// A server may say again that the user is logged on.
		h.ProcessPDU(loggedOn)
	} else {
		run()
		if minor != 0x0005 {
			if caps != 1 || lists != 0 {
				t.Errorf("before User Logged On: %d capability responses, %d lists; want 1, 0", caps, lists)
			}
			h.ProcessPDU(loggedOn)
		}
	}
	if last == nil {
		t.Fatal("no device list announced")
	}
	return binary.LittleEndian.Uint32(last[4:8]), caps, lists
}

func TestTheDrivesAreAnnouncedOnceAfterLogon(t *testing.T) {
	if n, caps, lists := handshake(t, 13, false, false); n != 1 || caps != 1 || lists != 1 {
		t.Errorf("a current server: %d devices, %d capability responses, %d lists; want 1, 1, 1", n, caps, lists)
	}
	if n, caps, lists := handshake(t, 0x0005, false, false); n != 1 || caps != 1 || lists != 1 {
		t.Errorf("an RDP 5.1 server, which sends no User Logged On: %d devices, %d capability responses, %d lists; want 1, 1, 1", n, caps, lists)
	}
	if n, caps, lists := handshake(t, 13, true, false); n != 1 || caps != 1 || lists != 1 {
		t.Errorf("a handshake run again after logon: %d devices, %d capability responses, %d lists; want 1, 1, 1", n, caps, lists)
	}
	if n, caps, lists := handshake(t, 13, false, true); n != 1 || caps != 1 || lists != 1 {
		t.Errorf("a rerun handshake told of the logon early: %d devices, %d capability responses, %d lists; want 1, 1, 1", n, caps, lists)
	}
}

// On a writable drive a file that is read-only here opens read-only for a
// request that only reads it, whether the server asks to open it or to open
// or create it; one that would write it is refused.
func TestAReadOnlyFileOpensReadOnlyToBeRead(t *testing.T) {
	if runtime.GOOS != "windows" && os.Getuid() == 0 {
		t.Skip("root opens a 0444 file read-write")
	}
	const readAccess = 0x00120089 // FILE_GENERIC_READ
	root := t.TempDir()
	file := filepath.Join(root, "ro.txt")
	os.WriteFile(file, []byte("read me"), 0o444)
	d := newTestDrive(t, root, false)
	for _, disposition := range []uint32{FileOpen, FileOpenIf} {
		status, id := d.createFor(t, readAccess, "\\ro.txt", disposition, 0)
		if status != StatusSuccess {
			t.Errorf("disposition %d: 0x%08X, want success", disposition, status)
			continue
		}
		if status, data := d.read(t, id, 10, 0); status != StatusSuccess || string(data) != "read me" {
			t.Errorf("disposition %d: read 0x%08X %q", disposition, status, data)
		}
		d.close(t, id)

		if status, _ := d.createFor(t, 0x0012019F, "\\ro.txt", disposition, 0); status != StatusAccessDenied {
			t.Errorf("disposition %d: opening it to write: 0x%08X, want STATUS_ACCESS_DENIED", disposition, status)
		}
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the read-only file is gone: %v", err)
	}
}

func TestALongPatternIsRefused(t *testing.T) {
	d := newTestDrive(t, t.TempDir(), false)
	_, dir := d.create(t, "\\", FileOpen, FileDirectoryFile)
	pattern := encodeUTF16LE("\\" + strings.Repeat("a", 10000))
	payload := make([]byte, 32+len(pattern))
	binary.LittleEndian.PutUint32(payload[0:4], FileBothDirectoryInformation)
	payload[4] = 1
	binary.LittleEndian.PutUint32(payload[5:9], uint32(len(pattern)))
	copy(payload[32:], pattern)
	if status, _ := d.do(t, dir, IrpDirControl, IrpMnQueryDir, payload); status != StatusObjectNameInvalid {
		t.Errorf("a 10000-character pattern: 0x%08X, want STATUS_OBJECT_NAME_INVALID", status)
	}
}

func TestALockIsAnsweredWithItsPadding(t *testing.T) {
	d := newTestDrive(t, t.TempDir(), false)
	_, id := d.create(t, "\\f", FileCreate, 0)
	if status, out := d.do(t, id, IrpLockControl, 0, make([]byte, 32)); status != StatusSuccess || len(out) != 5 {
		t.Errorf("lock: 0x%08X with %d bytes, want success with 5", status, len(out))
	}
}

// A handle that lost its file still deletes it on close.
func TestAHandleWithoutItsFileStillDeletes(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\f", FileOpen, 0)
	disposition := []byte{1}
	if status := d.setInfo(t, id, FileDispositionInformation, disposition); status != StatusSuccess {
		t.Fatalf("disposition: 0x%08X", status)
	}
	of := d.dev.files[id]
	of.f.Close()
	of.f = nil
	d.close(t, id)
	if _, err := os.Stat(filepath.Join(root, "f")); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
}

// The drives are announced in order of device ID, not of map iteration.
func TestDrivesAreAnnouncedInOrderOfID(t *testing.T) {
	var list []byte
	h := NewHandler(func(pdu []byte) error {
		if binary.LittleEndian.Uint16(pdu[2:4]) == PakIDDeviceListAnnounce {
			list = append([]byte(nil), pdu...)
		}
		return nil
	}, slog.New(slog.DiscardHandler), "PC")
	defer h.Close()
	for _, id := range []uint32{3, 1, 4, 2} {
		h.AddDrive(id, fmt.Sprintf("d%d", id), t.TempDir(), false)
	}
	h.sendDeviceList()
	off := 8
	for want := uint32(1); want <= 4; want++ {
		if got := binary.LittleEndian.Uint32(list[off+4 : off+8]); got != want {
			t.Fatalf("device %d announced where %d belongs", got, want)
		}
		off += 20 + int(binary.LittleEndian.Uint32(list[off+16:off+20]))
	}
}

// Explorer clears the read-only attribute of a file before it deletes it;
// rm through xrdp does not, and deletes it anyway, as on Unix.
func TestAReadOnlyFileCanBeDeleted(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "ro.txt")
	os.WriteFile(file, []byte("x"), 0o444)
	d := newTestDrive(t, root, false)
	_, id := d.createFor(t, 0x00120089|0x00000100, "\\ro.txt", FileOpen, 0) // read, write attributes
	basic := make([]byte, 36)
	binary.LittleEndian.PutUint32(basic[32:36], FileAttrNormal)
	if status := d.setInfo(t, id, FileBasicInformation, basic); status != StatusSuccess {
		t.Fatalf("clearing read-only: 0x%08X", status)
	}
	if status := d.setInfo(t, id, FileDispositionInformation, []byte{1}); status != StatusSuccess {
		t.Fatalf("marking it for deletion after: 0x%08X", status)
	}
	d.close(t, id)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}

	os.WriteFile(file, []byte("x"), 0o644)
	_, id = d.create(t, "\\ro.txt", FileOpen, 0)
	binary.LittleEndian.PutUint32(basic[32:36], FileAttrReadOnly)
	if status := d.setInfo(t, id, FileBasicInformation, basic); status != StatusSuccess {
		t.Fatalf("setting read-only: 0x%08X", status)
	}
	d.close(t, id)
	if fi, _ := os.Stat(file); fi == nil || fi.Mode().Perm()&0222 != 0 {
		t.Errorf("after setting read-only the mode is %v", fi.Mode())
	}

	os.WriteFile(file, []byte("x"), 0o444)
	if status, id := d.createFor(t, 0x00010080, "\\ro.txt", FileOpen, FileDeleteOnClose); status != StatusSuccess {
		t.Errorf("opening a read-only file to delete it: 0x%08X", status)
	} else {
		d.close(t, id)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the read-only file deleted on close is still there: %v", err)
	}
}

// A file that opened read-only because its file system is read-only (or it
// is in use elsewhere) cannot be deleted, so the delete is refused when it is
// asked for rather than failing unseen at close.
func TestAFileOnAReadOnlyFileSystemIsNotMarkedForDeletion(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\f", FileOpen, 0)
	d.dev.files[id].rwErr = &fs.PathError{Op: "open", Path: "f", Err: syscall.EROFS}
	if status := d.setInfo(t, id, FileDispositionInformation, []byte{1}); status != StatusAccessDenied {
		t.Errorf("marking it for deletion: 0x%08X, want STATUS_ACCESS_DENIED", status)
	}
	if !d.dev.deletable("f", nil) || !d.dev.deletable("f", fs.ErrPermission) || d.dev.deletable("f", syscall.EROFS) {
		t.Error("deletable: only a refused permission (or none) leaves the directory to decide")
	}
}

// A read-only file in a directory that cannot be written cannot be deleted;
// the delete is refused when it is asked for, not lost at close.
func TestAReadOnlyFileInAReadOnlyDirectoryIsNotDeleted(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs Unix permissions that apply to this user")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	os.Mkdir(dir, 0o755)
	file := filepath.Join(dir, "ro.txt")
	os.WriteFile(file, []byte("x"), 0o444)
	os.Chmod(dir, 0o555)
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	d := newTestDrive(t, root, false)
	if status, _ := d.createFor(t, 0x00010080, "\\dir\\ro.txt", FileOpen, FileDeleteOnClose); status == StatusSuccess {
		t.Error("opening it to delete it on close succeeded")
	}
	_, id := d.createFor(t, 0x00120089, "\\dir\\ro.txt", FileOpen, 0)
	if status := d.setInfo(t, id, FileDispositionInformation, []byte{1}); status == StatusSuccess {
		t.Error("marking it for deletion succeeded")
	}
	d.close(t, id)
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file is gone: %v", err)
	}
}

// A file made read-only while it is open still reads after a rename.
func TestAFileMadeReadOnlyKeepsWorkingAfterARename(t *testing.T) {
	if runtime.GOOS != "windows" && os.Getuid() == 0 {
		t.Skip("root opens a 0444 file read-write")
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "tmp"), []byte("data"), 0o644)
	d := newTestDrive(t, root, false)
	_, id := d.create(t, "\\tmp", FileOpen, 0)
	basic := make([]byte, 36)
	binary.LittleEndian.PutUint32(basic[32:36], FileAttrReadOnly)
	if status := d.setInfo(t, id, FileBasicInformation, basic); status != StatusSuccess {
		t.Fatalf("setting read-only: 0x%08X", status)
	}
	if status := d.setInfo(t, id, FileRenameInformation, renameBuffer("\\final", false)); status != StatusSuccess {
		t.Fatalf("rename: 0x%08X", status)
	}
	if status, data := d.read(t, id, 10, 0); status != StatusSuccess || string(data) != "data" {
		t.Errorf("reading after the rename: 0x%08X %q", status, data)
	}
}
