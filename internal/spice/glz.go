package spice

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
)

const (
	glzMagic      = 0x20205a4c
	glzVersion    = 0x00010001
	glzMaxCopy    = 32
	glzWindowSize = 64 << 20
)

type glzImage struct {
	width, height int
	gross         int
	pix           []byte // BGRA in stream order
	hasAlpha      bool
}

type glzWindow struct {
	images map[uint64]*glzImage
	bytes  int
}

func newGLZWindow() *glzWindow {
	return &glzWindow{images: make(map[uint64]*glzImage)}
}

func (w *glzWindow) put(id uint64, img *glzImage, headDist uint32) {
	if w.bytes+len(img.pix) > glzWindowSize {
		// Evict oldest images until it fits.
		for len(w.images) > 0 && w.bytes+len(img.pix) > glzWindowSize {
			var oldest uint64
			first := true
			for k := range w.images {
				if first || k < oldest {
					oldest = k
					first = false
				}
			}
			w.bytes -= len(w.images[oldest].pix)
			delete(w.images, oldest)
		}
	}
	if id > uint64(headDist) {
		minID := id - uint64(headDist)
		for k, v := range w.images {
			if k < minID {
				w.bytes -= len(v.pix)
				delete(w.images, k)
			}
		}
	}
	if old, ok := w.images[id]; ok {
		w.bytes -= len(old.pix)
	}
	w.images[id] = img
	w.bytes += len(img.pix)
}

func (w *glzWindow) get(id uint64) *glzImage {
	return w.images[id]
}

func (w *glzWindow) clear() {
	clear(w.images)
	w.bytes = 0
}

// decodeGLZ decodes a GLZ RGB or ZLIB_GLZ stream using the display's shared
// GLZ dictionary window.
func (w *glzWindow) decode(data []byte, pal *palette) (*decodedImage, error) {
	if len(data) < 33 {
		return nil, errTruncated
	}
	if readBE32(data[0:4]) != glzMagic || readBE32(data[4:8]) != glzVersion {
		return nil, fmt.Errorf("spice: bad GLZ header")
	}
	typeTop := data[8]
	typ := typeTop & 0x0f
	topDown := typeTop>>4 != 0
	width := int(readBE32(data[9:13]))
	height := int(readBE32(data[13:17]))
	stride := readBE32(data[17:21])
	_ = stride
	id := binary.BigEndian.Uint64(data[21:29])
	winHeadDist := readBE32(data[29:33])
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	_ = pal
	switch typ {
	case lzImageTypeRGB32, lzImageTypeRGBA, lzImageTypeRGB24, lzImageTypeRGB16:
	default:
		return nil, fmt.Errorf("spice: unsupported GLZ image type %d", typ)
	}
	pix, consumed, err := w.decodeGLZPixels(uint32(typ), width, height, id, data[33:])
	if err != nil {
		return nil, err
	}
	_ = consumed
	img := &glzImage{width: width, height: height, gross: width * height, pix: pix, hasAlpha: typ == lzImageTypeRGBA}
	out := make([]byte, len(pix))
	copy(out, pix)
	w.put(id, img, winHeadDist)
	if !topDown {
		flipRows(out, width, height)
	}
	return &decodedImage{Width: width, Height: height, Pix: out, HasAlpha: img.hasAlpha}, nil
}

