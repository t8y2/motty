// Package rdpsnd implements the audio output virtual channel of the Remote
// Desktop Protocol (MS-RDPEA) for receiving the server's sound over the
// "rdpsnd" static virtual channel or the AUDIO_PLAYBACK_DVC dynamic virtual
// channel (Windows 11 opens the latter).
//
// The server is sent the one PCM format the caller can play, followed by MP3
// (WAVE_FORMAT_MPEGLAYER3) when the server offers it at that format's rate in
// stereo, as xrdp built with lame does; MP3 waves are decoded to that PCM
// (mp3.go). ADPCM and the other compressed formats Windows offers are not
// implemented and are left unused.
//
// ProcessPDU runs on the connection's receive goroutine and never waits for the
// sound device: the output blocks while it holds enough sound to play, and a
// receive goroutine parked there would stop the screen updates and the
// framebuffer lock the display reads under. Each negotiated format gets one
// player goroutine fed through a bounded queue instead. That goroutine also
// owns the output's lifetime after negotiation: it releases the output when
// the server stops the sound (SNDC_CLOSE) and opens it again when sound comes
// back, so a pause frees the device and the receive goroutine never opens it.
// SNDC_CLOSE closes the released output on a goroutine of its own, which
// interrupts a Write stuck on a stalled device without the receive goroutine
// waiting for it.
package rdpsnd

import (
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"
)

// PDU message types (MS-RDPEA 2.2.1).
const (
	sndcClose       byte = 0x01
	sndcWave        byte = 0x02
	sndcSetVolume   byte = 0x03
	sndcSetPitch    byte = 0x04
	sndcWaveConfirm byte = 0x05
	sndcTraining    byte = 0x06
	sndcFormats     byte = 0x07
	sndcQualityMode byte = 0x0C
	sndcWave2       byte = 0x0D
)

const (
	waveFormatPCM uint16 = 0x0001

	tssndcapsAlive  uint32 = 0x0001
	qualityModeHigh uint16 = 0x0002

	// sndProlog is msgType(1) + bPad(1) + bodySize(2).
	sndProlog = 4
	// formatsHeader is the fixed part of a Sound Formats body.
	formatsHeader = 20
	// audioFormatFixed is AUDIO_FORMAT without its variable extra data.
	audioFormatFixed = 18
	// maxClientVersion is the newest channel version this client implements.
	maxClientVersion = 8
	// qualityModeVersion is the version that requires a Quality Mode PDU.
	qualityModeVersion = 6
	// maxWaveBytes bounds one audio PDU. The server can send large blocks;
	// 1 MiB is far above any PCM block and keeps a malformed length from
	// asking for unbounded memory.
	maxWaveBytes = 1 << 20
	// maxQueuedMilliseconds bounds the sound waiting for the output. The server
	// paces itself by the confirmations and normally stays within the latency
	// it measured; a burst beyond this is dropped, oldest first, so a stalled
	// device delays the sound by a bounded time instead of for ever.
	maxQueuedMilliseconds = 500
)

// Output opens a player for the PCM the server will send. It is called during
// format negotiation, at most once per negotiated format, and the handler
// takes ownership of the writer: Close closes it. Close may run while a Write
// is in progress, from another goroutine, and must make that Write return; a
// Write after Close fails. A nil Output asks the server for no audio.
type Output func(sampleRate uint32, channels uint16) (io.WriteCloser, error)

