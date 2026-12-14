package rdpsnd

import (
	"io"
	"log/slog"

	"github.com/hajimehoshi/go-mp3"
)

// waveFormatMP3 is WAVE_FORMAT_MPEGLAYER3. xrdp offers it when built with
// lame, at the sample rate of its first PCM format: a tenth of the bandwidth
// of PCM for music.
const waveFormatMP3 uint16 = 0x0055

// mp3FormatNo is the MP3 format's index in the client's format list: it
// follows the PCM one.
const mp3FormatNo = 1

// mp3PCMFrame is the PCM of one MPEG-1 Layer III frame: 1152 stereo samples
// of 16 bits.
const mp3PCMFrame = 1152 * 4

// maxMP3Pending bounds the bytes kept while no frame is found.
const maxMP3Pending = 1 << 16

var (
	mp3Bitrates    = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3SampleRates = [4]int{44100, 48000, 32000, 0}
)

// mp3Offer returns the server's MP3 format when it decodes to the PCM format
// the player plays, so the decoded sound goes to the same output.
func mp3Offer(server []audioFormat, pcm *audioFormat) *audioFormat {
	if pcm == nil || pcm.Channels != 2 {
		return nil
	}
	for i := range server {
		f := server[i]
		if f.Tag == waveFormatMP3 && f.SampleRate == pcm.SampleRate && f.Channels == 2 {
			if !validMP3Rate(f.SampleRate) {
				continue
			}
			return &f
		}
	}
	return nil
}

func validMP3Rate(rate uint32) bool {
	for _, r := range mp3SampleRates {
		if r != 0 && uint32(r) == rate {
			return true
		}
	}
	return false
}

// mp3FrameSize returns the size of the MPEG-1 Layer III frame whose header
// starts h, or 0 when h does not start one.
func mp3FrameSize(h []byte) int {
	if len(h) < 4 || h[0] != 0xFF || h[1]&0xFE != 0xFA {
		return 0
	}
	bitrate, rate := mp3Bitrates[h[2]>>4], mp3SampleRates[(h[2]>>2)&3]
	if bitrate == 0 || rate == 0 {
		return 0
	}
	return 144000*bitrate/rate + int(h[2]>>1&1)
}

// mp3Decoder decodes the MP3 waves of one negotiation into PCM. xrdp encodes
// every wave with one encoder, so a wave neither starts nor ends on a frame:
// a frame often spans two waves, and a frame's audio may begin in the frames
// before it. A wave xrdp sends as PCM instead loses its MP3 bytes, breaking
// the stream. The decoder cuts whole frames out of the waves, and finds the
// next frame and starts afresh where the stream breaks.
//
// It decodes as the waves arrive, on the receive goroutine only.
type mp3Decoder struct {
	format audioFormat
	log    *slog.Logger

	// pending holds the bytes not yet cut into frames; synced tells whether
	// it starts with a frame that follows the last one decoded.
	pending []byte
	synced  bool
	// frame is the frame the decoder reads next.
	frame  frameSource
	dec    *mp3.Decoder
	pcm    []byte
	frames [mp3PCMFrame]byte
}

func newMP3Decoder(format audioFormat, log *slog.Logger) *mp3Decoder {
	return &mp3Decoder{format: format, log: log}
}

// decode returns the PCM of the frames the wave completes. The PCM is valid
// until the next call.
func (d *mp3Decoder) decode(wave []byte) []byte {
	d.pcm = d.pcm[:0]
	d.pending = append(d.pending, wave...)
	for {
		frame, ok := d.nextFrame()
		if !ok {
			break
		}
		d.decodeFrame(frame)
	}
	if len(d.pending) > maxMP3Pending {
		// No frame in that much: keep only what may begin one.
		d.pending = d.pending[:copy(d.pending, d.pending[len(d.pending)-3:])]
		d.synced = false
	}
	return d.pcm
}

// nextFrame cuts the next whole frame off pending. Out of sync, a header
// counts only when another follows the frame it starts, so a header-like
// pair of bytes inside other data is passed over.
func (d *mp3Decoder) nextFrame() ([]byte, bool) {
	for len(d.pending) >= 4 {
		size := mp3FrameSize(d.pending)
		if size == 0 {
			d.synced = false
			at := 1
			for at < len(d.pending)-1 && (d.pending[at] != 0xFF || d.pending[at+1]&0xFE != 0xFA) {
				at++
			}
			d.pending = d.pending[:copy(d.pending, d.pending[at:])]
			continue
		}
		if !d.synced {
			if len(d.pending) < size+4 {
				return nil, false
			}
			if mp3FrameSize(d.pending[size:]) == 0 {
				d.pending = d.pending[:copy(d.pending, d.pending[1:])]
				continue
			}
			// Bytes were lost before this frame: the audio the decoder kept
			// from the frames before is not this frame's.
			d.dec = nil
			d.synced = true
		}
		if len(d.pending) < size {
			return nil, false
		}
		frame := d.pending[:size]
		d.pending = d.pending[size:]
		if len(d.pending) == 0 {
			d.pending = d.pending[:0:0]
		}
		return frame, true
	}
	return nil, false
}

// decodeFrame decodes one whole frame into pcm. go-mp3 reads exactly one
// frame for each frame of PCM it returns, so it reads frame and nothing
// more.
func (d *mp3Decoder) decodeFrame(frame []byte) {
	defer func() {
		// The frames are the server's: one go-mp3 cannot read must not end
		// the session.
		if r := recover(); r != nil {
			d.log.Debug("rdpsnd: MP3 decoder failed", "panic", r)
			d.dec = nil
			d.frame.data = nil
		}
	}()
	d.frame.data = frame
	if d.dec == nil {
		// NewDecoder decodes the first frame; Read below returns its PCM.
		dec, err := mp3.NewDecoder(&d.frame)
		if err != nil {
			d.log.Debug("rdpsnd: unreadable MP3 frame", "error", err)
			d.frame.data = nil
			return
		}
		d.dec = dec
	}
	n, err := d.dec.Read(d.frames[:])
	if err != nil || len(d.frame.data) != 0 {
		// A frame it cannot read ends the decoder: the next starts afresh.
		d.log.Debug("rdpsnd: unreadable MP3 frame", "error", err)
		d.dec = nil
		d.frame.data = nil
		return
	}
	d.pcm = append(d.pcm, d.frames[:n]...)
}

// frameSource hands go-mp3 the frame being decoded.
type frameSource struct{ data []byte }

func (s *frameSource) Read(p []byte) (int, error) {
	if len(s.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.data)
	s.data = s.data[n:]
	return n, nil
}
