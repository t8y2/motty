// Package quic decodes SPICE's QUIC image compression.
//
// The model, arithmetic coding tables and bit reader are adapted from the
// MIT-licensed Shells-com/spice QUIC decoder (see NOTICE.md in the parent
// package). This version writes BGRA pixels directly, supports RGBA, RGB16
// and GRAY as well as RGB32/RGB24, and bounds-checks the compressed stream
// so malformed input returns an error instead of reading out of range.
package quic

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
)

// Image is a decoded QUIC image: top-down BGRA pixels, 4 bytes per pixel.
type Image struct {
	Width    int
	Height   int
	Pix      []byte // Width*Height*4, BGRA
	HasAlpha bool
}

const (
	// MaxDimension is the largest width or height accepted.
	MaxDimension = 16384
	// MaxPixels bounds the decoded image size.
	MaxPixels = 64 << 20

	quicMagic   = 0x43495551 // "QUIC"
	quicVersion = 0
)

// QUIC image types (spice-protocol QuicImageType).
const (
	typeInvalid = 0
	typeGray    = 1
	typeRGB16   = 2
	typeRGB24   = 3
	typeRGB32   = 4
	typeRGBA    = 5
)

const (
	wmimax  = 6
	defWmin = 2048
)

// Decode decodes one QUIC image stream. It returns an error for malformed
// data, unsupported types, or dimensions over the limits.
func Decode(data []byte) (*Image, error) {
	r := &bitReader{data: data}
	if !r.readWord() {
		return nil, errors.New("quic: short header")
	}
	r.word = r.next
	magic, ok := r.eat32()
	if !ok {
		return nil, errors.New("quic: short header")
	}
	if magic != quicMagic {
		return nil, errors.New("quic: bad magic")
	}
	version, ok := r.eat32()
	if !ok {
		return nil, errors.New("quic: short header")
	}
	if version != quicVersion {
		return nil, fmt.Errorf("quic: unsupported version %d", version)
	}
	typ, ok := r.eat32()
	if !ok {
		return nil, errors.New("quic: short header")
	}
	width32, ok := r.eat32()
	if !ok {
		return nil, errors.New("quic: short header")
	}
	height32, ok := r.eat32()
	if !ok {
		return nil, errors.New("quic: short header")
	}
	if width32 == 0 || height32 == 0 || width32 > MaxDimension || height32 > MaxDimension {
		return nil, fmt.Errorf("quic: bad dimensions %dx%d", width32, height32)
	}
	if uint64(width32)*uint64(height32) > MaxPixels {
		return nil, fmt.Errorf("quic: image %dx%d is too large", width32, height32)
	}
	width, height := int(width32), int(height32)
	d := &decoder{io: r, width: uint32(width), height: uint32(height), typ: typ}

	switch typ {
	case typeRGB32, typeRGB24:
		pix := make([]bgra, width*height)
		chans := newChannels(3, d.width, 8)
		state := newState()
		if err := d.decodeRGB3(chans, state, pix); err != nil {
			return nil, err
		}
		out := make([]byte, width*height*4)
		for i, p := range pix {
			out[i*4], out[i*4+1], out[i*4+2], out[i*4+3] = p[0], p[1], p[2], 0xff
		}
		return &Image{Width: width, Height: height, Pix: out}, nil
	case typeRGB16:
		pix := make([]rgb16Pixel, width*height)
		chans := newChannels(3, d.width, 5)
		state := newState()
		if err := d.decodeRGB16(chans, state, pix); err != nil {
			return nil, err
		}
		out := make([]byte, width*height*4)
		for i, p := range pix {
			v := uint32(p)
			r5 := (v >> 10) & 0x1f
			g5 := (v >> 5) & 0x1f
			b5 := v & 0x1f
			r := byte((r5 << 3) | (r5 >> 2))
			g := byte((g5 << 3) | (g5 >> 2))
			b := byte((b5 << 3) | (b5 >> 2))
			out[i*4], out[i*4+1], out[i*4+2], out[i*4+3] = b, g, r, 0xff
		}
		return &Image{Width: width, Height: height, Pix: out}, nil
	case typeRGBA:
		pix := make([]bgra, width*height)
		chans := newChannels(3, d.width, 8)
		state := newState()
		alphaChans := newChannels(1, d.width, 8)
		alphaState := newState()
		alpha := make([]alphaByte, width*height)
		if err := d.decodeRGBA(chans, state, alphaChans, alphaState, pix, alpha); err != nil {
			return nil, err
		}
		out := make([]byte, width*height*4)
		for i, p := range pix {
			out[i*4], out[i*4+1], out[i*4+2], out[i*4+3] = p[0], p[1], p[2], byte(alpha[i])
		}
		return &Image{Width: width, Height: height, Pix: out, HasAlpha: true}, nil
	case typeGray:
		gray := make([]alphaByte, width*height)
		chans := newChannels(1, d.width, 8)
		state := newState()
		if err := d.decodeGray(chans, state, gray); err != nil {
			return nil, err
		}
		out := make([]byte, width*height*4)
		for i, g := range gray {
			v := byte(g)
			out[i*4], out[i*4+1], out[i*4+2], out[i*4+3] = v, v, v, 0xff
		}
		return &Image{Width: width, Height: height, Pix: out}, nil
	default:
		return nil, fmt.Errorf("quic: unsupported image type %d", typ)
	}
}