// Handler speaks the client side of the rdpsnd channel.
type Handler struct {
	send   func([]byte) error
	output Output
	log    *slog.Logger

	serverFormats []audioFormat
	version       uint16
	// mp3 decodes the waves of the MP3 format offered after the PCM one, or
	// is nil when none is. The receive goroutine alone uses it.
	mp3 *mp3Decoder

	mu           sync.Mutex
	clientFormat *audioFormat
	out          *player
	closed       bool

	// pending holds the first wave PDU of a two-PDU SNDC_WAVE until its
	// continuation arrives.
	pending     bool
	pendingTS   uint16
	pendingNo   uint16
	pendingBlk  byte
	pendingHead [4]byte
	// pendingSize is the length of the Wave PDU modulo 64 KiB: BodySize, 16
	// bits, counts the WaveInfo body and the audio, less the four bytes of
	// padding.
	pendingSize int

	// audioBuf is the receive goroutine's scratch for the bytes of a wave
	// that span two PDUs. It is valid until the next PDU.
	audioBuf []byte
}

// wave is one block of sound queued for the output.
type wave struct {
	audio     []byte
	timestamp uint16
	block     byte
	received  time.Time
	send      func([]byte) error
}

// player owns an output and the goroutine that writes to it, so that the
// receive goroutine never waits for the device: it only queues sound, and
// every open happens on this goroutine and every close off the receive one.
// SNDC_CLOSE releases the output, and the goroutine opens a new one through
// open when the next sound arrives; out is nil in between.
type player struct {
	open     func() (io.WriteCloser, error)
	log      *slog.Logger
	maxBytes int

	mu     sync.Mutex
	wake   *sync.Cond
	out    io.WriteCloser
	queue  []wave
	queued int
	spare  [][]byte
	// sound counts the SNDC_CLOSEs: an open that began before the last one
	// was for the sound that stopped, and neither its output nor its failure
	// belongs to the next one.
	sound  uint64
	closed bool
	// failures counts the output failures, or failed opens, since the output
	// last played or the server last stopped. Until retryAt the sound is
	// confirmed unplayed; then the next wave tries the device again, each
	// time after a longer wait, so a device that comes back a moment later
	// plays the rest of the sound.
	failures int
	retryAt  time.Time
	// releasing holds, for each output being closed in the background, a
	// channel closed once it is: the next open waits for them, since a
	// device that allows one stream at a time refuses it before.
	releasing []chan struct{}
	done      chan struct{}
}

// firstRetry and lastRetry bound the wait before a failed output is tried
// again; it doubles with each failure in a row. releaseWait bounds how long
// an open waits for the outputs released before it to close: a device that
// never finishes closing delays the next sound by that much, not for ever.
// Tests change them.
var (
	firstRetry  = 250 * time.Millisecond
	lastRetry   = 5 * time.Second
	releaseWait = time.Second
)

func newPlayer(out io.WriteCloser, open func() (io.WriteCloser, error), maxBytes int, log *slog.Logger) *player {
	p := &player{out: out, open: open, log: log, maxBytes: maxBytes, done: make(chan struct{})}
	p.wake = sync.NewCond(&p.mu)
	go p.run()
	return p
}

// enqueue copies audio and hands it to the player goroutine. It reports false
// when the player is closed or waiting to try a failed output again, and the
// wave then needs its confirmation from the caller. The waves it had to drop
// to stay within the bound are confirmed here.
func (p *player) enqueue(audio []byte, timestamp uint16, block byte, send func([]byte) error) bool {
	p.mu.Lock()
	if p.closed || (p.failures > 0 && time.Now().Before(p.retryAt)) {
		p.mu.Unlock()
		return false
	}
	limit := p.maxBytes
	if p.out == nil {
		// While the output opens, after waiting up to releaseWait for the
		// one released before it, the queue also holds that wait's worth: the
		// start of the next sound is kept for the device rather than dropped.
		limit += int(int64(p.maxBytes) * int64(releaseWait) / int64(maxQueuedMilliseconds*time.Millisecond))
	}
	var dropped []wave
	for len(p.queue) > 0 && p.queued+len(audio) > limit {
		oldest := p.queue[0]
		p.queue[0] = wave{}
		p.queue = p.queue[1:]
		p.queued -= len(oldest.audio)
		dropped = append(dropped, oldest)
	}
	var buffer []byte
	if n := len(p.spare); n > 0 && cap(p.spare[n-1]) >= len(audio) {
		buffer = p.spare[n-1][:len(audio)]
		p.spare = p.spare[:n-1]
	} else {
		buffer = make([]byte, len(audio))
	}
	copy(buffer, audio)
	p.queue = append(p.queue, wave{audio: buffer, timestamp: timestamp, block: block, received: time.Now(), send: send})
	p.queued += len(buffer)
	p.wake.Signal()
	p.mu.Unlock()
	for _, w := range dropped {
		p.log.Debug("rdpsnd: dropped sound the output could not take", "bytes", len(w.audio))
		confirm(w.send, w.timestamp, w.block, p.log)
	}
	return true
}

