package workbench

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	_ "modernc.org/sqlite"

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

func TestCloudSyncSettingsSaveRefusalPreservesLiveState(t *testing.T) {
	for _, mode := range []string{"auto-on", "auto-off", "notes-on", "notes-on-retry"} {
		for _, refuse := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/refuse=%t", mode, refuse), func(t *testing.T) {
				s := newTestState(t, testOptions(t))
				s.setLanguage(i18n.English)
				s.Click(hitSettings)
				s.selectSettingsCategory(settingsBackup)
				s.syncDelay = time.Hour
				s.syncRetryBase = time.Hour
				s.sync = syncState{url: "https://probe.invalid/", manual: mode == "auto-on"}
				s.syncScope = newSyncScope([]syncCategory{syncCategoryNotes})
				t.Cleanup(s.stopSyncTimer)
				if err := s.saveWithResult(); err != nil {
					t.Fatal(err)
				}
				s.stopSyncTimer()
				if mode == "auto-off" || mode == "notes-on-retry" {
					s.syncFailed(errors.New("probe-retry"))
				} else {
					s.syncFailed(backup.ErrWrongPassword)
				}
				initial := s.sync.timer
				t.Cleanup(func() {
					if initial != nil {
						initial.Stop()
					}
				})
				wantErr := s.sync.err
				wantRetries := s.sync.retries
				wantAutoBefore := !s.sync.manual
				wantNotesBefore := s.syncScope.allows(syncCategoryNotes)

				paint := func() *gfx.Canvas {
					var c gfx.Canvas
					s.Paint(&c, gfx.Size{Width: 1400, Height: 3000})
					return &c
				}
				paintedRow := func() string {
					s.selectSettingsTab(settingsTabBackupSync)
					c := paint()
					_, run := s.syncTexts()
					for _, txt := range c.Texts() {
						if txt.Value == run {
							return txt.Value
						}
					}
					t.Fatalf("sync status row not painted: %q", run)
					return ""
				}
				control := func() gfx.Hit {
					id := hitSyncAuto
					if mode == "notes-on" || mode == "notes-on-retry" {
						s.selectSettingsTab(settingsTabBackupScope)
						id = hitSyncCategories.At(slices.Index(syncCategories[:], syncCategoryNotes))
					} else {
						s.selectSettingsTab(settingsTabBackupSync)
					}
					h, ok := hitByID(paint(), id)
					if !ok || h.Disabled || h.Offscreen {
						t.Fatalf("control unavailable: found=%t disabled=%t offscreen=%t", ok, h.Disabled, h.Offscreen)
					}
					return h
				}

				beforeRow := paintedRow()
				if beforeRow == "" || beforeRow == s.messages.Tools.SyncRunNever {
					t.Fatalf("expected prior failure in row before click, got %q", beforeRow)
				}
				beforeHit := control()
				if refuse {
					s.pauseSave++
					defer func() { s.pauseSave-- }()
				}
				s.Click(beforeHit.ID)

				afterHit := control()
				afterRow := paintedRow()
				saved, _, err := loadState(s.options.StatePath)
				if err != nil || saved.Sync == nil {
					t.Fatalf("loadState: err=%v sync=%v", err, saved.Sync)
				}
				storeAuto := !saved.Sync.Manual
				storeNotes := newSyncScope(saved.SyncExcluded).allows(syncCategoryNotes)

				if refuse {
					if !s.sync.manual != wantAutoBefore || storeAuto != wantAutoBefore {
						t.Errorf("auto sync changed on refused save: live=%t store=%t want=%t", !s.sync.manual, storeAuto, wantAutoBefore)
					}
					if s.syncScope.allows(syncCategoryNotes) != wantNotesBefore || storeNotes != wantNotesBefore {
						t.Errorf("notes scope changed on refused save: live=%t store=%t want=%t", s.syncScope.allows(syncCategoryNotes), storeNotes, wantNotesBefore)
					}
					wantChecked := wantAutoBefore
					if mode == "notes-on" || mode == "notes-on-retry" {
						wantChecked = wantNotesBefore
					}
					if afterHit.Checked != wantChecked {
						t.Errorf("switch checked=%t after refused save, want %t", afterHit.Checked, wantChecked)
					}
					if s.sync.err != wantErr || s.sync.retries != wantRetries || afterRow != beforeRow {
						t.Errorf("failure state changed on refused save: err=%v retries=%d row=%q, want err=%v retries=%d row=%q",
							s.sync.err, s.sync.retries, afterRow, wantErr, wantRetries, beforeRow)
					}
					if s.sync.timer != initial {
						t.Errorf("timer replaced on refused save: got=%p want=%p", s.sync.timer, initial)
					}
					if initial != nil && !initial.Stop() {
						t.Error("original timer was stopped on refused save")
					}
					if initial == nil && s.sync.timer != nil {
						t.Error("new timer started on refused save")
					}
					return
				}

				wantAutoAfter := wantAutoBefore
				wantNotesAfter := wantNotesBefore
				switch mode {
				case "auto-on":
					wantAutoAfter = true
				case "auto-off":
					wantAutoAfter = false
				case "notes-on", "notes-on-retry":
					wantNotesAfter = true
				}
				if !s.sync.manual != wantAutoAfter || storeAuto != wantAutoAfter {
					t.Errorf("auto sync not saved: live=%t store=%t want=%t", !s.sync.manual, storeAuto, wantAutoAfter)
				}
				if s.syncScope.allows(syncCategoryNotes) != wantNotesAfter || storeNotes != wantNotesAfter {
					t.Errorf("notes scope not saved: live=%t store=%t want=%t", s.syncScope.allows(syncCategoryNotes), storeNotes, wantNotesAfter)
				}
				wantChecked := wantAutoAfter
				if mode == "notes-on" || mode == "notes-on-retry" {
					wantChecked = wantNotesAfter
				}
				if afterHit.Checked != wantChecked {
					t.Errorf("switch checked=%t after save, want %t", afterHit.Checked, wantChecked)
				}
				if s.sync.err != nil || s.sync.retries != 0 || afterRow != s.messages.Tools.SyncRunNever {
					t.Errorf("failure state not cleared after save: err=%v retries=%d row=%q, want nil/0/%q",
						s.sync.err, s.sync.retries, afterRow, s.messages.Tools.SyncRunNever)
				}
				switch mode {
				case "auto-off":
					if s.sync.timer != nil {
						t.Error("timer remained active after disabling automatic sync")
					}
					if initial != nil && initial.Stop() {
						t.Error("original timer was still active after disabling automatic sync")
					}
				case "auto-on", "notes-on":
					if s.sync.timer == nil || s.sync.timer == initial {
						t.Error("expected a new timer after enabling sync or notes")
					} else if !s.sync.timer.Stop() {
						t.Error("new timer was not active")
					}
				case "notes-on-retry":
					if s.sync.timer != initial {
						t.Errorf("retry timer changed unexpectedly: got=%p want=%p", s.sync.timer, initial)
					} else if initial != nil && !initial.Stop() {
						t.Error("existing timer was unexpectedly stopped")
					}
				}
			})
		}
	}
}

