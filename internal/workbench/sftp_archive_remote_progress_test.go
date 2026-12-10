package workbench

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"motty/internal/sshconn"
)

type archiveStreamConn struct{ *fakeConn }

func (conn archiveStreamConn) ExecStream(ctx context.Context, command string, output io.Writer) (sshconn.ExecResult, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Stdout, cmd.Stderr = output, output
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return sshconn.ExecResult{ExitCode: exit.ExitCode()}, nil
	}
	return sshconn.ExecResult{}, err
}

func TestRemoteCompressionReportsGnuTarRecords(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires a POSIX shell")
	}
	if version, err := exec.Command("tar", "--version").Output(); err != nil || !bytes.Contains(version, []byte("GNU tar")) {
		t.Skip("requires GNU tar")
	}
	t.Setenv("TAR_OPTIONS", "")
	t.Chdir(t.TempDir())
	name := "-source ' 中文"
	if runtime.GOOS != "windows" {
		name += "\nsecond line"
	}
	if err := os.WriteFile(name, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(name, 21<<20); err != nil {
		t.Fatal(err)
	}
	conn := archiveStreamConn{&fakeConn{runCommand: func(ctx context.Context, command string, _ int) ([]byte, error) {
		return exec.CommandContext(ctx, "sh", "-c", command).CombinedOutput()
	}}}
	target := "bundle.tgz"
	command := compressCommand(".", []string{name}, target)
	var progress []int64
	report := func(n int64) { progress = append(progress, n) }
	out, err := runSFTPRemoteCompression(t.Context(), conn, target, command, report)
	if err != nil || len(out) != 0 {
		t.Fatalf("compress: %v, %q", err, out)
	}
	if want := []int64{1023 * 10240, 2047 * 10240}; !slices.Equal(progress, want) {
		t.Fatalf("processed archive bytes = %v, want %v", progress, want)
	}
	progress = nil
	out, err = runSFTPRemoteCompression(t.Context(), conn, target, command, report)
	if err == nil || !bytes.Contains(out, []byte(archiveExists)) || len(progress) != 0 {
		t.Fatalf("existing destination: %v, %q, progress %v", err, out, progress)
	}

	t.Setenv("TAR_OPTIONS", "--label=motty-user-label")
	target = "custom.tgz"
	command = compressCommand(".", []string{name}, target)
	out, err = runSFTPRemoteCompression(t.Context(), conn, target, command, report)
	if err != nil || len(out) != 0 || len(progress) != 0 {
		t.Fatalf("custom TAR_OPTIONS: %v, %q, progress %v", err, out, progress)
	}
	t.Setenv("TAR_OPTIONS", "")
	if out, err := exec.Command("tar", "--test-label", "-f", target, "motty-user-label").CombinedOutput(); err != nil {
		t.Fatalf("user's archive label: %v, %q", err, out)
	}
}

func TestRemoteCompressionKeepsOriginalRunner(t *testing.T) {
	wantErr := errors.New("original failure")
	fake := &fakeConn{runCommand: func(_ context.Context, cmd string, limit int) ([]byte, error) {
		if cmd != "original" || limit != maxExtractOutput {
			t.Fatalf("RunCommand(%q, %d)", cmd, limit)
		}
		return []byte("original diagnostic"), wantErr
	}}
	for _, tt := range []struct {
		target string
		conn   Connection
	}{{"archive.tar.gz", fake}, {"archive.zip", archiveStreamConn{fake}}} {
		out, err := runSFTPRemoteCompression(t.Context(), tt.conn, tt.target, "original", func(int64) { t.Fatal("unexpected progress") })
		if err != wantErr || string(out) != "original diagnostic" {
			t.Fatalf("%s: %q, %v", tt.target, out, err)
		}
	}
}

func TestArchiveCheckpointsPreserveDiagnostics(t *testing.T) {
	const marker = "MOTTY_TAR_per_run_"
	long := strings.Repeat("x", 2*maxExtractOutput)
	input := "归档程序：" + marker + "1024\n" + "tar: cannot open 'MOTTY_TAR_another_1024'\n" +
		long + marker + "2048\n" + "tar: " + marker + "3072\n"
	var processed []int64
	out, truncated := readArchiveCheckpoints(strings.NewReader(input), marker, func(n int64) { processed = append(processed, n) })
	want := ("tar: cannot open 'MOTTY_TAR_another_1024'\n" + long)[:maxExtractOutput]
	if !truncated || string(out) != want || !slices.Equal(processed, []int64{1023 * 10240, 3071 * 10240}) {
		t.Fatalf("diagnostics length %d, truncated %v, checkpoints %v", len(out), truncated, processed)
	}
}
