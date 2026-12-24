package workbench

import (
	"math"

	"motty/internal/richtext"
	richtextmath "motty/internal/richtext/math"
	richtextmermaid "motty/internal/richtext/mermaid"
	"motty/internal/term"
)

// maxRichGraphics bounds the rendered blocks remembered per terminal.
const maxRichGraphics = 16

// maxRichGraphicRows caps how many rows one rendered block may occupy.
const maxRichGraphicRows = 24

// richMetrics are the terminal's cell and pixel measurements when a graphic was
// last prepared. A change re-renders every computed bitmap.
type richMetrics struct {
	cellW, cellH, pxScale float32
}

func (m richMetrics) valid() bool { return m.cellW > 0 && m.cellH > 0 && m.pxScale > 0 }

type richGraphicState uint8

const (
	richGraphicPending richGraphicState = iota
	richGraphicRendering
	richGraphicReady
	richGraphicFailed
)

// richRenderResult is what a rendering goroutine hands back to the window
// thread through the graphic's result channel.
type richRenderResult struct {
	bitmap  richtext.Bitmap
	err     error
	scale   float32 // bitmap pixels per logical pixel
	metrics richMetrics
	ink     [4]uint8
	dark    bool
}

// richGraphic is one detected block rendered to a transparent bitmap. The
// source rows stay in the emulator for copying and searching; the view swaps
// its rows for the bitmap once it is ready.
type richGraphic struct {
	id           uint64
	kind         richtext.BlockKind
	source       string
	startLogical uint64
	endLogical   uint64
	startLine    uint64 // absolute retained line number of the first source row
	endLine      uint64 // absolute retained line number of the last source row
	state        richGraphicState
	bitmap       richtext.Bitmap
	displayW     float32 // logical pixels at 1x
	displayH     float32
	scale        float32
	metrics      richMetrics
	ink          [4]uint8
	dark         bool
	result       chan richRenderResult
}

// setRichWake installs the callback that asks for a frame once a render finishes.
func (t *terminal) setRichWake(wake func()) { t.rich.wake = wake }

// observeRichBlock tracks a rich block's opening and creates its graphic when
// the block closes.
func (t *terminal) observeRichBlock(line term.LineComplete, block *richtext.Block) {
	if block.Open && !block.Closed {
		t.rich.openBlockID, t.rich.openKind = block.ID, block.Kind
		t.rich.openLogical, t.rich.openFirstLine = line.Logical, line.FirstLine
		t.rich.hasOpenBlock = true
		return
	}
	if !block.Closed {
		return
	}
	if t.rich.graphics == nil {
		t.rich.graphics = make(map[uint64]*richGraphic)
	}
	graphic := &richGraphic{id: block.ID, kind: block.Kind, source: block.Source}
	if t.rich.hasOpenBlock && t.rich.openBlockID == block.ID {
		graphic.startLogical, graphic.startLine = t.rich.openLogical, t.rich.openFirstLine
		t.rich.hasOpenBlock = false
	} else {
		graphic.startLogical, graphic.startLine = line.Logical, line.FirstLine
	}
	graphic.endLogical, graphic.endLine = line.Logical, line.LastLine
	if existing, ok := t.rich.graphics[block.ID]; ok {
		if existing.state == richGraphicReady {
			t.rich.ready--
		}
		delete(t.rich.graphics, block.ID)
	}
	t.rich.graphics[block.ID] = graphic
	t.rich.order2 = append(t.rich.order2, block.ID)
	for len(t.rich.order2) > maxRichGraphics {
		drop := t.rich.order2[0]
		t.rich.order2 = append(t.rich.order2[:0], t.rich.order2[1:]...)
		if old, ok := t.rich.graphics[drop]; ok {
			if old.state == richGraphicReady {
				t.rich.ready--
			}
			delete(t.rich.graphics, drop)
		}
	}
	t.rich.layoutGen++
}

