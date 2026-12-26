package mermaid

// SVG text overlay for the diagrams. The go-mermaid raster package always
// draws labels with its embedded Arimo font, which has no CJK glyphs, so
// Chinese labels came out as tofu boxes. This file takes the same SVG and
// draws its <text> elements itself, falling back to a system CJK font for
// runes Arimo cannot represent. The SVG parsing and rotated-text placement
// follow go-mermaid's raster/text.go (MIT, Copyright (c) 2026 Zac Krebbekx);
// the label is still the same geometry, only the glyph source differs.

import (
	_ "embed"
	"encoding/hex"
	"fmt"
	xhtml "html"
	"image"
	"image/color"
	"math"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/math/fixed"
)

var (
	diagramTextRe     = regexp.MustCompile(`(?s)<text\b[^>]*>.*?</text>`)
	diagramTspanRe    = regexp.MustCompile(`(?s)<tspan\b([^>]*)>(.*?)</tspan>`)
	diagramAttrRe     = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
	diagramGroupRe    = regexp.MustCompile(`<g transform="translate\(([0-9.-]+),([0-9.-]+)\)">`)
	diagramRotateRe   = regexp.MustCompile(`rotate\(\s*(-?[0-9.]+)(?:[ ,]+(-?[0-9.]+)[ ,]+(-?[0-9.]+))?\s*\)`)
	diagramRootSizeRe = regexp.MustCompile(`<svg\b[^>]*\bfont-size="([0-9.]+)"`)
	diagramTextOpenRe = regexp.MustCompile(`(?s)<text\b([^>]*)>(.*?)</text>`)
)

//go:embed fonts/Arimo-Regular.ttf
var arimoRegular []byte

//go:embed fonts/Arimo-Bold.ttf
var arimoBold []byte

type diagramFont struct {
	font   *opentype.Font
	buffer sfnt.Buffer
}

func (f *diagramFont) hasGlyph(r rune) bool {
	if f == nil || f.font == nil {
		return false
	}
	index, err := f.font.GlyphIndex(&f.buffer, r)
	return err == nil && index != 0
}

type diagramFaces struct {
	regular  diagramFont
	bold     diagramFont
	fallback diagramFont
}

var (
	diagramFacesOnce sync.Once
	diagramFacesData diagramFaces
)

func loadDiagramFaces() diagramFaces {
	diagramFacesOnce.Do(func() {
		if parsed, err := opentype.Parse(arimoRegular); err == nil {
			diagramFacesData.regular.font = parsed
		}
		if parsed, err := opentype.Parse(arimoBold); err == nil {
			diagramFacesData.bold.font = parsed
		}
		diagramFacesData.fallback.font = loadCJKFont()
	})
	return diagramFacesData
}

// cjkFontCandidates lists fonts with Chinese glyphs on each supported
// platform, most preferred first. A font is used when it contains "中".
var cjkFontCandidates = map[string][]string{
	"darwin": {
		"/System/Library/Fonts/PingFang.ttc",
		"/System/Library/Fonts/STHeiti Light.ttc",
		"/System/Library/Fonts/Hiragino Sans GB.ttc",
		"/System/Library/Fonts/Supplemental/Songti.ttc",
		"/Library/Fonts/Arial Unicode.ttf",
		"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
	},
	"linux": {
		"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/google-noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
		"/usr/share/fonts/wenquanyi/wqy-zenhei/wqy-zenhei.ttc",
	},
	"windows": {
		`C:\Windows\Fonts\msyh.ttc`,
		`C:\Windows\Fonts\sinhei.ttf`,
		`C:\Windows\Fonts\simsun.ttc`,
	},
}

// loadCJKFont finds and opens the first system font that can draw Chinese.
// The file stays open for the life of the process because the parsed font
// reads glyphs from it lazily.
func loadCJKFont() *opentype.Font {
	candidates := cjkFontCandidates[runtime.GOOS]
	for _, path := range candidates {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		info, err := file.Stat()
		if err != nil || info.Size() <= 0 {
			file.Close()
			continue
		}
		parsed, err := parseFontFile(file)
		if err != nil {
			file.Close()
			continue
		}
		probe := diagramFont{font: parsed}
		if probe.hasGlyph('中') {
			return parsed
		}
		file.Close()
	}
	return nil
}

func parseFontFile(file *os.File) (*opentype.Font, error) {
	if collection, err := opentype.ParseCollectionReaderAt(file); err == nil {
		for index := 0; index < collection.NumFonts(); index++ {
			parsed, fontErr := collection.Font(index)
			if fontErr == nil && parsed != nil {
				return parsed, nil
			}
		}
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, err
	}
	return opentype.ParseReaderAt(file)
}

