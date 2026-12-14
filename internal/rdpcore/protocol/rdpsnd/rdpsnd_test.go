package rdpsnd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"
)

type capture struct {
	mu     sync.Mutex
	pdus   [][]byte
	writer *captureWriter
}

func (c *capture) send(pdu []byte) error {
	c.mu.Lock()
	c.pdus = append(c.pdus, append([]byte(nil), pdu...))
	c.mu.Unlock()
	return nil
}

func (c *capture) sent() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]byte(nil), c.pdus...)
}

type captureWriter struct {
	mu     sync.Mutex
	data   []byte
	closed bool
	fail   error
}

func (w *captureWriter) Write(p []byte) (int, error) {
	if w.fail != nil {
		return 0, w.fail
	}
	w.mu.Lock()
	w.data = append(w.data, p...)
	w.mu.Unlock()
	return len(p), nil
}

func (w *captureWriter) Close() error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return nil
}

func (w *captureWriter) isClosed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *captureWriter) played() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.data...)
}

// eventually waits for a condition the player goroutine makes true.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func pdu(t *testing.T, message byte, body []byte) []byte {
	t.Helper()
	out := make([]byte, sndProlog+len(body))
	out[0] = message
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(body)))
	copy(out[sndProlog:], body)
	return out
}

func serverFormats(t *testing.T, version uint16, formats ...audioFormat) []byte {
	t.Helper()
	size := formatsHeader
	for _, format := range formats {
		size += audioFormatFixed + len(format.Extra)
	}
	body := make([]byte, size)
	binary.LittleEndian.PutUint16(body[14:16], uint16(len(formats)))
	binary.LittleEndian.PutUint16(body[17:19], version)
	offset := formatsHeader
	for _, format := range formats {
		offset += encodeFormat(body, offset, format)
	}
	return pdu(t, sndcFormats, body[:offset])
}

func pcm(rate uint32, channels uint16) audioFormat {
	return audioFormat{
		Tag:           waveFormatPCM,
		Channels:      channels,
		SampleRate:    rate,
		AvgBytes:      rate * uint32(channels) * 2,
		BlockAlign:    channels * 2,
		BitsPerSample: 16,
	}
}

func wave2(t *testing.T, timestamp uint16, block byte, audio []byte) []byte {
	t.Helper()
	body := make([]byte, 12+len(audio))
	binary.LittleEndian.PutUint16(body[0:2], timestamp)
	// wFormatNo = 0: the one format the client offered.
	body[4] = block
	copy(body[12:], audio)
	return pdu(t, sndcWave2, body)
}

func newTestHandler(t *testing.T) (*Handler, *capture) {
	t.Helper()
	captured := &capture{writer: &captureWriter{}}
	handler := NewHandler(captured.send, func(sampleRate uint32, channels uint16) (io.WriteCloser, error) {
		return captured.writer, nil
	}, nil)
	return handler, captured
}

func TestNegotiatesHighestQualityPCM(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 8,
		pcm(44100, 2),
		pcm(48000, 2),
		audioFormat{Tag: 0x0002, Channels: 2, SampleRate: 44100, BitsPerSample: 4, BlockAlign: 1024},
		pcm(192000, 1),
	))
	sent := captured.sent()
	if len(sent) < 1 || sent[0][0] != sndcFormats {
		t.Fatalf("first response is not a formats PDU: %v", sent)
	}
	body := sent[0][sndProlog:]
	if got := binary.LittleEndian.Uint32(body[0:4]); got != tssndcapsAlive {
		t.Errorf("flags = %#x, want alive", got)
	}
	if got := binary.LittleEndian.Uint16(body[14:16]); got != 1 {
		t.Fatalf("formats = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(body[17:19]); got != 8 {
		t.Errorf("version = %d, want 8", got)
	}
	format, _, err := parseFormat(body, formatsHeader)
	if err != nil {
		t.Fatal(err)
	}
	if format.Tag != waveFormatPCM || format.SampleRate != 48000 || format.Channels != 2 || format.BitsPerSample != 16 {
		t.Errorf("offered format = %+v, want PCM 48000 stereo 16-bit", format)
	}
	// Version 8 requires the quality mode PDU after the formats.
	if len(sent) < 2 || sent[1][0] != sndcQualityMode {
		t.Errorf("quality mode PDU missing: %v", sent)
	}
}

