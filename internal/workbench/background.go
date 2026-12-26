package workbench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // the decoders for the formats the picker offers
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

// A picture behind the interface. The file is copied into the data folder so
// moving the original does not lose it. It is decoded off the window thread to
// premultiplied BGRA and cropped to fill either the terminal area or the main
// window. Each surface controls how much of the picture shows through.
// Nothing is decoded or held when no picture is set.

// backgroundHits is the place of the controls this file paints.
var backgroundHits = tree.Feature("background")

var (
	hitBgEnabled         = tree.ID(backgroundHits, "bg-enabled")
	hitBgHideApplication = tree.ID(backgroundHits, "bg-hide-application")
	hitBgGlobal          = tree.ID(backgroundHits, "bg-global")
	hitBgVisibility      = tree.ID(backgroundHits, "bg-visibility")
	hitBgBlur            = tree.ID(backgroundHits, "bg-blur")
	hitBgChoose          = tree.ID(backgroundHits, "bg-choose")
	hitBgRemove          = tree.ID(backgroundHits, "bg-remove")
)

const (
	backgroundFile      = "background.img"
	backgroundMaxBytes  = 30 << 20
	backgroundMaxPixels = 64 << 20
	// backgroundMaxEdge bounds the decoded picture's longer side: at most about
	// 16 MB of pixels stay in memory.
	backgroundMaxEdge = 2560
)

type savedBackground struct {
	Global                    bool   `json:"global,omitempty"`
	Disabled                  bool   `json:"disabled,omitempty"`
	HideApplicationBackground bool   `json:"hideApplicationBackground,omitempty"`
	Name                      string `json:"name,omitempty"`
	Strength                  string `json:"strength,omitempty"`
	Visibility                *int   `json:"visibility,omitempty"`
	Blur                      *int   `json:"blur,omitempty"`
}

// backgroundImages numbers decoded pictures so a renderer never mistakes a new
// one for the one it holds.
var backgroundImages atomic.Uint64

// backgroundBlurs numbers blurred results so a renderer sees each as new
// content rather than a stale texture.
var backgroundBlurs atomic.Uint64

type backgroundState struct {
	global                    bool
	disabled                  bool
	hideApplicationBackground bool
	// set is whether a picture is chosen; name is the original file's name.
	set        bool
	name       string
	visibility ui.SliderState
	blur       ui.SliderState

	// The decoded picture; ready once pix is non-nil.
	pix           []byte
	width, height int
	id            uint64
	// loading is the request in flight: an answer to an older one is dropped.
	loading uint64
	// waiting says the decode could not start yet.
	waiting bool
	serial  uint64

	// blurredBitmap is the Gaussian-blurred version of the picture, computed
	// off the window thread. blurring is the in-flight blur serial; a result
	// for an older serial is dropped.
	blurredBitmap gfx.Bitmap
	blurring      uint64

	// text is the settings row's description, made again only when what it says
	// changes.
	text         string
	textName     string
	textW, textH int
	textLanguage i18n.Language
}

func (state *State) backgroundPath() string {
	return filepath.Join(filepath.Dir(state.options.StatePath), backgroundFile)
}

func (state *State) savedBackgroundValue() *savedBackground {
	if !state.bg.set && !state.bg.hideApplicationBackground && !state.bg.global {
		return nil
	}
	visibility := int(state.bg.visibility.Value)
	blur := int(state.bg.blur.Value)
	return &savedBackground{Name: state.bg.name, Visibility: &visibility, Blur: &blur, Global: state.bg.global, Disabled: state.bg.disabled, HideApplicationBackground: state.bg.hideApplicationBackground}
}

