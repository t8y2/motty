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
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	// mermaidMaxSource and mermaidMaxPixels bound the work one block can ask
	// for; a larger diagram stays as its source. A picture at the pixel limit
	// holds 64 MiB.
	mermaidMaxSource = 32 << 10
	mermaidMaxPixels = 4096 * 4096
	// mermaidCacheBytes is how many bytes of pictures one preview holds, so a
	// document with many large diagrams has a predictable cost: a diagram
	// past it shows as its source until pictures that make room are dropped.
	mermaidCacheBytes = 256 << 20
	// mermaidQuiet is how long a diagram's source must stay unchanged before an
	// edited diagram is drawn again, so typing does not draw every keystroke.
	mermaidQuiet = 500 * time.Millisecond
)

// mermaidRenders bounds how many diagrams are drawn at once, since each can
// hold a large raster while it is drawn. A rendering whose preview moved on
// gives up its place in the queue rather than drawing for nobody.
var mermaidRenders = make(chan struct{}, 2)

// mermaidBitmaps numbers rendered diagrams so a renderer never mistakes a new
// one for the one it holds.
var mermaidBitmaps atomic.Uint64

// renderMermaid draws a diagram off the window thread; tests count the
// renderings through it.
var renderMermaid = renderMermaidBitmap

// mermaidDiagram is one block's rendering, keyed by its source, theme and
// scale.
type mermaidDiagram struct {
	key     string
	pending bool
	failed  bool
	bitmap  gfx.Bitmap
	// scale is the bitmap's pixels per logical pixel: the display scale it was
	// drawn for, so it is sharp on a high-density screen.
	scale float32
	// need is the size of a picture that did not fit in mermaidCacheBytes;
	// the diagram shows as code and is drawn again once that much is free.
	need int
}

// mermaidDiagrams draws the mermaid blocks of one Markdown preview as pictures
// through the preview's CodeImage hook. A block is rendered off the window
// thread the first time the preview asks for it and shows as code until then;
// a block that cannot render keeps showing as code. A block whose source
// changes while it shows a picture, as while it is being edited, keeps that
// picture and is drawn again once its source has been quiet for mermaidQuiet.
type mermaidDiagrams struct {
	owner *State
	// doc names the document the blocks belong to: a new one starts with no
	// pictures to keep, so it never shows another document's diagram.
	doc   string
	dark  bool
	scale float32
	// version counts finished renderings and changes of theme or scale, so a
	// preview that caches its layout knows to lay out again.
	version  uint64
	diagrams map[string]*mermaidDiagram
	// bytes is the size of the finished pictures in diagrams.
	bytes int
	// epoch counts changes of theme, scale or document and closing: a
	// rendering started before the current one is not wanted. stop is closed
	// as the epoch moves on, so a rendering waiting for its turn leaves the
	// queue at once.
	epoch atomic.Uint64
	stop  chan struct{}
	hook  func(language, code string) (gfx.Bitmap, float32, bool)
	// done runs on the window thread when a rendering finished: it lays the
	// preview out again and repaints it.
	done func()
	// slot numbers the mermaid blocks in the order a layout asks for them, and
	// shown is the picture each slot showed last (nil for its code), which it
	// keeps showing while its edited source waits to be drawn. A slot past the
	// end of shown is a block no layout asked for yet, drawn at once.
	slot  int
	shown []*mermaidDiagram
	// count is how many mermaid blocks the last layout had: slots past it
	// are blocks that were deleted, and their pictures are not on screen.
	count int
	// sources is the source each slot showed last: a slot keeps its picture
	// only for an edit of that source, not for another block that moved
	// into its place.
	sources []string
	// asked is the keys the last layout asked for: a rendering that ends
	// when no layout asks for it any more, and no slot shows it, is dropped.
	asked map[string]bool
	// layout counts layouts; wanted holds the edited sources waiting for the
	// quiet timer, with the layout that asked, so only what the last layout
	// still shows is drawn. quiet is the timer's generation: a newer edit
	// starts the wait again.
	layout uint64
	wanted map[string]mermaidWanted
	quiet  uint64
	timer  *time.Timer
}

// mermaidWanted is an edited block waiting to be drawn.
type mermaidWanted struct {
	code   string
	layout uint64
}

// prepare sets the theme and display scale the next layout draws diagrams for
// and returns the hook to set as the preview's CodeImage. A change of either
// bumps the version, so the preview lays out again with diagrams drawn for it.
func (m *mermaidDiagrams) prepare(owner *State, doc string, scale float32, done func()) func(string, string) (gfx.Bitmap, float32, bool) {
	dark := themeIsDark(owner.Theme())
	scale = mermaidScale(scale)
	if m.owner != nil && (dark != m.dark || scale != m.scale || doc != m.doc) {
		// A picture of the old look, or of another document, is not kept: the
		// new one is drawn at once.
		m.version++
		m.cancel()
	}
	if m.slot > 0 {
		m.count = m.slot
	}
	m.slot = 0
	m.owner, m.doc, m.dark, m.scale = owner, doc, dark, scale
	if done != nil {
		m.done = done
	}
	if m.hook == nil {
		m.hook = m.codeImage
	}
	return m.hook
}

