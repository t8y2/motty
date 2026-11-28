package applaunch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The child of TestOpenReturnsWithoutWaitingForTheProgram is this test binary
// again: it is the one executable that exists on every platform the package
// builds for. The environment says which file it writes before it blocks, so the
// parent can tell that the program started without waiting for the block to end.
const (
	helperEnvironment = "MOTTY_APPLAUNCH_HELPER"
	markerEnvironment = "MOTTY_APPLAUNCH_MARKER"
	helperRun         = 5 * time.Second
)

func TestOpenReturnsWithoutWaitingForTheProgram(t *testing.T) {
	if os.Getenv(helperEnvironment) == "1" {
		if marker := os.Getenv(markerEnvironment); marker != "" {
			_ = os.WriteFile(marker, nil, 0o600)
		}
		time.Sleep(helperRun)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The path handed over names a folder, as the file panel hands a folder over.
	target := t.TempDir()
	marker := filepath.Join(target, "started")
	t.Setenv(helperEnvironment, "1")
	t.Setenv(markerEnvironment, marker)

	started := time.Now()
	if err := Open(executable, target); err != nil {
		t.Fatalf("open: %v", err)
	}
	// The helper blocks for five seconds. Open returning before that is the whole
	// point: the caller is a window thread, and the program is not its to wait for.
	if elapsed := time.Since(started); elapsed > helperRun/2 {
		t.Fatalf("Open waited %v for the program", elapsed)
	}
	deadline := time.Now().Add(helperRun / 2)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the program never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenRefusesTargetsItCannotName(t *testing.T) {
	absolute := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(absolute, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, targets := range [][2]string{
		{"", absolute},
		{absolute, ""},
		{"relative", absolute},
		{absolute, "relative"},
		{absolute, absolute + "\x00"},
		{absolute, absolute + "\n"},
	} {
		err := Open(targets[0], targets[1])
		if err == nil {
			t.Fatalf("Open(%q, %q) started something", targets[0], targets[1])
		}
		if !strings.HasPrefix(err.Error(), "applaunch:") {
			t.Fatalf("Open(%q, %q) error = %v", targets[0], targets[1], err)
		}
	}
	missing := filepath.Join(t.TempDir(), "gone")
	if err := Open(missing, absolute); err == nil {
		t.Fatal("a missing executable was started")
	}
	if err := Open(absolute, missing); err == nil {
		t.Fatal("a missing path was handed over")
	}
}
