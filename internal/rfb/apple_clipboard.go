package rfb

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// macOS Screen Sharing (RFB 003.889) does not carry its modern pasteboard in
// RFC 6143's Latin-1 CutText. A viewer first tells the Mac who it is
// (ViewerInfo), that it wants control rather than observation (SetMode) and
// that it wants to be told when the pasteboard changes (AutoPasteboard). The
// Mac then announces changes in MiscStatus, the viewer asks for the current
// pasteboard with ClipboardFetch, and both directions carry the pasteboard as
// ClipboardSend: a zlib stream (sync flush, no final block, like the extended
// clipboard's Provide) of consecutive items. Each item starts with its
// flavor count. A flavor has a counted UTI, flags, tags and counted data.
// Text travels as the public.utf8-plain-text flavor.
const (
	messageAppleViewerInfo      byte   = 0x21
	messageAppleSetMode         byte   = 0x0a
	messageAppleAutoPasteboard  byte   = 0x15
	messageAppleMiscStatus      byte   = 0x14
	messageAppleClipboardFetch  byte   = 0x0b
	messageAppleClipboardSend   byte   = 0x1f
	messageAppleClipboardChange uint16 = 2

	appleStateKindPasteboard uint16 = 1
	appleModeControl                = 1
	appleAutoPasteboardOn           = 1
	appleAutoPasteboardOff          = 2

	// appleClipboardArchiveLimit bounds an archive the client reads or
	// writes, compressed or uncompressed.
	appleClipboardArchiveLimit = 8 << 20
	// appleClipboardWireLimit is Apple's own limit on the sizes a
	// ClipboardSend header may name.
	appleClipboardWireLimit = 100 << 20
)

var appleTextUTI = []byte("public.utf8-plain-text")

// appleViewerInfo is the 66-byte ViewerInfo Screen Sharing itself sends:
// protocol version 1, application id 2 and its version strings, and the
// commands the viewer handles (bitmap with the pasteboard commands).
var appleViewerInfo = func() [66]byte {
	var v [66]byte
	v[0] = messageAppleViewerInfo
	v[3] = 62
	v[5] = 1
	v[9] = 2
	v[13] = 6
	v[17] = 1
	v[25] = 26
	v[29] = 6
	v[33] = 2
	copy(v[34:], []byte{0xb0, 0, 0x0c, 0x03, 0x90, 0, 0, 0, 0, 0, 0x40})
	return v
}()

var appleSetModeControl = [4]byte{messageAppleSetMode, 0, 0, appleModeControl}

var appleAutoPasteboard = [2][8]byte{
	{messageAppleAutoPasteboard, 0, 0, appleAutoPasteboardOn, 0, 0, 0, 0},
	{messageAppleAutoPasteboard, 0, 0, appleAutoPasteboardOff, 0, 0, 0, 0},
}

// appleFetchKind is why the latest ClipboardFetch was sent.
type appleFetchKind uint8

const (
	// appleFetchDeliver is a fetch whose text is delivered to the sink.
	appleFetchDeliver appleFetchKind = iota
	// appleFetchBaseline captures the pasteboard as it is when sharing
	// resumes without fetching an old copy.
	appleFetchBaseline
	// appleFetchCompare is the first fetch after a keep-local resume; text
	// equal to the baseline changed while sharing was off and is not
	// delivered.
	appleFetchCompare
)

type appleFetch struct {
	id   uint32
	kind appleFetchKind
}

// appleCapable reports whether the server speaks this Apple clipboard
// protocol. It is set during the handshake and does not change after.
func (client *Client) appleCapable() bool {
	return client.Apple || client.Security == 30
}

// appleMonitorMessageLocked returns the messages that start the Apple
// pasteboard exchange: ViewerInfo and SetMode once, then AutoPasteboard when
// monitoring is not already on. client.mu is held.
func (client *Client) appleMonitorMessageLocked() []byte {
	var message []byte
	if !client.appleStarted {
		message = append(message, appleViewerInfo[:]...)
		message = append(message, appleSetModeControl[:]...)
		client.appleStarted = true
	}
	if !client.appleMonitoring {
		message = append(message, appleAutoPasteboard[0][:]...)
		client.appleMonitoring = true
	}
	return message
}

