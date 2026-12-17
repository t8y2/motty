package workbench

import (
	"math"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
)

const (
	containerDetailDelay    = 230 * time.Millisecond
	containerDetailLinger   = 140 * time.Millisecond
	containerDetailMinWidth = float32(200)
	containerDetailMaxWidth = float32(440)
	containerDetailPadding  = float32(12)
	containerDetailRowGap   = float32(4)
	containerDetailSideGap  = float32(10)
)

// sftpContainerDetailPreview tracks the hover card beside a container row's
// details icon and lays out its labelled fields.
type sftpContainerDetailPreview struct {
	state       *State
	containerID string
	open        bool
	rightSide   bool

	hoverID     string
	hoverTarget gfx.ID
	hoverBox    ui.Box
	currentID   string
	currentBox  ui.Box
	iconRect    gfx.Rect
	leftAt      time.Duration
	intent      components.HoverIntent

	fields     []hostDetailField
	lines      [][]string
	fontSize   float32
	lineHeight float32
	labelWidth float32
	valueWidth float32
	columnGap  float32
	rowGap     float32
	bodyHeight float32
	width      float32

	body func()
	draw func(*ui.DrawContext)
}

func (preview *sftpContainerDetailPreview) beginPaint() {
	preview.hoverID = ""
	preview.hoverTarget = gfx.ID{}
	preview.hoverBox = ui.Box{}
	preview.currentID = ""
	preview.currentBox = ui.Box{}
}

func (preview *sftpContainerDetailPreview) dismiss() {
	preview.containerID = ""
	preview.open = false
	preview.leftAt = 0
	preview.intent.Reset()
	preview.hoverID = ""
	preview.hoverTarget = gfx.ID{}
	preview.hoverBox = ui.Box{}
	preview.currentID = ""
	preview.currentBox = ui.Box{}
}

func (m *sftpContainerMenu) containerByID(id string) (remotetools.Container, bool) {
	if id == "" {
		return remotetools.Container{}, false
	}
	for _, container := range m.containers {
		if container.ID == id {
			return container, true
		}
	}
	return remotetools.Container{}, false
}

// declareContainerDetailPreview declares the container details card beside the
// menu: on the right when there is room, otherwise on the left.
func declareContainerDetailPreview(state *State, m *sftpContainerMenu) {
	if state == nil || m == nil {
		return
	}
	preview := &m.detail
	preview.state = state
	if !m.open || m.loading || m.failed || len(m.containers) == 0 {
		preview.dismiss()
		return
	}
	canvas := ui.Canvas()
	refID, anchor := preview.currentID, preview.currentBox
	hoverID, now := preview.hoverID, canvas.Now()
	var candidate gfx.ID
	if hoverID != "" && canvas.Pressed().IsZero() && preview.hoverBox.Valid() {
		candidate = preview.hoverTarget
	}
	ready, wait := preview.intent.Rest(candidate, time.Time{}.Add(now), containerDetailDelay)
	switch {
	case !ready.IsZero():
		refID, anchor = hoverID, preview.hoverBox
		preview.leftAt = 0
	case canvas.Hovered() == hitSFTPContainerDetailCard && preview.containerID != "":
		preview.leftAt = 0
	case preview.containerID != "" && canvas.Pressed().IsZero():
		if preview.leftAt == 0 {
			preview.leftAt = now + containerDetailLinger
		}
		if linger := preview.leftAt - now; linger > 0 {
			if wait <= 0 || linger < wait {
				wait = linger
			}
		} else {
			refID, anchor = "", ui.Box{}
		}
	default:
		refID, anchor = "", ui.Box{}
	}
	if wait > 0 {
		canvas.RequestFrameIn(wait)
	}
	container, found := m.containerByID(refID)
	if refID == "" || !found || !anchor.Valid() {
		preview.containerID = ""
		preview.open = false
		return
	}
	preview.containerID = refID
	preview.open = true
	preview.prepare(canvas, state, container, state.windowRect())

	gap := containerDetailSideGap
	viewport, menu, icon := state.windowRect(), m.menuRect, preview.iconRect
	right := containerDetailShowsRight(viewport, menu, preview.width)
	preview.rightSide = right
	offset := gap + 14
	if icon.Width > 0 && menu.Width > 0 {
		if right {
			offset = (menu.X + menu.Width + gap) - (icon.X + icon.Width)
		} else {
			offset = icon.X - (menu.X - gap)
		}
	}
	if offset < 6 {
		offset = 6
	}
	side := components.PopoverLeft
	if right {
		side = components.PopoverRight
	}
	spec := ui.PopoverSpec{
		Side:             side,
		Align:            ui.Center,
		Offset:           offset,
		Width:            preview.width,
		Padding:          containerDetailPadding,
		NoDismiss:        true,
		KeepOpenOnAnchor: true,
	}
	if preview.body == nil {
		preview.body = m.declareDetailBody
		preview.draw = m.drawDetailBody
	}
	if ui.Popover(anchor, &preview.open, spec, preview.body) {
		preview.dismiss()
	}
}

// containerDetailShowsRight reports whether the card fits to the right of the
// menu or must flip to the left near a screen edge.
func containerDetailShowsRight(viewport, menu gfx.Rect, width float32) bool {
	if viewport.Width <= 0 || menu.Width <= 0 {
		return true
	}
	return (viewport.X+viewport.Width)-(menu.X+menu.Width) >= width+containerDetailSideGap+8
}