// bitReader reads the big-endian bitstream of QUIC: 32-bit little-endian
// words, consumed from the most significant bit. It mirrors the reference
// decoder's io_word/io_next_word window.
type bitReader struct {
	data  []byte
	pos   int
	word  uint32
	next  uint32
	avail int
	err   error
}

func (b *bitReader) readWord() bool {
	if b.err != nil {
		return false
	}
	if b.pos+4 > len(b.data) {
		b.err = io.ErrUnexpectedEOF
		return false
	}
	b.next = binary.LittleEndian.Uint32(b.data[b.pos : b.pos+4])
	b.pos += 4
	return true
}

// eatBits consumes n bits, 0 < n < 32.
func (b *bitReader) eatBits(n int) bool {
	if b.err != nil {
		return false
	}
	if n <= 0 || n >= 32 {
		b.err = errors.New("quic: invalid bit count")
		return false
	}
	b.word <<= uint(n)
	delta := b.avail - n
	if delta >= 0 {
		b.avail = delta
		b.word |= b.next >> uint(b.avail)
		return true
	}
	delta = -delta
	b.word |= b.next << uint(delta)
	if !b.readWord() {
		return false
	}
	b.avail = 32 - delta
	b.word |= b.next >> uint(b.avail)
	return true
}

func (b *bitReader) eat32() (uint32, bool) {
	v := b.word
	if !b.eatBits(16) {
		return 0, false
	}
	if !b.eatBits(16) {
		return 0, false
	}
	return v, true
}

type decoder struct {
	io     *bitReader
	width  uint32
	height uint32
	typ    uint32
}

// pixel is the per-channel accessor used by the generic 3-channel decoder.
type pixel[P any] interface {
	get(ch int) uint32
	set(ch int, v uint32) P
	same(other P) bool
}

// bgra is one output pixel: [B, G, R, A]. Channels are numbered 0=R, 1=G,
// 2=B like the QUIC bitstream, so channel ch lives at byte 2-ch.
type bgra [4]byte

func (p bgra) get(ch int) uint32 { return uint32(p[2-ch]) }
func (p bgra) set(ch int, v uint32) bgra {
	p[2-ch] = byte(v)
	return p
}
func (p bgra) same(o bgra) bool { return p[0] == o[0] && p[1] == o[1] && p[2] == o[2] }

// rgb16Pixel is a 5:5:5 pixel with channels at bits 10(r), 5(g), 0(b).
type rgb16Pixel uint16

func (p rgb16Pixel) get(ch int) uint32 { return uint32(p>>uint(10-5*ch)) & 0x1f }
func (p rgb16Pixel) set(ch int, v uint32) rgb16Pixel {
	shift := uint(10 - 5*ch)
	return rgb16Pixel((uint32(p) &^ (0x1f << shift)) | ((v & 0x1f) << shift))
}
func (p rgb16Pixel) same(o rgb16Pixel) bool { return p&0x7fff == o&0x7fff }

// alphaByte is a single 8-bit channel used for the RGBA alpha pass and gray.
type alphaByte byte

func (p alphaByte) get(ch int) uint32              { return uint32(p) }
func (p alphaByte) set(ch int, v uint32) alphaByte { return alphaByte(v) }
func (p alphaByte) same(o alphaByte) bool          { return p == o }

// decodeRGB3 decodes a 3-channel 8bpc image into BGRA pixels (alpha left 0).
func (d *decoder) decodeRGB3(chans []*channel, state *state, pix []bgra) error {
	w := int(d.width)
	if err := row0(d, state, chans, pix[:w], 8, 0xff); err != nil {
		return err
	}
	for y := 1; y < int(d.height); y++ {
		chans[0].correlateRowZero = chans[0].correlateRow[0]
		chans[1].correlateRowZero = chans[1].correlateRow[0]
		chans[2].correlateRowZero = chans[2].correlateRow[0]
		prev := pix[(y-1)*w : y*w]
		cur := pix[y*w : (y+1)*w]
		if err := row(d, state, chans, prev, cur, 8, 0xff); err != nil {
			return err
		}
	}
	return nil
}

