package workbench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
	mermaid "github.com/zkrebbekx/go-mermaid"
	"github.com/zkrebbekx/go-mermaid/raster"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const (
	// mermaidSchemePrefix marks the image destinations the preview writes in
	// place of a rendered diagram; no Markdown file links to it on purpose.
	mermaidSchemePrefix = "motty-mermaid:"
	// mermaidMaxSource and mermaidMaxPixels bound the work one block can ask
	// for; a larger diagram stays as its source.
	mermaidMaxSource = 32 << 10
	mermaidMaxPixels = 4096 * 4096
	// mermaidCacheLimit is how many rendered diagrams one document keeps.
	mermaidCacheLimit = 64
)

// mermaidBitmaps numbers rendered diagrams so a renderer never mistakes a new
// one for the one it holds.
var mermaidBitmaps atomic.Uint64

// mermaidDiagram is one block's rendering, keyed by its source and theme.
type mermaidDiagram struct {
	pending bool
	failed  bool
	bitmap  gfx.Bitmap
	// scale is the bitmap's pixels per logical pixel: the display scale it was
	// drawn for, so it is sharp on a high-density screen.
	scale float32
}

// mermaidFence is a fenced ```mermaid block of a Markdown source: the bytes
// from its opening fence to the end of its closing fence line, and its code.
type mermaidFence struct {
	start, end int
	code       string
}

// mermaidFences finds the fenced blocks whose info string is "mermaid". A block
// left open runs to the end of the source, as CommonMark has it.
func mermaidFences(source string) []mermaidFence {
	var fences []mermaidFence
	offset := 0
	open := -1
	var marker string
	var body strings.Builder
	for offset < len(source) {
		end := strings.IndexByte(source[offset:], '\n')
		next := len(source)
		if end >= 0 {
			next = offset + end + 1
		}
		line := strings.TrimRight(source[offset:next], "\r\n")
		trimmed := strings.TrimLeft(line, " ")
		indent := len(line) - len(trimmed)
		if open < 0 {
			if indent <= 3 {
				if fence, info, ok := fenceOpen(trimmed); ok {
					if strings.EqualFold(fenceLanguage(info), "mermaid") {
						open, marker = offset, fence
						body.Reset()
					}
				}
			}
		} else if indent <= 3 && strings.HasPrefix(trimmed, marker) && strings.Trim(trimmed, marker[:1]) == "" {
			fences = append(fences, mermaidFence{start: open, end: next, code: body.String()})
			open = -1
		} else {
			body.WriteString(line)
			body.WriteByte('\n')
		}
		offset = next
	}
	if open >= 0 {
		fences = append(fences, mermaidFence{start: open, end: len(source), code: body.String()})
	}
	return fences
}

// fenceOpen reports whether line opens a fenced block, with its fence run and
// info string.
func fenceOpen(line string) (fence, info string, ok bool) {
	if len(line) < 3 || line[0] != '`' && line[0] != '~' {
		return "", "", false
	}
	n := 0
	for n < len(line) && line[n] == line[0] {
		n++
	}
	if n < 3 {
		return "", "", false
	}
	info = strings.TrimSpace(line[n:])
	if line[0] == '`' && strings.ContainsRune(info, '`') {
		return "", "", false
	}
	return line[:n], info, true
}

func fenceLanguage(s string) string {
	if i := strings.IndexAny(s, " \t{"); i >= 0 {
		return s[:i]
	}
	return s
}