func TestNegotiatesOneChannelWhenThePlayerRefusesStereo(t *testing.T) {
	captured := &capture{writer: &captureWriter{}}
	handler := NewHandler(captured.send, func(rate uint32, channels uint16) (io.WriteCloser, error) {
		if channels != 1 {
			return nil, errors.New("stereo is not available")
		}
		return captured.writer, nil
	}, nil)
	handler.ProcessPDU(serverFormats(t, 5, pcm(48000, 2), pcm(44100, 1)))
	body := captured.sent()[0][sndProlog:]
	format, _, err := parseFormat(body, formatsHeader)
	if err != nil {
		t.Fatal(err)
	}
	if format.Channels != 1 || format.SampleRate != 44100 {
		t.Errorf("offered format = %+v, want mono 44100", format)
	}
}

func TestNoPlayerOffersNoFormats(t *testing.T) {
	captured := &capture{}
	handler := NewHandler(captured.send, nil, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	body := captured.sent()[0][sndProlog:]
	if got := binary.LittleEndian.Uint16(body[14:16]); got != 0 {
		t.Errorf("formats = %d, want 0", got)
	}
	// The quality mode PDU follows every formats response in version 6+,
	// even one that offers nothing.
	if len(captured.sent()) != 2 {
		t.Errorf("responses = %d, want formats and quality mode", len(captured.sent()))
	}
}

func TestWave2PlaysAndConfirmsTwice(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	captured.pdus = nil
	audio := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	handler.ProcessPDU(wave2(t, 42, 7, audio))
	eventually(t, "both confirmations", func() bool { return len(captured.sent()) == 2 })
	if got := captured.writer.played(); !bytes.Equal(got, audio) {
		t.Errorf("played %v, want %v", got, audio)
	}
	sent := captured.sent()
	for i, want := range []uint16{42, 42} {
		if sent[i][0] != sndcWaveConfirm {
			t.Fatalf("response %d is not a confirmation", i)
		}
		if got := binary.LittleEndian.Uint16(sent[i][4:6]); i == 0 && got != want {
			t.Errorf("first confirmation timestamp = %d, want %d", got, want)
		}
		if got := sent[i][6]; got != 7 {
			t.Errorf("confirmation block = %d, want 7", got)
		}
	}
}

func TestTwoPartWaveIsReassembled(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 4, pcm(44100, 2)))
	captured.pdus = nil
	audio := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}
	handler.ProcessPDU(waveInfoPDU(t, audio))
	// The Wave PDU has no header: padding, then the rest of the audio.
	handler.ProcessPDU(append([]byte{0, 0, 0, 0}, audio[4:]...))
	eventually(t, "both confirmations", func() bool { return len(captured.sent()) == 2 })
	if got := captured.writer.played(); !bytes.Equal(got, audio) {
		t.Errorf("played %v, want %v", got, audio)
	}
	if sent := captured.sent(); len(sent) != 2 {
		t.Errorf("confirmations = %d, want 2", len(sent))
	}
}

func TestAWavePDUOfTheWrongLengthIsNotPlayed(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 4, pcm(44100, 2)))
	captured.pdus = nil
	audio := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}
	handler.ProcessPDU(waveInfoPDU(t, audio))
	// Not the Wave PDU the WaveInfo PDU announced: a PDU of another length.
	handler.ProcessPDU(pdu(t, sndcSetVolume, []byte{0, 0, 0, 0}))
	eventually(t, "the wave's confirmation", func() bool { return len(captured.sent()) == 1 })
	if got := captured.writer.played(); len(got) != 0 {
		t.Errorf("played %v, want nothing", got)
	}
}

