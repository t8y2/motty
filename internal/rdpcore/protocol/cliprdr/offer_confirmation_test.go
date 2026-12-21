package cliprdr

import "testing"

func TestClipboardPasteNeedsLatestFormatListResponse(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, testLog)
	if err := h.SetLocalClipboard("before handshake"); err != nil {
		t.Fatal(err)
	}
	if h.OfferStatus().Ready || h.OfferStatus().Accepted {
		t.Fatal("clipboard ready before handshake")
	}
	h.handleMonitorReady()
	if h.OfferStatus().Accepted {
		t.Fatal("announcement treated as acceptance")
	}
	if err := h.SetLocalClipboard("new copy"); err != nil {
		t.Fatal(err)
	}
	h.handleFormatListResponse(CBResponseOK)
	if h.OfferStatus().Accepted {
		t.Fatal("old response accepted new copy")
	}
	h.handleFormatListResponse(CBResponseFail)
	if !h.OfferStatus().Rejected {
		t.Fatal("refusal was lost")
	}
	if err := h.SetLocalClipboard("new copy"); err != nil {
		t.Fatal(err)
	}
	h.handleFormatListResponse(CBResponseOK)
	if !h.OfferStatus().Accepted {
		t.Fatal("equal text could not be retried")
	}
}

func TestClipboardLateTextCannotCrossSharingOwnership(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, testLog)
	var texts []string
	h.OnTextData(func(text string) { texts = append(texts, text) })
	_ = h.RequestRemoteText()
	h.SetEnabled(false)
	h.SetEnabled(true)
	_ = h.RequestRemoteText()
	h.handleFormatDataResponse(CBResponseOK, textToWire("old session ownership"))
	if len(texts) != 0 {
		t.Fatal("late response crossed ownership change")
	}
	h.handleFormatDataResponse(CBResponseOK, textToWire("current ownership"))
	if len(texts) != 1 || texts[0] != "current ownership" {
		t.Fatalf("current reply lost: %q", texts)
	}
	_ = h.RequestRemoteText()
	h.InvalidateReads()
	h.handleFormatDataResponse(CBResponseOK, textToWire("before local copy"))
	if len(texts) != 1 {
		t.Fatal("old remote response overwrote local copy")
	}
}
