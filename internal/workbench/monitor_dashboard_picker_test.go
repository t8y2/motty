//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// openPanelCreatorOverHosts is the new-panel dialog open over a catalog of
// hosts, painted through the driver with the platform's text measurement, the
// way the window paints it.
func openPanelCreatorOverHosts(t testing.TB, hosts int) (*State, *app.Driver, *gfx.Canvas) {
	t.Helper()
	state := hostsState(t, hosts)
	state.Click(hitDashboard)
	canvas := new(gfx.Canvas)
	driver, err := app.NewDriver(app.Config{
		Title: "Motty", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
	}, canvas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	state.openDashboardEditor(false)
	if err := driver.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalDashboard {
		t.Fatalf("panel dialog = %v", state.modal)
	}
	return state, driver, canvas
}

func paintedHostCards(canvas *gfx.Canvas) int {
	cards := 0
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitDashboardHostList {
			cards++
		}
	}
	return cards
}

// TestPanelCreatorPaintsQuicklyOverThousandsOfHosts guards the new-panel
// dialog's host picker. It laid out a card for every saved host in every paint
// and looked each selection up down the list, so over a few thousand hosts one
// repaint took seconds and the dialog hung as soon as it opened. The picker
// declares only the cards on screen; the rest stay reachable by scrolling and
// selectable from the select-all checkbox.
func TestPanelCreatorPaintsQuicklyOverThousandsOfHosts(t *testing.T) {
	state, driver, canvas := openPanelCreatorOverHosts(t, 8000)
	if cards := paintedHostCards(canvas); cards == 0 || cards >= len(state.hosts)/10 {
		t.Fatalf("the picker painted %d cards of %d hosts; want a screenful", cards, len(state.hosts))
	}
	if !hasPaintedText(canvas, "Host 0000") || hasPaintedText(canvas, "Host 7999") {
		t.Fatal("the picker does not start at the first host")
	}

	// Select every host; the checks are read for every card on each repaint.
	state.Click(hitDashboardSelectMatches)
	if len(state.dashboard.editor.selected) != len(state.hosts) {
		t.Fatalf("select all chose %d of %d hosts", len(state.dashboard.editor.selected), len(state.hosts))
	}
	started := time.Now()
	if err := driver.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(started)
	t.Logf("a panel dialog repaint over %d selected hosts took %v", len(state.hosts), elapsed)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("a panel dialog repaint over %d selected hosts took %v", len(state.hosts), elapsed)
	}
	full := false
	for _, hit := range canvas.Hits() {
		if hit.ID == hitDashboardSelectMatches {
			full = hit.Checked && !hit.Mixed
		}
	}
	if !full {
		t.Fatal("select all does not show every host chosen")
	}

	state.dashboard.editor.picker.list.ScrollToEnd()
	for range 2 {
		if err := driver.Resize(1400, 900); err != nil {
			t.Fatal(err)
		}
	}
	if !hasPaintedText(canvas, "Host 7999") {
		t.Fatal("the last host is not reachable by scrolling to the end")
	}
	last := state.hosts[len(state.hosts)-1]
	state.Click(hitDashboardHostList.At(int(last.ID)))
	if len(state.dashboard.editor.selected) != len(state.hosts)-1 {
		t.Fatal("clicking the last card did not take it out of the selection")
	}
}

// TestPanelPickerKeepsTheGroupInViewHeaderAtTheTop guards what the picker shows
// while it scrolls: a group's header stays over its cards, so a card on screen
// says which group it belongs to.
func TestPanelPickerKeepsTheGroupInViewHeaderAtTheTop(t *testing.T) {
	state, driver, canvas := openPanelCreatorOverHosts(t, 3000)
	groups := []string{"Production", "Staging", "Lab"}
	for index := range state.hosts {
		state.hosts[index].Group = groups[index%len(groups)]
	}
	for range 2 {
		if err := driver.Resize(1400, 900); err != nil {
			t.Fatal(err)
		}
	}
	area := state.dashboard.editor.bounds
	// Scroll into the second group, past its header's own place.
	list := &state.dashboard.editor.picker.list
	list.ScrollTo(len(state.dashboard.editor.picker.rows)/2, ui.ListCenter)
	for range 2 {
		if err := driver.Resize(1400, 900); err != nil {
			t.Fatal(err)
		}
	}
	rows := state.dashboard.editor.picker.rows
	first, _ := list.Visible()
	want := ""
	for row := first; row >= 0 && row < len(rows); row-- {
		if rows[row].header != "" {
			want = rows[row].header
			break
		}
	}
	if want == "" {
		t.Fatal("no group heads the cards on screen")
	}
	pinned := false
	for _, text := range canvas.Texts() {
		if text.Value == want && text.Bounds.Y >= area.Y-1 && text.Bounds.Y < area.Y+32 {
			pinned = true
		}
	}
	if !pinned {
		t.Fatalf("the header %q is not over the cards at the top of the picker", want)
	}
}

// BenchmarkPanelCreatorPaint is what a repaint of the open new-panel dialog
// costs over catalogs of different sizes, with half the hosts selected.
func BenchmarkPanelCreatorPaint(b *testing.B) {
	for _, hosts := range []int{100, 1000, 8000} {
		b.Run(fmt.Sprintf("hosts-%d", hosts), func(b *testing.B) {
			state, driver, _ := openPanelCreatorOverHosts(b, hosts)
			for _, host := range state.hosts[:hosts/2] {
				state.dashboard.editor.selected = append(state.dashboard.editor.selected, host.CatalogID)
			}
			if err := driver.Resize(1400, 900); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				if err := driver.Resize(1400, 900); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
