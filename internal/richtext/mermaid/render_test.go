package mermaid

import "testing"

func TestRenderProducesTransparentBitmap(t *testing.T) {
	cases := []string{
		"graph TD\n A-->B",
		"sequenceDiagram\n A->>B: hi",
		"pie\n \"a\": 1",
		"mindmap\n root\n  a\n  b",
	}
	for _, source := range cases {
		bitmap, err := Render(source, Options{Scale: 1, Theme: ThemeDark})
		if err != nil {
			t.Errorf("%q: %v", source, err)
			continue
		}
		if bitmap.Width <= 0 || bitmap.Height <= 0 || len(bitmap.Pix) != bitmap.Width*bitmap.Height*4 {
			t.Errorf("%q: bad bitmap %dx%d", source, bitmap.Width, bitmap.Height)
		}
		if bitmap.Pix[3] != 0 {
			t.Errorf("%q: corner alpha = %d, want transparent background", source, bitmap.Pix[3])
		}
	}
}

func TestRenderErrorsDoNotPanic(t *testing.T) {
	for _, source := range []string{"", "unknownDiagram\n x", "graph TD\n A--->"} {
		bitmap, err := Render(source, Options{Scale: 1})
		if err == nil {
			t.Errorf("%q: want an error", source)
			continue
		}
		if bitmap.Width != 0 {
			t.Errorf("%q: failed render kept a bitmap", source)
		}
	}
}
