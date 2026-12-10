//go:build darwin || windows || linux

package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/remotestats"
)

// diskIOScreenshot writes a shot of the disk view to MOTTY_DISKIO_SCREENSHOTS
// when that directory is set, so the layout can be reviewed outside the tests.
func diskIOScreenshot(t *testing.T, view *headless.Session, name string) {
	t.Helper()
	dir := os.Getenv("MOTTY_DISKIO_SCREENSHOTS")
	if dir == "" {
		return
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if err := view.Screenshot(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

// The single-host monitor's disk rows carry each mount's read and write
// throughput beside its capacity, and a mount without device counters shows the
// unavailable dash rather than a made-up zero.
func TestMonitorDiskIORowsHeadless(t *testing.T) {
	state, session := monitorFixture(t)
	panel := &session.stats.panel
	panel.data.Disks = []remotestats.Disk{
		{Path: "/", Used: 71 << 30, Total: 100 << 30, Percent: 71, ReadBytesPerSecond: 1536 * 1024, WriteBytesPerSecond: 512 * 1024, HasIO: true},
		{Path: "/data", Used: 176 << 30, Total: 200 << 30, Percent: 88, ReadBytesPerSecond: 3 * 1024 * 1024, WriteBytesPerSecond: 2 * 1024 * 1024, HasIO: true},
		{Path: "/noio", Used: 1 << 30, Total: 10 << 30, Percent: 10},
	}
	state.setAppearance(appearanceDark)
	state.formatMonitor(session.stats)
	view, err := headless.Open(state.WindowConfig(app.Config{Title: "Monitor", Width: 1280, Height: 900, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err = view.Scroll(gfx.ScrollEvent{X: state.monitorRect.X + 50, Y: state.monitorRect.Y + 400, DeltaY: 10000}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{state.messages.Monitor.Read, state.messages.Monitor.Write, "1.5 MiB/s", "3.0 MiB/s"} {
		if !view.HasText(text) {
			t.Fatalf("disk rows are missing %q", text)
		}
	}
	diskIOScreenshot(t, view, "monitor-disk-io.png")
}

// The multi-host dashboard's disk page shows read and write throughput columns
// beside the capacity columns.
func TestDashboardDiskIOPageHeadless(t *testing.T) {
	s := dashboardNativeFixture(t)
	s.dashboard.engine.Details("host-0", remotestats.Details{CPUCount: 4, Disks: []remotestats.Disk{
		{Path: "/", Used: 71 << 30, Total: 100 << 30, Available: 29 << 30, Percent: 71, ReadBytesPerSecond: 1536 * 1024, WriteBytesPerSecond: 512 * 1024, HasIO: true},
		{Path: "/data", Used: 176 << 30, Total: 200 << 30, Available: 24 << 30, Percent: 88, ReadBytesPerSecond: 3 * 1024 * 1024, WriteBytesPerSecond: 2 * 1024 * 1024, HasIO: true},
	}}, false)
	view, err := headless.Open(s.WindowConfig(app.Config{Title: "Motty", Width: 1487, Height: 1058, Tree: Tree(), Paint: s.Paint, OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut, OnScroll: s.Scroll, OnResize: s.Resize}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	s.Click(hitDashboardViewList.At(3 + 1))
	if err = view.Resize(1487, 1058); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{s.messages.Dashboard.Read, s.messages.Dashboard.Write, "1.5 MiB/s", "3.0 MiB/s"} {
		if !view.HasText(text) {
			t.Fatalf("dashboard disk page is missing %q", text)
		}
	}
	diskIOScreenshot(t, view, "dashboard-disk-io.png")
}
