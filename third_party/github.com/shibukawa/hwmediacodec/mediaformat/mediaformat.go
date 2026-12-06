// Package mediaformat holds what the container packages below it share:
// codec names, packets, the description of an audio stream and the
// interfaces packet sources and sinks implement.
//
// The module splits and assembles media files and nothing else. It needs
// no codec and no native library: the subpackages read and write
// MP4/M4A (mp4), WebM/Matroska (webm), Ogg Opus (ogg), ADTS (adts) and
// IVF (ivf), convert H.264/HEVC between Annex-B and MP4 framing (annexb)
// and read and write the AAC AudioSpecificConfig and esds (aac) and the
// OpusHead (opus). Packets come from and go to whatever codec the caller
// uses: github.com/shibukawa/hwmediacodec for video and
// github.com/shibukawa/hwmediacodec/audiocodec for sound share these
// types (the hwmediacodec types are aliases of them, and audiocodec's
// Packet and Format convert to and from Packet and AudioFormat).
package mediaformat

import (
	"errors"
	"io"
	"time"
)

// Codec names a compressed format. It is a plain string so that the
// codec name a container reports can be handed to any codec library.
type Codec = string

const (
	// H264 is H.264/AVC. Packets hold Annex-B access units.
	H264 Codec = "h264"
	// HEVC is H.265/HEVC. Packets hold Annex-B access units.
	HEVC Codec = "hevc"
	// AV1 is AV1. Packets hold temporal units in the low-overhead format.
	AV1 Codec = "av1"
	// AAC is MPEG-4 AAC. A packet holds one raw access unit (no ADTS
	// header); see AudioFormat.Config.
	AAC Codec = "aac"
	// Opus is the Opus codec (RFC 6716). A packet holds one Opus packet.
	Opus Codec = "opus"
)

// IsAudio reports whether c is an audio format.
func IsAudio(c Codec) bool { return c == AAC || c == Opus }

// Packet is one compressed access unit with its timing. Times are in the
// time scale of the stream (PacketReader.TimeScale).
//
// audiocodec.Packet has the same fields, so the two convert into each
// other with a plain conversion: audiocodec.Packet(p).
type Packet struct {
	Data []byte
	// PTS is the presentation timestamp.
	PTS int64
	// DTS is the decode timestamp. It equals PTS unless the stream
	// reorders pictures (B-frames).
	DTS int64
	// Keyframe reports whether the access unit is a random access point.
	// Every audio packet is one.
	Keyframe bool
	// Duration is the presentation duration, or 0 when it is not known.
	// Audio packets carry it (the last packet of a stream is shorter than
	// the others by the padding it carries).
	Duration int64
}

// AudioFormat describes a compressed audio stream: what a decoder has to
// know before the first packet, and what an encoder produces. A container
// track reports one and a muxer takes one.
//
// audiocodec.Format has the same fields, so the two convert into each
// other with a plain conversion: audiocodec.Format(f).
type AudioFormat struct {
	Codec Codec
	// SampleRate is the rate of the decoded samples in Hz. Opus always
	// decodes to 48000 whatever the rate of the original recording.
	SampleRate int
	// Channels is the number of channels of the decoded samples.
	Channels int
	// Config is the codec configuration record. For AAC it is the
	// AudioSpecificConfig (the payload of an MP4 esds box, see package
	// aac); when it is empty AAC-LC at SampleRate and Channels is meant.
	// For Opus it is the identification header ("OpusHead", RFC 7845
	// section 5.1, see package opus) and optional.
	Config []byte
	// FrameSamples is the number of samples per channel one packet
	// decodes to (1024 for AAC-LC, 960 for 20 ms of Opus), or 0 when it
	// is not known or varies.
	FrameSamples int
	// Delay is the number of samples at the start of the decoded stream
	// that are not part of the recording: the priming of an AAC encoder,
	// the pre-skip of Opus. Packet timestamps account for it (the first
	// packet of a stream that starts at 0 has PTS -Delay), so a player
	// drops what lies before the start of the presentation and a muxer
	// records Delay in the track's edit list.
	Delay int
}

var (
	// ErrInvalidData is matched by errors.Is for input that is not a
	// usable file or bitstream.
	ErrInvalidData = errors.New("invalid data")
	// ErrUnsupported is matched by errors.Is for a codec or feature a
	// package does not handle.
	ErrUnsupported = errors.New("unsupported")
)

// PacketWriter receives packets in decode order: a file, a segmenter, a
// network track.
type PacketWriter interface {
	WritePacket(p Packet) error
}

// PacketWriteCloser is a PacketWriter that is finished with Close (the
// sample tables of a file are written).
type PacketWriteCloser interface {
	PacketWriter
	io.Closer
}

// PacketWriterFunc adapts a function to a PacketWriteCloser whose Close
// does nothing.
type PacketWriterFunc func(p Packet) error

// WritePacket calls f.
func (f PacketWriterFunc) WritePacket(p Packet) error { return f(p) }

// Close does nothing.
func (f PacketWriterFunc) Close() error { return nil }

// PacketReader hands out the access units of a stream in decode order: a
// demuxed video or audio track, a raw elementary stream.
type PacketReader interface {
	// Codec of the stream.
	Codec() Codec
	// TimeScale is the number of units per second of the packets' PTS and
	// DTS.
	TimeScale() int32
	// ReadPacket returns the next access unit, whose PTS counts from the
	// start of the presentation. It returns io.EOF at the end of the
	// stream.
	ReadPacket() (Packet, error)
}

// PacketSeeker is a PacketReader that can be repositioned, which is what
// seeking and looping need.
type PacketSeeker interface {
	PacketReader
	// SeekKeyframe repositions the reader at the last keyframe whose
	// presentation time is not after t (at the first keyframe when t lies
	// before it) and returns that keyframe's presentation time. The next
	// ReadPacket returns the keyframe.
	SeekKeyframe(t time.Duration) (time.Duration, error)
	// Length returns the stream duration, or 0 when it is not known.
	Length() time.Duration
}
