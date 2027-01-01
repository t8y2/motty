package rfb

import (
	"bufio"
	"bytes"
	"crypto/rsa"
	"errors"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

// nullSink accepts everything and checks that no call lies outside the picture:
// a decoder that writes outside the desktop would corrupt a real sink.
type nullSink struct {
	t             testing.TB
	width, height int
}

func (s *nullSink) inside(x, y, width, height int) {
	if x < 0 || y < 0 || width < 0 || height < 0 || x+width > s.width || y+height > s.height {
		s.t.Fatalf("drew %dx%d at %d,%d outside the %dx%d desktop", width, height, x, y, s.width, s.height)
	}
}
func (s *nullSink) Resize(width, height int) { s.width, s.height = width, height }
func (s *nullSink) Update(x, y, width, height int, pix []byte, stride int) {
	s.inside(x, y, width, height)
	if height > 0 && len(pix) < (height-1)*stride+width*4 {
		s.t.Fatalf("a %dx%d update with %d bytes at stride %d", width, height, len(pix), stride)
	}
}
func (s *nullSink) Copy(x, y, width, height, fromX, fromY int) {
	s.inside(x, y, width, height)
	s.inside(fromX, fromY, width, height)
}
func (s *nullSink) Fill(x, y, width, height int, _, _, _ byte) { s.inside(x, y, width, height) }
func (s *nullSink) Bell()                                      {}
func (s *nullSink) ServerText(string)                          {}
func (s *nullSink) Flush()                                     {}
func (s *nullSink) Cursor(int, int, int, int, []byte)          {}
func (s *nullSink) Screens(screens []Screen) {
	for _, screen := range screens {
		if screen.Width <= 0 || screen.Height <= 0 {
			s.t.Fatalf("a %dx%d screen", screen.Width, screen.Height)
		}
		s.inside(screen.X, screen.Y, screen.Width, screen.Height)
	}
}
func (s *nullSink) DisplayInfo(info DisplayInfo) {
	for _, display := range info.Displays {
		if display.Width <= 0 || display.Height <= 0 {
			s.t.Fatalf("a %dx%d display", display.Width, display.Height)
		}
	}
}

type discardConn struct{ reader *bytes.Reader }

func (discardConn) Write(p []byte) (int, error)      { return len(p), nil }
func (discardConn) Close() error                     { return nil }
func (discardConn) SetDeadline(t time.Time) error    { return nil }
func (discardConn) LocalAddr() net.Addr              { return nil }
func (discardConn) RemoteAddr() net.Addr             { return nil }
func (discardConn) SetReadDeadline(time.Time) error  { return nil }
func (discardConn) SetWriteDeadline(time.Time) error { return nil }

func (conn discardConn) Read(p []byte) (int, error) {
	if conn.reader == nil {
		return 0, io.EOF
	}
	return conn.reader.Read(p)
}

func clientOver(data []byte, width, height int) *Client {
	return &Client{conn: discardConn{}, r: bufio.NewReader(bytes.NewReader(data)), width: width, height: height, active: true}
}

// FuzzMessages feeds arbitrary server bytes to the message loop of a connected
// client. Whatever they are, it must end (with an error) without panicking,
// without drawing outside the desktop and without holding more than the limits.
func FuzzMessages(f *testing.F) {
	stream := newZRLEStream()
	f.Add(update(rect(0, 0, 4, 4, EncodingRaw, pixels(16, 1, 2, 3)...)))
	f.Add(update(rect(1, 1, 4, 4, EncodingCopyRect, u16(0, 0)...)))
	f.Add(update(rect(0, 0, 8, 8, EncodingRRE, append(append(u32(1), pixels(2, 1, 2, 3)...), u16(1, 1, 2, 2)...)...)))
	f.Add(update(rect(0, 0, 20, 20, EncodingHextile, append([]byte{hextileBackground | hextileSubrects, 1, 2, 3, 0, 1}, 0x11, 0x22)...)))
	f.Add(update(stream.rect(0, 0, 8, 8, append([]byte{1}, cpixel(1, 2, 3)...))))
	f.Add(update(rect(0, 0, 8, 8, encodingDesktopSize)))
	f.Add([]byte{3, 0, 0, 0, 0, 0, 0, 2, 'h', 'i', 2, 1, 0, 0, 0, 0})
	f.Add(serverClipboard(allCaps, u32(20<<20)))
	f.Add(serverClipboard(clipProvide|clipUTF8, textProvide(f, "a\r\nb\x00")))
	f.Add(serverClipboard(clipNotify|clipUTF8, nil))
	f.Add(serverClipboard(clipPeek, nil))
	f.Add(append([]byte{0, 0xfc, 0, 2, 0, 0, 0, 0, 3}, "中"...))
	f.Add(appleStatus(1, 2))
	f.Add(appleTestClipboardSend(f, 1, appleTestTextArchive("seed")))
	// The first byte picks the pixel format; a seed above is read as 32-bit
	// when it starts with 0, so the smaller formats get their own.
	for _, format := range []PixelFormat{Pixel16, Pixel8} {
		size := format.size()
		f.Add(append([]byte{byte(format)}, update(rect(0, 0, 4, 4, EncodingRaw, make([]byte, 16*size)...))...))
		f.Add(append([]byte{byte(format)}, update(rect(0, 0, 8, 8, EncodingRRE, append(append(u32(1), make([]byte, size)...), append(make([]byte, size), u16(1, 1, 2, 2)...)...)...))...))
		f.Add(append([]byte{byte(format)}, update(rect(0, 0, 20, 20, EncodingHextile, append([]byte{hextileRaw}, make([]byte, 16*16*size)...)...))...))
		f.Add(append([]byte{byte(format)}, update(newZRLEStream().rect(0, 0, 8, 8, append([]byte{1}, make([]byte, size)...)))...))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		format := PixelFormat(0)
		if len(data) > 0 {
			format, data = PixelFormat(data[0]%3), data[1:]
		}
		client := clientOver(data, 40, 30)
		client.format = format
		client.Apple = true
		client.tightClipboardReceive = true
		sink := &nullSink{t: t, width: 40, height: 30}
		for range 64 {
			kind, err := client.r.ReadByte()
			if err != nil {
				return
			}
			switch kind {
			case 0:
				err = client.update(sink)
			case 3:
				err = client.cutText(sink)
			case 0xfc:
				err = client.tightCutText(sink, kind)
			case messageAppleMiscStatus:
				err = client.appleMiscStatus()
			case messageAppleClipboardSend:
				err = client.appleClipboardMessage(sink)
			default:
				return
			}
			if err != nil {
				return
			}
			sink.width, sink.height = client.width, client.height
		}
	})
}

