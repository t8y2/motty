package rdp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/sec"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

// negotiationServer answers X.224 connection requests with reply and records
// the protocols each one asked for. reply gets the request to decide; a nil
// reply resets the connection without answering.
func negotiationServer(t *testing.T, reply func(requested uint32) []byte) (string, <-chan uint32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	requests := make(chan uint32, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				packet, err := tpkt.NewConn(conn, discardLogger).Read()
				if err != nil {
					return
				}
				if len(packet) < 8 || packet[len(packet)-8] != x224.TypeRDPNegReq {
					t.Errorf("request is not an RDP negotiation request: %x", packet)
					return
				}
				requested := binary.LittleEndian.Uint32(packet[len(packet)-4:])
				requests <- requested
				response := reply(requested)
				if response == nil {
					if tcp, ok := conn.(*net.TCPConn); ok {
						tcp.SetLinger(0)
					}
					return
				}
				_ = tpkt.NewConn(conn, discardLogger).Write(response)
			}(conn)
		}
	}()
	return listener.Addr().String(), requests
}

// connectionConfirm builds the X.224 Connection Confirm a server sends for the
// negotiation result.
func connectionConfirm(negType byte, value uint32) []byte {
	payload := make([]byte, 15)
	payload[0] = 14 // length indicator, not counting itself
	payload[1] = x224.TypeConnectionConfirm
	payload[7] = negType
	binary.LittleEndian.PutUint16(payload[9:], 8)
	binary.LittleEndian.PutUint32(payload[11:], value)
	return payload
}

// clientAt makes a client whose first connection is already open, as
// negotiateX224WithFallback expects after the TCP connection step.
func clientAt(t *testing.T, address string, security SecurityMode) *Client {
	t.Helper()
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultOptions()
	opts.Host, opts.Port, opts.Username = host, port, "alice"
	opts.Security = security
	client, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	client.conn = conn
	client.tpktConn = tpkt.NewConn(conn, client.logTpkt)
	return client
}

// A server that offers only standard RDP security is asked for it only when the
// caller chose it; the default asks for TLS and refuses to fall back to the
// unauthenticated layer.
func TestStandardSecurityIsRequestedOnlyWhenChosen(t *testing.T) {
	address, requests := negotiationServer(t, func(uint32) []byte {
		return connectionConfirm(x224.TypeRDPNegFail, x224.FailSSLRequiredByServer)
	})
	client := clientAt(t, address, SecurityStandard)
	if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrNegotiationFailed) {
		t.Fatalf("negotiation error = %v, want a negotiation failure", err)
	}
	select {
	case requested := <-requests:
		if requested != x224.ProtocolRDP {
			t.Fatalf("standard security asked for %#x, want standard RDP security alone", requested)
		}
	default:
		t.Fatal("no connection request was sent")
	}
}

// The default never offers standard RDP security, even after TLS is refused.
func TestNegotiateNeverFallsBackToStandardSecurity(t *testing.T) {
	address, requests := negotiationServer(t, func(uint32) []byte {
		return connectionConfirm(x224.TypeRDPNegFail, x224.FailSSLRequiredByServer)
	})
	client := clientAt(t, address, SecurityNegotiate)
	if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrNegotiationFailed) {
		t.Fatalf("negotiation error = %v, want a negotiation failure", err)
	}
	want := []uint32{x224.ProtocolSSL | x224.ProtocolHybrid, x224.ProtocolSSL}
	for _, protocol := range want {
		select {
		case requested := <-requests:
			if requested != protocol {
				t.Fatalf("asked for %#x, want %#x", requested, protocol)
			}
		case <-time.After(time.Second):
			t.Fatalf("only %d requests were made", len(want))
		}
	}
	select {
	case requested := <-requests:
		t.Fatalf("a further request asked for %#x", requested)
	case <-time.After(100 * time.Millisecond):
	}
}

// Some old servers reset the TCP connection when the X.224 request offers NLA
// they cannot speak, instead of answering with a negotiation failure. The
// default still asks for TLS and NLA first, so a reset there must retry with
// TLS alone rather than end the connection.
func TestNegotiationResetFallsBackToTLSOnly(t *testing.T) {
	address, requests := negotiationServer(t, func(requested uint32) []byte {
		if requested != x224.ProtocolSSL {
			return nil
		}
		return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolSSL)
	})
	client := clientAt(t, address, SecurityNegotiate)
	if err := client.negotiateX224WithFallback(); err != nil {
		t.Fatalf("negotiation error = %v", err)
	}
	want := []uint32{x224.ProtocolSSL | x224.ProtocolHybrid, x224.ProtocolSSL}
	for _, protocol := range want {
		select {
		case requested := <-requests:
			if requested != protocol {
				t.Fatalf("asked for %#x, want %#x", requested, protocol)
			}
		case <-time.After(time.Second):
			t.Fatalf("only %d requests were made", len(want))
		}
	}
	if client.selectedProtocol != x224.ProtocolSSL || client.StandardSecurity() {
		t.Fatalf("selected %s, want TLS", x224.ProtocolName(client.selectedProtocol))
	}
}

