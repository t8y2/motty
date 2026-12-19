package cliprdr

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func respondToFormatList(handler *Handler, flags uint16) {
	handler.ProcessPDU(encodePDU(CBFormatListResponse, flags, nil))
}

// Only the picture goes on the wire. A paste waiting for it must still be
// able to recognize its version when the handshake finishes.
func TestInitialClipboardListKeepsTheLastCachedVersion(t *testing.T) {
	handler := NewHandler(func([]byte) error { return nil }, testLog)
	if err := handler.SetLocalClipboard("first"); err != nil {
		t.Fatal(err)
	}
	first := handler.OfferStatus()
	if err := handler.SetLocalImage(createTestPNG(t, 2, 2)); err != nil {
		t.Fatal(err)
	}
	picture := handler.OfferStatus()
	if first.Version == 0 || picture.Version == 0 || first.Version == picture.Version || picture.Ready {
		t.Fatalf("cached text = %+v, picture = %+v", first, picture)
	}
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if status := handler.OfferStatus(); !status.Ready || !status.Pending || status.Version != picture.Version {
		t.Fatalf("after handshake: %+v, want pending version %d", status, picture.Version)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.OfferStatus(); !status.Accepted || status.Version != picture.Version {
		t.Fatalf("after first response: %+v, want accepted version %d", status, picture.Version)
	}
}

func TestInvalidatedCopyIsNotAnnouncedAtHandshake(t *testing.T) {
	var sent [][]byte
	handler := NewHandler(func(data []byte) error {
		sent = append(sent, data)
		return nil
	}, testLog)
	if err := handler.SetLocalClipboard("copied before focus changed"); err != nil {
		t.Fatal(err)
	}
	handler.InvalidateReads()
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if len(sent) != 2 {
		t.Fatalf("sent %d PDUs, want capabilities and the initial format list", len(sent))
	}
	if kind, _, payload, err := decodePDU(sent[1]); err != nil || kind != CBFormatList || len(payload) != 0 {
		t.Fatalf("initial list after invalidation: kind = %d, payload = %x, error = %v", kind, payload, err)
	}
}

func TestEmptyServerListCrossingTheFirstLocalOffer(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	if err := server.h.SetLocalClipboard("first"); err != nil {
		t.Fatal(err)
	}
	first := server.h.OfferStatus()
	server.take()
	server.h.ProcessPDU(encodeFormatListLong(nil))
	if kind, flags, _ := server.last(t); kind != CBFormatListResponse || flags != CBResponseOK {
		t.Fatal("the server's empty format list was not acknowledged")
	}
	respondToFormatList(server.h, CBResponseOK) // our empty handshake
	if status := server.h.OfferStatus(); status.Remote || status.Version != first.Version || !status.Pending || status.Accepted {
		t.Fatalf("empty handshake or list disturbed the pending copy: %+v", status)
	}
	respondToFormatList(server.h, CBResponseOK)
	if status := server.h.OfferStatus(); !status.Accepted || status.Version != first.Version {
		t.Fatalf("the first copy was never confirmed: %+v", status)
	}
}

func TestFailedSendDoesNotConsumeTheNextOffersReply(t *testing.T) {
	var sendError error
	handler := NewHandler(func([]byte) error { return sendError }, testLog)
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	sendError = errors.New("send failed")
	if err := handler.SetLocalClipboard("lost"); !errors.Is(err, sendError) {
		t.Fatalf("send failure = %v", err)
	}
	sendError = nil
	if err := handler.SetLocalClipboard("delivered"); err != nil {
		t.Fatal(err)
	}
	respondToFormatList(handler, CBResponseFail) // empty handshake
	if status := handler.OfferStatus(); status.Rejected || !status.Pending {
		t.Fatalf("earlier response rejected the current copy: %+v", status)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.OfferStatus(); !status.Accepted {
		t.Fatalf("failed send consumed the next response: %+v", status)
	}
}

func TestInvalidatedOfferCannotConfirmTheSameTextAgain(t *testing.T) {
	handler := newFileServer(t, allFileCaps).h
	respondToFormatList(handler, CBResponseOK)
	if err := handler.SetLocalClipboard("same text"); err != nil {
		t.Fatal(err)
	}
	first := handler.OfferStatus()
	handler.InvalidateReads()
	if status := handler.OfferStatus(); status.Pending || status.Accepted {
		t.Fatalf("invalidated copy still current: %+v", status)
	}
	if err := handler.SetLocalClipboard("same text"); err != nil {
		t.Fatal(err)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.OfferStatus(); status.Version == first.Version || status.Accepted || !status.Pending {
		t.Fatalf("an old response confirmed a new copy of the same text: %+v", status)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.OfferStatus(); !status.Accepted {
		t.Fatalf("second response failed to confirm the new copy: %+v", status)
	}
	handler.InvalidateReads()
	if status := handler.OfferStatus(); status.Accepted {
		t.Fatalf("old confirmation survived invalidation: %+v", status)
	}
}

func TestFastReplyIsMatchedBeforeSendReturns(t *testing.T) {
	var handler *Handler
	handler = NewHandler(func(data []byte) error {
		if kind, _, _, _ := decodePDU(data); kind == CBFormatList {
			respondToFormatList(handler, CBResponseOK)
		}
		return nil
	}, testLog)
	handler.OnOfferChanged(func() { _ = handler.OfferStatus() })
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if err := handler.SetLocalClipboard("ready"); err != nil {
		t.Fatal(err)
	}
	if status := handler.OfferStatus(); status.Version == 0 || !status.Accepted || status.Pending {
		t.Fatalf("reply during send = %+v", status)
	}
}

func TestRemoteOwnershipStartsWithTheFormatList(t *testing.T) {
	handler := newFileServer(t, allFileCaps).h
	respondToFormatList(handler, CBResponseOK)
	wakes := 0
	handler.OnOfferChanged(func() { wakes++ })
	var previous uint64
	for _, format := range []FormatListEntry{
		{FormatID: CFUnicodeText},
		{FormatID: CFDIB},
		{FormatID: 0xc010, FormatName: "Private"},
	} {
		if err := handler.SetLocalClipboard("old local copy"); err != nil {
			t.Fatal(err)
		}
		if handler.OfferStatus().Remote {
			t.Fatal("a new local copy left ownership with the server")
		}
		wakes = 0
		handler.ProcessPDU(encodeFormatListLong([]FormatListEntry{format}))
		current := handler.OfferStatus()
		if !current.Remote || current.RemoteVersion == 0 || current.RemoteVersion == previous || wakes == 0 {
			t.Fatalf("remote format %+v: status = %+v, wakes = %d", format, current, wakes)
		}
		respondToFormatList(handler, CBResponseOK) // late reply to the local copy
		if status := handler.OfferStatus(); !status.Remote || status.RemoteVersion != current.RemoteVersion || status.Accepted || status.Pending {
			t.Fatalf("old local confirmation displaced the remote copy: %+v", status)
		}
		// The next remote copy may have identical formats but different content.
		handler.ProcessPDU(encodeFormatListLong([]FormatListEntry{format}))
		next := handler.OfferStatus()
		if !next.Remote || next.RemoteVersion == current.RemoteVersion || next.RemoteVersion == 0 {
			t.Fatalf("repeated remote format reused a version: %+v -> %+v", current, next)
		}
		previous = next.RemoteVersion
	}
	handler.InvalidateReads()
	if handler.OfferStatus().Remote {
		t.Fatal("invalidation left the remote copy current")
	}
}

func TestCancelledFileOfferLeavesTheCurrentCopyAlone(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	respondToFormatList(server.h, CBResponseOK)
	if err := server.h.SetLocalClipboard("newer text"); err != nil {
		t.Fatal(err)
	}
	respondToFormatList(server.h, CBResponseOK)
	before := server.h.OfferStatus()
	server.take()
	path := filepath.Join(t.TempDir(), "note.txt")
	writeFile(t, path, "hello")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := server.h.SetLocalFilesContext(cancelled, []string{path}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled file offer = %v", err)
	}
	if after := server.h.OfferStatus(); after != before || len(server.take()) != 0 {
		t.Fatalf("cancelled file offer changed the clipboard: %+v -> %+v", before, after)
	}
}

func TestTurningOffOnlyWithdrawsALocalCopy(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	if err := server.h.SetLocalClipboard("local"); err != nil {
		t.Fatal(err)
	}
	server.take()
	server.h.SetEnabled(false)
	if kind, _, payload := server.last(t); kind != CBFormatList || len(payload) != 0 {
		t.Fatalf("withdrawal = %d, %x", kind, payload)
	}
	server.h.SetEnabled(true)
	if err := server.h.SetLocalClipboard("old"); err != nil {
		t.Fatal(err)
	}
	server.h.ProcessPDU(encodeFormatListLong([]FormatListEntry{{FormatID: CFDIB}}))
	remote := server.h.OfferStatus()
	server.take()
	server.h.SetEnabled(false)
	if sent := server.take(); len(sent) != 0 {
		t.Fatalf("switching off overwrote a remote copy: %x", sent)
	}
	server.h.ProcessPDU(encodeFormatListLong([]FormatListEntry{{FormatID: CFUnicodeText}}))
	if kind, flags, _ := server.last(t); kind != CBFormatListResponse || flags != CBResponseOK {
		t.Fatal("the disabled channel did not acknowledge the server's format list")
	}
	if status := server.h.OfferStatus(); status.RemoteVersion != remote.RemoteVersion {
		t.Fatalf("disabled channel accepted another remote copy: %+v -> %+v", remote, status)
	}
	server.h.SetEnabled(true)
	if sent := server.take(); len(sent) != 0 {
		t.Fatalf("switching on overwrote a remote copy: %x", sent)
	}
}

func TestSupersededFileScanDoesNotPublish(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "note.txt"), "hello")
	for _, tc := range []struct {
		name   string
		change func(*Handler, context.CancelFunc)
	}{
		{"new text", func(h *Handler, _ context.CancelFunc) { _ = h.SetLocalClipboard("newer") }},
		{"lost focus", func(h *Handler, _ context.CancelFunc) { h.InvalidateReads() }},
		{"server copied", func(h *Handler, _ context.CancelFunc) { announceTextFormat(h) }},
		{"sharing restarted", func(h *Handler, _ context.CancelFunc) { h.SetEnabled(false); h.SetEnabled(true) }},
		{"closed", func(h *Handler, _ context.CancelFunc) { h.Close() }},
		{"cancelled", func(_ *Handler, cancel context.CancelFunc) { cancel() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newFileServer(t, allFileCaps)
			handler := server.h
			if err := handler.SetLocalClipboard("previous"); err != nil {
				t.Fatal(err)
			}
			server.take()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// Pause while the file walk owns the clipboard, before it publishes.
			started := make(chan struct{})
			resume := make(chan struct{})
			handler.OnOfferChanged(func() {
				handler.OnOfferChanged(nil)
				close(started)
				<-resume
			})
			done := make(chan error, 1)
			go func() {
				_, err := handler.SetLocalFilesContext(ctx, []string{dir})
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				close(resume)
				t.Fatal("file walk did not start")
			}
			tc.change(handler, cancel)
			before := handler.OfferStatus()
			server.take()
			close(resume)
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("superseded file offer returned %v", err)
			}
			if after := handler.OfferStatus(); before != after || len(server.take()) != 0 {
				t.Fatalf("the file walk overwrote the newer clipboard: %+v -> %+v", before, after)
			}
		})
	}
}

func TestLocalInvalidationKeepsPromisedRemoteFilesReadable(t *testing.T) {
	server := fileListServer(t, []fileEntry{{name: "a.txt", size: 3}}, map[string][]byte{"a.txt": []byte("abc")})
	_, version := requestFileList(t, server)
	defer server.handler.ReleaseRemoteFileList(version)
	server.handler.InvalidateReads()
	if err := server.handler.SetLocalClipboard("a newer local copy"); err != nil {
		t.Fatal(err)
	}
	got, err := server.handler.ReadRemoteFileRange(version, 0, 0, 3)
	if err != nil || string(got) != "abc" {
		t.Fatalf("promised file after invalidation = %q, %v", got, err)
	}
}

func TestClipboardInvalidationPreservesOnlyExistingLocks(t *testing.T) {
	server, _, _ := copyTree(t)
	id := uint32(45)
	server.h.ProcessPDU(lockPDU(CBLockClipData, id))
	server.h.InvalidateReads()
	server.h.ProcessPDU(encodeFormatDataRequest(formatIDFileGroupDescriptorW))
	if _, flags, _ := server.last(t); flags != CBResponseFail {
		t.Fatal("the invalidated file list was still advertised")
	}
	fresh := id + 1
	server.h.ProcessPDU(lockPDU(CBLockClipData, fresh))
	for _, lock := range []*uint32{nil, &fresh} {
		if ok, _, _ := fileContents(t, server, contentsRequest(1, 0, FileContentsRange, 0, 5, lock)); ok {
			t.Fatal("a new read of the invalidated file succeeded")
		}
	}
	ok, _, data := fileContents(t, server, contentsRequest(1, 0, FileContentsRange, 0, 5, &id))
	if !ok || string(data) != "hello" {
		t.Fatalf("locked file after invalidation: ok = %v, data = %q", ok, data)
	}
}