type diagramTextStyle struct {
	regular  *opentype.Font
	bold     *opentype.Font
	fallback *opentype.Font
	fill     color.Color
	anchor   string
	size     float64
	scale    float64
}

type diagramPoint struct{ x, y float64 }

// stripSVGText removes the SVG's text elements so go-mermaid's rasterizer
// leaves the labels blank; drawDiagramText then draws them with fallback.
func stripSVGText(svg string) string {
	return diagramTextRe.ReplaceAllString(svg, "")
}

func diagramRootFontSize(svg string) float64 {
	if match := diagramRootSizeRe.FindStringSubmatch(svg); match != nil {
		if size, err := strconv.ParseFloat(match[1], 64); err == nil && size > 0 {
			return size
		}
	}
	return 14
}

func drawDiagramText(img *image.RGBA, svg string, scale, rootSize float64) {
	faces := loadDiagramFaces()
	gx, gy, groupIndex := 0.0, 0.0, -1
	if loc := diagramGroupRe.FindStringSubmatchIndex(svg); loc != nil {
		gx = diagramNumAttr(svg[loc[2]:loc[3]], "0")
		gy = diagramNumAttr(svg[loc[4]:loc[5]], "0")
		groupIndex = loc[0]
	}
	for _, loc := range diagramTextOpenRe.FindAllStringSubmatchIndex(svg, -1) {
		ox, oy := 0.0, 0.0
		if groupIndex >= 0 && loc[0] > groupIndex {
			ox, oy = gx, gy
		}
		attrs := diagramParseAttrs(svg[loc[2]:loc[3]])
		inner := svg[loc[4]:loc[5]]
		regular, bold := faces.regular.font, faces.bold.font
		if attrs["font-weight"] == "bold" {
			regular = bold
		}
		style := diagramTextStyle{
			regular: regular, bold: bold, fallback: faces.fallback.font,
			fill: diagramColor(attrs["fill"]), anchor: attrs["text-anchor"],
			size: diagramSize(attrs["font-size"], rootSize), scale: scale,
		}
		dy := diagramNumAttr(attrs["dy"], "0")
		if strings.Contains(inner, "<tspan") {
			for _, tspan := range diagramTspanRe.FindAllStringSubmatch(inner, -1) {
				spanAttrs := diagramParseAttrs(tspan[1])
				x := diagramNumAttr(spanAttrs["x"], attrs["x"])
				y := diagramNumAttr(spanAttrs["y"], attrs["y"]) + diagramNumAttr(spanAttrs["dy"], "0") + dy
				drawDiagramString(img, xhtml.UnescapeString(tspan[2]), diagramPoint{x + ox, y + oy}, style)
			}
			continue
		}
		x := diagramNumAttr(attrs["x"], "0")
		y := diagramNumAttr(attrs["y"], "0") + dy
		if match := diagramRotateRe.FindStringSubmatch(attrs["transform"]); match != nil {
			angle, _ := strconv.ParseFloat(match[1], 64)
			cx, cy := x, y
			if match[2] != "" {
				cx, _ = strconv.ParseFloat(match[2], 64)
				cy, _ = strconv.ParseFloat(match[3], 64)
			}
			drawDiagramRotated(img, xhtml.UnescapeString(inner), diagramPoint{x + ox, y + oy}, diagramPoint{cx + ox, cy + oy}, angle, style)
			continue
		}
		drawDiagramString(img, xhtml.UnescapeString(inner), diagramPoint{x + ox, y + oy}, style)
	}
}

// diagramRuns splits text into runs that one face can draw: ASCII and other
// Latin text use Arimo, and runes Arimo lacks go to the CJK fallback.
type diagramRun struct {
	face *opentype.Font
	text string
}

func diagramRuns(s string, style diagramTextStyle) []diagramRun {
	if style.regular == nil {
		return nil
	}
	primary := style.regular
	primaryProbe := diagramFont{font: primary}
	fallbackProbe := diagramFont{font: style.fallback}
	var runs []diagramRun
	var current *opentype.Font
	var currentText strings.Builder
	flush := func() {
		if current != nil && currentText.Len() > 0 {
			runs = append(runs, diagramRun{face: current, text: currentText.String()})
			currentText.Reset()
		}
	}
	for _, r := range s {
		chosen := primary
		if !primaryProbe.hasGlyph(r) && style.fallback != nil && fallbackProbe.hasGlyph(r) {
			chosen = style.fallback
		}
		if current != chosen {
			flush()
			current = chosen
		}
		currentText.WriteRune(r)
	}
	flush()
	return runs
}

func diagramFace(parsed *opentype.Font, px float64) (font.Face, error) {
	if parsed == nil {
		return nil, fmt.Errorf("mermaid: no font")
	}
	return opentype.NewFace(parsed, &opentype.FaceOptions{Size: px, DPI: 72})
}