// failLocked records a failure of the output for the sound playing now and
// takes the sound still queued, which the caller confirms unplayed. p.mu is
// held.
func (p *player) failLocked() []wave {
	p.failures++
	wait := firstRetry
	for i := 1; i < p.failures && wait < lastRetry; i++ {
		wait *= 2
	}
	p.retryAt = time.Now().Add(min(wait, lastRetry))
	pending := p.queue
	p.queue, p.queued = nil, 0
	return pending
}

// releaseLocked closes an output off the receive goroutine and off the
// player's: a close waits for the device to stop, and it interrupts a Write
// stuck on a device that stopped draining. The next open waits for it. p.mu
// is held.
func (p *player) releaseLocked(out io.WriteCloser) {
	released := make(chan struct{})
	pending := p.releasing[:0]
	for _, ch := range p.releasing {
		select {
		case <-ch:
		default:
			pending = append(pending, ch)
		}
	}
	p.releasing = append(pending, released)
	go func() {
		defer close(released)
		out.Close()
	}()
}

// awaitReleased waits until the outputs this player released have closed, or
// until deadline. It reports whether they all closed.
func (p *player) awaitReleased(deadline time.Time) bool {
	p.mu.Lock()
	pending := append([]chan struct{}(nil), p.releasing...)
	p.mu.Unlock()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for _, ch := range pending {
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
	}
	return true
}

// awaitStopped waits until the goroutine has stopped and every output it
// released has closed, or until deadline. It reports whether they did.
func (p *player) awaitStopped(deadline time.Time) bool {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-p.done:
	case <-timer.C:
		return false
	}
	return p.awaitReleased(deadline)
}

