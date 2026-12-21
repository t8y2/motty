package sftpclient

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPickedDownloadRejectsJunction(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/c", "mklink", "/J", "link", "folder")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v: %s", err, output)
	}
	link := filepath.Join(dir, "link")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CaptureDownloadTarget(link, info); !errors.Is(err, ErrDownloadDirectory) || DestinationConflictOf(err) != NoConflict {
		t.Fatalf("junction should require a different name, got %v", err)
	}
}

func TestPickedDownloadDataTags(t *testing.T) {
	for tag, want := range map[uint32]bool{
		0x80000017:                         true, // WOF
		0x9000001a:                         true, // CLOUD
		0x9000f01a:                         true, // CLOUD_F
		windows.IO_REPARSE_TAG_MOUNT_POINT: false,
		windows.IO_REPARSE_TAG_SYMLINK:     false,
		0x9001001a:                         false,
	} {
		if downloadDataTag(tag) != want {
			t.Errorf("unexpected classification for tag %#x", tag)
		}
	}
}
