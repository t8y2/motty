package workbench

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"math/big"
	"net"
	"strconv"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/spice/spicetest"
)

func spiceTestTLS(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "spice.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
}

func TestOpenDesktopSessionSPICEWithTLS(t *testing.T) {
	server, err := spicetest.Start(spicetest.Config{
		TLSConfig: spiceTestTLS(t), Password: "ticket",
		DisplayWidth: 2, DisplayHeight: 2, Fill: 0x0000ff00,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	host, portText, err := net.SplitHostPort(server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portText)
	req := desktopRequest{
		Host: Host{Protocol: protocolSPICE, Address: host, Port: uint16(port), SpiceTLS: true},
		Ask:  func() (string, error) { return "ticket", nil },
	}
	var verifiedAddress string
	var verifiedDER []byte
	req.Verify = func(address string, der []byte) error {
		verifiedAddress, verifiedDER = address, append([]byte(nil), der...)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := openDesktopSession(ctx, req)
	if err != nil {
		t.Fatalf("openDesktopSession: %v", err)
	}
	defer session.Close()
	info := session.Info()
	if info.Protocol != "SPICE" || !info.Encrypted {
		t.Fatalf("Info = %+v", info)
	}
	if verifiedAddress != net.JoinHostPort(host, portText) || len(verifiedDER) == 0 {
		t.Fatalf("certificate callback address %q der %d bytes", verifiedAddress, len(verifiedDER))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		pix, w, h := session.Snapshot(nil)
		if w == 2 && h == 2 {
			if len(pix) < 16 || binary.LittleEndian.Uint32(pix[0:4]) != 0x0000ff00 {
				t.Fatalf("snapshot pixel = %x", pix[:min(len(pix), 4)])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("display did not arrive")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, ok := session.(desktop.Resizer); !ok {
		t.Fatal("SPICE session does not implement desktop.Resizer")
	}
}

// A host that shares its clipboard opens with the exchange on: a copy on the
// remote is fetched without any focus change turning the channel on first.
func TestOpenDesktopSessionSharesClipboardWhenHostDoes(t *testing.T) {
	server, err := spicetest.Start(spicetest.Config{Password: "ticket", Agent: true})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	host, portText, err := net.SplitHostPort(server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portText)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := openDesktopSession(ctx, desktopRequest{
		Host: Host{Protocol: protocolSPICE, Address: host, Port: uint16(port), Clipboard: true},
		Ask:  func() (string, error) { return "ticket", nil },
	})
	if err != nil {
		t.Fatalf("openDesktopSession: %v", err)
	}
	defer session.Close()

	nextAgent := func(what string, typ uint32) spicetest.AgentMessage {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case msg := <-server.AgentMessages():
				if msg.Type == typ {
					return msg
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	nextAgent("agent capabilities", 6)
	var caps [8]byte
	binary.LittleEndian.PutUint32(caps[4:8], 1<<1|1<<2|1<<5|1<<6|1<<12)
	if err := server.SendAgent(6, caps[:]); err != nil {
		t.Fatal(err)
	}
	grab := make([]byte, 8)
	binary.LittleEndian.PutUint32(grab[4:8], 1)
	if err := server.SendAgent(7, grab); err != nil {
		t.Fatal(err)
	}
	nextAgent("clipboard request after a remote copy", 8)
}
