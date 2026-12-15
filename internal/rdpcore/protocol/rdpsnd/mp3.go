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

// maxMP3PCM bounds the PCM a wave decodes to, as maxWaveBytes bounds a PCM
// wave: a wave of small frames would otherwise decode to minutes of sound.
const maxMP3PCM = maxWaveBytes

// keptMP3Buffer is the largest buffer kept between waves: a large wave's is
// let go.
const keptMP3Buffer = 1 << 16

// mp3PCMFrame is the PCM of one MPEG-1 Layer III frame: 1152 stereo samples
// of 16 bits.
const mp3PCMFrame = 1152 * 4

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

// frameSize returns the size of the frame whose header starts h, or 0 when h
// does not start a frame at the negotiated rate: PCM at another rate would
// play at the wrong speed.
func (d *mp3Decoder) frameSize(h []byte) int {
	size := mp3FrameSize(h)
	if size == 0 || uint32(mp3SampleRates[(h[2]>>2)&3]) != d.format.SampleRate {
		return 0
	}
	return size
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
	// gapped tells that a wave came between, which may have dropped MP3
	// bytes, while the decoder held part of a frame: the stream goes on only
	// if that frame is followed by another.
	gapped bool
	// frame is the frame the decoder reads next.
	frame frameSource
	dec   *mp3.Decoder
	// reservoir counts the bytes of audio before the next frame that dec
	// holds: a frame whose audio begins further back decodes to noise.
	reservoir int
	// clean tells whether the state dec carries from frame to frame, the
	// overlap of its transform and its filter bank, is that of whole frames.
	clean  bool
	pcm    []byte
	frames [mp3PCMFrame]byte
}

func newMP3Decoder(format audioFormat, log *slog.Logger) *mp3Decoder {
	return &mp3Decoder{format: format, log: log}
}

// decode returns the PCM of the frames the wave completes. The PCM is valid
// until the next call.
func (d *mp3Decoder) decode(wave []byte) []byte {
	if cap(d.pcm) > keptMP3Buffer {
		d.pcm = nil
	}
	d.pcm = d.pcm[:0]
	d.pending = append(d.pending, wave...)
	at := 0
	for tried := 0; ; tried++ {
		// Every frame tried counts, played or not: decoding is the cost.
		if (tried+1)*mp3PCMFrame > maxMP3PCM {
			// The rest of the wave is dropped: the stream goes on afresh
			// from the next.
			d.log.Debug("rdpsnd: MP3 wave decodes to too much sound", "bytes", len(wave))
			d.lost()
			return d.pcm
		}
		frame, next, ok := d.nextFrame(at)
		at = next
		if !ok {
			break
		}
		d.decodeFrame(frame)
	}
	rest := d.pending[at:]
	if cap(d.pending) > keptMP3Buffer {
		d.pending = append([]byte(nil), rest...)
	} else {
		d.pending = d.pending[:copy(d.pending, rest)]
	}
	return d.pcm
}

// lost drops the bytes the decoder holds: the stream goes on afresh.
func (d *mp3Decoder) lost() {
	d.pending = d.pending[:0]
	if cap(d.pending) > keptMP3Buffer {
		d.pending = nil
	}
	d.synced, d.gapped = false, false
}

// gap tells the decoder that a wave came between that may have carried MP3
// bytes it did not get. xrdp sends a wave as PCM both where lame returned no
// bytes for it, which loses nothing, and where MP3 was no smaller, which
// loses that wave's MP3; a wave the handler cannot read loses whatever it
// carried. The decoder keeps the frame it holds part of and goes on only
// where a header follows that frame, as out of sync. Holding no part of a
// frame, it has nothing to show the stream goes on: it starts afresh.
func (d *mp3Decoder) gap() {
	d.gapped = (d.synced || d.gapped) && len(d.pending) > 0
	d.synced = false
}

// nextFrame returns the next whole frame of pending from at, and where the
// search goes on. Out of sync, a header counts only when another follows the
// frame it starts, so a header-like pair of bytes inside other data is passed
// over. What is left from the offset it returns may still begin a frame.
func (d *mp3Decoder) nextFrame(at int) ([]byte, int, bool) {
	p := d.pending
	for len(p)-at >= 4 {
		size := d.frameSize(p[at:])
		if size == 0 {
			// Past where the stream left off: whatever is found next does
			// not continue it.
			d.synced, d.gapped = false, false
			at++
			for at < len(p)-1 && (p[at] != 0xFF || p[at+1]&0xFE != 0xFA) {
				at++
			}
			continue
		}
		if !d.synced {
			if len(p)-at < size+4 {
				return nil, at, false
			}
			if d.frameSize(p[at+size:]) == 0 {
				d.gapped = false
				at++
				continue
			}
			// Bytes were lost before this frame, unless it starts where the
			// stream left off before a gap: the audio the decoder kept from
			// the frames before is not this frame's.
			if !d.gapped || at != 0 {
				d.dec = nil
			}
			d.synced, d.gapped = true, false
		}
		if len(p)-at < size {
			return nil, at, false
		}
		return p[at : at+size], at + size, true
	}
	return nil, at, false
}

// mp3MainData returns how many bytes before a frame its audio begins, and
// how many bytes of audio the frame carries.
func mp3MainData(frame []byte) (begin, size int) {
	side := 4
	if frame[1]&1 == 0 {
		side += 2 // CRC
	}
	sideInfo := 32
	if frame[3]>>6 == 3 {
		sideInfo = 17 // one channel
	}
	if len(frame) < side+sideInfo {
		return 0, 0
	}
	return int(frame[side])<<1 | int(frame[side+1])>>7, len(frame) - side - sideInfo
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
	begin, size := mp3MainData(frame)
	if d.dec == nil {
		d.reservoir, d.clean = 0, true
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
	// A frame whose audio begins before the frames the decoder has read
	// plays nothing; it still fills the reservoir for the frames after it.
	// Neither does the frame after it, which the noise it decoded to still
	// sounds in.
	whole := begin <= d.reservoir
	if whole && d.clean {
		d.pcm = append(d.pcm, d.frames[:n]...)
	}
	d.clean = whole
	// go-mp3 keeps the bytes this frame reached back to and its own.
	d.reservoir = min(begin, d.reservoir) + size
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
