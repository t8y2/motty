package cliprdr

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func TestClipboardDisabledDuringLock(t *testing.T) {
	// Pause the outgoing LOCK just before it reaches the server. Closing
	// sharing at this point must not put UNLOCK ahead of it on the wire.
	var handler *Handler
	var sent []uint16
	var locked, unlocked uint32
	handler = NewHandler(func(data []byte) error {
		kind, _, payload, err := decodePDU(data)
		if err != nil {
			return err
		}
		switch kind {
		case CBLockClipData:
			handler.SetEnabled(false)
			locked = binary.LittleEndian.Uint32(payload)
		case CBUnlockClipData:
			unlocked = binary.LittleEndian.Uint32(payload)
		}
		sent = append(sent, kind)
		return nil
	}, testLog)
	announceFileFormats(handler)
	sent = nil
	_ = handler.RequestRemoteFileList()
	if !slices.Equal(sent, []uint16{CBLockClipData, CBUnlockClipData}) || locked == 0 || locked != unlocked || len(handler.pendingData) != 0 {
		t.Fatalf("sent %v, lock %d, unlock %d, pending %v", sent, locked, unlocked, handler.pendingData)
	}
}

func TestClipboardPauseKeepsOnlyThePromisedFileList(t *testing.T) {
	server := fileListServer(t, []fileEntry{{name: "a.txt", size: 3}}, map[string][]byte{"a.txt": []byte("abc")})
	_, version := requestFileList(t, server)
	handler := server.handler
	handler.Pause(version)
	if handler.Enabled() || !errors.Is(handler.RequestRemoteFileList(), ErrClipboardDisabled) ||
		!errors.Is(handler.DownloadRemoteFiles(version), ErrClipboardDisabled) {
		t.Fatal("paused sharing allowed a new transfer")
	}
	announceTextFormat(handler)
	handler.ProcessPDU(encodeFormatListLong(nil))
	if data, err := handler.ReadRemoteFileRange(version, 0, 1, 2); err != nil || string(data) != "bc" {
		t.Fatalf("paste in another window could not read the promised range: %q, %v", data, err)
	}
	handler.SetEnabled(false)
	if _, err := handler.ReadRemoteFileRange(version, 0, 0, 3); !errors.Is(err, errFileListGone) {
		t.Fatalf("read after disabling paused sharing: %v", err)
	}
	if server.locked == 0 || server.unlocked != server.locked {
		t.Fatalf("disabled while paused: lock %d, unlock %d", server.locked, server.unlocked)
	}
}

func TestClipboardPauseDropsAnUnpromisedVersion(t *testing.T) {
	server := fileListServer(t, []fileEntry{{name: "a.txt", size: 3}}, map[string][]byte{"a.txt": []byte("abc")})
	_, version := requestFileList(t, server)
	server.handler.Pause(version + 1)
	if _, err := server.handler.ReadRemoteFileRange(version, 0, 0, 3); !errors.Is(err, errFileListGone) {
		t.Fatalf("unpromised list retained: %v", err)
	}
	if server.locked == 0 || server.unlocked != server.locked {
		t.Fatalf("mismatched version: lock %d, unlock %d", server.locked, server.unlocked)
	}
}

func TestClipboardPauseExpiresUnlockedFilesOnServerCopy(t *testing.T) {
	server := fileListServer(t, []fileEntry{{name: "a.txt", size: 3}}, map[string][]byte{"a.txt": []byte("abc")})
	handler := server.handler
	handler.ProcessPDU(encodeCapsPDU(CBCapsVersion2, CBStreamFileclipEnabled))
	_, version := requestFileList(t, server)
	handler.Pause(version)
	if data, err := handler.ReadRemoteFileRange(version, 0, 0, 1); err != nil || string(data) != "a" {
		t.Fatalf("read before the new copy: %q, %v", data, err)
	}
	announceFileFormats(handler)
	if _, err := handler.ReadRemoteFileRange(version, 0, 0, 3); !errors.Is(err, errFileListGone) {
		t.Fatalf("read an index after the server replaced an unlocked list: %v", err)
	}
}

func TestClipboardEnablePreservesCopyMadeWithSharingOff(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	server.h.SetEnabled(false)
	server.take()
	server.h.OnRemoteCopy(func(bool, bool, bool) { t.Fatal("read a copy while sharing was off") })
	server.h.ProcessPDU(encodeFormatListLong([]FormatListEntry{{FormatID: CFDIB}}))
	if kind, flags, _ := server.last(t); kind != CBFormatListResponse || flags != CBResponseOK {
		t.Fatal("unacknowledged server list")
	}
	server.h.SetEnabled(true)
	if sent := server.take(); len(sent) != 0 || !server.h.OfferStatus().Remote {
		t.Fatalf("enabling sharing displaced the server copy: %x, %+v", sent, server.h.OfferStatus())
	}
}

