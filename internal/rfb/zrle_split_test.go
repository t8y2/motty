package rfb

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"testing"
)

// chunkReader hands the stream over at most n bytes at a time, as an inflater does
// when its input arrives in pieces.
type chunkReader struct {
	r io.Reader
	n int
}

func (c chunkReader) Read(p []byte) (int, error) {
	return c.r.Read(p[:min(len(p), c.n)])
}

// zrleTiles is one 64x64 tile of every ZRLE kind, back to back, in the given format:
// the raw tile is larger than the reader's buffer and its pixels do not divide it,
// and the palette and run tiles carry long runs.
func zrleTiles(format PixelFormat) []byte {
	size := format.compressedSize()
	pixel := func(n int) []byte {
		out := make([]byte, size)
		for i := range out {
			out[i] = byte(n*7 + i*13 + 1)
		}
		return out
	}
	var tiles []byte
	tiles = append(tiles, 0) // raw
	for n := range 64 * 64 {
		tiles = append(tiles, pixel(n)...)
	}
	tiles = append(tiles, 1) // solid
	tiles = append(tiles, pixel(200)...)
	tiles = append(tiles, 2) // packed palette of two, 1 bit per pixel
	tiles = append(tiles, pixel(3)...)
	tiles = append(tiles, pixel(4)...)
	for row := range 64 {
		tiles = append(tiles, bytes.Repeat([]byte{byte(0xa5 ^ row)}, 8)...)
	}
	tiles = append(tiles, 128) // plain RLE: one run of 4096
	tiles = append(tiles, pixel(9)...)
	tiles = append(tiles, bytes.Repeat([]byte{255}, 16)...)
	tiles = append(tiles, 15)
	tiles = append(tiles, 130) // palette RLE: runs of 2000 and 2096
	tiles = append(tiles, pixel(5)...)
	tiles = append(tiles, pixel(6)...)
	tiles = append(tiles, 0x80)
	tiles = append(tiles, bytes.Repeat([]byte{255}, 7)...)
	tiles = append(tiles, 214)
	tiles = append(tiles, 0x81)
	tiles = append(tiles, bytes.Repeat([]byte{255}, 8)...)
	tiles = append(tiles, 55)
	return tiles
}

func decodeZRLETiles(t *testing.T, format PixelFormat, source io.Reader) [][]byte {
	t.Helper()
	var state zrleState
	reader := zrleReader{r: source, format: format}
	var decoded [][]byte
	for range 5 {
		if err := state.tileDecode(&reader, 64, 64); err != nil {
			t.Fatalf("tile %d: %v", len(decoded), err)
		}
		decoded = append(decoded, bytes.Clone(state.tile[:64*64*4]))
	}
	return decoded
}

// However the inflated stream is cut into reads, every tile decodes to what it does
// when the stream arrives whole: a pixel, a palette entry or a run length that
// straddles the reader's buffer must not change the picture.
func TestZRLETilesDecodeTheSameWhenTheStreamArrivesInPieces(t *testing.T) {
	for _, format := range []PixelFormat{Pixel32, Pixel16, Pixel8} {
		tiles := zrleTiles(format)
		want := decodeZRLETiles(t, format, bytes.NewReader(tiles))
		for _, n := range []int{1, 2, 3, 5, 4093, 4095, 4097} {
			got := decodeZRLETiles(t, format, chunkReader{bytes.NewReader(tiles), n})
			for i := range want {
				if !bytes.Equal(got[i], want[i]) {
					t.Errorf("format %v, %d-byte reads: tile %d differs from the whole-stream decode", format, n, i)
				}
			}
		}
	}
}

type zrleTestSink struct{ Sink }

func (zrleTestSink) Update(int, int, int, int, []byte, int) {}

// A 39x35 raw tile decompresses to 1 + 39*35*3 = 4096 bytes. After eight such
// rectangles (32 KiB, flate's window size), flate can return the last byte
// before reading the rectangle's trailing Z_SYNC_FLUSH marker. Skipping those
// bytes off the wire without feeding them through the inflater corrupts every
// subsequent rectangle on the shared zlib stream.
func TestZRLEDrainsTrailingSyncFlush(t *testing.T) {
	sink := zrleTestSink{}
	for _, level := range []int{zlib.NoCompression, zlib.BestSpeed, zlib.DefaultCompression, zlib.BestCompression} {
		var buf bytes.Buffer
		zw, err := zlib.NewWriterLevel(&buf, level)
		if err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		const rects = 20
		for i := range rects {
			buf.Reset()
			raw := make([]byte, 1+39*35*3)
			raw[0] = 0
			for j := 1; j < len(raw); j++ {
				raw[j] = byte((i*31 + j*7) & 0xff)
			}
			if _, err := zw.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := zw.Flush(); err != nil {
				t.Fatal(err)
			}
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(buf.Len()))
			wire.Write(lenBuf[:])
			wire.Write(buf.Bytes())
		}
		client := &Client{r: bufio.NewReader(&wire), format: Pixel32}
		for i := range rects {
			if err := client.decodeZRLE(sink, 0, 0, 39, 35); err != nil {
				t.Fatalf("level %d rect %d: %v (remaining=%d)", level, i, err, client.zrle.source.remaining)
			}
			if client.zrle.source.remaining != 0 {
				t.Fatalf("level %d rect %d: %d compressed bytes left unconsumed", level, i, client.zrle.source.remaining)
			}
		}
	}
}
