package rdp

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/caps"
	"motty/internal/rdpcore/protocol/mcs"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

type captureAddr string

func (captureAddr) Network() string  { return "capture" }
func (a captureAddr) String() string { return string(a) }

// captureConn is an in-memory net.Conn: the test queues the server PDUs it
// should read and inspects everything the client writes, without timing.
type captureConn struct {
	mu  sync.Mutex
	in  bytes.Buffer
	out bytes.Buffer
}

func (c *captureConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.in.Len() == 0 {
		return 0, io.EOF
	}
	return c.in.Read(p)
}

func (c *captureConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.Write(p)
}

func (c *captureConn) Close() error                     { return nil }
func (c *captureConn) LocalAddr() net.Addr              { return captureAddr("local") }
func (c *captureConn) RemoteAddr() net.Addr             { return captureAddr("remote") }
func (c *captureConn) SetDeadline(time.Time) error      { return nil }
func (c *captureConn) SetReadDeadline(time.Time) error  { return nil }
func (c *captureConn) SetWriteDeadline(time.Time) error { return nil }

func tpktFrame(payload []byte) []byte {
	frame := make([]byte, 4+len(payload))
	frame[0] = 3
	binary.BigEndian.PutUint16(frame[2:4], uint16(len(frame)))
	copy(frame[4:], payload)
	return frame
}

func (c *captureConn) queue(t *testing.T, pdus ...[]byte) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, one := range pdus {
		if _, err := c.in.Write(tpktFrame(one)); err != nil {
			t.Fatal(err)
		}
	}
}

func (c *captureConn) takeOutput() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]byte(nil), c.out.Bytes()...)
	c.out.Reset()
	return out
}

// demandActiveWithGeneralCap builds a Demand Active whose only capability set
// is a General Capability Set declaring the server's Refresh Rect and Suppress
// Output support (MS-RDPBCGR 2.2.7.1.1).
func demandActiveWithGeneralCap(refreshRect, suppressOutput bool) []byte {
	capPayload := make([]byte, 20)
	if refreshRect {
		capPayload[18] = 1
	}
	if suppressOutput {
		capPayload[19] = 1
	}
	capSet := make([]byte, 4+len(capPayload))
	binary.LittleEndian.PutUint16(capSet[0:2], caps.TypeGeneral)
	binary.LittleEndian.PutUint16(capSet[2:4], uint16(len(capSet)))
	copy(capSet[4:], capPayload)

	body := make([]byte, 0, 12+len(capSet)+4)
	body = binary.LittleEndian.AppendUint32(body, testShareID)
	body = binary.LittleEndian.AppendUint16(body, 0)                     // sourceDescriptorLen
	body = binary.LittleEndian.AppendUint16(body, uint16(4+len(capSet))) // combinedCapsLen: numCaps+pad+sets
	body = binary.LittleEndian.AppendUint16(body, 1)                     // numberCapabilities
	body = binary.LittleEndian.AppendUint16(body, 0)                     // pad2Octets
	body = append(body, capSet...)
	body = binary.LittleEndian.AppendUint32(body, 0x00000042) // sessionId
	return shareControl(pdu.TypeDemandActive, body)
}

type outboundPDU struct {
	shareType uint16
	type2     uint8
}

// decodeOutbound parses the TPKT/X.224/MCS framing the client writes into the
// Share Control PDU type (and Share Data PDU type2 when it carries data).
func decodeOutbound(t *testing.T, raw []byte) []outboundPDU {
	t.Helper()
	var out []outboundPDU
	for len(raw) > 0 {
		if len(raw) < 4 || raw[0] != 3 {
			t.Fatalf("captured output is not TPKT framed: % x", raw)
		}
		n := int(binary.BigEndian.Uint16(raw[2:4]))
		if n < 4 || n > len(raw) {
			t.Fatalf("captured TPKT length %d exceeds %d bytes", n, len(raw))
		}
		mcsPayload, err := x224.DecodeDataTPDU(raw[4:n])
		if err != nil {
			t.Fatalf("decode X.224 data: %v", err)
		}
		if len(mcsPayload) < 7 || mcsPayload[0] != mcs.DomainMCSPDUSendDataRequest {
			t.Fatalf("outbound MCS PDU is not a Send Data Request: % x", mcsPayload)
		}
		hdr := 6
		length := mcsPayload[hdr]
		hdr++
		if length&0x80 != 0 {
			if length&0xC0 == 0x80 {
				hdr++
			} else {
				hdr += 2
			}
		}
		if hdr > len(mcsPayload) {
			t.Fatalf("truncated MCS Send Data Request length: % x", mcsPayload)
		}
		scHdr, rest, err := pdu.DecodeShareControlHeader(discardLogger, mcsPayload[hdr:])
		if err != nil {
			t.Fatalf("decode outbound share control header: %v", err)
		}
		one := outboundPDU{shareType: scHdr.PDUType & 0x000F}
		if one.shareType == pdu.TypeData&0x000F {
			sdHdr, _, err := pdu.DecodeShareDataHeader(discardLogger, rest)
			if err != nil {
				t.Fatalf("decode outbound share data header: %v", err)
			}
			one.type2 = sdHdr.PDUType2
		}
		out = append(out, one)
		raw = raw[n:]
	}
	return out
}

func attachCapture(t *testing.T, client *Client) *captureConn {
	t.Helper()
	cc := &captureConn{}
	client.conn = cc
	client.tpktConn = tpkt.NewConn(cc, discardLogger)
	client.userChannelID = 1002
	client.framebuf = NewFramebuffer(64, 64)
	client.setState(StateConnected)
	return cc
}

