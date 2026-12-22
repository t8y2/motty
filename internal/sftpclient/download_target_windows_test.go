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
	t.Run("legacy symlink mode", func(t *testing.T) {
		t.Setenv("GODEBUG", "winsymlink=0")
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := CaptureDownloadTarget(link, info); !errors.Is(err, ErrDownloadDirectory) || DestinationConflictOf(err) != NoConflict {
			t.Fatalf("junction in mode %v should require a different name, got %v", info.Mode(), err)
		}
	})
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

// Windows can expose a WSL file link as ModeIrregular. Only the exact
// reparse tag with the right file type permits the numbered-copy choice.
func TestPickedDownloadWSLLink(t *testing.T) {
	const reparse = windows.FILE_ATTRIBUTE_REPARSE_POINT
	for _, tag := range []uint32{0x80000017, 0x9000001a, 0x9000f01a} {
		if err := checkDownloadReparse("picked", os.ModeIrregular, reparse, tag); err != nil {
			t.Errorf("data tag %#x: %v", tag, err)
		}
	}
	for _, tc := range []struct {
		mode            os.FileMode
		attributes, tag uint32
		link            bool
	}{
		{os.ModeIrregular, reparse, 0xa000001d, true},
		{os.ModeIrregular, 0, 0xa000001d, false},
		{os.ModeIrregular, reparse, 0xa000001e, false},
		{os.ModeIrregular, reparse, windows.IO_REPARSE_TAG_MOUNT_POINT, false},
		{os.ModeNamedPipe, reparse, 0xa000001d, false},
	} {
		err := checkDownloadReparse("picked", tc.mode, tc.attributes, tc.tag)
		if err == nil || errors.Is(err, ErrDownloadSymlink) != tc.link || DestinationConflictOf(err) != NoConflict {
			t.Errorf("mode=%v attributes=%#x tag=%#x: %v", tc.mode, tc.attributes, tc.tag, err)
		}
	}
}
