package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// The automatic sync switch is only actionable once a sync service is set up:
// before that it must be disabled like Sync Now beside it, not look clickable
// and swallow the press.
func TestBackupAutoSyncSwitchDisabledUntilSyncConfigured(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupSync)

	paintAutoSwitch := func() gfx.Hit {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3000})
		hit, ok := hitByID(&canvas, hitSyncAuto)
		if !ok {
			t.Fatal("the auto sync switch is not on the backup sync page")
		}
		return hit
	}

	if hit := paintAutoSwitch(); !hit.Disabled {
		t.Fatal("the auto sync switch is actionable before a sync service is configured")
	}

	state.sync.url = "https://dav.example.invalid/backups"
	if hit := paintAutoSwitch(); hit.Disabled {
		t.Fatal("the auto sync switch stays disabled after a sync service is configured")
	}

	state.Click(hitSyncAuto)
	if !state.sync.manual {
		t.Fatal("clicking the enabled auto sync switch did not turn automatic syncing off")
	}
}