// prepareRichGraphics applies finished renders, picks up new metrics and ink,
// and starts any render that is due. It runs on the window thread once a frame.
func (t *terminal) prepareRichGraphics(metrics richMetrics, ink [4]uint8, dark bool) {
	if len(t.rich.graphics) == 0 {
		return
	}
	changed := false
	for _, id := range t.rich.order2 {
		graphic := t.rich.graphics[id]
		if graphic == nil {
			continue
		}
		if graphic.state == richGraphicRendering {
			select {
			case result := <-graphic.result:
				if result.err != nil {
					graphic.state = richGraphicFailed
				} else if result.metrics != graphic.metrics || result.ink != graphic.ink || result.dark != graphic.dark {
					graphic.state = richGraphicPending
				} else {
					graphic.bitmap = result.bitmap
					graphic.scale = result.scale
					if result.scale > 0 {
						graphic.displayW = float32(result.bitmap.Width) / result.scale
						graphic.displayH = float32(result.bitmap.Height) / result.scale
					}
					graphic.state = richGraphicReady
					t.rich.ready++
					changed = true
				}
			default:
			}
		}
	}
	if metrics.valid() && (!t.rich.metricsValid || t.rich.metrics != metrics || t.rich.ink != ink || t.rich.dark != dark || !t.rich.paletteSet) {
		t.rich.metrics, t.rich.metricsValid = metrics, true
		t.rich.ink, t.rich.dark, t.rich.paletteSet = ink, dark, true
		t.rich.layoutGen++
		for _, id := range t.rich.order2 {
			graphic := t.rich.graphics[id]
			if graphic == nil {
				continue
			}
			if graphic.state == richGraphicReady {
				t.rich.ready--
			}
			if graphic.state != richGraphicFailed || graphic.metrics != metrics || graphic.ink != ink || graphic.dark != dark {
				graphic.state = richGraphicPending
			}
		}
		changed = true
	}
	if t.rich.metricsValid {
		for _, id := range t.rich.order2 {
			graphic := t.rich.graphics[id]
			if graphic != nil && graphic.state == richGraphicPending {
				t.startRichRender(graphic)
				changed = true
			}
		}
	}
	if changed {
		t.rich.layoutGen++
	}
}

func (t *terminal) startRichRender(graphic *richGraphic) {
	metrics, ink, dark := t.rich.metrics, t.rich.ink, t.rich.dark
	graphic.state = richGraphicRendering
	graphic.metrics, graphic.ink, graphic.dark = metrics, ink, dark
	result := make(chan richRenderResult, 1)
	graphic.result = result
	source, kind := graphic.source, graphic.kind
	wake := t.rich.wake
	go func() {
		computed := renderRichGraphic(source, kind, metrics, ink, dark)
		result <- computed
		if wake != nil {
			wake()
		}
	}()
}

func renderRichGraphic(source string, kind richtext.BlockKind, metrics richMetrics, ink [4]uint8, dark bool) richRenderResult {
	const renderScale = float32(2)
	result := richRenderResult{scale: renderScale, metrics: metrics, ink: ink, dark: dark}
	switch kind {
	case richtext.BlockMermaid:
		theme := richtextmermaid.ThemeDefault
		if dark {
			theme = richtextmermaid.ThemeDark
		}
		bitmap, err := richtextmermaid.Render(source, richtextmermaid.Options{Scale: float64(renderScale), Theme: theme})
		if err != nil {
			result.err = err
			return result
		}
		result.bitmap = bitmap
	case richtext.BlockMath:
		em := float64(metrics.cellH) * 1.12
		if em <= 0 {
			em = 18
		}
		bitmap, err := richtextmath.Render(source, richtextmath.Options{
			FontSize: em, Padding: float64(metrics.cellH) * 0.15, Scale: float64(renderScale), Color: ink,
		})
		if err != nil {
			result.err = err
			return result
		}
		result.bitmap = bitmap
	default:
		result.err = errRichUnknownBlock
	}
	return result
}

// richGraphicFit computes the logical width, height and reserved rows of a
// ready graphic for a terminal of cols columns.
func richGraphicFit(graphic *richGraphic, cols int, metrics richMetrics) (width, height float32, rows int) {
	if graphic == nil || graphic.state != richGraphicReady || cols <= 0 || !metrics.valid() {
		return 0, 0, 0
	}
	width, height = graphic.displayW, graphic.displayH
	if width <= 0 || height <= 0 {
		return 0, 0, 0
	}
	maxWidth := float32(cols) * metrics.cellW * 0.96
	if width > maxWidth {
		ratio := maxWidth / width
		width *= ratio
		height *= ratio
	}
	rows = int(math.Ceil(float64(height/metrics.cellH))) + 1
	if rows < 1 {
		rows = 1
	}
	if rows > maxRichGraphicRows {
		rows = maxRichGraphicRows
	}
	return width, height, rows
}

// richLayoutActive reports whether the presentation swaps rich graphic blocks
// for rendered rows. It stays off in the alternate screen, while a
// synchronized update is held, and while command blocks own the projection.
func (t *terminal) richLayoutActive() bool {
	return t.rich.enabled && t.rich.ready > 0 && !t.presentedAltScreen() && t.sync == nil && !t.commandBlocksActive()
}

// projectionActive reports whether the presented frame comes from the command
// layout projection rather than the raw screen.
func (t *terminal) projectionActive() bool {
	return t.commandBlocksActive() || t.richLayoutActive()
}

var errRichUnknownBlock = &richRenderError{"unknown rich block"}

type richRenderError struct{ message string }

func (e *richRenderError) Error() string { return e.message }
