package rdp

import (
	"image"
	"os"
	"slices"
	"testing"

	"motty/internal/rdpcore/protocol/egfx"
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
	// A remote desktop sends few access units while the screen is idle, so a
	// decoder that holds pictures back leaves the last ones unseen: the first
	// unit must already come out.
	pix, stride, width, height, err := decoder.Decode(stream)
	if err != nil {
		t.Fatal(err)
	}
	if pix == nil {
		t.Fatal("the decoder produced no picture for the first access unit")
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

// The GPU decoder is the shared-texture path: an access unit must become a
// texture update with the drawn rectangle, and the surface must be readable
// back through the compositing API.
func TestH264TextureDecoderProducesSharedTexture(t *testing.T) {
	if !gpuH264Supported() {
		t.Skip("no GPU H.264 stream decoder on this machine")
	}
	stream, err := os.ReadFile("testdata/idr.h264")
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := newH264TextureDecoder(64, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	texture, updated, ok, err := decoder.Decode(stream, 0, 0, 64, 64, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("the decoder produced no picture for the first access unit")
	}
	if texture.ID == 0 || texture.Handle == 0 || texture.Width != 64 || texture.Height != 64 || texture.Version == 0 {
		t.Fatalf("texture = %+v, want a 64x64 shared texture", texture)
	}
	if len(updated) != 1 || updated[0] != image.Rect(0, 0, 64, 64) {
		t.Fatalf("updated rectangle = %v, want (0,0)-(64,64)", updated)
	}
	reader, ok := decoder.(egfx.H264TextureReader)
	if !ok {
		t.Fatal("the texture decoder does not support pixel readback")
	}
	pixels := make([]byte, 64*64*4)
	if err := reader.ReadPixels(pixels, 0, 0, 64, 64); err != nil {
		t.Fatalf("ReadPixels: %v", err)
	}
	if pixels[3] != 0xFF {
		t.Fatalf("picture alpha = %d, want 255", pixels[3])
	}

	// Exercise the actual adapter as well as the protocol's decoder fixture.
	mask := []egfx.H264Region{{Right: 8, Bottom: 64}, {Left: 56, Right: 64, Bottom: 64}}
	_, updated, ok, err = decoder.Decode(stream, 0, 0, 64, 64, mask)
	if err != nil || !ok || !slices.Equal(updated, []image.Rectangle{image.Rect(0, 0, 8, 64), image.Rect(56, 0, 64, 64)}) {
		t.Fatalf("masked picture: regions %v, ok %v, err %v", updated, ok, err)
	}
}
