package rdp

import (
	"bytes"
	"testing"

	"motty/internal/rdpcore/protocol/pdu"
)

// Uncompressed rows of a bitmap update are bottom-up on the wire
// (MS-RDPBCGR 2.2.9.1.1.3.1.2.2): the first row sent is the bottom row of the
// rectangle. A server sends a 64x64 tile uncompressed when run-length coding
// would not shrink it, which is what a remote desktop shown inside another
// remote desktop looks like to the server.
func TestProcessBitmapRects_UncompressedRowsAreBottomUp(t *testing.T) {
	// Two rows, two pixels each, every row a different color.
	cases := []struct {
		name string
		bpp  uint16
		wire []byte // bottom row first
		want []byte // top-down RGBA rows read back from the picture
	}{
		{
			name: "32bpp",
			bpp:  32,
			// BGRX bottom row (blue, blue), top row (red, red).
			wire: []byte{0xFF, 0, 0, 0, 0xFF, 0, 0, 0, 0, 0, 0xFF, 0, 0, 0, 0xFF, 0},
			want: []byte{0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0xFF},
		},
		{
			name: "24bpp",
			bpp:  24,
			wire: []byte{0xFF, 0, 0, 0xFF, 0, 0, 0, 0, 0xFF, 0, 0, 0xFF},
			want: []byte{0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0xFF},
		},
		{
			name: "16bpp",
			bpp:  16,
			// RGB565 little-endian: blue 0x001F bottom, red 0xF800 top.
			wire: []byte{0x1F, 0x00, 0x1F, 0x00, 0x00, 0xF8, 0x00, 0xF8},
			want: []byte{0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0, 0, 0xFF, 0xFF, 0, 0, 0xFF, 0xFF},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{
				log: discardLogger, logFp: discardLogger, logSec: discardLogger, logPdu: discardLogger,
				done:     make(chan struct{}),
				framebuf: NewFramebuffer(2, 2),
				onBitmap: func(*BitmapUpdate) {},
			}
			c.processBitmapRects([]pdu.BitmapData{{
				DestRight: 1, DestBottom: 1, Width: 2, Height: 2,
				BitsPerPixel: tc.bpp, Data: tc.wire,
			}})
			// The first row of the picture is the top row, red.
			got, w, h := c.FramebufferTopDown()
			if w != 2 || h != 2 {
				t.Fatalf("picture is %dx%d, want 2x2", w, h)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("picture rows (top first) = %X, want %X: the bitmap is upside down", got, tc.want)
			}
		})
	}
}
