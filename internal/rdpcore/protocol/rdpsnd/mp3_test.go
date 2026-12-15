package rdpsnd

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"
)

// mp3Format is the MP3 format xrdp offers.
func mp3Format(rate uint32) audioFormat {
	return audioFormat{
		Tag:        waveFormatMP3,
		Channels:   2,
		SampleRate: rate,
		AvgBytes:   176400,
		BlockAlign: 4,
		Extra:      []byte{0x01, 0x00, 0x02, 0x00, 0x00, 0x00, 0xb6, 0x00, 0x01, 0x00, 0x71, 0x05},
	}
}

// xrdpWave is one wave as xrdp sends it: MP3, or PCM where MP3 did not make
// it smaller.
type xrdpWave struct {
	mp3   bool
	audio []byte
	// unreadable sends the wave as a WaveInfo PDU whose Wave PDU is short:
	// the handler drops it.
	unreadable bool
}

// xrdpTone returns the waves xrdp sends for one second of a 440 Hz tone on
// the left and 660 Hz on the right, encoded as xrdp's chansrv encodes: one
// lame encoder at quality 7 for 11520-byte waves of 44.1 kHz stereo.
func xrdpTone(t *testing.T) []xrdpWave {
	t.Helper()
	data, err := os.ReadFile("testdata/xrdp-mp3-tone.bin")
	if err != nil {
		t.Fatal(err)
	}
	var waves []xrdpWave
	for len(data) > 0 {
		if len(data) < 5 {
			t.Fatal("truncated wave")
		}
		n := int(binary.LittleEndian.Uint32(data[1:5]))
		waves = append(waves, xrdpWave{mp3: data[0] == 1, audio: data[5 : 5+n]})
		data = data[5+n:]
	}
	return waves
}

func waveIn(t *testing.T, formatNo uint16, block byte, audio []byte) []byte {
	t.Helper()
	body := make([]byte, 12+len(audio))
	binary.LittleEndian.PutUint16(body[2:4], formatNo)
	body[4] = block
	copy(body[12:], audio)
	return pdu(t, sndcWave2, body)
}

// playWaves sends the waves as xrdp does and returns the PCM played once
// every wave is confirmed.
func playWaves(t *testing.T, handler *Handler, captured *capture, waves []xrdpWave) []byte {
	t.Helper()
	for i, w := range waves {
		formatNo := uint16(0)
		if w.mp3 {
			formatNo = mp3FormatNo
		}
		want := 2
		if w.unreadable {
			info := waveInfoPDU(t, w.audio)
			binary.LittleEndian.PutUint16(info[sndProlog+2:], formatNo)
			info[sndProlog+4] = byte(i)
			handler.ProcessPDU(info)
			handler.ProcessPDU(w.audio[:len(w.audio)/2])
			want = 1
		} else {
			handler.ProcessPDU(waveIn(t, formatNo, byte(i), w.audio))
		}
		// One wave at a time, as the server paces them: the queue holds
		// half a second.
		eventually(t, "the wave confirmed as played", func() bool { return confirmations(captured)[byte(i)] >= want })
	}
	return captured.writer.played()
}

// toneFrequencies returns the frequencies of the left and right channels of
// PCM between two times, counted by zero crossings.
func toneFrequencies(pcm []byte, from, to float64) (left, right float64) {
	start, end := int(from*44100), int(to*44100)
	if end*4 > len(pcm) {
		end = len(pcm) / 4
	}
	crossings := [2]int{}
	for i := start + 1; i < end; i++ {
		for c := 0; c < 2; c++ {
			before := int16(binary.LittleEndian.Uint16(pcm[(i-1)*4+c*2:]))
			now := int16(binary.LittleEndian.Uint16(pcm[i*4+c*2:]))
			if (before < 0) != (now < 0) {
				crossings[c]++
			}
		}
	}
	seconds := float64(end-start) / 44100
	return float64(crossings[0]) / 2 / seconds, float64(crossings[1]) / 2 / seconds
}

// assertNoNoise fails when a sample is far louder than the tone, as the
// sound of a frame decoded with the wrong data is.
func assertNoNoise(t *testing.T, pcm []byte) {
	t.Helper()
	for i := 0; i+1 < len(pcm); i += 2 {
		if v := int16(binary.LittleEndian.Uint16(pcm[i:])); v > 12000 || v < -12000 {
			t.Fatalf("sample %d at %.3fs is %d: noise, not the tone of 8000 at most", i/2, float64(i)/4/44100, v)
		}
	}
}