// A server that resets every request still never gets offered standard RDP
// security, even when the connection allows it as a fallback: a reset does not
// say that the server offers Standard RDP Security alone.
func TestNegotiationResetDoesNotFallBackToStandardSecurity(t *testing.T) {
	address, requests := negotiationServer(t, func(uint32) []byte { return nil })
	client := clientAt(t, address, SecurityNegotiate)
	client.opts.StandardSecurityFallback = true
	if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrNegotiationFailed) {
		t.Fatalf("negotiation error = %v, want a negotiation failure", err)
	}
	for _, protocol := range []uint32{x224.ProtocolSSL | x224.ProtocolHybrid, x224.ProtocolSSL} {
		select {
		case requested := <-requests:
			if requested != protocol {
				t.Fatalf("asked for %#x, want %#x", requested, protocol)
			}
		case <-time.After(time.Second):
			t.Fatal("a request was not made")
		}
	}
	select {
	case requested := <-requests:
		t.Fatalf("a further request asked for %#x", requested)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTLSOnlyRequestsAndRequiresTLS(t *testing.T) {
	for _, test := range []struct {
		name     string
		selected uint32
		wantErr  bool
	}{
		{"TLS", x224.ProtocolSSL, false},
		{"standard security", x224.ProtocolRDP, true},
		{"NLA", x224.ProtocolHybrid, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			address, requests := negotiationServer(t, func(uint32) []byte {
				return connectionConfirm(x224.TypeRDPNegRsp, test.selected)
			})
			client := clientAt(t, address, SecurityTLSOnly)
			err := client.negotiateX224WithFallback()
			if test.wantErr && !errors.Is(err, ErrNegotiationFailed) || !test.wantErr && err != nil {
				t.Fatalf("negotiation error = %v, want failure: %t", err, test.wantErr)
			}
			if requested := <-requests; requested != x224.ProtocolSSL {
				t.Fatalf("requested %#x, want TLS only", requested)
			}
		})
	}
}

// Connect refuses standard RDP security the caller did not ask for, and a
// standard-only connection the server did not select.
func TestConnectHoldsTheSecurityChoice(t *testing.T) {
	t.Run("server offers standard security", func(t *testing.T) {
		address, _ := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolRDP)
		})
		client := clientAt(t, address, SecurityNegotiate)
		// The transport is already open, but Connect dials its own; point the
		// options at the same server.
		err := client.Connect()
		if !errors.Is(err, ErrNegotiationFailed) || !errors.Is(err, ErrStandardSecurityOnly) {
			t.Fatalf("connect error = %v, want a standard-security-only negotiation failure", err)
		}
	})
	t.Run("server selects TLS", func(t *testing.T) {
		address, _ := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolSSL)
		})
		client := clientAt(t, address, SecurityStandard)
		if err := client.Connect(); !errors.Is(err, ErrNegotiationFailed) {
			t.Fatalf("connect error = %v, want a negotiation failure", err)
		}
	})
}

// A connection allowed to fall back still asks for TLS and NLA first. It takes
// Standard RDP Security only from a server that selects it or refuses TLS
// outright, and asks the fallback before going on; a server that offers TLS
// keeps it.
func TestStandardSecurityFallback(t *testing.T) {
	t.Run("server selects standard security", func(t *testing.T) {
		address, requests := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolRDP)
		})
		client := clientAt(t, address, SecurityNegotiate)
		client.opts.StandardSecurityFallback = true
		if err := client.negotiateX224WithFallback(); err != nil {
			t.Fatalf("negotiation error = %v", err)
		}
		if requested := <-requests; requested != x224.ProtocolSSL|x224.ProtocolHybrid {
			t.Fatalf("asked for %#x first, want TLS and NLA", requested)
		}
		if !client.StandardSecurity() {
			t.Fatal("the connection does not report standard security")
		}
	})
	t.Run("server refuses TLS", func(t *testing.T) {
		address, requests := negotiationServer(t, func(requested uint32) []byte {
			if requested != x224.ProtocolRDP {
				return connectionConfirm(x224.TypeRDPNegFail, x224.FailSSLNotAllowedByServer)
			}
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolRDP)
		})
		client := clientAt(t, address, SecurityNegotiate)
		client.opts.StandardSecurityFallback = true
		if err := client.negotiateX224WithFallback(); err != nil {
			t.Fatalf("negotiation error = %v", err)
		}
		want := []uint32{x224.ProtocolSSL | x224.ProtocolHybrid, x224.ProtocolSSL, x224.ProtocolRDP}
		for _, protocol := range want {
			if requested := <-requests; requested != protocol {
				t.Fatalf("asked for %#x, want %#x", requested, protocol)
			}
		}
	})
	t.Run("server refuses TLS without a fallback", func(t *testing.T) {
		address, _ := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegFail, x224.FailSSLNotAllowedByServer)
		})
		client := clientAt(t, address, SecurityNegotiate)
		if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrStandardSecurityOnly) {
			t.Fatalf("negotiation error = %v, want ErrStandardSecurityOnly", err)
		}
	})
	t.Run("other refusals are not retried with standard security", func(t *testing.T) {
		address, requests := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegFail, x224.FailHybridRequiredByServer)
		})
		client := clientAt(t, address, SecurityNegotiate)
		client.opts.StandardSecurityFallback = true
		if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrNegotiationFailed) || errors.Is(err, ErrStandardSecurityOnly) {
			t.Fatalf("negotiation error = %v, want the server's refusal", err)
		}
		for range 2 {
			<-requests
		}
		select {
		case requested := <-requests:
			t.Fatalf("asked again for %#x", requested)
		case <-time.After(200 * time.Millisecond):
		}
	})
	t.Run("server selects TLS", func(t *testing.T) {
		address, _ := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolSSL)
		})
		client := clientAt(t, address, SecurityNegotiate)
		client.opts.StandardSecurityFallback = true
		if err := client.negotiateX224WithFallback(); err != nil {
			t.Fatalf("negotiation error = %v", err)
		}
		if client.StandardSecurity() {
			t.Fatal("a TLS connection reports standard security")
		}
	})
	t.Run("connect refuses standard security without the fallback", func(t *testing.T) {
		address, _ := negotiationServer(t, func(uint32) []byte {
			return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolRDP)
		})
		client := clientAt(t, address, SecurityNegotiate)
		if err := client.Connect(); !errors.Is(err, ErrStandardSecurityOnly) {
			t.Fatalf("connect error = %v, want ErrStandardSecurityOnly", err)
		}
	})
}

