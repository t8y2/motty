package trzsz

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Protocol 2 streams a file instead of sending it a chunk at a time. Its data
// is one zstd stream, base64 encoded and cut into "#DATA:" lines; an empty
// "#DATA:" line ends it. The receiver answers every line with
// "#SUCC:<line length>/<bytes saved>" and, once the whole file is on disk,
// with "#SUCC:<size>". The sender keeps several lines in flight, so a long
// round trip costs a few lines of latency instead of a pause per chunk.
//
// Protocol 3 adds pause and resume messages and protocol 4 adds resuming a
// partial file. Motty never pauses and never overwrites, so 2 is all it needs.
const streamProtocol = 2

const (
	// streamFirstLine is the length the first data line of a file gets. It
	// doubles while acknowledgements come back quickly, up to the remote's
	// limit, the way the reference programs grow theirs.
	streamFirstLine = 10 << 10
	// streamMinLine is the shortest line, whatever "bufsize" a remote names:
	// a tiny one would make a window's worth of lines mostly headers.
	streamMinLine = 1 << 10
	// streamWindow is how many bytes of data lines may be waiting for an
	// acknowledgement. It is what fills a long round trip. The owner hands all
	// of a Feed's output to one write, at most the window and one line, so a
	// shell that takes less than that (telnet takes 64 KiB) gets a smaller
	// window through SetLargestWrite; SSH, a local shell and a serial port
	// take 4 MiB.
	streamWindow = 2 << 20
	// streamFastAck and streamSlowAck are the acknowledgement times that grow
	// and shrink the line length.
	streamFastAck = 500 * time.Millisecond
	streamSlowAck = 2 * time.Second
	// streamDecoderWindow bounds the history a remote's zstd stream may ask the
	// decoder to keep. The reference programs compress at the default level,
	// whose window is at most 8 MiB.
	streamDecoderWindow = 16 << 20
	// streamReadSize is how much of the file one read takes.
	streamReadSize = 32 << 10
)

// streamSend is the sending side of one file under protocol 2.
type streamSend struct {
	encoder *zstd.Encoder
	// encoded holds base64 text the encoder produced and no line carries yet.
	encoded bytes.Buffer
	b64     io.WriteCloser
	read    []byte
	// inflight are the lines still waiting for an acknowledgement, oldest
	// first.
	inflight []streamLine
	waiting  int
	window   int
	line     int
	limit    int
	// closed means the file was read to its end and the encoder flushed.
	closed bool
	// ended means the empty line went out; finalAck means the receiver then
	// confirmed the whole file.
	ended bool
	// acked is how many file bytes the receiver says it saved.
	acked int64
}

type streamLine struct {
	// length is what the acknowledgement repeats, and wire the bytes the
	// line took in the window.
	length int
	wire   int
	sent   time.Time
}

// streamOut is the sink the base64 encoder writes into.
type streamOut struct{ buffer *bytes.Buffer }

func (out streamOut) Write(p []byte) (int, error) { return out.buffer.Write(p) }

// newStreamSend starts a file whose lines the remote wants at most limit long
// (0 when it names none), with window bytes of lines allowed in flight. A
// line, framing included, is at most half the window, so a Feed never writes
// more than one and a half windows.
func newStreamSend(limit int64, window int) (*streamSend, error) {
	s := &streamSend{window: window, limit: window/2 - streamFraming, read: make([]byte, streamReadSize)}
	if limit > 0 {
		s.limit = int(min(limit, int64(s.limit)))
	}
	s.limit = max(s.limit, streamMinLine)
	s.line = min(streamFirstLine, s.limit)
	s.b64 = base64.NewEncoder(base64.StdEncoding, streamOut{&s.encoded})
	encoder, err := zstd.NewWriter(s.b64, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, fmt.Errorf("trzsz: %w", err)
	}
	s.encoder = encoder
	return s, nil
}

func (s *streamSend) close() {
	if s.encoder != nil {
		_ = s.encoder.Close()
		s.encoder = nil
	}
}