// decodeRGB16 decodes a 3-channel 5bpc image into 5:5:5 pixels.
func (d *decoder) decodeRGB16(chans []*channel, state *state, pix []rgb16Pixel) error {
	w := int(d.width)
	if err := row0(d, state, chans, pix[:w], 5, 0x1f); err != nil {
		return err
	}
	for y := 1; y < int(d.height); y++ {
		for c := range chans {
			chans[c].correlateRowZero = chans[c].correlateRow[0]
		}
		prev := pix[(y-1)*w : y*w]
		cur := pix[y*w : (y+1)*w]
		if err := row(d, state, chans, prev, cur, 5, 0x1f); err != nil {
			return err
		}
	}
	return nil
}

// decodeRGBA decodes the RGB pass and the per-row alpha pass interleaved in
// the QUIC bitstream. The two passes keep separate coder state and channels.
func (d *decoder) decodeRGBA(chans []*channel, state *state, alphaChans []*channel, alphaState *state, pix []bgra, alpha []alphaByte) error {
	w := int(d.width)
	h := int(d.height)
	if err := row0(d, state, chans, pix[:w], 8, 0xff); err != nil {
		return err
	}
	if err := row0(d, alphaState, alphaChans, alpha[:w], 8, 0xff); err != nil {
		return err
	}
	for y := 1; y < h; y++ {
		for c := range chans {
			chans[c].correlateRowZero = chans[c].correlateRow[0]
		}
		prev := pix[(y-1)*w : y*w]
		cur := pix[y*w : (y+1)*w]
		if err := row(d, state, chans, prev, cur, 8, 0xff); err != nil {
			return err
		}
		alphaChans[0].correlateRowZero = alphaChans[0].correlateRow[0]
		aprev := alpha[(y-1)*w : y*w]
		acur := alpha[y*w : (y+1)*w]
		if err := row(d, alphaState, alphaChans, aprev, acur, 8, 0xff); err != nil {
			return err
		}
	}
	return nil
}

func (d *decoder) decodeGray(chans []*channel, state *state, gray []alphaByte) error {
	w := int(d.width)
	if err := row0(d, state, chans, gray[:w], 8, 0xff); err != nil {
		return err
	}
	for y := 1; y < int(d.height); y++ {
		chans[0].correlateRowZero = chans[0].correlateRow[0]
		prev := gray[(y-1)*w : y*w]
		cur := gray[y*w : (y+1)*w]
		if err := row(d, state, chans, prev, cur, 8, 0xff); err != nil {
			return err
		}
	}
	return nil
}

// row0 decodes the first row (no previous row) of one plane.
func row0[P pixel[P]](d *decoder, state *state, chans []*channel, row []P, bpc uint32, mask uint32) error {
	var pos uint32
	width := uint32(len(row))
	for wmimax > state.wmidx && state.wmileft <= width {
		if state.wmileft > 0 {
			if err := row0Seg(d, state, chans, row, pos, pos+state.wmileft, bppmask[state.wmidx], bpc, mask); err != nil {
				return err
			}
			pos += state.wmileft
			width -= state.wmileft
		}
		state.wmidx++
		state.setWmTrigger()
		state.wmileft = defWmin
	}
	if width != 0 {
		if err := row0Seg(d, state, chans, row, pos, pos+width, bppmask[state.wmidx], bpc, mask); err != nil {
			return err
		}
		if wmimax > state.wmidx {
			state.wmileft -= width
		}
	}
	return nil
}

func row0Seg[P pixel[P]](d *decoder, state *state, chans []*channel, row []P, i, end uint32, waitmask, bpc, mask uint32) error {
	if end <= i {
		return nil
	}
	var stopidx uint32
	if i == 0 {
		// First pixel: no left neighbour.
		for c, ch := range chans {
			if err := pixelRow0First(d, ch, row, 0, c, mask); err != nil {
				return err
			}
		}
		if state.waitcnt != 0 {
			state.waitcnt--
		} else {
			state.waitcnt = state.tabrand() & waitmask
			for c, ch := range chans {
				ch.bucketsPtrs[ch.correlateRowZero].updateModel(ch.family, state, uint32(ch.correlateRow[0]), bpc)
				_ = c
			}
		}
		i = 1
		stopidx = i + state.waitcnt
	} else {
		stopidx = i + state.waitcnt
	}
	for stopidx < end {
		for ; i <= stopidx; i++ {
			if err := pixelRow0(d, chans, row, i, mask); err != nil {
				return err
			}
		}
		for _, ch := range chans {
			ch.bucketsPtrs[ch.correlateRow[stopidx-1]].updateModel(ch.family, state, uint32(ch.correlateRow[stopidx]), bpc)
		}
		stopidx = i + (state.tabrand() & waitmask)
	}
	for ; i < end; i++ {
		if err := pixelRow0(d, chans, row, i, mask); err != nil {
			return err
		}
	}
	state.waitcnt = stopidx - end
	return nil
}

