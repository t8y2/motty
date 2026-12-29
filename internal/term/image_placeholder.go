package term

import "slices"

// KittyPlaceholder is a single terminal cell whose glyph is supplied by a
// virtual image placement. Its background remains ordinary terminal text.
const KittyPlaceholder = '\U0010eeee'

// A dense grid can have three marks per cell. Store the protocol fields on
// just those lines that need them, outside the ordinary combining mark limit.
// Only cells whose rune is still KittyPlaceholder consult this data.
type kittyCell struct {
	underline   Color
	row, column uint16
	high, count uint8
}

func copyKittyCells(src *[]kittyCell, width int) *[]kittyCell {
	if src == nil || width == 0 {
		return nil
	}
	cells := make([]kittyCell, width)
	copy(cells, *src)
	return &cells
}

func (c *kittyCell) addMark(r rune) {
	if c.count >= 3 {
		return
	}
	n, ok := slices.BinarySearch(kittyDiacritics[:], r)
	if !ok || (c.count == 2 && n > 255) {
		c.count = 4
		return
	}
	switch c.count {
	case 0:
		c.row = uint16(n)
	case 1:
		c.column = uint16(n)
	case 2:
		c.high = uint8(n)
	}
	c.count++
}

// Missing fields inherit from the preceding placeholder only while every
// explicit field agrees with the expected next position in the same image.
func (c kittyCell) after(left kittyCell) kittyCell {
	if c.underline != left.underline || left.count > 3 {
		return c
	}
	if c.count == 0 {
		c.row = left.row
	}
	if c.row != left.row {
		return c
	}
	if c.count < 2 {
		c.column = left.column + 1
	}
	if c.count < 3 && c.column == left.column+1 {
		c.high = left.high
	}
	return c
}

// KittySpan is one uninterrupted horizontal strip of a virtual placement.
// Column is in the displayed row; X and Y are in the placement's cell grid.
type KittySpan struct {
	Placement           ImagePlacement
	Column, Width, X, Y int
}

// KittySpans derives visible strips from the current text, so moving or
// overwriting cells works even if decoding finishes after the edit.
func (t *Terminal) KittySpans(row Row, yield func(KittySpan)) {
	if row.kitty == nil || t.images == nil {
		return
	}
	var span KittySpan
	var prev kittyCell
	var fg Color
	for x, cell := range row.Cells[:min(len(row.Cells), len(*row.kitty))] {
		if cell.R != KittyPlaceholder {
			if span.Width != 0 {
				yield(span)
				span.Width = 0
			}
			prev = kittyCell{count: 4}
			continue
		}
		c := (*row.kitty)[x]
		if x > 0 && cell.FG == fg {
			c = c.after(prev)
		}
		contiguous := cell.FG == fg && c.underline == prev.underline && c.high == prev.high && c.row == prev.row && c.column == prev.column+1
		prev, fg = c, cell.FG
		if span.Width != 0 {
			if contiguous && c.count <= 3 && int(c.column) < span.Placement.WidthCells {
				span.Width++
				continue
			}
			yield(span)
			span.Width = 0
		}
		if c.count > 3 {
			continue
		}
		id := uint32(fg)&0xffffff | uint32(c.high)<<24
		pid := uint32(c.underline) & 0xffffff
		p := t.virtualPlacement(id, pid)
		if p == nil {
			continue
		}
		cols, rows, ok := t.imageCells(p.WidthCells, p.HeightCells, p.SourceWidth, p.SourceHeight)
		if !ok || int(c.column) >= cols || int(c.row) >= rows {
			continue
		}
		span = KittySpan{Placement: *p, Column: x, Width: 1, X: int(c.column), Y: int(c.row)}
		span.Placement.WidthCells, span.Placement.HeightCells = cols, rows
	}
	if span.Width != 0 {
		yield(span)
	}
}

type kittyKey struct{ image, placement uint32 }

// Index once per change, not once per cell. A missing underline color can
// select any prototype for that image; prefer the last one transmitted.
func (t *Terminal) virtualPlacement(id, pid uint32) *ImagePlacement {
	store := t.images
	if id == 0 {
		return nil
	}
	if store.virtualDirty {
		clear(store.virtual)
		for i, p := range store.placements {
			if !p.Virtual || p.Image == nil {
				continue
			}
			if store.virtual == nil {
				store.virtual = make(map[kittyKey]int)
			}
			store.virtual[kittyKey{p.Image.protocolID, p.ProtocolID}] = i
			store.virtual[kittyKey{p.Image.protocolID, 0}] = i
		}
		store.virtualDirty = false
	}
	if i, ok := store.virtual[kittyKey{id, pid}]; ok {
		return &store.placements[i]
	}
	return nil
}

// Screen-coordinate deletions cannot reach a virtual placement or free
// image data it still needs.
func (store *imageStore) deletePhysical(index int) {
	image := &store.images[index].image
	kept := store.placements[:0]
	virtual := false
	for _, p := range store.placements {
		if p.Image == image {
			if !p.Virtual {
				continue
			}
			virtual = true
		}
		kept = append(kept, p)
	}
	store.retainPlacements(kept)
	if !virtual {
		store.deleteAt(index)
	}
}

