package workbench

import (
	"sync/atomic"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/remotestats"
)

func TestConnectionStatsBarShowsTheCopyableAddressAndReading(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	sample := remotestats.Sample{
		CPUPercent:            1,
		MemoryUsedBytes:       1932735283,
		MemoryTotalBytes:      25125558681,
		ReceiveBytesPerSecond: 7066,
		SendBytesPerSecond:    4506,
	}
	details := remotestats.Details{
		CPUCount:    4,
		PrimaryDisk: "/",
		Disks:       []remotestats.Disk{{Path: "/", Used: 38556742410, Total: 207939940352, Percent: 19}},
	}
	state.connectionStats = true
	session.sessionLatency = &sessionLatency{}
	atomic.StoreInt64(&session.sessionLatency.rttMs, 223)
	atomic.StoreInt32(&session.sessionLatency.rttAvailable, 1)
	session.stats = &remoteStatsView{
		state: remoteStatsReady,
		panel: monitorView{sample: sample, data: details, haveDetails: true},
	}
	address := state.connectionStatsAddress(session)

	canvas, texts := paintAt(state, panelWide)
	if !contains(texts, address) {
		t.Fatalf("the bar does not show the copyable address %q: %v", address, texts)
	}
	for _, value := range []string{"1% (4C)", "1.8/23.4G", "35.9/193.7G (19%)", "4.4K/s", "6.9K/s", "223ms"} {
		if !contains(texts, value) {
			t.Fatalf("the bar does not show %q: %v", value, texts)
		}
	}
	for _, id := range []gfx.ID{
		hitConnectionStatsAddress.At(int(session.ID)),
		hitConnectionStatsCopy.At(int(session.ID)),
		hitConnectionStatsMetric.At(int(session.ID) * barMetricCount),
	} {
		if _, ok := hitByID(canvas, id); !ok {
			t.Fatalf("the bar is missing hit %v", id)
		}
	}

	copied := ""
	state.options.SetClipboardText = func(value string) error {
		copied = value
		return nil
	}
	state.Click(hitConnectionStatsCopy.At(int(session.ID)))
	if copied != address {
		t.Fatalf("copy wrote %q, want %q", copied, address)
	}

	state.connectionStats = false
	canvas, _ = paintAt(state, panelWide)
	if _, ok := hitByID(canvas, hitConnectionStatsAddress.At(int(session.ID))); ok {
		t.Fatal("the resource bar is still painted while its setting is off")
	}
	if _, ok := hitByID(canvas, hitConnectionStatsMetric.At(int(session.ID)*barMetricCount)); ok {
		t.Fatal("metric hits remain while the resource bar is off")
	}
}

// The old implementation reserved six metric cells before deciding how much
// room the address got, dropping the address at widths below about 230px. The
// element layout must retain it with its copy action at that size.
func TestConnectionStatsBarKeepsAddressAndActionsAtNarrowWidth(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	state.connectionStats = true
	session.stats = &remoteStatsView{state: remoteStatsReady, panel: monitorView{}}

	canvas, _ := paintAt(state, gfx.Size{Width: 240, Height: 700})
	for name, id := range map[string]gfx.ID{
		"address": hitConnectionStatsAddress.At(int(session.ID)),
		"copy":    hitConnectionStatsCopy.At(int(session.ID)),
	} {
		if _, ok := hitByID(canvas, id); !ok {
			t.Fatalf("a 240px bar lost its %s control", name)
		}
	}
	if _, ok := hitByID(canvas, hitConnectionStatsMetric.At(int(session.ID)*barMetricCount)); !ok {
		t.Fatal("a narrow bar lost even the first metric icon")
	}
}

func TestConnectionStatsBarStillOffersMetricsWithoutASampler(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	state.connectionStats = true
	session.stats = nil

	_, texts := paintAt(state, panelWide)
	if !contains(texts, "--") {
		t.Fatalf("an unsupported session painted no placeholder figures: %v", texts)
	}
}
