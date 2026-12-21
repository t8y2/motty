//go:build !js

package knownhosts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMergeCreatesMissingFileAndPreservesContents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "known_hosts")
	file := New(path)
	if err := file.Merge("# comment\nfirst key\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Merge("first key\nsecond key\nsecond key\n"); err != nil {
		t.Fatal(err)
	}
	data, err := file.Read()
	if err != nil || string(data) != "# comment\nfirst key\nsecond key\n" {
		t.Fatalf("read = %q, %v", data, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("permissions = %v", info.Mode())
	}
}
