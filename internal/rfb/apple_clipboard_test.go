package rfb

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"net"
	"testing"
	"time"
)

// applePrelude is what a viewer sends a macOS Screen Sharing server after
// ServerInit: the 66-byte ViewerInfo Screen Sharing sends (protocol version 1,
// app id 2, version strings, command bitmap), SetMode control, and
// AutoPasteboard start.
func applePrelude(t *testing.T) []byte {
	t.Helper()
	viewerInfo, err := hex.DecodeString("2100003e0001000000020000000600000001000000000000001a0000000600000002b0000c0390000000000040000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	prelude := append(viewerInfo, 0x0a, 0, 0, 1)
	return append(prelude, 0x15, 0, 0, 1, 0, 0, 0, 0)
}

func connectApple(t *testing.T, config Config, wrap func(net.Conn) net.Conn, readPrelude bool) (*Client, *server, []byte) {
	t.Helper()
	if wrap == nil {
		wrap = func(conn net.Conn) net.Conn { return conn }
	}
	clientSide, serverSide := pair(t)
	s := &server{t: t, conn: serverSide}
	prelude := make(chan []byte, 1)
	go func() {
		s.handshake("889", 1, "", 20, 10)
		if readPrelude {
			prelude <- s.read(78)
			return
		}
		prelude <- nil
	}()
	client, err := Connect(wrap(clientSide), config)
	if err != nil {
		t.Fatal(err)
	}
	return client, s, <-prelude
}

// appleStatus is a MiscStatus (0x14) of a pasteboard state kind and command.
func appleStatus(kind, command uint16) []byte {
	message := make([]byte, 8)
	message[0] = messageAppleMiscStatus
	binary.BigEndian.PutUint16(message[2:], 4)
	binary.BigEndian.PutUint16(message[4:], kind)
	binary.BigEndian.PutUint16(message[6:], command)
	return message
}

func appleTestBlock(uti string, tags [][2]string, data []byte) []byte {
	block := binary.BigEndian.AppendUint32(nil, uint32(len(uti)))
	block = append(block, uti...)
	block = binary.BigEndian.AppendUint32(block, 0) // flags
	block = binary.BigEndian.AppendUint32(block, uint32(len(tags)))
	for _, tag := range tags {
		block = binary.BigEndian.AppendUint32(block, uint32(len(tag[0])))
		block = append(block, tag[0]...)
		block = binary.BigEndian.AppendUint32(block, uint32(len(tag[1])))
		block = append(block, tag[1]...)
	}
	block = binary.BigEndian.AppendUint32(block, uint32(len(data)))
	return append(block, data...)
}

func appleTestArchive(blocks ...[]byte) []byte {
	archive := binary.BigEndian.AppendUint32(nil, uint32(len(blocks)))
	for _, block := range blocks {
		archive = append(archive, block...)
	}
	return archive
}

func appleTestTextArchive(text string) []byte {
	if text == "" {
		return appleTestArchive()
	}
	return appleTestArchive(appleTestBlock("public.utf8-plain-text", nil, []byte(text)))
}

func appleTestCompress(t testing.TB, archive []byte) []byte {
	t.Helper()
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func appleTestClipboardSend(t testing.TB, id uint32, archive []byte) []byte {
	t.Helper()
	compressed := appleTestCompress(t, archive)
	message := make([]byte, 16)
	message[0] = messageAppleClipboardSend
	binary.BigEndian.PutUint32(message[4:], id)
	binary.BigEndian.PutUint32(message[8:], uint32(len(archive)))
	binary.BigEndian.PutUint32(message[12:], uint32(len(compressed)))
	return append(message, compressed...)
}

func readAppleFetch(t *testing.T, s *server) uint32 {
	t.Helper()
	fetch := s.read(8)
	if fetch[0] != messageAppleClipboardFetch || !bytes.Equal(fetch[1:4], []byte{0, 0, 0}) {
		t.Fatalf("client sent %x, want a ClipboardFetch", fetch)
	}
	return binary.BigEndian.Uint32(fetch[4:])
}

func waitCanvasText(t *testing.T, sink *canvas, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		sink.mu.Lock()
		text := sink.text
		sink.mu.Unlock()
		if text == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("server text = %q, want %q", text, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func canvasText(sink *canvas) string {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return sink.text
}

func waitBell(t *testing.T, sink *canvas) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		sink.mu.Lock()
		bells := sink.bells
		sink.mu.Unlock()
		if bells > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the bell was not read")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAppleClipboardPreludeOnlyWhenRequested(t *testing.T) {
	t.Run("Apple server with clipboard on", func(t *testing.T) {
		client, s, prelude := connectApple(t, Config{Clipboard: true}, nil, true)
		if !bytes.Equal(prelude, applePrelude(t)) {
			t.Fatalf("prelude = %x, want %x", prelude, applePrelude(t))
		}
		if !client.Apple {
			t.Fatal("an RFB 003.889 server was not identified as Apple")
		}
		done := run(client, &canvas{})
		s.readRequest()
		s.finish()
		wait(t, done)
	})

	t.Run("Apple server with clipboard off", func(t *testing.T) {
		client, s, prelude := connectApple(t, Config{}, nil, false)
		if prelude != nil {
			t.Fatalf("unexpected prelude %x", prelude)
		}
		done := run(client, &canvas{})
		// A prelude would be read here instead of the update request.
		s.readRequest()
		s.finish()
		wait(t, done)
	})

	t.Run("non-Apple server with clipboard on", func(t *testing.T) {
		clientSide, serverSide := pair(t)
		s := &server{t: t, conn: serverSide}
		encodings := make(chan []int32, 1)
		go func() { encodings <- s.handshake("008", 1, "", 20, 10) }()
		client, err := Connect(clientSide, Config{Clipboard: true})
		if err != nil {
			t.Fatal(err)
		}
		<-encodings
		done := run(client, &canvas{})
		s.readRequest()
		s.finish()
		wait(t, done)
	})
}

// The Mac announces a change in MiscStatus; the client fetches the pasteboard
// and takes the UTF-8 text from the ClipboardSend, even when the bytes arrive
// one at a time. Heartbeats and other status commands trigger no fetch.
func TestAppleClipboardFetchesTextFromChange(t *testing.T) {
	for name, wrap := range map[string]func(net.Conn) net.Conn{
		"whole":  nil,
		"1 byte": func(conn net.Conn) net.Conn { return slowConn{conn} },
	} {
		t.Run(name, func(t *testing.T) {
			sink := &canvas{}
			client, s, prelude := connectApple(t, Config{Clipboard: true}, wrap, true)
			if !bytes.Equal(prelude, applePrelude(t)) {
				t.Fatal("wrong prelude")
			}
			done := run(client, sink)
			s.readRequest()

			// A heartbeat and the initial notification are ignored; the bell
			// after them proves both were read before the change is written.
			s.write(appleStatus(1, 4), appleStatus(1, 10), []byte{2})
			waitBell(t, sink)

			s.write(appleStatus(1, 2))
			id := readAppleFetch(t, s)
			if id == 0 {
				t.Fatal("ClipboardFetch id 0")
			}
			s.write(appleTestClipboardSend(t, id, appleTestTextArchive("你好 macOS\nline 2")))
			waitCanvasText(t, sink, "你好 macOS\nline 2")

			// A change of another kind is not a pasteboard change.
			s.write(appleStatus(2, 2), []byte{2})
			waitBell(t, sink)
			s.finish()
			wait(t, done)
		})
	}
}

// Text sent to the Mac is one public.utf8-plain-text item in a sync-flushed
// zlib archive inside ClipboardSend (0x1f); the Mac's echo of it is not
// delivered back as a copy made there.
func TestAppleClipboardSendCarriesUTF8AndIgnoresEcho(t *testing.T) {
	sink := &canvas{}
	client, s, _ := connectApple(t, Config{Clipboard: true}, nil, true)
	done := run(client, sink)
	s.readRequest()

	text := "来自客户端\nemoji 🚀"
	sent := make(chan error, 1)
	go func() { sent <- client.SendClipboard(text) }()
	header := s.read(16)
	if header[0] != messageAppleClipboardSend || !bytes.Equal(header[1:8], make([]byte, 7)) {
		t.Fatalf("ClipboardSend header = %x", header)
	}
	uncompressed := binary.BigEndian.Uint32(header[8:12])
	compressed := binary.BigEndian.Uint32(header[12:16])
	wire := s.read(int(compressed))
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(wire, []byte{0x00, 0x00, 0xff, 0xff}) {
		t.Fatalf("payload does not end with a sync flush: % x", wire[max(0, len(wire)-8):])
	}
	stream, err := zlib.NewReader(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	archive := make([]byte, uncompressed)
	if _, err := stream.Read(archive); err != nil {
		t.Fatal(err)
	}
	want := appleTestTextArchive(text)
	if !bytes.Equal(archive, want) {
		t.Fatalf("archive = %x, want %x", archive, want)
	}

	// The Mac echoes the change; fetching it returns the same text, which is
	// not a copy made on the Mac.
	s.write(appleStatus(1, 2))
	id := readAppleFetch(t, s)
	s.write(appleTestClipboardSend(t, id, appleTestTextArchive(text)))
	// A second change with new text is delivered.
	s.write(appleStatus(1, 2))
	id = readAppleFetch(t, s)
	if got := canvasText(sink); got != "" {
		t.Fatalf("the echo of our own copy delivered %q", got)
	}
	s.write(appleTestClipboardSend(t, id, appleTestTextArchive("copied on the Mac")))
	waitCanvasText(t, sink, "copied on the Mac")

	// Now the Mac copies the same text we originally sent. A different
	// intervening copy proves this is no longer an echo of our write.
	s.write(appleStatus(1, 2))
	id = readAppleFetch(t, s)
	s.write(appleTestClipboardSend(t, id, appleTestTextArchive(text)))
	waitCanvasText(t, sink, text)

	// An empty text clears the Mac's pasteboard with no archive items.
	go client.SendClipboard("")
	header = s.read(16)
	if header[0] != messageAppleClipboardSend {
		t.Fatalf("empty ClipboardSend header = %x", header)
	}
	compressed = binary.BigEndian.Uint32(header[12:16])
	wire = s.read(int(compressed))
	stream, err = zlib.NewReader(bytes.NewReader(wire))
	if err != nil {
		t.Fatal(err)
	}
	archive = make([]byte, binary.BigEndian.Uint32(header[8:12]))
	if _, err := stream.Read(archive); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(archive, u32(0)) {
		t.Fatalf("empty clipboard archive = %x, want no items", archive)
	}
	s.finish()
	wait(t, done)
}

// Turning sharing off stops AutoPasteboard. Resuming without fetching an old
// copy takes a baseline; a change that happened while sharing was off matches
// that baseline and is dropped, and the next copy is delivered.
func TestAppleClipboardClearAndResumeWithoutOldCopy(t *testing.T) {
	sink := &canvas{}
	client, s, _ := connectApple(t, Config{Clipboard: true}, nil, true)
	done := run(client, sink)
	s.readRequest()

	go client.ClearClipboard()
	stop := s.read(8)
	if !bytes.Equal(stop, []byte{0x15, 0, 0, 2, 0, 0, 0, 0}) {
		t.Fatalf("stop = %x, want AutoPasteboard stop", stop)
	}
	// While monitoring is off, a change announcement triggers nothing.
	s.write(appleStatus(1, 2), []byte{2})
	waitBell(t, sink)

	resumed := make(chan error, 1)
	go func() { resumed <- client.ResumeClipboard() }()
	start := s.read(8)
	if !bytes.Equal(start, []byte{0x15, 0, 0, 1, 0, 0, 0, 0}) {
		t.Fatalf("resume = %x, want AutoPasteboard start", start)
	}
	baselineID := readAppleFetch(t, s)
	if err := <-resumed; err != nil {
		t.Fatal(err)
	}
	s.write(appleTestClipboardSend(t, baselineID, appleTestTextArchive("old clipboard")))

	// The Mac announces the change that happened while sharing was off; the
	// fetch returns the baseline and is suppressed.
	s.write(appleStatus(1, 2))
	compareID := readAppleFetch(t, s)
	if compareID == baselineID {
		t.Fatal("the compare fetch reused the baseline request id")
	}
	if got := canvasText(sink); got != "" {
		t.Fatalf("baseline copy delivered %q", got)
	}
	s.write(appleTestClipboardSend(t, compareID, appleTestTextArchive("old clipboard")))

	// The next copy is new and is delivered.
	s.write(appleStatus(1, 2))
	deliverID := readAppleFetch(t, s)
	if got := canvasText(sink); got != "" {
		t.Fatalf("copy from while sharing was off delivered %q", got)
	}
	s.write(appleTestClipboardSend(t, deliverID, appleTestTextArchive("next copy")))
	waitCanvasText(t, sink, "next copy")
	s.finish()
	wait(t, done)
}

// A connection opened with sharing off sends no Apple prelude until sharing
// is turned on; requesting the clipboard then starts the exchange and fetches
// the current pasteboard.
func TestAppleClipboardStartsWhenRequested(t *testing.T) {
	sink := &canvas{}
	client, s, prelude := connectApple(t, Config{}, nil, false)
	if prelude != nil {
		t.Fatalf("unexpected prelude %x", prelude)
	}
	done := run(client, sink)
	s.readRequest()

	requested := make(chan error, 1)
	go func() { requested <- client.RequestClipboard() }()
	wire := s.read(len(applePrelude(t)) + 8)
	if !bytes.Equal(wire[:len(applePrelude(t))], applePrelude(t)) {
		t.Fatalf("start messages = %x, want the prelude", wire[:len(applePrelude(t))])
	}
	id := binary.BigEndian.Uint32(wire[len(wire)-4:])
	s.write(appleTestClipboardSend(t, id, appleTestTextArchive("current")))
	if err := <-requested; err != nil {
		t.Fatal(err)
	}
	waitCanvasText(t, sink, "current")
	s.finish()
	wait(t, done)
}

func TestAppleClipboardArchiveReading(t *testing.T) {
	archive := appleTestArchive(
		appleTestBlock("public.png", [][2]string{{"MIME", "image/png"}}, []byte{0x89, 'P'}),
		appleTestBlock("public.rtf", nil, []byte("{\\rtf1}")),
		appleTestBlock("com.apple.traditional-mac-plain-text", nil, []byte("alias")),
	)
	archive = append(archive, appleTestArchive(
		appleTestBlock("public.utf8-plain-text", [][2]string{{"k", "v"}}, []byte("caption")),
	)...)
	if text, ok := appleArchiveText(archive); !ok || text != "caption" {
		t.Fatalf("archive text = %q, %v", text, ok)
	}
	invalid := appleTestArchive(appleTestBlock("public.utf8-plain-text", nil, []byte{0xc0, 0x80}))
	if _, ok := appleArchiveText(invalid); ok {
		t.Fatal("invalid UTF-8 was taken as text")
	}
	if _, ok := appleArchiveText(append(append([]byte(nil), archive...), 0)); ok {
		t.Fatal("an archive with trailing bytes was accepted")
	}
	if _, ok := appleArchiveText([]byte{0xff, 0xff, 0xff, 0xff}); ok {
		t.Fatal("a huge flavor count was accepted")
	}
	hugeTags := append(u32(1), u32(0)...)  // one flavor, empty UTI
	hugeTags = append(hugeTags, u32(0)...) // flags
	hugeTags = append(hugeTags, 0xff, 0xff, 0xff, 0xff)
	if _, ok := appleArchiveText(hugeTags); ok {
		t.Fatal("a huge tag count was accepted")
	}
}
