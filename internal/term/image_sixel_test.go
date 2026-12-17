package term

import "testing"

// A narrower, taller raster request after a wide buffer used to reset the
// buffer to the request's size while copying every old row into it, panicking
// with slice bounds out of range (#3338).
func TestSixelGrowKeepsExistingExtent(t *testing.T) {
	decoder := sixelDecoder{}
	decoder.initPalette()
	data := "\"1;1;3000;1024#0!2999?~\"1;1;100;1025"
	if !decoder.decode([]byte(data)) {
		t.Fatal("decode rejected a request within the pixel budget")
	}
	if decoder.width < 3000 || decoder.height < 1025 {
		t.Fatalf("buffer = %dx%d, want at least 3000x1025", decoder.width, decoder.height)
	}
	// The pixel painted at the far right of the first band survives the grow.
	offset := (0*decoder.width + 2999) * 4
	if got := decoder.pixels[offset : offset+4]; got[3] != 255 {
		t.Fatalf("pixel at (2999,0) = %v, want opaque", got)
	}
}

func TestSixelGrowRejectsUnionOverBudget(t *testing.T) {
	decoder := sixelDecoder{}
	decoder.initPalette()
	data := "\"1;1;4096;1024\"1;1;1;2048"
	if decoder.decode([]byte(data)) {
		t.Fatal("decode accepted a buffer whose union exceeds the pixel budget")
	}
}
