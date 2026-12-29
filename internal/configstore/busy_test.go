package configstore

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A lock held by another connection must read as busy, and any other failure
// must not: the caller retries the first and fails closed on the second.
func TestIsBusyErrorFollowsTheDriverResultCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", dsnPath(path)+"?_pragma=busy_timeout(1)")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		return db
	}
	holder, contender := open(), open()
	ctx := context.Background()

	conn, err := holder.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	_, err = contender.ExecContext(ctx, "BEGIN IMMEDIATE")
	if err == nil || !isBusyError(err) {
		t.Fatalf("a held write lock should read as busy, got %v", err)
	}
	if isBusyError(errors.New("database is locked")) {
		t.Fatal("a plain error that only mentions a lock is not the driver's busy code")
	}
	if _, err := contender.ExecContext(ctx, "SELECT * FROM missing_table"); err == nil || isBusyError(err) {
		t.Fatalf("a missing table is not busy: %v", err)
	}
}

func TestConfigLockHelper(t *testing.T) {
	const modeEnv = "MOTTY_TEST_LOCK_MODE"
	const pathEnv = "MOTTY_TEST_LOCK_PATH"
	mode, path := os.Getenv(modeEnv), os.Getenv(pathEnv)
	if mode == "" || path == "" {
		return
	}
	ctx := context.Background()
	var dsn string
	switch mode {
	case "shared":
		dsn = dsnPath(path) + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	case "exclusive":
		dsn = dsnPath(path) + "?_pragma=busy_timeout(5000)"
	default:
		t.Fatalf("unknown lock mode %q", mode)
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
	reader := bufio.NewReader(os.Stdin)
	_, _ = reader.ReadString('\n')
	_, _ = conn.ExecContext(ctx, "ROLLBACK")
}

func holdLockInSubprocess(t *testing.T, path, mode string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfigLockHelper$")
	cmd.Env = append(os.Environ(), "MOTTY_TEST_LOCK_MODE="+mode, "MOTTY_TEST_LOCK_PATH="+path)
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
	if err != nil || line != "LOCKED\n" && line != "LOCKED\r\n" {
		release()
		t.Fatalf("lock helper (%s) failed to acquire lock: %q err=%v", mode, line, err)
	}
	return release
}

func TestOpenSucceedsWhileAnotherProcessHoldsSharedReadLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	initial, err := Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initial.Commit(Change{Put: []Entry{{Kind: "host", ID: "h1", Payload: []byte(`{"name":"web"}`)}}}); err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	release := holdLockInSubprocess(t, path, "shared")
	defer release()

	start := time.Now()
	opened, err := Open(path, 1)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Open blocked by shared read lock after %v: %v", elapsed, err)
	}
	defer opened.Close()
	if elapsed > 2*time.Second {
		t.Fatalf("Open took %v while shared read lock was held", elapsed)
	}
	entries, _, err := opened.Load()
	if err != nil || len(entries) != 1 || entries[0].ID != "h1" {
		t.Fatalf("entries=%+v err=%v", entries, err)
	}
}

func TestOpenReturnsErrBusyOnExclusiveLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	initial, err := Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	release := holdLockInSubprocess(t, path, "exclusive")
	defer release()

	opened, err := Open(path, 1)
	if opened != nil {
		opened.Close()
	}
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Open error = %v, want ErrBusy", err)
	}
}

func TestReadOnlyContextHonorsCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	initial, err := Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ReadOnlyContext(ctx, path, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadOnlyContext err = %v, want context.Canceled", err)
	}
}

func TestReadOnlyFormatPreservesCancellation(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "config.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for _, ctx := range []context.Context{canceled, expired} {
		if err := checkReadOnlyFormat(ctx, store.db, 1); !errors.Is(err, ctx.Err()) || errors.Is(err, ErrCorrupt) {
			t.Errorf("format check returned %v, want %v", err, ctx.Err())
		}
	}
}

func TestWriteOperationsReturnErrBusyOnExclusiveLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	release := holdLockInSubprocess(t, path, "exclusive")
	defer release()

	if _, err := store.Commit(Change{Local: map[string][]byte{"k": []byte("v")}}); !errors.Is(err, ErrBusy) {
		t.Fatalf("Commit error = %v, want ErrBusy", err)
	}
	if _, err := store.Merge(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("Merge error = %v, want ErrBusy", err)
	}
	if _, err := store.NextStamp(); !errors.Is(err, ErrBusy) {
		t.Fatalf("NextStamp error = %v, want ErrBusy", err)
	}
}