func pixelRow0First[P pixel[P]](d *decoder, ch *channel, row []P, i uint32, c int, mask uint32) error {
	// The reference uses find_bucket(correlate_row[-1]) for index 0.
	bucket := ch.bucketsPtrs[ch.correlateRowZero]
	rc, cwlen := ch.family.golombDecoding(bucket.bestcode, d.io.word)
	if cwlen <= 0 || cwlen >= 32 {
		return errors.New("quic: bad golomb code")
	}
	if !d.io.eatBits(cwlen) {
		return d.io.err
	}
	ch.correlateRow[i] = rc
	row[i] = row[i].set(c, ch.family.xlatL2U[rc]&mask)
	return nil
}

func pixelRow0[P pixel[P]](d *decoder, chans []*channel, row []P, i uint32, mask uint32) error {
	for c, ch := range chans {
		bucket := ch.bucketsPtrs[ch.correlateRow[i-1]]
		rc, cwlen := ch.family.golombDecoding(bucket.bestcode, d.io.word)
		if cwlen <= 0 || cwlen >= 32 {
			return errors.New("quic: bad golomb code")
		}
		if !d.io.eatBits(cwlen) {
			return d.io.err
		}
		ch.correlateRow[i] = rc
		v := (ch.family.xlatL2U[rc] + row[i-1].get(c)) & mask
		row[i] = row[i].set(c, v)
	}
	return nil
}

// row decodes one row using the previous row as prediction.
func row[P pixel[P]](d *decoder, state *state, chans []*channel, prev, cur []P, bpc, mask uint32) error {
	var pos uint32
	width := uint32(len(cur))
	for wmimax > state.wmidx && state.wmileft <= width {
		if state.wmileft > 0 {
			if err := rowSeg(d, state, chans, prev, cur, pos, pos+state.wmileft, bpc, mask); err != nil {
				return err
			}
			pos += state.wmileft
			width -= state.wmileft
		}
		state.wmidx++
		state.setWmTrigger()
		state.wmileft = defWmin
	}
	if width != 0 {
		if err := rowSeg(d, state, chans, prev, cur, pos, pos+width, bpc, mask); err != nil {
			return err
		}
		if wmimax > state.wmidx {
			state.wmileft -= width
		}
	}
	return nil
}

func rowSeg[P pixel[P]](d *decoder, state *state, chans []*channel, prev, cur []P, start, end uint32, bpc, mask uint32) error {
	if end <= start {
		return nil
	}
	waitmask := bppmask[state.wmidx]
	i := start
	var stopidx uint32
	var runIndex uint32
	if i == 0 {
		for c, ch := range chans {
			bucket := ch.bucketsPtrs[ch.correlateRowZero]
			rc, cwlen := ch.family.golombDecoding(bucket.bestcode, d.io.word)
			if cwlen <= 0 || cwlen >= 32 {
				return errors.New("quic: bad golomb code")
			}
			if !d.io.eatBits(cwlen) {
				return d.io.err
			}
			ch.correlateRow[0] = rc
			v := (ch.family.xlatL2U[rc] + prev[0].get(c)) & mask
			cur[0] = cur[0].set(c, v)
		}
		if state.waitcnt != 0 {
			state.waitcnt--
		} else {
			state.waitcnt = state.tabrand() & waitmask
			for _, ch := range chans {
				ch.bucketsPtrs[ch.correlateRowZero].updateModel(ch.family, state, uint32(ch.correlateRow[0]), bpc)
			}
		}
		i = 1
		stopidx = i + state.waitcnt
	} else {
		stopidx = i + state.waitcnt
	}

	for {
		ran := false
		for stopidx < end && !ran {
			for ; i <= stopidx; i++ {
				if prev[i-1].same(prev[i]) && runIndex != i && i > 2 && cur[i-1].same(cur[i-2]) {
					state.waitcnt = stopidx - i
					runIndex = i
					n, err := d.decodeRun(state)
					if err != nil {
						return err
					}
					if n > uint64(end-i) {
						return errors.New("quic: bad RLE run")
					}
					runEnd := i + uint32(n)
					for ; i < runEnd; i++ {
						cur[i] = cur[i-1]
					}
					if i == end {
						return nil
					}
					stopidx = i + state.waitcnt
					ran = true
					break
				}
				if err := decodePixel(d, chans, prev, cur, i, mask); err != nil {
					return err
				}
			}
			if ran {
				break
			}
			for _, ch := range chans {
				ch.bucketsPtrs[ch.correlateRow[stopidx-1]].updateModel(ch.family, state, uint32(ch.correlateRow[stopidx]), bpc)
			}
			stopidx = i + (state.tabrand() & waitmask)
		}
		if !ran {
			for ; i < end; i++ {
				if prev[i-1].same(prev[i]) && runIndex != i && i > 2 && cur[i-1].same(cur[i-2]) {
					state.waitcnt = stopidx - i
					runIndex = i
					n, err := d.decodeRun(state)
					if err != nil {
						return err
					}
					if n > uint64(end-i) {
						return errors.New("quic: bad RLE run")
					}
					runEnd := i + uint32(n)
					for ; i < runEnd; i++ {
						cur[i] = cur[i-1]
					}
					if i == end {
						return nil
					}
					stopidx = i + state.waitcnt
					ran = true
					break
				}
				if err := decodePixel(d, chans, prev, cur, i, mask); err != nil {
					return err
				}
			}
		}
		if !ran {
			state.waitcnt = stopidx - end
			return nil
		}
	}
}

