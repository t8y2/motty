package spice

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	maxDecodeDimension = 16384
	maxDecodePixels    = 64 << 20
)

// decodedImage is a decoded SPICE bitmap in BGRA, top-down, tightly packed.
type decodedImage struct {
	Width, Height int
	Pix           []byte // 4 bytes per pixel: B, G, R, A
	HasAlpha      bool
}

type palette struct {
	unique uint64
	ents   []uint32 // 0x00RRGGBB
}

func checkDimensions(w, h int) error {
	if w <= 0 || h <= 0 || w > maxDecodeDimension || h > maxDecodeDimension {
		return fmt.Errorf("spice: bad image size %dx%d", w, h)
	}
	if int64(w)*int64(h) > maxDecodePixels {
		return fmt.Errorf("spice: image %dx%d is too large", w, h)
	}
	return nil
}

func rgbToBGRA(rgb uint32, dst []byte) {
	dst[0] = byte(rgb)
	dst[1] = byte(rgb >> 8)
	dst[2] = byte(rgb >> 16)
	dst[3] = 0xff
}

func expand5(v uint32) byte {
	return byte((v << 3) | (v >> 2))
}

// decodeRGB16Stream converts the two bytes of a compressed RGB16 pixel the
// same way the reference decompressor does.
func decodeRGB16Stream(b0, b1 byte, dst []byte) {
	r := b0
	b := b1
	g := ((r << 6) | (b >> 2)) & 0xf8
	g |= g >> 5
	r = ((r << 1) & 0xf8) | ((r >> 4) & 0x07)
	b = (b << 3) | ((b >> 2) & 0x07)
	dst[0], dst[1], dst[2], dst[3] = b, g, r, 0xff
}

func flipRows(pix []byte, w, h int) {
	stride := w * 4
	tmp := make([]byte, stride)
	for y := 0; y < h/2; y++ {
		a := pix[y*stride : (y+1)*stride]
		b := pix[(h-1-y)*stride : (h-y)*stride]
		copy(tmp, a)
		copy(a, b)
		copy(b, tmp)
	}
}

func readBE32(b []byte) uint32 { return binary.BigEndian.Uint32(b) }
func readBE64(b []byte) uint64 { return binary.BigEndian.Uint64(b) }

var errTruncated = errors.New("spice: truncated compressed image")
