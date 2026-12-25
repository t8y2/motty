package math

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	stdmath "math"
	"sync"

	"motty/internal/richtext"

	"github.com/luo-studio/go-tex/tex/fonts"
	"github.com/luo-studio/go-tex/tex/layout"
	"github.com/luo-studio/go-tex/tex/path"
	"github.com/tdewolff/canvas"
	"github.com/tdewolff/canvas/renderers/rasterizer"
)

// The go-tex canvasr renderer sized its glyph faces in points while placing
// them in user units (millimetres on the canvas at one dot per unit), which
// drew every glyph at 35.3% of its scripted size: formula symbols came out
// tiny and thin with wild gaps. This renderer repeats the same DisplayList
// walk but converts the face size from points so the glyph fills its em.
const pointsPerMillimetre = 72.0 / 25.4

var (
	mathFontsMu sync.Mutex
	mathFonts   = map[string]*canvas.FontFamily{}
)

func mathFontFamily(fontID string) (*canvas.FontFamily, error) {
	mathFontsMu.Lock()
	defer mathFontsMu.Unlock()
	if family, ok := mathFonts[fontID]; ok {
		return family, nil
	}
	data, err := fonts.TTF(fontID)
	if err != nil {
		return nil, err
	}
	family := canvas.NewFontFamily(fontID)
	if err := family.LoadFont(data, 0, canvas.FontRegular); err != nil {
		return nil, fmt.Errorf("math: load %s: %w", fontID, err)
	}
	mathFonts[fontID] = family
	return family, nil
}

// renderDisplayList rasterises a DisplayList to PNG bytes at opts.Scale,
// sizing each glyph to its em in the same user units the layout uses.
func renderDisplayList(list layout.DisplayList, opts Options) ([]byte, error) {
	padding := opts.Padding
	em := opts.FontSize
	totalWidth := list.Width*em + 2*padding
	totalHeight := (list.Height+list.Depth)*em + 2*padding
	if totalWidth < 1 {
		totalWidth = 1
	}
	if totalHeight < 1 {
		totalHeight = 1
	}
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	pixelWidth, pixelHeight := stdmath.Ceil(totalWidth*scale)+2, stdmath.Ceil(totalHeight*scale)+2
	if pixelWidth > float64(richtext.MaxBitmapPixels)/pixelHeight {
		return nil, fmt.Errorf("math: rendered image %dx%d exceeds the pixel limit", int(pixelWidth), int(pixelHeight))
	}
	c := canvas.New(totalWidth, totalHeight)
	ctx := canvas.NewContext(c)
	ctx.SetCoordSystem(canvas.CartesianIV)
	for _, item := range list.Items {
		switch value := item.(type) {
		case layout.GlyphPath:
			renderGlyph(ctx, value, em, padding)
		case layout.Rect:
			renderRect(ctx, value, em, padding)
		case layout.Line:
			renderLine(ctx, value, em, padding)
		case layout.PathItem:
			renderPathItem(ctx, value, em, padding)
		}
	}
	image := rasterizer.Draw(c, canvas.DPMM(scale), canvas.DefaultColorSpace)
	var buf bytes.Buffer
	if err := png.Encode(&buf, image); err != nil {
		return nil, fmt.Errorf("math: encode png: %w", err)
	}
	return buf.Bytes(), nil
}

func mathColor(value layout.Color) color.RGBA {
	return color.RGBA{R: value.R, G: value.G, B: value.B, A: value.A}
}

func renderGlyph(ctx *canvas.Context, glyph layout.GlyphPath, em, padding float64) {
	family, err := mathFontFamily(glyph.Font)
	if err != nil {
		// Unknown font (e.g. a CJK fallback) cannot be drawn; skipping keeps
		// the rest of the formula intact instead of failing the whole render.
		return
	}
	size := em * glyph.Scale
	// Face expects points and stores millimetres; user units are millimetres
	// at one dot per unit, so request size points that equal size units.
	face := family.Face(size*pointsPerMillimetre, mathColor(glyph.Color))
	x := glyph.X*em + padding
	y := glyph.Y*em + padding
	line := canvas.NewTextLine(face, string(glyph.CharCode), canvas.Left)
	ctx.DrawText(x, y, line)
}

func renderRect(ctx *canvas.Context, rect layout.Rect, em, padding float64) {
	if rect.Width <= 0 || rect.Height <= 0 {
		return
	}
	ctx.SetFillColor(mathColor(rect.Color))
	ctx.SetStrokeColor(canvas.Transparent)
	ctx.DrawPath(rect.X*em+padding, rect.Y*em+padding, canvas.Rectangle(rect.Width*em, rect.Height*em))
}

func renderLine(ctx *canvas.Context, line layout.Line, em, padding float64) {
	thickness := line.Thickness * em
	if thickness < 1e-6 {
		thickness = 1e-6
	}
	width := line.Width * em
	x0 := line.X*em + padding
	center := line.Y*em + padding
	if line.Dashed {
		ctx.SetStrokeColor(mathColor(line.Color))
		ctx.SetStrokeWidth(thickness)
		ctx.SetDashes(0, thickness*3, thickness*3)
		ctx.MoveTo(x0, center)
		ctx.LineTo(x0+width, center)
		ctx.Stroke()
		ctx.SetDashes(0)
		return
	}
	ctx.SetFillColor(mathColor(line.Color))
	ctx.SetStrokeColor(canvas.Transparent)
	ctx.DrawPath(x0, center-thickness/2, canvas.Rectangle(width, thickness))
}

func renderPathItem(ctx *canvas.Context, item layout.PathItem, em, padding float64) {
	x0 := item.X*em + padding
	y0 := item.Y*em + padding
	built := buildMathPath(item.Commands, em)
	color := mathColor(item.Color)
	if item.Fill {
		ctx.SetFillColor(color)
		ctx.SetStrokeColor(canvas.Transparent)
		ctx.DrawPath(x0, y0, built)
		return
	}
	ctx.SetFillColor(canvas.Transparent)
	ctx.SetStrokeColor(color)
	ctx.SetStrokeWidth(1.5)
	ctx.SetStrokeCapper(canvas.RoundCap)
	ctx.SetStrokeJoiner(canvas.RoundJoin)
	ctx.DrawPath(x0, y0, built)
}

func buildMathPath(commands []path.Command, em float64) *canvas.Path {
	p := &canvas.Path{}
	for _, command := range commands {
		switch command.Kind {
		case path.KindMoveTo:
			p.MoveTo(command.X*em, command.Y*em)
		case path.KindLineTo:
			p.LineTo(command.X*em, command.Y*em)
		case path.KindCubicTo:
			p.CubeTo(command.X1*em, command.Y1*em, command.X2*em, command.Y2*em, command.X*em, command.Y*em)
		case path.KindQuadTo:
			p.QuadTo(command.X1*em, command.Y1*em, command.X*em, command.Y*em)
		case path.KindClose:
			p.Close()
		}
	}
	return p
}
