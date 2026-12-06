//go:build darwin || linux || windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// TestDashboardSimpleHostColumnDragsAndFits guards the simple table's host
// column. A long name that the table's default share truncates must carry its
// full text as a hint, a drag on the header divider must widen the column so
// the name is painted whole, and a double click must fit the column to the
// names again.
func TestDashboardSimpleHostColumnDragsAndFits(t *testing.T) {
	s := dashboardNativeFixture(t)
	s.dashboardPanel().Simple = true
	long := "prod-web-01 - 【信创】 - 核心业务生产服务器"
	s.hosts[0].Label = long
	view, err := headless.Open(s.WindowConfig(app.Config{
		Title: "Motty", Width: 1100, Height: 900, Tree: Tree(),
		Paint: s.Paint, OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut, OnScroll: s.Scroll, OnResize: s.Resize,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if view.HasText(long) {
		t.Fatal("the fixture's name already fits; the truncated case is not exercised")
	}

	hintID := hitDashboardHostLabel.At(int(s.hosts[0].ID))
	hint, ok := hitByIDSnapshot(view.Snapshot().Hits, hintID)
	if !ok || hint.Hint != long {
		t.Fatalf("a truncated host name has no full-text hint: %+v", hint)
	}
	if err := view.Move(hint.Bounds.X+hint.Bounds.Width/2, hint.Bounds.Y+hint.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if s.tooltip.Showing() != hintID {
		t.Fatal("hovering a truncated host name did not show its full text")
	}

	divider, ok := hitByIDSnapshot(view.Snapshot().Hits, hitDashboardSimpleDivider)
	if !ok {
		t.Fatal("the host column has no drag divider")
	}
	if divider.Role != gfx.RoleSeparator || divider.Cursor != gfx.PointerCursorResizeHorizontal {
		t.Fatalf("the host divider is not a column resize handle: %+v", divider)
	}
	x, y := divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x+300, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x+300, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !s.dashboard.simpleChosen {
		t.Fatal("dragging the divider did not choose a host column width")
	}
	if !view.HasText(long) {
		t.Fatal("a wider host column still truncates the name")
	}

	dragged := s.dashboard.simpleHost
	divider, ok = hitByIDSnapshot(view.Snapshot().Hits, hitDashboardSimpleDivider)
	if !ok {
		t.Fatal("the divider disappeared after the drag")
	}
	if err := view.DoubleClick(divider.Bounds.X+divider.Bounds.Width/2, divider.Bounds.Y+divider.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if s.dashboard.simpleHost >= dragged {
		t.Fatalf("fitting the column left it at %v, want it narrowed from %v", s.dashboard.simpleHost, dragged)
	}
	if !view.HasText(long) {
		t.Fatal("the fitted column truncates the name it was fitted to")
	}
}