// diagramAdvance measures the rendered width of s at the style's size/scale.
func diagramAdvance(s string, style diagramTextStyle) float64 {
	if style.regular == nil {
		return 0
	}
	px := style.size * style.scale
	total := 0.0
	primaryProbe := diagramFont{font: style.regular}
	fallbackProbe := diagramFont{font: style.fallback}
	for _, r := range s {
		chosen := style.regular
		if !primaryProbe.hasGlyph(r) && style.fallback != nil && fallbackProbe.hasGlyph(r) {
			chosen = style.fallback
		}
		face, err := diagramFace(chosen, px)
		if err != nil {
			continue
		}
		total += float64(font.MeasureString(face, string(r))) / 64
		_ = face.Close()
	}
	return total
}

// drawDiagramRun draws one same-face run at the current pen position.
func drawDiagramRun(dst font.Drawer, x, y float64, s string, style diagramTextStyle) float64 {
	runs := diagramRuns(s, style)
	px := style.size * style.scale
	cursor := x
	for _, run := range runs {
		face, err := diagramFace(run.face, px)
		if err != nil {
			continue
		}
		drawer := &font.Drawer{Dst: dst.Dst, Src: dst.Src, Face: face}
		drawer.Dot = fixed.Point26_6{X: fixed.Int26_6(cursor * 64), Y: fixed.Int26_6(y * 64)}
		drawer.DrawString(run.text)
		cursor += float64(font.MeasureString(face, run.text)) / 64
		_ = face.Close()
	}
	return cursor - x
}

func drawDiagramString(img *image.RGBA, s string, at diagramPoint, style diagramTextStyle) {
	if strings.TrimSpace(s) == "" {
		return
	}
	advance := diagramAdvance(s, style)
	dx := at.x * style.scale
	switch style.anchor {
	case "middle":
		dx -= advance / 2
	case "end":
		dx -= advance
	}
	drawer := font.Drawer{Dst: img, Src: image.NewUniform(style.fill)}
	drawDiagramRun(drawer, dx, at.y*style.scale, s, style)
}

func drawDiagramRotated(img *image.RGBA, s string, at, pivot diagramPoint, angle float64, style diagramTextStyle) {
	if strings.TrimSpace(s) == "" {
		return
	}
	px, py := pivot.x*style.scale, pivot.y*style.scale
	advance := diagramAdvance(s, style)
	startX := at.x * style.scale
	switch style.anchor {
	case "middle":
		startX -= advance / 2
	case "end":
		startX -= advance
	}
	ascent := style.size * style.scale * 0.8
	descent := style.size * style.scale * 0.3
	topY := at.y*style.scale - ascent
	width := int(advance) + 4
	height := int(ascent+descent) + 4
	if width <= 0 || height <= 0 {
		return
	}
	temp := image.NewRGBA(image.Rect(0, 0, width, height))
	drawer := font.Drawer{Dst: temp, Src: image.NewUniform(style.fill)}
	drawDiagramRun(drawer, 2, ascent+1, s, style)
	radians := angle * math.Pi / 180
	cos, sin := math.Cos(radians), math.Sin(radians)
	transform := f64.Aff3{
		cos, -sin, cos*(startX-px) - sin*(topY-py) + px,
		sin, cos, sin*(startX-px) + cos*(topY-py) + py,
	}
	xdraw.BiLinear.Transform(img, transform, temp, temp.Bounds(), xdraw.Over, nil)
}

func diagramParseAttrs(s string) map[string]string {
	attrs := map[string]string{}
	for _, match := range diagramAttrRe.FindAllStringSubmatch(s, -1) {
		attrs[match[1]] = match[2]
	}
	return attrs
}

func diagramNumAttr(value, fallback string) float64 {
	if value == "" {
		value = fallback
	}
	number, _ := strconv.ParseFloat(value, 64)
	return number
}

func diagramSize(value string, root float64) float64 {
	if value == "" {
		if root > 0 {
			return root
		}
		return 14
	}
	size, err := strconv.ParseFloat(value, 64)
	if err != nil || size <= 0 {
		return 14
	}
	return size
}

func diagramColor(s string) color.Color {
	s = strings.TrimSpace(s)
	if s == "" || !strings.HasPrefix(s, "#") {
		return color.Black
	}
	digits := s[1:]
	if len(digits) == 3 {
		digits = string([]byte{digits[0], digits[0], digits[1], digits[1], digits[2], digits[2]})
	}
	rgb, err := hex.DecodeString(digits)
	if err != nil || len(rgb) != 3 {
		return color.Black
	}
	return color.RGBA{R: rgb[0], G: rgb[1], B: rgb[2], A: 255}
}
