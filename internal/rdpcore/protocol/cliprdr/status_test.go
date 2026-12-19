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

func requirePendingOffer(t *testing.T, handler *Handler, previous uint64) uint64 {
	t.Helper()
	status := handler.ClipboardStatus()
	if status.Offered <= previous || status.Accepted == status.Offered || status.Rejected == status.Offered {
		t.Fatalf("clipboard status = %+v, want a new pending offer after %d", status, previous)
	}
	return status.Offered
}

func TestClipboardStatusWaitsForTheInitialListResponse(t *testing.T) {
	handler := NewHandler(func([]byte) error { return nil }, testLog)
	wakes := 0
	handler.OnClipboardStatus(func() { wakes++ })
	if err := handler.SetLocalClipboard("first"); err != nil {
		t.Fatal(err)
	}
	first := requirePendingOffer(t, handler, 0)
	if err := handler.SetLocalImage(createTestPNG(t, 2, 2)); err != nil {
		t.Fatal(err)
	}
	picture := requirePendingOffer(t, handler, first)
	if handler.ClipboardStatus().Ready {
		t.Fatal("the clipboard was ready before the handshake")
	}

	// Only the picture made it onto the wire. A single response confirms it.
	wakes = 0
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if status := handler.ClipboardStatus(); !status.Ready || status.Offered != picture || status.Accepted != 0 || wakes == 0 {
		t.Fatalf("after handshake: status = %+v, wakes = %d", status, wakes)
	}
	wakes = 0
	respondToFormatList(handler, CBResponseOK)
	if status := handler.ClipboardStatus(); status.Accepted != picture || wakes == 0 {
		t.Fatalf("after acceptance: status = %+v, wakes = %d", status, wakes)
	}
}

