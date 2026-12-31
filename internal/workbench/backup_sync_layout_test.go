package workbench

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"

	"motty/internal/i18n"
)

// TestSyncActionsStayReadableAcrossLocalesAndNarrowWidths verifies that Sync
// now and Restore remote remain fully visible, unclipped, non-overlapping, and
// inside the Status card column across all supported locales, narrow window
// widths, and large interface text sizes — wrapping onto separate lines when
// they do not fit side by side, while staying on one line when they do.
func TestSyncActionsStayReadableAcrossLocalesAndNarrowWidths(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.sync = syncState{url: "https://example.invalid/data", manual: true}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupSync)
	defer state.setInterfaceTextSize(state.interfaceTextSize)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	ui, err := headless.Open(state.WindowConfig(app.Config{
		Title:     "Cloud sync",
		Width:     1400,
		Height:    900,
		Tree:      Tree(),
		Paint:     state.Paint,
		OnPointer: state.Pointer,
		OnKey:     state.Key,
		OnScroll:  state.Scroll,
	}), nil, headless.Options{Scale: 1})
	must(err)
	defer ui.Close()

	locales := []i18n.Language{i18n.Russian, i18n.English, i18n.Chinese, i18n.TraditionalChinese}
	sizes := [][3]int{
		{1400, 900, 14},
		{1400, 900, 18},
		{960, 640, 18},
		{820, 580, 14},
		{820, 580, 18},
		{720, 465, 18},
	}

	for _, lang := range locales {
		state.setLanguage(lang)
		wantNow := state.messages.Tools.SyncNow
		wantRestore := state.messages.Tools.SyncRestore
		for _, dims := range sizes {
			state.setInterfaceTextSize(interfaceTextSize(dims[2]))
			must(ui.Resize(dims[0], dims[1]))
			// Reset scroll to the top and step down until the sync status card's
			// auto-sync switch and action buttons are in view (extra cards below
			// it, such as the SFTP server section, can otherwise scroll past it).
			must(ui.Scroll(gfx.ScrollEvent{X: float32(dims[0]) * 0.75, Y: float32(dims[1]) * 0.6, DeltaY: -4000, Precise: true}))
			must(ui.Frame())
			must(ui.Rest())
			must(ui.Frame())

			window := gfx.Rect{Width: float32(dims[0]), Height: float32(dims[1])}
			var autoRight float32
			frame := ui.Snapshot()
			var nowHit, restoreHit gfx.Hit
			foundNow, foundRestore := false, false
			for step := 0; step <= 20; step++ {
				if step > 0 {
					must(ui.Scroll(gfx.ScrollEvent{X: float32(dims[0]) * 0.75, Y: float32(dims[1]) * 0.6, DeltaY: 120, Precise: true}))
					must(ui.Frame())
					must(ui.Rest())
					must(ui.Frame())
					frame = ui.Snapshot()
				}
				foundNow, foundRestore = false, false
				for _, h := range frame.Hits {
					if h.IsLabel || h.Bounds.Width <= 0 {
						continue
					}
					switch h.ID {
					case hitSyncAuto:
						if autoRight == 0 {
							autoRight = h.Bounds.X + h.Bounds.Width
						}
					case hitSyncNow:
						nowHit, foundNow = h, true
					case hitSyncRestore:
						restoreHit, foundRestore = h, true
					}
				}
				if autoRight > 0 && foundNow && foundRestore &&
					nowHit.Bounds.Y >= 40 && restoreHit.Bounds.Y >= 40 &&
					nowHit.Bounds.Y+nowHit.Bounds.Height <= window.Height-40 &&
					restoreHit.Bounds.Y+restoreHit.Bounds.Height <= window.Height-40 {
					break
				}
			}
			if autoRight == 0 {
				t.Fatalf("lang=%s w=%d size=%d: missing auto-sync switch reference edge", lang, dims[0], dims[2])
			}
			if !foundNow || !foundRestore {
				t.Fatalf("lang=%s w=%d size=%d: foundNow=%t foundRestore=%t", lang, dims[0], dims[2], foundNow, foundRestore)
			}
			if nowHit.Label != wantNow || restoreHit.Label != wantRestore {
				t.Fatalf("lang=%s w=%d size=%d: labels=(%q,%q) want=(%q,%q)", lang, dims[0], dims[2], nowHit.Label, restoreHit.Label, wantNow, wantRestore)
			}
			if rectsOverlap(nowHit.Bounds, restoreHit.Bounds) {
				t.Errorf("lang=%s w=%d size=%d: buttons overlap: now=%+v restore=%+v", lang, dims[0], dims[2], nowHit.Bounds, restoreHit.Bounds)
			}

			for _, h := range []gfx.Hit{nowHit, restoreHit} {
				if !rectContains(window, h.Bounds) {
					t.Errorf("lang=%s w=%d size=%d label=%q: hit %+v outside window %+v", lang, dims[0], dims[2], h.Label, h.Bounds, window)
				}
				if right := h.Bounds.X + h.Bounds.Width; right > autoRight+0.5 {
					t.Errorf("lang=%s w=%d size=%d label=%q: right edge %.1f exceeds column edge %.1f", lang, dims[0], dims[2], h.Label, right, autoRight)
				}
				fullText := false
				for _, x := range frame.Texts {
					if x.Value == h.Label && rectsOverlap(x.Bounds, h.Bounds) &&
						(!x.HasClip || rectContains(x.ClipOf, x.Bounds)) &&
						x.Bounds.X+x.Bounds.Width <= float32(dims[0]) {
						fullText = true
						break
					}
				}
				if !fullText {
					t.Errorf("lang=%s w=%d size=%d label=%q: text clipped or outside window (hit=%+v autoRight=%.1f)", lang, dims[0], dims[2], h.Label, h.Bounds, autoRight)
				}
			}

			// Positive case: at wide desktop width and 14 px, both buttons stay side by side.
			if dims[0] == 1400 && dims[2] == 14 {
				if math.Abs(float64(nowHit.Bounds.Y-restoreHit.Bounds.Y)) > 0.5 || nowHit.Bounds.X+nowHit.Bounds.Width > restoreHit.Bounds.X {
					t.Errorf("lang=%s w=1400 size=14: expected single row, got now=%+v restore=%+v", lang, nowHit.Bounds, restoreHit.Bounds)
				}
			}
			if state.sync.working || len(world.configs) != 0 {
				t.Fatalf("lang=%s w=%d size=%d: unexpected sync activity or config write", lang, dims[0], dims[2])
			}
		}
	}
}

