//go:build !js

package tsshd

import (
	"fmt"

	"github.com/klauspost/compress/zstd"
)

const (
	compressionZstd    = "zstd"
	zstdCompressWindow = 1 << 20
)

func selectCompression(protoVer int) string {
	if protoVer >= protocolCompressZSTD {
		return compressionZstd
	}
	return ""
}

type zstdReadStream struct {
	tsshdStream
	dec *zstd.Decoder
}

func decompressOutput(compression string, s tsshdStream) (tsshdStream, error) {
	switch compression {
	case "":
		return s, nil
	case compressionZstd:
		dec, err := zstd.NewReader(s,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxWindow(zstdCompressWindow),
		)
		if err != nil {
			return nil, err
		}
		return &zstdReadStream{tsshdStream: s, dec: dec}, nil
	default:
		return nil, fmt.Errorf("tsshd: unsupported compression %q", compression)
	}
}

func (s *zstdReadStream) Read(p []byte) (int, error) {
	return s.dec.Read(p)
}
