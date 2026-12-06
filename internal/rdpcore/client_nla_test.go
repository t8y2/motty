package rdp

import (
	"bytes"
	"crypto/tls"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/nla"
)

type nlaTestRequest struct {
	Version    int `asn1:"explicit,tag:0"`
	NegoTokens []struct {
		Data []byte `asn1:"explicit,tag:0"`
	} `asn1:"explicit,optional,tag:1"`
	AuthInfo    []byte `asn1:"explicit,optional,tag:2"`
	PubKeyAuth  []byte `asn1:"explicit,optional,tag:3"`
	ErrorCode   int    `asn1:"explicit,optional,tag:4"`
	ClientNonce []byte `asn1:"explicit,optional,tag:5"`
}

func readNLATestRequest(conn net.Conn) (*nlaTestRequest, error) {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return nil, err
	}
	encoded := append([]byte(nil), header[:]...)
	size := int(header[1])
	if size&0x80 != 0 {
		count := size & 0x7f
		if count == 0 || count > 4 {
			return nil, errors.New("invalid test request length")
		}
		length := make([]byte, count)
		if _, err := io.ReadFull(conn, length); err != nil {
			return nil, err
		}
		encoded = append(encoded, length...)
		size = 0
		for _, b := range length {
			size = size<<8 | int(b)
		}
	}
	if size > 65536 {
		return nil, errors.New("test request too large")
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}
	var request nlaTestRequest
	_, err := asn1.Unmarshal(append(encoded, body...), &request)
	return &request, err
}

func writeNLATestRequest(conn net.Conn, request nlaTestRequest) error {
	data, err := asn1.Marshal(request)
	if err != nil {
		return err
	}
	_, err = conn.Write(data)
	return err
}

func clientTestNTLMChallenge() []byte {
	challenge := make([]byte, 72)
	copy(challenge, "NTLMSSP\x00")
	binary.LittleEndian.PutUint32(challenge[8:12], 2)
	binary.LittleEndian.PutUint32(challenge[20:24], 0xe2888231)
	copy(challenge[24:32], []byte{1, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef})
	binary.LittleEndian.PutUint16(challenge[40:42], 16)
	binary.LittleEndian.PutUint16(challenge[42:44], 16)
	binary.LittleEndian.PutUint32(challenge[44:48], 56)
	challenge[48], challenge[55] = 10, 15
	binary.LittleEndian.PutUint16(challenge[56:58], 7)
	binary.LittleEndian.PutUint16(challenge[58:60], 8)
	binary.LittleEndian.PutUint64(challenge[60:68], 132271296000000000)
	return challenge
}