func TestAWavePDUIsPlayedAtTheLengthItsWaveInfoGave(t *testing.T) {
	for name, c := range map[string]struct {
		audio []byte
		extra int
	}{
		"padded":              {audio: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, extra: 3},
		"over 64 KiB":         {audio: bytes.Repeat([]byte{1, 2, 3, 4}, 70000/4)},
		"exactly 64 KiB+":     {audio: bytes.Repeat([]byte{5, 6, 7, 8}, 0x10000/4+4)},
		"over 64 KiB, padded": {audio: bytes.Repeat([]byte{1, 2, 3, 4}, 70000/4), extra: 3},
		// BodySize wraps below the WaveInfo body's own 12 bytes.
		"BodySize wrapped small": {audio: bytes.Repeat([]byte{9, 8, 7, 6}, 65532/4)},
	} {
		t.Run(name, func(t *testing.T) {
			handler, captured := newTestHandler(t)
			handler.ProcessPDU(serverFormats(t, 4, pcm(44100, 2)))
			captured.pdus = nil
			handler.ProcessPDU(waveInfoPDU(t, c.audio))
			wave := append(append([]byte{0, 0, 0, 0}, c.audio[4:]...), make([]byte, c.extra)...)
			handler.ProcessPDU(wave)
			eventually(t, "the wave played", func() bool { return len(captured.writer.played()) == len(c.audio) })
			if got := captured.writer.played(); !bytes.Equal(got, c.audio) {
				t.Errorf("played %d bytes unlike the wave's %d", len(got), len(c.audio))
			}
		})
	}
}

// waveInfoPDU returns the WaveInfo PDU of a wave of audio in format 0, its
// BodySize counting the audio after the first four bytes, as servers send it.
func waveInfoPDU(t *testing.T, audio []byte) []byte {
	t.Helper()
	info := make([]byte, 12)
	binary.LittleEndian.PutUint16(info[0:2], 9)
	info[4] = 2
	copy(info[8:12], audio[:4])
	out := pdu(t, sndcWave, info)
	binary.LittleEndian.PutUint16(out[2:4], uint16(len(info)+len(audio)-4)) // wraps over 64 KiB, as servers' does
	return out
}

func TestCloseStopsThePlayer(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.Close()
	// The output closes in the background: Close never waits for the device.
	eventually(t, "Close to release the output", captured.writer.isClosed)
	handler.Close()
}

func TestServerCloseAllowsRenegotiation(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	eventually(t, "SNDC_CLOSE to release the output", captured.writer.isClosed)
	second := &captureWriter{}
	handler.output = func(uint32, uint16) (io.WriteCloser, error) { return second, nil }
	handler.ProcessPDU(serverFormats(t, 8, pcm(44100, 2)))
	handler.ProcessPDU(wave2(t, 1, 0, []byte{1, 2, 3, 4}))
	eventually(t, "the renegotiated player's sound", func() bool { return len(second.played()) == 4 })
	if got := second.played(); !bytes.Equal(got, []byte{1, 2, 3, 4}) {
		t.Errorf("renegotiated player got %v", got)
	}
}

// gatedWriter holds its first Write until released, so that later waves wait
// in the player's queue.
type gatedWriter struct {
	captureWriter
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	first := false
	w.once.Do(func() { first = true })
	if first {
		close(w.entered)
		<-w.release
	}
	return w.captureWriter.Write(p)
}

// outputs opens a new output each time and remembers them in order.
type outputs struct {
	mu      sync.Mutex
	writers []io.WriteCloser
	formats []string
	next    func(n int) (io.WriteCloser, error)
}

func (o *outputs) open(rate uint32, channels uint16) (io.WriteCloser, error) {
	o.mu.Lock()
	n := len(o.formats)
	o.formats = append(o.formats, fmt.Sprintf("%d/%d", rate, channels))
	o.mu.Unlock()
	// next may block, as a slow device does; opened must still answer.
	writer, err := o.next(n)
	if err == nil {
		o.mu.Lock()
		o.writers = append(o.writers, writer)
		o.mu.Unlock()
	}
	return writer, err
}

func (o *outputs) opened() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.formats)
}

func confirmations(captured *capture) map[byte]int {
	blocks := map[byte]int{}
	for _, sent := range captured.sent() {
		if sent[0] == sndcWaveConfirm {
			blocks[sent[6]]++
		}
	}
	return blocks
}

