package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestStreamShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir := t.TempDir()
	fakeADB := filepath.Join(dir, "adb")
	script := "#!/bin/sh\nprintf 'line1\\r\\nline2\\nline3\\n'\n"
	if err := os.WriteFile(fakeADB, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake adb: %v", err)
	}

	var got []string
	err := (Client{}).StreamShell(context.Background(), fakeADB, "SER123", "echo hi", 4096, func(line []byte) bool {
		got = append(got, string(line))
		return len(got) < 2
	})
	if err != nil {
		t.Fatalf("StreamShell: %v", err)
	}
	if len(got) != 2 || got[0] != "line1" || got[1] != "line2" {
		t.Fatalf("got = %v, want [line1 line2]", got)
	}
}

func TestStreamShellStopsProcessAfterLongLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir := t.TempDir()
	fakeADB := filepath.Join(dir, "adb")
	script := "#!/bin/sh\nprintf '%05000s\\n' x\nsleep 5\n"
	if err := os.WriteFile(fakeADB, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake adb: %v", err)
	}
	start := time.Now()
	err := (Client{}).StreamShell(context.Background(), fakeADB, "SER123", "echo hi", 4096, func([]byte) bool {
		return true
	})
	if err == nil {
		t.Fatal("oversized line was accepted")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("StreamShell waited %v after an oversized line", elapsed)
	}
}

func TestStreamShellHonorsCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir := t.TempDir()
	fakeADB := filepath.Join(dir, "adb")
	script := "#!/bin/sh\nsleep 5 & wait\n"
	if err := os.WriteFile(fakeADB, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake adb: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := (Client{}).StreamShell(ctx, fakeADB, "SER123", "echo hi", 4096, func([]byte) bool {
		return true
	})
	if time.Since(start) > 2*time.Second {
		t.Error("cancellation blocked by inherited pipes")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("StreamShell error = %v, want context deadline exceeded", err)
	}
}

func TestOutputStopsAtLimitAndBoundsDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	fake := filepath.Join(t.TempDir(), "adb")
	script := "#!/bin/sh\ncase $4 in\nlarge) printf '%05000s' x; exec sleep 5;;\n*) printf 'a%050000sb' x >&2; exit 1;;\nesac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := (Client{}).Output(ctx, fake, "dev", "large", 64); err == nil || ctx.Err() != nil {
		t.Errorf("expected prompt output limit error, got %v (context %v)", err, ctx.Err())
	}
	if _, err := (Client{}).Output(context.Background(), fake, "dev", "error", 64); err == nil || len(err.Error()) > 8192 {
		t.Error("expected bounded diagnostics")
	}
}