// mermaidPreviewSource returns the source the preview lays out: each mermaid
// block that has rendered becomes an image of it, and a block not yet rendered
// starts rendering and shows its code until then. A block that cannot render
// keeps showing its code.
func (d *fileDocument) mermaidPreviewSource(source string) string {
	fences := mermaidFences(source)
	if len(fences) == 0 {
		return source
	}
	dark := themeIsDark(d.owner.Theme())
	m := &d.markdown
	scale := m.pixelScale
	if scale <= 0 {
		scale = d.owner.pixelScale
	}
	scale = mermaidScale(scale)
	if m.diagrams == nil {
		m.diagrams = map[string]*mermaidDiagram{}
	}
	var out strings.Builder
	last := 0
	for _, fence := range fences {
		if strings.TrimSpace(fence.code) == "" || len(fence.code) > mermaidMaxSource {
			continue
		}
		key := mermaidKey(fence.code, dark, scale)
		diagram := m.diagrams[key]
		if diagram == nil {
			if len(m.diagrams) >= mermaidCacheLimit {
				for k, old := range m.diagrams {
					if !old.pending {
						delete(m.diagrams, k)
					}
				}
			}
			diagram = &mermaidDiagram{pending: true}
			m.diagrams[key] = diagram
			d.renderMermaid(key, fence.code, dark, scale)
		}
		if diagram.pending || diagram.failed {
			continue
		}
		out.WriteString(source[last:fence.start])
		out.WriteString("![mermaid](" + mermaidSchemePrefix + key + ")\n")
		last = fence.end
	}
	if last == 0 {
		return source
	}
	out.WriteString(source[last:])
	return out.String()
}

// mermaidImageHook returns the preview's image hook, made once per document so
// a paint does not allocate it.
func (d *fileDocument) mermaidImageHook() func(string) (gfx.Bitmap, bool) {
	if d.markdown.image == nil {
		d.markdown.image = d.mermaidImage
	}
	return d.markdown.image
}

// mermaidImageScaleHook returns the preview's image scale hook, made once per
// document like the image hook.
func (d *fileDocument) mermaidImageScaleHook() func(string) float32 {
	if d.markdown.imageScale == nil {
		d.markdown.imageScale = d.mermaidImageScale
	}
	return d.markdown.imageScale
}

// mermaidImageScale says how many pixels a rendered diagram has per logical
// pixel, so the preview lays a diagram drawn for a 150% screen out at its
// logical size.
func (d *fileDocument) mermaidImageScale(destination string) float32 {
	key, ok := strings.CutPrefix(destination, mermaidSchemePrefix)
	if !ok {
		return 0
	}
	if diagram := d.markdown.diagrams[key]; diagram != nil && !diagram.pending && !diagram.failed {
		return diagram.scale
	}
	return 0
}

// noteMermaidScale records the display scale the preview was painted at. A
// change, as when the window moves to a screen of another density, lays the
// preview out again, which renders the diagrams for the new scale.
func (d *fileDocument) noteMermaidScale(canvas *gfx.Canvas) {
	m := &d.markdown
	scale := canvas.PixelScale()
	if scale <= 0 || scale == m.pixelScale {
		return
	}
	m.pixelScale = scale
	if len(m.diagrams) > 0 {
		d.invalidateWindows()
	}
}

// mermaidScale bounds a display scale to what a diagram is drawn at.
func mermaidScale(scale float32) float32 {
	if scale <= 0 {
		return 1
	}
	return min(max(scale, 1), 4)
}

// mermaidImage answers the preview's image hook for the diagrams this document
// rendered.
func (d *fileDocument) mermaidImage(destination string) (gfx.Bitmap, bool) {
	key, ok := strings.CutPrefix(destination, mermaidSchemePrefix)
	if !ok {
		return gfx.Bitmap{}, false
	}
	diagram := d.markdown.diagrams[key]
	if diagram == nil || diagram.pending || diagram.failed {
		return gfx.Bitmap{}, false
	}
	return diagram.bitmap, true
}

// renderMermaid renders one block off the window thread and hands the result
// back to it, which lays the preview out again.
func (d *fileDocument) renderMermaid(key, code string, dark bool, scale float32) {
	owner := d.owner
	go func() {
		bitmap, err := renderMermaidBitmap(code, dark, scale)
		owner.aiPostWithInvalidator(func(*State) {
			diagram := d.markdown.diagrams[key]
			if diagram == nil {
				return
			}
			diagram.pending = false
			diagram.failed = err != nil
			diagram.bitmap = bitmap
			diagram.scale = scale
			d.markdown.view.Relayout()
			d.invalidateWindows()
		}, nil)
	}()
}

