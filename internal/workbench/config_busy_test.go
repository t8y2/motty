//go:build !js

package workbench

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkbenchConfigLockHelper(t *testing.T) {
	mode := os.Getenv("MOTTY_WB_TEST_LOCK_MODE")
	path := os.Getenv("MOTTY_WB_TEST_LOCK_PATH")
	if mode == "" || path == "" {
		return
	}
	ctx := context.Background()
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	var dsn string
	switch mode {
	case "shared":
		dsn = "file://" + slashed + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	case "exclusive":
		dsn = "file://" + slashed + "?_pragma=busy_timeout(5000)"
	default:
		t.Fatalf("unknown mode %q", mode)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if mode == "shared" {
		if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
			t.Fatal(err)
		}
		var uv int
		if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&uv); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Println("LOCKED")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	_, _ = conn.ExecContext(ctx, "ROLLBACK")
}

func holdWorkbenchConfigLock(t *testing.T, path, mode string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWorkbenchConfigLockHelper$")
	cmd.Env = append(os.Environ(), "MOTTY_WB_TEST_LOCK_MODE="+mode, "MOTTY_WB_TEST_LOCK_PATH="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_, _ = fmt.Fprintln(stdin, "release")
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	t.Cleanup(release)
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || (line != "LOCKED\n" && line != "LOCKED\r\n") {
		release()
		t.Fatalf("lock helper (%s) failed: %q err=%v", mode, line, err)
	}
	return release
}

func seedSavedHostState(t *testing.T) (Options, []byte) {
	t.Helper()
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	saved := savedState{
		Version:            stateFileVersion,
		HostCatalogVersion: hostCatalogSchemaVersion,
		ShortcutVersion:    shortcutSchemaVersion,
		SessionLogsOff:     true,
		Hosts:              []savedHost{{ID: "host_prod", Label: "prod-web", Address: "10.0.0.10", Port: 22, User: "root"}},
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	return options, raw
}

func TestStartupLoadsHostsWhileAnotherProcessHoldsSharedReadLock(t *testing.T) {
	options, _ := seedSavedHostState(t)
	release := holdWorkbenchConfigLock(t, options.StatePath, "shared")
	defer release()

	start := time.Now()
	_ = TrayIconHidden(options.StatePath)
	count, err := RestoreWindowCount(options.StatePath)
	if err != nil {
		t.Fatalf("RestoreWindowCount failed under shared read lock: %v", err)
	}
	if count != 1 {
		t.Fatalf("RestoreWindowCount = %d, want 1", count)
	}
	state := newTestState(t, options)
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("startup took %v under shared read lock", elapsed)
	}
	if state.modal == modalStateNotice || state.saveBlocked {
		t.Fatalf("unexpected notice/saveBlocked: modal=%d notice=%+v blocked=%t", state.modal, state.stateNotice, state.saveBlocked)
	}
	if len(state.hosts) != 1 || state.hosts[0].Label != "prod-web" {
		t.Fatalf("hosts = %+v, want [prod-web]", state.hosts)
	}
}

func TestStartupShowsBusyNoticeAndRecoversOnRetry(t *testing.T) {
	options, before := seedSavedHostState(t)
	release := holdWorkbenchConfigLock(t, options.StatePath, "exclusive")
	defer release()

	state := newTestState(t, options)
	if !state.saveBlocked || state.modal != modalStateNotice || !state.stateNotice.busy {
		t.Fatalf("expected busy modal with saveBlocked: blocked=%t modal=%d notice=%+v", state.saveBlocked, state.modal, state.stateNotice)
	}
	if state.persisted.store != nil || state.stateFileOutcome != "busy or locked" {
		t.Fatalf("store=%v outcome=%q", state.persisted.store, state.stateFileOutcome)
	}
	state.buildStateNotice()
	if !strings.Contains(state.stateNotice.body, filepath.Base(options.StatePath)) {
		t.Fatalf("busy dialog body missing database filename: %q", state.stateNotice.body)
	}

	// Retry while still locked keeps the warning up and leaves the database untouched.
	start := time.Now()
	state.Click(hitStateNoticeRetry)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("retry blocked the window thread for %v", elapsed)
	}
	pending := state.profileRetry
	state.Click(hitStateNoticeRetry)
	if pending == nil || state.profileRetry != pending || state.sessionLogsRecording() {
		t.Fatal("retry was not single-flight or session capture started before loading the profile")
	}
	waitForProfileRetry(t, state)
	if !state.saveBlocked || state.modal != modalStateNotice || !state.stateNotice.busy || state.persisted.store != nil {
		t.Fatalf("retry while locked dropped protection: blocked=%t modal=%d notice=%+v store=%v", state.saveBlocked, state.modal, state.stateNotice, state.persisted.store)
	}
	if after, err := os.ReadFile(options.StatePath); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("config.db modified while locked: err=%v", err)
	}

	// Once released, Retry loads all hosts and clears saveBlocked.
	release()
	state.Click(hitStateNoticeRetry)
	waitForProfileRetry(t, state)
	if state.saveBlocked || state.modal != modalNone || state.persisted.store == nil {
		t.Fatalf("retry after unlock failed: blocked=%t modal=%d notice=%+v store=%v", state.saveBlocked, state.modal, state.stateNotice, state.persisted.store)
	}
	if len(state.hosts) != 1 || state.hosts[0].Label != "prod-web" {
		t.Fatalf("hosts after retry = %+v, want [prod-web]", state.hosts)
	}
	if state.stateFileOutcome != "read" {
		t.Fatalf("stateFileOutcome after retry = %q, want read", state.stateFileOutcome)
	}

	session := &Session{}
	state.startSessionLog(session, state.hosts[0])
	if !state.sessionLogsOff || state.sessionLogsRecording() || session.logRecordID != "" {
		t.Errorf("disabled session log after retry: off=%t recording=%t new record=%t", state.sessionLogsOff, state.sessionLogsRecording(), session.logRecordID != "")
	}
}

func waitForProfileRetry(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for state.profileRetry != nil {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for profile retry")
		}
		time.Sleep(time.Millisecond)
		state.Wake()
	}
}

// The dialog may go away after the worker opened the store but before Wake.
// The late result must release its shared handle and never replace a live view.
func TestDismissedProfileRetryReleasesStore(t *testing.T) {
	for _, closeWindow := range []bool{false, true} {
		t.Run(fmt.Sprintf("closeWindow=%v", closeWindow), func(t *testing.T) {
			options, _ := seedSavedHostState(t)
			store, saved, base, report, err := openConfig(options.StatePath, 1)
			if err != nil || store == nil {
				t.Fatalf("open config: %v", err)
			}
			state := newTestState(t, freshOptions(t))
			state.explainStateFile(loadReport{outcome: loadBusy})
			result := make(chan *profileLoad, 1)
			state.profileRetry = result
			result <- &profileLoad{store: store, saved: saved, base: base, report: report}
			if closeWindow {
				state.Close()
			} else {
				state.Click(hitStateNoticeDismiss)
			}
			if state.profileRetry != nil || state.persisted.store == store || !state.saveBlocked {
				t.Fatal("dismissed retry still pending or applied")
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := store.DataVersion(); err != nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("discarded profile store still open")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}