func TestCloudSyncAutoRefusalWithoutStoreOrOnConflict(t *testing.T) {
	t.Run("no store keeps live state without panicking", func(t *testing.T) {
		s := newTestState(t, testOptions(t))
		s.setLanguage(i18n.English)
		s.syncDelay = time.Hour
		s.syncRetryBase = time.Hour
		s.sync = syncState{url: "https://probe.invalid/", manual: false}
		probeRetry := errors.New("probe-retry")
		s.syncFailed(probeRetry)
		initial := s.sync.timer
		t.Cleanup(func() {
			if initial != nil {
				initial.Stop()
			}
			s.stopSyncTimer()
		})
		origStore, origBase := s.persisted.store, s.persisted.base
		s.persisted.store = nil
		s.persisted.base = nil
		t.Cleanup(func() {
			s.persisted.store = origStore
			s.persisted.base = origBase
		})

		s.Click(hitSyncAuto)

		if s.sync.manual || s.sync.err != probeRetry || s.sync.retries != 1 || s.sync.timer != initial {
			t.Fatalf("state changed without store: manual=%t err=%v retries=%d timer=%p (want %p)",
				s.sync.manual, s.sync.err, s.sync.retries, s.sync.timer, initial)
		}
		if initial == nil || !initial.Stop() {
			t.Fatal("original timer was stopped without store")
		}
	})

	t.Run("conflict keeps refreshed target manual preference", func(t *testing.T) {
		options := testOptions(t)
		first := newTestState(t, options)
		first.setLanguage(i18n.English)
		first.sync = syncState{id: "a", url: "https://first.invalid/", manual: true}
		next := syncState{id: "b", url: "https://second.invalid/", manual: false}
		first.syncInactive = []syncState{next}
		if err := first.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		other := newTestState(t, options)
		other.setLanguage(i18n.English)
		other.syncDelay = time.Hour
		t.Cleanup(other.stopSyncTimer)

		if err := first.commitSyncTargets(next, []syncState{first.sync}, nil); err != nil {
			t.Fatal(err)
		}
		// commitSyncTargets preserves previous.manual, so flip manual on the active
		// target explicitly to give the store (id="b", manual=false).
		first.sync.manual = false
		if err := first.saveWithResult(); err != nil {
			t.Fatal(err)
		}

		// other still thinks target "a" is manual=true; clicking hitSyncAuto
		// attempts (id="a", manual=false), hits ErrConflict against disk
		// (id="b", manual=false), and must keep the refreshed target's manual=false
		// instead of rolling back to stale manual=true.
		other.Click(hitSyncAuto)
		if other.sync.id != next.id || other.sync.manual {
			t.Fatalf("after conflict live sync = (id=%q manual=%t), want refreshed target (id=%q manual=false)",
				other.sync.id, other.sync.manual, next.id)
		}
		if err := other.saveWithResult(); err != nil {
			t.Fatalf("refreshed state did not match store: %v", err)
		}
		saved, _, err := loadState(options.StatePath)
		if err != nil || saved.Sync == nil || saved.Sync.ID != next.id || saved.Sync.Manual {
			t.Fatalf("unexpected store state: err=%v sync=%+v", err, saved.Sync)
		}
	})
}

