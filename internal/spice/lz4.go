package spice

import "fmt"

const lz4Window = 65536

// decodeLZ4 decodes a SPICE LZ4 image stream to BGRA, top-down.
func decodeLZ4(data []byte, width, height int) (*decodedImage, error) {
	if len(data) < 2 {
		return nil, errTruncated
	}
	topDown := data[0] != 0
	format := data[1]
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	bpp := 0
	switch format {
	case bitmapFormat16Bit:
		bpp = 2
	case bitmapFormat24Bit:
		bpp = 3
	case bitmapFormat32Bit, bitmapFormatRGBA:
		bpp = 4
	default:
		return nil, fmt.Errorf("spice: unsupported LZ4 bitmap format %d", format)
	}
	rowBytes := width * bpp
	want := height * rowBytes
	if int64(want) > int64(maxDecodePixels)*4 {
		return nil, fmt.Errorf("spice: LZ4 image is too large")
	}
	raw := make([]byte, 0, want)
	pos := 2
	for pos < len(data) {
		if len(data)-pos < 4 {
			return nil, errTruncated
		}
		encSize := int(readBE32(data[pos : pos+4]))
		pos += 4
		if encSize < 0 || encSize > len(data)-pos {
			return nil, errTruncated
		}
		block := data[pos : pos+encSize]
		pos += encSize
		var err error
		raw, err = lz4DecompressBlock(raw, block, want)
		if err != nil {
			return nil, err
		}
	}
	if len(raw) != want {
		return nil, fmt.Errorf("spice: LZ4 decoded %d bytes, want %d", len(raw), want)
	}
	pix := make([]byte, width*height*4)
	img := &decodedImage{Width: width, Height: height, Pix: pix}
	if format == bitmapFormatRGBA {
		img.HasAlpha = true
	}
	for y := 0; y < height; y++ {
		row := raw[y*rowBytes : (y+1)*rowBytes]
		for x := 0; x < width; x++ {
			o := (y*width + x) * 4
			s := row[x*bpp:]
			switch format {
			case bitmapFormat16Bit:
				v := uint16(s[0]) | uint16(s[1])<<8
				pix[o] = expand5(uint32(v & 31))
				pix[o+1] = expand5(uint32((v >> 5) & 31))
				pix[o+2] = expand5(uint32((v >> 10) & 31))
				pix[o+3] = 0xff
			case bitmapFormat24Bit:
				pix[o], pix[o+1], pix[o+2], pix[o+3] = s[0], s[1], s[2], 0xff
			case bitmapFormat32Bit:
				pix[o], pix[o+1], pix[o+2], pix[o+3] = s[0], s[1], s[2], 0xff
			case bitmapFormatRGBA:
				pix[o], pix[o+1], pix[o+2], pix[o+3] = s[0], s[1], s[2], s[3]
			}
		}
	}
	if !topDown {
		flipRows(pix, width, height)
	}
	return img, nil
}

// lz4DecompressBlock appends one raw LZ4 block to out, allowing matches into
// the previous 64 KiB of out as LZ4_decompress_safe_continue does.
func lz4DecompressBlock(out, in []byte, limit int) ([]byte, error) {
	blockStart := len(out)
	ip := 0
	for ip < len(in) {
		token := in[ip]
		ip++
		litLen := int(token >> 4)
		if litLen == 15 {
			for {
				if ip >= len(in) {
					return nil, errTruncated
				}
				b := in[ip]
				ip++
				litLen += int(b)
				if b != 255 {
					break
				}
				if litLen > limit-len(out) {
					return nil, fmt.Errorf("spice: LZ4 literal run too long")
				}
			}
		}
		if litLen > len(in)-ip || litLen > limit-len(out) {
			if litLen > len(in)-ip {
				return nil, errTruncated
			}
			return nil, fmt.Errorf("spice: LZ4 output overflows image")
		}
		out = append(out, in[ip:ip+litLen]...)
		ip += litLen
		if ip >= len(in) {
			break
		}
		if len(in)-ip < 2 {
			return nil, errTruncated
		}
		offset := int(in[ip]) | int(in[ip+1])<<8
		ip += 2
		if offset == 0 || offset > len(out)-max(0, blockStart-lz4Window) {
			return nil, fmt.Errorf("spice: bad LZ4 match offset %d", offset)
		}
		matchLen := int(token&0x0f) + 4
		if token&0x0f == 15 {
			for {
				if ip >= len(in) {
					return nil, errTruncated
				}
				b := in[ip]
				ip++
				matchLen += int(b)
				if b != 255 {
					break
				}
				if matchLen > limit-len(out) {
					return nil, fmt.Errorf("spice: LZ4 match too long")
				}
			}
		}
		if matchLen > limit-len(out) {
			return nil, fmt.Errorf("spice: LZ4 output overflows image")
		}
		src := len(out) - offset
		for i := 0; i < matchLen; i++ {
			out = append(out, out[src+i])
		}
	}
	return out, nil
}
