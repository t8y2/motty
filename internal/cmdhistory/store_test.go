package cmdhistory

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "history.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store, path
}

func TestStoreCountsRepeatsAndSeparatesHostsFromTheGlobalView(t *testing.T) {
	store, _ := openStore(t)
	base := time.Now()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.Record("a", "ls", base))
	must(store.Record("a", "pwd", base.Add(time.Second)))
	must(store.Record("b", "ls", base.Add(2*time.Second)))
	must(store.Record("a", "ls", base.Add(3*time.Second)))

	hostA, err := store.List("a")
	must(err)
	if len(hostA) != 2 || hostA[0].Command != "ls" || hostA[0].Count != 2 || hostA[1].Command != "pwd" {
		t.Fatalf("host a = %+v", hostA)
	}
	all, err := store.List("")
	must(err)
	if len(all) != 2 || all[0].Command != "ls" || all[0].Count != 3 {
		t.Fatalf("all hosts = %+v", all)
	}

	must(store.Delete("", "ls"))
	if remaining, _ := store.List(""); len(remaining) != 1 || remaining[0].Command != "pwd" {
		t.Fatalf("after deleting ls everywhere: %+v", remaining)
	}
}

func TestStoreKeepsTheMostRecentPerHost(t *testing.T) {
	store, _ := openStore(t)
	base := time.Now()
	// Fill the host in one transaction, then let Record do the pruning.
	tx, _ := store.db.Begin()
	for i := 0; i < MaxPerHost+24; i++ {
		tx.Exec(`INSERT INTO commands (host, command, used, count) VALUES ('a', ?, ?, 1)`, fmt.Sprintf("cmd %d", i), base.Add(time.Duration(i)*time.Millisecond).UnixMilli())
	}
	tx.Commit()
	if err := store.Record("a", fmt.Sprintf("cmd %d", MaxPerHost+24), base.Add(time.Duration(MaxPerHost+24)*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	store.Record("b", "other", base)
	entries, _ := store.List("a")
	if len(entries) != MaxPerHost || entries[0].Command != fmt.Sprintf("cmd %d", MaxPerHost+24) || entries[len(entries)-1].Command != "cmd 25" {
		t.Fatalf("kept %d, newest %q, oldest %q", len(entries), entries[0].Command, entries[len(entries)-1].Command)
	}
	if other, _ := store.List("b"); len(other) != 1 {
		t.Fatal("another host lost commands to the cap")
	}
}

func TestClearLeavesNoTextInTheFile(t *testing.T) {
	store, path := openStore(t)
	store.Record("a", "kubectl rollout restart deployment/needle-in-file", time.Now())
	store.Record("b", "other", time.Now())
	if err := store.ForgetHost("a"); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.Len(); n != 1 {
		t.Fatalf("len after forgetting a host = %d", n)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "needle-in-file") {
		t.Fatal("a forgotten command is still in the file")
	}
	if err := store.Clear(); err != nil {
		t.Fatal(err)
	}
	if n, _ := store.Len(); n != 0 {
		t.Fatal("clear left commands")
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "other") {
		t.Fatal("a cleared command is still in the file")
	}
	if info, _ := os.Stat(path); info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Fatalf("history file mode = %v", info.Mode())
	}
}

func TestStoreKeepsExecutionOrderAndForgetsThemWithCommands(t *testing.T) {
	store, _ := openStore(t)
	base := time.Now()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.RecordExecution(Execution{ID: "one", Host: "a", Command: "ls", At: base}))
	must(store.RecordExecution(Execution{ID: "two", Host: "b", Command: "pwd", At: base.Add(time.Second)}))
	must(store.RecordExecution(Execution{ID: "three", Host: "a", Command: "ls", At: base.Add(2 * time.Second)}))

	all, err := store.Executions("")
	must(err)
	if len(all) != 3 || all[0].ID != "three" || all[1].ID != "two" || all[2].ID != "one" {
		t.Fatalf("all executions = %+v", all)
	}
	hostA, err := store.Executions("a")
	must(err)
	if len(hostA) != 2 || hostA[0].ID != "three" || hostA[1].ID != "one" {
		t.Fatalf("host a executions = %+v", hostA)
	}
	entries, err := store.List("a")
	must(err)
	if len(entries) != 1 || entries[0].Command != "ls" || entries[0].Count != 2 {
		t.Fatalf("commands after runs = %+v", entries)
	}

	must(store.Delete("a", "ls"))
	if left, _ := store.Executions("a"); len(left) != 0 {
		t.Fatalf("after deleting ls: %+v", left)
	}
	must(store.RecordExecution(Execution{ID: "four", Host: "b", Command: "pwd", At: base.Add(3 * time.Second)}))
	must(store.ForgetHost("b"))
	if left, _ := store.Executions(""); len(left) != 0 {
		t.Fatalf("after forgetting b: %+v", left)
	}
	must(store.RecordExecution(Execution{ID: "five", Host: "c", Command: "date", At: base.Add(4 * time.Second)}))
	must(store.Clear())
	if left, _ := store.Executions(""); len(left) != 0 {
		t.Fatalf("after clear: %+v", left)
	}
}

func TestOpenBackfillsExecutionsFromCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE commands (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		host    TEXT NOT NULL,
		command TEXT NOT NULL,
		used    INTEGER NOT NULL,
		count   INTEGER NOT NULL,
		UNIQUE (host, command)
	);
	CREATE INDEX commands_used ON commands (host, used DESC);
	INSERT INTO commands (host, command, used, count) VALUES ('a', 'ls -la', 1700000000000, 2);
	PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runs, err := store.Executions("a")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Command != "ls -la" || runs[0].ID == "" || runs[0].At.UnixMilli() != 1700000000000 {
		t.Fatalf("backfilled executions = %+v", runs)
	}
	entries, err := store.List("a")
	if err != nil || len(entries) != 1 || entries[0].Command != "ls -la" || entries[0].Count != 2 {
		t.Fatalf("commands after migration = %+v, err = %v", entries, err)
	}
}

func TestBackfillMigrationIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE commands (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		host    TEXT NOT NULL,
		command TEXT NOT NULL,
		used    INTEGER NOT NULL,
		count   INTEGER NOT NULL,
		UNIQUE (host, command)
	);
	CREATE INDEX commands_used ON commands (host, used DESC);
	INSERT INTO commands (host, command, used, count) VALUES ('a', 'ls -la', 1700000000000, 2);
	PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Executions("a")
	if err != nil || len(first) != 1 {
		t.Fatalf("first migration = %+v, err = %v", first, err)
	}
	store.Close()

	// Simulate a crash after the backfill but before the version bump: opening
	// again must not copy the same command a second time.
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	runs, err := again.Executions("a")
	if err != nil || len(runs) != 1 || runs[0].ID != first[0].ID {
		t.Fatalf("retried migration = %+v, err = %v; want the single execution %q", runs, err, first[0].ID)
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE commands (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		host    TEXT NOT NULL,
		command TEXT NOT NULL,
		used    INTEGER NOT NULL,
		count   INTEGER NOT NULL,
		UNIQUE (host, command)
	);
	CREATE TABLE executions (
		id      TEXT PRIMARY KEY,
		host    TEXT NOT NULL,
		command TEXT NOT NULL,
		at      INTEGER NOT NULL
	);
	CREATE TRIGGER reject_negative BEFORE INSERT ON executions WHEN NEW.at < 0
	BEGIN SELECT RAISE(ABORT, 'negative timestamp'); END;
	INSERT INTO commands (host, command, used, count) VALUES ('a', 'ls', -1, 1);
	PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	if store, err := Open(path); err == nil {
		store.Close()
		t.Fatal("migration with an invalid backfilled timestamp succeeded")
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 1 {
		t.Fatalf("user_version after failed migration = %d, want 1", version)
	}
	var indexes int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ('executions_host_at', 'executions_at')`).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 0 {
		t.Fatalf("failed migration left %d indexes behind", indexes)
	}
}

func TestStoreRemovalsRollBackTogether(t *testing.T) {
	store, _ := openStore(t)
	if err := store.RecordExecution(Execution{ID: "one", Host: "a", Command: "ls", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER block_executions BEFORE DELETE ON executions BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	for name, remove := range map[string]func() error{
		"Delete":     func() error { return store.Delete("a", "ls") },
		"Clear":      store.Clear,
		"ForgetHost": func() error { return store.ForgetHost("a") },
	} {
		if err := remove(); err == nil {
			t.Fatalf("%s succeeded even though deleting the runs failed", name)
		}
		entries, err := store.List("a")
		if err != nil || len(entries) != 1 || entries[0].Command != "ls" {
			t.Fatalf("%s left commands = %+v, err = %v; want the command rolled back", name, entries, err)
		}
		runs, err := store.Executions("a")
		if err != nil || len(runs) != 1 {
			t.Fatalf("%s left runs = %+v, err = %v; want the run rolled back", name, runs, err)
		}
	}
}

func TestAllSnapshotsKeepEveryHostInsideTheListCap(t *testing.T) {
	store, _ := openStore(t)
	tx, err := store.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < ?)
		INSERT INTO commands (host, command, used, count) SELECT 'a', 'cmd-' || x, x, 1 FROM n`, maxList+5); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO commands (host, command, used, count) VALUES ('z', 'last', ?, 1)`, maxList+10); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM n WHERE x < ?)
		INSERT INTO executions (id, host, command, at) SELECT 'a-' || x, 'a', 'cmd-' || x, x FROM n`, maxList+5); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO executions (id, host, command, at) VALUES ('z-1', 'z', 'last', ?)`, maxList+10); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	entries, err := store.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries["a"]) != maxList || len(entries["z"]) != 1 {
		t.Fatalf("All kept %d a entries and %d z entries, want %d and 1", len(entries["a"]), len(entries["z"]), maxList)
	}
	runs, err := store.AllExecutions()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs["a"]) != maxList || len(runs["z"]) != 1 {
		t.Fatalf("AllExecutions kept %d a runs and %d z runs, want %d and 1", len(runs["a"]), len(runs["z"]), maxList)
	}
}
