//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func openProxyBatchFromHostMenuOverHosts(t testing.TB, hosts, existingRoutes int) (*State, *app.Driver, *gfx.Canvas) {
	t.Helper()
	state := hostsState(t, hosts)
	if existingRoutes > 0 {
		jumpID := state.hosts[0].ID
		for i := 2; i < len(state.hosts) && len(state.proxies) < existingRoutes; i++ {
			state.proxies = append(state.proxies, proxyRecord{
				ID:       state.nextProxyID,
				TargetID: state.hosts[i].ID,
				JumpID:   jumpID,
			})
			state.nextProxyID++
		}
		state.refreshProxies()
	}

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

	target := state.hosts[1]
	state.hostMenu = hostMenu{open: true, host: target.ID, at: gfx.Point{X: 300, Y: 250}}
	chooseMenu(t, state, hitHostMenuSetJump)
	if state.modal != modalProxyBatchAssociate {
		t.Fatalf("after hitHostMenuSetJump: modal=%v, want modalProxyBatchAssociate", state.modal)
	}
	return state, driver, canvas
}

func paintedBatchCandidateRows(canvas *gfx.Canvas) int {
	rows := 0
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitProxyBatchCheckList {
			rows++
		}
	}
	return rows
}

// TestProxyBatchDialogPaintsQuicklyOverThousandsOfHosts guards the host-menu
// "Associate Jump Host..." dialog (modalProxyBatchAssociate). It previously
// declared a row for every saved host and scanned all routes for cycle and
// existing-route checks on every repaint, hanging the UI for seconds over
// thousands of hosts.
func TestProxyBatchDialogPaintsQuicklyOverThousandsOfHosts(t *testing.T) {
	state, driver, canvas := openProxyBatchFromHostMenuOverHosts(t, 8000, 2000)

	started := time.Now()
	if err := driver.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	firstElapsed := time.Since(started)
	t.Logf("first batch dialog paint over %d hosts + %d routes took %v (painted %d rows)",
		len(state.hosts), len(state.proxies), firstElapsed, paintedBatchCandidateRows(canvas))

	if rows := paintedBatchCandidateRows(canvas); rows == 0 || rows >= len(state.hosts)/10 {
		t.Fatalf("the batch dialog painted %d rows of %d hosts; want a screenful", rows, len(state.hosts))
	}
	if !hasPaintedText(canvas, "Host 0001") || hasPaintedText(canvas, "Host 7999") {
		t.Fatal("the batch candidate list does not start at the first candidate")
	}

	// Select every eligible host and verify repaint stays fast.
	state.Click(hitProxyBatchCheckAll)
	if got, want := len(state.proxyBatch.selected), len(state.hosts)-1; got != want {
		t.Fatalf("select all chose %d hosts, want %d", got, want)
	}
	started = time.Now()
	if err := driver.Resize(1400, 900); err != nil {
		t.Fatal(err)
	}
	repaintElapsed := time.Since(started)
	t.Logf("batch dialog repaint over %d hosts + %d routes took %v", len(state.hosts), len(state.proxies), repaintElapsed)
	if repaintElapsed > 500*time.Millisecond {
		t.Fatalf("batch dialog repaint over %d hosts + %d routes took %v", len(state.hosts), len(state.proxies), repaintElapsed)
	}

	// Scroll to the end and toggle the last candidate out of the selection.
	state.proxyBatch.list.ScrollToEnd()
	for range 2 {
		if err := driver.Resize(1400, 900); err != nil {
			t.Fatal(err)
		}
	}
	if !hasPaintedText(canvas, "Host 7999") {
		t.Fatal("the last candidate is not reachable by scrolling to the end")
	}
	lastIdx := len(state.proxyBatch.candidates) - 1
	lastHost := state.proxyBatch.candidates[lastIdx].Host
	state.Click(hitProxyBatchCheckList.At(lastIdx))
	if state.proxyBatch.selected[lastHost.ID] {
		t.Fatalf("clicking last candidate %q did not toggle it off", lastHost.Label)
	}

	// Filtering returns the list to the top and shows only the matching host.
	state.proxyBatch.query.Insert("Host 7999")
	for range 2 {
		if err := driver.Resize(1400, 900); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(state.proxyBatch.candidates); got != 1 {
		t.Fatalf("filtered candidates = %d, want 1", got)
	}
	if !hasPaintedText(canvas, "Host 7999") {
		t.Fatal("filtered candidate Host 7999 is not painted")
	}
}

// TestProxyBatchAssociateSubmitsQuicklyOverThousandsOfHosts guards batch
// submission and route refresh when associating thousands of hosts at once.
func TestProxyBatchAssociateSubmitsQuicklyOverThousandsOfHosts(t *testing.T) {
	state := hostsState(t, 4000)
	jump1 := state.hosts[0].ID
	jump2 := state.hosts[1].ID

	// Seed 1,000 existing routes to jump1, plus jump2 -> jump1 so jump1 is an
	// ancestor of jump2 (associating jump1 under jump2 must be rejected as a cycle).
	targets := make([]uint32, 0, 2000)
	for i := 2; i < 1002; i++ {
		state.proxies = append(state.proxies, proxyRecord{
			ID:       state.nextProxyID,
			TargetID: state.hosts[i].ID,
			JumpID:   jump1,
		})
		state.nextProxyID++
	}
	state.proxies = append(state.proxies, proxyRecord{
		ID:       state.nextProxyID,
		TargetID: jump2,
		JumpID:   jump1,
	})
	state.nextProxyID++
	state.refreshProxies()

	// Try to associate 2,000 hosts (1,000 existing + 999 new + 1 cycle jump1) to jump2.
	targets = append(targets, jump1)
	for i := 2; i < 2001; i++ {
		targets = append(targets, state.hosts[i].ID)
	}

	started := time.Now()
	added, updated := state.batchAssociateProxies(jump2, targets, true, false, "")
	elapsed := time.Since(started)
	t.Logf("batchAssociateProxies over %d targets took %v (added=%d updated=%d)", len(targets), elapsed, added, updated)
	if added != 999 || updated != 1000 {
		t.Fatalf("batchAssociateProxies = (added=%d, updated=%d), want (999, 1000)", added, updated)
	}
	if _, hasCycle := state.proxyRouteForTarget(jump1); hasCycle {
		t.Fatal("cycle route for jump1 was unexpectedly created")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("batchAssociateProxies over %d targets took %v", len(targets), elapsed)
	}
}

// BenchmarkProxyBatchDialogPaint measures repaint cost of the open batch
// jump-host association dialog across catalog sizes.
func BenchmarkProxyBatchDialogPaint(b *testing.B) {
	size := gfx.Size{Width: 1400, Height: 900}
	for _, hosts := range []int{100, 1000, 8000} {
		b.Run(fmt.Sprintf("hosts-%d", hosts), func(b *testing.B) {
			state := hostsState(b, hosts)
			state.openProxyBatchAssignForSelectedHosts([]uint32{state.hosts[1].ID})
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
		})
	}
}