// FuzzZRLETiles wraps arbitrary tile data in a valid zlib stream, which is what
// a hostile server would send, and decodes it.
func FuzzZRLETiles(f *testing.F) {
	f.Add([]byte{1, 1, 2, 3})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{130, 1, 2, 3, 4, 5, 6, 0x80, 255, 255, 1, 0x80, 3})
	f.Add([]byte{5, 1, 1, 1, 2, 2, 2, 3, 3, 3, 4, 4, 4, 5, 5, 5, 0x12, 0x34})
	f.Fuzz(func(t *testing.T, tiles []byte) {
		stream := newZRLEStream()
		client := clientOver(append(stream.rect(0, 0, 70, 70, tiles)[12:], stream.rect(0, 0, 4, 4, tiles)[12:]...), 70, 70)
		sink := &nullSink{t: t, width: 70, height: 70}
		for range 2 {
			if err := client.decodeZRLE(sink, 0, 0, 70, 70); err != nil {
				return
			}
		}
	})
}

// FuzzHandshake feeds arbitrary bytes to the handshake.
func FuzzHandshake(f *testing.F) {
	tight := append([]byte("RFB 003.008\n\x02\x01\x10"), u32(0, 0, 0)...)
	tight = append(tight, serverInit(10, 10, "TightVNC")...)
	tight = append(tight, u16(1, 2, 0, 0)...)
	tight = append(tight, "\xfc\x00\x02\x00TGHTUTF8CUTS\xfc\x00\x02\x00TGHTUTF8CUTC\xfc\x00\x02\x01TGHTUTF8CUTE"...)
	f.Add(tight, false)
	const banner = "RFB 003.008\n"
	f.Add([]byte(banner+"\x01\x01\x00\x00\x00\x00\x00\x0a\x00\x0a\x20\x18\x00\x01\x00\xff\x00\xff\x00\xff\x10\x08\x00\x00\x00\x00\x00\x00\x00\x01x"), false)
	f.Add([]byte("RFB 003.003\n\x00\x00\x00\x02"+string(make([]byte, 16))+"\x00\x00\x00\x00"), false)

	// VeNCrypt 0.2 acknowledges the version before listing its TLS subtypes.
	veNCrypt := append([]byte(banner), 1, 19, 0, 2, 0, 3)
	veNCrypt = append(veNCrypt, u32(int(vencryptX509None), int(vencryptX509Vnc), int(vencryptX509Plain))...)
	f.Add(veNCrypt, false)

	// This deterministic parser fixture does not need a private key.
	modulus := new(big.Int).SetBit(big.NewInt(3), 1023, 1)
	key := ra2PublicKeyWire(&rsa.PublicKey{N: modulus, E: 65537})
	for _, mode := range []byte{129, 6, 130} {
		seed := append([]byte(banner), 1, mode)
		seed = append(seed, key...)
		f.Add(seed, false)
		if mode == 6 || mode == 130 {
			f.Add(seed, true)
		}
	}

	// Reach RSA key parsing without generating a fresh client key per input.
	untrustedKey := errors.New("fuzz: untrusted RSA-AES key")
	f.Fuzz(func(t *testing.T, data []byte, allowUnencrypted bool) {
		// A finite input stream can return EOF while still accepting client writes.
		conn := discardConn{reader: bytes.NewReader(data)}
		_, _ = Connect(conn, Config{
			Password: "x", ServerName: "fuzz.example.test", AllowUnencrypted: allowUnencrypted,
			VerifyServerKey: func([]byte) error { return untrustedKey },
		})
	})
}