// Format list responses carry no id. Every list on the wire, including the
// empty handshake and re-enable lists, must account for exactly one response.
func TestClipboardStatusMatchesRepliesToTheListsSent(t *testing.T) {
	handler := newFileServer(t, allFileCaps).h
	if status := handler.ClipboardStatus(); !status.Ready || status.Offered != 0 {
		t.Fatalf("empty handshake list = %+v", status)
	}
	if err := handler.SetLocalClipboard("first"); err != nil {
		t.Fatal(err)
	}
	first := requirePendingOffer(t, handler, 0)
	if err := handler.SetLocalClipboard("second"); err != nil {
		t.Fatal(err)
	}
	second := requirePendingOffer(t, handler, first)
	respondToFormatList(handler, CBResponseOK) // empty handshake
	respondToFormatList(handler, CBResponseOK) // first
	if status := handler.ClipboardStatus(); status.Offered != second || status.Accepted == second {
		t.Fatalf("an earlier response confirmed the second copy: %+v", status)
	}
	wakes := 0
	handler.OnClipboardStatus(func() { wakes++ })
	respondToFormatList(handler, CBResponseFail) // second
	if status := handler.ClipboardStatus(); status.Rejected != second || status.Accepted == second || wakes == 0 {
		t.Fatalf("after refusal: status = %+v, wakes = %d", status, wakes)
	}

	handler.SetEnabled(false)
	handler.SetEnabled(true)
	if err := handler.SetLocalClipboard("third"); err != nil {
		t.Fatal(err)
	}
	third := requirePendingOffer(t, handler, second)
	respondToFormatList(handler, CBResponseOK)   // withdraw the local list
	respondToFormatList(handler, CBResponseFail) // empty re-enable list
	if status := handler.ClipboardStatus(); status.Rejected == third {
		t.Fatalf("re-enable response rejected the third copy: %+v", status)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.ClipboardStatus(); status.Accepted != third {
		t.Fatalf("third copy was not accepted: %+v", status)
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
	server.take()
	server.h.SetEnabled(false)
	if sent := server.take(); len(sent) != 0 {
		t.Fatalf("switching off overwrote a remote copy: %x", sent)
	}
}

func TestInvalidatingAnOfferKeepsItsPlaceInTheReplyOrder(t *testing.T) {
	handler := newFileServer(t, allFileCaps).h
	respondToFormatList(handler, CBResponseOK)
	if err := handler.SetLocalClipboard("same text"); err != nil {
		t.Fatal(err)
	}
	old := requirePendingOffer(t, handler, 0)
	handler.InvalidateClipboard()
	if status := handler.ClipboardStatus(); !status.Ready || status.Offered != 0 {
		t.Fatalf("invalidated clipboard = %+v", status)
	}
	if err := handler.SetLocalClipboard("same text"); err != nil {
		t.Fatal(err)
	}
	current := requirePendingOffer(t, handler, old)
	respondToFormatList(handler, CBResponseOK)
	if status := handler.ClipboardStatus(); status.Accepted != 0 {
		t.Fatalf("accepted an invalidated offer: %+v", status)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.ClipboardStatus(); status.Accepted != current {
		t.Fatalf("current offer was not accepted: %+v", status)
	}
	handler.InvalidateClipboard()
	if status := handler.ClipboardStatus(); status.Offered != 0 || status.Accepted != 0 || status.Rejected != 0 {
		t.Fatalf("old confirmation survived invalidation: %+v", status)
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
	handler.InvalidateClipboard()
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if len(sent) != 2 {
		t.Fatalf("sent %d PDUs, want capabilities and the initial format list", len(sent))
	}
	if kind, _, payload, err := decodePDU(sent[1]); err != nil || kind != CBFormatList || len(payload) != 0 {
		t.Fatalf("initial list after invalidation: kind = %d, payload = %x, error = %v", kind, payload, err)
	}
}

func TestFailedSendDoesNotConsumeAnotherOffersReply(t *testing.T) {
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
	current := requirePendingOffer(t, handler, 0)
	respondToFormatList(handler, CBResponseFail) // empty handshake
	if status := handler.ClipboardStatus(); status.Rejected == current {
		t.Fatalf("earlier response rejected the current copy: %+v", status)
	}
	respondToFormatList(handler, CBResponseOK)
	if status := handler.ClipboardStatus(); status.Accepted != current {
		t.Fatalf("failed send consumed the next response: %+v", status)
	}
}

func TestClipboardInvalidationPreservesALockedFileRead(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	respondToFormatList(server.h, CBResponseOK)
	path := filepath.Join(t.TempDir(), "note.txt")
	writeFile(t, path, "hello")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := server.h.SetLocalFilesContext(cancelled, []string{path}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled file offer = %v", err)
	}
	if len(server.take()) != 0 || server.h.ClipboardStatus().Offered != 0 {
		t.Fatal("a cancelled file selection was announced")
	}
	if _, err := server.h.SetLocalFilesContext(context.Background(), []string{path}); err != nil {
		t.Fatal(err)
	}
	files := requirePendingOffer(t, server.h, 0)
	respondToFormatList(server.h, CBResponseOK)
	if status := server.h.ClipboardStatus(); status.Accepted != files {
		t.Fatalf("file offer was not accepted: %+v", status)
	}
	server.take()
	id := uint32(45)
	server.h.ProcessPDU(lockPDU(CBLockClipData, id))
	server.h.InvalidateClipboard()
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

func TestEmptyServerListCrossingTheFirstLocalOffer(t *testing.T) {
	server := newFileServer(t, allFileCaps)
	if err := server.h.SetLocalClipboard("first"); err != nil {
		t.Fatal(err)
	}
	id := requirePendingOffer(t, server.h, 0)
	server.take() // the local format list
	server.h.ProcessPDU(encodeFormatListLong(nil))
	if kind, flags, _ := server.last(t); kind != CBFormatListResponse || flags != CBResponseOK {
		t.Fatal("the server's empty format list was not acknowledged")
	}
	respondToFormatList(server.h, CBResponseOK) // our empty handshake
	if status := server.h.ClipboardStatus(); status.Remote || status.Offered != id || status.Accepted != 0 {
		t.Fatalf("empty handshake or list disturbed the pending copy: %+v", status)
	}
	respondToFormatList(server.h, CBResponseOK)
	if status := server.h.ClipboardStatus(); status.Accepted != id {
		t.Fatalf("the first copy was never confirmed: %+v", status)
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
	handler.OnClipboardStatus(func() { _ = handler.ClipboardStatus() })
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	if err := handler.SetLocalClipboard("ready"); err != nil {
		t.Fatal(err)
	}
	status := handler.ClipboardStatus()
	if status.Offered == 0 || status.Accepted != status.Offered {
		t.Fatalf("reply during send = %+v", status)
	}
}

func TestLocalInvalidationKeepsPromisedRemoteFilesReadable(t *testing.T) {
	server := fileListServer(t, []fileEntry{{name: "a.txt", size: 3}}, map[string][]byte{"a.txt": []byte("abc")})
	_, version := requestFileList(t, server)
	defer server.handler.ReleaseRemoteFileList(version)
	server.handler.InvalidateClipboard()
	if err := server.handler.SetLocalClipboard("a newer local copy"); err != nil {
		t.Fatal(err)
	}
	got, err := server.handler.ReadRemoteFileRange(version, 0, 0, 3)
	if err != nil || string(got) != "abc" {
		t.Fatalf("promised file after invalidation = %q, %v", got, err)
	}
}

func TestRemoteOwnershipStartsWithTheFormatList(t *testing.T) {
	handler := NewHandler(func([]byte) error { return nil }, testLog)
	handler.ProcessPDU(encodePDU(CBMonitorReady, 0, nil))
	respondToFormatList(handler, CBResponseOK)
	wakes := 0
	handler.OnClipboardStatus(func() { wakes++ })
	for _, format := range []FormatListEntry{
		{FormatID: CFUnicodeText},
		{FormatID: CFDIB},
		{FormatID: 0xc010, FormatName: "Private"},
	} {
		if err := handler.SetLocalClipboard("old local copy"); err != nil {
			t.Fatal(err)
		}
		if handler.ClipboardStatus().Remote {
			t.Fatal("a new local copy left ownership with the server")
		}
		wakes = 0
		handler.ProcessPDU(encodeFormatListShort([]FormatListEntry{format}))
		respondToFormatList(handler, CBResponseOK) // late reply to the local copy
		if status := handler.ClipboardStatus(); !status.Remote || status.Offered != 0 || status.Accepted != 0 || wakes == 0 {
			t.Fatalf("remote format %+v: status = %+v, wakes = %d", format, status, wakes)
		}
	}
	handler.InvalidateClipboard()
	if handler.ClipboardStatus().Remote {
		t.Fatal("invalidation left the remote copy current")
	}
	announceTextFormat(handler)
	handler.ProcessPDU(encodeFormatListShort(nil))
	if handler.ClipboardStatus().Remote {
		t.Fatal("the server's empty list claimed ownership")
	}
	announceTextFormat(handler)
	handler.SetEnabled(false)
	announceTextFormat(handler)
	handler.SetEnabled(true)
	if handler.ClipboardStatus().Remote {
		t.Fatal("sharing resumed with an old remote copy")
	}
	announceTextFormat(handler)
	handler.Close()
	if handler.ClipboardStatus().Remote {
		t.Fatal("a closed session still owned the clipboard")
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
		{"lost focus", func(h *Handler, _ context.CancelFunc) { h.InvalidateClipboard() }},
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
			// Pause exactly when the file walk has replaced the old offer.
			// Change the clipboard before the walk can publish its result.
			started := make(chan struct{})
			resume := make(chan struct{})
			handler.OnClipboardStatus(func() {
				handler.OnClipboardStatus(nil)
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
			before := handler.ClipboardStatus()
			server.take()
			close(resume)
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("superseded file offer returned %v", err)
			}
			if after := handler.ClipboardStatus(); before != after || len(server.take()) != 0 {
				t.Fatalf("the file walk overwrote the newer clipboard: %+v -> %+v", before, after)
			}
		})
	}
}

func TestOldTextDoesNotReplaceANewerCopy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Handler)
	}{
		{"another remote copy", announceTextFormat},
		{"new local copy", func(h *Handler) { _ = h.SetLocalClipboard("local") }},
		{"lost focus", func(h *Handler) { h.InvalidateClipboard() }},
		{"sharing restarted", func(h *Handler) { h.SetEnabled(false); h.SetEnabled(true) }},
		{"late reply", func(h *Handler) { h.pendingData[0].sent = time.Now().Add(-2 * formatDataTimeout) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewHandler(func([]byte) error { return nil }, testLog)
			var delivered []string
			handler.OnTextData(func(text string) { delivered = append(delivered, text) })
			if err := handler.RequestRemoteText(); err != nil {
				t.Fatal(err)
			}
			tc.change(handler)
			if err := handler.RequestRemoteText(); err != nil {
				t.Fatal(err)
			}
			handler.ProcessPDU(encodeFormatDataResponse(true, textToWire("old")))
			handler.ProcessPDU(encodeFormatDataResponse(true, textToWire("current")))
			if len(delivered) != 1 || delivered[0] != "current" {
				t.Fatalf("delivered %q", delivered)
			}
		})
	}
}
