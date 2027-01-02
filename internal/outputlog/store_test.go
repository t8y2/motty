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

func testWriterConfig(t *testing.T, dir string, cfg Config) *Writer {
	t.Helper()
	w, err := Open(dir, HostFolder("../设备:一", sha256.Sum256([]byte("host"))), time.Unix(100, 0), cfg)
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

func testWriter(t *testing.T, dir string, days int) *Writer {
	t.Helper()
	return testWriterConfig(t, dir, Config{RetentionDays: days})
}

func logParts(t *testing.T, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, path := range paths {
		if partName.MatchString(filepath.Base(path)) {
			parts = append(parts, path)
		}
	}
	return parts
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
	if _, err := b.Write([]byte("other")); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) < 3 {
		t.Fatalf("parts: %v", parts)
	}
	var got []byte
	var other []byte
	for _, path := range parts {
		legacy, ok := strings.CutPrefix(filepath.Base(path), "motty-")
		if !ok || !partName.MatchString(legacy) {
			t.Errorf("expected motty- followed by a recognized legacy part name, got %q", path)
		}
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
		if string(data) == "other" {
			other = data
		} else {
			got = append(got, data...)
		}
	}
	if !bytes.Equal(got, text) || !bytes.Equal(other, []byte("other")) {
		t.Fatalf("got %q, other %q", got, other)
	}
}

func TestRotationEvictsOldestClosedParts(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 3})
	text := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if n, err := w.Write(text); err != nil || n != len(text) {
		t.Fatalf("wrote %d: %v", n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 3 {
		t.Fatalf("parts = %v, want 3", parts)
	}
	var got []byte
	for _, path := range parts {
		data, err := os.ReadFile(path)
		if err != nil || len(data) > 8 {
			t.Fatalf("%s: %q %v", path, data, err)
		}
		got = append(got, data...)
	}
	if string(got) != "ghijklmnopqrstuvwxyz" {
		t.Fatalf("kept %q", got)
	}
}

func TestOneKeptFileIsTheCurrentPart(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 1})
	if _, err := w.Write([]byte("abcdefghijklmnopqrst")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 1 {
		t.Fatalf("parts = %v, want 1", parts)
	}
	data, err := os.ReadFile(parts[0])
	if err != nil || string(data) != "qrst" {
		t.Fatalf("kept %q, %v", data, err)
	}
}

