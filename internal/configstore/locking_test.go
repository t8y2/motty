//go:build !js

package configstore

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"motty/internal/sqlitefile"
)

// A second connection in this process would use SQLite's in-memory lock
// bookkeeping and miss the loss of the kernel lock. Check from another process.
func TestConfigReadsKeepWriterLock(t *testing.T) {
	const probe = "MOTTY_TEST_CONFIG_LOCK"
	if path := os.Getenv(probe); path != "" {
		db, err := sql.Open("sqlite", dsnPath(path)+"?_pragma=busy_timeout(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec("BEGIN IMMEDIATE"); !isBusyError(err) {
			t.Fatalf("another process could not see the writer lock: %v", err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := Open(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, read := range []string{"ReadOnly", "ReadLocal", "Prepare"} {
		t.Run(read, func(t *testing.T) {
			tx, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.Exec("INSERT INTO local(key,value) VALUES('pending',?)", []byte("draft")); err != nil {
				t.Fatal(err)
			}
			switch read {
			case "Prepare":
				err = sqlitefile.Prepare(path)
			case "ReadOnly":
				_, _, err = ReadOnly(path, 1)
			case "ReadLocal":
				_, err = ReadLocal(context.Background(), path, 1, "pending")
			}
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestConfigReadsKeepWriterLock$")
			cmd.Env = append(os.Environ(), probe+"="+path)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("writer lock probe: %v\n%s", err, output)
			}
		})
	}
}