func assertTone(t *testing.T, pcm []byte, from, to float64) {
	t.Helper()
	left, right := toneFrequencies(pcm, from, to)
	if math.Abs(left-440) > 5 || math.Abs(right-660) > 5 {
		t.Errorf("played %.0f Hz left and %.0f Hz right from %.2fs to %.2fs, want 440 and 660", left, right, from, to)
	}
}

func newMP3Handler(t *testing.T) (*Handler, *capture) {
	t.Helper()
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 6, pcm(44100, 2), pcm(22050, 2), mp3Format(44100)))
	captured.pdus = nil
	return handler, captured
}

func clientFormats(t *testing.T, captured *capture) []audioFormat {
	t.Helper()
	sent := captured.sent()
	if len(sent) < 1 || sent[0][0] != sndcFormats {
		t.Fatalf("first response is not a formats PDU: %v", sent)
	}
	body := sent[0][sndProlog:]
	var formats []audioFormat
	offset := formatsHeader
	for i := 0; i < int(binary.LittleEndian.Uint16(body[14:16])); i++ {
		format, used, err := parseFormat(body, offset)
		if err != nil {
			t.Fatal(err)
		}
		formats = append(formats, format)
		offset += used
	}
	return formats
}

func TestMP3IsOfferedAfterPCMAtItsRate(t *testing.T) {
	handler, captured := newTestHandler(t)
	handler.ProcessPDU(serverFormats(t, 6, pcm(44100, 2), mp3Format(44100)))
	formats := clientFormats(t, captured)
	if len(formats) != 2 || formats[0].Tag != waveFormatPCM || formats[1].Tag != waveFormatMP3 {
		t.Fatalf("offered %+v, want PCM then MP3", formats)
	}
	// The server finds its format by its fields and data: they come back as
	// the server sent them.
	if want := mp3Format(44100); formats[1].SampleRate != want.SampleRate || formats[1].AvgBytes != want.AvgBytes ||
		formats[1].BlockAlign != want.BlockAlign || !bytes.Equal(formats[1].Extra, want.Extra) {
		t.Errorf("offered MP3 %+v, want %+v", formats[1], want)
	}
}

func TestMP3IsNotOfferedForAnotherOutput(t *testing.T) {
	for name, c := range map[string]struct {
		server []audioFormat
		output func(uint32, uint16) (io.WriteCloser, error)
	}{
		// The PCM played is at 48 kHz; MP3 decodes to 44.1 kHz.
		"another rate": {server: []audioFormat{pcm(48000, 2), mp3Format(44100)}},
		// An MPEG-2 rate, whose frames this client does not read.
		"an MPEG-2 rate": {server: []audioFormat{pcm(22050, 2), mp3Format(22050)}},
		// The output takes one channel; MP3 decodes to two.
		"one channel": {
			server: []audioFormat{pcm(44100, 2), pcm(44100, 1), mp3Format(44100)},
			output: func(_ uint32, channels uint16) (io.WriteCloser, error) {
				if channels != 1 {
					return nil, errors.New("stereo is not available")
				}
				return &captureWriter{}, nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			captured := &capture{writer: &captureWriter{}}
			output := c.output
			if output == nil {
				output = func(uint32, uint16) (io.WriteCloser, error) { return captured.writer, nil }
			}
			handler := NewHandler(captured.send, output, nil)
			handler.ProcessPDU(serverFormats(t, 6, c.server...))
			if formats := clientFormats(t, captured); len(formats) != 1 || formats[0].Tag != waveFormatPCM {
				t.Errorf("offered %+v, want PCM alone", formats)
			}
		})
	}
}

func TestXrdpMP3WavesPlayTheirSound(t *testing.T) {
	handler, captured := newMP3Handler(t)
	waves := xrdpTone(t)
	played := playWaves(t, handler, captured, waves)
	// The encoder holds back its last frames until more sound comes: all but
	// those play.
	if seconds := float64(len(played)) / 4 / 44100; seconds < 0.9 || seconds > 1.1 {
		t.Errorf("played %.2fs of sound, want about 1s", seconds)
	}
	assertTone(t, played, 0.1, 0.9)
	assertNoNoise(t, played)
}

