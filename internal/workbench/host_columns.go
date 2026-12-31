package workbench

import (
	"encoding/json"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	hostColumnHeaderHeight = float32(32)
	hostColumnGap          = float32(8)
	hostRowTagGap          = float32(5)
)

// Persist by field, not by visible position. Name fills the remaining space.
const (
	hostColName = iota
	hostColAddress
	hostColProtocol
	hostColTags
	hostColNotes
	hostColStatus
	hostColUser // Append only. Saved widths and fits use these indices.
	hostColCount
)

type hostColumnWidths [hostColCount]float32

// UnmarshalJSON reads a width list only when it names every column this build
// shows. The columns are append-only, so a list written before a column existed
// still lands in the array, but its absolute widths describe a header that is
// gone: a fit saved back then is replayed by layout on every paint, pinning
// those columns and crowding the user's later drags onto whatever column is
// left, so the list looked like it never remembered anything. Dropping such a
// list leaves the defaults, where a drag is again what the user sees.
//
// A longer list is dropped too, and on purpose: it was written by a build that
// shows more columns, so its positions do not name the same fields either.
func (w *hostColumnWidths) UnmarshalJSON(data []byte) error {
	var values []float32
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if len(values) != hostColCount {
		// A dropped list leaves the default layout, whatever the receiver held.
		*w = hostColumnWidths{}
		return nil
	}
	copy(w[:], values)
	return nil
}

type hostListColumns struct {
	chosen, widths, minimum  hostColumnWidths
	visible                  [hostColCount]int
	count                    int
	handlers                 ui.Handlers
	draw                     func(*ui.DrawContext)
	dividers                 [hostColCount - 1]gfx.Rect
	columns                  [hostColCount]gfx.Rect
	hits                     [hostColCount - 1]gfx.Rect
	dragging, fitPending     bool
	divider                  int
	startX                   float32
	startWidths, startChosen hostColumnWidths
	scale, startScale        float32
	fitted, startFitted      hostColumnWidths
}

// Widths include the trailing gutter. Fit a temporary copy so resizing the
// window or hiding a field never overwrites the user's preferred sizes.
func (c *hostListColumns) layout(width, lead float32, fields hostListFields, notes bool) {
	c.minimum = hostColumnWidths{lead + 170 + hostColumnGap, 90, 68, 68, 80, 86, 70}
	w := hostColumnWidths{0, min(max(width*.22, 150), 320) + hostColumnGap, 68,
		min(max(width*.15, 90), 190) + hostColumnGap, min(max(width*.12, 100), 190) + hostColumnGap, 112, min(max(width*.125, 90), 156)}
	enabled := [hostColCount]bool{true, fields.addressVisible(), fields.protocolVisible(), fields.tagsVisible(), fields.notesVisible() && notes, fields.statusVisible(), fields.userVisible()}
	remaining := width - c.minimum[hostColName]
	// Fall back to the account under the name before dropping other fields.
	for _, k := range [...]int{hostColStatus, hostColAddress, hostColProtocol, hostColTags, hostColNotes, hostColUser} {
		if !enabled[k] || remaining < c.minimum[k] {
			w[k] = 0
			if k == hostColStatus && enabled[k] {
				w[k] = hostConnectionLight
				c.minimum[k] = w[k]
				remaining -= w[k]
			}
			continue
		}
		remaining -= c.minimum[k]
		if c.chosen[k] > 0 {
			w[k] = min(max(c.chosen[k], c.minimum[k]), width)
		}
	}
	// Shrink toward the minimums before dropping any more columns.
	extra := float32(0)
	for k, size := range w {
		if size > 0 {
			extra += size - c.minimum[k]
		}
	}
	c.scale = 1
	if extra > remaining && extra > 0 {
		c.scale = max(0, remaining) / extra
	}
	w[hostColName] = width
	n := 1
	for _, k := range [...]int{hostColAddress, hostColUser, hostColProtocol, hostColTags, hostColNotes, hostColStatus} {
		if w[k] == 0 {
			continue
		}
		if c.scale < 1 {
			w[k] = c.minimum[k] + (w[k]-c.minimum[k])*c.scale
		}
		w[hostColName] -= w[k]
		if c.visible[n] != k {
			c.dragging, c.fitPending = false, false
		}
		c.visible[n] = k
		n++
	}
	if c.count != n {
		c.dragging, c.fitPending = false, false
	}
	w[hostColName] = max(w[hostColName], 0)
	c.count, c.widths = n, w
	for i, k := range c.visible[:c.count-1] {
		if c.fitted[k] > 0 {
			c.moveDivider(i, c.fitted[k]-c.widths[k], true)
		}
	}
}