// Protocol indices in ascending order, from the Kitty graphics protocol's
// rowcolumn-diacritics.txt (Unicode 6.0). They are not code point offsets.
var kittyDiacritics = [...]rune{
	0x0305, 0x030d, 0x030e, 0x0310, 0x0312, 0x033d, 0x033e, 0x033f, 0x0346, 0x034a,
	0x034b, 0x034c, 0x0350, 0x0351, 0x0352, 0x0357, 0x035b, 0x0363, 0x0364, 0x0365,
	0x0366, 0x0367, 0x0368, 0x0369, 0x036a, 0x036b, 0x036c, 0x036d, 0x036e, 0x036f,
	0x0483, 0x0484, 0x0485, 0x0486, 0x0487, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597,
	0x0598, 0x0599, 0x059c, 0x059d, 0x059e, 0x059f, 0x05a0, 0x05a1, 0x05a8, 0x05a9,
	0x05ab, 0x05ac, 0x05af, 0x05c4, 0x0610, 0x0611, 0x0612, 0x0613, 0x0614, 0x0615,
	0x0616, 0x0617, 0x0657, 0x0658, 0x0659, 0x065a, 0x065b, 0x065d, 0x065e, 0x06d6,
	0x06d7, 0x06d8, 0x06d9, 0x06da, 0x06db, 0x06dc, 0x06df, 0x06e0, 0x06e1, 0x06e2,
	0x06e4, 0x06e7, 0x06e8, 0x06eb, 0x06ec, 0x0730, 0x0732, 0x0733, 0x0735, 0x0736,
	0x073a, 0x073d, 0x073f, 0x0740, 0x0741, 0x0743, 0x0745, 0x0747, 0x0749, 0x074a,
	0x07eb, 0x07ec, 0x07ed, 0x07ee, 0x07ef, 0x07f0, 0x07f1, 0x07f3, 0x0816, 0x0817,
	0x0818, 0x0819, 0x081b, 0x081c, 0x081d, 0x081e, 0x081f, 0x0820, 0x0821, 0x0822,
	0x0823, 0x0825, 0x0826, 0x0827, 0x0829, 0x082a, 0x082b, 0x082c, 0x082d, 0x0951,
	0x0953, 0x0954, 0x0f82, 0x0f83, 0x0f86, 0x0f87, 0x135d, 0x135e, 0x135f, 0x17dd,
	0x193a, 0x1a17, 0x1a75, 0x1a76, 0x1a77, 0x1a78, 0x1a79, 0x1a7a, 0x1a7b, 0x1a7c,
	0x1b6b, 0x1b6d, 0x1b6e, 0x1b6f, 0x1b70, 0x1b71, 0x1b72, 0x1b73, 0x1cd0, 0x1cd1,
	0x1cd2, 0x1cda, 0x1cdb, 0x1ce0, 0x1dc0, 0x1dc1, 0x1dc3, 0x1dc4, 0x1dc5, 0x1dc6,
	0x1dc7, 0x1dc8, 0x1dc9, 0x1dcb, 0x1dcc, 0x1dd1, 0x1dd2, 0x1dd3, 0x1dd4, 0x1dd5,
	0x1dd6, 0x1dd7, 0x1dd8, 0x1dd9, 0x1dda, 0x1ddb, 0x1ddc, 0x1ddd, 0x1dde, 0x1ddf,
	0x1de0, 0x1de1, 0x1de2, 0x1de3, 0x1de4, 0x1de5, 0x1de6, 0x1dfe, 0x20d0, 0x20d1,
	0x20d4, 0x20d5, 0x20d6, 0x20d7, 0x20db, 0x20dc, 0x20e1, 0x20e7, 0x20e9, 0x20f0,
	0x2cef, 0x2cf0, 0x2cf1, 0x2de0, 0x2de1, 0x2de2, 0x2de3, 0x2de4, 0x2de5, 0x2de6,
	0x2de7, 0x2de8, 0x2de9, 0x2dea, 0x2deb, 0x2dec, 0x2ded, 0x2dee, 0x2def, 0x2df0,
	0x2df1, 0x2df2, 0x2df3, 0x2df4, 0x2df5, 0x2df6, 0x2df7, 0x2df8, 0x2df9, 0x2dfa,
	0x2dfb, 0x2dfc, 0x2dfd, 0x2dfe, 0x2dff, 0xa66f, 0xa67c, 0xa67d, 0xa6f0, 0xa6f1,
	0xa8e0, 0xa8e1, 0xa8e2, 0xa8e3, 0xa8e4, 0xa8e5, 0xa8e6, 0xa8e7, 0xa8e8, 0xa8e9,
	0xa8ea, 0xa8eb, 0xa8ec, 0xa8ed, 0xa8ee, 0xa8ef, 0xa8f0, 0xa8f1, 0xaab0, 0xaab2,
	0xaab3, 0xaab7, 0xaab8, 0xaabe, 0xaabf, 0xaac1, 0xfe20, 0xfe21, 0xfe22, 0xfe23,
	0xfe24, 0xfe25, 0xfe26, 0x10a0f, 0x10a38, 0x1d185, 0x1d186, 0x1d187, 0x1d188, 0x1d189,
	0x1d1aa, 0x1d1ab, 0x1d1ac, 0x1d1ad, 0x1d242, 0x1d243, 0x1d244,
}