// appleFetchMessageLocked makes the next ClipboardFetch and records it as the
// only request whose answer is taken. client.mu is held.
func (client *Client) appleFetchMessageLocked(kind appleFetchKind) []byte {
	client.appleNextID++
	if client.appleNextID == 0 {
		client.appleNextID++
	}
	id := client.appleNextID
	client.appleFetch = &appleFetch{id: id, kind: kind}
	message := make([]byte, 8)
	message[0] = messageAppleClipboardFetch
	binary.BigEndian.PutUint32(message[4:], id)
	return message
}

// startAppleClipboard begins the pasteboard exchange during the handshake
// when the caller asked for clipboard sharing from the start.
func (client *Client) startAppleClipboard() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if !client.appleCapable() {
		return nil
	}
	return client.write(client.appleMonitorMessageLocked())
}

// requestAppleClipboard starts monitoring and asks for the current
// pasteboard, whose answer is delivered to the sink.
func (client *Client) requestAppleClipboard() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if !client.appleCapable() {
		return nil
	}
	message := client.appleMonitorMessageLocked()
	client.appleBaseline, client.appleBaselineReady, client.appleChangeWaiting = "", false, false
	message = append(message, client.appleFetchMessageLocked(appleFetchDeliver)...)
	return client.write(message)
}

// resumeAppleClipboard starts monitoring without delivering the pasteboard
// the Mac holds now. It records the current pasteboard as a baseline, and a
// change announced before the next copy made while sharing is on is dropped
// when it matches that baseline; a change made while sharing was off is
// therefore not taken, while the next copy is.
func (client *Client) resumeAppleClipboard() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if !client.appleCapable() {
		return nil
	}
	message := client.appleMonitorMessageLocked()
	client.appleFetch = nil
	client.appleBaseline, client.appleBaselineReady, client.appleChangeWaiting = "", false, false
	message = append(message, client.appleFetchMessageLocked(appleFetchBaseline)...)
	return client.write(message)
}

// clearAppleClipboard stops monitoring a macOS Screen Sharing pasteboard and
// forgets the text last sent to it.
func (client *Client) clearAppleClipboard() {
	client.mu.Lock()
	defer client.mu.Unlock()
	var message []byte
	if client.appleMonitoring {
		message = append(message, appleAutoPasteboard[1][:]...)
		client.appleMonitoring = false
	}
	client.appleLocal, client.appleLocalKnown = "", false
	client.appleFetch = nil
	client.appleBaseline, client.appleBaselineReady, client.appleChangeWaiting = "", false, false
	if len(message) > 0 {
		_ = client.write(message)
	}
}

// appleClipboardWireText is text as one UTF-8 pasteboard item, cut to
// MaxClipboard bytes at a rune boundary.
func appleClipboardWireText(text string) (string, []byte) {
	text = strings.ToValidUTF8(text, "\uFFFD")
	if len(text) > MaxClipboard {
		end := 0
		for end < len(text) {
			_, size := utf8.DecodeRuneInString(text[end:])
			if end+size > MaxClipboard {
				break
			}
			end += size
		}
		text = text[:end]
	}
	if text == "" {
		return "", make([]byte, 4) // no items clears the pasteboard
	}
	archive := make([]byte, 0, len(text)+32)
	archive = binary.BigEndian.AppendUint32(archive, 1) // one flavor
	archive = binary.BigEndian.AppendUint32(archive, uint32(len(appleTextUTI)))
	archive = append(archive, appleTextUTI...)
	archive = binary.BigEndian.AppendUint32(archive, 0) // flags
	archive = binary.BigEndian.AppendUint32(archive, 0) // tags
	archive = binary.BigEndian.AppendUint32(archive, uint32(len(text)))
	archive = append(archive, text...)
	return text, archive
}