// cancel drops every picture and stops the renderings in flight: they were
// asked for by a look, document or preview that is gone.
func (m *mermaidDiagrams) cancel() {
	m.epoch.Add(1)
	if m.stop != nil {
		close(m.stop)
		m.stop = nil
	}
	m.quiet++
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.shown, m.sources = nil, nil
	m.asked, m.wanted, m.diagrams = nil, nil, nil
	m.slot, m.count = 0, 0
	m.bytes = 0
}

// sourceChanged is told the preview's new source. A layout only asks for the
// mermaid blocks it has, so with none left nothing would drop the pictures of
// the ones deleted until a later layout had one again: a source with no
// mermaid fence drops them, and the renderings still to come, now. A source
// that still has one keeps them for that block's layout to sort out.
func (m *mermaidDiagrams) sourceChanged(source string) {
	if len(m.diagrams) == 0 && len(m.shown) == 0 && len(m.wanted) == 0 || hasMermaidFence(source) {
		return
	}
	m.cancel()
	m.version++
}

// hasMermaidFence reports whether source may hold a mermaid block: a run of
// three or more backticks or tildes whose info string's first word, as
// fenceLanguage reads it, is mermaid in any letter case. It looks anywhere on
// a line, so a fence inside a list or a quote counts too. Prose that only
// names Mermaid does not.
func hasMermaidFence(source string) bool {
	for i := 0; i+3 <= len(source); i++ {
		c := source[i]
		if c != '`' && c != '~' || (i > 0 && source[i-1] == c) {
			continue
		}
		j := i
		for j < len(source) && source[j] == c {
			j++
		}
		if j-i < 3 {
			continue
		}
		for j < len(source) && (source[j] == ' ' || source[j] == '\t') {
			j++
		}
		const word = "mermaid"
		if len(source)-j < len(word) {
			continue
		}
		k := 0
		for k < len(word) && source[j+k]|0x20 == word[k] {
			k++
		}
		if k == len(word) && (j+k == len(source) || strings.IndexByte(" \t{\r\n", source[j+k]) >= 0) {
			return true
		}
	}
	return false
}

// close stops the preview's renderings and frees its pictures; it is called
// when the preview goes away.
func (m *mermaidDiagrams) close() {
	if m == nil {
		return
	}
	m.cancel()
	m.owner, m.done = nil, nil
	m.doc = ""
	m.version++
}

// drop removes one diagram from the cache.
func (m *mermaidDiagrams) drop(key string, d *mermaidDiagram) {
	delete(m.diagrams, key)
	if !d.pending {
		m.bytes -= mermaidBitmapBytes(d.bitmap)
	}
}

// mermaidBitmapBytes is the memory a finished picture holds.
func mermaidBitmapBytes(b gfx.Bitmap) int { return b.Stride * b.Height }

// codeImage answers the preview's CodeImage hook.
func (m *mermaidDiagrams) codeImage(language, code string) (gfx.Bitmap, float32, bool) {
	if !strings.EqualFold(fenceLanguage(language), "mermaid") || strings.TrimSpace(code) == "" || len(code) > mermaidMaxSource || m.owner == nil {
		return gfx.Bitmap{}, 0, false
	}
	slot := m.slot
	if slot == 0 {
		m.prune()
		m.layout++
		m.asked = map[string]bool{}
	}
	m.slot++
	var previous *mermaidDiagram
	if slot < len(m.shown) && mermaidEdited(m.sources[slot], code) {
		previous = m.shown[slot]
	}
	key := mermaidKey(code, m.dark, m.scale)
	m.asked[key] = true
	diagram := m.diagrams[key]
	if diagram == nil {
		_, waiting := m.wanted[key]
		if slot < len(m.shown) && (m.sources[slot] != code || waiting) {
			// The block was laid out before and its source changed: draw it
			// once the source is quiet, showing its last picture, if it had
			// one, until then. A layout that comes while it waits, with no
			// keystroke in between, leaves the wait running: the source is
			// drawn when it ends, not at once.
			if m.wanted == nil {
				m.wanted = map[string]mermaidWanted{}
			}
			m.wanted[key] = mermaidWanted{code: code, layout: m.layout}
			if m.sources[slot] != code {
				m.waitQuiet()
			}
			// The next keystroke is compared with this source, and a block
			// that is not an edit of the one before forgets that block's
			// picture. show is not used: another slot may take the picture
			// up later in this layout.
			m.sources[slot] = code
			if previous != nil {
				return previous.bitmap, previous.scale, true
			}
			m.shown[slot] = nil
			return gfx.Bitmap{}, 0, false
		}
		diagram = m.start(key, code)
	}
	if diagram.failed {
		m.show(slot, nil, code)
		return gfx.Bitmap{}, 0, false
	}
	if diagram.pending {
		if previous != nil {
			return previous.bitmap, previous.scale, true
		}
		m.show(slot, nil, code)
		return gfx.Bitmap{}, 0, false
	}
	m.show(slot, diagram, code)
	return diagram.bitmap, diagram.scale, true
}

