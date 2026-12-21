package outputlog

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func testWriter(t *testing.T, dir string, days int) *Writer {
	t.Helper()
	w, err := Open(dir, HostFolder("../设备:一", sha256.Sum256([]byte("host"))), time.Unix(100, 0), days)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return w
}

func TestSimultaneousSessionsRotateWithoutSplittingText(t *testing.T) {
	dir := t.TempDir()
	a, b := testWriter(t, dir, 30), testWriter(t, dir, 30)
	if a.name == b.name {
		t.Fatal("same host and second reused a file")
	}
	a.segmentLimit = 8
	text := []byte("abc1234中文测试\r\nhello")
	for _, chunk := range [][]byte{text[:8], text[8:]} {
		if _, err := a.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	parts, err := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
	if err != nil || len(parts) < 3 {
		t.Fatalf("parts: %v %v", parts, err)
	}
	var got []byte
	for _, path := range parts {
		data, err := os.ReadFile(path)
		if err != nil || !utf8.Valid(data) || int64(len(data)) > a.segmentLimit {
			t.Fatalf("%s: %q %v", path, data, err)
		}
		if runtime.GOOS != "windows" {
			stat, err := os.Stat(path)
			if err != nil || stat.Mode().Perm()&0077 != 0 {
				t.Fatalf("log is not private: %v %v", stat, err)
			}
		}
		got = append(got, data...)
	}
	if !bytes.Equal(got, text) {
		t.Fatalf("got %q", got)
	}
	// A second tab shares the directory limit and cannot evict unexpired text.
	b.totalLimit = int64(len(text)) + 2
	if n, err := b.Write([]byte("abcd")); n != 2 || !errors.Is(err, ErrFull) {
		t.Fatalf("quota: wrote %d, %v", n, err)
	}
}

func TestExpiryRequiresUnmodifiedClosedLog(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().AddDate(0, 0, -31)
	makeLog := func() string {
		w := testWriter(t, dir, -1)
		if _, err := w.Write([]byte("original")); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, w.name)
	}
	expired, edited, kept := makeLog(), makeLog(), makeLog()
	active := testWriter(t, dir, -1)
	current := filepath.Join(dir, active.name)
	foreign := filepath.Join(filepath.Dir(edited), "manual.txt")
	lookalike := filepath.Join(filepath.Dir(edited), "host-2026-01-01_00-00-00-1234567890abcdef-0001.txt")
	for _, path := range []string{edited, foreign, lookalike} {
		if err := os.WriteFile(path, []byte("replaced"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{expired, edited, foreign, lookalike, current} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	testWriter(t, dir, -1)
	if _, err := os.Stat(expired); err != nil {
		t.Fatal("forever setting lost log", err)
	}
	testWriter(t, dir, 30)
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired log: %v", err)
	}
	for _, path := range []string{edited, kept, foreign, lookalike, current} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("removed protected file %s: %v", path, err)
		}
	}
}

func TestNoSymlinkOrMissingFolderFallback(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	folder := HostFolder("../../new:host", sha256.Sum256(nil))
	if !strings.Contains(folder, "host") || filepath.Base(folder) != folder {
		t.Fatal(folder)
	}
	if _, err := Open(filepath.Join(dir, "missing"), folder, time.Now(), 7); !os.IsNotExist(err) {
		t.Fatalf("missing folder: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, folder)); err != nil {
		t.Skip(err)
	}
	if _, err := Open(dir, folder, time.Now(), 7); err == nil {
		t.Fatal("accepted linked asset directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside: %v %v", entries, err)
	}
}