func TestCloudSyncPreferenceCommandsPreserveStateOnRefusal(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprintf("sync_auto=%t", auto), func(t *testing.T) {
			s := newTestState(t, roundTripOptions(t))
			s.syncDelay = time.Hour
			s.syncRetryBase = time.Hour
			s.sync = syncState{url: "https://example.invalid/sync", manual: auto}
			t.Cleanup(s.stopSyncTimer)
			if err := s.saveWithResult(); err != nil {
				t.Fatal(err)
			}
			s.stopSyncTimer()
			if auto {
				s.syncFailed(backup.ErrWrongPassword)
			} else {
				s.syncFailed(errors.New("probe-retry"))
			}
			wantErr, wantRetries, wantRun := s.sync.err, s.sync.retries, s.sync.runText
			initial := s.sync.timer
			t.Cleanup(func() {
				if initial != nil {
					initial.Stop()
				}
			})
			s.pauseSave++
			defer func() { s.pauseSave-- }()

			row, found := roundTripRow(s, "sync_auto")
			if !found {
				t.Fatal("missing sync_auto setting")
			}
			commit, err := preparePreference(s, row, auto, t.Context())
			if err != nil || commit() {
				t.Fatalf("expected refused save for sync_auto=%t: err=%v", auto, err)
			}
			if s.sync.manual != auto || s.sync.err != wantErr || s.sync.retries != wantRetries || s.sync.runText != wantRun || s.sync.timer != initial {
				t.Fatalf("refused sync_auto=%t changed live state: manual=%t err=%v retries=%d run=%q timer=%p",
					auto, s.sync.manual, s.sync.err, s.sync.retries, s.sync.runText, s.sync.timer)
			}
			if initial != nil && !initial.Stop() {
				t.Fatal("original timer was stopped on refused save")
			}
		})
	}
	t.Run("sync_scope_notes=true", func(t *testing.T) {
		s := newTestState(t, roundTripOptions(t))
		s.syncDelay = time.Hour
		s.syncRetryBase = time.Hour
		s.sync = syncState{url: "https://example.invalid/sync", manual: false}
		s.syncScope = newSyncScope([]syncCategory{syncCategoryNotes})
		t.Cleanup(s.stopSyncTimer)
		if err := s.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		s.stopSyncTimer()
		s.syncFailed(errors.New("probe-retry"))
		wantErr, wantRetries, wantRun := s.sync.err, s.sync.retries, s.sync.runText
		initial := s.sync.timer
		t.Cleanup(func() {
			if initial != nil {
				initial.Stop()
			}
		})
		s.pauseSave++
		defer func() { s.pauseSave-- }()

		row, found := roundTripRow(s, "sync_scope_notes")
		if !found {
			t.Fatal("missing sync_scope_notes setting")
		}
		commit, err := preparePreference(s, row, true, t.Context())
		if err != nil || commit() {
			t.Fatalf("expected refused save for sync_scope_notes: err=%v", err)
		}
		if s.syncScope.allows(syncCategoryNotes) || s.sync.err != wantErr || s.sync.retries != wantRetries || s.sync.runText != wantRun || s.sync.timer != initial {
			t.Fatalf("refused sync_scope_notes changed live state: notes=%t err=%v retries=%d run=%q timer=%p",
				s.syncScope.allows(syncCategoryNotes), s.sync.err, s.sync.retries, s.sync.runText, s.sync.timer)
		}
		if initial == nil || !initial.Stop() {
			t.Fatal("original timer was stopped on refused save")
		}
	})
}