// restoreBackground applies the saved choice and starts decoding the stored
// copy. A copy that is gone leaves no picture.
func (state *State) restoreBackground(saved *savedBackground) {
	state.bg.serial++
	state.bg = backgroundState{serial: state.bg.serial, visibility: ui.SliderState{Value: 20}}
	if saved == nil {
		return
	}
	state.bg.global = saved.Global
	state.bg.disabled = saved.Disabled
	state.bg.hideApplicationBackground = saved.HideApplicationBackground
	if _, err := os.Stat(state.backgroundPath()); err != nil {
		return
	}
	state.bg.set, state.bg.name = true, saved.Name
	switch saved.Strength {
	case "subtle":
		state.bg.visibility.Value = 8
	case "strong":
		state.bg.visibility.Value = 38
	}
	if saved.Visibility != nil {
		state.bg.visibility.Value = float32(max(0, min(100, *saved.Visibility)))
	}
	if saved.Blur != nil {
		state.bg.blur.Value = float32(max(0, min(40, *saved.Blur)))
	}
	state.decodeBackground(state.bg.serial)
}

// decodeBackground reads and decodes the stored copy on a goroutine.
func (state *State) decodeBackground(serial uint64) {
	if state.ai.inbox == nil {
		state.bg.waiting = true // the window thread's inbox is made after the state is restored
		return
	}
	state.bg.waiting = false
	state.bg.loading = serial
	// Keep one decoder per window. Replacing the picture only records
	// the newest request until the running decoder returns.
	if state.backgroundDecoding {
		return
	}
	state.backgroundDecoding = true
	path := state.backgroundPath()
	go func() {
		pix, width, height, err := loadBackgroundImage(path)
		state.aiPost(func(state *State) {
			state.backgroundDecoding = false
			if state.bg.serial != serial {
				if state.bg.set && state.bg.loading != 0 {
					state.decodeBackground(state.bg.serial)
				}
				return
			}
			state.bg.loading = 0
			if err != nil {
				state.bg.set = false
				state.status = fmt.Sprintf(state.messages.Tools.BgErrFmt, state.backgroundErrorText(err))
				return
			}
			state.bg.pix, state.bg.width, state.bg.height = pix, width, height
			state.bg.id = 1<<62 | backgroundImages.Add(1)
			state.reblurBackground(serial)
		})
	}()
}

// reblurBackground launches a goroutine that blurs the current decoded picture
// at the current slider value. Must be called on the window thread. A result
// that arrives after a newer request or a new picture load is discarded.
// When sigma is zero the blurred cache is cleared immediately; the sequence is
// still bumped so an in-flight blur cannot write its result back.
func (state *State) reblurBackground(serial uint64) {
	// Bump the sequence on every call, including the sigma-zero clear, so a
	// result from the previous request is dropped when it arrives.
	state.bg.blurring++
	blurSerial := state.bg.blurring
	sigma := state.bg.blur.Value
	if sigma <= 0 {
		state.bg.blurredBitmap = gfx.Bitmap{}
		return
	}
	if state.bg.pix == nil || state.backgroundBlurring {
		return
	}
	state.backgroundBlurring = true
	// Capture what we need off the window thread; pix is immutable once decoded.
	src := gfx.Bitmap{Pix: state.bg.pix, Width: state.bg.width, Height: state.bg.height, Stride: state.bg.width * 4}
	srcWidth := src.Width
	go func() {
		// Downscale before blurring so GaussianBlurBitmap (O(w*h*sigma))
		// finishes in milliseconds even at high sigma values. The target edge
		// grows with sigma: a small sigma keeps more of the picture's detail
		// (a 512px downscale would make even sigma 1 look heavily blurred),
		// while a large sigma is only reached on a small bitmap anyway.
		edge := 128 + int(sigma*8)
		if long := max(src.Width, src.Height); long > edge {
			sw := max(src.Width*edge/long, 1)
			sh := max(src.Height*edge/long, 1)
			pix := scaleBGRA(src.Pix, src.Width, src.Height, sw, sh)
			src = gfx.Bitmap{Pix: pix, Width: sw, Height: sh, Stride: sw * 4}
		}
		// Scale sigma proportionally so the visual effect is independent of the
		// downscale ratio.
		scaledSigma := sigma * float32(src.Width) / float32(max(srcWidth, 1))
		result := gfx.GaussianBlurBitmap(src, scaledSigma)
		state.aiPost(func(state *State) {
			state.backgroundBlurring = false
			if state.bg.serial != serial || state.bg.blurring != blurSerial {
				if state.bg.pix != nil && state.bg.blur.Value > 0 {
					state.reblurBackground(state.bg.serial)
				}
				return
			}
			result.ID = 1<<60 | backgroundBlurs.Add(1)
			state.bg.blurredBitmap = result
		})
	}()
}