func TestCredSSPFallbackDoesNotRetryCredentials(t *testing.T) {
	tests := []struct {
		name          string
		fallback      bool
		firstError    int
		authError     int
		rejectRawCert bool
		forceRaw      bool
		wantAuthError bool
		wantDials     int32
		wantAttempts  int32
	}{
		{name: "raw protocol error", fallback: true, firstError: 0x80090308, authError: 0x80090308, wantDials: 2, wantAttempts: 1},
		{name: "raw password refusal", fallback: true, firstError: 0x80090308, authError: 0xC000006D, wantAuthError: true, wantDials: 2, wantAttempts: 1},
		{name: "SPNEGO protocol error", authError: 0x80090308, wantDials: 1, wantAttempts: 1},
		{name: "SPNEGO password refusal", authError: 0xC000006D, wantAuthError: true, wantDials: 1, wantAttempts: 1},
		{name: "close after Authenticate", authError: closeAfterAuth, wantDials: 1, wantAttempts: 1},
		{name: "explicit refusal before challenge", firstError: 0xC000006D, wantAuthError: true, wantDials: 1},
		{name: "raw fallback certificate refused", fallback: true, firstError: 0x80090308, rejectRawCert: true, wantDials: 2},
		// The option starts with raw tokens and does not switch back to SPNEGO.
		{name: "forced raw protocol error", forceRaw: true, authError: 0x80090308, wantDials: 1, wantAttempts: 1},
		{name: "forced raw password refusal", forceRaw: true, authError: 0xC000006D, wantAuthError: true, wantDials: 1, wantAttempts: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			certificateServer := httptest.NewTLSServer(nil)
			certificate := certificateServer.TLS.Certificates[0]
			certificateServer.Close()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			var dials, attempts, certificateChecks atomic.Int32
			serverErrors := make(chan error, 20)
			serverDone := make(chan struct{})
			go func() {
				defer close(serverDone)
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					index := dials.Add(1)
					_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
					err = func() error {
						defer conn.Close()
						var header [4]byte
						if _, err := io.ReadFull(conn, header[:]); err != nil {
							return err
						}
						size := int(binary.BigEndian.Uint16(header[2:4])) - 4
						if size < 8 || size > 4096 {
							return errors.New("bad X.224 request")
						}
						request := make([]byte, size)
						if _, err := io.ReadFull(conn, request); err != nil {
							return err
						}
						if binary.LittleEndian.Uint32(request[len(request)-4:])&2 == 0 {
							return errors.New("client downgraded from NLA")
						}
						_, err := conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 2, 0, 0, 0})
						if err != nil {
							return err
						}
						secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12})
						if err := secured.Handshake(); err != nil {
							if test.rejectRawCert && index == 2 {
								return nil
							}
							return err
						}
						first, err := readNLATestRequest(secured)
						if err != nil || len(first.NegoTokens) != 1 {
							return errors.New("missing first CredSSP token")
						}
						raw := (test.fallback && index > 1) || test.forceRaw
						if bytes.HasPrefix(first.NegoTokens[0].Data, []byte("NTLMSSP\x00")) != raw {
							return fmt.Errorf("connection %d: unexpected first token format", index)
						}
						if index == 1 && test.firstError != 0 {
							return writeNLATestRequest(secured, nlaTestRequest{Version: 6, ErrorCode: test.firstError})
						}
						token := clientTestNTLMChallenge()
						if !raw {
							body, _ := asn1.Marshal(struct {
								State asn1.Enumerated `asn1:"explicit,tag:0"`
								Token []byte          `asn1:"explicit,tag:2"`
							}{State: 1, Token: token})
							token, _ = asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: body})
						}
						challenge := nlaTestRequest{Version: 6}
						challenge.NegoTokens = append(challenge.NegoTokens, struct {
							Data []byte `asn1:"explicit,tag:0"`
						}{Data: token})
						if err := writeNLATestRequest(secured, challenge); err != nil {
							return err
						}
						auth, err := readNLATestRequest(secured)
						if err != nil || len(auth.NegoTokens) != 1 {
							return errors.New("missing Authenticate message")
						}
						if len(auth.PubKeyAuth) == 0 {
							// The challenge carries no request-mic, so this
							// Authenticate is the client's last SPNEGO token and
							// MS-CSSP 3.2.5 puts the binding in the same
							// TSRequest. Windows answers a split with a TLS
							// internal_error instead of an error code.
							return errors.New("client did not seal its binding with the last token")
						}
						attempts.Add(1)
						if test.authError == closeAfterAuth {
							return nil // the deferred Close is the whole answer
						}
						return writeNLATestRequest(secured, nlaTestRequest{Version: 6, ErrorCode: test.authError})
					}()
					if err != nil {
						serverErrors <- err
					}
				}
			}()
			host, port, _ := net.SplitHostPort(listener.Addr().String())
			options := DefaultOptions()
			options.Host, options.Port = host, mustTestPort(t, port)
			options.Username, options.Domain, options.Password = "User", "Domain", "Password"
			options.RawNTLM = test.forceRaw
			options.VerifyCertificate = func(der []byte) error {
				count := certificateChecks.Add(1)
				if !bytes.Equal(der, certificate.Certificate[0]) || test.rejectRawCert && count == 2 {
					return errors.New("certificate refused")
				}
				return nil
			}
			client, err := NewClient(options)
			if err != nil {
				t.Fatal(err)
			}
			err = client.Connect()
			client.Close()
			listener.Close()
			<-serverDone
			close(serverErrors)
			for serverErr := range serverErrors {
				t.Errorf("test server: %v", serverErr)
			}
			if err == nil || errors.Is(err, ErrAuthFailed) != test.wantAuthError {
				t.Errorf("Connect error = %v, credential refusal = %t", err, test.wantAuthError)
			}
			if test.rejectRawCert && !errors.Is(err, ErrCertificateRejected) {
				t.Errorf("certificate rejection was lost: %v", err)
			}
			if test.wantAttempts != 0 && !errors.Is(err, nla.ErrCredentialsSent) {
				t.Errorf("post-Authenticate error lost its stage: %v", err)
			}
			if dials.Load() != test.wantDials || attempts.Load() != test.wantAttempts || certificateChecks.Load() != test.wantDials {
				t.Errorf("dials=%d attempts=%d certificateChecks=%d; want %d/%d/%d", dials.Load(), attempts.Load(), certificateChecks.Load(), test.wantDials, test.wantAttempts, test.wantDials)
			}
		})
	}
}

