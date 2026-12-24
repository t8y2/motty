package spice

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/spice/spicetest"
)

func dialTCP(ctx context.Context, network, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

func openTest(t *testing.T, cfg spicetest.Config, opts desktop.Options) (*Session, *spicetest.Server) {
	t.Helper()
	server, err := spicetest.Start(cfg)
	if err != nil {
		t.Fatalf("start fake server: %v", err)
	}
	t.Cleanup(server.Close)
	if opts.Clipboard == false {
		opts.Clipboard = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Open(ctx, dialTCP, server.Addr(), opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session, server
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func nextChannelMessage(t *testing.T, ch *spicetest.Channel) spicetest.Message {
	t.Helper()
	select {
	case msg := <-ch.Messages():
		return msg
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for a message on channel %s", ch)
		return spicetest.Message{}
	}
}

func TestSessionDisplayInputResizeClipboard(t *testing.T) {
	for _, mini := range []bool{false, true} {
		name := "full-header"
		if mini {
			name = "mini-header"
		}
		t.Run(name, func(t *testing.T) {
			testSessionDisplayInputResizeClipboard(t, mini)
		})
	}
}

func testSessionDisplayInputResizeClipboard(t *testing.T, mini bool) {
	const width, height = 16, 8
	const fill = 0x00123456
	session, server := openTest(t, spicetest.Config{
		MiniHeader: mini, AuthSelection: true, Agent: true, Cursor: true,
		DisplayWidth: width, DisplayHeight: height, Fill: fill,
	}, desktop.Options{})

	info := session.Info()
	if info.Protocol != "SPICE" || info.Name != "fake-spice" || info.Encrypted {
		t.Fatalf("Info = %+v, want SPICE/fake-spice/plain", info)
	}

	var pix []byte
	var w, h int
	// Surface creation publishes the dimensions before the separate DRAW_FILL.
	waitFor(t, "first display fill", func() bool {
		pix, w, h = session.Snapshot(nil)
		return w == width && h == height && len(pix) >= 4 && binary.LittleEndian.Uint32(pix) == fill
	})
	if len(pix) != width*height*4 {
		t.Fatalf("snapshot length %d, want %d", len(pix), width*height*4)
	}
	for i := 0; i < width*height; i++ {
		if got := binary.LittleEndian.Uint32(pix[i*4:]); got != fill {
			t.Fatalf("pixel %d = %#x, want %#x", i, got, fill)
		}
	}

	presenter := &recordingPresenter{}
	waitFor(t, "Present", func() bool { return session.Present(presenter) })
	if !presenter.resized || presenter.width != width || presenter.height != height || presenter.updates == 0 {
		t.Fatalf("presenter %+v, want resize %dx%d with updates", presenter, width, height)
	}
	if session.Present(presenter) {
		t.Fatal("Present reported a change with no new update")
	}

	inputs, err := server.WaitChannel(3, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.SendPointer(10, 5, desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	motion := nextChannelMessage(t, inputs)
	if motion.Type != 111 || len(motion.Data) != 10 {
		t.Fatalf("motion message type=%d len=%d", motion.Type, len(motion.Data))
	}
	dx := int32(binary.LittleEndian.Uint32(motion.Data[0:4]))
	dy := int32(binary.LittleEndian.Uint32(motion.Data[4:8]))
	if dx != 10 || dy != 5 || binary.LittleEndian.Uint16(motion.Data[8:10]) != 0 {
		t.Fatalf("motion dx=%d dy=%d buttons=%#x", dx, dy, binary.LittleEndian.Uint16(motion.Data[8:10]))
	}
	press := nextChannelMessage(t, inputs)
	if press.Type != 113 || len(press.Data) != 3 || press.Data[0] != 1 || binary.LittleEndian.Uint16(press.Data[1:3]) != 1 {
		t.Fatalf("press = %+v", press)
	}
	if err := session.SendPointer(10, 5, 0); err != nil {
		t.Fatal(err)
	}
	release := nextChannelMessage(t, inputs)
	if release.Type != 114 || len(release.Data) != 3 || release.Data[0] != 1 || binary.LittleEndian.Uint16(release.Data[1:3]) != 0 {
		t.Fatalf("release = %+v", release)
	}

	if err := session.SendWheel(10, 5, desktop.Wheel{Y: -1}, 0); err != nil {
		t.Fatal(err)
	}
	wheelPress := nextChannelMessage(t, inputs)
	wheelRelease := nextChannelMessage(t, inputs)
	if wheelPress.Type != 113 || wheelPress.Data[0] != 4 || binary.LittleEndian.Uint16(wheelPress.Data[1:3]) != 8 {
		t.Fatalf("wheel press = %+v", wheelPress)
	}
	if wheelRelease.Type != 114 || wheelRelease.Data[0] != 4 || binary.LittleEndian.Uint16(wheelRelease.Data[1:3]) != 0 {
		t.Fatalf("wheel release = %+v", wheelRelease)
	}

	if err := session.SendKey(desktop.KeyEvent{Key: desktop.KeyEnter, Down: true}); err != nil {
		t.Fatal(err)
	}
	if err := session.SendKey(desktop.KeyEvent{Key: desktop.KeyEnter, Down: false}); err != nil {
		t.Fatal(err)
	}
	keyDown := nextChannelMessage(t, inputs)
	keyUp := nextChannelMessage(t, inputs)
	if keyDown.Type != 101 || binary.LittleEndian.Uint32(keyDown.Data) != 0x1c {
		t.Fatalf("key down = %+v", keyDown)
	}
	if keyUp.Type != 102 || binary.LittleEndian.Uint32(keyUp.Data) != 0x9c {
		t.Fatalf("key up = %+v", keyUp)
	}

	if err := session.SendText("A"); err != nil {
		t.Fatal(err)
	}
	// Shift down, A down, A up, Shift up.
	wantCodes := []struct {
		typ  uint16
		code uint32
	}{{101, 0x2a}, {101, 0x1e}, {102, 0x9e}, {102, 0xaa}}
	for _, want := range wantCodes {
		msg := nextChannelMessage(t, inputs)
		if msg.Type != want.typ || binary.LittleEndian.Uint32(msg.Data) != want.code {
			t.Fatalf("SendText message = type %d code %#x, want type %d code %#x", msg.Type, binary.LittleEndian.Uint32(msg.Data), want.typ, want.code)
		}
	}
	if err := session.SendText("中文"); !errors.Is(err, ErrUnsupportedCharacter) {
		t.Fatalf("SendText(中文) = %v, want ErrUnsupportedCharacter", err)
	}
	select {
	case msg := <-inputs.Messages():
		t.Fatalf("unsupported SendText sent %+v", msg)
	case <-time.After(30 * time.Millisecond):
	}

	// Guest agent: the client announces its capabilities when the agent starts.
	main, err := server.WaitChannel(1, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = main
	var announce spicetest.AgentMessage
	waitFor(t, "agent announce caps from client", func() bool {
		select {
		case announce = <-server.AgentMessages():
			return announce.Type == 6
		default:
			return false
		}
	})
	if len(announce.Data) < 8 {
		t.Fatalf("announce caps payload too short: %d", len(announce.Data))
	}
	caps := binary.LittleEndian.Uint32(announce.Data[4:8])
	for _, bit := range []int{1, 2, 5, 6, 12} {
		if caps&(1<<bit) == 0 {
			t.Fatalf("client caps %#x lack bit %d", caps, bit)
		}
	}
	capsWord := uint32(0)
	for _, bit := range []int{1, 2, 5, 6, 12} {
		capsWord |= 1 << bit
	}
	var agentCaps [8]byte
	binary.LittleEndian.PutUint32(agentCaps[4:8], capsWord)
	if err := server.SendAgent(6, agentCaps[:]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "CanResize", session.CanResize)
	if err := session.Resize(800, 600, 1); err != nil {
		t.Fatal(err)
	}
	var monitor spicetest.AgentMessage
	waitFor(t, "monitors config from client", func() bool {
		select {
		case monitor = <-server.AgentMessages():
			return monitor.Type == 2
		default:
			return false
		}
	})
	if len(monitor.Data) != 28 {
		t.Fatalf("monitor payload length = %d, want 28", len(monitor.Data))
	}
	if binary.LittleEndian.Uint32(monitor.Data[0:4]) != 1 ||
		binary.LittleEndian.Uint32(monitor.Data[4:8]) != 1 ||
		binary.LittleEndian.Uint32(monitor.Data[8:12]) != 600 ||
		binary.LittleEndian.Uint32(monitor.Data[12:16]) != 800 ||
		binary.LittleEndian.Uint32(monitor.Data[16:20]) != 32 {
		t.Fatalf("monitor payload = %x", monitor.Data)
	}

	// Remote clipboard: agent offers text by grab, client requests it, agent sends it.
	grab := make([]byte, 8)
	grab[0] = 0
	binary.LittleEndian.PutUint32(grab[4:8], 1)
	if err := server.SendAgent(7, grab); err != nil {
		t.Fatal(err)
	}
	var req spicetest.AgentMessage
	waitFor(t, "clipboard request from client", func() bool {
		select {
		case req = <-server.AgentMessages():
			return req.Type == 8
		default:
			return false
		}
	})
	if len(req.Data) != 8 || req.Data[0] != 0 || binary.LittleEndian.Uint32(req.Data[4:8]) != 1 {
		t.Fatalf("clipboard request = %x", req.Data)
	}
	data := make([]byte, 8+len("remote text"))
	data[0] = 0
	binary.LittleEndian.PutUint32(data[4:8], 1)
	copy(data[8:], "remote text")
	if err := server.SendAgent(4, data); err != nil {
		t.Fatal(err)
	}
	var text string
	waitFor(t, "remote clipboard", func() bool {
		var ok bool
		text, ok = session.RemoteClipboard()
		return ok
	})
	if text != "remote text" {
		t.Fatalf("remote clipboard = %q", text)
	}

	// Local clipboard: SetClipboard sends a grab, the agent asks, client sends data.
	if err := session.SetClipboard("local text"); err != nil {
		t.Fatal(err)
	}
	var localGrab spicetest.AgentMessage
	waitFor(t, "local clipboard grab", func() bool {
		select {
		case localGrab = <-server.AgentMessages():
			return localGrab.Type == 7
		default:
			return false
		}
	})
	if len(localGrab.Data) != 8 || localGrab.Data[0] != 0 || binary.LittleEndian.Uint32(localGrab.Data[4:8]) != 1 {
		t.Fatalf("local grab = %x", localGrab.Data)
	}
	reqPayload := make([]byte, 8)
	reqPayload[0] = 0
	binary.LittleEndian.PutUint32(reqPayload[4:8], 1)
	if err := server.SendAgent(8, reqPayload); err != nil {
		t.Fatal(err)
	}
	var localData spicetest.AgentMessage
	waitFor(t, "local clipboard data", func() bool {
		select {
		case localData = <-server.AgentMessages():
			return localData.Type == 4
		default:
			return false
		}
	})
	if len(localData.Data) != 8+len("local text") || localData.Data[0] != 0 ||
		binary.LittleEndian.Uint32(localData.Data[4:8]) != 1 || string(localData.Data[8:]) != "local text" {
		t.Fatalf("local clipboard data = %x", localData.Data)
	}

	// Cursor: the cursor channel advertises a 2x1 alpha cursor.
	cursorCh, err := server.WaitChannel(4, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cursorPixels := []byte{0x10, 0x20, 0x30, 0xff, 0x40, 0x50, 0x60, 0x80}
	if err := cursorCh.SendCursorSet(3, 4, 2, 1, 1, 0, cursorPixels); err != nil {
		t.Fatal(err)
	}
	var shape desktop.PointerShape
	var kind desktop.PointerKind
	waitFor(t, "cursor shape", func() bool {
		kind, shape, _ = session.PointerShape()
		return kind == desktop.PointerBitmap
	})
	if shape.Width != 2 || shape.Height != 1 || shape.HotX != 1 || shape.HotY != 0 {
		t.Fatalf("cursor shape = %+v", shape)
	}
	if len(shape.BGRA) != len(cursorPixels) {
		t.Fatalf("cursor BGRA length = %d, want %d", len(shape.BGRA), len(cursorPixels))
	}
	for i := range cursorPixels {
		if shape.BGRA[i] != cursorPixels[i] {
			t.Fatalf("cursor BGRA[%d] = %#x, want %#x", i, shape.BGRA[i], cursorPixels[i])
		}
	}

	// Pointer in client mouse mode sends absolute positions and button presses.
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done not closed after Close")
	}
}

type recordingPresenter struct {
	resized bool
	width   int
	height  int
	updates int
}

func (p *recordingPresenter) Resize(width, height int) {
	p.resized, p.width, p.height = true, width, height
}

func (p *recordingPresenter) Update(int, int, int, int, []byte, int) { p.updates++ }

func TestSessionClientMouseMode(t *testing.T) {
	session, server := openTest(t, spicetest.Config{MouseMode: 1, AcceptClientMode: true}, desktop.Options{})
	inputs, err := server.WaitChannel(3, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	main, err := server.WaitChannel(1, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The client asks for client mouse mode when the server offers it.
	waitFor(t, "mouse mode request", func() bool {
		for {
			select {
			case msg := <-main.Messages():
				if msg.Type == 105 && len(msg.Data) == 4 && binary.LittleEndian.Uint32(msg.Data) == 2 {
					return true
				}
			default:
				return false
			}
		}
	})
	waitFor(t, "client mouse mode", func() bool {
		return session.client.MouseMode() == 2
	})
	if err := session.SendPointer(7, 9, desktop.ButtonRight); err != nil {
		t.Fatal(err)
	}
	msg := nextChannelMessage(t, inputs)
	if msg.Type != 112 || len(msg.Data) != 11 {
		t.Fatalf("mouse position = type %d len %d", msg.Type, len(msg.Data))
	}
	if binary.LittleEndian.Uint32(msg.Data[0:4]) != 7 || binary.LittleEndian.Uint32(msg.Data[4:8]) != 9 {
		t.Fatalf("position = %d,%d", binary.LittleEndian.Uint32(msg.Data[0:4]), binary.LittleEndian.Uint32(msg.Data[4:8]))
	}
	press := nextChannelMessage(t, inputs)
	if press.Type != 113 || press.Data[0] != 3 || binary.LittleEndian.Uint16(press.Data[1:3]) != 4 {
		t.Fatalf("right press = %+v", press)
	}
}

func TestSessionPasswordFlow(t *testing.T) {
	server, err := spicetest.Start(spicetest.Config{Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Empty saved password asks once and succeeds with the right answer.
	asked := 0
	session, err := Open(ctx, dialTCP, server.Addr(), desktop.Options{
		AskPassword: func() (string, error) {
			asked++
			return "secret", nil
		},
	})
	if err != nil {
		t.Fatalf("Open with password: %v", err)
	}
	session.Close()
	if asked != 1 {
		t.Fatalf("AskPassword calls = %d, want 1", asked)
	}

	// Without AskPassword, an empty ticket fails with ErrAuthFailed.
	if _, err := Open(ctx, dialTCP, server.Addr(), desktop.Options{}); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Open without password = %v, want ErrAuthFailed", err)
	}

	// A wrong answer is asked once and then reported as auth failure.
	asked = 0
	if _, err := Open(ctx, dialTCP, server.Addr(), desktop.Options{
		AskPassword: func() (string, error) {
			asked++
			return "wrong", nil
		},
	}); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Open with wrong password = %v, want ErrAuthFailed", err)
	}
	if asked != 1 {
		t.Fatalf("AskPassword calls for a wrong answer = %d, want 1", asked)
	}
}

func selfSignedTLS(t *testing.T) (*tls.Config, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "spice.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"spice.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, der
}

func TestSessionTLSAndTLSRequired(t *testing.T) {
	tlsConfig, der := selfSignedTLS(t)
	server, err := spicetest.Start(spicetest.Config{TLSConfig: tlsConfig, Password: "pin"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var verified []byte
	session, err := Open(ctx, dialTCP, server.Addr(), desktop.Options{
		TLS: true, Password: "pin",
		VerifyCertificate: func(_ string, got []byte) error {
			verified = append([]byte(nil), got...)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Open TLS: %v", err)
	}
	defer session.Close()
	if !session.Info().Encrypted {
		t.Fatal("TLS session reports Encrypted false")
	}
	if string(verified) != string(der) {
		t.Fatal("VerifyCertificate did not receive the server certificate")
	}

	// A refused certificate stops the handshake before any SPICE bytes or password.
	certErr := errors.New("certificate refused")
	if _, err := Open(ctx, dialTCP, server.Addr(), desktop.Options{
		TLS: true, Password: "pin",
		VerifyCertificate: func(string, []byte) error { return certErr },
	}); !errors.Is(err, certErr) {
		t.Fatalf("Open with refused certificate = %v, want %v", err, certErr)
	}

	// A plain link to a TLS-only port reports ErrNeedTLS.
	plain, err := spicetest.Start(spicetest.Config{RequireTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if _, err := Open(ctx, dialTCP, plain.Addr(), desktop.Options{}); !errors.Is(err, ErrNeedTLS) {
		t.Fatalf("Open plain to TLS-only port = %v, want ErrNeedTLS", err)
	}
}
