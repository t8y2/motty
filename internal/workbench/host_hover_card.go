package workbench

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostDetailHits = tree.Feature("host-detail")

var hitHostDetailCopy = tree.Sub(hostDetailHits, tree.Name("copy"))
var hitHostDetailCard = tree.ID(hostDetailHits, "card")

// hostDetailDelay and hostDetailLinger match the transfer detail preview: a
// short rest opens the card, and a short linger lets the pointer cross from a
// row onto the card without it collapsing.
const (
	hostDetailDelay  = 230 * time.Millisecond
	hostDetailLinger = 140 * time.Millisecond

	maxHostDetailFields = 7
	hostDetailMinWidth  = float32(268)
	hostDetailMaxWidth  = float32(440)
	// hostDetailPadding and hostDetailRowGap keep the card compact, matching
	// the card interior of comparable desktop clients.
	hostDetailPadding = float32(12)
	hostDetailRowGap  = float32(6)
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

	selection  ui.TextSelectionState
	cardLabel  string
	fields     [maxHostDetailFields]hostDetailField
	fieldCount int

	fontSize, lineHeight float32
	labelWidth           float32
	columnGap, rowGap    float32
	width                float32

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
	details.selection = ui.TextSelectionState{}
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
	if !state.hostsPanelLive() || state.hostPrivacy.enabled || state.hostSort.enabled {
		details.dismiss()
		return
	}
	canvas := ui.Canvas()
	ref, anchor := details.current, details.currentBox
	hover, now := details.hover, canvas.Now()
	copyID := hitHostDetailCopy.At(int(details.showing))
	active := details.showing != 0 && (details.selection.Active(canvas.Hovered()) ||
		canvas.Hovered() == hitHostDetailCard || canvas.Hovered() == copyID || canvas.Pressed() == copyID)
	var candidate gfx.ID
	if !active && hover.id != 0 && canvas.Pressed().IsZero() && details.hoverBox.Valid() {
		candidate = hover.target
	}
	ready, wait := details.intent.Rest(candidate, time.Time{}.Add(now), hostDetailDelay)
	switch {
	case !ready.IsZero():
		ref, anchor = hover, details.hoverBox
		details.leftAt = 0
	case active:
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
		details.selection = ui.TextSelectionState{}
		return
	}
	if details.showing != ref.id {
		details.selection = ui.TextSelectionState{NoContextMenu: true}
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

// A pasted URL may survive in the label or notes after a protocol change.
var hostDetailPassword = regexp.MustCompile("(?i)([a-z][a-z0-9+.-]*://[^/\\s?#:]*:)[^/\\s?#]*@")

func hostDetailText(value string) string {
	if !strings.Contains(value, "://") || !strings.Contains(value, "@") {
		return value
	}
	return hostDetailPassword.ReplaceAllString(value, "${1}xxxxx@")
}

func (details *hostDetailState) fillFields(state *State, host Host) {
	m := state.messages
	details.fieldCount = 0
	add := func(label, value string) {
		if value == "" || details.fieldCount >= len(details.fields) {
			return
		}
		details.fields[details.fieldCount] = hostDetailField{label: label, value: hostDetailText(value)}
		details.fieldCount++
	}
	add(m.FieldLabel, host.Label)
	add(m.CopyInfoFieldProtocol, state.hostProtocolTagLabel(host))
	add(m.FieldAddress, host.Address)
	if host.Port != 0 && host.Protocol != protocolSerial && !host.isLocal() {
		add(m.FieldPort, strconv.Itoa(int(host.Port)))
	}
	if host.isWSL() {
		add(m.FieldUser, host.User)
	} else {
		add(m.FieldUser, state.connectionCopyUsername(host))
	}
	add(m.FieldTags, strings.TrimSpace(host.Tags))
	add(m.FieldHostNotes, normalizeHostNotes(host.Notes))
}

func (state *State) copyHostDetails() {
	d := &state.hostDetail
	if !d.open || !state.hostsPanelLive() || state.hostPrivacy.enabled || state.hostSort.enabled {
		return
	}
	host, ok := state.hostByID(d.showing)
	if !ok {
		return
	}
	var live hostDetailState
	live.fillFields(state, host)
	// Do not copy an edit the user has not yet seen.
	if !slices.Equal(d.fields[:d.fieldCount], live.fields[:live.fieldCount]) {
		return
	}
	var b strings.Builder
	for _, f := range live.fields[:live.fieldCount] {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(f.label)
		b.WriteString(": ")
		b.WriteString(f.value)
	}
	label := state.messages.HostsPanel.CopyAll
	state.writeClipboardText(b.String(), func() {
		state.stopSecretClipboardClear()
		state.showActionInfo(label, state.messages.HostsPanel.Copied)
	}, func(err error) { state.showActionFailure(label, err, state.messages.ActionFeedback.ClipboardFailed) })
}

// prepare sizes the two columns. Paragraph layout handles wrapping in the
// actual viewport so selection and drawing use the same line boundaries.
func (details *hostDetailState) prepare(canvas *gfx.Canvas, state *State, host Host, viewport gfx.Rect) {
	theme := state.Theme()
	metrics := theme.Metrics
	details.fontSize = metrics.FontSizeS
	details.lineHeight = details.fontSize + 5
	details.columnGap = metrics.GapItem
	details.rowGap = hostDetailRowGap
	pad := hostDetailPadding + 1

	details.fillFields(state, host)
	details.cardLabel = hostDetailText(host.Label)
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
	labelWidth += 2
	width := min(max(32+pad*2+labelWidth+details.columnGap+valueWidth, hostDetailMinWidth), maxWidth)
	details.width = width
	details.labelWidth = labelWidth
}

func (state *State) declareHostDetailBody() {
	details := &state.hostDetail
	theme := state.Theme()
	ui.Column().FillWidth().HitWith(hitHostDetailCard, details.cardLabel, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).Draw(details.draw).Children(func() {
		ui.Scroll().FillWidth().MaxHeight(max(100, state.windowRect().Height-64)).Scrollbars().Children(func() {
			ui.TextSelectionArea(&details.selection).FillWidth().Gap(details.rowGap).Children(func() {
				for i, field := range details.fields[:details.fieldCount] {
					align := ui.Start
					if i == 0 {
						align = ui.Center
					}
					ui.Row().FillWidth().Gap(details.columnGap).Items(align).Children(func() {
						ui.Text(field.label).Width(details.labelWidth).Shrink(0).FontSize(details.fontSize).Color(theme.MutedForeground).LineHeight(details.lineHeight)
						value := ui.Paragraph(field.value, 0).Grow(1).Basis(0).FontSize(details.fontSize).Color(theme.PopoverForeground).LineHeight(details.lineHeight)
						if i == 0 {
							value.Bold()
							label := state.messages.HostsPanel.CopyAll
							ui.Button(label).Small().Ghost().Icon(lucideIcons[iconCopy]).IconOnly().Size(24, 24).Shrink(0).Hit(hitHostDetailCopy.At(int(details.showing)), label).Tooltip(label)
						}
					})
				}
			})
		})
	})
}

func (state *State) drawHostDetailBody(d *ui.DrawContext) {
	details := &state.hostDetail
	canvas, body := d.Canvas, d.Rect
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