func (p *player) run() {
	defer close(p.done)
	for {
		p.mu.Lock()
		for len(p.queue) == 0 && !p.closed {
			p.wake.Wait()
		}
		if p.closed {
			// close released the output.
			p.mu.Unlock()
			return
		}
		if p.out == nil {
			sound := p.sound
			p.mu.Unlock()
			if !p.awaitReleased(time.Now().Add(releaseWait)) {
				p.log.Warn("rdpsnd: the last output is still closing")
			}
			p.mu.Lock()
			if p.closed {
				// close ran while it waited: a closed player opens nothing.
				p.mu.Unlock()
				return
			}
			p.mu.Unlock()
			out, err := p.open()
			p.mu.Lock()
			if p.closed {
				// close ran while it opened.
				if err == nil {
					p.releaseLocked(out)
				}
				p.mu.Unlock()
				return
			}
			if err == nil && p.sound != sound && len(p.queue) == 0 {
				// The sound it was for stopped and nothing followed yet: the
				// pause holds no device.
				p.releaseLocked(out)
				p.mu.Unlock()
				continue
			}
			if err != nil {
				// A failure for a sound the server has since stopped is not
				// the next sound's: its waves try again.
				var pending []wave
				if p.sound == sound {
					pending = p.failLocked()
				}
				p.mu.Unlock()
				p.log.Warn("rdpsnd: cannot open the output", "error", err)
				// The channel keeps confirming: the server waits for it.
				for _, rest := range pending {
					confirm(rest.send, rest.timestamp, rest.block, p.log)
				}
				continue
			}
			// Opened for the sound now queued, after any SNDC_CLOSE that came
			// meanwhile.
			p.out = out
		}
		w := p.queue[0]
		p.queue[0] = wave{}
		p.queue = p.queue[1:]
		p.queued -= len(w.audio)
		out := p.out
		p.mu.Unlock()

		_, err := out.Write(w.audio)
		if err != nil {
			p.mu.Lock()
			if p.closed {
				// After close the channel may be gone: nothing more is sent.
				p.mu.Unlock()
				return
			}
			// SNDC_CLOSE takes the output it releases: an error from that one
			// ends nothing.
			owned := p.out == out
			var pending []wave
			if owned {
				p.out = nil
				pending = p.failLocked()
				p.releaseLocked(out)
			}
			p.mu.Unlock()
			if owned {
				p.log.Warn("rdpsnd: player stopped", "error", err)
			}
			// The channel keeps confirming: the server waits for it.
			confirm(w.send, w.timestamp, w.block, p.log)
			for _, rest := range pending {
				confirm(rest.send, rest.timestamp, rest.block, p.log)
			}
			continue
		}
		p.mu.Lock()
		if p.closed {
			// After close the channel may be gone: nothing more is sent.
			p.mu.Unlock()
			return
		}
		p.failures = 0
		if len(p.spare) < 8 {
			p.spare = append(p.spare, w.audio[:0])
		}
		p.mu.Unlock()
		// The render time is the receive timestamp plus how long the sound
		// took to reach the device; the server uses it to adapt.
		elapsed := time.Since(w.received).Milliseconds()
		confirm(w.send, uint16((uint32(w.timestamp)+uint32(elapsed))&0xFFFF), w.block, p.log)
	}
}

// stop handles SNDC_CLOSE: the server has stopped the sound, as it does when
// the sound pauses or one track ends before the next. The sound still queued
// is dropped and confirmed, as enqueue confirms the sound it drops, and the
// output is released; the next sound opens a new one, on the default device
// of that moment. Failures of the sound that stopped are forgotten, so the
// next sound tries the device at once.
func (p *player) stop() {
	p.mu.Lock()
	dropped := p.queue
	p.queue, p.queued = nil, 0
	if !p.closed {
		p.sound++
		p.failures = 0
		if p.out != nil {
			p.releaseLocked(p.out)
			p.out = nil
		}
	}
	p.mu.Unlock()
	for _, w := range dropped {
		confirm(w.send, w.timestamp, w.block, p.log)
	}
}

// close stops the goroutine and releases the output; sound not yet written is
// discarded. Closing the output returns a Write waiting for room, and an
// output the goroutine is opening is released by the goroutine once it opens.
// close then waits, for at most releaseWait, until the goroutine has stopped
// and the outputs have closed: the caller may open the device again at once
// (a new negotiation, or the next connection), which a device that plays one
// stream at a time refuses before, and nothing is sent after close returns. A
// device that never finishes closing delays the caller by that bound, not for
// ever.
func (p *player) close() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.queue, p.queued = nil, 0
		if p.out != nil {
			p.releaseLocked(p.out)
			p.out = nil
		}
		p.wake.Broadcast()
	}
	p.mu.Unlock()
	if !p.awaitStopped(time.Now().Add(releaseWait)) {
		p.log.Warn("rdpsnd: the output is still closing")
	}
}

// audioFormat is AUDIO_FORMAT (MS-RDPEA 2.2.2.1).
type audioFormat struct {
	Tag           uint16
	Channels      uint16
	SampleRate    uint32
	AvgBytes      uint32
	BlockAlign    uint16
	BitsPerSample uint16
	Extra         []byte
}

// NewHandler returns a handler that writes before a PDU to send and opens a
// player through output. The logger may be nil.
func NewHandler(send func([]byte) error, output Output, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Handler{send: send, output: output, log: log}
}