// appleClipboardSendMessage is a ClipboardSend carrying text.
func appleClipboardSendMessage(text string) (sent string, message []byte, err error) {
	sent, archive := appleClipboardWireText(text)
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(archive); err != nil {
		return "", nil, err
	}
	// Flush, not Close: the Mac expects a sync-flushed stream without a final
	// block or Adler-32 trailer, as it sends itself.
	if err := writer.Flush(); err != nil {
		return "", nil, err
	}
	message = make([]byte, 16, 16+compressed.Len())
	message[0] = messageAppleClipboardSend
	binary.BigEndian.PutUint32(message[8:], uint32(len(archive)))
	binary.BigEndian.PutUint32(message[12:], uint32(compressed.Len()))
	message = append(message, compressed.Bytes()...)
	return sent, message, nil
}

// sendAppleClipboard hands text to the Mac's pasteboard, starting the
// monitor first if needed.
func (client *Client) sendAppleClipboard(text string) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if !client.appleCapable() {
		return nil
	}
	sent, message, err := appleClipboardSendMessage(text)
	if err != nil {
		return err
	}
	out := client.appleMonitorMessageLocked()
	out = append(out, message...)
	client.appleLocal, client.appleLocalKnown = sent, true
	// A local copy replaces the Mac's pasteboard; any answer still in flight
	// is older and must not overwrite it here.
	client.appleFetch = nil
	client.appleBaseline, client.appleBaselineReady, client.appleChangeWaiting = "", false, false
	return client.write(out)
}

