package cliprdr

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
)

// ClipboardStatus names the latest local copy and the server's responses.
// A server accepts a list of formats before it asks for their bytes.
type ClipboardStatus struct {
	Ready                       bool
	Remote                      bool
	Offered, Accepted, Rejected uint64
}

// Never reuse a copy number, including across a reconnect with a new handler.
var nextOffer atomic.Uint64

func (h *Handler) ClipboardStatus() ClipboardStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	status := h.status
	status.Ready = h.ready && h.enabled
	return status
}

// OnClipboardStatus installs a wake-up callback. Query ClipboardStatus for the
// current decision, since a newer copy may already have replaced this one.
func (h *Handler) OnClipboardStatus(fn func()) {
	h.mu.Lock()
	h.onStatus = fn
	h.mu.Unlock()
}

func (h *Handler) notifyClipboardStatus() {
	h.mu.Lock()
	fn := h.onStatus
	h.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (h *Handler) copyIsCurrent(version uint64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.enabled && version == h.copyVersion
}

func (h *Handler) supersedeLocked() {
	h.copyVersion++
	if h.cancelScan != nil {
		h.cancelScan()
		h.cancelScan = nil
	}
}

func (h *Handler) invalidateLocked() {
	h.supersedeLocked()
	h.status = ClipboardStatus{}
	// Keep each unanswered list's position, even when it no longer matters.
	clear(h.offers)
	h.localText, h.localImage = "", nil
	h.dropFilesLocked() // existing locks keep their snapshots until unlock
}

// InvalidateClipboard abandons pending publication and old remote text.
// A paste already holding a file lock can finish.
func (h *Handler) InvalidateClipboard() {
	h.mu.Lock()
	changed := h.status != (ClipboardStatus{})
	h.invalidateLocked()
	h.mu.Unlock()
	if changed {
		h.notifyClipboardStatus()
	}
}

// offerLocked and announceLocked take ownership of mu and release it before
// sending. The caller holds offerMu through the send to preserve wire order.
func (h *Handler) offerLocked(nonempty bool) error {
	if nonempty {
		h.status.Remote = false
		h.status.Offered = nextOffer.Add(1)
	} else {
		h.invalidateLocked()
	}
	if !h.ready {
		// The monitor-ready handshake sends the last buffered offer.
		h.mu.Unlock()
		return nil
	}
	return h.announceLocked()
}

// CB_FORMAT_LIST_RESPONSE has no ID. Keep one slot per list, including the
// empty initial list and lists sent on sharing changes. Never time out a slot
// and slide later responses onto a newer copy. Stop sending if a peer does
// not answer, bounding the queue without losing alignment.
func (h *Handler) announceLocked() error {
	const maxPendingOffers = 256
	if len(h.offers) >= maxPendingOffers {
		h.status.Rejected = h.status.Offered
		h.mu.Unlock()
		return errors.New("cliprdr: too many unanswered clipboard offers")
	}
	id := h.status.Offered
	pdu := h.encodeFormatListLocked(h.advertisedFormatsLocked())
	h.offers = append(h.offers, id)
	h.mu.Unlock()
	if err := h.sendFn(pdu); err != nil {
		// No other sender can append while offerMu is held. An ACK arriving
		// during the write can only have consumed slots from the front.
		h.mu.Lock()
		if n := len(h.offers); n > 0 {
			h.offers = h.offers[:n-1]
		}
		if id != 0 && h.status.Offered == id {
			h.status.Rejected = id
		}
		h.mu.Unlock()
		return err
	}
	return nil
}

func (h *Handler) handleFormatListResponse(flags uint16) {
	h.mu.Lock()
	if len(h.offers) == 0 {
		h.mu.Unlock()
		return
	}
	id := h.offers[0]
	h.offers = h.offers[1:]
	if id == 0 {
		h.mu.Unlock()
		return
	}
	accepted := flags&CBResponseOK != 0 && flags&CBResponseFail == 0
	if accepted {
		h.status.Accepted = id
	} else {
		h.status.Rejected = id
	}
	h.mu.Unlock()
	if !accepted {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "server rejected our format list")
	}
	h.notifyClipboardStatus()
}
