package et

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func dialFake(t *testing.T, s *fakeServer) *Client {
	t.Helper()
	c, err := Dial(context.Background(), s.config())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { c.finish(nil) })
	return c
}

func TestReconnectWakesForRejectedInputBeforeLossNotice(t *testing.T) {
	wakes := make(chan struct{}, 1)
	client := &Client{cfg: Config{Notify: func() { wakes <- struct{}{} }}, buffered: maxBuffered}
	client.cond = sync.NewCond(&client.mu)
	if client.Write([]byte("\x1b[O")) {
		t.Fatal("the offline queue accepted input beyond its limit")
	}
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	client.mu.Lock()
	client.goLiveLocked(local)
	client.keepTimer.Stop()
	client.mu.Unlock()
	select {
	case <-wakes:
	case <-time.After(time.Second):
		t.Fatal("reconnect did not wake the owner to retry rejected input")
	}
}

func TestSessionCarriesInputAndOutput(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)

	if !c.Write([]byte("ls\r")) {
		t.Fatal("Write refused")
	}
	waitFor(t, "input at the server", func() bool { return s.inputText() == "ls\r" })
	s.output("file\r\n")
	if got := drainUntil(t, c, 6); got != "file\r\n" {
		t.Fatalf("output = %q", got)
	}
	c.Resize(Size{Cols: 100, Rows: 30})
	waitFor(t, "the new size", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.sizes) > 0 && s.sizes[len(s.sizes)-1] == (Size{Cols: 100, Rows: 30})
	})
}

// A watcher takes the output wakes in place of Config.Notify, reports what is
// already waiting when it attaches, and hands the wakes back when it detaches.
func TestWatchOutputTakesTheWakes(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)

	woken := make(chan struct{}, 8)
	c.WatchOutput(func() { woken <- struct{}{} })
	s.output("one")
	select {
	case <-woken:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher was not woken by new output")
	}
	if got := drainUntil(t, c, 3); got != "one" {
		t.Fatalf("output = %q", got)
	}

	c.WatchOutput(nil)
	s.output("two")
	if got := drainUntil(t, c, 3); got != "two" {
		t.Fatalf("output after detaching = %q", got)
	}

	s.output("three")
	waitFor(t, "output waiting", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.output) > 0
	})
	c.WatchOutput(func() { woken <- struct{}{} })
	select {
	case <-woken:
	case <-time.After(5 * time.Second):
		t.Fatal("output already waiting was not reported on attach")
	}
}

// The reason to use this protocol: a lost connection costs nothing. Whatever
// each side wrote while the link was down arrives once, in order.
func TestSessionSurvivesALostConnection(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)

	c.Write([]byte("one "))
	waitFor(t, "first input", func() bool { return s.inputText() == "one " })
	s.output("A")
	drainUntil(t, c, 1)

	s.sever()
	// Both sides write while there is no connection, and the server's output
	// is sealed at once under the nonce the replay must preserve.
	s.output("B")
	s.output("C")
	c.Write([]byte("two "))
	c.Write([]byte("three"))

	if got := drainUntil(t, c, 2); got != "BC" {
		t.Fatalf("output after reconnect = %q, want BC", got)
	}
	waitFor(t, "input after reconnect", func() bool { return s.inputText() == "one two three" })

	// And the session keeps working on the new connection, under the same keys.
	s.output("D")
	if got := drainUntil(t, c, 1); got != "D" {
		t.Fatalf("output on the new connection = %q", got)
	}
	c.Write([]byte("!"))
	waitFor(t, "input on the new connection", func() bool { return s.inputText() == "one two three!" })
	if c.Lost() {
		t.Fatal("the session still reports a lost link after it recovered")
	}
}

func TestSessionSurvivesRepeatedLoss(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)
	want := ""
	for i := range 5 {
		s.sever()
		text := strings.Repeat(string(rune('a'+i)), 3)
		s.output(text)
		c.Write([]byte(text))
		want += text
		waitFor(t, "input", func() bool { return s.inputText() == want })
		if got := drainUntil(t, c, 3); got != text {
			t.Fatalf("round %d: output = %q, want %q", i, got, text)
		}
	}
}