var (
	errBackgroundBytes  = errors.New("background: file too large")
	errBackgroundPixels = errors.New("background: too many pixels")
)

func (state *State) backgroundErrorText(err error) string {
	m := state.messages.Tools
	switch {
	case errors.Is(err, errBackgroundBytes):
		return m.BgErrTooLarge
	case errors.Is(err, errBackgroundPixels):
		return m.BgErrTooManyPixels
	case errors.Is(err, image.ErrFormat):
		return m.BgErrFormat
	}
	return err.Error()
}

// loadBackgroundImage decodes a PNG or JPEG file to premultiplied BGRA, scaled
// down so its longer side is at most backgroundMaxEdge.
func loadBackgroundImage(path string) (pix []byte, width, height int, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, 0, err
	}
	if info.Size() > backgroundMaxBytes {
		return nil, 0, 0, errBackgroundBytes
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > backgroundMaxPixels {
		return nil, 0, 0, errBackgroundPixels
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	return scaleToBGRA(source, backgroundMaxEdge)
}

// scaleToBGRA box-filters source down to at most edge pixels on its longer side
// (never up) and returns premultiplied BGRA, top row first.
func scaleToBGRA(source image.Image, edge int) (pix []byte, width, height int, err error) {
	bounds := source.Bounds()
	sw, sh := bounds.Dx(), bounds.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, 0, 0, image.ErrFormat
	}
	width, height = sw, sh
	if long := max(sw, sh); long > edge {
		width, height = max(sw*edge/long, 1), max(sh*edge/long, 1)
	}
	pix = make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		y0, y1 := y*sh/height, max((y+1)*sh/height, y*sh/height+1)
		for x := 0; x < width; x++ {
			x0, x1 := x*sw/width, max((x+1)*sw/width, x*sw/width+1)
			var r, g, b, a, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := source.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
					r, g, b, a, count = r+uint64(pr), g+uint64(pg), b+uint64(pb), a+uint64(pa), count+1
				}
			}
			offset := (y*width + x) * 4
			pix[offset], pix[offset+1], pix[offset+2], pix[offset+3] = byte(b/count>>8), byte(g/count>>8), byte(r/count>>8), byte(a/count>>8)
		}
	}
	return pix, width, height, nil
}

// scaleBGRA box-filters premultiplied BGRA pixels from sw×sh down to dw×dh.
func scaleBGRA(src []byte, sw, sh, dw, dh int) []byte {
	dst := make([]byte, dw*dh*4)
	for y := 0; y < dh; y++ {
		y0, y1 := y*sh/dh, max((y+1)*sh/dh, y*sh/dh+1)
		for x := 0; x < dw; x++ {
			x0, x1 := x*sw/dw, max((x+1)*sw/dw, x*sw/dw+1)
			var b, g, r, a, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					off := (sy*sw + sx) * 4
					b, g, r, a, count = b+uint64(src[off]), g+uint64(src[off+1]), r+uint64(src[off+2]), a+uint64(src[off+3]), count+1
				}
			}
			off := (y*dw + x) * 4
			dst[off], dst[off+1], dst[off+2], dst[off+3] = byte(b/count), byte(g/count), byte(r/count), byte(a/count)
		}
	}
	return dst
}

