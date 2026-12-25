package math

import (
	"sync"
	"testing"
)

func TestRenderProducesTransparentBitmap(t *testing.T) {
	cases := []string{
		`x^2+y^2=z^2`,
		`\frac{a+b}{2}`,
		`\sqrt{x^2+1}`,
		`\sum_{i=1}^{n} i = \frac{n(n+1)}{2}`,
		`\begin{pmatrix} a & b \\ c & d \end{pmatrix}`,
		`\text{hello world}`,
	}
	for _, expr := range cases {
		bitmap, err := Render(expr, DefaultOptions())
		if err != nil {
			t.Errorf("%q: %v", expr, err)
			continue
		}
		if bitmap.Width <= 0 || bitmap.Height <= 0 || len(bitmap.Pix) != bitmap.Width*bitmap.Height*4 {
			t.Errorf("%q: bad bitmap %dx%d len %d", expr, bitmap.Width, bitmap.Height, len(bitmap.Pix))
		}
		if bitmap.Pix[3] != 0 {
			t.Errorf("%q: corner alpha = %d, want transparent background", expr, bitmap.Pix[3])
		}
	}
}

func TestRenderUsesInkColorAndInlineStyle(t *testing.T) {
	opts := DefaultOptions()
	opts.Color = [4]uint8{255, 0, 0, 255}
	display, err := Render(`a+b`, opts)
	if err != nil {
		t.Fatal(err)
	}
	inline := opts
	inline.Inline = true
	inlined, err := Render(`a+b`, inline)
	if err != nil {
		t.Fatal(err)
	}
	if inlined.Height > display.Height {
		t.Errorf("inline height %d exceeds display height %d", inlined.Height, display.Height)
	}
	foundRed := false
	for index := 0; index+3 < len(display.Pix); index += 4 {
		if display.Pix[index+3] > 200 && display.Pix[index+2] > 200 && display.Pix[index] < 40 {
			foundRed = true
			break
		}
	}
	if !foundRed {
		t.Error("red ink colour not found in the rendered pixels")
	}
}

func TestRenderErrorsDoNotPanic(t *testing.T) {
	for _, expr := range []string{``, `\unknowncommand{x}`, `\frac{a}{`, `\begin{nope}`} {
		if _, err := Render(expr, DefaultOptions()); err == nil {
			t.Errorf("%q: want an error for invalid input", expr)
		}
	}
}

func TestSizeMatchesExpressionShape(t *testing.T) {
	width, height, depth, err := Size(`\frac{a}{b}`, false)
	if err != nil {
		t.Fatal(err)
	}
	if width <= 0 || height <= 0 || depth < 0 {
		t.Fatalf("size = %g x %g depth %g", width, height, depth)
	}
}

func TestGlyphsFillTheirEm(t *testing.T) {
	// A capital at size 40 is about 0.7em tall; the broken canvasr pipeline
	// drew it at 0.35 of that (tiny, thin, with wide gaps between letters).
	bitmap, err := Render("A", Options{FontSize: 40, Padding: 2, Scale: 1, Color: [4]uint8{255, 255, 255, 255}})
	if err != nil {
		t.Fatal(err)
	}
	top, bottom := bitmap.Height, -1
	for y := 0; y < bitmap.Height; y++ {
		for x := 0; x < bitmap.Width; x++ {
			if bitmap.Pix[(y*bitmap.Width+x)*4+3] > 32 {
				if y < top {
					top = y
				}
				if y > bottom {
					bottom = y
				}
			}
		}
	}
	if bottom < top {
		t.Fatal("rendered no ink for A")
	}
	height := bottom - top + 1
	if height < 20 || height > 32 {
		t.Fatalf("glyph height = %d px at em 40, want about 22-28 (0.7em)", height)
	}
}

func TestConcurrentRendersAreSafe(t *testing.T) {
	expressions := []string{`x^2+y^2=z^2`, `\frac{a+b}{2}`, `\sqrt{x^2+1}`, `\sum_{i=1}^{n} i`}
	var group sync.WaitGroup
	for index := 0; index < 16; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			if _, err := Render(expressions[index%len(expressions)], DefaultOptions()); err != nil {
				t.Errorf("concurrent render %d: %v", index, err)
			}
			if _, _, _, err := Size(expressions[index%len(expressions)], false); err != nil {
				t.Errorf("concurrent size %d: %v", index, err)
			}
		}(index)
	}
	group.Wait()
}

func TestOversizedRenderIsRejectedBeforeAllocating(t *testing.T) {
	_, err := Render(`x^2`, Options{FontSize: 4000, Padding: 2000, Scale: 2, Color: [4]uint8{255, 255, 255, 255}})
	if err == nil {
		t.Fatal("oversized formula was rasterised")
	}
}