// A server stops the sound with SNDC_CLOSE when it pauses or a track ends,
// and plays again with waves in the format already negotiated, sending no new
// formats. The close drops the sound still queued and releases the output,
// without waiting for it on the receive goroutine; the sound after it plays
// on a new output for the same format.
func TestServerCloseThenWavesPlayAgain(t *testing.T) {
	captured := &capture{}
	first := &gatedWriter{entered: make(chan struct{}), release: make(chan struct{})}
	defer func() {
		select {
		case <-first.release:
		default:
			close(first.release)
		}
	}()
	second := &captureWriter{}
	opens := &outputs{next: func(n int) (io.WriteCloser, error) {
		if n == 0 {
			return first, nil
		}
		return second, nil
	}}
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(44100, 2)))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	<-first.entered
	handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))

	closed := make(chan struct{})
	go func() {
		handler.ProcessPDU(pdu(t, sndcClose, nil))
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("SNDC_CLOSE waited for the output on the receive goroutine")
	}
	close(first.release)
	eventually(t, "SNDC_CLOSE to release the output", first.isClosed)

	handler.ProcessPDU(wave2(t, 3, 3, []byte{9, 10, 11, 12}))
	eventually(t, "the sound after the close", func() bool { return len(second.played()) == 4 })
	if got := first.played(); !bytes.Equal(got, []byte{1, 2, 3, 4}) {
		t.Errorf("first output played %v, want [1 2 3 4]: the queued wave dropped", got)
	}
	if got := second.played(); !bytes.Equal(got, []byte{9, 10, 11, 12}) {
		t.Errorf("second output played %v, want [9 10 11 12]", got)
	}
	if opens.formats[1] != opens.formats[0] {
		t.Errorf("reopened %s, want the negotiated %s", opens.formats[1], opens.formats[0])
	}
	// Each wave is confirmed on arrival and once more when played or dropped.
	eventually(t, "every wave confirmed twice", func() bool { return len(captured.sent()) >= 2+3*2 })
	for block, count := range confirmations(captured) {
		if count != 2 {
			t.Errorf("block %d confirmed %d times, want 2", block, count)
		}
	}
	handler.Close()
	eventually(t, "Close to release the reopened output", second.isClosed)
}

// waitForRelease sets how long an open, or Close, waits for released outputs
// for one test.
func waitForRelease(t *testing.T, wait time.Duration) {
	t.Helper()
	previous := releaseWait
	releaseWait = wait
	t.Cleanup(func() { releaseWait = previous })
}

// retryAfter sets the wait before a failed output is tried again for one
// test.
func retryAfter(t *testing.T, wait time.Duration) {
	t.Helper()
	first, last := firstRetry, lastRetry
	firstRetry, lastRetry = wait, wait
	t.Cleanup(func() { firstRetry, lastRetry = first, last })
}

// An output that cannot be opened for the sound after SNDC_CLOSE leaves that
// sound confirmed unplayed, without trying the device for every wave, and the
// next sound, after the next close, tries it at once.
func TestAnOutputThatCannotOpenIsTriedAgainForTheNextSound(t *testing.T) {
	retryAfter(t, time.Hour)
	captured := &capture{}
	last := &captureWriter{}
	opens := &outputs{next: func(n int) (io.WriteCloser, error) {
		switch n {
		case 0:
			return &captureWriter{}, nil
		case 1:
			return nil, errors.New("device busy")
		}
		return last, nil
	}}
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the failed open", func() bool { return confirmations(captured)[1] == 2 })
	handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))
	eventually(t, "the next wave confirmed", func() bool { return confirmations(captured)[2] == 2 })
	if n := opens.opened(); n != 2 {
		t.Fatalf("outputs opened %d times, want one failed open for the sound", n)
	}
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 3, 3, []byte{9, 10, 11, 12}))
	eventually(t, "the next sound", func() bool { return len(last.played()) == 4 })
	handler.Close()
}