func (state *State) declareHostColumns(room gfx.Rect) {
	list := &state.hostList
	c := &list.columns
	lead := hostRowLeadWidth(state.Theme())
	indent := float32(0)
	for _, entry := range state.hostTreeRows {
		if entry.Kind == hostTreeHost {
			indent = max(indent, float32(entry.Depth)*hostTreeIndent)
		}
	}
	notes := state.hostNotesColumnVisible()
	c.layout(list.rowWidth, lead+indent, state.hostFields, notes)
	m := state.messages.Tools
	labels := [hostColCount]string{m.HostFieldName, m.HostFieldAddress, m.HostFieldProtocol, m.HostFieldTags, m.HostFieldNotes, m.HostFieldStatus, state.messages.FieldUser}
	if c.fitPending {
		c.fitPending = false
		k := c.visible[c.divider]
		fit := state.hostColumnFit(ui.Canvas(), k, labels[k], lead)
		c.resize(c.divider, fit-c.widths[k], true)
		c.layout(list.rowWidth, lead+indent, state.hostFields, notes)
		ui.After(state.save)
	}
	ui.Stack().Absolute().Left(room.X).Top(room.Y - hostColumnHeaderHeight).Width(list.rowWidth).Height(hostColumnHeaderHeight).Children(func() {
		ui.Divider().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(state.pal.line)
		ui.Row().Fill().Items(ui.Center).Children(func() {
			for _, k := range c.visible[:c.count] {
				pad := float32(0)
				if k == hostColName {
					pad = min(lead, max(c.widths[k]-60, 0))
				}
				if c.widths[k] <= hostConnectionLight {
					continue
				}
				ui.Text(labels[k]).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).
					Width(max(c.widths[k]-pad-hostColumnGap, 0)).MarginSides(0, hostColumnGap, 0, pad).Shrink(0).Ellipsis()
			}
		})
		control := ui.Control(m.HostFields, &c.handlers).Fill().Draw(c.draw)
		control.HitWith(control.N().ID, m.HostFields, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	})
}

func (state *State) paintHostColumnDividers(d *ui.DrawContext) {
	c := &state.hostList.columns
	if c.count < 2 || c.widths[c.visible[1]] == hostConnectionLight {
		return
	}
	var widths hostColumnWidths
	var ids [hostColCount - 1]gfx.ID
	var labels [hostColCount - 1]string
	for i, k := range c.visible[:c.count] {
		widths[i] = c.widths[k]
		if i+1 < c.count {
			ids[i] = c.handlers.Parts().At(i)
			labels[i] = state.messages.Tools.FilesResizeColumn
		}
	}
	bounds := d.Rect
	bounds.X -= hostColumnGap / 2
	bounds.Y += 5
	bounds.Height -= 10
	components.BeginColumnResize(d.Canvas, *d.Theme, bounds, widths[:c.count]).Dividers(ids[:c.count-1]).HandleSize(10).
		Paint(c.columns[:], c.dividers[:], c.hits[:], labels[:])
}

// Both edits move the selected divider, pushing the next divider only when
// its neighbour reaches the minimum. A fit never moves a preceding divider.
func (c *hostListColumns) moveDivider(divider int, delta float32, fit bool) {
	left, right := c.visible[divider], c.visible[divider+1]
	if c.widths[right] == hostConnectionLight {
		return
	}
	transfer := func(from, to int, amount float32) float32 {
		move := min(amount, max(0, c.widths[from]-c.minimum[from]))
		if move > 0 {
			c.widths[from] -= move
			c.widths[to] += move
		}
		return amount - move
	}
	if delta < 0 {
		if fit {
			transfer(left, right, -delta)
			return
		}
		for i := divider; i >= 0 && delta < 0; i-- {
			delta = -transfer(c.visible[i], right, -delta)
		}
	} else {
		for _, k := range c.visible[divider+1 : c.count] {
			delta = transfer(k, left, delta)
		}
	}
}