// ProcessPDU handles one complete PDU from the rdpsnd channel.
func (h *Handler) ProcessPDU(data []byte) {
	h.mu.Lock()
	closed := h.closed
	h.mu.Unlock()
	if closed {
		return
	}
	if h.pending {
		h.waveContinuation(data)
		return
	}
	message, body, err := decode(data)
	if err != nil {
		h.log.Warn("rdpsnd: bad PDU", "error", err)
		h.dropped()
		return
	}
	switch message {
	case sndcFormats:
		h.serverFormatsPDU(body)
	case sndcTraining:
		h.training(body)
	case sndcWave:
		// BodySize wraps for a wave over 64 KiB: the WaveInfo body is read
		// as it came.
		h.waveInfo(data[sndProlog:], int(binary.LittleEndian.Uint16(data[2:4])))
	case sndcWave2:
		h.wave2(body)
	case sndcClose:
		h.closeChannel()
	case sndcQualityMode, sndcSetVolume, sndcSetPitch:
		// Quality is chosen by the server; volume and pitch are the local
		// system's, which this client does not override.
	default:
		h.log.Debug("rdpsnd: unknown PDU", "type", message, "bytes", len(body))
	}
}

// SetSendFn changes the channel replies go out on. The static rdpsnd channel
// and the AUDIO_PLAYBACK_DVC dynamic channel carry the same PDUs; a session
// may switch from one to the other, so the caller sets this before handing
// the handler data from a channel. It is called from the receive goroutine.
func (h *Handler) SetSendFn(send func([]byte) error) {
	h.send = send
}

// Reset forgets the negotiated format and releases the player, so that the
// channel can be negotiated again (for example when the server closes the
// dynamic channel and falls back to the static one).
func (h *Handler) Reset() {
	h.pending = false
	h.serverFormats = nil
	h.version = 0
	h.mp3 = nil
	h.closePlayer()
}

// Close ends the channel for good and releases the player.
func (h *Handler) Close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.closePlayer()
}

// closeChannel handles SNDC_CLOSE. The server plays again with waves in the
// format it negotiated, sending no new formats, so the format and the player
// stay; the player releases the output until the sound comes back.
func (h *Handler) closeChannel() {
	// xrdp encodes on after the close with the same encoder; a server that
	// starts a new stream breaks it, which the decoder then finds.
	h.dropped()
	h.mu.Lock()
	out := h.out
	h.mu.Unlock()
	if out != nil {
		out.stop()
	}
}

func (h *Handler) closePlayer() {
	h.mu.Lock()
	out := h.out
	h.out = nil
	h.clientFormat = nil
	h.mu.Unlock()
	if out != nil {
		out.close()
	}
}

// setPlayer replaces the player, closing the one it replaces.
func (h *Handler) setPlayer(out io.WriteCloser, format *audioFormat) {
	output, rate, channels := h.output, format.SampleRate, format.Channels
	open := func() (io.WriteCloser, error) { return output(rate, channels) }
	h.mu.Lock()
	if h.closed {
		// Close ran while the device opened: a closed handler plays nothing.
		h.mu.Unlock()
		out.Close()
		return
	}
	next := newPlayer(out, open, int(format.AvgBytes)*maxQueuedMilliseconds/1000, h.log)
	previous := h.out
	h.out = next
	h.clientFormat = format
	h.mu.Unlock()
	if previous != nil {
		previous.close()
	}
}