// A shell that exits while the link is down is learned of on reconnect: the
// server no longer knows the session, which is an end, not an error.
func TestSessionEndsWhenTheServerForgetsIt(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)
	s.mu.Lock()
	s.ended = true
	s.mu.Unlock()
	s.sever()
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the session did not end")
	}
	if err := c.Err(); err != nil {
		t.Fatalf("Err = %v, want nil for a shell that ended", err)
	}
}

func TestCloseKillsTheRemoteSession(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)
	c.Close()
	select {
	case <-c.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not finish")
	}
	s.mu.Lock()
	killed := s.killed
	s.mu.Unlock()
	if !killed {
		t.Fatal("the server was not told to end the session")
	}
	if c.Write([]byte("x")) {
		t.Fatal("Write accepted input after Close")
	}
}

func TestDialRefusals(t *testing.T) {
	t.Run("a server that cannot start the shell", func(t *testing.T) {
		s := newFakeServer(t)
		s.respErr = "no shell for you"
		_, err := Dial(context.Background(), s.config())
		if err == nil || !strings.Contains(err.Error(), "no shell for you") {
			t.Fatalf("error = %v, want the server's reason", err)
		}
	})
	t.Run("a wrong key", func(t *testing.T) {
		s := newFakeServer(t)
		cfg := s.config()
		cfg.Passkey = strings.Repeat("x", keyBytes)
		if _, err := Dial(context.Background(), cfg); !errors.Is(err, errSessionEnded) {
			t.Fatalf("error = %v, want the session-ended refusal", err)
		}
	})
	t.Run("a success that proves nothing", func(t *testing.T) {
		s := newFakeServer(t)
		s.forgedProof = true
		if _, err := Dial(context.Background(), s.config()); err == nil || !strings.Contains(err.Error(), "reset proof") {
			t.Fatalf("error = %v, want a rejected proof", err)
		}
	})
}

// A burst of input larger than one packet is split and arrives whole.
func TestLargeInputArrivesWhole(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)
	data := strings.Repeat("0123456789abcdef", 6000) // 96000 bytes, six packets
	c.Write([]byte(data))
	waitFor(t, "all input", func() bool { return len(s.inputText()) == len(data) })
	if s.inputText() != data {
		t.Fatal("input was altered in transit")
	}
}