func (c *hostListColumns) resize(divider int, delta float32, fit bool) {
	if !fit && delta == 0 {
		return
	}
	left := c.visible[divider]
	before := c.widths
	// A fit stores only its target. Replay it over the manual widths so the
	// neighbour's temporary share never becomes a saved preference. Subsequent
	// edits on a fitted row must not bake those temporary widths in either.
	c.moveDivider(divider, delta, fit)
	if fit {
		c.fitted[left] = c.widths[left]
		return
	}
	if before == c.widths || c.scale <= 0 {
		return
	}
	if c.fitted != (hostColumnWidths{}) {
		// A leftward drag can also push earlier dividers. Replay those
		// first, then stop the selected column at its new width.
		for _, k := range c.visible[:divider+1] {
			if k == left || before[k] != c.widths[k] {
				c.fitted[k] = c.widths[k]
			}
		}
		return
	}
	// Invert the layout's proportional compression only for edited fields.
	// Their combined surplus above the minimum stays constant.
	for _, k := range c.visible[1:c.count] {
		if c.widths[k] != before[k] {
			c.chosen[k] = c.minimum[k] + (c.widths[k]-c.minimum[k])/c.scale
		}
	}
}

func (state *State) hostColumnPointer(e gfx.PointerEvent) gfx.EventResult {
	c := &state.hostList.columns
	switch e.Kind {
	case gfx.PointerDown:
		i, ok := e.Target.In(c.handlers.Parts())
		if !ok || i < 0 || i+1 >= c.count || e.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		c.divider, c.startX = i, e.X
		c.startWidths, c.startChosen = c.widths, c.chosen
		c.startScale, c.startFitted = c.scale, c.fitted
		c.fitPending, c.dragging = e.ClickCount >= 2, e.ClickCount < 2
	case gfx.PointerMove, gfx.PointerUp:
		if !c.dragging {
			return gfx.EventResult{}
		}
		c.widths, c.chosen = c.startWidths, c.startChosen
		c.scale, c.fitted = c.startScale, c.startFitted
		c.resize(c.divider, e.X-c.startX, false)
		if e.Kind == gfx.PointerUp {
			c.dragging = false
			if c.chosen != c.startChosen || c.fitted != c.startFitted {
				state.save()
			}
		}
	case gfx.PointerExit:
		if c.dragging {
			c.chosen, c.fitted = c.startChosen, c.startFitted
		}
		c.dragging = false
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) resetHostColumnWidths() {
	state.hostList.columns.chosen = hostColumnWidths{}
	state.hostList.columns.fitted = hostColumnWidths{}
	state.save()
}

func (state *State) hostColumnFit(canvas *gfx.Canvas, k int, label string, lead float32) float32 {
	medium := func(s string) float32 { return canvas.TextWidthWeight(s, metrics.FontSizeS, gfx.WeightMedium) }
	width := medium(label)
	for _, entry := range state.hostTreeRows {
		if entry.Kind != hostTreeHost {
			continue
		}
		h := state.hosts[entry.HostIndex]
		switch k {
		case hostColName:
			name := canvas.TextWidthWeight(h.Label, metrics.FontSizeM, gfx.WeightSemibold)
			var sub float32
			if value, underName := state.hostListAccount(h); underName {
				sub = canvas.TextWidth(value, metrics.FontSizeS)
			}
			width = max(width, lead+float32(entry.Depth)*hostTreeIndent+max(name, sub))
		case hostColUser:
			if value, underName := state.hostListAccount(h); !underName {
				width = max(width, canvas.TextWidth(value, metrics.FontSizeS))
			}
		case hostColAddress:
			width = max(width, medium(h.target))
		case hostColProtocol:
			width = max(width, medium(state.hostProtocolTagLabel(h)))
		case hostColTags:
			total := float32(0)
			for tag := range strings.SplitSeq(h.Tags, ", ") {
				if total > 0 {
					total += hostRowTagGap
				}
				total += medium(tag)
			}
			width = max(width, total)
		case hostColNotes:
			width = max(width, canvas.TextWidth(hostNotesPreview(h.Notes), metrics.FontSizeS))
		}
	}
	return width + hostColumnGap + 1
}

// Keep the legacy protocol subtitle for a host without a login only
// when the protocol column is absent. It shares the account's privacy mask.
func (state *State) hostListAccount(h Host) (value string, underName bool) {
	if !state.hostFields.userVisible() {
		return "", false
	}
	w := state.hostList.columns.widths
	switch {
	case h.Protocol == protocolADB || h.Protocol == protocolWeb || h.Protocol == protocolLocal,
		h.Protocol == protocolRDP && h.User == "",
		h.Protocol == protocolSPICE && !h.ViaSSH,
		h.isDesktop() && !h.ViaSSH && h.User == "":
		if w[hostColProtocol] > 0 {
			return "", false
		}
		return state.hostSubtitle(h), true
	}
	return state.hostSubtitle(h), w[hostColUser] == 0
}