// show records the picture slot shows, nil for its code, and the source it
// shows.
func (m *mermaidDiagrams) show(slot int, diagram *mermaidDiagram, code string) {
	for len(m.shown) <= slot {
		m.shown = append(m.shown, nil)
		m.sources = append(m.sources, "")
	}
	m.shown[slot], m.sources[slot] = diagram, code
}

// prune drops the finished pictures the last layout neither showed nor asked
// for: editing a diagram leaves one picture per quiet pause, each as large as
// the diagram. It runs as a layout starts, not during one, because a block
// that moved may take up its picture further down. A diagram that did not fit
// is forgotten once there is room for it, so this layout draws it again.
func (m *mermaidDiagrams) prune() {
	if n := min(m.count, len(m.shown)); n < len(m.shown) {
		clear(m.shown[n:])
		clear(m.sources[n:])
		m.shown, m.sources = m.shown[:n], m.sources[:n]
	}
	for key, d := range m.diagrams {
		if !d.pending && !m.asked[key] && !slices.Contains(m.shown, d) {
			m.drop(key, d)
		}
	}
	for key, d := range m.diagrams {
		if d.need > 0 && m.bytes+d.need <= mermaidCacheBytes {
			m.drop(key, d)
		}
	}
}

// mermaidEdited reports whether code reads as an edit of was rather than a
// different block: what the two share at their start and end is most of the
// longer one, so a new block that only begins like the old one is not an edit.
func mermaidEdited(was, code string) bool {
	n := min(len(was), len(code))
	if n == 0 {
		return false
	}
	prefix := 0
	for prefix < n && was[prefix] == code[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && was[len(was)-1-suffix] == code[len(code)-1-suffix] {
		suffix++
	}
	return 2*(prefix+suffix) >= max(len(was), len(code))
}

// start caches a pending diagram for key and renders it.
func (m *mermaidDiagrams) start(key, code string) *mermaidDiagram {
	if m.diagrams == nil {
		m.diagrams = map[string]*mermaidDiagram{}
	}
	diagram := &mermaidDiagram{key: key, pending: true}
	m.diagrams[key] = diagram
	m.render(diagram, code, m.dark, m.scale)
	return diagram
}

// waitQuiet starts the wait for the edited sources again; when it ends, the
// ones the last layout still asked for are drawn.
func (m *mermaidDiagrams) waitQuiet() {
	m.quiet++
	quiet, owner := m.quiet, m.owner
	invalidate := owner.options.Invalidate
	if m.timer != nil {
		m.timer.Stop()
	}
	m.timer = time.AfterFunc(mermaidQuiet, func() {
		owner.aiPostWithInvalidator(func(*State) {
			if quiet != m.quiet {
				return
			}
			m.timer = nil
			for key, want := range m.wanted {
				if want.layout == m.layout && m.diagrams[key] == nil {
					m.start(key, want.code)
				}
			}
			clear(m.wanted)
		}, invalidate)
	})
}

// render draws one block off the window thread and hands the picture back to
// it.
func (m *mermaidDiagrams) render(diagram *mermaidDiagram, code string, dark bool, scale float32) {
	owner := m.owner
	invalidate := owner.options.Invalidate
	if m.stop == nil {
		m.stop = make(chan struct{})
	}
	epoch, stop := m.epoch.Load(), m.stop
	renders, draw := mermaidRenders, renderMermaid
	go func() {
		select {
		case renders <- struct{}{}:
		case <-stop:
			return
		}
		if m.epoch.Load() != epoch {
			<-renders
			return
		}
		bitmap, err := draw(code, dark, scale)
		<-renders
		if m.epoch.Load() != epoch {
			return
		}
		owner.aiPostWithInvalidator(func(*State) {
			if m.diagrams[diagram.key] != diagram {
				// The preview moved on to another look, document, or closed
				// while it rendered.
				return
			}
			diagram.pending = false
			diagram.failed = err != nil
			if size := mermaidBitmapBytes(bitmap); err == nil && m.bytes+size > mermaidCacheBytes {
				diagram.failed, diagram.need = true, size
			} else {
				diagram.bitmap, diagram.scale = bitmap, scale
				m.bytes += size
			}
			if !m.asked[diagram.key] && !slices.Contains(m.shown, diagram) {
				// Its source was edited again or deleted while it rendered.
				m.drop(diagram.key, diagram)
				return
			}
			m.version++
			if m.done != nil {
				m.done()
			}
		}, invalidate)
	}()
}

// fenceLanguage is the first word of a fenced block's info string.
func fenceLanguage(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t{"); i >= 0 {
		return s[:i]
	}
	return s
}

// mermaidScale bounds a display scale to what a diagram is drawn at.
func mermaidScale(scale float32) float32 {
	if scale <= 0 {
		return 1
	}
	return min(max(scale, 1), 4)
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
	// go-mermaid draws the labels its embedded font covers, shrunk to the
	// width layout reserved for them; the others are drawn here.
	shapes, err := raster.RasterizeSVG(mermaidTextRe.ReplaceAllFunc(svg, func(text []byte) []byte {
		if mermaidOwnText(string(text)) {
			return nil
		}
		return text
	}), float64(scale))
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
	mermaidRotateRe   = regexp.MustCompile(`rotate\(\s*([0-9.eE+-]+)[\s,]+([0-9.eE+-]+)[\s,]+([0-9.eE+-]+)\s*\)`)
)

// drawMermaidLabels draws the SVG's text elements over the rasterized shapes.
// Text after the content group's translate is moved by it, as go-mermaid's own
// rasterizer does.
// mermaidOwnText reports whether a label may have characters go-mermaid's
// embedded font lacks, so Motty draws it with a system font. That font covers
// Latin, Greek, Cyrillic and general punctuation; marks such as ✓ or ★ and
// other scripts are drawn here.
func mermaidOwnText(text string) bool {
	for _, r := range text {
		if r > 0x52F && (r < 0x2000 || r > 0x206F) {
			return true
		}
	}
	return false
}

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
		if !mermaidOwnText(svg[loc[0]:loc[1]]) {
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
		if r := mermaidRotateRe.FindStringSubmatch(attrs["transform"]); r != nil {
			// A quarter turn about a point, as axis titles are drawn; other
			// angles are left out.
			angle := mermaidNumber(r[1], 0)
			turns := int(math.Round(angle / 90))
			if math.Abs(angle-float64(turns)*90) > 0.01 {
				continue
			}
			label.turns = ((turns % 4) + 4) % 4
			label.px, label.py = mermaidNumber(r[2], 0)+ox, mermaidNumber(r[3], 0)+oy
		}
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
	// turns is how many clockwise quarter turns the label is drawn at about
	// (px, py), in SVG units.
	turns  int
	px, py float64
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
	dst := img
	if l.turns != 0 {
		// Draw the label level on its own, then turn it onto the picture.
		metrics := face.Metrics()
		dst = image.NewRGBA(image.Rect(int(math.Floor(x))-1, int(math.Floor(y-float64(metrics.Ascent)/64))-1,
			int(math.Ceil(x+advance))+2, int(math.Ceil(y+float64(metrics.Descent)/64))+1))
	}
	drawer := &font.Drawer{Dst: dst, Src: l.fill, Face: face, Dot: fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}}
	drawer.DrawString(text)
	if l.bold {
		drawer.Dot = fixed.Point26_6{X: fixed.Int26_6((x + 0.6*l.scale) * 64), Y: fixed.Int26_6(y * 64)}
		drawer.DrawString(text)
	}
	if l.turns != 0 {
		turnOnto(img, dst, l.turns, l.px*l.scale, l.py*l.scale)
	}
}

// turnOnto draws src over dst turned clockwise by turns quarter turns about
// (cx, cy). Both are premultiplied.
func turnOnto(dst, src *image.RGBA, turns int, cx, cy float64) {
	cos, sin := [4]float64{1, 0, -1, 0}[turns], [4]float64{0, 1, 0, -1}[turns]
	b := src.Rect
	for v := b.Min.Y; v < b.Max.Y; v++ {
		for u := b.Min.X; u < b.Max.X; u++ {
			i := src.PixOffset(u, v)
			a := uint32(src.Pix[i+3])
			if a == 0 {
				continue
			}
			dx, dy := float64(u)+0.5-cx, float64(v)+0.5-cy
			x := int(math.Floor(cx + dx*cos - dy*sin))
			y := int(math.Floor(cy + dx*sin + dy*cos))
			if !(image.Point{x, y}.In(dst.Rect)) {
				continue
			}
			j := dst.PixOffset(x, y)
			for k := 0; k < 4; k++ {
				dst.Pix[j+k] = uint8(uint32(src.Pix[i+k]) + uint32(dst.Pix[j+k])*(255-a)/255)
			}
		}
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
