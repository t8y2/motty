package x11

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func (c *testClient) changeProperty(mode byte, win, prop, typ uint32, format byte, data []byte) {
	c.t.Helper()
	var payload []byte
	put32(&payload, win)
	put32(&payload, prop)
	put32(&payload, typ)
	payload = append(payload, format, 0, 0, 0)
	units := len(data) / int(format/8)
	put32(&payload, uint32(units))
	payload = append(payload, data...)
	c.send(opChangeProperty, mode, payload)
}

func (c *testClient) getProperty(deleteProp bool, win, prop, typ, longLength uint32) []byte {
	c.t.Helper()
	var payload []byte
	put32(&payload, win)
	put32(&payload, prop)
	put32(&payload, typ)
	put32(&payload, 0)
	put32(&payload, longLength)
	var data byte
	if deleteProp {
		data = 1
	}
	c.send(opGetProperty, data, payload)
	return c.reply()
}

func TestGetPropertyDeleteAndLongLength(t *testing.T) {
	_, c := startTestServer(t)
	win := c.base | 1
	c.createTestWindow(win, 0, 0, 10, 10, 0, 0)
	c.sync()
	prop := c.intern("MOTTY_TEST_PROP")
	typ := c.intern("MOTTY_TEST_TYPE")

	// long-length counts 32-bit units, not property units: one unit returns
	// four format-8 bytes even though the property format is 8.
	first := []byte("0123456789abcdef0123456789abcdef")
	c.changeProperty(0, win, prop, typ, 8, first)
	c.sync()
	rep := c.getProperty(false, win, prop, 0, 1)
	if rep[1] != 8 || binary.LittleEndian.Uint32(rep[8:]) != typ {
		t.Fatalf("format/type = %d/%#x", rep[1], binary.LittleEndian.Uint32(rep[8:]))
	}
	if after, got := binary.LittleEndian.Uint32(rep[12:]), binary.LittleEndian.Uint32(rep[16:]); after != 28 || got != 4 {
		t.Fatalf("bytes_after=%d nitems=%d, want 28/4", after, got)
	}
	if !bytes.Equal(rep[32:36], first[:4]) {
		t.Fatalf("value = %q, want %q", rep[32:36], first[:4])
	}

	// delete=True returns the full property and removes it; the next Append
	// starts from empty data instead of reviving the deleted value.
	rep = c.getProperty(true, win, prop, 0, 0)
	if got := binary.LittleEndian.Uint32(rep[16:]); got != uint32(len(first)) {
		t.Fatalf("nitems after delete read = %d, want %d", got, len(first))
	}
	if !bytes.Equal(rep[32:32+len(first)], first) {
		t.Fatalf("deleted value = %q, want %q", rep[32:32+len(first)], first)
	}
	second := []byte("ABCDEFGHIJKLMNOPQRSTUVWX")
	c.changeProperty(2, win, prop, typ, 8, second)
	c.sync()
	rep = c.getProperty(false, win, prop, 0, 0)
	if got := binary.LittleEndian.Uint32(rep[16:]); got != uint32(len(second)) {
		t.Fatalf("appended after delete has %d bytes, want %d", got, len(second))
	}
	if !bytes.Equal(rep[32:32+len(second)], second) {
		t.Fatalf("value after append = %q, want %q", rep[32:32+len(second)], second)
	}

	// A missing property (including delete=True) is a normal empty reply.
	missing := c.intern("MOTTY_MISSING_PROP")
	rep = c.getProperty(true, win, missing, 0, 0)
	if rep[0] != 1 || rep[1] != 0 || binary.LittleEndian.Uint32(rep[8:]) != 0 {
		t.Fatalf("missing property reply type=%d format=%d actual_type=%d", rep[0], rep[1], binary.LittleEndian.Uint32(rep[8:]))
	}
}

func TestSendEventUsesReceiverSequenceAndByteOrder(t *testing.T) {
	_, c := startTestServer(t)
	win := c.base | 1
	c.createTestWindow(win, 0, 0, 10, 10, 0, 0)
	c.sync()

	ev := make([]byte, 32)
	ev[0] = evClientMessage
	ev[1] = 32
	binary.LittleEndian.PutUint32(ev[4:], win)
	binary.LittleEndian.PutUint32(ev[8:], 0x11223344) // message type atom
	binary.LittleEndian.PutUint32(ev[12:], 0x55667788)
	binary.LittleEndian.PutUint32(ev[16:], 0x99aabbcc)
	var payload []byte
	put32(&payload, win)
	put32(&payload, 0) // event mask: deliver to the window's owner
	payload = append(payload, ev...)
	c.send(opSendEvent, 0, payload)

	// Sync with a request that returns a reply; the ClientMessage arrives
	// before it. Its sequenceNumber must be that client's last processed
	// request (the SendEvent request), not zero or the sender's stream.
	var syncPayload []byte
	put16(&syncPayload, uint16(len("PRIMARY")))
	put16(&syncPayload, 0)
	syncPayload = append(syncPayload, "PRIMARY"...)
	c.send(opInternAtom, 1, syncPayload)
	rep, events := c.replySkipEvents()
	syncSeq := binary.LittleEndian.Uint16(rep[2:])
	var got []byte
	for _, e := range events {
		if e[0]&0x7f == evClientMessage {
			got = e
		}
	}
	if got == nil {
		t.Fatalf("no ClientMessage in %+v", events)
	}
	if got[0] != evClientMessage|0x80 {
		t.Fatalf("send_event bit not set: type=%#x", got[0])
	}
	if seq := binary.LittleEndian.Uint16(got[2:]); seq != syncSeq-1 {
		t.Fatalf("event seq = %d, want %d", seq, syncSeq-1)
	}
	if binary.LittleEndian.Uint32(got[4:]) != win ||
		binary.LittleEndian.Uint32(got[8:]) != 0x11223344 ||
		binary.LittleEndian.Uint32(got[12:]) != 0x55667788 ||
		binary.LittleEndian.Uint32(got[16:]) != 0x99aabbcc {
		t.Fatalf("event fields changed: %x", got)
	}

	// Cross-endian forwarding swaps the fixed fields and the client message
	// words into the receiver's byte order and writes the receiver's sequence.
	ev = make([]byte, 32)
	ev[0] = evClientMessage | 0x80
	ev[1] = 32
	binary.LittleEndian.PutUint32(ev[4:], 0x01020304)
	binary.LittleEndian.PutUint32(ev[8:], 0x11121314)
	binary.LittleEndian.PutUint32(ev[12:], 0x21222324)
	binary.LittleEndian.PutUint32(ev[16:], 0x31323334)
	fixupSentEvent(ev, evClientMessage, binary.LittleEndian, binary.BigEndian, 0xabcd)
	if binary.BigEndian.Uint16(ev[2:]) != 0xabcd {
		t.Fatalf("swapped seq = %#x", binary.BigEndian.Uint16(ev[2:]))
	}
	for _, tc := range []struct {
		off  int
		want uint32
	}{{4, 0x01020304}, {8, 0x11121314}, {12, 0x21222324}, {16, 0x31323334}} {
		if got := binary.BigEndian.Uint32(ev[tc.off:]); got != tc.want {
			t.Fatalf("swapped field at %d = %#x, want %#x", tc.off, got, tc.want)
		}
	}
}
