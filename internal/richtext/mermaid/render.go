// Package mermaid renders Mermaid diagrams to transparent bitmaps with the
// pure-Go go-mermaid renderer.
package mermaid

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"

	"motty/internal/richtext"

	gmermaid "github.com/zkrebbekx/go-mermaid"
	"github.com/zkrebbekx/go-mermaid/raster"
)

// Theme selects the diagram palette that reads on the terminal background.
type Theme uint8

const (
	// ThemeDefault is mermaid's light palette, for a light terminal.
	ThemeDefault Theme = iota
	// ThemeDark is the dark palette, for a dark terminal.
	ThemeDark
)

// Options configure one rendering.
type Options struct {
	// Scale multiplies the diagram's intrinsic pixel size.
	Scale float64
	// Theme picks the palette matching the terminal background.
	Theme Theme
}

// Render compiles one Mermaid diagram into a transparent bitmap. Unknown
// diagram kinds and syntax errors return an error so the caller falls back to
// the source text.
func Render(source string, opts Options) (bitmap richtext.Bitmap, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("mermaid: render failed: %v", recovered)
			bitmap = richtext.Bitmap{}
		}
	}()
	if len(source) == 0 {
		return richtext.Bitmap{}, errors.New("mermaid: empty diagram")
	}
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	options := []gmermaid.Option{gmermaid.WithTransparentBackground()}
	switch opts.Theme {
	case ThemeDark:
		options = append(options, gmermaid.WithTheme(gmermaid.Dark))
	default:
		options = append(options, gmermaid.WithTheme(gmermaid.Default))
	}
	svg, err := gmermaid.Render(source, options...)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("mermaid: render: %w", err)
	}
	// Rasterize the paths and shapes with the labels removed, then draw the
	// labels here with a CJK-capable fallback font.
	textless := stripSVGText(string(svg))
	data, err := raster.RasterizeSVG([]byte(textless), scale)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("mermaid: render: %w", err)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("mermaid: decode: %w", err)
	}
	canvas := image.NewRGBA(decoded.Bounds())
	draw.Draw(canvas, canvas.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
	drawDiagramText(canvas, string(svg), scale, diagramRootFontSize(string(svg)))
	var out bytes.Buffer
	if err := png.Encode(&out, canvas); err != nil {
		return richtext.Bitmap{}, fmt.Errorf("mermaid: encode: %w", err)
	}
	final, err := png.Decode(bytes.NewReader(out.Bytes()))
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("mermaid: decode: %w", err)
	}
	return richtext.BitmapFromImage(final)
}
