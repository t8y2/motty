package spice

import (
	"encoding/binary"
	"fmt"
)

const (
	lzMaxCopy     = 32
	lzMaxDistance = 8191
)

// decodeLZ decodes a SPICE LZ RGB stream. pal supplies palette entries for
// PLT image types and may be nil for non-palette types.
func decodeLZ(data []byte, pal *palette) (*decodedImage, error) {
	if len(data) < 28 {
		return nil, errTruncated
	}
	if readBE32(data[0:4]) != lzMagic || readBE32(data[4:8]) != lzVersion {
		return nil, fmt.Errorf("spice: bad LZ header")
	}
	typ := readBE32(data[8:12])
	width := int(readBE32(data[12:16]))
	height := int(readBE32(data[16:20]))
	stride := int(readBE32(data[20:24]))
	topDown := readBE32(data[24:28]) != 0
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	var ents []uint32
	if pal != nil {
		ents = pal.ents
	}
	stream := data[28:]
	switch typ {
	case lzImageTypePLT1LE, lzImageTypePLT1BE, lzImageTypePLT4LE, lzImageTypePLT4BE, lzImageTypePLT8:
		if len(ents) < 2 {
			return nil, fmt.Errorf("spice: LZ PLT image without a usable palette")
		}
		ppb := 1
		if typ == lzImageTypePLT4LE || typ == lzImageTypePLT4BE {
			ppb = 2
		} else if typ == lzImageTypePLT1LE || typ == lzImageTypePLT1BE {
			ppb = 8
		}
		rowUnits := stride * ppb
		if rowUnits < width || int64(rowUnits)*int64(height) > maxDecodePixels*4 {
			return nil, fmt.Errorf("spice: bad LZ PLT stride")
		}
		units := rowUnits * height
		out := make([]byte, units*4)
		op := 0
		ip := 0
		read := func() (byte, error) {
			if ip >= len(stream) {
				return 0, errTruncated
			}
			b := stream[ip]
			ip++
			return b, nil
		}
		copyEntry := func(idx int, dst []byte) {
			rgbToBGRA(ents[idx%len(ents)], dst)
		}
		for op < units {
			ctrl, err := read()
			if err != nil {
				return nil, err
			}
			if int(ctrl) >= lzMaxCopy {
				length := uint32(ctrl >> 5)
				ofs := uint32(ctrl&31) << 8
				length--
				if length == 6 {
					for {
						code, err := read()
						if err != nil {
							return nil, err
						}
						length += uint32(code)
						if code != 255 {
							break
						}
					}
				}
				code, err := read()
				if err != nil {
					return nil, err
				}
				ofs += uint32(code)
				if code == 255 && (ofs-uint32(code)) == (31<<8) {
					hi, err := read()
					if err != nil {
						return nil, err
					}
					lo, err := read()
					if err != nil {
						return nil, err
					}
					ofs = uint32(hi)<<8 + uint32(lo) + lzMaxDistance
				}
				length += 3
				ofs++
				dist := int(ofs) * ppb
				n := int(length) * ppb
				if dist <= 0 || dist > op || n > units-op {
					return nil, fmt.Errorf("spice: LZ reference out of bounds")
				}
				ref := op - dist
				for i := 0; i < n; i++ {
					copy(out[op*4:op*4+4], out[ref*4:ref*4+4])
					op++
					ref++
				}
			} else {
				count := int(ctrl) + 1
				if count*ppb > units-op {
					return nil, fmt.Errorf("spice: LZ copy out of bounds")
				}
				for i := 0; i < count; i++ {
					b, err := read()
					if err != nil {
						return nil, err
					}
					switch typ {
					case lzImageTypePLT8:
						copyEntry(int(b), out[op*4:])
						op++
					case lzImageTypePLT4LE:
						copyEntry(int(b&0x0f), out[op*4:])
						op++
						copyEntry(int(b>>4), out[op*4:])
						op++
					case lzImageTypePLT4BE:
						copyEntry(int(b>>4), out[op*4:])
						op++
						copyEntry(int(b&0x0f), out[op*4:])
						op++
					case lzImageTypePLT1LE:
						for j := 0; j < 8; j++ {
							copyEntry(int((b>>uint(j))&1), out[op*4:])
							op++
						}
					case lzImageTypePLT1BE:
						for j := 7; j >= 0; j-- {
							copyEntry(int((b>>uint(j))&1), out[op*4:])
							op++
						}
					}
				}
			}
		}
		_ = stride
		pix := cropPLT(out, rowUnits, width, height)
		if !topDown {
			flipRows(pix, width, height)
		}
		return &decodedImage{Width: width, Height: height, Pix: pix}, nil
	case lzImageTypeRGB16, lzImageTypeRGB24, lzImageTypeRGB32, lzImageTypeRGBA, lzImageTypeXXXA, lzImageTypeA8:
		if stride != width && stride < width*1 {
			// stride is validated below against bpp
		}
		return decodeLZDirect(typ, width, height, stride, topDown, stream)
	default:
		return nil, fmt.Errorf("spice: unsupported LZ image type %d", typ)
	}
}

func cropPLT(out []byte, rowUnits, width, height int) []byte {
	pix := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		copy(pix[y*width*4:(y+1)*width*4], out[y*rowUnits*4:y*rowUnits*4+width*4])
	}
	return pix
}