func (h *Handler) serverFormatsPDU(body []byte) {
	if len(body) < formatsHeader {
		h.log.Warn("rdpsnd: formats PDU too short", "bytes", len(body))
		return
	}
	count := int(binary.LittleEndian.Uint16(body[14:16]))
	version := binary.LittleEndian.Uint16(body[17:19])
	h.version = min(version, maxClientVersion)

	h.serverFormats = h.serverFormats[:0]
	offset := formatsHeader
	for i := 0; i < count; i++ {
		format, used, err := parseFormat(body, offset)
		if err != nil {
			h.log.Warn("rdpsnd: unreadable server format", "index", i, "error", err)
			break
		}
		h.serverFormats = append(h.serverFormats, format)
		offset += used
	}

	h.closePlayer()
	h.mp3 = nil
	chosen, writer := h.chooseFormat()
	if chosen != nil {
		h.setPlayer(writer, chosen)
		h.log.Debug("rdpsnd: negotiated PCM",
			"rate", chosen.SampleRate, "channels", chosen.Channels)
		if offer := mp3Offer(h.serverFormats, chosen); offer != nil {
			h.mp3 = newMP3Decoder(*offer, h.log)
			h.log.Debug("rdpsnd: offering MP3", "rate", offer.SampleRate)
		}
	}
	h.sendClientFormats()
	if h.version >= qualityModeVersion {
		h.sendQualityMode()
	}
}

// chooseFormat picks the best PCM format the caller's player accepts. Formats
// are tried from the best quality down, so a machine that cannot play one
// sample rate can still play another.
func (h *Handler) chooseFormat() (*audioFormat, io.WriteCloser) {
	candidates := make([]audioFormat, 0, len(h.serverFormats))
	for _, format := range h.serverFormats {
		if format.Tag != waveFormatPCM || format.BitsPerSample != 16 {
			continue
		}
		if format.Channels < 1 || format.Channels > 2 {
			continue
		}
		if format.SampleRate < 8000 || format.SampleRate > 192000 {
			continue
		}
		candidates = append(candidates, format)
	}
	// Higher score first: more channels, then a higher sample rate.
	for i := 1; i < len(candidates); i++ {
		for j := i; j > 0 && formatScore(candidates[j]) > formatScore(candidates[j-1]); j-- {
			candidates[j], candidates[j-1] = candidates[j-1], candidates[j]
		}
	}
	if h.output != nil {
		for i := range candidates {
			chosen := candidates[i]
			writer, err := h.output(chosen.SampleRate, chosen.Channels)
			if err == nil {
				chosen.AvgBytes = chosen.SampleRate * uint32(chosen.Channels) * 2
				chosen.BlockAlign = chosen.Channels * 2
				return &chosen, writer
			}
			h.log.Debug("rdpsnd: cannot play a server format",
				"rate", chosen.SampleRate, "channels", chosen.Channels, "error", err)
		}
	}
	return nil, nil
}

func formatScore(format audioFormat) int {
	return int(format.Channels)*1_000_000 + int(format.SampleRate)
}

func (h *Handler) sendClientFormats() {
	formats := []audioFormat(nil)
	if h.clientFormat != nil {
		formats = append(formats, *h.clientFormat)
		if h.mp3 != nil {
			formats = append(formats, h.mp3.format)
		}
	}
	size := formatsHeader
	for i := range formats {
		size += audioFormatFixed + len(formats[i].Extra)
	}
	body := make([]byte, size)
	binary.LittleEndian.PutUint32(body[0:4], tssndcapsAlive)
	binary.LittleEndian.PutUint16(body[14:16], uint16(len(formats)))
	binary.LittleEndian.PutUint16(body[17:19], h.version)
	offset := formatsHeader
	for i := range formats {
		offset += encodeFormat(body, offset, formats[i])
	}
	h.sendPDU(sndcFormats, body[:offset])
}

func (h *Handler) sendQualityMode() {
	var body [4]byte
	binary.LittleEndian.PutUint16(body[0:2], qualityModeHigh)
	h.sendPDU(sndcQualityMode, body[:])
}

// training echoes the server's training packet. PCM needs no training, but a
// server that sends it before choosing a format expects the confirmation.
func (h *Handler) training(body []byte) {
	if len(body) < 4 {
		return
	}
	h.sendPDU(sndcTraining, body[:4])
}

