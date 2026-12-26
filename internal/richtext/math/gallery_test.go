package math

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/richtext/mermaid"
)

// TestRenderGallery is a manual inspection aid: set MOTTY_RENDER_GALLERY to a
// directory and it writes the rendered LaTeX and Mermaid bitmaps there,
// composited on a dark terminal background, for visual review.
func TestRenderGallery(t *testing.T) {
	dir := os.Getenv("MOTTY_RENDER_GALLERY")
	if dir == "" {
		t.Skip("set MOTTY_RENDER_GALLERY=<directory> to write inspection images")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	formula := `x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}`
	mathCases := []struct {
		name string
		opts Options
	}{
		{"latex_display", Options{FontSize: 16 * 1.75, Padding: 16 * 0.2, Scale: 2, Color: [4]uint8{235, 235, 235, 255}}},
		{"latex_inline", Options{FontSize: 16 * 1.1, Padding: 16 * 0.08, Scale: 2, Inline: true, Color: [4]uint8{235, 235, 235, 255}}},
	}
	for _, c := range mathCases {
		bitmap, err := Render(formula, c.opts)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		writeGalleryPNG(t, filepath.Join(dir, c.name+".png"), bitmap.Pix, bitmap.Width, bitmap.Height)
		writeGalleryPreview(t, filepath.Join(dir, c.name+"_preview.png"), bitmap.Pix, bitmap.Width, bitmap.Height, [3]uint8{0x1e, 0x21, 0x27})
		t.Logf("%s: %dx%d", c.name, bitmap.Width, bitmap.Height)
	}
	mermaidCases := map[string]string{
		"mermaid_dark_en":  "flowchart TD\n  A[Start] --> B{OK?}\n  B -->|yes| C[Done]\n  B -->|no| D[Stop]",
		"mermaid_dark_zh":  "flowchart TD\n  A[开始] --> B{判断}\n  B -->|是| C[继续]\n  B -->|否| D[结束]",
		"mermaid_light_zh": "graph LR\n  X[解析]-->Y[渲染]-->Z[显示]",
	}
	for name, source := range mermaidCases {
		theme := mermaid.ThemeDark
		background := [3]uint8{0x1e, 0x21, 0x27}
		if name == "mermaid_light_zh" {
			theme = mermaid.ThemeDefault
			background = [3]uint8{0xfa, 0xfa, 0xfa}
		}
		bitmap, err := mermaid.Render(source, mermaid.Options{Scale: 2, Theme: theme})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		writeGalleryPNG(t, filepath.Join(dir, name+".png"), bitmap.Pix, bitmap.Width, bitmap.Height)
		writeGalleryPreview(t, filepath.Join(dir, name+"_preview.png"), bitmap.Pix, bitmap.Width, bitmap.Height, background)
		t.Logf("%s: %dx%d", name, bitmap.Width, bitmap.Height)
	}
}

func writeGalleryPNG(t *testing.T, path string, pix []byte, width, height int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			offset := (y*width + x) * 4
			b, g, r, a := pix[offset], pix[offset+1], pix[offset+2], pix[offset+3]
			// Save the straight-alpha image (un-premultiplied) so viewers
			// composite it over their own background.
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(int(r) * 255 / int(a)), uint8(int(g) * 255 / int(a)), uint8(int(b) * 255 / int(a)), a})
			}
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}

// writeGalleryPreview composites the premultiplied bitmap over background, as
// the terminal shows it, so light ink is visible in any image viewer.
func writeGalleryPreview(t *testing.T, path string, pix []byte, width, height int, background [3]uint8) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			offset := (y*width + x) * 4
			b, g, r, a := pix[offset], pix[offset+1], pix[offset+2], pix[offset+3]
			alpha := int(a)
			img.SetNRGBA(x, y, color.NRGBA{
				uint8(int(r) + int(background[0])*(255-alpha)/255),
				uint8(int(g) + int(background[1])*(255-alpha)/255),
				uint8(int(b) + int(background[2])*(255-alpha)/255),
				255,
			})
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}
