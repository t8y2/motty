package hwmediacodec

import (
	"context"

	"github.com/shibukawa/hwmediacodec/mediaformat"
)

// The packet interfaces are mediaformat's: a demuxed track is a
// PacketReader (or a PacketSeeker) as it is, and a muxer a PacketWriter.
type (
	// PacketWriter receives encoded packets in decode order: a file, a
	// segmenter, a network track. It is what encoders are drained into (see
	// EncodeWriter and package capture).
	PacketWriter = mediaformat.PacketWriter
	// PacketWriteCloser is a PacketWriter that is finished with Close (the
	// sample tables of a file are written, the viewers disconnected).
	PacketWriteCloser = mediaformat.PacketWriteCloser
	// PacketWriterFunc adapts a function to a PacketWriteCloser whose Close
	// does nothing.
	PacketWriterFunc = mediaformat.PacketWriterFunc
	// PacketReader hands out the access units of a stream in decode order:
	// a demuxed video track, a raw elementary stream. It is what decoders
	// are fed from (see DecodeReader). Open the decoder with
	// WithTimeScale(TimeScale()) so that the frames carry the same clock.
	PacketReader = mediaformat.PacketReader
	// PacketSeeker is a PacketReader that can be repositioned, which is
	// what seeking and looping need.
	PacketSeeker = mediaformat.PacketSeeker
)

// HasHardware reports whether Probe lists a hardware engine for codec c in
// the given direction on this machine, that is, whether NewDecoder or
// NewEncoder can succeed without WithSoftwareFallback. Use it to choose
// another path (a software codec, another format) before trying.
func HasHardware(ctx context.Context, c Codec, dir Direction) bool {
	caps, err := Probe(ctx)
	if err != nil {
		return false
	}
	for _, cap := range caps {
		if cap.Codec == c && cap.Direction == dir && cap.Hardware {
			return true
		}
	}
	return false
}
