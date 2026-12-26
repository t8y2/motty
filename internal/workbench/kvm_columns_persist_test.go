package workbench

import (
	"sort"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/kvm"
)

func storedKVMColumnWidths(t *testing.T, options Options) kvmColumnWidths {
	t.Helper()
	entries, local, err := configstore.ReadOnly(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := joinState(entries, local[localKey])
	if err != nil {
		t.Fatal(err)
	}
	return saved.KVMColumnWidths
}

func TestKVMColumnWidthsPersistInSavedState(t *testing.T) {
	state, _, _, _ := liveSession(t)
	want := kvmTableColumnWidths{chosen: true, widths: [kvmColumnCount]float32{0, 90, 120, 160, 0, 0, 0, 0}}
	state.kvmColumnWidths = want
	saved := state.snapshot()
	if saved.KVMColumnWidths[kvmColumnCPU] != 90 || saved.KVMColumnWidths[kvmColumnMemory] != 120 || saved.KVMColumnWidths[kvmColumnNetwork] != 160 {
		t.Fatalf("saved widths %v", saved.KVMColumnWidths)
	}
	state.kvmColumnWidths = kvmTableColumnWidths{}
	state.restore(saved)
	if state.kvmColumnWidths != want {
		t.Fatalf("restored widths %+v, want %+v", state.kvmColumnWidths, want)
	}
}

func TestKVMColumnDragPersistsWidths(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	w := &kvmWindow{owner: state, rows: []kvm.VM{
		{ID: "11111111-2222-3333-4444-555555555555", Name: "guest", State: "running", Source: kvm.Libvirt, VCPU: 4, MaxMemoryKiB: 8 * 1024 * 1024},
	}}
	page := ui.NewPage(ui.PageConfig{Tree: &tree, Root: "kvm-column-persist-test", Theme: &state.theme, View: w.declare})
	defer page.Close()
	var canvas gfx.Canvas
	paint := func() {
		canvas = gfx.Canvas{}
		page.Paint(&canvas, gfx.Size{Width: 920, Height: 660})
	}
	separators := func() []gfx.Hit {
		var hits []gfx.Hit
		for _, candidate := range canvas.Hits() {
			if candidate.Label == state.messages.Tools.FilesResizeColumn && candidate.Role == gfx.RoleSeparator && !candidate.Block {
				hits = append(hits, candidate)
			}
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].Bounds.X < hits[j].Bounds.X })
		return hits
	}
	paint()
	hits := separators()
	if len(hits) != kvmColumnCount-1 {
		t.Fatalf("separators=%d want %d", len(hits), kvmColumnCount-1)
	}
	divider := hits[kvmColumnName]
	at := gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	event := func(kind gfx.PointerEventKind, x float32, clicks int) gfx.PointerEvent {
		return gfx.PointerEvent{Kind: kind, Button: gfx.PointerButtonPrimary, X: x, Y: at.Y, Target: divider.ID, ClickCount: clicks}
	}
	w.kvmColumnPointer(event(gfx.PointerDown, at.X, 1))
	w.kvmColumnPointer(event(gfx.PointerMove, at.X-20, 1))
	w.kvmColumnPointer(event(gfx.PointerUp, at.X-20, 1))
	if state.kvmColumnWidths.widths[kvmColumnCPU] != 84 {
		t.Fatalf("dragged CPU width %v", state.kvmColumnWidths.widths[kvmColumnCPU])
	}
	if saved := storedKVMColumnWidths(t, options); saved[kvmColumnCPU] != 84 {
		t.Fatalf("stored CPU width %v, want 84", saved[kvmColumnCPU])
	}
	reopened := newTestState(t, options)
	if reopened.kvmColumnWidths != state.kvmColumnWidths {
		t.Fatalf("reopened widths %+v, want %+v", reopened.kvmColumnWidths, state.kvmColumnWidths)
	}
	// Double-click fit also persists the fitted width.
	paint()
	divider = separators()[kvmColumnCPU]
	at = gfx.Point{X: divider.Bounds.X + divider.Bounds.Width/2, Y: divider.Bounds.Y + divider.Bounds.Height/2}
	w.kvmColumnPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: at.X, Y: at.Y, Target: divider.ID, ClickCount: 2})
	paint()
	canvas.RunAfterPaint()
	fitted := state.kvmColumnWidths.widths[kvmColumnCPU]
	if fitted >= 84 || fitted < kvmColumnMinimums[kvmColumnCPU] {
		t.Fatalf("fitted CPU width %v", fitted)
	}
	if saved := storedKVMColumnWidths(t, options); saved[kvmColumnCPU] != fitted {
		t.Fatalf("stored fitted CPU width %v, want %v", saved[kvmColumnCPU], fitted)
	}
}
