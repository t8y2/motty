package workbench

import (
	"math"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// KVM list columns: the name column always takes the remaining width, while the
// other columns are fixed and can be dragged by the user. This mirrors the
// Docker tools table: fitted columns shrink toward their minimums on narrow
// windows. Chosen widths are shared by every KVM window and saved with the
// workbench state so they survive reopening and restarting Motty.
const (
	kvmColumnName = iota
	kvmColumnCPU
	kvmColumnMemory
	kvmColumnNetwork
	kvmColumnDisk
	kvmColumnStatus
	kvmColumnSource
	kvmColumnNote
	kvmColumnCount
)

const kvmColumnGap = float32(12)

var (
	kvmColumnDefaults = [kvmColumnCount]float32{0, 64, 100, 120, 92, 88, 72, 80}
	kvmColumnMinimums = [kvmColumnCount]float32{120, 48, 70, 80, 64, 68, 56, 64}
)

type kvmTableColumnWidths struct {
	widths [kvmColumnCount]float32
	chosen bool
}

// kvmColumnWidths is the persisted preference: only the fixed columns the
// user changed are non-zero, and the name column always fills the remainder.
type kvmColumnWidths [kvmColumnCount]float32

func (c kvmTableColumnWidths) saved() kvmColumnWidths {
	if !c.chosen {
		return kvmColumnWidths{}
	}
	return kvmColumnWidths(c.widths)
}

func restoreKVMColumnWidths(saved kvmColumnWidths) kvmTableColumnWidths {
	var restored kvmTableColumnWidths
	for index := kvmColumnCPU; index < kvmColumnCount; index++ {
		width := saved[index]
		if math.IsNaN(float64(width)) || math.IsInf(float64(width), 0) || width <= 0 || width > 4096 {
			continue
		}
		restored.widths[index] = width
		restored.chosen = true
	}
	return restored
}

// kvmColumnGeometry is the displayed layout plus what a drag needs to map an
// effective (possibly compressed) width back to the preferred width the user
// chose. scale is the compression factor applied above the minimums.
type kvmColumnGeometry struct {
	widths   [kvmColumnCount]float32
	minimums [kvmColumnCount]float32
	scale    float32
}

// kvmColumnLayout returns the cell widths for available, which excludes the
// gaps between the columns. Surplus width always belongs to the name column.
func kvmColumnLayout(available float32, chosen kvmTableColumnWidths) [kvmColumnCount]float32 {
	return kvmColumnGeometryFor(available, chosen).widths
}

func kvmColumnGeometryFor(available float32, chosen kvmTableColumnWidths) kvmColumnGeometry {
	var g kvmColumnGeometry
	var preferred [kvmColumnCount]float32
	for index := kvmColumnCPU; index < kvmColumnCount; index++ {
		preferred[index] = kvmColumnDefaults[index]
		if chosen.chosen && chosen.widths[index] > 0 {
			preferred[index] = max(chosen.widths[index], kvmColumnMinimums[index])
		}
	}
	minimumSum := float32(0)
	total := float32(0)
	for index := kvmColumnCPU; index < kvmColumnCount; index++ {
		minimumSum += kvmColumnMinimums[index]
		total += preferred[index]
	}
	if available <= minimumSum {
		scale := max(available, 0) / max(total, 1)
		for index := kvmColumnCPU; index < kvmColumnCount; index++ {
			g.widths[index] = preferred[index] * scale
			g.minimums[index] = g.widths[index]
		}
		return g
	}
	limit := max(available-kvmColumnMinimums[kvmColumnName], minimumSum)
	scale := float32(1)
	if total > limit {
		surplus := total - minimumSum
		scale = max(limit-minimumSum, 0) / max(surplus, 1)
	}
	used := float32(0)
	for index := kvmColumnCPU; index < kvmColumnCount; index++ {
		g.widths[index] = kvmColumnMinimums[index] + (preferred[index]-kvmColumnMinimums[index])*scale
		g.minimums[index] = kvmColumnMinimums[index]
		used += g.widths[index]
	}
	g.widths[kvmColumnName] = max(available-used, 0)
	g.minimums[kvmColumnName] = min(kvmColumnMinimums[kvmColumnName], g.widths[kvmColumnName])
	g.scale = scale
	return g
}

type kvmColumnResize struct {
	handlers ui.Handlers
	draw     func(*ui.DrawContext)
	bounds   gfx.Rect
	widths   [kvmColumnCount]float32
	minimums [kvmColumnCount]float32
	columns  [kvmColumnCount]gfx.Rect
	dividers [kvmColumnCount - 1]gfx.Rect
	hits     [kvmColumnCount - 1]gfx.Rect
	ids      [kvmColumnCount - 1]gfx.ID
	labels   [kvmColumnCount - 1]string
	fits     [kvmColumnCount]float32
	// scale converts a preferred fixed width to this frame's effective width;
	// a drag is mapped back through it before it is stored.
	scale float32
	// fitPending is a double click waiting for the next paint to measure the
	// column from the canvas, as the Docker table does.
	fitPending bool
	fitDivider int
	dragging   bool
	divider    int
	grab       float32
	startX     float32
	moved      bool
	changed    bool
}

func (w *kvmWindow) ensureKVMColumns() {
	if w.columnResize.draw == nil {
		w.columnResize.draw = w.paintKVMColumnResize
		w.columnResize.handlers.Pointer = w.kvmColumnPointer
		w.columnResize.fitDivider = -1
	}
}

func (w *kvmWindow) kvmColumnComponent(canvas *gfx.Canvas, theme gfx.Theme) components.ColumnResize {
	r := &w.columnResize
	return components.BeginColumnResize(canvas, theme, r.bounds, r.widths[:]).
		Minimums(r.minimums[:]).Fits(r.fits[:]).Dividers(r.ids[:kvmColumnCount-1]).
		Gap(kvmColumnGap).HandleSize(8).OnReach()
}

func (w *kvmWindow) paintKVMColumnResize(d *ui.DrawContext) {
	r := &w.columnResize
	r.bounds = gfx.Rect{
		X: d.Rect.X + 14, Y: d.Rect.Y,
		Width: max(d.Rect.Width-28, 0), Height: d.Rect.Height,
	}
	available := max(r.bounds.Width-(kvmColumnCount-1)*kvmColumnGap, 0)
	geometry := kvmColumnGeometryFor(available, w.owner.kvmColumnWidths)
	r.widths, r.minimums, r.scale = geometry.widths, geometry.minimums, geometry.scale
	for index := 0; index+1 < kvmColumnCount; index++ {
		r.ids[index] = r.handlers.Parts().At(index)
		r.labels[index] = w.owner.messages.Tools.FilesResizeColumn
	}
	if r.fitPending {
		r.fitPending = false
		if r.fitDivider >= 0 && r.fitDivider+1 < kvmColumnCount {
			r.fits[r.fitDivider] = w.kvmColumnFitWidth(d.Canvas, r.fitDivider)
			if edit, ok := w.kvmColumnComponent(d.Canvas, *d.Theme).Fit(r.fitDivider); ok &&
				(edit.Left != r.widths[r.fitDivider] || edit.Right != r.widths[r.fitDivider+1]) {
				w.storeKVMColumnWidths(r.fitDivider, edit)
				r.changed = false
				w.saveKVMColumnWidthsAfterPaint()
			}
		}
	}
	w.kvmColumnComponent(d.Canvas, *d.Theme).Paint(r.columns[:], r.dividers[:], r.hits[:], r.labels[:])
}

// preferredColumnWidth inverts this frame's compression so a compressed
// display width never overwrites the width the user chose for a wide window.
func (w *kvmWindow) preferredColumnWidth(column int, effective float32) float32 {
	r := &w.columnResize
	if column == kvmColumnName || r.scale <= 0 || r.scale >= 1 {
		return effective
	}
	minimum := kvmColumnMinimums[column]
	effective = max(effective, minimum)
	return minimum + (effective-minimum)/r.scale
}

func (w *kvmWindow) storeKVMColumnWidths(divider int, edit components.ColumnResizeEdit) {
	chosen := &w.owner.kvmColumnWidths
	chosen.chosen = true
	r := &w.columnResize
	if divider == 0 {
		chosen.widths[kvmColumnCPU] = w.preferredColumnWidth(kvmColumnCPU, edit.Right)
		r.widths[kvmColumnName], r.widths[kvmColumnCPU] = edit.Left, edit.Right
	} else {
		chosen.widths[divider] = w.preferredColumnWidth(divider, edit.Left)
		chosen.widths[divider+1] = w.preferredColumnWidth(divider+1, edit.Right)
		r.widths[divider], r.widths[divider+1] = edit.Left, edit.Right
	}
	r.changed = true
	w.owner.invalidateKVMWindows()
}

func (w *kvmWindow) saveKVMColumnWidths() {
	if w.owner != nil {
		w.owner.save()
	}
}

func (w *kvmWindow) saveKVMColumnWidthsAfterPaint() {
	owner := w.owner
	if owner == nil {
		return
	}
	if owner.post != nil {
		owner.post(owner.save)
		return
	}
	owner.save()
}

func (state *State) invalidateKVMWindows() {
	for _, w := range state.kvmWindows {
		if w.window != nil {
			w.window.Invalidate()
		}
	}
}

func (w *kvmWindow) kvmColumnPointer(event gfx.PointerEvent) gfx.EventResult {
	r := &w.columnResize
	divider, ok := event.Target.In(r.handlers.Parts())
	if !ok || divider < 0 || divider+1 >= kvmColumnCount {
		return gfx.EventResult{}
	}
	switch event.Kind {
	case gfx.PointerDown:
		if event.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		if event.ClickCount >= 2 {
			r.dragging, r.fitPending, r.fitDivider, r.changed = false, true, divider, false
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		r.dragging, r.divider, r.changed = true, divider, false
		r.grab = event.X - r.dividers[divider].X
		r.startX, r.moved = event.X, false
	case gfx.PointerMove, gfx.PointerUp:
		if !r.dragging {
			return gfx.EventResult{}
		}
		if event.X != r.startX {
			r.moved = true
		}
		if r.moved {
			edit, valid := w.kvmColumnComponent(nil, gfx.Theme{}).Edit(r.divider, event.X-r.grab)
			if valid && (edit.Left != r.widths[r.divider] || edit.Right != r.widths[r.divider+1]) {
				w.storeKVMColumnWidths(r.divider, edit)
			}
		}
		if event.Kind == gfx.PointerUp {
			if r.changed {
				w.saveKVMColumnWidths()
			}
			r.dragging, r.moved, r.changed = false, false, false
		}
	case gfx.PointerExit:
		if r.dragging && r.changed {
			w.saveKVMColumnWidths()
		}
		r.dragging, r.moved, r.changed = false, false, false
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (w *kvmWindow) kvmColumnFitWidth(canvas *gfx.Canvas, column int) float32 {
	m, theme := w.owner.messages.KVM, w.owner.Theme()
	headers := [kvmColumnCount]string{m.Name, "CPU", m.MemoryLabel, m.Networks, m.Disks, m.Status, m.Source, m.Notes}
	size := theme.Metrics.FontSizeM
	longest := canvas.TextWidthWeight(headers[column], size, gfx.WeightMedium)
	end := min(len(w.filtered), 1000)
	for index := 0; index < end; index++ {
		vm := w.filtered[index]
		var text string
		switch column {
		case kvmColumnName:
			text = vm.Name
		case kvmColumnNote:
			text = w.vmNote(vm)
		case kvmColumnCPU:
			text = w.vmCPU(vm)
		case kvmColumnMemory:
			text = w.vmMemory(vm)
		case kvmColumnNetwork:
			text = w.vmNetwork(vm)
		case kvmColumnDisk:
			text = w.vmDisks(vm)
		case kvmColumnStatus:
			text = w.stateLabel(vm.State)
		case kvmColumnSource:
			text = vm.Source
		}
		longest = max(longest, canvas.TextWidth(text, size))
	}
	return longest + 16
}

func (w *kvmWindow) stateLabel(state string) string {
	if group := guestGroup(state); group > 0 {
		return w.filterLabel(group)
	}
	return state
}
