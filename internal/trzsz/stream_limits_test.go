package trzsz

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// A telnet session refuses one write over 64 KiB. The stream must keep every
// Feed's output under the largest write the shell takes, or the owner aborts
// the transfer on the first fill.
func TestInteropStreamFitsTheLargestWrite(t *testing.T) {
	const largest = 64 << 10
	source := t.TempDir()
	writeFile(t, filepath.Join(source, "big.bin"), randomBytes(t, 4<<20))
	remote := t.TempDir()
	p := startPeer(t, remote, "trz")
	trigger, rest := p.trigger(t)
	engine, err := NewSend(sendFiles(t, source, "big.bin"), trigger)
	if err != nil {
		t.Fatal(err)
	}
	engine.SetLargestWrite(largest)
	p.largestWrite = largest
	p.pump(t, engine, rest)
	if engine.protocol != 2 {
		t.Fatalf("negotiated protocol %d, want 2", engine.protocol)
	}
	compareTree(t, source, remote)
}

// Whatever line length a remote names, one line stays within what the window
// allows, so a Feed's output cannot outgrow the shell's largest write.
func TestStreamLineStaysWithinTheWindow(t *testing.T) {
	for _, bufsize := range []int64{0, 1, 100, 64 << 20} {
		s, err := newStreamSend(bufsize, streamWindow)
		if err != nil {
			t.Fatal(err)
		}
		if s.limit > streamWindow/2 || s.limit < streamMinLine {
			t.Fatalf("bufsize %d gave a line limit of %d, want between %d and %d", bufsize, s.limit, streamMinLine, streamWindow/2)
		}
		s.close()
	}
}

// Lines of mixed lengths, as after a slow acknowledgement halves the line and
// it grows back, must not push what is in flight, "#DATA:" and newline
// included, past the largest write: telnet counts all of it as queued.
func TestStreamFramedBytesStayUnderTheLargestWrite(t *testing.T) {
	const largest = 64 << 10
	var transfer Transfer
	transfer.SetLargestWrite(largest)
	s, err := newStreamSend(0, transfer.window)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	transfer.stream = s
	s.encoded.Write(bytes.Repeat([]byte("A"), 1<<20))
	half := s.limit / 2
	for _, length := range []int{half, half, s.limit} {
		s.line = length
		transfer.sendData(s.encoded.Next(length))
	}
	s.line = s.limit
	transfer.streamFill()
	if out := len(transfer.output); out > largest {
		t.Fatalf("%d bytes in flight, over the %d the shell takes", out, largest)
	}
}

// Cancel must reach a receive whose decoder is stuck on a slow disk: the
// engine's goroutine is then blocked handing it more data, so the owner
// interrupts it from another goroutine first.
func TestInterruptFreesAReceiveWaitingOnTheDisk(t *testing.T) {
	disk := &stuckWriter{entered: make(chan struct{}), release: make(chan struct{})}
	defer close(disk.release)
	var transfer Transfer
	transfer.startReceiveStream(disk, nopHash{}, 1<<40)
	r := transfer.receive
	r.input.put(zstdFrame(t, bytes.Repeat([]byte("x"), 1<<20)))
	<-disk.entered
	blocked := make(chan struct{})
	go func() {
		defer close(blocked)
		filler := make([]byte, streamQueueLimit)
		r.input.put(filler)
		r.input.put(filler)
	}()
	select {
	case <-blocked:
		t.Fatal("the queue did not fill, so nothing was blocked")
	case <-time.After(50 * time.Millisecond):
	}
	reason := errors.New("the shell ended")
	transfer.Interrupt(reason)
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("Interrupt left put blocked on a full queue")
	}
	// The transfer fails for the reason the owner gave, not as a cancel: a
	// dropped connection is not the user's doing.
	if err := r.err(); !errors.Is(err, reason) {
		t.Fatalf("the interrupted receive failed with %v, want %v", err, reason)
	}
}

// stuckWriter is a disk whose first write does not return until released.
type stuckWriter struct {
	entered chan struct{}
	release chan struct{}
	first   bool
}

func (w *stuckWriter) Write(p []byte) (int, error) {
	if !w.first { // only the decoder goroutine writes
		w.first = true
		close(w.entered)
		<-w.release
	}
	return len(p), nil
}

type nopHash struct{}

func (nopHash) Write(p []byte) (int, error) { return len(p), nil }
func (nopHash) Sum(b []byte) []byte         { return b }
func (nopHash) Reset()                      {}
func (nopHash) Size() int                   { return 0 }
func (nopHash) BlockSize() int              { return 1 }

func zstdFrame(t *testing.T, data []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(data, nil)
}