// An output that cannot be opened is tried again within the same sound once
// the wait has passed, so a device that comes back a moment later, as a
// headset reconnecting does, plays the rest of the sound.
func TestAnOutputThatCannotOpenIsTriedAgainWithinTheSound(t *testing.T) {
	retryAfter(t, 20*time.Millisecond)
	captured := &capture{}
	back := &captureWriter{}
	opens := &outputs{next: func(n int) (io.WriteCloser, error) {
		switch n {
		case 0:
			return &captureWriter{}, nil
		case 1:
			return nil, errors.New("device busy")
		}
		return back, nil
	}}
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the failed open", func() bool { return confirmations(captured)[1] == 2 })
	block := byte(2)
	eventually(t, "the sound once the device is back", func() bool {
		handler.ProcessPDU(wave2(t, uint16(block), block, []byte{5, 6, 7, 8}))
		block++
		time.Sleep(5 * time.Millisecond)
		return len(back.played()) > 0
	})
	if n := opens.opened(); n != 3 {
		t.Errorf("outputs opened %d times, want the failed one tried once more", n)
	}
	handler.Close()
}

// slowOpen returns outputs whose second open waits until released, as a
// device that takes long to open does.
func slowOpen(slow io.WriteCloser) (*outputs, chan struct{}, chan struct{}) {
	entered, release := make(chan struct{}), make(chan struct{})
	return &outputs{next: func(n int) (io.WriteCloser, error) {
		if n == 1 {
			close(entered)
			<-release
			return slow, nil
		}
		return &captureWriter{}, nil
	}}, entered, release
}

// An output that finishes opening after the sound it was for has stopped,
// with nothing queued, is released: a pause holds no device.
func TestAnOutputOpenedForAStoppedSoundIsReleased(t *testing.T) {
	captured := &capture{}
	slow := &captureWriter{}
	opens, entered, release := slowOpen(slow)
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	<-entered
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	close(release)
	eventually(t, "the output opened for the stopped sound released", slow.isClosed)
	if len(slow.played()) != 0 {
		t.Errorf("the stopped sound played %v", slow.played())
	}
	handler.Close()
}

// Close, which the receive goroutine reaches on new formats or a channel
// reset, waits for an output the player is opening for at most its bound; the
// player releases that output once it opens.
func TestCloseWaitsForAnOpeningOutputOnlyWithinItsBound(t *testing.T) {
	waitForRelease(t, 50*time.Millisecond)
	captured := &capture{}
	slow := &captureWriter{}
	opens, entered, release := slowOpen(slow)
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	<-entered
	closed := make(chan struct{})
	go func() {
		handler.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Close waited for an output being opened")
	}
	close(release)
	eventually(t, "the output opened after Close released", slow.isClosed)
}

// The wait before a failed output is tried again keeps doubling up to its
// bound however many failures came in a row; it never wraps to nothing.
func TestTheRetryWaitStaysWithinItsBound(t *testing.T) {
	p := &player{}
	for _, failures := range []int{0, 1, 5, 36, 63, 64, 100, 1 << 20} {
		p.failures = failures
		before := time.Now()
		p.failLocked()
		wait := p.retryAt.Sub(before)
		if wait < firstRetry || wait > lastRetry+time.Second {
			t.Errorf("after %d failures the wait is %v, want between %v and %v", failures+1, wait, firstRetry, lastRetry)
		}
	}
}

// slowCloser is an output whose Close takes a while, as a device stopping
// does: 50 ms, or until gate closes when it has one.
type slowCloser struct {
	captureWriter
	gate chan struct{}
}

func (w *slowCloser) Close() error {
	if w.gate != nil {
		<-w.gate
	} else {
		time.Sleep(50 * time.Millisecond)
	}
	return w.captureWriter.Close()
}

// exclusive is a device that plays one stream at a time: an open fails while
// an output it gave is not yet closed.
type exclusive struct {
	mu      sync.Mutex
	writers []*slowCloser
	refused int
	// gate, when set, holds the Close of the outputs opened after it.
	gate chan struct{}
}

func (e *exclusive) open(uint32, uint16) (io.WriteCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range e.writers {
		if !w.isClosed() {
			e.refused++
			return nil, errors.New("device busy")
		}
	}
	w := &slowCloser{gate: e.gate}
	e.writers = append(e.writers, w)
	return w, nil
}

