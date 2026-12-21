//go:build !js

package store

import (
	"os"
	"path/filepath"
	"testing"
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
