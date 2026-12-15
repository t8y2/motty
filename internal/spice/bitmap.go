package spice

import "fmt"

// decodeRawBitmap decodes a SpiceBitmap payload to BGRA, top-down.
// data is the bitmap's pixel data; palette contains 0x00RRGGBB entries.
func decodeRawBitmap(format uint8, flags uint8, width, height int, stride int, data []byte, palette []uint32) (*decodedImage, error) {
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	var bpp int
	switch format {
	case bitmapFormat1BitLE, bitmapFormat1BitBE:
		bpp = 1
	case bitmapFormat4BitLE, bitmapFormat4BitBE:
		bpp = 4
	case bitmapFormat8Bit:
		bpp = 8
	case bitmapFormat16Bit:
		bpp = 16
	case bitmapFormat24Bit:
		bpp = 24
	case bitmapFormat32Bit, bitmapFormatRGBA:
		bpp = 32
	case bitmapFormat8BitA:
		bpp = 8
	default:
		return nil, fmt.Errorf("spice: unsupported bitmap format %d", format)
	}
	rowBytes := 0
	if bpp == 1 {
		rowBytes = (width + 7) / 8
	} else {
		rowBytes = (width*bpp + 7) / 8
	}
	if height > 0 && stride < rowBytes {
		return nil, fmt.Errorf("spice: bitmap stride %d shorter than row %d", stride, rowBytes)
	}
	if stride < 0 || int64(stride)*int64(height) > int64(len(data)) {
		// Some producers send a tighter last row. Accept when at least the
		// final row's used bytes are present.
		if int64(height-1)*int64(stride)+int64(rowBytes) > int64(len(data)) {
			return nil, errTruncated
		}
	}
	topDown := flags&bitmapFlagTopDown != 0
	pix := make([]byte, width*height*4)
	img := &decodedImage{Width: width, Height: height, Pix: pix}
	if format == bitmapFormatRGBA {
		img.HasAlpha = true
	}
	if format == bitmapFormat8BitA {
		img.HasAlpha = true
		for y := 0; y < height; y++ {
			sy := y
			if !topDown {
				sy = height - 1 - y
			}
			row := data[sy*stride : sy*stride+rowBytes]
			for x := 0; x < width; x++ {
				o := (y*width + x) * 4
				pix[o+3] = row[x]
			}
		}
		if !topDown {
			flipRows(pix, width, height)
		}
		return img, nil
	}
	if bpp < 16 {
		// Indexed formats need a palette.
		palLen := len(palette)
		index := func(v int) uint32 {
			if palLen == 0 {
				return 0
			}
			return palette[v%palLen]
		}
		for y := 0; y < height; y++ {
			sy := y
			if !topDown {
				sy = height - 1 - y
			}
			row := data[sy*stride : sy*stride+rowBytes]
			for x := 0; x < width; x++ {
				var idx int
				switch format {
				case bitmapFormat1BitLE:
					idx = int((row[x>>3] >> (x & 7)) & 1)
				case bitmapFormat1BitBE:
					idx = int((row[x>>3] >> (7 - (x & 7))) & 1)
				case bitmapFormat4BitLE:
					if x&1 == 0 {
						idx = int(row[x>>1] & 0x0f)
					} else {
						idx = int(row[x>>1] >> 4)
					}
				case bitmapFormat4BitBE:
					if x&1 == 0 {
						idx = int(row[x>>1] >> 4)
					} else {
						idx = int(row[x>>1] & 0x0f)
					}
				case bitmapFormat8Bit:
					idx = int(row[x])
				}
				rgbToBGRA(index(idx), pix[(y*width+x)*4:])
			}
		}
		if !topDown {
			flipRows(pix, width, height)
		}
		return img, nil
	}
	bytesPerPixel := bpp / 8
	for y := 0; y < height; y++ {
		sy := y
		if !topDown {
			sy = height - 1 - y
		}
		row := data[sy*stride : sy*stride+rowBytes]
		for x := 0; x < width; x++ {
			o := (y*width + x) * 4
			s := row[x*bytesPerPixel:]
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

// decodeMaskBitmap decodes a 1-bit mask bitmap into one byte per pixel, with
// 1 meaning "draw" (before applying the mask inversion flag).
func decodeMaskBitmap(format uint8, flags uint8, width, height int, stride int, data []byte) ([]byte, error) {
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	if format != bitmapFormat1BitLE && format != bitmapFormat1BitBE {
		return nil, fmt.Errorf("spice: unsupported mask bitmap format %d", format)
	}
	rowBytes := (width + 7) / 8
	if height > 0 && stride < rowBytes {
		return nil, fmt.Errorf("spice: mask stride %d shorter than row %d", stride, rowBytes)
	}
	if stride < 0 || int64(height-1)*int64(stride)+int64(rowBytes) > int64(len(data)) {
		return nil, errTruncated
	}
	topDown := flags&bitmapFlagTopDown != 0
	out := make([]byte, width*height)
	for y := 0; y < height; y++ {
		sy := y
		if !topDown {
			sy = height - 1 - y
		}
		row := data[sy*stride : sy*stride+rowBytes]
		for x := 0; x < width; x++ {
			var bit byte
			if format == bitmapFormat1BitLE {
				bit = (row[x>>3] >> (x & 7)) & 1
			} else {
				bit = (row[x>>3] >> (7 - (x & 7))) & 1
			}
			out[y*width+x] = bit
		}
	}
	return out, nil
}
