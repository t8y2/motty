package workbench

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostDetailHits = tree.Feature("host-detail")

var hitHostDetailCard = tree.ID(hostDetailHits, "card")

// hostDetailDelay and hostDetailLinger match the transfer detail preview: a
// short rest opens the card, and a short linger lets the pointer cross from a
// row onto the card without it collapsing.
const (
	hostDetailDelay  = 230 * time.Millisecond
	hostDetailLinger = 140 * time.Millisecond

	maxHostDetailFields = 7
	hostDetailMinWidth  = float32(220)
	hostDetailMaxWidth  = float32(440)
	// hostDetailPadding and hostDetailRowGap keep the card compact, matching
	// the card interior of comparable desktop clients.
	hostDetailPadding = float32(12)
	hostDetailRowGap  = float32(4)
	// hostDetailSideGap is the space between the sidebar's edge and the card,
	// bridged by the arrow. The row slot ends 8px short of the sidebar's edge,
	// so the offset adds that inset back.
	hostDetailSideGap     = float32(8)
	hostsPanelRowEndInset = float32(8)
)

type hostDetailRow struct {
	id     uint32
	index  int
	target gfx.ID
}

type hostDetailField struct {
	label, value string
}

// hostDetailState tracks the host row the pointer rests on and lays out the
// hover card's labelled fields. The card is a page Popover, like the transfer
// detail preview, so it paints above the page and leaves the row hit alone.
type hostDetailState struct {
	hover, current hostDetailRow
	hoverBox       ui.Box
	currentBox     ui.Box
	showing        uint32
	leftAt         time.Duration
	intent         components.HoverIntent
	open           bool

	cardLabel  string
	fields     [maxHostDetailFields]hostDetailField
	fieldCount int
	lines      [maxHostDetailFields][]string

	fontSize, lineHeight   float32
	labelWidth, valueWidth float32
	columnGap, rowGap      float32
	bodyHeight, width      float32

	body func()
	draw func(*ui.DrawContext)
}

// beginPaint forgets the rows the last paint declared; the hover intent, open
// state and displayed row stay so the card can open and linger across paints.
func (details *hostDetailState) beginPaint() {
	details.hover, details.current = hostDetailRow{}, hostDetailRow{}
	details.hoverBox, details.currentBox = ui.Box{}, ui.Box{}
}

func (details *hostDetailState) dismiss() {
	details.showing, details.leftAt, details.open = 0, 0, false
	details.intent.Reset()
}

// noteHostRowHover records the host row the pointer rests on, or the focused
// row for keyboard navigation, and the box the card hangs off. It is called
// while the row is declared, before the page lays out.
func (state *State) noteHostRowHover(host Host, hostIndex int, box ui.Box, rowID, disclosure gfx.ID) {
	if state.hostPrivacy.enabled || state.hostSort.enabled {
		return
	}
	details := &state.hostDetail
	canvas := ui.Canvas()
	hovered, focused := canvas.Hovered(), canvas.FocusVisible()
	if !rowID.IsZero() && (hovered == rowID || hovered == disclosure || focused == rowID) {
		details.hover = hostDetailRow{id: host.ID, index: hostIndex, target: rowID}
		details.hoverBox = box
	}
	if details.showing != 0 && host.ID == details.showing {
		details.current = hostDetailRow{id: host.ID, index: hostIndex, target: rowID}
		details.currentBox = box
	}
}

// suppressesTooltip reports whether a host row is under the pointer or
// focused, so the plain hit tooltip does not paint beside the detail card.
func (details *hostDetailState) suppressesTooltip() bool {
	return details.hover.id != 0 && details.hoverBox.Valid()
}

