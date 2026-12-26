// Package math renders LaTeX math expressions to transparent bitmaps with the
// pure-Go KaTeX-compatible go-tex engine.
package math

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"sync"

	"motty/internal/richtext"

	"github.com/luo-studio/go-tex/tex/layout"
	"github.com/luo-studio/go-tex/tex/mathstyle"
	"github.com/luo-studio/go-tex/tex/parser"
)

// Options configure one rendering.
type Options struct {
	// FontSize is the em size in output units (pixels at scale 1).
	FontSize float64
	// Padding is blank margin around the formula, in the same units.
	Padding float64
	// Scale multiplies the output resolution.
	Scale float64
	// Inline selects the compact text style instead of display style.
	Inline bool
	// Color is the ink, RGBA. The background is always transparent.
	Color [4]uint8
}

// DefaultOptions are sized for a standard terminal cell: the ink colour is the
// caller's and must be set.
func DefaultOptions() Options {
	return Options{FontSize: 28, Padding: 2, Scale: 2, Color: [4]uint8{255, 255, 255, 255}}
}

// renderMu serialises go-tex calls. Its symbol table builds a package-level
// index lazily and without locking, so two formulas rendering at once crash the
// process with "concurrent map writes". A formula takes a few milliseconds, so
// serialising is cheaper than any workaround.
var renderMu sync.Mutex

// Render compiles one LaTeX math expression into a transparent bitmap. A
// malformed or unsupported expression returns an error; it never panics and
// never leaves a partially drawn image.
func Render(expr string, opts Options) (bitmap richtext.Bitmap, err error) {
	renderMu.Lock()
	defer renderMu.Unlock()
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("math: render failed: %v", recovered)
			bitmap = richtext.Bitmap{}
		}
	}()
	if len(expr) == 0 {
		return richtext.Bitmap{}, errors.New("math: empty expression")
	}
	nodes, err := parser.Parse(expr)
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("math: parse: %w", err)
	}
	layoutOptions := layout.DefaultOptions()
	if opts.Inline {
		layoutOptions.Style = mathstyle.Text
	}
	layoutOptions.Color = layout.Color{R: opts.Color[0], G: opts.Color[1], B: opts.Color[2], A: opts.Color[3]}
	box := layout.Layout(nodes, layoutOptions)
	list := layout.ToDisplayList(box)
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	fontSize := opts.FontSize
	if fontSize <= 0 {
		fontSize = DefaultOptions().FontSize
	}
	data, err := renderDisplayList(list, Options{FontSize: fontSize, Padding: opts.Padding, Scale: scale})
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("math: render: %w", err)
	}
	source, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return richtext.Bitmap{}, fmt.Errorf("math: decode: %w", err)
	}
	return richtext.BitmapFromImage(source)
}

// Size returns the formula's width and height in em units, and its depth below
// the baseline, without rasterising.
func Size(expr string, inline bool) (width, height, depth float64, err error) {
	renderMu.Lock()
	defer renderMu.Unlock()
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("math: layout failed: %v", recovered)
		}
	}()
	nodes, err := parser.Parse(expr)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("math: parse: %w", err)
	}
	options := layout.DefaultOptions()
	if inline {
		options.Style = mathstyle.Text
	}
	list := layout.ToDisplayList(layout.Layout(nodes, options))
	return list.Width, list.Height, list.Depth, nil
}
