//go:build !js

package store

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"motty/internal/sqlitefile"
)

// TestReadSettingsEscapedPath checks that SQLite reads the literal path.
func TestReadSettingsEscapedPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "percent%20name.db")
	for file, value := range map[string]string{path: "literal", filepath.Join(dir, "percent name.db"): "decoded"} {
		db, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetSetting("test", value); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	values, err := ReadSettings(path, "test")
	if err != nil || values["test"] != "literal" {
		t.Fatalf("read literal path: %v, %v", values, err)
	}
	missing := filepath.Join(dir, "missing%20name.db")
	if _, err := ReadSettings(missing, "test"); err == nil {
		t.Fatal("read missing database")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("read created database: %v", err)
	}
}

// TestStoreReadsKeepWriterLock checks the kernel lock from another process.
func TestStoreReadsKeepWriterLock(t *testing.T) {
	const probe = "MOTTY_TEST_AI_STORE_LOCK"
	if path := os.Getenv(probe); path != "" {
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(1)")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("BEGIN IMMEDIATE"); !sqlitefile.IsBusy(err) {
			t.Fatalf("another process could not see the writer lock: %v", err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "ai.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, read := range []string{"Open", "ReadSettings"} {
		t.Run(read, func(t *testing.T) {
			tx, err := store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.Exec(setSettingSQL, "pending", "draft"); err != nil {
				t.Fatal(err)
			}
			if read == "Open" {
				var other *Store
				other, err = Open(path)
				if err == nil {
					err = other.Close()
				}
			} else {
				_, err = ReadSettings(path, "pending")
			}
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestStoreReadsKeepWriterLock$")
			cmd.Env = append(os.Environ(), probe+"="+path)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("writer lock probe: %v\n%s", err, output)
			}
		})
	}
}