func (e *exclusive) last() *slowCloser {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.writers[len(e.writers)-1]
}

// On a device that plays one stream at a time, the sound right after
// SNDC_CLOSE opens the device once the released output has closed, instead of
// being refused and dropped.
func TestTheNextSoundWaitsForTheReleasedOutput(t *testing.T) {
	retryAfter(t, time.Hour)
	captured := &capture{}
	device := &exclusive{}
	handler := NewHandler(captured.send, device.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	first := device.last()
	eventually(t, "the first sound", func() bool { return len(first.played()) == 4 })
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))
	eventually(t, "the next sound", func() bool {
		device.mu.Lock()
		defer device.mu.Unlock()
		return len(device.writers) == 2 && len(device.writers[1].played()) == 4
	})
	if device.refused != 0 {
		t.Errorf("the device refused %d opens", device.refused)
	}
	handler.Close()
}

// New formats close the player and open the device again at once; on a device
// that plays one stream at a time the open waits for the old output to close.
func TestRenegotiationWaitsForTheOldOutput(t *testing.T) {
	captured := &capture{}
	device := &exclusive{}
	handler := NewHandler(captured.send, device.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(serverFormats(t, 8, pcm(44100, 2)))
	if device.refused != 0 {
		t.Fatalf("the device refused %d opens", device.refused)
	}
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the renegotiated sound", func() bool { return len(device.last().played()) == 4 })
	handler.Close()
}

// A new connection makes a new handler, whose negotiation opens the device
// right after the old handler's Close: Close has released the device by then,
// so one that plays one stream at a time takes the new stream.
func TestTheNextConnectionGetsTheDevice(t *testing.T) {
	device := &exclusive{}
	old := NewHandler((&capture{}).send, device.open, nil)
	old.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	old.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the old sound", func() bool { return len(device.last().played()) == 4 })
	old.Close()
	next := NewHandler((&capture{}).send, device.open, nil)
	next.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	if device.refused != 0 {
		t.Fatalf("the device refused the next connection %d times", device.refused)
	}
	next.Close()
}

// A player closed while it waits for released outputs opens nothing.
func TestAClosedPlayerOpensNoOutput(t *testing.T) {
	waitForRelease(t, time.Hour)
	device := &exclusive{gate: make(chan struct{})}
	handler := NewHandler((&capture{}).send, device.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the first sound", func() bool { return len(device.last().played()) == 4 })
	// The first output's close is held, so the next sound waits for it.
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))
	closed := make(chan struct{})
	go func() {
		handler.Close()
		close(closed)
	}()
	eventually(t, "Close to take the player", func() bool {
		handler.mu.Lock()
		defer handler.mu.Unlock()
		return handler.out == nil
	})
	close(device.gate)
	<-closed
	device.mu.Lock()
	opened, refused := len(device.writers), device.refused
	device.mu.Unlock()
	if opened != 1 || refused != 0 {
		t.Errorf("the device was opened %d times and refused %d, want only the first open", opened, refused)
	}
}

// A negotiation whose device opened after Close installs no player and
// releases that device.
func TestAPlayerIsNotInstalledOnAClosedHandler(t *testing.T) {
	handler, _ := newTestHandler(t)
	handler.Close()
	writer := &captureWriter{}
	format := pcm(48000, 2)
	handler.setPlayer(writer, &format)
	if handler.out != nil {
		t.Error("a closed handler took a player")
	}
	if !writer.isClosed() {
		t.Error("the device opened after Close was not released")
	}
}