// waveInfo reads the header of a two-PDU SNDC_WAVE. The first four audio
// bytes travel in this PDU; the rest arrive in the continuation, whose own
// four-byte body prefix is padding to replace with them.
func (h *Handler) waveInfo(body []byte, bodySize int) {
	if len(body) < 12 {
		h.log.Warn("rdpsnd: wave info too short", "bytes", len(body))
		h.dropped()
		return
	}
	h.pending = true
	h.pendingTS = binary.LittleEndian.Uint16(body[0:2])
	h.pendingNo = binary.LittleEndian.Uint16(body[2:4])
	h.pendingBlk = body[4]
	copy(h.pendingHead[:], body[8:12])
	h.pendingSize = (bodySize - 12 + 4) & 0xFFFF
}

func (h *Handler) waveContinuation(data []byte) {
	h.pending = false
	// The Wave PDU has no header (MS-RDPEA 2.2.3.4): four bytes of padding,
	// where the four audio bytes the WaveInfo PDU carried go, then the rest
	// of the audio.
	// The wave is the longest length the PDU holds that BodySize gives modulo
	// 64 KiB: anything after it is padding. A shorter PDU is not the wave.
	body := data
	if len(body) >= h.pendingSize {
		body = body[:h.pendingSize+(len(body)-h.pendingSize)/0x10000*0x10000]
	}
	if len(body) < h.pendingSize || len(body) < 4 || len(body) > maxWaveBytes {
		h.log.Warn("rdpsnd: unreadable wave continuation", "bytes", len(data), "want", h.pendingSize)
		h.dropped()
		h.confirm(h.pendingTS, h.pendingBlk)
		return
	}
	h.audioBuf = grow(h.audioBuf, len(body))
	copy(h.audioBuf, body)
	copy(h.audioBuf[0:4], h.pendingHead[:])
	h.play(h.audioBuf, h.pendingTS, h.pendingNo, h.pendingBlk)
}

// wave2 reads a single SNDC_WAVE2 PDU (channel version 6 and newer).
// dropped tells the MP3 decoder that a wave it may have continued in is
// lost.
func (h *Handler) dropped() {
	if h.mp3 != nil {
		h.mp3.gap()
	}
}

func (h *Handler) wave2(body []byte) {
	if len(body) < 12 {
		h.log.Warn("rdpsnd: wave PDU too short", "bytes", len(body))
		h.dropped()
		return
	}
	timestamp := binary.LittleEndian.Uint16(body[0:2])
	formatNo := binary.LittleEndian.Uint16(body[2:4])
	block := body[4]
	audio := body[12:]
	if len(audio) > maxWaveBytes {
		h.log.Warn("rdpsnd: wave PDU too large", "bytes", len(audio))
		h.dropped()
		h.confirm(timestamp, block)
		return
	}
	h.play(audio, timestamp, formatNo, block)
}

// play confirms the PDU on arrival — the server uses that first confirmation
// to measure network latency — and queues it for the player goroutine, which
// confirms again with the render time added once the output has taken it. The
// server uses that to adapt.
func (h *Handler) play(audio []byte, timestamp, formatNo uint16, block byte) {
	start := time.Now()
	h.confirm(timestamp, block)
	h.mu.Lock()
	out := h.out
	negotiated := h.clientFormat != nil
	h.mu.Unlock()
	if negotiated && h.mp3 != nil {
		switch formatNo {
		case mp3FormatNo:
			// The PCM of the frames this wave completes plays, and
			// confirms the wave, as a PCM wave does.
			audio, formatNo = h.mp3.decode(audio), 0
		case 0:
			// xrdp sends a wave as PCM where lame returned nothing for it,
			// or where MP3 was no smaller, dropping the MP3.
			h.mp3.gap()
		}
	}
	if !negotiated || formatNo != 0 {
		if len(audio) > 0 {
			h.log.Debug("rdpsnd: audio for an unoffered format", "format", formatNo)
		}
		h.confirm(timestamp, block)
		return
	}
	if out != nil && len(audio) > 0 && out.enqueue(audio, timestamp, block, h.send) {
		return
	}
	elapsed := time.Since(start).Milliseconds()
	h.confirm(uint16((uint32(timestamp)+uint32(elapsed))&0xFFFF), block)
}