// fill reads the file and queues data lines until the window is full or the
// file and its end marker are out.
func (t *Transfer) streamFill() {
	if t.binary {
		t.streamFillRaw()
		return
	}
	s := t.stream
	for !s.ended && s.waiting < s.window {
		if s.encoded.Len() >= s.line || (s.closed && s.encoded.Len() > 0) {
			n := min(s.line, s.encoded.Len())
			t.sendData(s.encoded.Next(n))
			continue
		}
		if s.closed {
			t.sendData(nil)
			s.ended = true
			return
		}
		if t.done >= t.size {
			if err := s.encoder.Close(); err != nil {
				t.fail(fmt.Errorf("trzsz: %w", err))
				return
			}
			s.encoder = nil
			if err := s.b64.Close(); err != nil {
				t.fail(fmt.Errorf("trzsz: %w", err))
				return
			}
			s.closed = true
			continue
		}
		want := min(int64(len(s.read)), t.size-t.done)
		n, err := io.ReadFull(t.source, s.read[:want])
		if err != nil {
			t.fail(fmt.Errorf("trzsz: reading the file failed: %w", err))
			return
		}
		t.digest.Write(s.read[:n])
		if _, err := s.encoder.Write(s.read[:n]); err != nil {
			t.fail(fmt.Errorf("trzsz: %w", err))
			return
		}
		t.done += int64(n)
	}
}

// streamFillRaw is fill over a tunnel: each line is "#DATA:<n>" and n bytes of
// the file, with no compression, as the reference programs send it there.
func (t *Transfer) streamFillRaw() {
	s := t.stream
	for !s.ended && s.waiting < s.window {
		if t.done >= t.size {
			t.sendRawData(nil)
			s.ended = true
			return
		}
		n := int(min(int64(s.line), t.size-t.done))
		lineStart := len(t.output)
		t.output = appendRawHeader(t.output, n)
		dataStart := len(t.output)
		t.output = append(t.output, make([]byte, n)...)
		if _, err := io.ReadFull(t.source, t.output[dataStart:]); err != nil {
			t.fail(fmt.Errorf("trzsz: reading the file failed: %w", err))
			return
		}
		t.digest.Write(t.output[dataStart:])
		t.done += int64(n)
		t.trackLine(n, len(t.output)-lineStart)
	}
}

// sendRawData writes one raw data line.
func (t *Transfer) sendRawData(payload []byte) {
	start := len(t.output)
	t.output = appendRawHeader(t.output, len(payload))
	t.output = append(t.output, payload...)
	t.trackLine(len(payload), len(t.output)-start)
}

func appendRawHeader(dst []byte, n int) []byte {
	dst = append(dst, "#DATA:"...)
	dst = strconv.AppendInt(dst, int64(n), 10)
	return append(dst, '\n')
}

// trackLine counts a line of length bytes (what the acknowledgement repeats)
// that took sent bytes on the wire as in flight.
func (t *Transfer) trackLine(length, sent int) {
	s := t.stream
	s.inflight = append(s.inflight, streamLine{length: length, sent: time.Now(), wire: sent})
	s.waiting += sent
	t.stats.mostInFlight = max(t.stats.mostInFlight, len(s.inflight))
}

// streamFraming is what a data line adds to its payload: "#DATA:" and the
// newline. The window counts it, since a shell queues it all.
const streamFraming = len("#DATA:\n")

func (t *Transfer) sendData(payload []byte) {
	t.output = append(t.output, "#DATA:"...)
	t.output = append(t.output, payload...)
	t.output = append(t.output, '\n')
	t.trackLine(len(payload), len(payload)+streamFraming)
}

// transferStats are counts of how the transfer used the link, kept for the
// tests that check it streams.
type transferStats struct {
	// mostInFlight is the most data lines this side sent that waited for an
	// acknowledgement at once.
	mostInFlight int
}

