package et

import (
	"bufio"
	"context"
	"crypto/rand"
	"net"
	"sync"
	"testing"
	"time"
)

// fakeServer is the server half of the protocol, written from the same
// specification as the client and sharing none of its session code, so that the
// two can only agree by speaking the wire format. It keeps the session across
// connections as etserver does.
type fakeServer struct {
	t        *testing.T
	listener net.Listener
	id, key  string

	mu      sync.Mutex
	reader  *cipher
	writer  *cipher
	rseq    int64
	wseq    int64
	backup  [][]byte
	conn    net.Conn
	known   bool
	ended   bool
	input   [][]byte
	sizes   []Size
	killed  bool
	respErr string
	// forgedProof makes the server answer with a proof it did not compute.
	forgedProof bool
	// dropAfterHandshake closes a reconnect right after the recovery, once.
	hold chan struct{}
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{t: t, listener: listener, id: "XXXabcdefghijklm", key: "0123456789abcdefghijklmnopqrstuv"}
	s.reader, _ = newCipher(s.key, clientToServer)
	s.writer, _ = newCipher(s.key, serverToClient)
	t.Cleanup(func() { listener.Close() })
	go s.accept()
	return s
}

func (s *fakeServer) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", s.listener.Addr().String())
}

func (s *fakeServer) config() Config {
	return Config{Dial: s.dial, ID: s.id, Passkey: s.key, Size: Size{Cols: 80, Rows: 24}}
}

func (s *fakeServer) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.serve(conn)
	}
}

func (s *fakeServer) serve(conn net.Conn) {
	defer conn.Close()
	raw, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return
	}
	var request struct{ id string }
	_ = walk(raw, func(field int, _ uint64, data []byte) {
		if field == 1 {
			request.id = string(data)
		}
	})
	s.mu.Lock()
	known, ended := s.known, s.ended
	s.mu.Unlock()
	if request.id != s.id || ended {
		_ = writeProto(conn, appendUint(nil, 1, statusInvalidKey), maxHandshakeProto)
		return
	}
	challenge := make([]byte, challengeBytes)
	_, _ = rand.Read(challenge)
	_ = writeProto(conn, appendBytes(nil, 3, challenge), maxHandshakeProto)
	auth, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return
	}
	var proof []byte
	_ = walk(auth, func(field int, _ uint64, data []byte) {
		if field == 1 {
			proof = data
		}
	})
	if string(proof) != string(connectionProof(s.key, s.id, challenge)) {
		_ = writeProto(conn, appendUint(nil, 1, statusInvalidKey), maxHandshakeProto)
		return
	}
	status := statusNewClient
	if known {
		status = statusReturningClient
	}
	decision := resetDecisionProof(s.key, s.id, challenge, status, false, nil)
	if s.forgedProof {
		decision = make([]byte, len(decision))
	}
	response := appendUint(nil, 1, uint64(status))
	response = appendBytes(response, 5, decision)
	_ = writeProto(conn, response, maxHandshakeProto)

	if status == statusNewClient {
		s.mu.Lock()
		s.known = true
		s.mu.Unlock()
		reader := bufio.NewReader(conn)
		if _, _, err := s.readPacket(reader); err != nil { // INITIAL_PAYLOAD
			return
		}
		payload := []byte(nil)
		if s.respErr != "" {
			payload = appendString(nil, fieldInitialRespError, s.respErr)
		}
		s.send(conn, packetInitialResponse, payload)
		s.run(conn, reader)
		return
	}
	reader, err := s.recoverFrom(conn)
	if err != nil {
		return
	}
	s.run(conn, reader)
}

// recoverFrom is the server's side of the catch-up exchange.
func (s *fakeServer) recoverFrom(conn net.Conn) (*bufio.Reader, error) {
	raw, err := readProto(conn, maxHandshakeProto)
	if err != nil {
		return nil, err
	}
	var theirs sequenceHeader
	if err := theirs.unmarshal(raw); err != nil {
		return nil, err
	}
	s.mu.Lock()
	_ = writeProto(conn, sequenceHeader{sequence: s.rseq}.marshal(), maxHandshakeProto)
	missing := s.wseq - theirs.sequence
	replay := append([][]byte(nil), s.backup[len(s.backup)-int(missing):]...)
	s.mu.Unlock()
	if err := writeProto(conn, marshalCatchup(replay), sendCatchupProto); err != nil {
		return nil, err
	}
	raw, err = readProto(conn, maxCatchupProto)
	if err != nil {
		return nil, err
	}
	entries, _ := unmarshalCatchup(raw)
	for _, entry := range entries {
		s.handle(entry)
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	return bufio.NewReader(conn), nil
}

func (s *fakeServer) readPacket(r *bufio.Reader) (byte, []byte, error) {
	frame, err := readFrame(r)
	if err != nil {
		return 0, nil, err
	}
	return s.handle(frame)
}

func (s *fakeServer) handle(frame []byte) (byte, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plain, err := s.reader.open(frame[2:])
	if err != nil {
		s.t.Errorf("server could not open a packet: %v", err)
		return 0, nil, err
	}
	s.rseq++
	switch frame[1] {
	case packetTerminalBuffer:
		data, _ := parseTerminalBuffer(plain)
		s.input = append(s.input, data)
	case packetTerminalInfo:
		var size Size
		kill := false
		_ = walk(plain, func(field int, v uint64, _ []byte) {
			switch field {
			case fieldInfoRow:
				size.Rows = int(v)
			case fieldInfoColumn:
				size.Cols = int(v)
			case fieldInfoCommand:
				kill = v == infoKillSession
			}
		})
		if kill {
			s.killed = true
		} else {
			s.sizes = append(s.sizes, size)
		}
	}
	return frame[1], plain, nil
}

func (s *fakeServer) run(conn net.Conn, reader *bufio.Reader) {
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	for {
		header, _, err := s.readPacket(reader)
		if err != nil {
			return
		}
		s.mu.Lock()
		killed := s.killed
		s.mu.Unlock()
		if header == packetTerminalInfo && killed {
			s.send(conn, packetKeepAlive, []byte(sessionKilledAck))
			s.mu.Lock()
			s.ended = true
			s.mu.Unlock()
			return
		}
	}
}

// send seals a packet, keeps it for a later recovery, and writes it if there is
// a connection. A write that fails is not an error: the recovery will carry it.
func (s *fakeServer) send(conn net.Conn, header byte, payload []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sealed := s.writer.seal(payload)
	packet := append([]byte{1, header}, sealed...)
	s.backup = append(s.backup, packet)
	s.wseq++
	if conn != nil {
		_ = writeFrame(conn, packet)
	}
}

// output sends terminal output on the live connection, or keeps it if the
// connection is gone.
func (s *fakeServer) output(text string) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	s.send(conn, packetTerminalBuffer, marshalTerminalBuffer([]byte(text)))
}

// sever closes the live connection without ending the session.
func (s *fakeServer) sever() {
	s.mu.Lock()
	conn := s.conn
	s.conn = nil
	s.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (s *fakeServer) inputText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []byte
	for _, chunk := range s.input {
		out = append(out, chunk...)
	}
	return string(out)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// drainUntil collects output until it has at least n bytes.
func drainUntil(t *testing.T, c *Client, n int) string {
	t.Helper()
	var got []byte
	waitFor(t, "output", func() bool {
		got = c.Drain(got)
		return len(got) >= n
	})
	return string(got)
}