func TestCloudSyncAutoClickDoesNotBlockWindowWhileStoreLocked(t *testing.T) {
	t.Run("locked store stays responsive and preserves state", func(t *testing.T) {
		options := testOptions(t)
		s := newTestState(t, options)
		s.setLanguage(i18n.English)
		s.syncDelay = time.Hour
		s.syncRetryBase = time.Hour
		s.sync = syncState{url: "https://probe.invalid/", manual: false}
		t.Cleanup(s.stopSyncTimer)
		if err := s.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		s.stopSyncTimer()
		probeRetry := errors.New("probe-retry")
		s.syncFailed(probeRetry)
		initial := s.sync.timer
		t.Cleanup(func() {
			if initial != nil {
				initial.Stop()
			}
		})

		posted := make(chan func(), 8)
		s.post = func(fn func()) { posted <- fn }
		t.Cleanup(func() {
			s.settleSaves()
			s.post = nil
		})

		db, err := sql.Open("sqlite", options.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
		locked := true
		defer func() {
			if locked {
				_, _ = db.Exec("ROLLBACK")
			}
		}()

		start := time.Now()
		s.Click(hitSyncAuto)
		elapsed := time.Since(start)
		if elapsed >= time.Second {
			t.Fatalf("hitSyncAuto blocked the window thread for %v while config.db was locked", elapsed)
		}

		// Queue an unrelated navigation save while the exclusive lock is held;
		// it must stay non-blocking and must not flip manual when the lock clears.
		s.saveNavigation()

		// While the background write is still blocked on SQLite's busy timeout,
		// the window thread can keep painting and live state stays unchanged.
		var canvas gfx.Canvas
		s.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if s.sync.manual || s.sync.err != probeRetry || s.sync.retries != 1 || s.sync.timer != initial {
			t.Fatalf("state changed before async write completed: manual=%t err=%v retries=%d timer=%p",
				s.sync.manual, s.sync.err, s.sync.retries, s.sync.timer)
		}

		select {
		case fn := <-posted:
			fn()
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for locked async save failure")
		}
		if s.sync.manual || s.sync.err != probeRetry || s.sync.retries != 1 || s.sync.timer != initial {
			t.Fatalf("state changed after locked async save failed: manual=%t err=%v retries=%d timer=%p",
				s.sync.manual, s.sync.err, s.sync.retries, s.sync.timer)
		}
		if initial == nil || !initial.Stop() {
			t.Fatal("original timer was stopped after locked async save failed")
		}

		_, _ = db.Exec("ROLLBACK")
		locked = false
		s.settleSaves()
		saved, _, err := loadState(options.StatePath)
		if err != nil || saved.Sync == nil || saved.Sync.Manual {
			t.Fatalf("store changed after refused async click: err=%v sync=%+v", err, saved.Sync)
		}
	})

	t.Run("unlocked async click applies state after commit and survives navigation save", func(t *testing.T) {
		options := testOptions(t)
		s := newTestState(t, options)
		s.setLanguage(i18n.English)
		s.syncDelay = time.Hour
		s.syncRetryBase = time.Hour
		s.sync = syncState{url: "https://probe.invalid/", manual: false}
		t.Cleanup(s.stopSyncTimer)
		if err := s.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		s.stopSyncTimer()
		s.syncFailed(errors.New("probe-retry"))
		initial := s.sync.timer
		t.Cleanup(func() {
			if initial != nil {
				initial.Stop()
			}
		})

		posted := make(chan func(), 8)
		s.post = func(fn func()) { posted <- fn }
		t.Cleanup(func() {
			s.settleSaves()
			s.post = nil
		})

		s.Click(hitSyncAuto)
		s.saveNavigation()
		s.settleSaves()
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				goto drained
			}
		}
	drained:
		if !s.sync.manual || s.sync.err != nil || s.sync.retries != 0 || s.sync.timer != nil {
			t.Fatalf("async click did not apply after commit: manual=%t err=%v retries=%d timer=%p",
				s.sync.manual, s.sync.err, s.sync.retries, s.sync.timer)
		}
		if initial != nil && initial.Stop() {
			t.Fatal("original timer remained active after async disable committed")
		}
		saved, _, err := loadState(options.StatePath)
		if err != nil || saved.Sync == nil || !saved.Sync.Manual {
			t.Fatalf("store did not persist async toggle across navigation save: err=%v sync=%+v", err, saved.Sync)
		}
	})
}