// chooseBackground asks for a picture, copies it into the data folder and starts
// decoding it.
func (state *State) chooseBackground() bool {
	return chooseBackgroundContext(state, context.Background())
}

// chooseBackgroundContext discards a selection if the requesting call has ended.
func chooseBackgroundContext(state *State, ctx context.Context) bool {
	m := state.messages.Tools
	paths, err := state.options.OpenFiles(app.OpenFileOptions{
		Title:   m.BgPickerTitle,
		Filters: []app.FileFilter{{Name: "PNG, JPEG", Pattern: "*.png;*.jpg;*.jpeg"}},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		return false
	}
	if err != nil {
		state.status = fmt.Sprintf(m.BgErrFmt, err)
		return false
	}
	info, err := os.Stat(paths[0])
	if err == nil && info.Size() > backgroundMaxBytes {
		err = errBackgroundBytes
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(paths[0])
	}
	if err == nil {
		// Checked before it replaces the current one: a bad file leaves things as they were.
		_, _, err = image.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil {
		state.status = fmt.Sprintf(m.BgErrFmt, state.backgroundErrorText(err))
		return false
	}
	if callEnded(ctx) {
		return false
	}
	if err := writeFileAtomic(state.backgroundPath(), data); err != nil {
		state.status = fmt.Sprintf(m.BgErrFmt, err)
		return false
	}
	visibility := state.bg.visibility.Value
	blur := state.bg.blur.Value
	state.bg.serial++
	state.bg = backgroundState{serial: state.bg.serial, global: state.bg.global, hideApplicationBackground: state.bg.hideApplicationBackground, set: true, name: filepath.Base(paths[0]), visibility: ui.SliderState{Value: visibility}, blur: ui.SliderState{Value: blur}}
	state.decodeBackground(state.bg.serial)
	return state.saveResult()
}

func (state *State) removeBackground() {
	if !state.bg.set {
		return
	}
	_ = os.Remove(state.backgroundPath())
	visibility := state.bg.visibility.Value
	blur := state.bg.blur.Value
	state.bg.serial++
	state.bg = backgroundState{serial: state.bg.serial, global: state.bg.global, hideApplicationBackground: state.bg.hideApplicationBackground, visibility: ui.SliderState{Value: visibility}, blur: ui.SliderState{Value: blur}}
	state.save()
}

func (state *State) clickBackground(id gfx.ID) bool {
	switch id {
	case hitBgEnabled:
		if !state.bg.set {
			state.chooseBackground()
		} else {
			state.bg.disabled = !state.bg.disabled
			state.save()
		}
	case hitBgGlobal:
		state.bg.global = !state.bg.global
		state.save()
	case hitBgHideApplication:
		state.bg.hideApplicationBackground = !state.bg.hideApplicationBackground
		state.save()
	case hitBgChoose:
		state.chooseBackground()
	case hitBgRemove:
		state.removeBackground()
	default:
		return false
	}
	return true
}

// backgroundOn reports whether a decoded picture is being painted.
func (state *State) backgroundOn() bool {
	return state.bg.set && !state.bg.disabled && state.bg.pix != nil
}

// ground is the color of a terminal's ground: the color itself, or, while the
// picture is showing, the color at the picture's visibility.
func (state *State) ground(color gfx.Color) gfx.Color {
	if state.bg.global {
		return state.wallpaperSurface(color)
	}
	if state.showsBackground() {
		color.Alpha *= 1 - state.bg.visibility.Value/100
	}
	return color
}

// wallpaperSurface lets the main window backdrop show through a page or a
// docked panel. Split the requested visibility between the image and the
// surface so exposed gaps also receive a toned-down image.
func (state *State) wallpaperSurface(color gfx.Color) gfx.Color {
	if state.showsGlobalBackground() {
		color.Alpha *= state.globalBackgroundFade()
	}
	return color
}

func (state *State) filesPanelGround() gfx.Color {
	color := state.pal.workspace
	if state.contextPanelDocked && !state.sidePanelDetached(sidePanelFiles) {
		return state.wallpaperSurface(color)
	}
	return color
}

func (state *State) globalBackgroundFade() float32 {
	return 1 - float32(math.Sqrt(float64(state.bg.visibility.Value)/100))
}

// terminalTransparent reports whether this window can show the desktop through
// the terminal: the host offers it and the platform composited the window.
func (state *State) terminalTransparent() bool {
	return state.options.TerminalTransparency && state.windowComposited.Load()
}

// canSetTerminalTransparency keeps the setting accessible while a window with
// dynamic composition is opaque, including when it shows the settings page.
func (state *State) canSetTerminalTransparency() bool {
	return state.options.TerminalTransparency && (state.options.DynamicWindowTransparency || state.windowComposited.Load())
}

// desktopTransparency is the fraction of the desktop visible through the
// default terminal background. Auxiliary windows and unsupported hosts stay solid.
func (state *State) desktopTransparency() float32 {
	if !state.terminalTransparent() || !state.terminalPage() {
		return 0
	}
	return state.terminalTransparency.Value / 100
}

func (state *State) nonFullPageShellRects(size gfx.Size) (workspaceRect, navRect gfx.Rect) {
	bottomReserve := state.toolbarDockBottomReserve(false)
	leftReserve := state.toolbarDockSideReserveFor(true, false)
	navWidth := state.navigationRailWidth()
	rowHeight := max(size.Height-windowBarHeight-bottomReserve, 0)
	cardLeft := float32(0)
	if !state.navigationRailShown() {
		cardLeft = sectionCardMargin
	}
	leftMargin := cardLeft + state.chrome.shellCardAssistant
	rightMargin := state.chrome.shellCardRight
	bottomMargin := state.chrome.shellCardBottom
	workspaceRect = gfx.Rect{
		X:      leftReserve + navWidth + leftMargin,
		Y:      windowBarHeight,
		Width:  max(size.Width-leftReserve-navWidth-leftMargin-rightMargin, 0),
		Height: max(rowHeight-bottomMargin, 0),
	}
	if state.navigationRailShown() {
		navRect = gfx.Rect{X: leftReserve, Y: windowBarHeight, Width: navWidth, Height: rowHeight}
	}
	return workspaceRect, navRect
}

func (state *State) shellGapRegions(canvas *gfx.Canvas, size gfx.Size) []gfx.Rect {
	// Start below the window bar (the bar row paints its own ground when the root
	// is skipped) and subtract only regions that paint their own background, so
	// the remaining gaps are filled once and no region gets two backgrounds.
	base := gfx.Rect{X: 0, Y: windowBarHeight, Width: size.Width, Height: max(size.Height-windowBarHeight, 0)}
	if base.Width <= 0 || base.Height <= 0 {
		return nil
	}
	regions := []gfx.Rect{base}
	sessionPage := state.terminalPage()
	for _, left := range []bool{false, true} {
		if state.toolbarDockSideReserveFor(left, sessionPage) > 0 {
			regions = subtractShellRect(regions, state.toolbarDockSideBoundsFor(size, left))
		}
	}
	if state.toolbarDockBottomReserve(sessionPage) > 0 {
		regions = subtractShellRect(regions, state.toolbarDockBottomBounds(size, false))
	}
	plan := state.workspaceDockPlan(state.deck.ActiveWorkspace(), size)
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if plan.docked(panel) {
			regions = subtractShellRect(regions, plan.rect(panel))
		}
	}
	// Section-mode assistant cards are tracked by ai.open and sit in aiSection's
	// card rect rather than workspaceDockPlan; their pal.workspace ground is
	// painted by declareAISectionPanel, so leave their gap uncovered here only.
	if section := state.aiSection(size); section.ok && section.card.Width > 0 && section.card.Height > 0 {
		regions = subtractShellRect(regions, section.card)
	}
	if state.chrome.shellFullPage {
		if header, ok := state.planWorkspaceHeader(canvas, size); ok && header.bounds.Width > 0 {
			regions = subtractShellRect(regions, header.bounds)
		}
		state.refreshWorkspaceViews()
		frame := state.workspacePixelBounds(size)
		if len(state.panes) == 0 {
			// The empty workspace paints pal.workspace over the whole frame.
			regions = subtractShellRect(regions, frame)
			return regions
		}
		for index := range state.panes {
			pane := state.panes[index]
			if pane.Bounds.Width <= 0 || pane.Bounds.Height <= 0 {
				continue // a tab that is not showing
			}
			// Terminal panes paint their bar and terminal ground; non-terminal and
			// empty panes paint their bar and pal.workspace. Exclude the whole pane
			// so none of those grounds stack over the shell ground.
			regions = subtractShellRect(regions, pixelBounds(frame, pane.Bounds))
		}
		return regions
	}
	workspaceRect, navRect := state.nonFullPageShellRects(size)
	if workspaceRect.Width > 0 && workspaceRect.Height > 0 {
		regions = subtractShellRect(regions, workspaceRect)
	}
	if navRect.Width > 0 && navRect.Height > 0 {
		regions = subtractShellRect(regions, navRect)
	}
	return regions
}

func (state *State) shellRoundedCards(size gfx.Size) []struct {
	rect gfx.Rect
	rad  float32
} {
	type card = struct {
		rect gfx.Rect
		rad  float32
	}
	cards := make([]card, 0, 2)
	if state.chrome.shellFullPage {
		return cards
	}
	workspaceRect, _ := state.nonFullPageShellRects(size)
	if workspaceRect.Width > 0 && workspaceRect.Height > 0 {
		cards = append(cards, card{rect: workspaceRect, rad: radius.surface})
	}
	if section := state.aiSection(size); section.ok && section.card.Width > 0 && section.card.Height > 0 && section.card != workspaceRect {
		cards = append(cards, card{rect: section.card, rad: radius.surface})
	}
	return cards
}

// shellCornerPocket draws the closed region inside one corner square outside the
// rounded fill's quarter circle, so shell ground and rounded card fill meet on
// the exact circle arc without holes or stacked interiors.
func shellCornerPocket(builder *gfx.PathBuilder, rad, ox, oy, ux, uy float32) {
	const kappa = 0.5522847498
	k := kappa * rad
	mapX := func(x float32) float32 { return ox + ux*x }
	mapY := func(y float32) float32 { return oy + uy*y }
	builder.MoveTo(mapX(0), mapY(0))
	builder.LineTo(mapX(rad), mapY(0))
	builder.CubicTo(mapX(rad-k), mapY(0), mapX(0), mapY(rad-k), mapX(0), mapY(rad))
	builder.Close()
}

func (state *State) paintShellGroundGaps(canvas *gfx.Canvas, size gfx.Size) {
	ground := state.windowFrameColor()
	for _, region := range state.shellGapRegions(canvas, size) {
		canvas.Fill(region, ground)
	}
	cards := state.shellRoundedCards(size)
	if len(cards) == 0 {
		return
	}
	viewBox := gfx.Rect{Width: size.Width, Height: size.Height}
	var builder gfx.PathBuilder
	for _, card := range cards {
		r := card.rect
		rad := min(card.rad, r.Width/2, r.Height/2)
		if rad <= 0 {
			continue
		}
		corners := [4][4]float32{
			{r.X, r.Y, 1, 1},
			{r.X + r.Width, r.Y, -1, 1},
			{r.X, r.Y + r.Height, 1, -1},
			{r.X + r.Width, r.Y + r.Height, -1, -1},
		}
		for _, c := range corners {
			builder.Reset()
			shellCornerPocket(&builder, rad, c[0], c[1], c[2], c[3])
			path := builder.Path(size.Width, size.Height)
			canvas.DrawPath(path, viewBox, gfx.PathStyle{Fill: ground, FillRule: gfx.PathFillNonZero})
		}
	}
}

func subtractShellRect(regions []gfx.Rect, cut gfx.Rect) []gfx.Rect {
	if cut.Width <= 0 || cut.Height <= 0 {
		return regions
	}
	out := make([]gfx.Rect, 0, len(regions)+3)
	for _, r := range regions {
		x0, y0 := max(r.X, cut.X), max(r.Y, cut.Y)
		x1, y1 := min(r.X+r.Width, cut.X+cut.Width), min(r.Y+r.Height, cut.Y+cut.Height)
		if x1 <= x0 || y1 <= y0 {
			out = append(out, r)
			continue
		}
		if y0 > r.Y {
			out = append(out, gfx.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: y0 - r.Y})
		}
		if y1 < r.Y+r.Height {
			out = append(out, gfx.Rect{X: r.X, Y: y1, Width: r.Width, Height: r.Y + r.Height - y1})
		}
		if x0 > r.X {
			out = append(out, gfx.Rect{X: r.X, Y: y0, Width: x0 - r.X, Height: y1 - y0})
		}
		if x1 < r.X+r.Width {
			out = append(out, gfx.Rect{X: x1, Y: y0, Width: r.X + r.Width - x1, Height: y1 - y0})
		}
	}
	return out
}

