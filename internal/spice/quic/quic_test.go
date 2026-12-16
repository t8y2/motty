package quic

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"
)

func TestDecodeUpstreamSample(t *testing.T) {
	data, err := os.ReadFile("testdata/test1.quic")
	if err != nil {
		t.Fatal(err)
	}
	img, err := Decode(data)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	f, err := os.Open("testdata/test1.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := want.Bounds()
	if img.Width != b.Dx() || img.Height != b.Dy() {
		t.Fatalf("size = %dx%d, want %dx%d", img.Width, img.Height, b.Dx(), b.Dy())
	}
	for y := 0; y < img.Height; y++ {
		for x := 0; x < img.Width; x++ {
			cr, cg, cb, _ := want.At(b.Min.X+x, b.Min.Y+y).RGBA()
			o := (y*img.Width + x) * 4
			if img.Pix[o] != byte(cb>>8) || img.Pix[o+1] != byte(cg>>8) || img.Pix[o+2] != byte(cr>>8) {
				t.Fatalf("pixel %d,%d = %v, want rgb(%d,%d,%d)", x, y, img.Pix[o:o+4], cr>>8, cg>>8, cb>>8)
			}
		}
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	cases := [][]byte{
		nil,
		[]byte("QUIC"),
		append([]byte("QUIC"), make([]byte, 32)...),
	}
	for _, c := range cases {
		if _, err := Decode(c); err == nil {
			t.Fatalf("Decode(%d bytes) succeeded, want error", len(c))
		}
	}
	// Truncated real stream must not panic.
	data, err := os.ReadFile("testdata/test1.quic")
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < len(data); n++ {
		_, _ = Decode(data[:n])
	}
}

func FuzzDecode(f *testing.F) {
	data, err := os.ReadFile("testdata/test1.quic")
	if err == nil {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		img, err := Decode(data)
		if err != nil {
			return
		}
		if len(img.Pix) != img.Width*img.Height*4 {
			t.Fatalf("bad output size")
		}
		if !bytes.Equal(img.Pix[:4], img.Pix[:4]) {
			t.Fatal("unreachable")
		}
	})
}

var _ = image.Rect

func TestDecodeAllTypes(t *testing.T) {
	cases := []struct {
		file     string
		w, h     int
		hasAlpha bool
	}{
		{"test2.quic", 87, 17, false}, // RGB16
		{"test3.quic", 87, 29, false}, // GRAY
		{"test4.quic", 94, 82, true},  // RGBA
	}
	for _, c := range cases {
		data, err := os.ReadFile("testdata/" + c.file)
		if err != nil {
			t.Fatal(err)
		}
		img, err := Decode(data)
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if img.Width != c.w || img.Height != c.h || img.HasAlpha != c.hasAlpha {
			t.Fatalf("%s: got %dx%d alpha=%v", c.file, img.Width, img.Height, img.HasAlpha)
		}
		seenAlpha := false
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] != 0xff && img.Pix[i] != 0 {
				seenAlpha = true
			}
		}
		if c.hasAlpha && !seenAlpha {
			t.Fatalf("%s: alpha channel looks unset", c.file)
		}
	}
}