func decodeLZDirect(typ uint32, width, height, stride int, topDown bool, stream []byte) (*decodedImage, error) {
	expectedStride := width * 4
	if typ == lzImageTypeRGB16 {
		expectedStride = width * 2
	} else if typ == lzImageTypeRGB24 {
		expectedStride = width * 3
	} else if typ == lzImageTypeXXXA || typ == lzImageTypeA8 {
		expectedStride = width
	}
	if stride < 0 || stride != expectedStride {
		// The reference decoder insists on a tightly packed buffer for
		// these types; tolerate a larger stride only when it is consistent.
		if stride < expectedStride {
			return nil, fmt.Errorf("spice: bad LZ stride %d for width %d", stride, width)
		}
	}
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	units := width * height
	pix := make([]byte, units*4)
	if typ != lzImageTypeRGBA && typ != lzImageTypeXXXA && typ != lzImageTypeA8 {
		for i := 3; i < len(pix); i += 4 {
			pix[i] = 0xff
		}
	}
	decodeOne := func(stream []byte, alphaOnly bool) (int, error) {
		// RGBA starts with an ordinary RGB32 stream. Only its separate
		// alpha pass (and XXXA/A8 streams) uses the alpha length bias.
		lengthBias := 1
		switch {
		case alphaOnly || typ == lzImageTypeXXXA || typ == lzImageTypeA8:
			lengthBias = 3
		case typ == lzImageTypeRGB16:
			lengthBias = 2
		}
		ip := 0
		op := 0
		read := func() (byte, error) {
			if ip >= len(stream) {
				return 0, errTruncated
			}
			b := stream[ip]
			ip++
			return b, nil
		}
		putLiteral := func(dst []byte) error {
			switch typ {
			case lzImageTypeRGB16:
				a, err := read()
				if err != nil {
					return err
				}
				b, err := read()
				if err != nil {
					return err
				}
				decodeRGB16Stream(a, b, dst)
			case lzImageTypeRGB24, lzImageTypeRGB32:
				a, err := read()
				if err != nil {
					return err
				}
				b, err := read()
				if err != nil {
					return err
				}
				c, err := read()
				if err != nil {
					return err
				}
				dst[0], dst[1], dst[2], dst[3] = a, b, c, 0xff
			case lzImageTypeRGBA:
				if alphaOnly {
					a, err := read()
					if err != nil {
						return err
					}
					dst[3] = a
				} else {
					a, err := read()
					if err != nil {
						return err
					}
					b, err := read()
					if err != nil {
						return err
					}
					c, err := read()
					if err != nil {
						return err
					}
					dst[0], dst[1], dst[2] = a, b, c
				}
			case lzImageTypeXXXA:
				a, err := read()
				if err != nil {
					return err
				}
				dst[3] = a
			case lzImageTypeA8:
				if alphaOnly {
					a, err := read()
					if err != nil {
						return err
					}
					dst[3] = a
				} else {
					a, err := read()
					if err != nil {
						return err
					}
					dst[0], dst[1], dst[2], dst[3] = 0, 0, 0, a
				}
			}
			return nil
		}
		copyRef := func(ref, dst int) {
			if typ == lzImageTypeRGBA && alphaOnly {
				pix[dst*4+3] = pix[ref*4+3]
			} else if typ == lzImageTypeXXXA || typ == lzImageTypeA8 {
				pix[dst*4+3] = pix[ref*4+3]
			} else {
				copy(pix[dst*4:dst*4+4], pix[ref*4:ref*4+4])
			}
		}
		for op < units {
			ctrl, err := read()
			if err != nil {
				return ip, err
			}
			if int(ctrl) >= lzMaxCopy {
				length := uint32(ctrl >> 5)
				ofs := uint32(ctrl&31) << 8
				length--
				if length == 6 {
					for {
						code, err := read()
						if err != nil {
							return ip, err
						}
						length += uint32(code)
						if code != 255 {
							break
						}
					}
				}
				code, err := read()
				if err != nil {
					return ip, err
				}
				ofs += uint32(code)
				if code == 255 && (ofs-uint32(code)) == (31<<8) {
					hi, err := read()
					if err != nil {
						return ip, err
					}
					lo, err := read()
					if err != nil {
						return ip, err
					}
					ofs = uint32(hi)<<8 + uint32(lo) + lzMaxDistance
				}
				length += uint32(lengthBias)
				ofs++
				dist := int(ofs)
				n := int(length)
				if dist <= 0 || dist > op || n > units-op {
					return ip, fmt.Errorf("spice: LZ reference out of bounds")
				}
				ref := op - dist
				for i := 0; i < n; i++ {
					copyRef(ref, op)
					ref++
					op++
				}
			} else {
				count := int(ctrl) + 1
				if count > units-op {
					return ip, fmt.Errorf("spice: LZ copy out of bounds")
				}
				for i := 0; i < count; i++ {
					if err := putLiteral(pix[op*4:]); err != nil {
						return ip, err
					}
					op++
				}
			}
		}
		return ip, nil
	}
	ip, err := decodeOne(stream, false)
	if err != nil {
		return nil, err
	}
	img := &decodedImage{Width: width, Height: height, Pix: pix, HasAlpha: typ == lzImageTypeRGBA || typ == lzImageTypeXXXA || typ == lzImageTypeA8}
	if typ == lzImageTypeRGBA {
		// The alpha pass continues in the same compressed stream.
		if _, err := decodeOne(stream[ip:], true); err != nil {
			return nil, err
		}
	}
	_ = binary.BigEndian
	if !topDown {
		flipRows(pix, width, height)
	}
	return img, nil
}
