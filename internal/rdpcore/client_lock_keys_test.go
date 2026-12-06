package rdp

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/mcs"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

// synchronizeEvent reads the TS_INPUT_SYNCHRONIZE_EVENT at the end of a packet
// the client sent, and reports its toggle flags.
func synchronizeEvent(t *testing.T, packet []byte) uint32 {
	t.Helper()
	if len(packet) < pdu.SynchronizeEventSize {
		t.Fatalf("packet is %d bytes, want at least a synchronize event", len(packet))
	}
	event := packet[len(packet)-pdu.SynchronizeEventSize:]
	if got := binary.LittleEndian.Uint16(event[4:6]); got != pdu.InputSynchronize {
		t.Fatalf("event type = %#x, want a synchronize event", got)
	}
	return binary.LittleEndian.Uint32(event[8:12])
}

// A server applies the lock keys the client reports, so the client has to report
// its own: told nothing, a server turns Caps Lock off while this keyboard types
// capitals, and the two type different cases from the first key on. The report
// goes out at the end of the handshake, and again after a reactivation or a
// reconnection, which finalizes again.
func TestFinalizationTellsTheServerTheClientsLockKeys(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	serverConn.SetDeadline(time.Now().Add(3 * time.Second))

	opts := DefaultOptions()
	opts.Host = "127.0.0.1"
	c, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	c.conn, c.tpktConn = conn, tpkt.NewConn(conn, discardLogger)
	c.userChannelID, c.ioChannelID, c.messageChannelID = 1002, 1003, 1005
	c.channelMap = map[uint16]string{}
	c.channelHandlers = map[string]func(uint16, []byte){}
	c.vcReassembly = make(map[uint16][]byte)
	c.receiveLoopDone = make(chan struct{})
	// The caller knows the keyboard before it connects.
	c.SetToggleFlags(pdu.SyncCapsLock | pdu.SyncNumLock)

	done := make(chan error, 1)
	go func() { done <- c.handleFinalization() }()

	reader := tpkt.NewConn(serverConn, discardLogger)
	// The four finalization PDUs the client sends without waiting.
	for range 4 {
		if _, err := reader.Read(); err != nil {
			t.Fatalf("reading a finalization PDU: %v", err)
		}
	}
	// The server answers with its Font Map, which ends the sequence.
	data := pdu.EncodeShareDataPDU(1, pdu.PDUType2FontMap, 1002, nil)
	request := mcs.EncodeSendDataRequest(1002, 1003, data)
	request[0] = mcs.DomainMCSPDUSendDataIndication
	if err := tpkt.NewConn(serverConn, discardLogger).Write(x224.EncodeDataTPDU(request)); err != nil {
		t.Fatalf("sending the font map: %v", err)
	}
	packet, err := reader.Read()
	if err != nil {
		t.Fatalf("reading the input synchronize: %v", err)
	}
	if got, want := synchronizeEvent(t, packet), uint32(pdu.SyncCapsLock|pdu.SyncNumLock); got != want {
		t.Errorf("toggle flags = %#x, want %#x", got, want)
	}
	if err := <-done; err != nil {
		t.Fatalf("finalization: %v", err)
	}
}

// A keyboard that changed while the server could not see it — another
// application toggled Caps Lock, and this window has the focus again — is told
// to the server at once, not at the next handshake.
func TestSynchronizeInputTellsTheServerTheLockKeysNow(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	serverConn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	serverConn.SetDeadline(time.Now().Add(3 * time.Second))

	c := &Client{
		userChannelID: 1002, ioChannelID: 1003, state: StateConnected,
		tpktConn: tpkt.NewConn(conn, discardLogger),
	}
	reader := tpkt.NewConn(serverConn, discardLogger)
	c.SetToggleFlags(pdu.SyncCapsLock)
	if err := c.SynchronizeInput(); err != nil {
		t.Fatalf("synchronize: %v", err)
	}
	packet, err := reader.Read()
	if err != nil {
		t.Fatalf("reading the input synchronize: %v", err)
	}
	if got, want := synchronizeEvent(t, packet), uint32(pdu.SyncCapsLock); got != want {
		t.Errorf("toggle flags = %#x, want %#x", got, want)
	}
}