// declareHostDetailPreview declares the hover card beside the host row the
// pointer rested on. It must be called while the page is declared, after the
// rows that recorded their boxes.
func (state *State) declareHostDetailPreview() {
	details := &state.hostDetail
	if state.hostPrivacy.enabled || state.hostSort.enabled {
		details.dismiss()
		return
	}
	canvas := ui.Canvas()
	ref, anchor := details.current, details.currentBox
	hover, now := details.hover, canvas.Now()
	var candidate gfx.ID
	if hover.id != 0 && canvas.Pressed().IsZero() && details.hoverBox.Valid() {
		candidate = hover.target
	}
	ready, wait := details.intent.Rest(candidate, time.Time{}.Add(now), hostDetailDelay)
	switch {
	case !ready.IsZero():
		ref, anchor = hover, details.hoverBox
		details.leftAt = 0
	case canvas.Hovered() == hitHostDetailCard && details.showing != 0:
		details.leftAt = 0
	case details.showing != 0 && canvas.Pressed().IsZero():
		if details.leftAt == 0 {
			details.leftAt = now + hostDetailLinger
		}
		if linger := details.leftAt - now; linger > 0 {
			if wait <= 0 || linger < wait {
				wait = linger
			}
		} else {
			ref, anchor = hostDetailRow{}, ui.Box{}
		}
	default:
		ref, anchor = hostDetailRow{}, ui.Box{}
	}
	if wait > 0 {
		canvas.RequestFrameIn(wait)
	}
	if ref.id == 0 || ref.index < 0 || ref.index >= len(state.hosts) ||
		state.hosts[ref.index].ID != ref.id || !anchor.Valid() {
		details.showing, details.leftAt, details.open = 0, 0, false
		return
	}
	details.showing = ref.id
	host := state.hosts[ref.index]
	details.prepare(canvas, state, host, state.windowRect())
	details.open = true
	// Beside a sidebar row the card sits straight to its right, centred on the
	// row. The offset clears the row slot's right inset plus the gap the sidebar
	// leaves to the card, as dbx does, with the arrow spanning that gap.
	spec := ui.PopoverSpec{
		Side: components.PopoverRight, Align: ui.Center, Offset: hostDetailSideGap + hostsPanelRowEndInset,
		Width: details.width, Padding: hostDetailPadding,
		NoDismiss: true, KeepOpenOnAnchor: true,
	}
	if details.body == nil {
		details.body = state.declareHostDetailBody
		details.draw = state.drawHostDetailBody
	}
	if ui.Popover(anchor, &details.open, spec, details.body) {
		details.dismiss()
	}
}

// prepare fills the card's fields and wraps their values for the available
// width. The card is content-sized within a minimum and maximum width.
func (details *hostDetailState) prepare(canvas *gfx.Canvas, state *State, host Host, viewport gfx.Rect) {
	m, theme := state.messages, state.Theme()
	metrics := theme.Metrics
	details.fontSize = metrics.FontSizeS
	details.lineHeight = details.fontSize + 5
	details.columnGap = metrics.GapItem
	details.rowGap = hostDetailRowGap
	pad := hostDetailPadding

	details.cardLabel = host.Label
	details.fieldCount = 0
	add := func(label, value string) {
		if value == "" || details.fieldCount >= len(details.fields) {
			return
		}
		details.fields[details.fieldCount] = hostDetailField{label: label, value: value}
		details.fieldCount++
	}
	add(m.FieldLabel, host.Label)
	add(m.CopyInfoFieldProtocol, state.hostProtocolTagLabel(host))
	add(m.FieldAddress, host.Address)
	if host.Port != 0 && host.Protocol != protocolSerial && !host.isWSL() {
		add(m.FieldPort, strconv.Itoa(int(host.Port)))
	}
	add(m.FieldUser, state.connectionCopyUsername(host))
	add(m.FieldTags, strings.TrimSpace(host.Tags))
	add(m.FieldHostNotes, state.hostNotesTooltip(host))

	labelWidth, valueWidth := float32(0), float32(0)
	for i := 0; i < details.fieldCount; i++ {
		field := &details.fields[i]
		if width := canvas.TextWidthWeight(field.label, details.fontSize, gfx.WeightRegular); width > labelWidth {
			labelWidth = width
		}
		for rest := field.value; rest != ""; {
			line, tail, found := strings.Cut(rest, "\n")
			if width := canvas.TextWidthWeight(line, details.fontSize, gfx.WeightRegular); width > valueWidth {
				valueWidth = width
			}
			if !found {
				break
			}
			rest = tail
		}
	}
	maxWidth := min(hostDetailMaxWidth, max(viewport.Width-24, hostDetailMinWidth))
	width := min(max(pad*2+labelWidth+details.columnGap+valueWidth, hostDetailMinWidth), maxWidth)
	details.width = width
	details.labelWidth = labelWidth
	details.valueWidth = max(width-2*pad-labelWidth-details.columnGap, 1)

	bodyHeight := float32(0)
	for i := 0; i < details.fieldCount; i++ {
		details.lines[i] = canvas.WrapLines(details.lines[i][:0], details.fields[i].value,
			details.fontSize, gfx.WeightRegular, details.valueWidth, 1<<20)
		bodyHeight += float32(max(len(details.lines[i]), 1)) * details.lineHeight
		if i+1 < details.fieldCount {
			bodyHeight += details.rowGap
		}
	}
	details.bodyHeight = bodyHeight
}

