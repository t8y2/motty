package workbench

import (
	"testing"
	"time"

	"motty/internal/remotetools"
)

func TestRemoteContainerHealthReadsDockerStatus(t *testing.T) {
	cases := map[string]string{
		"Up 2 hours (healthy)":            "healthy",
		"Up 2 hours (unhealthy)":          "unhealthy",
		"Up 5 minutes (health: starting)": "starting",
		"Up 2 hours (Paused)":             "",
		"Up 2 hours":                      "",
		"Exited (0) 3 days ago":           "",
	}
	for status, want := range cases {
		if got := remoteContainerHealth(status); got != want {
			t.Errorf("remoteContainerHealth(%q) = %q, want %q", status, got, want)
		}
	}
}

func TestFormatContainerNetRate(t *testing.T) {
	cases := map[uint64]string{
		0:       "0.0 B/s",
		512:     "512.0 B/s",
		12288:   "12.0 KB/s",
		1 << 21: "2.0 MB/s",
	}
	for value, want := range cases {
		if got := formatContainerNetRate(value); got != want {
			t.Errorf("formatContainerNetRate(%d) = %q, want %q", value, got, want)
		}
	}
}

func TestContainerNetRatesDifferencesCumulativeSamples(t *testing.T) {
	at := time.Unix(1000, 0)
	prev := map[string]remotetools.ContainerUsage{
		"web":     {ID: "web", NetIO: "1kB / 1kB"},
		"restart": {ID: "restart", NetIO: "5kB / 5kB"},
	}
	cur := map[string]remotetools.ContainerUsage{
		"web":     {ID: "web", NetIO: "3kB / 1kB"},
		"restart": {ID: "restart", NetIO: "0kB / 0kB"},
	}
	rates := containerNetRates(prev, at.Add(-2*time.Second), cur, at)
	if rates["web"] != 1024 {
		t.Errorf("web rate = %d, want 1024 (2kB over 2s)", rates["web"])
	}
	if _, ok := rates["restart"]; ok {
		t.Errorf("a counter that went backwards must not report a rate: %+v", rates)
	}
	if got := containerNetRates(nil, time.Time{}, cur, at); got != nil {
		t.Errorf("first sample without a baseline = %+v, want nil", got)
	}
}

func TestContainerTableShowsNetworkRateAndHealth(t *testing.T) {
	state, _, _ := openRemoteContainersDialog(t)
	waitFor(t, state, func() bool { return !state.remote.loading && len(state.remote.rows) == 2 })
	remoteToolsPaint(t, state)
	m := state.messages.Tools
	if got := state.remote.tableHeadings[6]; got != m.RemoteColNetwork {
		t.Fatalf("network heading = %q, want %q", got, m.RemoteColNetwork)
	}
	if got := state.remote.tableHeadings[7]; got != m.RemoteColHealth {
		t.Fatalf("health heading = %q, want %q", got, m.RemoteColHealth)
	}

	state.remote.containers = []remotetools.Container{
		{ID: "aaaaaaaaaaaa", Name: "web", State: "running", Status: "Up 2 hours (healthy)"},
		{ID: "bbbbbbbbbbbb", Name: "worker", State: "running", Status: "Up 5 minutes (health: starting)"},
		{ID: "cccccccccccc", Name: "idle", State: "running", Status: "Up 1 hour"},
		{ID: "dddddddddddd", Name: "bad", State: "running", Status: "Up 1 hour (unhealthy)"},
	}
	state.remote.containerUsage = map[string]remotetools.ContainerUsage{
		"aaaaaaaaaaaa": {ID: "aaaaaaaaaaaa"},
	}
	state.remote.netRate = map[string]uint64{"aaaaaaaaaaaa": 12288}
	state.rebuildRemoteRows()
	canvas := remoteToolsPaint(t, state)

	web := containerRowByKey(t, state, "aaaaaaaaaaaa")
	if web.cells[6] != "12.0 KB/s" || web.health != "healthy" || web.cells[7] != m.RemoteHealthHealthy {
		t.Fatalf("web row = cells %q, health %q", web.cells, web.health)
	}
	if !remoteCanvasHasText(canvas, "12.0 KB/s") {
		t.Error("the network rate was not drawn")
	}
	if got := containerRowByKey(t, state, "bbbbbbbbbbbb").cells[7]; got != m.RemoteHealthStarting {
		t.Errorf("starting health = %q, want %q", got, m.RemoteHealthStarting)
	}
	if got := containerRowByKey(t, state, "cccccccccccc").cells[7]; got != m.RemoteHealthNone {
		t.Errorf("no-healthcheck label = %q, want %q", got, m.RemoteHealthNone)
	}
	if got := containerRowByKey(t, state, "dddddddddddd").cells[7]; got != m.RemoteHealthUnhealthy {
		t.Errorf("unhealthy label = %q, want %q", got, m.RemoteHealthUnhealthy)
	}
	// A container without a second sample shows a dash rather than a fake zero.
	if got := containerRowByKey(t, state, "bbbbbbbbbbbb").cells[6]; got != "—" {
		t.Errorf("missing network sample = %q, want a dash", got)
	}
}
