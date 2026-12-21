package rdp

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/caps"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/tpkt"
)

// Exercise the negotiated input capability and the actual input packets. A
// vertical wheel after the horizontal one proves unsupported input was dropped
// without consuming or breaking the connection's next event.
func TestMouseWheelHonorsServerCapabilities(t *testing.T) {
	clientSide, serverSide := net.Pipe()
	defer clientSide.Close()
	defer serverSide.Close()
	deadline := time.Now().Add(5 * time.Second)
	clientSide.SetDeadline(deadline)
	serverSide.SetDeadline(deadline)
	client := capabilitiesClient(t)
	client.conn = clientSide
	client.tpktConn = tpkt.NewConn(clientSide, discardLogger)
	peer := tpkt.NewConn(serverSide, discardLogger)
	for _, tc := range []struct {
		name       string
		payload    []byte
		horizontal bool
	}{
		{"supported", []byte{0x01, 0x01}, true},
		{"reactivated without support", []byte{0x01, 0x00}, false},
		{"supported again", []byte{0x01, 0x01}, true},
		{"missing", nil, false},
		{"truncated", []byte{0x01}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capData []byte
			var count uint16
			if tc.payload != nil {
				capData = binary.LittleEndian.AppendUint16(capData, caps.TypeInput)
				capData = binary.LittleEndian.AppendUint16(capData, uint16(4+len(tc.payload)))
				capData = append(capData, tc.payload...)
				count = 1
			}
			body := binary.LittleEndian.AppendUint32(nil, testShareID)
			body = binary.LittleEndian.AppendUint16(body, 0)
			body = binary.LittleEndian.AppendUint16(body, uint16(4+len(capData)))
			body = binary.LittleEndian.AppendUint16(body, count)
			body = binary.LittleEndian.AppendUint16(body, 0)
			body = append(body, capData...)
			body = binary.LittleEndian.AppendUint32(body, 0)
			done := make(chan error, 1)
			go func() { done <- client.handleCapabilitiesExchange() }()
			if err := peer.Write(sendDataFrame(client.ioChannelID, shareControl(pdu.TypeDemandActive, body))); err != nil {
				t.Fatal(err)
			}
			if _, err := peer.Read(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			client.setState(StateConnected)
			go func() {
				if err := client.SendMouseWheel(40, 50, 1, true); err != nil {
					done <- err
					return
				}
				done <- client.SendMouseWheel(40, 50, 1, false)
			}()
			want := []uint16{pdu.PtrFlagsWheel}
			if tc.horizontal {
				want = append([]uint16{pdu.PtrFlagsHWheel}, want...)
			}
			for _, flag := range want {
				packet, err := peer.Read()
				if err != nil {
					t.Fatal(err)
				}
				if len(packet) < pdu.MouseEventSize {
					t.Fatal("short mouse event")
				}
				event := packet[len(packet)-pdu.MouseEventSize:]
				got := binary.LittleEndian.Uint16(event[6:8])
				if got != flag|120 {
					t.Fatalf("wheel flags %#x, want %#x", got, flag|120)
				}
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}