// A server reached by falling back to Standard RDP Security has its RSA key
// checked as its identity, in place of the TLS certificate it has not got; a
// refusal stops the connection, and a host that asked for the layer itself is
// not asked.
func TestStandardSecurityKeyIsVerified(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	bigEndian := private.N.Bytes()
	modulus := make([]byte, len(bigEndian)+8) // little-endian, with the zero padding
	for i, b := range bigEndian {
		modulus[len(bigEndian)-1-i] = b
	}
	key := sec.RSAPublicKey{BitLen: uint32(private.N.BitLen()), PubExp: uint32(private.E), Modulus: modulus}

	client := &Client{opts: &Options{Security: SecurityNegotiate, StandardSecurityFallback: true}}
	var seen []byte
	client.opts.VerifyCertificate = func(der []byte) error { seen = der; return nil }
	if err := client.verifyStandardSecurityKey(key); err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParsePKIXPublicKey(seen)
	if err != nil {
		t.Fatalf("the key handed over is not PKIX DER: %v", err)
	}
	if public, ok := parsed.(*rsa.PublicKey); !ok || !public.Equal(&private.PublicKey) {
		t.Fatalf("the key handed over is %v, want the server's", parsed)
	}

	refused := errors.New("refused")
	client.opts.VerifyCertificate = func([]byte) error { return refused }
	if err := client.verifyStandardSecurityKey(key); !errors.Is(err, ErrCertificateRejected) || !errors.Is(err, refused) {
		t.Fatalf("a refused key gives %v, want ErrCertificateRejected", err)
	}

	client.opts.Security = SecurityStandard
	if err := client.verifyStandardSecurityKey(key); err != nil {
		t.Fatalf("a host that chose standard security was asked: %v", err)
	}
}

// A server with no certificate for TLS (SSL_CERT_NOT_ON_SERVER) is one that
// offers only Standard RDP Security, as a server that refuses TLS is.
func TestNoCertificateOnServerIsStandardSecurityOnly(t *testing.T) {
	address, _ := negotiationServer(t, func(requested uint32) []byte {
		if requested != x224.ProtocolRDP {
			return connectionConfirm(x224.TypeRDPNegFail, x224.FailSSLCertNotOnServer)
		}
		return connectionConfirm(x224.TypeRDPNegRsp, x224.ProtocolRDP)
	})
	client := clientAt(t, address, SecurityNegotiate)
	if err := client.negotiateX224WithFallback(); !errors.Is(err, ErrStandardSecurityOnly) {
		t.Fatalf("negotiation error = %v, want ErrStandardSecurityOnly", err)
	}
	client = clientAt(t, address, SecurityNegotiate)
	client.opts.StandardSecurityFallback = true
	if err := client.negotiateX224WithFallback(); err != nil || !client.StandardSecurity() {
		t.Fatalf("negotiation error = %v, standard = %v; want the fallback", err, client.StandardSecurity())
	}
}

// FIPS is offered where TLS encrypts, as mstsc does, and not where Standard
// RDP Security would have to use it: there is no 3DES here.
func TestFIPSIsOfferedOnlyWhereTLSEncrypts(t *testing.T) {
	for _, protocol := range []uint32{x224.ProtocolSSL, x224.ProtocolHybrid} {
		if clientEncryptionMethods(protocol)&sec.MethodFIPS == 0 {
			t.Errorf("%s: FIPS not offered", x224.ProtocolName(protocol))
		}
	}
	if clientEncryptionMethods(x224.ProtocolRDP)&sec.MethodFIPS != 0 {
		t.Error("FIPS offered under Standard RDP Security")
	}
}
