package rdp

import (
	"os"
	"testing"
)

// The platform decoder is the part of the H.264 path the graphics handler
// cannot fake: this proves that an access unit from the wire becomes an RGBA
// picture of the stream's size. It is skipped on a machine without a decoder,
// where the session correctly advertises no AVC at all.
func TestH264DecoderDecodesAPicture(t *testing.T) {
	if !h264Supported() {
		t.Skip("no hardware H.264 decoder on this machine")
	}
	stream, err := os.ReadFile("testdata/idr.h264")
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := newH264Decoder()
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	var pix []byte
	var stride, width, height int
	// A decoder that reorders may hold the first unit back; an IDR repeated
	// until a picture comes out keeps the test independent of that policy.
	for attempt := 0; attempt < 3 && pix == nil; attempt++ {
		pix, stride, width, height, err = decoder.Decode(stream)
		if err != nil {
			t.Fatal(err)
		}
	}
	if pix == nil {
		t.Fatal("the decoder produced no picture for an IDR")
	}
	if width != 64 || height != 64 {
		t.Fatalf("picture = %dx%d, want 64x64", width, height)
	}
	if stride < width*4 || len(pix) < stride*height {
		t.Fatalf("picture buffer = %d bytes, stride %d, want at least %d", len(pix), stride, stride*height)
	}
	if pix[3] != 0xFF {
		t.Fatalf("first pixel alpha = %d, want 255", pix[3])
	}
}

// The picture is the platform decoder's own memory, handed out without a copy
// and given back at the next Decode: a long run must keep producing pictures
// instead of starving the decoder of frames.
func TestH264DecoderKeepsDecodingWhileHoldingItsPicture(t *testing.T) {
	if !h264Supported() {
		t.Skip("no hardware H.264 decoder on this machine")
	}
	stream, err := os.ReadFile("testdata/idr.h264")
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := newH264Decoder()
	if err != nil {
		t.Fatal(err)
	}
	pictures := 0
	for range 300 {
		pix, _, _, _, err := decoder.Decode(stream)
		if err != nil {
			t.Fatal(err)
		}
		if pix != nil {
			pictures++
		}
	}
	decoder.Close()
	if pictures < 100 {
		t.Fatalf("only %d pictures out of 300 access units", pictures)
	}
}