func mermaidKey(code string, dark bool, scale float32) string {
	sum := sha256.Sum256([]byte(code))
	theme := "l"
	if dark {
		theme = "d"
	}
	return theme + strconv.FormatFloat(float64(scale), 'g', 4, 32) + "-" + hex.EncodeToString(sum[:12])
}

// themeIsDark reports whether the theme's page is dark.
func themeIsDark(theme gfx.Theme) bool {
	c := theme.Background
	return 0.2126*c.Red+0.7152*c.Green+0.0722*c.Blue < 0.5
}

// renderMermaidBitmap renders Mermaid source to a premultiplied BGRA bitmap.
// go-mermaid lays the diagram out and draws its shapes; the labels are drawn
// here so that a character its embedded Latin font lacks, Chinese for one,
// comes from a system font.
func renderMermaidBitmap(code string, dark bool, scale float32) (bitmap gfx.Bitmap, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("mermaid: %v", r)
		}
	}()
	options := []mermaid.Option{mermaid.WithTransparentBackground()}
	if dark {
		options = append(options, mermaid.WithTheme(mermaid.Dark))
	}
	svg, err := mermaid.Render(code, options...)
	if err != nil {
		return gfx.Bitmap{}, err
	}
	if m := mermaidRootSizeRe.FindSubmatch(svg); m != nil {
		w, _ := strconv.ParseFloat(string(m[1]), 64)
		h, _ := strconv.ParseFloat(string(m[2]), 64)
		if w*h*float64(scale)*float64(scale) > mermaidMaxPixels {
			return gfx.Bitmap{}, fmt.Errorf("mermaid: %.0fx%.0f at %gx is too large", w, h, scale)
		}
	}
	shapes, err := raster.RasterizeSVG(mermaidTextRe.ReplaceAll(svg, nil), float64(scale))
	if err != nil {
		return gfx.Bitmap{}, err
	}
	decoded, err := png.Decode(bytes.NewReader(shapes))
	if err != nil {
		return gfx.Bitmap{}, err
	}
	bounds := decoded.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 || bounds.Dx() > mermaidMaxPixels/bounds.Dy() {
		return gfx.Bitmap{}, fmt.Errorf("mermaid: %dx%d is too large", bounds.Dx(), bounds.Dy())
	}
	img := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(img, img.Bounds(), decoded, bounds.Min, draw.Src)
	drawMermaidLabels(img, string(svg), float64(scale))
	pix := img.Pix
	for i := 0; i+3 < len(pix); i += 4 {
		pix[i], pix[i+2] = pix[i+2], pix[i]
	}
	return gfx.Bitmap{Pix: pix, Width: img.Rect.Dx(), Height: img.Rect.Dy(), Stride: img.Stride, ID: 1<<59 | mermaidBitmaps.Add(1), Version: 1}, nil
}

var (
	mermaidTextRe  = regexp.MustCompile(`(?s)<text\b[^>]*>.*?</text>`)
	mermaidLabelRe = regexp.MustCompile(`(?s)<text\b([^>]*)>(.*?)</text>`)
	mermaidSpanRe  = regexp.MustCompile(`(?s)<tspan\b([^>]*)>(.*?)</tspan>`)
	mermaidAttrRe  = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
	mermaidGroupRe = regexp.MustCompile(`<g transform="translate\(([0-9.-]+),([0-9.-]+)\)">`)
	mermaidSizeRe  = regexp.MustCompile(`<svg\b[^>]*\bfont-size="([0-9.]+)"`)
	// mermaidRootSizeRe reads the root element's width and height.
	mermaidRootSizeRe = regexp.MustCompile(`<svg\b[^>]*\bwidth="([0-9.]+)"[^>]*\bheight="([0-9.]+)"`)
	mermaidTagRe      = regexp.MustCompile(`<[^>]*>`)
)