// onStreamAck reads "#SUCC:<length>/<saved>" for the oldest line in flight,
// or "#SUCC:<saved>" once every line has been answered.
func (t *Transfer) onStreamAck(payload string) {
	s := t.stream
	if len(s.inflight) == 0 {
		saved, err := parseCount(payload)
		if err != nil {
			t.fail(err)
			return
		}
		if saved > t.size || saved < s.acked {
			t.fail(fmt.Errorf("trzsz: the remote reported %d bytes saved of %d", saved, t.size))
			return
		}
		s.acked = saved
		if saved < t.size {
			t.expect = "SUCC"
			return
		}
		t.finishStreamSend()
		return
	}
	lengthText, savedText, ok := strings.Cut(payload, "/")
	if !ok {
		t.fail(errors.New("trzsz: the remote sent an acknowledgement without a count of saved bytes"))
		return
	}
	length, err := parseCount(lengthText)
	if err != nil {
		t.fail(err)
		return
	}
	saved, err := parseCount(savedText)
	if err != nil {
		t.fail(err)
		return
	}
	oldest := s.inflight[0]
	if length != int64(oldest.length) {
		t.fail(fmt.Errorf("trzsz: the remote acknowledged a line of %d bytes, not %d", length, oldest.length))
		return
	}
	if saved > t.size || saved < s.acked {
		t.fail(fmt.Errorf("trzsz: the remote reported %d bytes saved of %d", saved, t.size))
		return
	}
	s.acked = saved
	s.inflight = s.inflight[1:]
	s.waiting -= oldest.wire
	t.adjustLine(oldest)
	t.expect = "SUCC"
	t.streamFill()
}

// adjustLine grows the line length while full lines are answered quickly and
// cuts it when one is slow, as the reference programs do.
func (t *Transfer) adjustLine(answered streamLine) {
	s := t.stream
	took := time.Since(answered.sent)
	switch {
	case answered.length == s.line && took < streamFastAck && s.line < s.limit:
		s.line = min(s.line*2, s.limit)
	case took >= streamSlowAck && s.line > streamFirstLine:
		s.line = max(s.line/int(took/time.Second), streamFirstLine)
	}
}

func (t *Transfer) finishStreamSend() {
	t.stream.close()
	t.stream = nil
	t.sendBinary("MD5", t.digest.Sum(nil))
	t.expect, t.stage = "SUCC", stageSendDigest
}

// streamReceive is the receiving side of one file under protocol 2. The zstd
// decoder cannot stop inside a block and resume when the next line arrives,
// so it runs on a goroutine of its own that blocks for more input; that
// goroutine also writes the file and hashes it. The engine only decodes the
// base64 of each line, queues the bytes and answers with the count saved so
// far, as the reference programs do.
type streamReceive struct {
	// encoded is base64 text that arrived without completing a group.
	encoded []byte
	input   streamInput
	saved   atomic.Int64
	failed  atomic.Pointer[error]
	done    chan struct{}
	ended   bool
}

// streamInput is the queue between the engine and the decoder goroutine.
type streamInput struct {
	mu     sync.Mutex
	more   *sync.Cond
	room   *sync.Cond
	data   []byte
	closed bool
	// stopped tells the decoder to give up: the transfer ended.
	stopped bool
}

// streamQueueLimit is how many compressed bytes may wait for the decoder. A
// remote faster than the disk is held up here, and with it the reading of its
// output, instead of growing the queue.
const streamQueueLimit = 32 << 20

var errStreamStopped = errors.New("trzsz: the transfer stopped")

func (in *streamInput) Read(p []byte) (int, error) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for len(in.data) == 0 && !in.closed && !in.stopped {
		in.more.Wait()
	}
	if in.stopped {
		return 0, errStreamStopped
	}
	if len(in.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, in.data)
	in.data = in.data[n:]
	if len(in.data) == 0 {
		in.data = nil
	}
	in.room.Signal()
	return n, nil
}

func (in *streamInput) put(p []byte) {
	in.mu.Lock()
	defer in.mu.Unlock()
	for len(in.data) >= streamQueueLimit && !in.stopped {
		in.room.Wait()
	}
	if in.stopped {
		return
	}
	in.data = append(in.data, p...)
	in.more.Signal()
}

func (in *streamInput) close() {
	in.mu.Lock()
	in.closed = true
	in.mu.Unlock()
	in.more.Broadcast()
}

