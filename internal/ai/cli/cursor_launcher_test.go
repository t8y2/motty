package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCursorFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// cursorRuntimeFixture writes the node.exe/index.js pair one install directory
// holds on Windows and returns both paths.
func cursorRuntimeFixture(t *testing.T, dir string) (string, string) {
	t.Helper()
	node := filepath.Join(dir, "node.exe")
	entry := filepath.Join(dir, "index.js")
	writeCursorFile(t, node, "// fixture node")
	writeCursorFile(t, entry, "// fixture entry")
	return node, entry
}

func sameCursorFile(t *testing.T, got, want string) bool {
	t.Helper()
	gotInfo, err := os.Stat(got)
	if err != nil {
		return false
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		return false
	}
	return os.SameFile(gotInfo, wantInfo)
}

// The Windows installer keeps one runtime per versions/<version>/ directory and
// lets the launcher start the newest one. Motty must start the same build, and
// date components compare numerically, not as text.
func TestCursorLauncherStartsNewestVersion(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Cursor install")
	launcher := filepath.Join(root, "cursor-agent.cmd")
	writeCursorFile(t, launcher, "@echo off\n")

	// Older and newer days, plus a timestamped build later on the same day.
	cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.9-aaaaaaa"))
	cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.10-878bda3"))
	wantNode, wantEntry := cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.10-18-30-00-bbbbbbb"))
	// Staging leftovers keep their suffix and must not be selected.
	cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.11-ccccccc.new"))

	c, err := resolveCursorLauncher(launcher)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCursorFile(t, c.program, wantNode) || len(c.args) != 1 || !sameCursorFile(t, c.args[0], wantEntry) {
		t.Fatalf("resolved = %+v, want %q + %q", c, wantNode, wantEntry)
	}
}

// A launcher selected inside a version directory has its runtime beside it.
func TestCursorLauncherUsesSiblingRuntime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Cursor install", "versions", "2026.12.10-878bda3")
	launcher := filepath.Join(dir, "cursor-agent.cmd")
	writeCursorFile(t, launcher, "@echo off\n")
	wantNode, wantEntry := cursorRuntimeFixture(t, dir)

	c, err := resolveCursorLauncher(launcher)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCursorFile(t, c.program, wantNode) || len(c.args) != 1 || !sameCursorFile(t, c.args[0], wantEntry) {
		t.Fatalf("resolved = %+v, want %q + %q", c, wantNode, wantEntry)
	}
}

// A version whose runtime is incomplete must not stop the newest runnable one
// from starting.
func TestCursorLauncherSkipsIncompleteVersion(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Cursor install")
	launcher := filepath.Join(root, "cursor-agent.cmd")
	writeCursorFile(t, launcher, "@echo off\n")
	wantNode, wantEntry := cursorRuntimeFixture(t, filepath.Join(root, "versions", "2026.12.9-aaaaaaa"))
	writeCursorFile(t, filepath.Join(root, "versions", "2026.12.10-878bda3", "node.exe"), "// node only")

	c, err := resolveCursorLauncher(launcher)
	if err != nil {
		t.Fatal(err)
	}
	if !sameCursorFile(t, c.program, wantNode) || len(c.args) != 1 || !sameCursorFile(t, c.args[0], wantEntry) {
		t.Fatalf("resolved = %+v, want %q + %q", c, wantNode, wantEntry)
	}
}

func TestCursorLauncherWithoutRuntimeIsUnsupported(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Cursor install")
	launcher := filepath.Join(root, "cursor-agent.cmd")
	writeCursorFile(t, launcher, "@echo off\n")
	if _, err := resolveCursorLauncher(launcher); err == nil || err.Error() != "cli: unsupported_launcher" {
		t.Fatalf("error = %v, want cli: unsupported_launcher", err)
	}
}

func TestCursorVersionKeyOrdersNumerically(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"2026.12.9-aaaaaaa", "20261209000000"},
		{"2026.12.10-878bda3", "20261210000000"},
		{"2026.12.10-18-30-00-bbbbbbb", "20261210183000"},
	}
	for _, tc := range cases {
		match := cursorVersionDir.FindStringSubmatch(tc.name)
		if match == nil {
			t.Fatalf("%q did not match", tc.name)
		}
		got, ok := cursorVersionKey(match)
		if !ok || got != tc.want {
			t.Fatalf("key(%q) = %q, %v; want %q", tc.name, got, ok, tc.want)
		}
	}
}