func decodePixel[P pixel[P]](d *decoder, chans []*channel, prev, cur []P, i uint32, mask uint32) error {
	for c, ch := range chans {
		bucket := ch.bucketsPtrs[ch.correlateRow[i-1]]
		rc, cwlen := ch.family.golombDecoding(bucket.bestcode, d.io.word)
		if cwlen <= 0 || cwlen >= 32 {
			return errors.New("quic: bad golomb code")
		}
		if !d.io.eatBits(cwlen) {
			return d.io.err
		}
		ch.correlateRow[i] = rc
		v := (ch.family.xlatL2U[rc] + ((cur[i-1].get(c) + prev[i].get(c)) >> 1)) & mask
		cur[i] = cur[i].set(c, v)
	}
	return nil
}

func (d *decoder) decodeRun(s *state) (uint64, error) {
	var runlen uint64
	const maxRun = 1 << 30
	for {
		x := ^(d.io.word >> 24) & 0xff
		temp := int(zeroLUT[x])
		for hits := 1; hits <= temp; hits++ {
			runlen += uint64(s.melcorder)
			if runlen > maxRun {
				return 0, errors.New("quic: RLE run too long")
			}
			if s.melcstate < 31 {
				s.melcstate++
				s.melclen = uint32(quicJ[s.melcstate])
				s.melcorder = 1 << s.melclen
			}
		}
		if temp != 8 {
			if !d.io.eatBits(temp + 1) {
				return 0, d.io.err
			}
			break
		}
		if !d.io.eatBits(8) {
			return 0, d.io.err
		}
	}
	if s.melclen != 0 {
		runlen += uint64(d.io.word >> (32 - s.melclen))
		if !d.io.eatBits(int(s.melclen)) {
			return 0, d.io.err
		}
	}
	if s.melcstate != 0 {
		s.melcstate--
		s.melclen = uint32(quicJ[s.melcstate])
		s.melcorder = 1 << s.melclen
	}
	return runlen, nil
}

// --- model, channels and arithmetic tables (adapted from Shells-com/spice) ---

type family struct {
	bpc             uint32
	limit           uint32
	nGRcodewords    [8]uint32
	notGRcwlen      [8]uint32
	notGRprefixmask [8]uint32
	notGRsuffixlen  [8]uint32
	xlatU2L         [256]uint32
	xlatL2U         [256]uint32
}

var (
	family5 = initFamily(5, 26)
	family8 = initFamily(8, 26)
)