// A character that does not fit what the budget has left rotates the current
// part, as plain text does.
func TestMultibyteRuneRotatesTheOnlyPart(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 1})
	if _, err := w.Write([]byte("0123456")); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write([]byte("中")); err != nil || n != len("中") {
		t.Fatalf("wrote %d: %v, want %d, nil", n, err, len("中"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 1 {
		t.Fatalf("parts = %v, want 1", parts)
	}
	if data, err := os.ReadFile(parts[0]); err != nil || string(data) != "中" {
		t.Fatalf("kept %q, %v", data, err)
	}
}

func TestMultibyteRuneEvictsOldestClosedPart(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 2})
	if _, err := w.Write([]byte("0123456789abcd")); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write([]byte("中")); err != nil || n != len("中") {
		t.Fatalf("wrote %d: %v, want %d, nil", n, err, len("中"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 2 {
		t.Fatalf("parts = %v, want 2", parts)
	}
	var got []byte
	for _, path := range parts {
		data, err := os.ReadFile(path)
		if err != nil || !utf8.Valid(data) || len(data) > 8 {
			t.Fatalf("%s: %q %v", path, data, err)
		}
		got = append(got, data...)
	}
	if string(got) != "89abcd中" {
		t.Fatalf("kept %q, want %q", got, "89abcd中")
	}

	t.Run("protected", func(t *testing.T) {
		dir := t.TempDir()
		first := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 2})
		if _, err := first.Write([]byte("01234567")); err != nil {
			t.Fatal(err)
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		edited := filepath.Join(dir, first.name)
		if err := os.WriteFile(edited, []byte("replaced"), 0600); err != nil {
			t.Fatal(err)
		}
		w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 2})
		if _, err := w.Write([]byte("89abcd")); err != nil {
			t.Fatal(err)
		}
		// The edited part stays; the current one rotates out instead.
		if n, err := w.Write([]byte("中")); err != nil || n != len("中") {
			t.Fatalf("wrote %d: %v, want %d, nil", n, err, len("中"))
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(edited); err != nil || string(data) != "replaced" {
			t.Fatalf("edited log changed: %q, %v", data, err)
		}
		if data, err := os.ReadFile(filepath.Join(dir, w.name)); err != nil || string(data) != "中" {
			t.Fatalf("current part = %q, %v", data, err)
		}
		if parts := logParts(t, dir); len(parts) != 2 {
			t.Fatalf("parts = %v, want 2", parts)
		}
	})
}

func TestSetPolicyRotatesAndEvictsUnderNewLimits(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 16, MaxFiles: 5})
	if _, err := w.Write([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	w.SetPolicy(Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 2})
	if _, err := w.Write([]byte("abcdefghijklmnopqrst")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 2 {
		t.Fatalf("parts = %v, want 2", parts)
	}
	var got []byte
	for _, path := range parts {
		data, err := os.ReadFile(path)
		if err != nil || len(data) > 8 {
			t.Fatalf("%s: %q %v", path, data, err)
		}
		got = append(got, data...)
	}
	if string(got) != "ijklmnopqrst" {
		t.Fatalf("kept %q", got)
	}
}

func TestEvictionSparesEditedAndForeignFiles(t *testing.T) {
	dir := t.TempDir()
	host := HostFolder("../设备:一", sha256.Sum256([]byte("host")))
	writeLog := func(content string) string {
		w := testWriterConfig(t, dir, Config{RetentionDays: -1, MaxFiles: 10})
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, w.name)
	}
	edited, evicted, kept := writeLog("edited"), writeLog("evicted"), writeLog("kept")
	if err := os.WriteFile(edited, []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, host, "manual.txt")
	lookalike := filepath.Join(dir, host, "host-2026-01-01_00-00-00-1234567890abcdef-0001.txt")
	for _, path := range []string{foreign, lookalike} {
		if err := os.WriteFile(path, []byte("foreign"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now().AddDate(0, 0, -5)
	for i, path := range []string{edited, evicted, kept, foreign, lookalike} {
		at := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	active := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 16, MaxFiles: 4})
	if _, err := active.Write([]byte("fresh")); err != nil {
		t.Fatal(err)
	}
	if err := active.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(evicted); !os.IsNotExist(err) {
		t.Fatalf("oldest unmodified log was not evicted: %v", err)
	}
	for _, path := range []string{edited, kept, foreign, lookalike} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("removed protected file %s: %v", path, err)
		}
	}
	if parts := logParts(t, dir); len(parts) != 4 {
		t.Fatalf("parts = %v, want 4", parts)
	}
	if data, err := os.ReadFile(edited); err != nil || string(data) != "replaced" {
		t.Fatalf("edited content changed: %q, %v", data, err)
	}
}

func TestFullOfProtectedFilesStopsInsteadOfDeleting(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1})
	if _, err := w.Write([]byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, w.name)
	if err := os.WriteFile(path, []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(dir, HostFolder("../设备:一", sha256.Sum256([]byte("host"))), time.Unix(100, 0), Config{RetentionDays: -1, MaxFiles: 1})
	if !errors.Is(err, ErrFull) {
		t.Fatalf("open over protected files: %v, want ErrFull", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "replaced" {
		t.Fatalf("edited log changed: %q, %v", data, err)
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
	if _, err := Open(filepath.Join(dir, "missing"), folder, time.Now(), Config{RetentionDays: 7}); !os.IsNotExist(err) {
		t.Fatalf("missing folder: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, folder)); err != nil {
		t.Skip(err)
	}
	if _, err := Open(dir, folder, time.Now(), Config{RetentionDays: 7}); err == nil {
		t.Fatal("accepted linked asset directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside: %v %v", entries, err)
	}
}

func TestSplitUTF8CharacterKeepsOldestPartWhenItFits(t *testing.T) {
	dir := t.TempDir()
	w := testWriterConfig(t, dir, Config{RetentionDays: -1, SegmentBytes: 8, MaxFiles: 2})
	for _, chunk := range []string{"0123456789abcd", "\xc3", "\xa9"} {
		if n, err := w.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("write %q = %d, %v", chunk, n, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	parts := logParts(t, dir)
	if len(parts) != 2 {
		t.Fatalf("parts = %v, want 2", parts)
	}
	for i, want := range []string{"01234567", "89abcd\u00e9"} {
		data, err := os.ReadFile(parts[i])
		if err != nil || string(data) != want {
			t.Fatalf("part %d = %q, %v, want %q", i, data, err, want)
		}
	}
}
