package vnc

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/rfb"
)

// openApple is open for a macOS Screen Sharing (RFB 003.889) server. It
// returns the prelude the client sent after SetEncodings, if clipboard
// sharing was on from the start.
func openApple(t *testing.T, opts desktop.Options) (*Session, net.Conn, []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	clientSide, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	serverSide, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clientSide.Close(); serverSide.Close() })
	prelude := make(chan []byte, 1)
	go func() {
		serverSide.Write([]byte("RFB 003.889\n"))
		io.ReadFull(serverSide, make([]byte, 12))
		serverSide.Write([]byte{1, 1})
		io.ReadFull(serverSide, make([]byte, 1))
		serverSide.Write([]byte{0, 0, 0, 0})
		io.ReadFull(serverSide, make([]byte, 1))
		init := []byte{0, 4, 0, 2}
		init = append(init, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 4)
		serverSide.Write(append(init, "demo"...))
		io.ReadFull(serverSide, make([]byte, 20+4+4*len(rfb.DefaultEncodings)))
		if !opts.Clipboard {
			prelude <- nil
			return
		}
		data := make([]byte, 78)
		io.ReadFull(serverSide, data)
		prelude <- data
	}()
	session, err := Open(context.Background(), func(context.Context, string, string) (net.Conn, error) { return clientSide, nil }, "x:5900", opts)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case data := <-prelude:
		return session, serverSide, data
	case <-time.After(5 * time.Second):
		t.Fatal("the Apple prelude did not arrive")
		return nil, nil, nil
	}
}

func appleStatus(t *testing.T) []byte {
	t.Helper()
	message := make([]byte, 8)
	message[0] = 0x14
	binary.BigEndian.PutUint16(message[2:], 4)
	binary.BigEndian.PutUint16(message[4:], 1)
	binary.BigEndian.PutUint16(message[6:], 2)
	return message
}

func appleClipboardSend(t *testing.T, id uint32, text string, otherItems ...[]byte) []byte {
	t.Helper()
	uti := []byte("public.utf8-plain-text")
	archive := binary.BigEndian.AppendUint32(nil, 1)
	archive = binary.BigEndian.AppendUint32(archive, uint32(len(uti)))
	archive = append(archive, uti...)
	archive = binary.BigEndian.AppendUint32(archive, 0)
	archive = binary.BigEndian.AppendUint32(archive, 0)
	archive = binary.BigEndian.AppendUint32(archive, uint32(len(text)))
	archive = append(archive, text...)
	for _, item := range otherItems {
		archive = append(archive, item...)
	}
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	message := make([]byte, 16)
	message[0] = 0x1f
	binary.BigEndian.PutUint32(message[4:], id)
	binary.BigEndian.PutUint32(message[8:], uint32(len(archive)))
	binary.BigEndian.PutUint32(message[12:], uint32(compressed.Len()))
	return append(message, compressed.Bytes()...)
}

func readServer(t *testing.T, conn net.Conn, n int) []byte {
	t.Helper()
	data := make([]byte, n)
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, data); err != nil {
		t.Fatal(err)
	}
	return data
}

func readFetch(t *testing.T, conn net.Conn) uint32 {
	t.Helper()
	fetch := readServer(t, conn, 8)
	if fetch[0] != 0x0b || !bytes.Equal(fetch[1:4], []byte{0, 0, 0}) {
		t.Fatalf("client sent %x, want a ClipboardFetch", fetch)
	}
	return binary.BigEndian.Uint32(fetch[4:])
}

func waitRemoteClipboard(t *testing.T, session *Session, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if text, ok := session.RemoteClipboard(); ok {
			if text != want {
				t.Fatalf("remote clipboard = %q, want %q", text, want)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no remote clipboard")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAppleClipboardSessionUsesScreenSharingProtocol(t *testing.T) {
	session, server, prelude := openApple(t, desktop.Options{Clipboard: true})
	defer session.Close()
	if len(prelude) != 78 || prelude[0] != 0x21 || prelude[70] != 0x15 || prelude[73] != 1 {
		t.Fatalf("prelude = %x, want ViewerInfo, SetMode and AutoPasteboard start", prelude)
	}
	readServer(t, server, 10) // first update request

	server.Write(appleStatus(t))
	id := readFetch(t, server)
	// A packed scrap can contain multiple items. An item without usable
	// text still has to be consumed before the clipboard reply is delivered.
	imageItem := []byte{
		0, 0, 0, 1, // one flavor
		0, 0, 0, 10, 'p', 'u', 'b', 'l', 'i', 'c', '.', 'p', 'n', 'g',
		0, 0, 0, 0, // flags
		0, 0, 0, 0, // tags
		0, 0, 0, 1, 0x89, // image data
	}
	server.Write(appleClipboardSend(t, id, "来自 Mac", imageItem))
	waitRemoteClipboard(t, session, "来自 Mac")

	if err := session.SetClipboard("to Mac"); err != nil {
		t.Fatal(err)
	}
	header := readServer(t, server, 16)
	if header[0] != 0x1f {
		t.Fatalf("client sent %x, want ClipboardSend", header[:1])
	}
	readServer(t, server, int(binary.BigEndian.Uint32(header[12:16])))

	session.SetClipboardSharing(false)
	if stop := readServer(t, server, 8); !bytes.Equal(stop, []byte{0x15, 0, 0, 2, 0, 0, 0, 0}) {
		t.Fatalf("stop = %x, want AutoPasteboard stop", stop)
	}

	// Keeping the local clipboard on resume must not pull the old one.
	desktop.SetClipboardSharing(session, true, true)
	if start := readServer(t, server, 8); !bytes.Equal(start, []byte{0x15, 0, 0, 1, 0, 0, 0, 0}) {
		t.Fatalf("resume = %x, want AutoPasteboard start", start)
	}
	baseline := readFetch(t, server)
	server.Write(appleClipboardSend(t, baseline, "old"))
	server.Write(appleStatus(t))
	compare := readFetch(t, server)
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("resume delivered the baseline clipboard")
	}
	server.Write(appleClipboardSend(t, compare, "old"))
	server.Write(appleStatus(t))
	deliver := readFetch(t, server)
	if _, ok := session.RemoteClipboard(); ok {
		t.Fatal("a copy from while sharing was off was delivered")
	}
	server.Write(appleClipboardSend(t, deliver, "new"))
	waitRemoteClipboard(t, session, "new")
}

func TestAppleClipboardSessionStartsWhenSharingEnabled(t *testing.T) {
	session, server, prelude := openApple(t, desktop.Options{})
	defer session.Close()
	if prelude != nil {
		t.Fatalf("unexpected prelude while sharing is off: %x", prelude)
	}
	readServer(t, server, 10) // first update request
	session.SetClipboardSharing(true)
	start := readServer(t, server, 78+8)
	if start[0] != 0x21 || start[70] != 0x15 || start[73] != 1 {
		t.Fatalf("start messages = %x, want the prelude", start)
	}
	id := binary.BigEndian.Uint32(start[len(start)-4:])
	server.Write(appleClipboardSend(t, id, "current"))
	waitRemoteClipboard(t, session, "current")
	if err := session.SetClipboard("reply"); err != nil {
		t.Fatal(err)
	}
	header := readServer(t, server, 16)
	if header[0] != 0x1f {
		t.Fatalf("client sent %x, want ClipboardSend after enabling sharing", header[:1])
	}
	readServer(t, server, int(binary.BigEndian.Uint32(header[12:16])))
}