func (h *Handler) confirm(timestamp uint16, block byte) {
	confirm(h.send, timestamp, block, h.log)
}

func confirm(send func([]byte) error, timestamp uint16, block byte, log *slog.Logger) {
	var pdu [sndProlog + 4]byte
	pdu[0] = sndcWaveConfirm
	binary.LittleEndian.PutUint16(pdu[2:4], 4)
	binary.LittleEndian.PutUint16(pdu[4:6], timestamp)
	pdu[6] = block
	if err := send(pdu[:]); err != nil {
		log.Warn("rdpsnd: confirm failed", "error", err)
	}
}

func (h *Handler) sendPDU(message byte, body []byte) {
	buffer := make([]byte, sndProlog+len(body))
	buffer[0] = message
	binary.LittleEndian.PutUint16(buffer[2:4], uint16(len(body)))
	copy(buffer[sndProlog:], body)
	if err := h.send(buffer); err != nil {
		h.log.Warn("rdpsnd: send failed", "message", message, "error", err)
	}
}

func decode(data []byte) (byte, []byte, error) {
	if len(data) < sndProlog {
		return 0, nil, fmt.Errorf("PDU of %d bytes", len(data))
	}
	size := int(binary.LittleEndian.Uint16(data[2:4]))
	if sndProlog+size > len(data) {
		size = len(data) - sndProlog
	}
	return data[0], data[sndProlog : sndProlog+size], nil
}

func parseFormat(data []byte, offset int) (audioFormat, int, error) {
	if offset+audioFormatFixed > len(data) {
		return audioFormat{}, 0, fmt.Errorf("format header past the end")
	}
	format := audioFormat{
		Tag:           binary.LittleEndian.Uint16(data[offset:]),
		Channels:      binary.LittleEndian.Uint16(data[offset+2:]),
		SampleRate:    binary.LittleEndian.Uint32(data[offset+4:]),
		AvgBytes:      binary.LittleEndian.Uint32(data[offset+8:]),
		BlockAlign:    binary.LittleEndian.Uint16(data[offset+12:]),
		BitsPerSample: binary.LittleEndian.Uint16(data[offset+14:]),
	}
	extra := int(binary.LittleEndian.Uint16(data[offset+16:]))
	used := audioFormatFixed + extra
	if offset+used > len(data) {
		return audioFormat{}, 0, fmt.Errorf("format extra data past the end")
	}
	if extra > 0 {
		format.Extra = append([]byte(nil), data[offset+audioFormatFixed:offset+used]...)
	}
	return format, used, nil
}

func encodeFormat(data []byte, offset int, format audioFormat) int {
	binary.LittleEndian.PutUint16(data[offset:], format.Tag)
	binary.LittleEndian.PutUint16(data[offset+2:], format.Channels)
	binary.LittleEndian.PutUint32(data[offset+4:], format.SampleRate)
	binary.LittleEndian.PutUint32(data[offset+8:], format.AvgBytes)
	binary.LittleEndian.PutUint16(data[offset+12:], format.BlockAlign)
	binary.LittleEndian.PutUint16(data[offset+14:], format.BitsPerSample)
	binary.LittleEndian.PutUint16(data[offset+16:], uint16(len(format.Extra)))
	copy(data[offset+audioFormatFixed:], format.Extra)
	return audioFormatFixed + len(format.Extra)
}

func grow(buffer []byte, size int) []byte {
	if cap(buffer) < size {
		return make([]byte, size)
	}
	return buffer[:size]
}