// terminalGround affects only the default fill of the terminal control. The
// glyphs, cursor and explicit cell backgrounds are painted separately, above it.
func (state *State) terminalGround() gfx.Color {
	color := state.ground(state.termPal.terminal)
	color.Alpha *= 1 - state.desktopTransparency()
	return color
}

// Desktop transparency takes precedence while the terminal is visible. The
// other main-window pages can use a picture even on a composited window.
func (state *State) showsGlobalBackground() bool {
	return state.bg.global && state.bg.visibility.Value > 0 && state.backgroundOn() &&
		(!state.terminalPage() || state.desktopTransparency() == 0)
}

func (state *State) showsBackground() bool {
	if state.bg.global {
		return state.showsGlobalBackground()
	}
	return state.backgroundOn() && state.terminalPage() && state.desktopTransparency() == 0
}

// paintBackground cover-fits the picture once in window coordinates so it
// stays in place as panes and docked panels change size.
func (state *State) paintBackground(canvas *gfx.Canvas, size gfx.Size) bool {
	bg := &state.bg
	if !state.showsBackground() {
		return false
	}
	global := state.showsGlobalBackground()
	area := gfx.Rect{Y: windowBarHeight, Width: size.Width, Height: max(size.Height-windowBarHeight, 0)}
	if global || state.effectiveInterfaceTransparency() > 0 {
		area = gfx.Rect{Width: size.Width, Height: size.Height}
	}
	if area.Width <= 0 || area.Height <= 0 {
		return false
	}
	size = gfx.Size{Width: area.Width, Height: area.Height}
	bitmap := gfx.Bitmap{Pix: bg.pix, Width: bg.width, Height: bg.height, Stride: bg.width * 4, ID: bg.id}
	if bg.blurredBitmap.Pix != nil {
		bitmap = bg.blurredBitmap
	}
	// source rect is computed from the bitmap actually drawn, not always the
	// original decoded size (the blurred bitmap may be downscaled).
	source := gfx.Rect{Width: float32(bitmap.Width), Height: float32(bitmap.Height)}
	if windowAspect, imageAspect := size.Width/size.Height, float32(bitmap.Width)/float32(bitmap.Height); imageAspect > windowAspect {
		source.Width = float32(bitmap.Height) * windowAspect
		source.X = (float32(bitmap.Width) - source.Width) / 2
	} else {
		source.Height = float32(bitmap.Width) / windowAspect
		source.Y = (float32(bitmap.Height) - source.Height) / 2
	}
	switch {
	case global:
		canvas.Fill(area, state.WindowColor())
		canvas.DrawBitmapShaded(bitmap, source, area, 0, state.globalBackgroundFade())
	case state.terminalTransparent():
		// A PNG can itself contain clear pixels. At 0% they should reveal the
		// shell color that used to be the native clear, not the desktop.
		canvas.Fill(area, state.WindowColor())
		canvas.DrawBitmapRegion(bitmap, source, area)
	default:
		canvas.DrawBackdrop(bitmap, source, area)
	}
	return true
}

