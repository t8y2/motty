package egfx

import (
	"encoding/binary"
	"log/slog"
	"testing"
	"time"
)

// A server that negotiates capabilities again restarts its graphics pipeline
// and numbers frames from 1. The client's Frame Acknowledge counts frames
// decoded since that restart; carrying the old total over makes Windows
// reject the count as larger than the current frame ID.
func TestCapsConfirmResetsDecodedFrameCount(t *testing.T) {
	acks := make(chan uint32, 8)
	h := NewHandler(func(data []byte) error {
		if len(data) == 20 && binary.LittleEndian.Uint16(data[0:2]) == CmdFrameAcknowledge {
			acks <- binary.LittleEndian.Uint32(data[16:20])
		}
		return nil
	}, slog.New(slog.DiscardHandler))
	defer h.Close()

	confirm := make([]byte, 12)
	binary.LittleEndian.PutUint32(confirm[0:4], CapVersion81)
	binary.LittleEndian.PutUint32(confirm[4:8], 4)
	h.handleCapsConfirm(confirm)

	decodeFrame := func(id uint32) {
		start := make([]byte, 8)
		binary.LittleEndian.PutUint32(start[4:8], id)
		h.handleStartFrame(start)
		end := make([]byte, 4)
		binary.LittleEndian.PutUint32(end[0:4], id)
		h.handleEndFrame(end)
	}
	nextTotal := func() uint32 {
		t.Helper()
		select {
		case total := <-acks:
			return total
		case <-time.After(time.Second):
			t.Fatal("no Frame Acknowledge was sent")
			return 0
		}
	}

	decodeFrame(1)
	if got := nextTotal(); got != 1 {
		t.Fatalf("totalFramesDecoded after frame 1 = %d, want 1", got)
	}
	decodeFrame(2)
	if got := nextTotal(); got != 2 {
		t.Fatalf("totalFramesDecoded after frame 2 = %d, want 2", got)
	}

	h.handleCapsConfirm(confirm)
	decodeFrame(1)
	if got := nextTotal(); got != 1 {
		t.Fatalf("totalFramesDecoded after renegotiation = %d, want 1", got)
	}
}