// drawMermaidLabels draws the SVG's text elements over the rasterized shapes.
// Text after the content group's translate is moved by it, as go-mermaid's own
// rasterizer does.
func drawMermaidLabels(img *image.RGBA, svg string, scale float64) {
	fonts := mermaidLabelFonts()
	if fonts.latin == nil {
		return
	}
	root := 14.0
	if m := mermaidSizeRe.FindStringSubmatch(svg); m != nil {
		root, _ = strconv.ParseFloat(m[1], 64)
	}
	gx, gy, group := 0.0, 0.0, -1
	if loc := mermaidGroupRe.FindStringSubmatchIndex(svg); loc != nil {
		gx, _ = strconv.ParseFloat(svg[loc[2]:loc[3]], 64)
		gy, _ = strconv.ParseFloat(svg[loc[4]:loc[5]], 64)
		group = loc[0]
	}
	for _, loc := range mermaidLabelRe.FindAllStringSubmatchIndex(svg, -1) {
		if strings.Contains(svg[loc[2]:loc[3]], "rotate(") {
			continue
		}
		ox, oy := 0.0, 0.0
		if group >= 0 && loc[0] > group {
			ox, oy = gx, gy
		}
		attrs := mermaidAttrs(svg[loc[2]:loc[3]])
		inner := svg[loc[4]:loc[5]]
		size := root
		if v, err := strconv.ParseFloat(strings.TrimSuffix(attrs["font-size"], "px"), 64); err == nil && v > 0 {
			size = v
		}
		label := mermaidLabel{fill: mermaidColor(attrs["fill"]), anchor: attrs["text-anchor"], size: size, bold: attrs["font-weight"] == "bold", scale: scale}
		dy := mermaidNumber(attrs["dy"], 0)
		spans := mermaidSpanRe.FindAllStringSubmatch(inner, -1)
		if len(spans) == 0 {
			label.draw(img, fonts, html.UnescapeString(mermaidTagRe.ReplaceAllString(inner, "")),
				mermaidNumber(attrs["x"], 0)+ox, mermaidNumber(attrs["y"], 0)+dy+oy)
			continue
		}
		for _, span := range spans {
			a := mermaidAttrs(span[1])
			x := mermaidNumber(a["x"], mermaidNumber(attrs["x"], 0))
			y := mermaidNumber(a["y"], mermaidNumber(attrs["y"], 0)) + mermaidNumber(a["dy"], 0) + dy
			label.draw(img, fonts, html.UnescapeString(mermaidTagRe.ReplaceAllString(span[2], "")), x+ox, y+oy)
		}
	}
}

type mermaidLabel struct {
	fill   image.Image
	anchor string
	size   float64
	bold   bool
	scale  float64
}

func (l mermaidLabel) draw(img *image.RGBA, fonts mermaidFonts, text string, x, y float64) {
	if strings.TrimSpace(text) == "" {
		return
	}
	face := fonts.face(l.size * l.scale)
	if face == nil {
		return
	}
	defer face.Close()
	x, y = x*l.scale, y*l.scale
	advance := float64(font.MeasureString(face, text)) / 64
	switch l.anchor {
	case "middle":
		x -= advance / 2
	case "end":
		x -= advance
	}
	drawer := &font.Drawer{Dst: img, Src: l.fill, Face: face, Dot: fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}}
	drawer.DrawString(text)
	if l.bold {
		drawer.Dot = fixed.Point26_6{X: fixed.Int26_6((x + 0.6*l.scale) * 64), Y: fixed.Int26_6(y * 64)}
		drawer.DrawString(text)
	}
}

func mermaidAttrs(s string) map[string]string {
	attrs := map[string]string{}
	for _, m := range mermaidAttrRe.FindAllStringSubmatch(s, -1) {
		attrs[m[1]] = m[2]
	}
	return attrs
}