func TestXrdpMP3PlaysOnWhereTheStreamBreaks(t *testing.T) {
	for name, c := range map[string]func([]xrdpWave) []xrdpWave{
		// A client connecting to a server whose encoder already ran.
		"joined part way": func(waves []xrdpWave) []xrdpWave { return waves[5:] },
		// xrdp sends a wave as PCM where MP3 is no smaller, dropping its MP3
		// bytes.
		"a wave sent as PCM": func(waves []xrdpWave) []xrdpWave {
			out := append([]xrdpWave(nil), waves...)
			out[4] = xrdpWave{audio: make([]byte, 11520)}
			return out
		},
		"a wave the handler cannot read": func(waves []xrdpWave) []xrdpWave {
			out := append([]xrdpWave(nil), waves...)
			out[4].unreadable = true
			return out
		},
		"bytes that are no MP3": func(waves []xrdpWave) []xrdpWave {
			out := append([]xrdpWave(nil), waves[:4]...)
			noise := make([]byte, 3000)
			for i := range noise {
				noise[i] = byte(i*7 + i/3)
			}
			out = append(out, xrdpWave{mp3: true, audio: noise})
			return append(out, waves[4:]...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			handler, captured := newMP3Handler(t)
			played := playWaves(t, handler, captured, c(xrdpTone(t)))
			// The sound after the break is the tone.
			seconds := float64(len(played)) / 4 / 44100
			if seconds < 0.6 {
				t.Fatalf("played %.2fs of sound, want the rest of the tone", seconds)
			}
			assertTone(t, played, seconds-0.4, seconds-0.05)
			// Nor does the break itself sound.
			assertNoNoise(t, played)
		})
	}
}

func TestAnMP3WaveIsConfirmedWhileItCompletesNoFrame(t *testing.T) {
	handler, captured := newMP3Handler(t)
	waves := xrdpTone(t)
	// The first bytes of a frame: nothing to play yet.
	handler.ProcessPDU(waveIn(t, mp3FormatNo, 1, waves[0].audio[:100]))
	eventually(t, "the wave's confirmations", func() bool { return confirmations(captured)[1] == 2 })
	if played := captured.writer.played(); len(played) != 0 {
		t.Errorf("played %d bytes, want nothing", len(played))
	}
}

func TestRenegotiationStartsTheMP3StreamAfresh(t *testing.T) {
	handler, captured := newMP3Handler(t)
	waves := xrdpTone(t)
	// Half a stream, then the server negotiates again and starts over.
	handler.ProcessPDU(waveIn(t, mp3FormatNo, 0, waves[0].audio[:700]))
	handler.ProcessPDU(serverFormats(t, 6, pcm(44100, 2), mp3Format(44100)))
	captured.mu.Lock()
	captured.pdus = nil
	captured.mu.Unlock()
	played := playWaves(t, handler, captured, waves)
	assertTone(t, played, 0.1, 0.9)
}

// FuzzMP3Decoder feeds the decoder what a server could send as MP3 waves.
func FuzzMP3Decoder(f *testing.F) {
	tone := make([]byte, 0, 1<<14)
	data, err := os.ReadFile("testdata/xrdp-mp3-tone.bin")
	if err != nil {
		f.Fatal(err)
	}
	for len(data) >= 5 {
		n := int(binary.LittleEndian.Uint32(data[1:5]))
		tone = append(tone, data[5:5+n]...)
		data = data[5+n:]
	}
	f.Add(tone[:2000], 300)
	f.Add(tone[1000:3000], 7)
	f.Fuzz(func(t *testing.T, stream []byte, cut int) {
		d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
		if cut < 1 {
			cut = 1
		}
		for len(stream) > 0 {
			n := min(cut, len(stream))
			if pcm := d.decode(stream[:n]); len(pcm)%mp3PCMFrame != 0 {
				t.Fatalf("decoded %d bytes, not whole frames", len(pcm))
			}
			stream = stream[n:]
		}
	})
}

// A wave full of headers that start no stream is passed over in one sweep:
// the decoder runs on the receive goroutine, which the screen waits for.
func TestAnMP3WaveOfFalseHeadersIsPassedOverQuickly(t *testing.T) {
	wave := bytes.Repeat([]byte{0xFF, 0xFB, 0x10, 0x00, 0x00, 0x00}, maxWaveBytes/6)
	d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
	start := time.Now()
	if pcm := d.decode(wave); len(pcm) != 0 {
		t.Errorf("decoded %d bytes from no stream", len(pcm))
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %v to pass over %d bytes", took, len(wave))
	}
	if len(d.pending) > 2000 {
		t.Errorf("kept %d bytes after passing over them", len(d.pending))
	}
}