func TestClipboardClearWhileDisabledReleasesRemoteOwnership(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		copyBefore bool
	}{
		{"copy before disabling", true},
		{"copy while disabled", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			server := newFileServer(t, allFileCaps)
			handler := server.h
			if scenario.copyBefore {
				announceTextFormat(handler)
			}
			handler.SetEnabled(false)
			handler.OnRemoteCopy(func(bool, bool, bool) { t.Fatal("read a copy while sharing was off") })
			if !scenario.copyBefore {
				announceTextFormat(handler)
			}
			server.take()
			handler.ProcessPDU(encodeFormatListLong(nil))
			if kind, flags, _ := server.last(t); kind != CBFormatListResponse || flags != CBResponseOK {
				t.Fatal("unacknowledged server clear")
			}
			handler.SetEnabled(true)
			if status := handler.OfferStatus(); status.Remote {
				t.Fatalf("cleared server clipboard still owns the next paste: %+v", status)
			}
			if kind, _, _ := server.last(t); kind != CBFormatList {
				t.Fatal("sharing did not resume local announcements")
			}
		})
	}
}

func TestClipboardLocalCopyCancelsRemoteDownload(t *testing.T) {
	stage := t.TempDir()
	t.Setenv("TMPDIR", stage)
	t.Setenv("TMP", stage)
	t.Setenv("TEMP", stage)
	content := bytes.Repeat([]byte("x"), 1<<20)
	server := startFileServer(t, []fileEntry{{name: "old.bin", size: uint64(len(content))}}, map[string][]byte{"old.bin": content})
	ended := make(chan struct{})
	copied, delivered := false, false
	server.handler.OnRemoteFilesProgress(func(progress RemoteFilesProgress) {
		if !copied && progress.Active && progress.Done > 0 {
			copied = true
			if err := server.handler.SetLocalClipboard("new text"); err != nil {
				t.Error(err)
			}
		}
		if !progress.Active {
			close(ended)
		}
	})
	server.handler.OnRemoteFiles(func(RemoteFiles, error) { delivered = true })
	if err := server.handler.RequestRemoteFiles(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("old download did not stop")
	}
	entries, err := os.ReadDir(stage)
	if err != nil || !copied || delivered || len(entries) != 0 {
		t.Fatalf("copied %v, delivered %v, staged %v, error %v", copied, delivered, entries, err)
	}
	if server.locked == 0 || server.locked != server.unlocked {
		t.Fatalf("lock %d, unlock %d", server.locked, server.unlocked)
	}
}

func TestClipboardCopyDuringFileListDecode(t *testing.T) {
	server := newReceiveServer(t, nil, nil)
	handler := server.handler
	announceFileFormats(handler)
	// The response has already passed its first epoch check. A local
	// change during decoding must stop either kind of delivery.
	generation, _ := handler.RemoteFileVersions()
	handler.OnRemoteFiles(func(RemoteFiles, error) { t.Error("unexpected download") })
	handler.OnRemoteFileList(func([]RemoteFile, uint64, error) { t.Error("unexpected list") })
	handler.InvalidateReads()
	handler.startRemoteFiles(nil, generation, 0)
	handler.startRemoteFileList(nil, generation, 0)
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if handler.downloadSerial != 0 || handler.lazyVersion != 0 {
		t.Fatal("stale list started a new transfer")
	}
}

func TestClipboardDiscardOnlyRemovesTheStagedDownload(t *testing.T) {
	server := startFileServer(t, []fileEntry{{name: "file.txt", size: 1}}, map[string][]byte{"file.txt": []byte("a")})
	completed := make(chan RemoteFiles, 1)
	server.handler.OnRemoteFiles(func(files RemoteFiles, err error) {
		if err != nil {
			t.Error(err)
		}
		completed <- files
	})
	if err := server.handler.RequestRemoteFiles(); err != nil {
		t.Fatal(err)
	}
	select {
	case files := <-completed:
		if files.Discard == nil || files.Dir == "" {
			t.Fatal("missing staging directory or cleanup")
		}
		staged, unrelated := files.Dir, t.TempDir()
		files.Dir, files.Paths = unrelated, []string{unrelated}
		files.Discard()
		if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("discard left the download behind: %v", err)
		}
		if _, err := os.Stat(unrelated); err != nil {
			t.Fatalf("discard changed an unrelated directory: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the download did not complete")
	}
}