func mermaidNumber(s string, fallback float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSuffix(s, "px"), 64); err == nil {
		return v
	}
	return fallback
}

func mermaidColor(s string) image.Image {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if v, err := strconv.ParseUint(s, 16, 32); err == nil && len(s) == 6 {
		return image.NewUniform(color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff})
	}
	return image.Black
}

// mermaidFonts are the label faces: Go Regular for Latin text and, when one is
// installed, a system CJK font for the characters Go Regular lacks.
type mermaidFonts struct {
	latin, cjk *opentype.Font
}

var mermaidFontsOnce = sync.OnceValue(func() mermaidFonts {
	var fonts mermaidFonts
	fonts.latin, _ = opentype.Parse(goregular.TTF)
	fonts.cjk = loadCJKFont()
	return fonts
})

func mermaidLabelFonts() mermaidFonts { return mermaidFontsOnce() }

func (f mermaidFonts) face(size float64) font.Face {
	latin, err := opentype.NewFace(f.latin, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil
	}
	if f.cjk == nil {
		return latin
	}
	cjk, err := opentype.NewFace(f.cjk, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return latin
	}
	return &fallbackFace{Face: latin, primary: f.latin, fallback: cjk}
}

// fallbackFace draws a rune with the fallback face when the primary font has
// no glyph for it.
type fallbackFace struct {
	font.Face
	primary  *opentype.Font
	fallback font.Face
	buf      sfnt.Buffer
}

func (f *fallbackFace) pick(r rune) font.Face {
	if index, err := f.primary.GlyphIndex(&f.buf, r); err == nil && index == 0 {
		return f.fallback
	}
	return f.Face
}

func (f *fallbackFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	return f.pick(r).Glyph(dot, r)
}

func (f *fallbackFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	return f.pick(r).GlyphBounds(r)
}

func (f *fallbackFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) { return f.pick(r).GlyphAdvance(r) }

func (f *fallbackFace) Kern(a, b rune) fixed.Int26_6 { return 0 }

func (f *fallbackFace) Close() error {
	f.fallback.Close()
	return f.Face.Close()
}

// cjkFontPaths lists system fonts that cover Chinese, most preferred first.
func cjkFontPaths() []string {
	switch runtime.GOOS {
	case "windows":
		dir := filepath.Join(os.Getenv("WINDIR"), "Fonts")
		if os.Getenv("WINDIR") == "" {
			dir = `C:\Windows\Fonts`
		}
		return []string{filepath.Join(dir, "msyh.ttc"), filepath.Join(dir, "msyh.ttf"), filepath.Join(dir, "simhei.ttf"), filepath.Join(dir, "simsun.ttc")}
	case "darwin":
		return []string{"/System/Library/Fonts/PingFang.ttc", "/System/Library/Fonts/STHeiti Light.ttc", "/System/Library/Fonts/Hiragino Sans GB.ttc", "/Library/Fonts/Arial Unicode.ttf"}
	default:
		return []string{
			"/usr/share/fonts/truetype/droid/DroidSansFallbackFull.ttf",
			"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
			"/usr/share/fonts/wqy-microhei/wqy-microhei.ttc",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
		}
	}
}

// loadCJKFont returns the first listed system font that has a glyph for 中.
func loadCJKFont() *opentype.Font {
	var buf sfnt.Buffer
	for _, path := range cjkFontPaths() {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var candidates []*opentype.Font
		if collection, err := opentype.ParseCollection(data); err == nil {
			for i := 0; i < collection.NumFonts(); i++ {
				if f, err := collection.Font(i); err == nil {
					candidates = append(candidates, f)
				}
			}
		} else if f, err := opentype.Parse(data); err == nil {
			candidates = append(candidates, f)
		}
		for _, f := range candidates {
			if index, err := f.GlyphIndex(&buf, '中'); err == nil && index != 0 {
				return f
			}
		}
	}
	return nil
}