func (state *State) declareHostDetailBody() {
	details := &state.hostDetail
	ui.Slot().FillWidth().Height(details.bodyHeight).Draw(details.draw)
}

func (state *State) drawHostDetailBody(d *ui.DrawContext) {
	details := &state.hostDetail
	canvas, theme := d.Canvas, state.Theme()
	body := d.Rect
	canvas.HitWithOptions(hitHostDetailCard, body, details.cardLabel,
		gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	canvas.Clip(body)
	valueX := body.X + details.labelWidth + details.columnGap
	y := body.Y
	for i := 0; i < details.fieldCount; i++ {
		field := &details.fields[i]
		canvas.Label(field.label, gfx.Rect{X: body.X, Y: y, Width: details.labelWidth + 1, Height: details.lineHeight},
			gfx.TextStyle{Size: details.fontSize, Color: theme.MutedForeground})
		for line, text := range details.lines[i] {
			canvas.Label(text, gfx.Rect{X: valueX, Y: y + float32(line)*details.lineHeight, Width: details.valueWidth, Height: details.lineHeight},
				gfx.TextStyle{Size: details.fontSize, Color: theme.PopoverForeground})
		}
		y += float32(max(len(details.lines[i]), 1))*details.lineHeight + details.rowGap
	}
	canvas.Unclip()
	// The card points back at its row with an arrow: the gap and the arrow
	// depth together make its tip meet the sidebar's edge, as in dbx.
	inset := max((details.width-body.Width)/2, 0)
	panel := gfx.Rect{
		X: body.X - inset, Y: body.Y - inset,
		Width: details.width, Height: body.Height + 2*inset,
	}
	paintHostDetailArrow(canvas, panel, state.Theme())
}

// paintHostDetailArrow draws the popover's 12x8 arrow on its side edge, filled
// with the popover surface and outlined like the panel, as components.Tooltip
// paints its arrow.
func paintHostDetailArrow(canvas *gfx.Canvas, panel gfx.Rect, theme gfx.Theme) {
	const (
		half  = float32(6)
		depth = float32(8)
		inset = float32(1)
	)
	look := components.PopoverRecipe(theme)
	centerY := panel.Y + panel.Height/2
	baseX, tipX := panel.X+inset, panel.X-depth
	// Draw the 1px outline first and the fill over it with the base one point
	// inside the panel, so the triangle blends into the panel and its border
	// continues around the two slanted edges.
	height := depth + inset
	edge := float32(math.Hypot(float64(half), float64(height)))
	grow := float32(1)
	outerHalf, outerDepth := half+grow*edge/height, depth+grow*edge/half
	outerTipX := panel.X - outerDepth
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