// closeAfterAuth stands in for the error code of a server that answers the
// Authenticate message by dropping the connection.
const closeAfterAuth = -1

func mustTestPort(t *testing.T, text string) int {
	t.Helper()
	port, err := strconv.Atoi(text)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// TestCredSSPVersionProbeRetriesSPNEGOOnLegacyTLS reproduces issue #1612:
// when a legacy Windows server rejects CredSSP v6 before the NTLM Challenge
// (e.g. with a TLS internal_error), tryCredSSP switches to raw NTLM for that
// dial. Subsequent (TLS version, CredSSP version) probes must still try SPNEGO
// first rather than staying stuck on raw NTLM, which Windows rejects.
func TestCredSSPVersionProbeRetriesSPNEGOOnLegacyTLS(t *testing.T) {
	certificateServer := httptest.NewTLSServer(nil)
	certificate := certificateServer.TLS.Certificates[0]
	certificateServer.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	var spnegoV2Reached atomic.Bool
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			func() {
				defer conn.Close()
				var header [4]byte
				if _, err := io.ReadFull(conn, header[:]); err != nil {
					return
				}
				size := int(binary.BigEndian.Uint16(header[2:4])) - 4
				if size < 8 || size > 4096 {
					return
				}
				request := make([]byte, size)
				if _, err := io.ReadFull(conn, request); err != nil {
					return
				}
				requestedProtos := binary.LittleEndian.Uint32(request[len(request)-4:])
				if requestedProtos&2 == 0 {
					// Server requires NLA (HYBRID_REQUIRED_BY_SERVER = 0x05).
					_, _ = conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 3, 0, 8, 0, 5, 0, 0, 0})
					return
				}
				if _, err := conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 2, 0, 0, 0}); err != nil {
					return
				}
				secured := tls.Server(conn, &tls.Config{
					Certificates: []tls.Certificate{certificate},
					MinVersion:   tls.VersionTLS10,
					MaxVersion:   tls.VersionTLS10,
					CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_128_CBC_SHA},
				})
				if err := secured.Handshake(); err != nil {
					return
				}
				first, err := readNLATestRequest(secured)
				if err != nil || len(first.NegoTokens) != 1 {
					return
				}
				raw := bytes.HasPrefix(first.NegoTokens[0].Data, []byte("NTLMSSP\x00"))
				if raw || first.Version > 2 {
					// Legacy Windows tears down TLS when it rejects the initial
					// CredSSP version or an unwrapped NTLM token.
					return
				}
				spnegoV2Reached.Store(true)
				body, _ := asn1.Marshal(struct {
					State asn1.Enumerated `asn1:"explicit,tag:0"`
					Token []byte          `asn1:"explicit,tag:2"`
				}{State: 1, Token: clientTestNTLMChallenge()})
				token, _ := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: body})
				challenge := nlaTestRequest{Version: 2}
				challenge.NegoTokens = append(challenge.NegoTokens, struct {
					Data []byte `asn1:"explicit,tag:0"`
				}{Data: token})
				if err := writeNLATestRequest(secured, challenge); err != nil {
					return
				}
				if _, err := readNLATestRequest(secured); err != nil {
					return
				}
				_ = writeNLATestRequest(secured, nlaTestRequest{Version: 2, ErrorCode: 0xC000006D})
			}()
		}
	}()

	host, port, _ := net.SplitHostPort(listener.Addr().String())
	options := DefaultOptions()
	options.Host, options.Port = host, mustTestPort(t, port)
	options.Username, options.Domain, options.Password = "User", "Domain", "Password"
	options.LegacyTLS = true
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	err = client.Connect()
	client.Close()
	listener.Close()
	<-serverDone

	if !spnegoV2Reached.Load() {
		t.Fatalf("CredSSP version probe never retried SPNEGO at v2; got err = %v", err)
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Connect error = %v, want ErrAuthFailed after reaching SPNEGO v2", err)
	}
}