func (in *streamInput) stop() {
	in.mu.Lock()
	in.stopped = true
	in.mu.Unlock()
	in.more.Broadcast()
	in.room.Broadcast()
}

// startReceiveStream begins decoding into file, which the goroutine owns until
// the stream ends or is stopped.
func (t *Transfer) startReceiveStream(file io.Writer, digest hash.Hash, size int64) {
	r := &streamReceive{done: make(chan struct{})}
	r.input.more = sync.NewCond(&r.input.mu)
	r.input.room = sync.NewCond(&r.input.mu)
	t.receive = r
	t.receiving.Store(r)
	go r.decode(file, digest, size)
}

// endReceiveStream forgets the receive once its goroutine is done.
func (t *Transfer) endReceiveStream() {
	t.receive = nil
	t.receiving.Store(nil)
}

func (r *streamReceive) decode(file io.Writer, digest hash.Hash, size int64) {
	defer close(r.done)
	fail := func(err error) {
		r.failed.Store(&err)
		r.input.stop()
	}
	decoder, err := zstd.NewReader(&r.input, zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxWindow(streamDecoderWindow), zstd.WithDecoderMaxMemory(streamDecoderWindow))
	if err != nil {
		fail(fmt.Errorf("trzsz: %w", err))
		return
	}
	defer decoder.Close()
	buffer := make([]byte, streamReadSize)
	var saved int64
	for {
		n, err := decoder.Read(buffer)
		if n > 0 {
			if saved+int64(n) > size {
				fail(errors.New("trzsz: the remote sent more bytes than it announced"))
				return
			}
			if _, werr := file.Write(buffer[:n]); werr != nil {
				fail(werr)
				return
			}
			digest.Write(buffer[:n])
			saved += int64(n)
			r.saved.Store(saved)
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			if !errors.Is(err, errStreamStopped) {
				fail(fmt.Errorf("trzsz: %w", err))
			}
			return
		}
	}
}

// stop ends the decoder goroutine and waits for it, so the file is the
// engine's again.
func (r *streamReceive) stop() {
	r.input.stop()
	<-r.done
}

func (r *streamReceive) err() error {
	if failed := r.failed.Load(); failed != nil {
		return *failed
	}
	return nil
}

func (t *Transfer) onStreamData(payload string) {
	r := t.receive
	if err := r.err(); err != nil {
		t.fail(err)
		return
	}
	t.done = r.saved.Load()
	t.sendLine("SUCC", strconv.Itoa(len(payload))+"/"+strconv.FormatInt(t.done, 10))
	if len(payload) == 0 {
		t.endStream()
		return
	}
	r.encoded = append(r.encoded, payload...)
	whole := len(r.encoded) / 4 * 4
	if whole > 0 {
		decoded := make([]byte, base64.StdEncoding.DecodedLen(whole))
		n, err := base64.StdEncoding.Decode(decoded, r.encoded[:whole])
		if err != nil {
			t.fail(fmt.Errorf("trzsz: %w", err))
			return
		}
		r.encoded = append(r.encoded[:0], r.encoded[whole:]...)
		r.input.put(decoded[:n])
		if err := r.err(); err != nil { // the decoder failed, or Interrupt, while put waited
			t.fail(err)
			return
		}
	}
	t.expect = "DATA"
}

// endStream waits for the decoder to write the rest of the file, then answers
// with the whole size and moves on to the checksum.
func (t *Transfer) endStream() {
	r := t.receive
	if len(r.encoded) != 0 {
		t.fail(errors.New("trzsz: the data ended inside a base64 group"))
		return
	}
	r.input.close()
	<-r.done
	t.endReceiveStream()
	if err := r.err(); err != nil {
		t.fail(err)
		return
	}
	t.done = r.saved.Load()
	if t.done != t.size {
		t.fail(fmt.Errorf("trzsz: the file ended at %d bytes, not %d", t.done, t.size))
		return
	}
	t.sendInteger("SUCC", t.done)
	t.expect, t.stage = "MD5", stageReceiveDigest
}