// The start of a sound that waits for the output released before it is kept,
// not dropped to the queue's bound, when that output is slow to close.
func TestTheStartOfASoundWaitingForTheDeviceIsKept(t *testing.T) {
	waitForRelease(t, time.Hour)
	captured := &capture{}
	device := &exclusive{}
	handler := NewHandler(captured.send, device.open, nil)
	format := pcm(48000, 2)
	handler.ProcessPDU(serverFormats(t, 8, format))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	eventually(t, "the first sound", func() bool { return len(device.last().played()) == 4 })
	device.mu.Lock()
	device.writers[0].gate = make(chan struct{})
	gate := device.writers[0].gate
	device.mu.Unlock()
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	// 600 ms of sound, more than the queue's 500 ms, while the old output
	// still closes.
	chunk := make([]byte, int(format.AvgBytes)/100)
	for i := range 60 {
		handler.ProcessPDU(wave2(t, uint16(i), byte(i+2), chunk))
	}
	close(gate)
	eventually(t, "the next sound", func() bool {
		device.mu.Lock()
		defer device.mu.Unlock()
		return len(device.writers) == 2 && len(device.writers[1].played()) == 60*len(chunk)
	})
	handler.Close()
}

// After Close the player sends nothing more: a Write that Close interrupts is
// not confirmed on a channel that may be gone.
func TestNothingIsConfirmedAfterClose(t *testing.T) {
	captured := &capture{}
	stalled := &stalledWriter{entered: make(chan struct{}), gone: make(chan struct{})}
	handler := NewHandler(captured.send, func(uint32, uint16) (io.WriteCloser, error) { return stalled, nil }, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	<-stalled.entered
	handler.Close()
	if !stalled.isClosed() {
		t.Error("Close returned before the output closed")
	}
	if n := confirmations(captured)[1]; n != 1 {
		t.Errorf("the wave was confirmed %d times, want once, on arrival", n)
	}
}

// stalledWriter is a device that stopped draining: its Write blocks until
// Close, which then fails it, as the system output's does.
type stalledWriter struct {
	captureWriter
	entered chan struct{}
	gone    chan struct{}
	once    sync.Once
	shut    sync.Once
}

func (w *stalledWriter) Write([]byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.gone
	return 0, errors.New("closed")
}

func (w *stalledWriter) Close() error {
	w.shut.Do(func() { close(w.gone) })
	return w.captureWriter.Close()
}

// A Write stuck on a device that stopped draining is interrupted by
// SNDC_CLOSE, which releases the output, and the next sound plays on a new
// one.
func TestServerCloseRecoversFromAStalledOutput(t *testing.T) {
	captured := &capture{}
	stalled := &stalledWriter{entered: make(chan struct{}), gone: make(chan struct{})}
	next := &captureWriter{}
	opens := &outputs{next: func(n int) (io.WriteCloser, error) {
		if n == 0 {
			return stalled, nil
		}
		return next, nil
	}}
	handler := NewHandler(captured.send, opens.open, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
	<-stalled.entered
	handler.ProcessPDU(pdu(t, sndcClose, nil))
	handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))
	eventually(t, "the sound after the stalled one", func() bool { return len(next.played()) == 4 })
	eventually(t, "the stalled wave confirmed", func() bool { return confirmations(captured)[1] == 2 })
	handler.Close()
}

// An open still running for a sound the server has stopped belongs to that
// sound: when it fails, the next sound's waves still open the device; when it
// succeeds, the output it opened, after the stop, plays the next sound and is
// not closed and opened again.
func TestAnOpenOutlivedBySNDCCloseServesTheNextSound(t *testing.T) {
	for _, fails := range []bool{true, false} {
		name := "succeeds"
		if fails {
			name = "fails"
		}
		t.Run(name, func(t *testing.T) {
			captured := &capture{}
			entered, release := make(chan struct{}), make(chan struct{})
			slow, next := &captureWriter{}, &captureWriter{}
			opens := &outputs{next: func(n int) (io.WriteCloser, error) {
				switch n {
				case 0:
					return &captureWriter{}, nil
				case 1:
					close(entered)
					<-release
					if fails {
						return nil, errors.New("device busy")
					}
					return slow, nil
				}
				return next, nil
			}}
			handler := NewHandler(captured.send, opens.open, nil)
			handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
			handler.ProcessPDU(pdu(t, sndcClose, nil))
			handler.ProcessPDU(wave2(t, 1, 1, []byte{1, 2, 3, 4}))
			<-entered
			handler.ProcessPDU(pdu(t, sndcClose, nil))
			handler.ProcessPDU(wave2(t, 2, 2, []byte{5, 6, 7, 8}))
			close(release)
			want, wantOpens := slow, 2
			if fails {
				want, wantOpens = next, 3
			}
			eventually(t, "the next sound", func() bool { return len(want.played()) == 4 })
			if got := want.played(); !bytes.Equal(got, []byte{5, 6, 7, 8}) {
				t.Errorf("played %v, want [5 6 7 8]", got)
			}
			if n := opens.opened(); n != wantOpens {
				t.Errorf("outputs opened %d times, want %d", n, wantOpens)
			}
			if want.isClosed() {
				t.Error("the output for the next sound was closed")
			}
			eventually(t, "every wave confirmed twice", func() bool {
				blocks := confirmations(captured)
				return blocks[1] == 2 && blocks[2] == 2
			})
			handler.Close()
		})
	}
}