// TestCredSSPProbeOffersWindowsClientHello covers issue #1796: Windows Server
// 2008 R2 refuses NLA under crypto/tls's ClientHello while mstsc connects. The
// server here behaves as one such server was observed to: it ends CredSSP
// after the NTLM Negotiate below TLS 1.2, and it refuses a TLS 1.2
// ClientHello that offers Ed25519, which crypto/tls does and Schannel does
// not. It requires NLA, so the connection only gets to a logon if the probe
// offers Windows' ClientHello and runs CredSSP over it.
func TestCredSSPProbeOffersWindowsClientHello(t *testing.T) {
	certificateServer := httptest.NewTLSServer(nil)
	certificate := certificateServer.TLS.Certificates[0]
	certificateServer.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	var refusedHellos, challenges atomic.Int32
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			func() {
				defer conn.Close()
				var header [4]byte
				if _, err := io.ReadFull(conn, header[:]); err != nil {
					return
				}
				size := int(binary.BigEndian.Uint16(header[2:4])) - 4
				if size < 8 || size > 4096 {
					return
				}
				request := make([]byte, size)
				if _, err := io.ReadFull(conn, request); err != nil {
					return
				}
				if binary.LittleEndian.Uint32(request[len(request)-4:])&2 == 0 {
					// HYBRID_REQUIRED_BY_SERVER
					_, _ = conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 3, 0, 8, 0, 5, 0, 0, 0})
					return
				}
				if _, err := conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 2, 0, 0, 0}); err != nil {
					return
				}
				secured := tls.Server(conn, &tls.Config{
					Certificates: []tls.Certificate{certificate},
					MinVersion:   tls.VersionTLS10,
					MaxVersion:   tls.VersionTLS12,
					GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
						for _, scheme := range hello.SignatureSchemes {
							if scheme == tls.Ed25519 {
								refusedHellos.Add(1)
								return nil, errors.New("refused ClientHello")
							}
						}
						return nil, nil
					},
				})
				if err := secured.Handshake(); err != nil {
					return
				}
				first, err := readNLATestRequest(secured)
				if err != nil || len(first.NegoTokens) != 1 {
					return
				}
				if secured.ConnectionState().Version < tls.VersionTLS12 {
					return
				}
				body, _ := asn1.Marshal(struct {
					State asn1.Enumerated `asn1:"explicit,tag:0"`
					Token []byte          `asn1:"explicit,tag:2"`
				}{State: 1, Token: clientTestNTLMChallenge()})
				token, _ := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 1, IsCompound: true, Bytes: body})
				challenge := nlaTestRequest{Version: first.Version}
				challenge.NegoTokens = append(challenge.NegoTokens, struct {
					Data []byte `asn1:"explicit,tag:0"`
				}{Data: token})
				if err := writeNLATestRequest(secured, challenge); err != nil {
					return
				}
				challenges.Add(1)
				auth, err := readNLATestRequest(secured)
				if err != nil || len(auth.PubKeyAuth) == 0 {
					return
				}
				_ = writeNLATestRequest(secured, nlaTestRequest{Version: first.Version, ErrorCode: 0xC000006D})
			}()
		}
	}()

	host, port, _ := net.SplitHostPort(listener.Addr().String())
	options := DefaultOptions()
	options.Host, options.Port = host, mustTestPort(t, port)
	options.Username, options.Domain, options.Password = "User", "Domain", "Password"
	var certificateChecks atomic.Int32
	options.VerifyCertificate = func(der []byte) error {
		if !bytes.Equal(der, certificate.Certificate[0]) {
			return errors.New("unexpected certificate")
		}
		certificateChecks.Add(1)
		return nil
	}
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	err = client.Connect()
	client.Close()
	listener.Close()
	<-serverDone

	if refusedHellos.Load() == 0 {
		t.Fatal("the server never saw crypto/tls's ClientHello; the test no longer models the refusal")
	}
	if challenges.Load() != 1 {
		t.Fatalf("CredSSP reached the NTLM Challenge %d times, want once; err = %v", challenges.Load(), err)
	}
	if certificateChecks.Load() == 0 {
		t.Fatal("the certificate presented under Windows' ClientHello was not verified")
	}
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Connect error = %v, want the server's logon refusal", err)
	}
}