// TestSyncActionsWrapAndKeepStatusDescriptionWithWideMetrics covers font
// metrics slightly wider than Windows (for example Linux Cyrillic glyphs at
// 14 px) and ensures the wrapped row still grows to show a long sync error.
func TestSyncActionsWrapAndKeepStatusDescriptionWithWideMetrics(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Russian)
	state.sync = syncState{
		url:    "https://example.invalid/data",
		manual: true,
	}
	state.syncFailed(errors.New(strings.Repeat("ошибка-синхронизации/", 6)))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupSync)
	defer state.setInterfaceTextSize(state.interfaceTextSize)

	for _, tc := range []struct {
		name  string
		width float32
		size  interfaceTextSize
	}{
		{name: "wide-18px", width: 1400, size: 18},
		{name: "narrow-14px", width: 820, size: 14},
		{name: "narrow-18px", width: 720, size: 18},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state.setInterfaceTextSize(tc.size)
			var canvas gfx.Canvas
			canvas.SetMeasurer(func(text string, size, _ float32) float32 {
				return float32(len([]rune(text))) * size * 0.72
			})
			state.Paint(&canvas, gfx.Size{Width: tc.width, Height: 3000})

			autoHit, ok := hitByID(&canvas, hitSyncAuto)
			if !ok {
				t.Fatal("missing auto-sync switch")
			}
			nowHit, ok := hitByID(&canvas, hitSyncNow)
			if !ok {
				t.Fatal("missing Sync now button")
			}
			restoreHit, ok := hitByID(&canvas, hitSyncRestore)
			if !ok {
				t.Fatal("missing Restore remote button")
			}
			autoRight := autoHit.Bounds.X + autoHit.Bounds.Width
			if rectsOverlap(nowHit.Bounds, restoreHit.Bounds) {
				t.Fatalf("buttons overlap: now=%+v restore=%+v", nowHit.Bounds, restoreHit.Bounds)
			}
			if restoreHit.Bounds.Y < nowHit.Bounds.Bottom() {
				t.Fatalf("expected wide-metric buttons to wrap onto two lines: now=%+v restore=%+v", nowHit.Bounds, restoreHit.Bounds)
			}
			for _, h := range []gfx.Hit{nowHit, restoreHit} {
				right := h.Bounds.X + h.Bounds.Width
				if right > autoRight+0.5 {
					t.Errorf("%q right edge %.1f exceeds column edge %.1f", h.Label, right, autoRight)
				}
				if math.Abs(float64(right-autoRight)) > 0.5 {
					t.Errorf("%q right edge %.1f is not aligned with column edge %.1f", h.Label, right, autoRight)
				}
			}
			var combined strings.Builder
			for _, text := range canvas.Texts() {
				combined.WriteString(text.Value)
			}
			if !strings.Contains(combined.String(), "ошибка-синхронизации/") {
				t.Fatal("sync error description is missing from the painted row")
			}
		})
	}
}
