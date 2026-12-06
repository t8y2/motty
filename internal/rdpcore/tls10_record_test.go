package rdp

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

// recordingConn keeps every byte read from the client, to read the TLS records
// back as they were on the wire.
type recordingConn struct {
	net.Conn
	mu   sync.Mutex
	seen bytes.Buffer
}

func (r *recordingConn) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.mu.Lock()
	r.seen.Write(p[:n])
	r.mu.Unlock()
	return n, err
}

// applicationRecords is how many application data records the client sent.
func (r *recordingConn) applicationRecords() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	stream, count := r.seen.Bytes(), 0
	for len(stream) >= 5 {
		length := int(binary.BigEndian.Uint16(stream[3:5]))
		if len(stream) < 5+length {
			break
		}
		if stream[0] == 23 {
			count++
		}
		stream = stream[5+length:]
	}
	return count
}

// A Windows Server 2008 R2 that was never patched past TLS 1.0 drops the
// connection when the first CredSSP message arrives as two records, which is
// what crypto/tls does to the first write of a TLS 1.0 CBC connection (the
// 1/n-1 split). Windows' own TLS stack sends it whole, and so must the client
// hello that stands in for it (issue #1839).
func TestSchannelHelloSendsTheFirstMessageOfATLS10ConnectionAsOneRecord(t *testing.T) {
	certificateServer := httptest.NewTLSServer(nil)
	certificate := certificateServer.TLS.Certificates[0]
	certificateServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	const message = 80
	var wire *recordingConn
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := tpkt.NewConn(conn, discardLogger).Read(); err != nil {
			done <- err
			return
		}
		if err := tpkt.NewConn(conn, discardLogger).Write(connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolSSL)); err != nil {
			done <- err
			return
		}
		wire = &recordingConn{Conn: conn}
		secured := tls.Server(wire, &tls.Config{
			Certificates: []tls.Certificate{certificate},
			MinVersion:   tls.VersionTLS10,
			MaxVersion:   tls.VersionTLS10,
			CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA},
		})
		if err := secured.Handshake(); err != nil {
			done <- err
			return
		}
		_, err = io.ReadFull(secured, make([]byte, message))
		done <- err
	}()

	client := clientAt(t, listener.Addr().String(), SecurityNegotiate)
	client.opts.LegacyTLS = true
	client.tlsHello = helloSchannel
	if err := client.negotiateX224(x224.ProtocolSSL); err != nil {
		t.Fatalf("negotiation: %v", err)
	}
	if err := client.upgradeTLS(); err != nil {
		t.Fatalf("TLS: %v", err)
	}
	if _, err := client.tlsConn.Write(make([]byte, message)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("server: %v", err)
	}
	if got := wire.applicationRecords(); got != 1 {
		t.Fatalf("the first message went out as %d records, want 1", got)
	}
}