func initFamily(bpc, limit uint32) *family {
	f := &family{bpc: bpc, limit: limit}
	for l := uint32(0); l < bpc; l++ {
		altprefixlen := limit - bpc
		if altprefixlen > bppmask[bpc-l] {
			altprefixlen = bppmask[bpc-l]
		}
		altcodewords := bppmask[bpc] + 1 - (altprefixlen << l)
		f.nGRcodewords[l] = altprefixlen << l
		f.notGRcwlen[l] = altprefixlen + ceilLog2(altcodewords)
		f.notGRprefixmask[l] = bppmask[32-altprefixlen]
		f.notGRsuffixlen[l] = ceilLog2(altcodewords)
	}
	pixelbitmask := bppmask[bpc]
	pixelbitmaskshr := pixelbitmask >> 1
	for s := uint32(0); s <= pixelbitmask; s++ {
		if s <= pixelbitmaskshr {
			f.xlatU2L[s] = s << 1
		} else {
			f.xlatU2L[s] = ((pixelbitmask - s) << 1) + 1
		}
	}
	for s := uint32(0); s <= pixelbitmask; s++ {
		if s&1 == 1 {
			f.xlatL2U[s] = pixelbitmask - (s >> 1)
		} else {
			f.xlatL2U[s] = s >> 1
		}
	}
	return f
}

func (f *family) golombDecoding(l, nbits uint32) (byte, int) {
	if l >= 8 {
		return 0, 0
	}
	if nbits > f.notGRprefixmask[l] {
		zeroPrefix := uint32(bits.LeadingZeros32(nbits))
		cwlen := int(zeroPrefix + 1 + l)
		if cwlen <= 0 || cwlen >= 32 {
			return 0, 0
		}
		rc := byte((zeroPrefix << l) | ((nbits >> uint(32-cwlen)) & bppmask[l]))
		return rc, cwlen
	}
	cwlen := int(f.notGRcwlen[l])
	if cwlen <= 0 || cwlen >= 32 {
		return 0, 0
	}
	rc := byte(f.nGRcodewords[l] + ((nbits >> uint(32-cwlen)) & bppmask[f.notGRsuffixlen[l]]))
	return rc, cwlen
}

type bucket struct {
	bestcode uint32
	counters [8]uint32
}

func newBucket(bpp uint32) *bucket {
	return &bucket{bestcode: bpp}
}

func (b *bucket) updateModel(f *family, s *state, curval, bpc uint32) {
	pcounters := &b.counters
	bestcode := bpc - 1
	pcounters[bestcode] += golombCodeLen(f, curval, bestcode)
	bestcodeLen := pcounters[bestcode]
	for i := int(bpc) - 2; i >= 0; i-- {
		pcounters[i] += golombCodeLen(f, curval, uint32(i))
		if pcounters[i] < bestcodeLen {
			bestcode = uint32(i)
			bestcodeLen = pcounters[i]
		}
	}
	b.bestcode = bestcode
	if bestcodeLen > s.wmTrigger {
		for i := uint32(0); i < bpc; i++ {
			pcounters[i] >>= 1
		}
	}
}

func golombCodeLen(f *family, n, l uint32) uint32 {
	if n < f.nGRcodewords[l] {
		return (n >> l) + 1 + l
	}
	return f.notGRcwlen[l]
}

type channel struct {
	family           *family
	bucketsPtrs      []*bucket
	correlateRow     []byte
	correlateRowZero byte
}

type model struct {
	bpc         uint32
	levels      uint32
	nBucketPtrs uint32
	repfirst    uint32
	firstsize   uint32
	repnext     uint32
	mulsize     uint32
	nBuckets    uint32
}

const quicEvol = 3

func newModel(bpc uint32) *model {
	m := &model{bpc: bpc, levels: 1 << bpc}
	switch quicEvol {
	case 3:
		m.repfirst, m.firstsize, m.repnext, m.mulsize = 1, 1, 1, 2
	}
	repcntr := m.repfirst + 1
	bsize := m.firstsize
	var bstart, bend uint32
	for {
		if m.nBuckets > 0 {
			bstart = bend + 1
		} else {
			bstart = 0
		}
		repcntr--
		if repcntr == 0 {
			repcntr = m.repnext
			bsize *= m.mulsize
		}
		bend = bstart + bsize - 1
		if m.nBucketPtrs == 0 {
			m.nBucketPtrs = m.levels
		}
		if bend >= m.levels-1 {
			break
		}
		m.nBuckets++
	}
	return m
}

type familyStat struct {
	bucketPtrs []*bucket
}

func newFamilyStat(m *model) *familyStat {
	st := &familyStat{}
	var bstart, bend uint32
	repcntr := m.repfirst + 1
	bsize := m.firstsize
	for bend < m.levels-1 {
		repcntr--
		if repcntr == 0 {
			repcntr = m.repnext
			bsize *= m.mulsize
		}
		bend = bstart + bsize - 1
		if bend+bsize >= m.levels {
			bend = m.levels - 1
		}
		b := newBucket(m.bpc - 1)
		for i := bstart; i <= bend; i++ {
			st.bucketPtrs = append(st.bucketPtrs, b)
		}
		bstart = bend + 1
	}
	return st
}

