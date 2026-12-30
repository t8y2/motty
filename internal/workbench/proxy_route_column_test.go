package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestProxyRouteColumnUsesAvailableWidth verifies that the jump-route page's
// path column uses the width left of the row: the hand-painted hop cards must
// fill the route slot down to its right inset, so a wide window never leaves
// the column's right side empty while the hop labels and addresses are cut
// (#4340). The narrow window still truncates, but with the column full, not
// with dead space beside the cards.
func TestProxyRouteColumnUsesAvailableWidth(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	jump := Host{ID: 101, CatalogID: "jump-101", Label: "cn-east-jump-01", Protocol: protocolSSH, Address: "192.168.100.201", Port: 2222}
	target := Host{ID: 102, CatalogID: "target-102", Label: "idc-gz-mysql-master-2503", Protocol: protocolSSH, Address: "192.168.100.202", Port: 22022}
	state.hosts = append(state.hosts, jump, target)
	for i := range state.hosts {
		state.hosts[i].finish()
	}
	state.proxies = []proxyRecord{{ID: 1, JumpID: jump.ID, TargetID: target.ID}}
	state.refreshProxies()
	state.setActiveSection(sectionProxies)

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	row, ok := canvas.HitBounds(hitProxyRowList.At(0))
	if !ok {
		t.Fatal("proxy row hit not found")
	}
	switchBounds, ok := canvas.HitBounds(hitProxyRowSwitchList.At(1))
	if !ok {
		t.Fatal("proxy row switch hit not found")
	}
	// The route slot begins where the fixed columns end and must stay inside
	// the row: the switch of the status column may not be pushed into it, and
	// the slot may not leave the row before its right edge.
	leading := state.proxyColumns[0].Width + state.proxyColumns[1].Width +
		state.proxyColumns[2].Width + state.proxyColumns[3].Width
	slot := gfx.Rect{
		X: row.X + leading, Y: row.Y,
		Width: state.proxyColumns[4].Width, Height: row.Height,
	}
	if slot.X <= switchBounds.X || slot.X+slot.Width > row.X+row.Width {
		t.Fatalf("route slot %v does not own the column between the status switch %v and the row's right edge %v", slot, switchBounds, row.X+row.Width)
	}

	route := &state.proxies[0]
	if len(route.hops) < 2 {
		t.Fatal("route has no hop chain")
	}
	// paintProxyHops draws one surfaceSoft card per hop inside the slot. The
	// cards must span the column down to its right inset: empty room beside
	// the last card is the truncation the issue reports.
	soft := state.pal.surfaceSoft.WithAlpha(0.55)
	var lastCardEnd float32
	cards := 0
	for _, rect := range canvas.Rectangles() {
		if rect.Color != soft || rect.Bounds.Height != 38 {
			continue
		}
		if rect.Bounds.Y < row.Y || rect.Bounds.Y+rect.Bounds.Height > row.Y+row.Height {
			continue
		}
		if rect.Bounds.X < slot.X || rect.Bounds.X+rect.Bounds.Width > slot.X+slot.Width+1 {
			continue
		}
		cards++
		if end := rect.Bounds.X + rect.Bounds.Width; end > lastCardEnd {
			lastCardEnd = end
		}
	}
	if cards < len(route.hops) {
		t.Fatalf("found %d hop cards in the route slot, want %d", cards, len(route.hops))
	}
	if lastCardEnd < slot.X+slot.Width-6-2 {
		t.Fatalf("hop cards end at %.1f but the route slot runs to %.1f: the path column leaves its right side empty", lastCardEnd, slot.X+slot.Width-6)
	}

	// Every hop's label and address is painted complete: the shared column
	// width leaves each card room enough for a normal IP and host name.
	for _, hop := range route.hops {
		for _, want := range []string{hop.Label, hop.Address} {
			found := false
			for _, text := range canvas.Texts() {
				if text.Value == want {
					found = true
				}
			}
			if !found {
				t.Errorf("route card truncated %q", want)
			}
		}
	}
}
