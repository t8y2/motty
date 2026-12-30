package workbench

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/backup"
	"motty/internal/i18n"
	"motty/internal/vault"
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

// While a sync or a restore is on its way, the settings page's sync row must
// say so; showing the old "last synced" time makes the page look stuck.
func TestSyncRunningShowsProgressOnSettingsPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.sync.url = "https://dav.example.invalid/backups"

	last := time.Date(2026, 12, 24, 9, 1, 2, 0, time.Local)
	state.sync.last = last
	if _, run := state.syncTexts(); run == state.messages.Tools.SyncWorking {
		t.Fatal("the row says a sync is running before one started")
	}

	state.sync.working = true
	if _, run := state.syncTexts(); run != state.messages.Tools.SyncWorking {
		t.Fatalf("run text while working = %q, want %q", run, state.messages.Tools.SyncWorking)
	}

	// The row goes back to the last synced time once the request has ended.
	state.sync.working = false
	state.sync.last = last.Add(time.Minute)
	_, run := state.syncTexts()
	if run == state.messages.Tools.SyncWorking || run == state.messages.Tools.SyncRunNever {
		t.Fatalf("run text after working = %q, want the last synced line", run)
	}
	want := fmt.Sprintf(state.messages.Tools.SyncRunLastFmt, last.Add(time.Minute).Local().Format("2006-01-02 15:04"))
	if run != want {
		t.Fatalf("run text after working = %q, want %q", run, want)
	}
}

// A restore talks to the server too: while it runs the row shows the working
// text even with a cached "last synced" line, and after it finishes it shows
// the new last synced time.
func TestSyncRestoreUpdatesSettingsPageStatus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.sync.url = "https://dav.example.invalid/backups"
	state.sync.working = true

	stale := time.Date(2026, 12, 24, 9, 1, 2, 0, time.Local)
	state.sync.last = stale
	state.sync.runFor = stale
	state.sync.runText = "last synced 2026-12-24 09:01"
	if _, run := state.syncTexts(); run != state.messages.Tools.SyncWorking {
		t.Fatalf("run text while restoring = %q, want %q", run, state.messages.Tools.SyncWorking)
	}

	document := backup.Document{Format: configFormat}
	state.finishSyncRestore(state.syncEpoch, document, `"v2"`, nil, false, backup.Document{})

	if state.sync.working {
		t.Fatal("the restore left the sync marked as working")
	}
	if state.sync.last.Equal(stale) {
		t.Fatal("the restore did not update the last synced time")
	}
	want := fmt.Sprintf(state.messages.Tools.SyncRunLastFmt, state.sync.last.Local().Format("2006-01-02 15:04"))
	if _, run := state.syncTexts(); run != want {
		t.Fatalf("run text after restore = %q, want %q", run, want)
	}
}

func TestSyncRestoreShowsProgressWhileCheckingVersions(t *testing.T) {
	release := make(chan struct{})
	finishLookup := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/gists/abcdef/commits" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-release:
			_, _ = io.WriteString(w, `[{"version":"new"},{"version":"old"}]`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer finishLookup()

	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.sync = syncState{kind: syncGist, gist: gistSettings{id: "abcdef", api: server.URL}, last: state.options.WallNow()}
	state.syncDelay = time.Hour
	for name, value := range map[string]string{gistTokenSecret: "test-token", backupPasswordSecret: "backup password"} {
		if err := state.secrets.vault.Set(name, value); err != nil {
			t.Fatal(err)
		}
	}
	state.stopSyncTimer()
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupSync)
	state.Click(hitSyncRestore)

	if _, run := state.syncTexts(); run != state.messages.Tools.SyncWorking {
		t.Fatalf("checking versions shows %q, want %q", run, state.messages.Tools.SyncWorking)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, id := range []gfx.ID{hitSyncRestore, hitSyncNow} {
		if hit, ok := hitByID(&canvas, id); !ok || !hit.Disabled {
			t.Errorf("sync action %v is actionable while checking versions", id)
		}
	}
	state.autoSync() // An automatic sync timer that came due during the lookup.
	finishLookup()
	waitUntil(t, state, "restore confirmation", func() bool {
		return state.form.title == state.messages.Tools.SyncRestoreTitle
	})
	if state.form.count != 1 {
		t.Fatal("the restore confirmation lost the older backup")
	}
	if _, run := state.syncTexts(); run == state.messages.Tools.SyncWorking {
		t.Fatalf("settings still show %q after version lookup completed", run)
	}
	if state.sync.timer == nil {
		t.Fatal("version lookup swallowed the scheduled automatic sync")
	}
}

func TestSyncRestoreFailureFollowsLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.sync = syncState{url: "https://dav.example.invalid/backups", manual: true}
	check := func(reason string) {
		t.Helper()
		want := fmt.Sprintf(state.messages.Tools.SyncRunFailedFmt, reason)
		if _, run := state.syncTexts(); run != want {
			t.Errorf("sync status = %q, want %q", run, want)
		}
	}
	future := backup.Document{Format: configFormat + 1}
	state.finishSyncRestore(state.syncEpoch, future, "", nil, false, backup.Document{})
	check(state.messages.Tools.BackupErrTooNew)
	state.setLanguage(i18n.Russian)
	literal := state.messages.Tools.BackupErrTooNew
	check(literal)

	// A service diagnostic may happen to match a translation.
	state.finishSyncRestore(state.syncEpoch, backup.Document{}, "", errors.New(literal), false, backup.Document{})
	state.setLanguage(i18n.English)
	check(literal)

	state.syncFailed(backup.ErrWrongPassword)
	check(state.messages.Tools.BackupErrWrong)
	state.setLanguage(i18n.Russian)
	check(state.messages.Tools.BackupErrWrong)
	state.syncFailed(&partialRestoreError{cause: vault.ErrKeyLost, secrets: true})
	check(fmt.Sprintf(state.messages.Tools.BackupSecretsFailedFmt, state.messages.VaultKeyLost))
	state.setLanguage(i18n.English)
	check(fmt.Sprintf(state.messages.Tools.BackupSecretsFailedFmt, state.messages.VaultKeyLost))

	state.sync.manual = false
	state.clickBackupSettings(hitSyncAuto)
	if _, run := state.syncTexts(); run != state.messages.Tools.SyncRunNever {
		t.Errorf("sync status after clearing failure = %q", run)
	}
}

