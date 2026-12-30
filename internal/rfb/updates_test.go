package rfb

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"testing"
	"time"
)

func TestRefreshFrameWaitsForLegacyIncrementalReply(t *testing.T) {
	clientSide, serverSide := pair(t)
	s := &server{t: t, conn: serverSide}
	go s.handshake("008", 1, "", 8, 2)
	client, err := Connect(clientSide, Config{})
	if err != nil {
		t.Fatal(err)
	}
	done := run(client, &canvas{})
	s.readRequest()
	s.write(update())
	if incremental, _, _ := s.readRequest(); !incremental {
		t.Fatal("the normal request must be incremental")
	}

	// The remote screen is still: RFB need not answer the incremental
	// request yet. Queue a refresh twice, without putting a second request
	// on the wire or blocking the callers.
	if err := clientSide.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := client.RefreshFrame(); err != nil {
			t.Fatal(err)
		}
	}
	if err := clientSide.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.expectNoUpdateCommand()
	s.write(update())
	if incremental, x, y, w, h := s.readRequestRect(); incremental || x != 0 || y != 0 || w != 8 || h != 2 {
		t.Fatalf("refresh request: incremental=%v at %d,%d %dx%d", incremental, x, y, w, h)
	}
	s.write(update())
	if incremental, _, _ := s.readRequest(); !incremental {
		t.Fatal("normal updates must resume after one full request")
	}
	s.finish()
	wait(t, done)
}

func TestContinuousRefreshAndQualityKeepTheirWireOrder(t *testing.T) {
	sink := &canvas{}
	clientSide, serverSide := pair(t)
	s := &server{t: t, conn: serverSide}
	advertised := make(chan []int32, 1)
	go func() { advertised <- s.handshake("008", 1, "", 8, 4) }()
	client, err := Connect(clientSide, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(<-advertised, encodingContinuousUpdates) {
		t.Fatal("client did not advertise Continuous Updates")
	}
	const x, y, w, h = 2, 1, 4, 3
	if err := client.SetRequestRegion(x, y, w, h); err != nil {
		t.Fatal(err)
	}
	done := run(client, sink)
	s.readRequestRect()
	s.write([]byte{messageContinuousUpdates}, update())
	s.readContinuous(true, x, y, w, h)

	// A quiet server must receive the full request without sending another
	// update or even acknowledging the stop yet.
	refreshed := make(chan error, 1)
	go func() { refreshed <- client.RefreshFrame() }()
	s.readContinuous(false, 0, 0, 0, 0)
	if incremental, rx, ry, rw, rh := s.readRequestRect(); incremental || rx != x || ry != y || rw != w || rh != h {
		t.Fatalf("refresh request: incremental=%v at %d,%d %dx%d", incremental, rx, ry, rw, rh)
	}
	if err := <-refreshed; err != nil {
		t.Fatal(err)
	}

	if err := client.SetQuality(Pixel16, PreferEncoding(EncodingRaw)); err != nil {
		t.Fatal(err)
	}
	// A pushed rectangle already in flight and the reply to the manual
	// refresh are both still 32-bit, on opposite sides of the stop marker.
	s.write(update(rect(x, y, 1, 1, EncodingRaw, pixels(1, 9, 8, 7)...)), []byte{messageContinuousUpdates})
	s.expectNoUpdateCommand()
	s.write(update(rect(x+1, y, 1, 1, EncodingRaw, pixels(1, 6, 5, 4)...)))
	if bits, first := s.readQuality(); bits != 16 || first != EncodingRaw {
		t.Fatalf("quality change: %d bits, first encoding %d", bits, first)
	}
	if incremental, _, _ := s.readRequest(); incremental {
		t.Fatal("quality change must refill the picture in the new format")
	}
	wire, shown := declaredBy(Pixel16.message()).pack(10, 200, 90)
	s.write(update(rect(x+2, y, 1, 1, EncodingRaw, wire...)))
	s.readContinuous(true, x, y, w, h)

	// Hiding a live view stops pushes without requesting pixels. Showing
	// it again restores the same region and streaming mode.
	hidden := make(chan struct{})
	go func() {
		client.SetActive(false)
		close(hidden)
	}()
	s.readContinuous(false, 0, 0, 0, 0)
	<-hidden
	s.write([]byte{messageContinuousUpdates})
	s.expectNoUpdateCommand()
	go client.SetActive(true)
	if incremental, rx, ry, rw, rh := s.readRequestRect(); incremental || rx != x || ry != y || rw != w || rh != h {
		t.Fatalf("resume request: incremental=%v at %d,%d %dx%d", incremental, rx, ry, rw, rh)
	}
	s.write(update())
	s.readContinuous(true, x, y, w, h)
	s.finish()
	wait(t, done)
	for offset, want := range [][3]byte{{9, 8, 7}, {6, 5, 4}, shown} {
		if got := sink.at(x+offset, y); got != want {
			t.Errorf("pixel %d = %v, want %v", offset, got, want)
		}
	}
}

func (s *server) readContinuous(enabled bool, x, y, width, height int) {
	s.t.Helper()
	message := s.read(10)
	flag := byte(0)
	if enabled {
		flag = 1
	}
	want := append([]byte{messageContinuousUpdates, flag}, u16(x, y, width, height)...)
	if !bytes.Equal(message, want) {
		s.t.Fatalf("Continuous Updates command = %v, want enabled=%v at %d,%d %dx%d", message, enabled, x, y, width, height)
	}
}

func (s *server) expectNoUpdateCommand() {
	s.t.Helper()
	if err := s.conn.SetReadDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		s.t.Fatal(err)
	}
	var message [1]byte
	if _, err := io.ReadFull(s.conn, message[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		s.t.Fatalf("expected no update command, read type %d with error %v", message[0], err)
	}
	if err := s.conn.SetReadDeadline(time.Time{}); err != nil {
		s.t.Fatal(err)
	}
}