// xrdp drops the MP3 of a wave it sends as PCM: the frame begun before it

// A wave of many small frames decodes to no more sound than a PCM wave may
// carry.
func TestAnMP3WaveDecodesToBoundedSound(t *testing.T) {
	waves := xrdpTone(t)
	var stream []byte
	for _, w := range waves {
		stream = append(stream, w.audio...)
	}
	// The tone's frames, over and over: far more frames than the bound.
	var wave []byte
	for len(wave)+len(stream) <= maxWaveBytes {
		wave = append(wave, stream...)
	}
	d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
	if pcm := d.decode(wave); len(pcm) > maxMP3PCM {
		t.Errorf("decoded %d bytes from one wave, want %d at most", len(pcm), maxMP3PCM)
	}
	if cap(d.pending) > keptMP3Buffer {
		t.Errorf("kept a buffer of %d bytes after the wave", cap(d.pending))
	}
	// The next waves start afresh and play.
	if pcm := d.decode(append(append([]byte(nil), waves[1].audio...), waves[2].audio...)); len(pcm) == 0 {
		t.Error("the waves after it played nothing")
	}
	if cap(d.pcm) > keptMP3Buffer {
		t.Errorf("kept a buffer of %d bytes after a small wave", cap(d.pcm))
	}
}

// xrdp also sends a wave as PCM where lame returned no MP3 for it: nothing of
// the stream is lost, and none of it goes unplayed.
func TestAPCMWaveThatLosesNoMP3LosesNoSound(t *testing.T) {
	handler, captured := newMP3Handler(t)
	plain := len(playWaves(t, handler, captured, xrdpTone(t)))

	handler, captured = newMP3Handler(t)
	waves := xrdpTone(t)
	// Two such waves in a row, and nothing of the stream lost.
	between := xrdpWave{audio: make([]byte, 4000)}
	waves = append(waves[:5:5], append([]xrdpWave{between, between}, waves[5:]...)...)
	played := playWaves(t, handler, captured, waves)
	if len(played) != plain+2*len(between.audio) {
		t.Errorf("played %d bytes, want the %d of the stream and the %d of the PCM waves", len(played), plain, 2*len(between.audio))
	}
	assertNoNoise(t, played)
}

// Every wave the handler cannot read may have carried MP3 bytes: the
// decoder goes on only where a frame follows the one it holds.
func TestEveryUnreadableWaveIsAGapInTheMP3Stream(t *testing.T) {
	for name, send := range map[string]func(*testing.T, *Handler){
		"a short Wave PDU": func(t *testing.T, h *Handler) {
			info := waveInfoPDU(t, make([]byte, 1000))
			binary.LittleEndian.PutUint16(info[sndProlog+2:], mp3FormatNo)
			h.ProcessPDU(info)
			h.ProcessPDU(make([]byte, 500))
		},
		"a short WaveInfo PDU": func(t *testing.T, h *Handler) {
			h.ProcessPDU(pdu(t, sndcWave, make([]byte, 8)))
		},
		"a short Wave2 PDU": func(t *testing.T, h *Handler) {
			h.ProcessPDU(pdu(t, sndcWave2, make([]byte, 8)))
		},
		"a PDU too short to read": func(t *testing.T, h *Handler) {
			h.ProcessPDU([]byte{sndcWave2, 0})
		},
		// The stream may go on after the close, as xrdp's does, or start
		// anew.
		"a close": func(t *testing.T, h *Handler) {
			h.ProcessPDU(pdu(t, sndcClose, nil))
		},
	} {
		t.Run(name, func(t *testing.T) {
			handler, _ := newMP3Handler(t)
			handler.ProcessPDU(waveIn(t, mp3FormatNo, 0, xrdpTone(t)[0].audio))
			if !handler.mp3.synced || len(handler.mp3.pending) == 0 {
				t.Fatal("the stream did not start part way through a frame")
			}
			send(t, handler)
			if handler.mp3.synced || !handler.mp3.gapped {
				t.Error("the stream went on as if nothing was lost")
			}
		})
	}
}