// appleMiscStatus reads the 0x14 message and reacts to a pasteboard change.
func (client *Client) appleMiscStatus() error {
	var head [3]byte // padding and the body's length
	if _, err := io.ReadFull(client.r, head[:]); err != nil {
		return err
	}
	length := int(binary.BigEndian.Uint16(head[1:]))
	if length < 4 {
		return fmt.Errorf("%w: a %d byte status", ErrProtocol, length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(client.r, body); err != nil {
		return err
	}
	kind := binary.BigEndian.Uint16(body[0:])
	command := binary.BigEndian.Uint16(body[2:])
	if kind != appleStateKindPasteboard || command != messageAppleClipboardChange {
		return nil
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if !client.appleCapable() || !client.appleMonitoring {
		return nil
	}
	switch {
	case client.appleFetch != nil && client.appleFetch.kind == appleFetchBaseline:
		// Wait for the baseline answer before comparing.
		client.appleChangeWaiting = true
		return nil
	case client.appleBaselineReady:
		return client.write(client.appleFetchMessageLocked(appleFetchCompare))
	case client.appleFetch != nil && client.appleFetch.kind == appleFetchCompare:
		return client.write(client.appleFetchMessageLocked(appleFetchCompare))
	default:
		return client.write(client.appleFetchMessageLocked(appleFetchDeliver))
	}
}

// appleClipboardMessage reads a ClipboardSend (0x1f) and delivers its text.
func (client *Client) appleClipboardMessage(sink Sink) error {
	var rest [15]byte // the message after its type byte
	if _, err := io.ReadFull(client.r, rest[:]); err != nil {
		return err
	}
	notAnAnswer := rest[1]&1 != 0
	id := binary.BigEndian.Uint32(rest[3:7])
	uncompressed := binary.BigEndian.Uint32(rest[7:11])
	compressed := binary.BigEndian.Uint32(rest[11:15])
	if uncompressed > appleClipboardWireLimit || compressed == 0 || compressed > appleClipboardWireLimit {
		return fmt.Errorf("%w: a %d byte pasteboard in %d", ErrProtocol, uncompressed, compressed)
	}
	if uncompressed > appleClipboardArchiveLimit || compressed > appleClipboardArchiveLimit {
		if _, err := io.CopyN(io.Discard, client.r, int64(compressed)); err != nil {
			return err
		}
		return client.appleClipboardResult(sink, id, notAnAnswer, "", false)
	}
	wire := make([]byte, compressed)
	if _, err := io.ReadFull(client.r, wire); err != nil {
		return err
	}
	text, present := appleClipboardText(wire, uncompressed)
	return client.appleClipboardResult(sink, id, notAnAnswer, text, present)
}

// appleClipboardResult takes the text of one ClipboardSend, if it answers
// the outstanding fetch, applying baseline and echo rules.
func (client *Client) appleClipboardResult(sink Sink, id uint32, notAnAnswer bool, text string, present bool) error {
	var deliver string
	var deliverOK bool
	client.mu.Lock()
	fetch := client.appleFetch
	if fetch == nil || fetch.id != id || notAnAnswer {
		client.mu.Unlock()
		return nil
	}
	client.appleFetch = nil
	switch fetch.kind {
	case appleFetchBaseline:
		client.appleBaseline = text
		client.appleBaselineReady = true
		if client.appleChangeWaiting {
			client.appleChangeWaiting = false
			if err := client.write(client.appleFetchMessageLocked(appleFetchCompare)); err != nil {
				client.mu.Unlock()
				return err
			}
		}
	case appleFetchCompare:
		// Text equal to the baseline existed before sharing resumed; only a
		// different copy made afterwards is delivered.
		deliver, deliverOK = text, present && text != client.appleBaseline
		client.appleBaseline, client.appleBaselineReady = "", false
	case appleFetchDeliver:
		deliver, deliverOK = text, present
	}
	if deliverOK {
		if client.appleLocalKnown && deliver == client.appleLocal {
			// A fetch may return our own write after a change announcement.
			deliverOK = false
		} else {
			// The Mac has since copied different text. A later copy of the
			// original text on the Mac is no longer an echo.
			client.appleLocal, client.appleLocalKnown = "", false
		}
	}
	client.mu.Unlock()
	if deliverOK {
		sink.ServerText(deliver)
	}
	return nil
}

// appleClipboardText inflates a ClipboardSend and reads the first UTF-8 plain
// text flavor from its archive. It reports false when the bytes do not inflate
// to exactly the named size or the archive holds no usable text.
func appleClipboardText(wire []byte, size uint32) (string, bool) {
	if size == 0 || size > appleClipboardArchiveLimit {
		return "", false
	}
	stream, err := zlib.NewReader(bytes.NewReader(wire))
	if err != nil {
		return "", false
	}
	defer stream.Close()
	archive := make([]byte, int(size))
	if _, err := io.ReadFull(stream, archive); err != nil {
		return "", false
	}
	var extra [1]byte
	if n, _ := stream.Read(extra[:]); n != 0 {
		return "", false
	}
	return appleArchiveText(archive)
}

// appleArchiveText parses an archive of pasteboard flavors and returns the
// first valid UTF-8 plain text flavor.
func appleArchiveText(archive []byte) (string, bool) {
	position := 0
	u32 := func() (uint32, bool) {
		if len(archive)-position < 4 {
			return 0, false
		}
		value := binary.BigEndian.Uint32(archive[position:])
		position += 4
		return value, true
	}
	counted := func() ([]byte, bool) {
		n, ok := u32()
		if !ok || uint64(n) > uint64(len(archive)-position) {
			return nil, false
		}
		value := archive[position : position+int(n)]
		position += int(n)
		return value, true
	}
	var text string
	found := false
	for position < len(archive) {
		flavors, ok := u32()
		if !ok || uint64(flavors) > uint64((len(archive)-position)/16) {
			return "", false
		}
		for range flavors {
			uti, ok := counted()
			if !ok {
				return "", false
			}
			if _, ok := u32(); !ok { // flags
				return "", false
			}
			tags, ok := u32()
			if !ok || uint64(tags) > uint64(len(archive)/8) {
				return "", false
			}
			for range tags {
				if _, ok := counted(); !ok {
					return "", false
				}
				if _, ok := counted(); !ok {
					return "", false
				}
			}
			data, ok := counted()
			if !ok {
				return "", false
			}
			if !found && bytes.Equal(uti, appleTextUTI) && len(data) <= MaxClipboard && utf8.Valid(data) {
				text, found = string(data), true
			}
		}
	}
	return text, found
}