func newChannels(n int, width, bpc uint32) []*channel {
	fam := family8
	if bpc == 5 {
		fam = family5
	}
	out := make([]*channel, n)
	for i := range out {
		fs := newFamilyStat(newModel(bpc))
		out[i] = &channel{
			family:       fam,
			bucketsPtrs:  fs.bucketPtrs,
			correlateRow: make([]byte, width),
		}
	}
	return out
}

type state struct {
	waitcnt     uint32
	tabrandSeed uint8
	wmTrigger   uint32
	wmidx       uint32
	wmileft     uint32
	melcstate   uint32
	melclen     uint32
	melcorder   uint64
}

func newState() *state {
	s := &state{tabrandSeed: 0xff, wmileft: defWmin}
	s.melcstate = 0
	s.melclen = uint32(quicJ[0])
	s.melcorder = 1 << s.melclen
	s.setWmTrigger()
	return s
}

func (s *state) setWmTrigger() {
	wm := s.wmidx
	if wm > 10 {
		wm = 10
	}
	s.wmTrigger = besttrigtab[quicEvol/2][wm]
}

func (s *state) tabrand() uint32 {
	s.tabrandSeed++
	return tabrandChaos[s.tabrandSeed]
}

var besttrigtab = [...][11]uint32{
	{550, 900, 800, 700, 500, 350, 300, 200, 180, 180, 160},
	{110, 550, 900, 800, 550, 400, 350, 250, 140, 160, 140},
	{100, 120, 550, 900, 700, 500, 400, 300, 220, 250, 160},
}

var bppmask = [...]uint32{
	0x00000000,
	0x00000001, 0x00000003, 0x00000007, 0x0000000f,
	0x0000001f, 0x0000003f, 0x0000007f, 0x000000ff,
	0x000001ff, 0x000003ff, 0x000007ff, 0x00000fff,
	0x00001fff, 0x00003fff, 0x00007fff, 0x0000ffff,
	0x0001ffff, 0x0003ffff, 0x0007ffff, 0x000fffff,
	0x001fffff, 0x003fffff, 0x007fffff, 0x00ffffff,
	0x01ffffff, 0x03ffffff, 0x07ffffff, 0x0fffffff,
	0x1fffffff, 0x3fffffff, 0x7fffffff, 0xffffffff,
}

var quicJ = [...]uint8{
	0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 5, 5, 6, 6,
	7, 7, 8, 9, 10, 11, 12, 13, 14, 15,
}