func (preview *sftpContainerDetailPreview) prepare(canvas *gfx.Canvas, state *State, container remotetools.Container, viewport gfx.Rect) {
	theme := state.Theme()
	metrics := theme.Metrics
	preview.fontSize = metrics.FontSizeS
	preview.lineHeight = preview.fontSize + 5
	preview.columnGap = metrics.GapItem
	preview.rowGap = containerDetailRowGap
	preview.fields = state.containerMenuDetailFields(container)
	if len(preview.fields) == 0 {
		preview.fields = []hostDetailField{{label: state.messages.Tools.RemoteColName, value: container.ID}}
	}
	labelWidth, valueWidth := float32(0), float32(0)
	for i := range preview.fields {
		field := &preview.fields[i]
		if width := canvas.TextWidthWeight(field.label, preview.fontSize, gfx.WeightRegular); width > labelWidth {
			labelWidth = width
		}
		for rest := field.value; rest != ""; {
			line, tail, found := strings.Cut(rest, "\n")
			if width := canvas.TextWidthWeight(line, preview.fontSize, gfx.WeightRegular); width > valueWidth {
				valueWidth = width
			}
			if !found {
				break
			}
			rest = tail
		}
	}
	pad := containerDetailPadding
	maxWidth := min(containerDetailMaxWidth, max(viewport.Width-24, containerDetailMinWidth))
	width := min(max(pad*2+labelWidth+preview.columnGap+valueWidth, containerDetailMinWidth), maxWidth)
	preview.width = width
	preview.labelWidth = labelWidth
	preview.valueWidth = max(width-2*pad-labelWidth-preview.columnGap, 1)
	preview.lines = preview.lines[:0]
	bodyHeight := float32(0)
	for i := range preview.fields {
		lines := canvas.WrapLines(nil, preview.fields[i].value, preview.fontSize, gfx.WeightRegular, preview.valueWidth, 1<<20)
		preview.lines = append(preview.lines, lines)
		bodyHeight += float32(max(len(lines), 1)) * preview.lineHeight
		if i+1 < len(preview.fields) {
			bodyHeight += preview.rowGap
		}
	}
	preview.bodyHeight = bodyHeight
}

func (m *sftpContainerMenu) declareDetailBody() {
	preview := &m.detail
	ui.Slot().FillWidth().Height(preview.bodyHeight).Draw(preview.draw)
}

func (m *sftpContainerMenu) drawDetailBody(d *ui.DrawContext) {
	preview := &m.detail
	state := preview.state
	canvas, theme := d.Canvas, state.Theme()
	body := d.Rect
	canvas.HitWithOptions(hitSFTPContainerDetailCard, body, state.messages.Tools.RemoteContainerDetailsTitle,
		gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	canvas.Clip(body)
	valueX := body.X + preview.labelWidth + preview.columnGap
	y := body.Y
	for i := range preview.fields {
		field := &preview.fields[i]
		canvas.Label(field.label, gfx.Rect{X: body.X, Y: y, Width: preview.labelWidth + 1, Height: preview.lineHeight},
			gfx.TextStyle{Size: preview.fontSize, Color: theme.MutedForeground})
		for line, text := range preview.lines[i] {
			canvas.Label(text, gfx.Rect{X: valueX, Y: y + float32(line)*preview.lineHeight, Width: preview.valueWidth, Height: preview.lineHeight},
				gfx.TextStyle{Size: preview.fontSize, Color: theme.PopoverForeground})
		}
		y += float32(max(len(preview.lines[i]), 1))*preview.lineHeight + preview.rowGap
	}
	canvas.Unclip()
	inset := max((preview.width-body.Width)/2, 0)
	panel := gfx.Rect{
		X:      body.X - inset,
		Y:      body.Y - inset,
		Width:  preview.width,
		Height: body.Height + 2*inset,
	}
	paintContainerDetailArrow(canvas, panel, theme, preview.rightSide)
}

// paintContainerDetailArrow draws the card's arrow on the edge facing the
// menu: the left edge when the card is on the right, the right edge when it
// flipped to the left.
func paintContainerDetailArrow(canvas *gfx.Canvas, panel gfx.Rect, theme gfx.Theme, rightSide bool) {
	const (
		half  = float32(6)
		depth = float32(8)
		inset = float32(1)
	)
	look := components.PopoverRecipe(theme)
	centerY := panel.Y + panel.Height/2
	height := depth + inset
	edge := float32(math.Hypot(float64(half), float64(height)))
	grow := float32(1)
	outerHalf, outerDepth := half+grow*edge/height, depth+grow*edge/half

	baseX, tipX, outerTipX := panel.X+inset, panel.X-depth, panel.X-outerDepth
	if !rightSide {
		baseX = panel.X + panel.Width - inset
		tipX = panel.X + panel.Width + depth
		outerTipX = panel.X + panel.Width + outerDepth
	}
	canvas.AppendTriangle(gfx.Triangle{
		Points: [3]gfx.Point{
			{X: baseX, Y: centerY - outerHalf},
			{X: baseX, Y: centerY + outerHalf},
			{X: outerTipX, Y: centerY},
		},
		Color: look.Border, EdgeMask: 7,
	})
	canvas.AppendTriangle(gfx.Triangle{
		Points: [3]gfx.Point{
			{X: baseX, Y: centerY - half},
			{X: baseX, Y: centerY + half},
			{X: tipX, Y: centerY},
		},
		Color: look.Fill, EdgeMask: 7,
	})
}
