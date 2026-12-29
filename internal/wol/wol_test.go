package wol

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestParseMAC(t *testing.T) {
	want := net.HardwareAddr{0x00, 0x1a, 0x2b, 0x3c, 0x4d, 0x5e}
	for _, text := range []string{"00:1a:2b:3c:4d:5e", "00-1A-2B-3C-4D-5E", "001a.2b3c.4d5e", " 001A2B3C4D5E "} {
		if got, err := ParseMAC(text); err != nil || !bytes.Equal(got, want) {
			t.Errorf("ParseMAC(%q) = %v, %v", text, got, err)
		}
	}
	for _, text := range []string{"", "00:1a:2b:3c:4d", "00:1a:2b:3c:4d:5g", "00:1a:2b:3c:4d:5e:6f:70", "001a2b3c4d5"} {
		if got, err := ParseMAC(text); err == nil {
			t.Errorf("ParseMAC(%q) = %v, want an error", text, got)
		}
	}
}

func TestSplitTarget(t *testing.T) {
	for text, want := range map[string][2]string{
		"192.168.1.255":     {"192.168.1.255", "9"},
		"192.168.1.255:7":   {"192.168.1.255", "7"},
		" router.lan:4000 ": {"router.lan", "4000"},
		"ff02::1":           {"ff02::1", "9"},
		"[ff02::1]:7":       {"ff02::1", "7"},
	} {
		if host, port, err := SplitTarget(text); err != nil || host != want[0] || port != want[1] {
			t.Errorf("SplitTarget(%q) = %q, %q, %v", text, host, port, err)
		}
	}
	for _, text := range []string{"", ":9", "192.168.1.255:", "192.168.1.255:0", "192.168.1.255:65536", "192.168.1.255:wol", "192.168.1.0/24", "a b", "[ff02::1]"} {
		if host, port, err := SplitTarget(text); err == nil {
			t.Errorf("SplitTarget(%q) = %q, %q, want an error", text, host, port)
		}
	}
}

func TestBroadcastOf(t *testing.T) {
	for text, want := range map[string]string{
		"192.168.1.78/24": "192.168.1.255",
		"10.20.30.40/20":  "10.20.31.255",
		"172.16.0.1/30":   "172.16.0.3",
		"10.8.0.2/32":     "",
		"10.8.0.2/31":     "",
		"fe80::1/64":      "",
	} {
		ip, network, err := net.ParseCIDR(text)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		got, ok := broadcastOf(network)
		if ok != (want != "") || ok && got.String() != want {
			t.Errorf("broadcastOf(%s) = %v, %v, want %q", text, got, ok, want)
		}
	}
}

func TestSendDeliversTheMagicPacket(t *testing.T) {
	listener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	mac := net.HardwareAddr{1, 2, 3, 4, 5, 6}
	if err := Send(t.Context(), mac, listener.LocalAddr().String()); err != nil {
		t.Fatal(err)
	}
	_ = listener.SetReadDeadline(time.Now().Add(5 * time.Second))
	buffer := make([]byte, 200)
	n, _, err := listener.ReadFrom(buffer)
	if err != nil {
		t.Fatal(err)
	}
	if n != 102 || !bytes.Equal(buffer[:6], []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}) {
		t.Fatalf("received %d bytes: %x", n, buffer[:n])
	}
	for i := 6; i < n; i += 6 {
		if !bytes.Equal(buffer[i:i+6], mac) {
			t.Fatalf("copy at byte %d is %x", i, buffer[i:i+6])
		}
	}
}