var tabrandChaos = [...]uint32{
	0x02c57542, 0x35427717, 0x2f5a2153, 0x9244f155, 0x7bd26d07, 0x354c6052,
	0x57329b28, 0x2993868e, 0x6cd8808c, 0x147b46e0, 0x99db66af, 0xe32b4cac,
	0x1b671264, 0x9d433486, 0x62a4c192, 0x06089a4b, 0x9e3dce44, 0xdaabee13,
	0x222425ea, 0xa46f331d, 0xcd589250, 0x8bb81d7f, 0xc8b736b9, 0x35948d33,
	0xd7ac7fd0, 0x5fbe2803, 0x2cfbc105, 0x013dbc4e, 0x7a37820f, 0x39f88e9e,
	0xedd58794, 0xc5076689, 0xfcada5a4, 0x64c2f46d, 0xb3ba3243, 0x8974b4f9,
	0x5a05aebd, 0x20afcd00, 0x39e2b008, 0x88a18a45, 0x600bde29, 0xf3971ace,
	0xf37b0a6b, 0x7041495b, 0x70b707ab, 0x06beffbb, 0x4206051f, 0xe13c4ee3,
	0xc1a78327, 0x91aa067c, 0x8295f72a, 0x732917a6, 0x1d871b4d, 0x4048f136,
	0xf1840e7e, 0x6a6048c1, 0x696cb71a, 0x7ff501c3, 0x0fc6310b, 0x57e0f83d,
	0x8cc26e74, 0x11a525a2, 0x946934c7, 0x7cd888f0, 0x8f9d8604, 0x4f86e73b,
	0x04520316, 0xdeeea20c, 0xf1def496, 0x67687288, 0xf540c5b2, 0x22401484,
	0x3478658a, 0xc2385746, 0x01979c2c, 0x5dad73c8, 0x0321f58b, 0xf0fedbee,
	0x92826ddf, 0x284bec73, 0x5b1a1975, 0x03df1e11, 0x20963e01, 0xa17cf12b,
	0x740d776e, 0xa7a6bf3c, 0x01b5cce4, 0x1118aa76, 0xfc6fac0a, 0xce927e9b,
	0x00bf2567, 0x806f216c, 0xbca69056, 0x795bd3e9, 0xc9dc4557, 0x8929b6c2,
	0x789d52ec, 0x3f3fbf40, 0xb9197368, 0xa38c15b5, 0xc3b44fa8, 0xca8333b0,
	0xb7e8d590, 0xbe807feb, 0xbf5f8360, 0xd99e2f5c, 0x372928e1, 0x7c757c4c,
	0x0db5b154, 0xc01ede02, 0x1fc86e78, 0x1f3985be, 0xb4805c77, 0x00c880fa,
	0x974c1b12, 0x35ab0214, 0xb2dc840d, 0x5b00ae37, 0xd313b026, 0xb260969d,
	0x7f4c8879, 0x1734c4d3, 0x49068631, 0xb9f6a021, 0x6b863e6f, 0xcee5debf,
	0x29f8c9fb, 0x53dd6880, 0x72b61223, 0x1f67a9fd, 0x0a0f6993, 0x13e59119,
	0x11cca12e, 0xfe6b6766, 0x16b6effc, 0x97918fc4, 0xc2b8a563, 0x94f2f741,
	0x0bfa8c9a, 0xd1537ae8, 0xc1da349c, 0x873c60ca, 0x95005b85, 0x9b5c080e,
	0xbc8abbd9, 0xe1eab1d2, 0x6dac9070, 0x4ea9ebf1, 0xe0cf30d4, 0x1ef5bd7b,
	0xd161043e, 0x5d2fa2e2, 0xff5d3cae, 0x86ed9f87, 0x2aa1daa1, 0xbd731a34,
	0x9e8f4b22, 0xb1c2c67a, 0xc21758c9, 0xa182215d, 0xccb01948, 0x8d168df7,
	0x04238cfe, 0x368c3dbc, 0x0aeadca5, 0xbad21c24, 0x0a71fee5, 0x9fc5d872,
	0x54c152c6, 0xfc329483, 0x6783384a, 0xeddb3e1c, 0x65f90e30, 0x884ad098,
	0xce81675a, 0x4b372f7d, 0x68bf9a39, 0x43445f1e, 0x40f8d8cb, 0x90d5acb6,
	0x4cd07282, 0x349eeb06, 0x0c9d5332, 0x520b24ef, 0x80020447, 0x67976491,
	0x2f931ca3, 0xfe9b0535, 0xfcd30220, 0x61a9e6cc, 0xa487d8d7, 0x3f7c5dd1,
	0x7d0127c5, 0x48f51d15, 0x60dea871, 0xc9a91cb7, 0x58b53bb3, 0x9d5e0b2d,
	0x624a78b4, 0x30dbee1b, 0x9bdf22e7, 0x1df5c299, 0x2d5643a7, 0xf4dd35ff,
	0x03ca8fd6, 0x53b47ed8, 0x6f2c19aa, 0xfeb0c1f4, 0x49e54438, 0x2f2577e6,
	0xbf876969, 0x72440ea9, 0xfa0bafb8, 0x74f5b3a0, 0x7dd357cd, 0x89ce1358,
	0x6ef2cdda, 0x1e7767f3, 0xa6be9fdb, 0x4f5f88f8, 0xba994a3a, 0x08ca6b65,
	0xe0893818, 0x9e00a16a, 0xf42bfc8f, 0x9972eedc, 0x749c8b51, 0x32c05f5e,
	0xd706805f, 0x6bfbb7cf, 0xd9210a10, 0x31a1db97, 0x923a9559, 0x37a7a1f6,
	0x059f8861, 0xca493e62, 0x65157e81, 0x8f6467dd, 0xab85ff9f, 0x9331aff2,
	0x8616b9f5, 0xedbd5695, 0xee7e29b1, 0x313ac44f, 0xb903112f, 0x432ef649,
	0xdc0a36c0, 0x61cf2bba, 0x81474925, 0xa8b6c7ad, 0xee5931de, 0xb2f8158d,
	0x59fb7409, 0x2e3dfaed, 0x9af25a3f, 0xe1fed4d5,
}

var zeroLUT = quicMakeZeroLUT()

func quicMakeZeroLUT() []byte {
	var j, k, l uint8
	res := make([]byte, 256)
	j, k = 1, 1
	l = 8
	for i := 0; i < 256; i++ {
		res[i] = l
		k--
		if k == 0 {
			k = j
			l--
			j *= 2
		}
	}
	return res
}

func ceilLog2(val uint32) uint32 {
	if val == 1 {
		return 0
	}
	result := uint32(0)
	val--
	for ; val > 0; val >>= 1 {
		result++
	}
	return result
}