func (state *State) paintBackgroundSettings(page *settingsPage) {
	if browserPlatform() {
		// The picture is kept in the profile's folder, which a page does not
		// have; the section is absent rather than broken.
		return
	}
	m, bg := state.messages.Tools, &state.bg
	if bg.text == "" || bg.textName != bg.name || bg.textW != bg.width || bg.textH != bg.height || bg.textLanguage != state.language || (bg.set && bg.pix == nil) != (bg.text == m.BgLoading) {
		bg.textName, bg.textW, bg.textH, bg.textLanguage = bg.name, bg.width, bg.height, state.language
		switch {
		case bg.set && bg.pix != nil:
			bg.text = fmt.Sprintf(m.BgRowSetFmt, bg.name, bg.width, bg.height)
		case bg.set:
			bg.text = m.BgLoading
		default:
			bg.text = m.BgRowNone
		}
	}
	description := bg.text
	page.group(m.BgGroup, func() {
		page.toggleRow(m.BgEnabled, "", bg.set && !bg.disabled, hitBgEnabled)
		page.actionRow(m.BgRow, description, false,
			components.ButtonAction{ID: hitBgChoose, Label: m.BgChoose, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitBgRemove, Label: m.BgRemove, Variant: components.ButtonDefault})
		page.toggleRow(m.BgGlobal, "", bg.global, hitBgGlobal)
		page.toggleRow(m.BgHideApplication, m.BgHideApplicationDescription, bg.hideApplicationBackground, hitBgHideApplication)
		page.lineFor(gfx.ID{}, m.BgVisibility, "", 182, func() {
			ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
				slider := &bg.visibility
				wasDragging := slider.Dragging()
				control := ui.Slider(slider).Range(0, 100).Step(1).Label(m.BgVisibility).Hit(hitBgVisibility, m.BgVisibility).Disabled(!bg.set || bg.disabled).Grow(1).Shrink(1)
				slider.ID = hitBgVisibility
				changed := control.Changed()
				if !slider.Dragging() && (wasDragging || changed) {
					state.save()
				}
				ui.Text(strconv.Itoa(int(slider.Value)) + "%").FontSize(metrics.FontSizeS).Color(state.pal.muted).Width(36).Shrink(0).TextEnd()
			})
		})
		page.lineFor(gfx.ID{}, m.BgBlur, "", 182, func() {
			ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
				slider := &bg.blur
				wasDragging := slider.Dragging()
				control := ui.Slider(slider).Range(0, 40).Step(1).Label(m.BgBlur).Hit(hitBgBlur, m.BgBlur).Disabled(!bg.set || bg.disabled).Grow(1).Shrink(1)
				slider.ID = hitBgBlur
				changed := control.Changed()
				// Trigger reblur only when the drag ends (or on a keyboard step), not
				// on every intermediate value, so at most one goroutine is in flight.
				if !slider.Dragging() && (wasDragging || changed) {
					state.reblurBackground(state.bg.serial)
					state.save()
				}
				ui.Text(strconv.Itoa(int(slider.Value))).FontSize(metrics.FontSizeS).Color(state.pal.muted).Width(36).Shrink(0).TextEnd()
			})
		})
	})
}