func shareData(typ uint8) outboundPDU {
	return outboundPDU{shareType: pdu.TypeData & 0x000F, type2: typ}
}

func expectOutbound(t *testing.T, got []outboundPDU, want ...outboundPDU) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("outbound PDUs = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("outbound PDU %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Refresh Rect and Suppress Output are only valid when the server's Demand
// Active General Capability Set says it accepts them, and resuming an
// already-running session must not send the pair on its own.
func TestRefreshRectAndSuppressOutputFollowServerCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name           string
		refreshRect    bool
		suppressOutput bool
	}{
		{"both supported", true, true},
		{"refresh unsupported", false, true},
		{"suppress unsupported", true, false},
		{"both unsupported", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := capabilitiesClient(t)
			cc := attachCapture(t, client)
			cc.queue(t, sendDataFrame(client.ioChannelID, demandActiveWithGeneralCap(tc.refreshRect, tc.suppressOutput)))
			if err := client.handleCapabilitiesExchange(); err != nil {
				t.Fatalf("capabilities exchange: %v", err)
			}
			cc.takeOutput() // Confirm Active

			if err := client.RefreshRect(0, 0, 10, 10); err != nil {
				t.Fatalf("RefreshRect: %v", err)
			}
			got := decodeOutbound(t, cc.takeOutput())
			if tc.refreshRect {
				expectOutbound(t, got, shareData(pdu.PDUType2RefreshRect))
			} else {
				expectOutbound(t, got)
			}

			// A fresh session was never suppressed, so "resume" is a no-op.
			if err := client.SetOutputSuppressed(false); err != nil {
				t.Fatalf("SetOutputSuppressed(false) on a fresh session: %v", err)
			}
			expectOutbound(t, decodeOutbound(t, cc.takeOutput()))

			if err := client.SetOutputSuppressed(true); err != nil {
				t.Fatalf("SetOutputSuppressed(true): %v", err)
			}
			got = decodeOutbound(t, cc.takeOutput())
			if tc.suppressOutput {
				expectOutbound(t, got, shareData(pdu.PDUType2SuppressOutput))
			} else {
				expectOutbound(t, got)
			}

			if err := client.SetOutputSuppressed(false); err != nil {
				t.Fatalf("SetOutputSuppressed(false): %v", err)
			}
			got = decodeOutbound(t, cc.takeOutput())
			if !tc.suppressOutput {
				expectOutbound(t, got)
				return
			}
			want := []outboundPDU{shareData(pdu.PDUType2SuppressOutput)}
			if tc.refreshRect {
				want = append(want, shareData(pdu.PDUType2RefreshRect))
			}
			expectOutbound(t, got, want...)
		})
	}
}

// A Deactivate-Reactivation Sequence resets the server's graphics pipeline.
// While it runs, a Refresh Rect must not reach the server — Windows fails the
// graphics subsystem (0x112F) when a legacy Refresh Rect arrives before the
// new activation completes — and a suppression change waits until it ends.
func TestReactivationDefersOutputSuppressionAndDropsRefresh(t *testing.T) {
	client := capabilitiesClient(t)
	cc := attachCapture(t, client)
	cc.queue(t,
		sendDataFrame(client.ioChannelID, demandActiveWithGeneralCap(true, true)),
		sendDataFrame(client.ioChannelID, pdu.EncodeShareDataPDU(testShareID, pdu.PDUType2FontMap, client.ioChannelID, nil)),
	)
	client.framebuf = NewFramebuffer(int(client.opts.Width), int(client.opts.Height))

	var resized [2]int
	client.OnResize(func(w, h int) {
		resized = [2]int{w, h}
		if !client.reactivating.Load() {
			t.Errorf("OnResize ran outside the reactivation")
		}
		// The old session callback sent a Refresh Rect here; even if a caller
		// does, it must not go out mid-reactivation.
		if err := client.RefreshRect(0, 0, w, h); err != nil {
			t.Errorf("RefreshRect during reactivation: %v", err)
		}
		if err := client.SetOutputSuppressed(true); err != nil {
			t.Errorf("SetOutputSuppressed during reactivation: %v", err)
		}
	})

	client.handleReactivation()

	if resized != [2]int{int(client.opts.Width), int(client.opts.Height)} {
		t.Fatalf("OnResize = %v, want %dx%d", resized, client.opts.Width, client.opts.Height)
	}
	if client.reactivating.Load() {
		t.Fatal("reactivating stayed set after the sequence completed")
	}
	if !client.outputSuppressed.Load() {
		t.Fatal("output suppression requested during reactivation was never applied")
	}

	got := decodeOutbound(t, cc.takeOutput())
	if len(got) == 0 {
		t.Fatal("the client wrote nothing during reactivation")
	}
	for _, one := range got {
		if one.type2 == pdu.PDUType2RefreshRect {
			t.Fatalf("Refresh Rect was sent during reactivation: %+v", got)
		}
	}
	if last := got[len(got)-1]; last != shareData(pdu.PDUType2SuppressOutput) {
		t.Fatalf("last outbound PDU = %+v, want the deferred Suppress Output", last)
	}

	// Once the sequence is over, requests go out again.
	if err := client.RefreshRect(0, 0, 10, 10); err != nil {
		t.Fatalf("RefreshRect after reactivation: %v", err)
	}
	expectOutbound(t, decodeOutbound(t, cc.takeOutput()), shareData(pdu.PDUType2RefreshRect))
}
