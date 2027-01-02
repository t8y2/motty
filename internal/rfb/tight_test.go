package rfb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

func startTight(s *server, legacy byte) {
	s.write([]byte("RFB 003.008\n"))
	s.read(12)
	s.write([]byte{2, legacy, 16})
	if got := s.read(1)[0]; got != 16 {
		s.t.Fatalf("security type = %d, want Tight (16)", got)
	}
}

func (s *server) finishTightInit(serverMessages, clientMessages, encodings [][]byte) {
	s.read(1) // ClientInit
	s.write(serverInit(8, 8, "TightVNC"), u16(len(serverMessages), len(clientMessages), len(encodings), 0))
	s.write(serverMessages...)
	s.write(clientMessages...)
	s.write(encodings...)
	s.read(20) // SetPixelFormat
	header := s.read(4)
	s.read(int(binary.BigEndian.Uint16(header[2:])) * 4)
}

func TestTightClipboardCarriesUTF8BothWays(t *testing.T) {
	for _, fragmented := range []bool{false, true} {
		name := "whole"
		if fragmented {
			name = "one byte"
		}
		t.Run(name, func(t *testing.T) {
			wrap := func(conn net.Conn) net.Conn {
				if fragmented {
					return slowConn{conn}
				}
				return conn
			}
			const outgoing = "中文 😀\r\ncafé\rX"
			const incoming = "远端文本\n€"
			client, err := connectOver(t, wrap, Config{}, func(s *server) {
				startTight(s, 1)
				s.write(u32(0, 0, 0)) // No tunnels, no authentication, successful result.
				s.finishTightInit(
					[][]byte{[]byte("\xfc\x00\x02\x00TGHTUTF8CUTS")},
					[][]byte{
						[]byte("\xfc\x00\x02\x00TGHTUTF8CUTC"),
						[]byte("\xfc\x00\x02\x01TGHTUTF8CUTE"),
					},
					[][]byte{[]byte("\x00\x00\x00\x00STDVRAW_____")},
				)
				if got := s.read(4); !bytes.Equal(got, []byte{0xfc, 0, 2, 1}) {
					t.Fatalf("enable = % x", got)
				}
				s.readRequest()
				s.write([]byte{0})
				wire := "中文 😀\ncafé\rX"
				if got := s.read(8); binary.BigEndian.Uint32(got[:4]) != 0xfc000200 || binary.BigEndian.Uint32(got[4:]) != uint32(len(wire)) {
					t.Fatalf("clipboard header = % x", got)
				}
				if got := string(s.read(len(wire))); got != wire {
					t.Fatalf("client clipboard = %q, want %q", got, wire)
				}
				s.write([]byte{0, 0, 0})
				s.readRequest()
				text := []byte("远端文本\r\n€")
				s.write([]byte{0xfc, 0, 2, 0}, u32(len(text)), text)
				s.finish()
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := client.SendClipboard(outgoing); err != nil {
				t.Fatal(err)
			}
			sink := &canvas{}
			wait(t, run(client, sink))
			if sink.text != incoming {
				t.Fatalf("server clipboard = %q, want %q", sink.text, incoming)
			}
		})
	}
}

func TestTightWithoutClipboardCapabilityUsesLatin1(t *testing.T) {
	client, err := connect(t, Config{}, func(s *server) {
		startTight(s, 1)
		s.write(u32(0, 0, 0))
		s.finishTightInit(
			[][]byte{[]byte("\xfc\x00\x02\x00TGHTUTF8CUTS")},
			// The codes match, but neither capability has the right signature.
			[][]byte{
				[]byte("\xfc\x00\x02\x00TGHTOTHER___"),
				[]byte("\xfc\x00\x02\x01TGHTOTHER___"),
			},
			nil,
		)
		s.readRequest()
		s.write([]byte{0})
		if got := s.read(11); !bytes.Equal(got, []byte{6, 0, 0, 0, 0, 0, 0, 3, 0xe9, '?', '?'}) {
			t.Fatalf("legacy clipboard = % x", got)
		}
		s.write([]byte{0, 0, 0})
		s.readRequest()
		s.write([]byte{3, 0, 0, 0, 0, 0, 0, 1, 0xe9})
		s.finish()
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.SecurityMode != "Tight" || client.Authentication != "none" {
		t.Fatalf("mode = %q, authentication = %q", client.SecurityMode, client.Authentication)
	}
	if err := client.SendClipboard("é中文"); err != nil {
		t.Fatal(err)
	}
	sink := &canvas{}
	wait(t, run(client, sink))
	if sink.text != "é" {
		t.Fatalf("legacy server clipboard = %q", sink.text)
	}
}

func TestTightUsesExistingPasswordAuthentication(t *testing.T) {
	const password = "test-vnc"
	asked := 0
	client, err := connect(t, Config{AskPassword: func() (string, error) {
		asked++
		return password, nil
	}}, func(s *server) {
		startTight(s, 2)
		s.write(u32(1), []byte("\x00\x00\x00\x00TGHTNOTUNNEL"))
		if got := binary.BigEndian.Uint32(s.read(4)); got != 0 {
			t.Fatalf("tunnel type = %d, want no tunnel", got)
		}
		s.write(u32(2), []byte("\x00\x00\x00\x01STDVNOAUTH__"), []byte("\x00\x00\x00\x02STDVVNCAUTH_"))
		if got := binary.BigEndian.Uint32(s.read(4)); got != 2 {
			t.Fatalf("authentication = %d, want VNC authentication", got)
		}
		challenge := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
		s.write(challenge[:])
		want := vncResponse(challenge, password)
		if got := s.read(16); !bytes.Equal(got, want[:]) {
			t.Fatal("the existing VNC password response did not match")
		}
		s.write(u32(0))
		s.finishTightInit(nil, nil, nil)
		s.finish()
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.SecurityMode != "Tight" || client.Authentication != "vnc-password" {
		t.Fatalf("mode = %q, authentication = %q", client.SecurityMode, client.Authentication)
	}
	if asked != 1 || client.Security != 2 {
		t.Fatalf("password prompted %d times, security = %d", asked, client.Security)
	}
}

func TestTightDoesNotReplacePasswordAuthenticationWithNone(t *testing.T) {
	client, err := connect(t, Config{Password: "test-vnc"}, func(s *server) {
		startTight(s, 2)
		s.write(u32(0, 1), []byte("\x00\x00\x00\x01STDVNOAUTH__"))
	})
	if client != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("expected unsupported Tight authentication, got %v", err)
	}
}

func TestTightRequiresAuthOnlyConsent(t *testing.T) {
	for _, mode := range []byte{6, 130} {
		_, err := Connect(discardConn{reader: bytes.NewReader(append([]byte("RFB 003.008\n"), 4, 16, 1, 2, mode))}, Config{})
		var unsupported *UnsupportedSecurityError
		if !errors.As(err, &unsupported) || !unsupported.AuthenticationOnly {
			t.Fatalf("type %d with Tight: %v", mode, err)
		}
	}
}

func TestTightLeavesEncryptedSecuritySelectionFirst(t *testing.T) {
	_, _ = connect(t, Config{Timeout: time.Second}, func(s *server) {
		defer s.finish()
		s.write([]byte("RFB 003.008\n"))
		s.read(12)
		s.write([]byte{4, 16, 2, 1, 5})
		if got := s.read(1)[0]; got != 5 {
			t.Fatalf("security = %d, want existing authenticated encryption", got)
		}
	})
}

func TestTightContinuousUpdatesNegotiatesThroughMessageCapabilities(t *testing.T) {
	client, err := connect(t, Config{Encodings: []int32{EncodingRaw}}, func(s *server) {
		startTight(s, 1)
		s.write(u32(0, 0, 0))
		s.finishTightInit(
			[][]byte{append(u32(int(messageContinuousUpdates)), "TGHTCUS_EOCU"...)},
			[][]byte{append(u32(int(messageContinuousUpdates)), "TGHTCUC_ENCU"...)},
			nil,
		)
		if incremental, _, _ := s.readRequest(); incremental {
			t.Fatal("the initial request must ask for the whole framebuffer")
		}
		s.write(update())
		s.readContinuous(true, 0, 0, 8, 8)
		s.finish()
	})
	if err != nil {
		t.Fatal(err)
	}
	wait(t, run(client, &canvas{}))
}