func TestSyncLoginAndVersionFailuresFollowLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.sync = syncState{url: "https://dav.example.invalid/backups"}
	state.syncDelay = time.Hour
	defer state.stopSyncTimer()
	check := func(reason string) {
		t.Helper()
		want := fmt.Sprintf(state.messages.Tools.SyncRunFailedFmt, reason)
		if _, run := state.syncTexts(); run != want {
			t.Errorf("sync status = %q, want %q", run, want)
		}
	}

	// A background login without saved credentials leaves the status line alone.
	status := state.status
	state.autoSync()
	if state.status != status || state.sync.working {
		t.Fatal("quiet login changed the status line or started a request")
	}
	check(state.messages.Tools.SyncErrFields)
	state.setLanguage(i18n.Russian)
	check(state.messages.Tools.SyncErrFields)

	if message := state.runSyncRestore(&plainStore{}, "backup password", state.syncEpoch, "old"); message != "" {
		t.Fatal(message)
	}
	waitUntil(t, state, "version lookup failure", func() bool { return !state.sync.working })
	check(state.messages.Tools.SyncErrVersionsUnavailable)
	state.setLanguage(i18n.English)
	check(state.messages.Tools.SyncErrVersionsUnavailable)
}

func TestSyncRestoreShowsApplyFailureOnSettingsPage(t *testing.T) {
	for _, name := range []string{"unsupported backup", "partial restore"} {
		t.Run(name, func(t *testing.T) {
			options := testOptions(t)
			document := backup.Document{Format: configFormat + 1}
			if name == "partial restore" {
				// The config records can be restored, but a directory used
				// as the known-hosts file fails when its entries are merged.
				options.KnownHostsPath = t.TempDir()
				document = backup.Document{Format: configFormat, KnownHosts: "# restored trust records"}
			}
			state := newTestState(t, options)
			state.setLanguage(i18n.English)
			last := state.options.WallNow()
			state.sync = syncState{url: "https://dav.example.invalid/backups", last: last, working: true}

			state.finishSyncRestore(state.syncEpoch, document, `"v2"`, nil, false, backup.Document{})

			want := state.messages.Tools.BackupErrTooNew
			if name == "partial restore" {
				want = "knownhosts:"
			}
			_, run := state.syncTexts()
			if run == state.messages.Tools.SyncWorking || !strings.Contains(run, want) || !state.sync.last.Equal(last) {
				t.Fatalf("failed restore shows %q at %v, want error containing %q and the original sync time", run, state.sync.last, want)
			}
			if name == "partial restore" {
				_, detail, _ := strings.Cut(run, "knownhosts:")
				state.setLanguage(i18n.Russian)
				m := state.messages.Tools
				wantRun := fmt.Sprintf(m.SyncRunFailedFmt, fmt.Sprintf(m.BackupPartialRestoreFmt, "knownhosts:"+detail))
				if _, run := state.syncTexts(); run != wantRun {
					t.Errorf("partial restore after language change = %q, want %q", run, wantRun)
				}
			}
		})
	}
}