func TestCloudSyncAutoConflictKeepsLiveAndDiskInSync(t *testing.T) {
	options := testOptions(t)
	a := newTestState(t, options)
	a.sync = syncState{id: "target", revision: 1, url: "https://demo.invalid/sync", manual: false}
	a.syncDelay = time.Hour
	t.Cleanup(a.stopSyncTimer)
	if err := a.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	b := newTestState(t, options)
	b.syncDelay = time.Hour
	t.Cleanup(b.stopSyncTimer)
	if b.sync.id != a.sync.id || b.sync.manual {
		t.Fatalf("unexpected second-window baseline: id=%q manual=%t", b.sync.id, b.sync.manual)
	}
	// Same target/revision, but a newer progress record than B's write baseline.
	a.sync.etag = "new-remote-version"
	a.sync.last = time.Now().UTC()
	if err := a.saveWithResult(); err != nil {
		t.Fatal(err)
	}

	posted := make(chan func(), 8)
	b.post = func(fn func()) { posted <- fn }
	t.Cleanup(func() {
		b.settleSaves()
		b.post = nil
	})
	b.Click(hitSyncAuto)
	b.settleSaves()
	saved, _, err := loadState(options.StatePath)
	if err != nil || saved.Sync == nil {
		t.Fatalf("load sync state: %+v %v", saved.Sync, err)
	}
	if b.sync.manual != saved.Sync.Manual {
		t.Fatalf("after concurrent sync progress: live manual=%t, stored manual=%t", b.sync.manual, saved.Sync.Manual)
	}
}

func TestCloudSyncAutoRollbackKeepsQueuedCommit(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.sync = syncState{id: "target", url: "https://demo.invalid/sync", manual: false}
	state.syncDelay = time.Hour
	t.Cleanup(state.stopSyncTimer)
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 8)
	state.post = func(fn func()) { posted <- fn }
	t.Cleanup(func() {
		state.settleSaves()
		state.post = nil
	})
	state.Click(hitSyncAuto)
	// The in-flight toggle can commit, but the synchronous caller's save is refused.
	state.pauseSave++
	ok := state.setSyncAuto(true)
	state.pauseSave--
	if ok {
		t.Fatal("second save unexpectedly succeeded")
	}
	saved, _, err := loadState(options.StatePath)
	if err != nil || saved.Sync == nil || !saved.Sync.Manual {
		t.Fatalf("queued disable did not commit: %+v %v", saved.Sync, err)
	}
	if state.sync.manual != saved.Sync.Manual {
		t.Fatalf("after refused second save: live manual=%t, stored manual=%t", state.sync.manual, saved.Sync.Manual)
	}
}

// The kept-backup count belongs to the services that keep version copies:
// WebDAV and S3 show the row, and the stepper changes the stored count.
func TestSyncKeepRowShowsOnlyForServicesThatKeepVersions(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupSync)

	hasRow := func() bool {
		t.Helper()
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3000})
		_, ok := hitByID(&canvas, hitSyncKeepValue)
		return ok
	}
	if hasRow() {
		t.Fatal("the kept-backup row shows without a sync service")
	}
	state.sync = syncState{url: "https://dav.example.invalid/backups"}
	if !hasRow() {
		t.Fatal("the kept-backup row is missing for WebDAV")
	}
	state.Click(hitSyncKeepMinus)
	if got := state.syncKeepCount(); got != versionKeep-1 {
		t.Fatalf("after decrementing: keep = %d, want %d", got, versionKeep-1)
	}
	state.Click(hitSyncKeepPlus)
	if got := state.syncKeepCount(); got != versionKeep {
		t.Fatalf("after incrementing back: keep = %d, want %d", got, versionKeep)
	}
	state.sync = syncState{kind: syncS3, s3: s3Settings{endpoint: "https://s3.example.invalid", bucket: "backups"}}
	if !hasRow() {
		t.Fatal("the kept-backup row is missing for S3")
	}
	state.sync = syncState{kind: syncGist, gist: gistSettings{}}
	if hasRow() {
		t.Fatal("the kept-backup row shows for GitHub Gist, which keeps its own revisions")
	}
}