// Output the owner does not take stops the reader, not the memory.
func TestOutputBacklogIsBounded(t *testing.T) {
	s := newFakeServer(t)
	c := dialFake(t, s)
	chunk := strings.Repeat("x", 16<<10)
	go func() {
		for range 200 { // 3 MiB, well past the backlog
			s.output(chunk)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	c.mu.Lock()
	held := len(c.output)
	c.mu.Unlock()
	if held > maxOutputBacklog+len(chunk) {
		t.Fatalf("holding %d bytes of undelivered output", held)
	}
	var got []byte
	waitFor(t, "all output once drained", func() bool {
		got = c.Drain(got)
		return len(got) == 200*len(chunk)
	})
}

func TestCipherDirectionsDoNotShareNonces(t *testing.T) {
	const key = "0123456789abcdefghijklmnopqrstuv"
	up, _ := newCipher(key, clientToServer)
	down, _ := newCipher(key, serverToClient)
	a, b := up.seal([]byte("same")), down.seal([]byte("same"))
	if string(a) == string(b) {
		t.Fatal("two directions sealed the same plaintext identically: nonce reuse")
	}
}

func TestCipherRejectedPacketKeepsTheCounter(t *testing.T) {
	const key = "0123456789abcdefghijklmnopqrstuv"
	sender, _ := newCipher(key, clientToServer)
	receiver, _ := newCipher(key, clientToServer)
	first, second := sender.seal([]byte("1")), sender.seal([]byte("2"))
	tampered := append([]byte(nil), first...)
	tampered[0] ^= 1
	if _, err := receiver.open(tampered); !errors.Is(err, errAuthentication) {
		t.Fatalf("tampered packet: %v", err)
	}
	for i, packet := range [][]byte{first, second} {
		if _, err := receiver.open(packet); err != nil {
			t.Fatalf("packet %d after a rejected one: %v", i, err)
		}
	}
}

type deadlineSpyConn struct {
	net.Conn
	mu           sync.Mutex
	readDeadline time.Time
}

func (c *deadlineSpyConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

func (c *deadlineSpyConn) getReadDeadline() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readDeadline
}

func TestLiveSocketHasNoResidualReadDeadline(t *testing.T) {
	s := newFakeServer(t)
	cfg := s.config()
	var mu sync.Mutex
	var spies []*deadlineSpyConn
	cfg.Dial = func(ctx context.Context) (net.Conn, error) {
		raw, err := s.dial(ctx)
		if err != nil {
			return nil, err
		}
		spy := &deadlineSpyConn{Conn: raw}
		mu.Lock()
		spies = append(spies, spy)
		mu.Unlock()
		return spy, nil
	}

	c, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { c.finish(nil) })

	mu.Lock()
	first := spies[0]
	mu.Unlock()
	if dl := first.getReadDeadline(); !dl.IsZero() {
		t.Fatalf("initial live socket still has handshake read deadline %v (want zero)", dl)
	}

	s.sever()
	s.output("ok")
	if got := drainUntil(t, c, 2); got != "ok" {
		t.Fatalf("output after reconnect = %q, want ok", got)
	}
	mu.Lock()
	second := spies[len(spies)-1]
	mu.Unlock()
	if dl := second.getReadDeadline(); !dl.IsZero() {
		t.Fatalf("reattached live socket still has handshake read deadline %v (want zero)", dl)
	}
}

func TestInitializePreservesCoalescedPostHandshakeFrames(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	const (
		id  = "XXXabcdefghijklm"
		key = "0123456789abcdefghijklmnopqrstuv"
	)
	var dials atomic.Int32
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = readProto(conn, maxHandshakeProto)
		ch := make([]byte, challengeBytes)
		_ = writeProto(conn, appendBytes(nil, 3, ch), maxHandshakeProto)
		_, _ = readProto(conn, maxHandshakeProto)
		proof := resetDecisionProof(key, id, ch, statusNewClient, false, nil)
		resp := appendBytes(appendUint(nil, 1, statusNewClient), 5, proof)
		_ = writeProto(conn, resp, maxHandshakeProto)

		srvReader, _ := newCipher(key, clientToServer)
		srvWriter, _ := newCipher(key, serverToClient)
		br := bufio.NewReader(conn)
		f, err := readFrame(br)
		if err != nil {
			return
		}
		if _, err := srvReader.open(f[2:]); err != nil {
			return
		}
		pack := func(hdr byte, payload []byte) []byte {
			pkt := append([]byte{1, hdr}, srvWriter.seal(payload)...)
			out := make([]byte, 4+len(pkt))
			binary.BigEndian.PutUint32(out, uint32(len(pkt)))
			copy(out[4:], pkt)
			return out
		}
		coalesced := append(
			pack(packetInitialResponse, nil),
			pack(packetTerminalBuffer, marshalTerminalBuffer([]byte("welcome\n")))...,
		)
		_, _ = conn.Write(coalesced)
		_, _ = conn.Write(pack(packetTerminalBuffer, marshalTerminalBuffer([]byte("prompt$"))))
		_, _ = io.Copy(io.Discard, br)
	}()

	cfg := Config{
		ID:      id,
		Passkey: key,
		Size:    Size{Cols: 80, Rows: 24},
		Dial: func(ctx context.Context) (net.Conn, error) {
			if dials.Add(1) > 1 {
				return nil, errors.New("unexpected reconnect after frame loss/auth failure")
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp", ln.Addr().String())
		},
	}
	c, err := Dial(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { c.finish(nil) })

	if got := drainUntil(t, c, len("welcome\nprompt$")); got != "welcome\nprompt$" {
		t.Fatalf("output = %q, want %q", got, "welcome\nprompt$")
	}
}
