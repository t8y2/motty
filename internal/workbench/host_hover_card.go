package workbench

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostDetailHits = tree.Feature("host-detail")

var (
	hitHostDetailCard     = tree.ID(hostDetailHits, "card")
	hitHostDetailCopy     = tree.Sub(hostDetailHits, tree.Name("copy"))
	hostDetailURLPassword = regexp.MustCompile(`(?i)(https?://[^/\s?#:]*:)[^/\s?#]*@`)
)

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
	hostDetailPadding    = float32(12)
	hostDetailRowGap     = float32(4)
	hostDetailMargin     = float32(8)
	hostDetailCopyHeight = float32(28)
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
	panel          gfx.Rect
	anchor         gfx.Rect
	pointer        gfx.Point
	leftAt         time.Duration
	intent         components.HoverIntent
	open           bool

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

func (state *State) hostDetailAvailable() bool {
	return !state.hostPrivacy.enabled && !state.hostSort.enabled && state.hostsPanelLive()
}

// noteHostRowHover records the host row the pointer rests on, or the focused
// row for keyboard navigation, and the box the card hangs off. It is called
// while the row is declared, before the page lays out.
func (state *State) noteHostRowHover(host Host, hostIndex int, box ui.Box, rowID, disclosure gfx.ID) {
	if !state.hostDetailAvailable() {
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

// A diagonal move between the button and its row crosses other rows. Restart
// the two timers while the pointer makes progress toward either destination.
func (details *hostDetailState) trackCardApproach() {
	page := ui.CurrentPage()
	pointer, previous := page.GetPointer(), details.pointer
	details.pointer = pointer
	if !details.open || details.hover.id == details.showing || !page.GetPointerIn() {
		return
	}
	card, anchor := details.panel, details.anchor
	distanceToAnchor := func(point gfx.Point) float32 {
		deltaX := max(anchor.X-point.X, point.X-anchor.Right(), 0)
		deltaY := max(anchor.Y-point.Y, point.Y-anchor.Bottom(), 0)
		return deltaX*deltaX + deltaY*deltaY
	}
	approachingCard := pointer.Y >= card.Y && pointer.Y < card.Bottom() &&
		(previous.X < pointer.X && pointer.X < card.X || previous.X > pointer.X && pointer.X >= card.Right())
	approachingAnchor := pointer.X >= min(anchor.X, card.X) && pointer.X < max(anchor.Right(), card.Right()) &&
		pointer.Y >= min(anchor.Y, card.Y) && pointer.Y < max(anchor.Bottom(), card.Bottom()) &&
		distanceToAnchor(pointer) < distanceToAnchor(previous)
	if approachingCard || approachingAnchor {
		details.leftAt = 0
		details.intent.Reset()
	}
}

// declareHostDetailPreview declares the hover card beside the host row the
// pointer rested on. It must be called while the page is declared, after the
// rows that recorded their boxes.
func (state *State) declareHostDetailPreview() {
	details := &state.hostDetail
	if !state.hostDetailAvailable() {
		details.dismiss()
		return
	}
	canvas := ui.Canvas()
	ref, anchor := details.current, details.currentBox
	hover, now := details.hover, canvas.Now()
	details.trackCardApproach()
	// Returning to the same row does not need another hover delay. Keep the
	// card through a button press too, even if the pointer temporarily leaves.
	copyID := hitHostDetailCopy.At(int(details.showing))
	onAnchor := hover.id == details.showing && canvas.Pressed().IsZero()
	keepOpen := details.showing != 0 && (onAnchor || canvas.Hovered() == hitHostDetailCard ||
		canvas.Hovered() == copyID || canvas.Pressed() == copyID)
	var candidate gfx.ID
	if !keepOpen && hover.id != 0 && canvas.Pressed().IsZero() && details.hoverBox.Valid() {
		candidate = hover.target
	}
	ready, wait := details.intent.Rest(candidate, time.Time{}.Add(now), hostDetailDelay)
	switch {
	case !ready.IsZero():
		ref, anchor = hover, details.hoverBox
		details.leftAt = 0
	case keepOpen:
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
	details.currentBox = anchor
	host := state.hosts[ref.index]
	details.prepare(canvas, state, host, state.windowRect())
	details.open = true
	// Beside a sidebar row the card sits straight to its right, centred on the
	// row. The offset clears the row slot's right inset plus the gap the sidebar
	// leaves to the card, as dbx does, with the arrow spanning that gap.
	spec := ui.PopoverSpec{
		Side: components.PopoverRight, Align: ui.Center, Offset: hostDetailSideGap + hostsPanelRowEndInset,
		Width: details.width, Padding: hostDetailPadding, Margin: hostDetailMargin,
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

// hostDetailFields is the allowlist shared by the preview and the ordinary
// clipboard. Only the preview uses the shortened version of the notes.
func (state *State) hostDetailFields(host Host, notes string) (fields [maxHostDetailFields]hostDetailField, count int) {
	m := &state.messages
	add := func(label, value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		fields[count] = hostDetailField{label: label, value: value}
		count++
	}
	// Labels can keep an older URL after the address is edited. Redact each
	// value independently, including URLs embedded in a custom label.
	if host.isWeb() {
		host.Label = hostDetailURLPassword.ReplaceAllString(host.Label, "${1}xxxxx@")
		host.Address = hostDetailURLPassword.ReplaceAllString(host.Address, "${1}xxxxx@")
	}
	add(m.FieldLabel, host.Label)
	add(m.CopyInfoFieldProtocol, state.hostProtocolTagLabel(host))
	add(m.FieldAddress, host.Address)
	if host.Port != 0 && host.Protocol != protocolSerial && !host.isLocal() {
		add(m.FieldPort, strconv.Itoa(int(host.Port)))
	}
	add(m.FieldUser, state.connectionCopyUsername(host))
	add(m.FieldTags, host.Tags)
	add(m.FieldHostNotes, notes)
	return fields, count
}

func (state *State) copyHostDetails(id uint32) {
	details := &state.hostDetail
	if !details.open || details.showing != id || !state.hostDetailAvailable() {
		return
	}
	host, ok := state.hostByID(id)
	if !ok {
		return
	}
	fields, count := state.hostDetailFields(host, normalizeHostNotes(host.Notes))
	lines := make([]string, count)
	for i, field := range fields[:count] {
		lines[i] = field.label + ": " + field.value
	}
	m := state.messages.HostsPanel
	state.writeClipboardText(strings.Join(lines, "\n"), func() {
		state.stopSecretClipboardClear()
		state.showActionInfo(m.CopyDetails, m.DetailsCopied)
	}, func(err error) {
		state.showActionFailure(m.CopyDetails, err, state.messages.ActionFeedback.ClipboardFailed)
	})
}

// prepare fills the card's fields and wraps their values for the available
// width. The card is content-sized within a minimum and maximum width.
func (details *hostDetailState) prepare(canvas *gfx.Canvas, state *State, host Host, viewport gfx.Rect) {
	theme := state.Theme()
	metrics := theme.Metrics
	details.fontSize = metrics.FontSizeS
	details.lineHeight = details.fontSize + 5
	details.columnGap = metrics.GapItem
	details.rowGap = hostDetailRowGap
	pad := hostDetailPadding + 1 // Popover's border also insets its children.

	details.fields, details.fieldCount = state.hostDetailFields(host, state.hostNotesTooltip(host))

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
	buttonWidth := components.BeginButton(canvas, theme, gfx.ID{}, gfx.Rect{}).
		XSmall().Height(hostDetailCopyHeight).WithIcon(lucideIcons[iconCopy]).
		SizeToFit(state.messages.HostsPanel.CopyDetails).BoundsWidth()
	contentWidth := max(buttonWidth, labelWidth+details.columnGap+valueWidth)
	maxWidth := min(hostDetailMaxWidth, max(viewport.Width-2*hostDetailMargin, 1))
	width := min(max(pad*2+contentWidth, hostDetailMinWidth), maxWidth)
	details.width = width
	details.labelWidth = labelWidth
	details.valueWidth = max(width-2*pad-labelWidth-details.columnGap, 1)

	// Leave the button on screen and reserve a line for each later field,
	// including notes, before wrapping a long value.
	maxHeight := max(viewport.Height-2*(hostDetailMargin+pad)-metrics.GapItem-hostDetailCopyHeight, 0)
	bodyHeight := float32(0)
	for i := 0; i < details.fieldCount; i++ {
		remaining := details.fieldCount - i - 1
		room := maxHeight - bodyHeight - float32(remaining)*(details.lineHeight+details.rowGap)
		details.lines[i] = canvas.WrapLines(details.lines[i][:0], details.fields[i].value,
			details.fontSize, gfx.WeightRegular, details.valueWidth, max(int(room/details.lineHeight), 1))
		bodyHeight += float32(max(len(details.lines[i]), 1)) * details.lineHeight
		if i+1 < details.fieldCount {
			bodyHeight += details.rowGap
		}
	}
	details.bodyHeight = min(bodyHeight, maxHeight)
}

func (state *State) declareHostDetailBody() {
	details := &state.hostDetail
	ui.Column().FillWidth().Gap(details.columnGap).Draw(details.draw).Children(func() {
		ui.Slot().FillWidth().Height(details.bodyHeight)
		label := state.messages.HostsPanel.CopyDetails
		ui.Button(label).HitWith(hitHostDetailCopy.At(int(details.showing)), label, gfx.HitOptions{SkipFocus: true}).
			Icon(lucideIcons[iconCopy]).Secondary().XSmall().FillWidth().Height(hostDetailCopyHeight).Shrink(0)
	})
}

func (state *State) drawHostDetailBody(d *ui.DrawContext) {
	details := &state.hostDetail
	canvas, theme := d.Canvas, state.Theme()
	// Include the padding and the gap above the button in the hover target.
	inset := max((details.width-d.Rect.Width)/2, 0)
	panel := d.Rect.Inset(gfx.All(-inset))
	details.panel = panel
	details.anchor = details.currentBox.Rect()
	canvas.HitWithOptions(hitHostDetailCard, panel, details.fields[0].value,
		gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	body := d.Rect
	body.Height = details.bodyHeight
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
	paintHostDetailArrow(canvas, panel, theme)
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
