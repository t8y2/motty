package spice

import (
	"testing"
)

// The fuzz targets guard the decoders against panics and unbounded work on
// corrupt or truncated input. Dimensions are capped in the test so a fuzzed
// header cannot ask for gigabytes while the decoder's own limits are still
// exercised by the unit tests.

func FuzzDecodeLZ(f *testing.F) {
	f.Add([]byte{0x20, 0x20, 0x5a, 0x4c, 0, 1, 0, 1, 0, 0, 0, 8, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 4, 0, 0, 0, 1, 0})
	f.Add([]byte{0, 1, 2, 3})
	pal := &palette{ents: []uint32{0, 0xffffff}}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) >= 20 {
			w := int(readBE32(data[12:16]))
			h := int(readBE32(data[16:20]))
			if w <= 0 || h <= 0 || w > 64 || h > 64 {
				return
			}
		}
		_, _ = decodeLZ(data, pal)
	})
}

func FuzzDecodeGLZ(f *testing.F) {
	seed := make([]byte, 33)
	copy(seed[0:4], []byte{0x20, 0x20, 0x5a, 0x4c})
	copy(seed[4:8], []byte{0, 1, 0, 1})
	seed[8] = 0x08
	seed[9], seed[12] = 0, 1
	seed[13], seed[16] = 0, 1
	f.Add(seed)
	f.Add([]byte{1, 2, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) >= 33 {
			w := int(readBE32(data[9:13]))
			h := int(readBE32(data[13:17]))
			if w <= 0 || h <= 0 || w > 64 || h > 64 {
				return
			}
		}
		_, _ = newGLZWindow().decode(data, nil)
	})
}

func FuzzDecodeLZ4(f *testing.F) {
	f.Add([]byte{1, 8, 0, 0, 0, 4, 0x10, 0x00, 0x00, 0x00})
	f.Add([]byte{0, 3})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 2 {
			return
		}
		w := 1 + int(data[0])%16
		h := 1 + int(data[1])%16
		_, _ = decodeLZ4(data, w, h)
	})
}

func FuzzDecodeRawBitmap(f *testing.F) {
	f.Add(uint8(8), uint8(0), 2, 2, 8, []byte{0x00, 0xff, 0x01, 0x02})
	f.Add(uint8(1), uint8(0), 3, 1, 1, []byte{0xa0})
	pal := []uint32{0, 0xffffff, 0xff0000}
	f.Fuzz(func(t *testing.T, format, flags uint8, width, height, stride int, data []byte) {
		if width < 0 {
			width = -width % 64
		}
		if height < 0 {
			height = -height % 64
		}
		width %= 64
		height %= 64
		stride %= 4096
		_, _ = decodeRawBitmap(format, flags, width, height, stride, data, pal)
		_, _ = decodeMaskBitmap(format, flags, width, height, stride, data)
	})
}
