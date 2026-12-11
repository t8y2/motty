package orders

// This file decodes GLYPH_DATA_V2, the glyph record carried inline by a
// FastGlyph order (MS-RDPEGDI 2.2.2.2.1.2.6). Its x/y/cx/cy fields use the
// "2-byte" variable-length encodings, unlike Cache Glyph Rev 1's GLYPH_DATA
// (MS-RDPEGDI 2.2.2.2.1.3.2), whose fields are fixed 16-bit values. The two
// layouts are not interchangeable: reading GLYPH_DATA_V2 as the fixed form
// turns the bitmap bytes into garbage cell sizes, so new glyphs are never
// cached and later glyph references replay a stale or missing glyph.

// read2ByteUnsigned reads a "2-byte unsigned" field: a lone byte when its top
// bit is clear (7-bit value), or two bytes when it is set
// (value = ((first & 0x7F) << 8) | second).
func read2ByteUnsigned(data []byte) (uint32, []byte, bool) {
	if len(data) < 1 {
		return 0, data, false
	}
	first := data[0]
	if first&0x80 == 0 {
		return uint32(first & 0x7F), data[1:], true
	}
	if len(data) < 2 {
		return 0, data, false
	}
	return uint32(first&0x7F)<<8 | uint32(data[1]), data[2:], true
}

// read2ByteSigned reads a "2-byte signed" field: bit 6 is the sign, bits 0-5
// the magnitude; a set bit 7 makes a second byte follow with the low 8 bits of
// the magnitude.
func read2ByteSigned(data []byte) (int32, []byte, bool) {
	if len(data) < 1 {
		return 0, data, false
	}
	first := data[0]
	negative := first&0x40 != 0
	magnitude := int32(first & 0x3F)
	if first&0x80 != 0 {
		if len(data) < 2 {
			return 0, data, false
		}
		magnitude = magnitude<<8 | int32(data[1])
		data = data[2:]
	} else {
		data = data[1:]
	}
	if negative {
		magnitude = -magnitude
	}
	return magnitude, data, true
}

// parseGlyphDataV2 decodes one GLYPH_DATA_V2 record: x and y as "2-byte
// signed", cx and cy as "2-byte unsigned", then the 1bpp bitmap that fills the
// rest of the bytes. It reports false when the header or bitmap is truncated or
// the cell is empty, matching the protocol's own rejection of cx==0 or cy==0.
func parseGlyphDataV2(data []byte) (CachedGlyph, bool) {
	x, rest, ok := read2ByteSigned(data)
	if !ok {
		return CachedGlyph{}, false
	}
	y, rest, ok := read2ByteSigned(rest)
	if !ok {
		return CachedGlyph{}, false
	}
	cx, rest, ok := read2ByteUnsigned(rest)
	if !ok {
		return CachedGlyph{}, false
	}
	cy, rest, ok := read2ByteUnsigned(rest)
	if !ok {
		return CachedGlyph{}, false
	}
	if cx == 0 || cy == 0 {
		return CachedGlyph{}, false
	}
	rowBytes := (int(cx) + 7) / 8
	need := rowBytes * int(cy)
	if len(rest) < need {
		return CachedGlyph{}, false
	}
	return CachedGlyph{
		X:    int16(x),
		Y:    int16(y),
		CX:   uint16(cx),
		CY:   uint16(cy),
		Data: rest[:need],
	}, true
}
