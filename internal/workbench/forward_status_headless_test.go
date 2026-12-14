//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func TestForwardStatusBadges(t *testing.T) {
	for _, theme := range []struct {
		name string
		mode appearance
	}{
		{"light", appearanceLight},
		{"dark", appearanceDark},
	} {
		t.Run(theme.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(i18n.English)
			state.setAppearance(theme.mode)
			state.activeSection = sectionForwards
			state.messages.ProxyRunning = "Proxy is running"
			messages, pal := state.messages, state.pal
			traffic := "2 active · 8 accepted · 1024 B up · 4096 B down"
			const connectionError = "Connection refused by the destination"
			rows := []struct {
				name   string
				status forwardStatus
				label  string
				color  gfx.Color
				detail string
			}{
				{"Database", forwardRunning, messages.ForwardRunning, pal.success, traffic},
				{"Metrics", forwardWaiting, messages.ForwardWaiting, pal.warning, ""},
				{"Preview", forwardStarting, messages.ForwardStarting, pal.warning, ""},
				{"Cache", forwardRunningError, messages.ForwardRunningError, pal.danger, connectionError},
				{"Admin", forwardStoppedError, messages.ForwardStoppedError, pal.danger, "Address already in use"},
				{"Staging", forwardStopped, messages.ForwardStopped, pal.muted, ""},
				{"Legacy", forwardHostUnavailable, messages.ForwardHostUnavailable, pal.danger, ""},
			}
			for index, row := range rows {
				state.forwards = append(state.forwards, forwardRecord{
					ID:     uint32(index + 1),
					Label:  row.name,
					status: row.status,
					detail: row.detail,
					cells:  [4]string{row.name, "Production", fmt.Sprintf("127.0.0.1:%d", 9000+index), "127.0.0.1:8080"},
				})
			}
			state.selectedForwardID = state.forwards[0].ID
			state.refreshForwardCount()

			view := openWorkbenchSession(t, state)
			if err := view.Rest(); err != nil {
				t.Fatal(err)
			}
			snapshot := view.Snapshot()
			problems := headless.CheckLayout(snapshot)
			if len(problems) != 0 {
				t.Errorf("forward page layout: %+v", problems)
			}
			bottom := float32(0)
			for _, row := range rows {
				count := 0
				for _, text := range snapshot.Texts {
					if text.Value == row.label {
						count++
						bottom = max(bottom, text.Bounds.Y+text.Bounds.Height)
						if text.Style.Color != row.color {
							t.Errorf("%q color = %v, want %v", row.label, text.Style.Color, row.color)
						}
					}
				}
				if count != 1 {
					t.Errorf("%q appears %d times, want once", row.label, count)
				}
			}
			details := 0
			for _, text := range snapshot.Texts {
				if text.Value == traffic {
					details++
					if text.Bounds.Y < bottom {
						t.Errorf("connection statistics appear in the rows at %v", text.Bounds)
					}
				}
			}
			if details != 1 {
				t.Errorf("connection statistics appear %d times, want once", details)
			}
			if _, ok := textBoundsFromSnapshot(snapshot, connectionError); ok {
				t.Error("unselected forward shows its connection error")
			}
			t.Logf("%dx%d, %d status badges, %d layout problems", snapshot.Width, snapshot.Height, len(rows), len(problems))
			if dir := os.Getenv("MOTTY_FORWARD_SCREENSHOTS"); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := view.Screenshot(filepath.Join(dir, "forward-status-"+theme.name+".png")); err != nil {
					t.Fatal(err)
				}
			}
			if err := view.ClickLabel("Cache"); err != nil {
				t.Fatal(err)
			}
			snapshot = view.Snapshot()
			if bounds, ok := textBoundsFromSnapshot(snapshot, connectionError); !ok || bounds.Y < bottom {
				t.Errorf("selected forward is missing its connection error in the footer: %v", bounds)
			}
			if _, ok := textBoundsFromSnapshot(snapshot, traffic); ok {
				t.Error("footer still shows the previous forward's connection statistics")
			}
		})
	}
}
