package workbench

import (
	"testing"
	"time"

	"motty/internal/i18n"
)

func TestLocalAndWSLFormScrollbarLayout(t *testing.T) {
	cases := []struct {
		name     string
		protocol hostProtocol
		width    int
		height   int
		details  bool
		wantBar  bool
	}{
		{"Local_split_advanced", protocolLocal, 1100, 720, false, true},
		{"Local_split_details_advanced", protocolLocal, 1440, 900, true, true},
		{"Local_short_details_advanced", protocolLocal, 900, 640, true, true},
		{"Local_compact_details_advanced", protocolLocal, 720, 1050, true, false},
		{"WSL_split_advanced", protocolWSL, 1280, 800, false, true},
		{"WSL_split_details_advanced", protocolWSL, 1440, 1050, true, true},
		{"WSL_short_details_advanced", protocolWSL, 900, 640, true, true},
		{"WSL_compact_details_advanced", protocolWSL, 720, 1100, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(i18n.Chinese)
			driver := modalEventDriverSize(t, state, tc.width, tc.height)
			state.openHostDialog()
			state.editor.setProtocol(tc.protocol)
			state.editor.detailsOpen = tc.details
			state.editor.advancedOpen = true
			if err := driver.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			barCount := snapshotHitCount(driver, hitHostFormScrollbar)
			if tc.wantBar {
				if barCount == 0 {
					t.Fatalf("expected scrollbar on constrained viewport %dx%d", tc.width, tc.height)
				}
				bar := paintedHit(t, driver, hitHostFormScrollbar)
				form := &state.editor.form
				for _, stop := range form.stops[:form.count] {
					if stop.area != hostStopBody || stop.id == hitHostFormScrollbar {
						continue
					}
					if rectsOverlap(stop.bounds, bar.Bounds) {
						t.Errorf("control %v (%v) overlaps scrollbar (%v)", stop.id, stop.bounds, bar.Bounds)
					}
				}
				return
			}
			if barCount != 0 {
				bar := paintedHit(t, driver, hitHostFormScrollbar)
				t.Fatalf("unexpected scrollbar (%v) when form fits %dx%d viewport", bar.Bounds, tc.width, tc.height)
			}
		})
	}
}