func TestWriterFailureDoesNotStopTheChannel(t *testing.T) {
	captured := &capture{writer: &captureWriter{fail: errors.New("gone")}}
	handler := NewHandler(captured.send, func(uint32, uint16) (io.WriteCloser, error) {
		return captured.writer, nil
	}, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))
	captured.pdus = nil
	handler.ProcessPDU(wave2(t, 1, 0, []byte{1, 2, 3, 4}))
	eventually(t, "confirmations after a player failure", func() bool { return len(captured.sent()) == 2 })
	// The player is gone, but the channel still confirms later waves.
	captured.mu.Lock()
	captured.pdus = nil
	captured.mu.Unlock()
	handler.ProcessPDU(wave2(t, 2, 0, []byte{5, 6, 7, 8}))
	eventually(t, "confirmations after a second wave", func() bool { return len(captured.sent()) == 2 })
}

func TestShortPDUsAreIgnored(t *testing.T) {
	handler, _ := newTestHandler(t)
	for _, data := range [][]byte{
		nil,
		{0x07},
		{0x07, 0, 0, 0},
		{0x0D, 0, 0, 5, 1},
	} {
		handler.ProcessPDU(data)
	}
}

// blockingWriter is an output that holds every Write until released, as the
// system output does while it already holds enough sound.
type blockingWriter struct {
	release chan struct{}
	started chan struct{}
	once    sync.Once
	mu      sync.Mutex
	bytes   int
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	select {
	case <-w.release:
	}
	w.mu.Lock()
	w.bytes += len(p)
	w.mu.Unlock()
	return len(p), nil
}

func (w *blockingWriter) Close() error {
	select {
	case <-w.release:
	default:
		close(w.release)
	}
	return nil
}

// The connection's receive goroutine calls ProcessPDU and also reads the
// screen updates; an output that is full must not hold it.
func TestFullOutputDoesNotBlockProcessPDU(t *testing.T) {
	writer := &blockingWriter{release: make(chan struct{}), started: make(chan struct{})}
	captured := &capture{}
	handler := NewHandler(captured.send, func(uint32, uint16) (io.WriteCloser, error) { return writer, nil }, nil)
	handler.ProcessPDU(serverFormats(t, 8, pcm(48000, 2)))

	// 48 kHz stereo is 192000 bytes a second: 40 blocks of 100 ms is four
	// seconds, far beyond what the output takes and the queue keeps.
	block := make([]byte, 19200)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			handler.ProcessPDU(wave2(t, uint16(i), byte(i), block))
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ProcessPDU waited for the output")
	}
	<-writer.started

	handler.out.mu.Lock()
	queued, limit := handler.out.queued, handler.out.maxBytes
	handler.out.mu.Unlock()
	if queued > limit {
		t.Errorf("%d bytes queued, more than the bound of %d", queued, limit)
	}
	// Every wave is confirmed on arrival; dropped ones are confirmed a second
	// time so the server is never left waiting.
	arrived := 0
	for _, sent := range captured.sent() {
		if sent[0] == sndcWaveConfirm {
			arrived++
		}
	}
	if arrived < 40 {
		t.Errorf("%d confirmations for 40 waves", arrived)
	}
	handler.Close()
}