// A wave that ends on a frame leaves nothing to show the stream goes on
// after a gap: the decoder starts afresh, and the sound after the lost MP3
// is not noise.
func TestAGapAfterAWholeFrameStartsTheStreamAfresh(t *testing.T) {
	d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
	waves := xrdpTone(t)
	var stream []byte
	for _, w := range waves {
		stream = append(stream, w.audio...)
	}
	// Cut the stream on frames: the first part ends on one.
	at := 0
	for i := 0; i < 8; i++ {
		at += mp3FrameSize(stream[at:])
	}
	d.decode(stream[:at])
	if !d.synced || len(d.pending) != 0 {
		t.Fatalf("pending %d bytes after whole frames", len(d.pending))
	}
	d.gap()
	if d.gapped {
		t.Error("a gap with no frame held keeps the decoder")
	}
	// Frames are lost, then the stream goes on: the decoder starts afresh.
	lost := at
	for i := 0; i < 4; i++ {
		lost += mp3FrameSize(stream[lost:])
	}
	if d.decode(stream[lost:]); d.dec == nil {
		t.Fatal("the stream did not go on")
	}
}

// After a gap, a frame found past where the stream left off does not go on
// with the decoder, even when it is completed by a later wave.
func TestAFrameFoundPastAGapStartsTheStreamAfresh(t *testing.T) {
	d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
	waves := xrdpTone(t)
	var stream []byte
	for _, w := range waves {
		stream = append(stream, w.audio...)
	}
	frames := []int{0}
	for at := 0; at < len(stream); {
		at += mp3FrameSize(stream[at:])
		frames = append(frames, at)
	}
	// Part of frame 8 held, then a gap.
	d.decode(stream[:frames[8]+100])
	before := d.dec
	d.gap()
	// The stream goes on at frame 12, MP3 lost before it, and the wave cuts
	// frame 12 short: enough to pass over the held frame and find frame 12,
	// not to check what follows it.
	d.decode(stream[frames[12] : frames[12]+400])
	d.decode(stream[frames[12]+400 : frames[16]])
	if d.dec == before {
		t.Error("the decoder of the stream before the gap decoded a frame past it")
	}
}

// A wave of frames that decode to no sound costs no more than one that
// decodes to the most a wave may carry: past as many frames, the rest of the
// wave is dropped.
func TestAnMP3WaveOfMutedFramesIsBounded(t *testing.T) {
	stream := []byte(nil)
	for _, w := range xrdpTone(t) {
		stream = append(stream, w.audio...)
	}
	// Two frames in a row whose audio begins in the frames before them.
	var a, b []byte
	for at := 0; b == nil; {
		size := mp3FrameSize(stream[at:])
		next := stream[at+size:]
		if begin, _ := mp3MainData(stream[at:]); begin > 0 {
			if nextBegin, _ := mp3MainData(next); nextBegin > 0 {
				a, b = stream[at:at+size], next[:mp3FrameSize(next)]
			}
		}
		at += size
	}
	// Pairs of frames, each pair found afresh past a stray byte: the first of
	// a pair reaches back before its decoder began, and the second carries
	// its noise, so neither plays. The wave ends part way through a pair.
	var wave []byte
	for count := 0; count <= maxMP3PCM/mp3PCMFrame; count++ {
		wave = append(append(append(wave, a...), b...), 0)
	}
	wave = append(append(wave, a...), b[:len(b)/2]...)
	d := newMP3Decoder(mp3Format(44100), slog.New(slog.DiscardHandler))
	if pcm := d.decode(wave); len(pcm) != 0 {
		t.Fatalf("played %d bytes of frames that do not play", len(pcm))
	}
	if len(d.pending) != 0 {
		t.Error("decoded the wave on past the bound")
	}
}

// Frames at another rate than the one negotiated are not the stream's: their
// sound would play at the wrong speed.
func TestMP3FramesAtAnotherRateAreNotPlayed(t *testing.T) {
	stream := []byte(nil)
	for _, w := range xrdpTone(t) {
		stream = append(stream, w.audio...)
	}
	d := newMP3Decoder(mp3Format(48000), slog.New(slog.DiscardHandler))
	if pcm := d.decode(stream); len(pcm) != 0 {
		t.Errorf("played %d bytes of 44.1 kHz frames on a 48 kHz output", len(pcm))
	}
}