func (w *glzWindow) decodeGLZPixels(typ uint32, width, height int, id uint64, in []byte) ([]byte, int, error) {
	total := width * height
	out := make([]byte, total*4)
	if typ != lzImageTypeRGBA {
		for i := 3; i < len(out); i += 4 {
			out[i] = 0xff
		}
	}
	ip := 0
	read := func() (byte, error) {
		if ip >= len(in) {
			return 0, errTruncated
		}
		b := in[ip]
		ip++
		return b, nil
	}
	for pass := 0; pass < 2; pass++ {
		alphaPass := typ == lzImageTypeRGBA && pass == 1
		if pass == 1 && typ != lzImageTypeRGBA {
			break
		}
		// RGBA starts with an ordinary RGB32 stream. Only its separate
		// alpha stream encodes match lengths reduced by two.
		var lengthBias uint32
		switch {
		case alphaPass:
			lengthBias = 2
		case typ == lzImageTypeRGB16:
			lengthBias = 1
		}
		op := 0
		for op < total {
			ctrl, err := read()
			if err != nil {
				return nil, ip, err
			}
			if int(ctrl) >= glzMaxCopy {
				length := uint32(ctrl >> 5)
				pixelFlag := (ctrl >> 4) & 1
				pixelOfs := uint32(ctrl & 0x0f)
				if length == 7 {
					for {
						code, err := read()
						if err != nil {
							return nil, ip, err
						}
						length += uint32(code)
						if code != 255 {
							break
						}
					}
				}
				code, err := read()
				if err != nil {
					return nil, ip, err
				}
				pixelOfs += uint32(code) << 4
				code, err = read()
				if err != nil {
					return nil, ip, err
				}
				imageFlag := (code >> 6) & 3
				var imageDist uint32
				if pixelFlag == 0 {
					imageDist = uint32(code & 0x3f)
					for i := 0; i < int(imageFlag); i++ {
						c, err := read()
						if err != nil {
							return nil, ip, err
						}
						imageDist += uint32(c) << (6 + 8*i)
					}
				} else {
					pixelFlag = (code >> 5) & 1
					pixelOfs += uint32(code&0x1f) << 12
					for i := 0; i < int(imageFlag); i++ {
						c, err := read()
						if err != nil {
							return nil, ip, err
						}
						imageDist += uint32(c) << (8 * i)
					}
					if pixelFlag != 0 {
						c, err := read()
						if err != nil {
							return nil, ip, err
						}
						pixelOfs += uint32(c) << 17
					}
				}
				length += lengthBias
				if imageDist == 0 {
					pixelOfs++
				}
				n := int(length)
				if n > total-op {
					return nil, ip, fmt.Errorf("spice: GLZ reference overflows image")
				}
				if imageDist == 0 {
					dist := int(pixelOfs)
					if dist <= 0 || dist > op {
						return nil, ip, fmt.Errorf("spice: GLZ reference out of bounds")
					}
					ref := op - dist
					for i := 0; i < n; i++ {
						if alphaPass {
							out[op*4+3] = out[ref*4+3]
						} else {
							copy(out[op*4:op*4+4], out[ref*4:ref*4+4])
						}
						ref++
						op++
					}
				} else {
					if uint64(imageDist) > id {
						return nil, ip, fmt.Errorf("spice: GLZ image reference before window")
					}
					src := w.get(id - uint64(imageDist))
					if src == nil {
						return nil, ip, fmt.Errorf("spice: GLZ referenced image %d is not in the window", id-uint64(imageDist))
					}
					ofs := int(pixelOfs)
					if ofs < 0 || ofs+n > len(src.pix)/4 {
						return nil, ip, fmt.Errorf("spice: GLZ image reference out of bounds")
					}
					for i := 0; i < n; i++ {
						if alphaPass {
							out[op*4+3] = src.pix[(ofs+i)*4+3]
						} else {
							copy(out[op*4:op*4+4], src.pix[(ofs+i)*4:(ofs+i)*4+4])
						}
						op++
					}
				}
			} else {
				count := int(ctrl) + 1
				if count > total-op {
					return nil, ip, fmt.Errorf("spice: GLZ copy out of bounds")
				}
				for i := 0; i < count; i++ {
					dst := out[op*4:]
					switch typ {
					case lzImageTypeRGB32, lzImageTypeRGB24:
						b, err := read()
						if err != nil {
							return nil, ip, err
						}
						g, err := read()
						if err != nil {
							return nil, ip, err
						}
						r, err := read()
						if err != nil {
							return nil, ip, err
						}
						dst[0], dst[1], dst[2], dst[3] = b, g, r, 0xff
					case lzImageTypeRGBA:
						if alphaPass {
							a, err := read()
							if err != nil {
								return nil, ip, err
							}
							dst[3] = a
						} else {
							b, err := read()
							if err != nil {
								return nil, ip, err
							}
							g, err := read()
							if err != nil {
								return nil, ip, err
							}
							r, err := read()
							if err != nil {
								return nil, ip, err
							}
							dst[0], dst[1], dst[2] = b, g, r
						}
					case lzImageTypeRGB16:
						b0, err := read()
						if err != nil {
							return nil, ip, err
						}
						b1, err := read()
						if err != nil {
							return nil, ip, err
						}
						decodeRGB16Stream(b0, b1, dst)
					}
					op++
				}
			}
		}
	}
	return out, ip, nil
}

// decodeZlibGLZ inflates a ZLIB_GLZ payload and decodes the GLZ stream.
func (w *glzWindow) decodeZlibGLZ(glzSize uint32, compressed []byte, pal *palette) (*decodedImage, error) {
	if glzSize > 64<<20 {
		return nil, fmt.Errorf("spice: ZLIB_GLZ size %d is too large", glzSize)
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("spice: bad ZLIB_GLZ stream: %w", err)
	}
	defer zr.Close()
	buf := make([]byte, glzSize)
	if _, err := io.ReadFull(zr, buf); err != nil {
		return nil, fmt.Errorf("spice: short ZLIB_GLZ data: %w", err)
	}
	// Reject trailing inflated bytes beyond the declared size.
	var extra [1]byte
	if n, _ := zr.Read(extra[:]); n != 0 {
		return nil, fmt.Errorf("spice: ZLIB_GLZ inflated past declared size")
	}
	return w.decode(buf, pal)
}
