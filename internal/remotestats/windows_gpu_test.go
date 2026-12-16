package remotestats

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func decodeWindowsCommand(t *testing.T, command string) string {
	t.Helper()
	pipe, ok := strings.CutPrefix(command, windowsCommandPrefix)
	if !ok {
		t.Fatal("missing compressed script pipe")
	}
	encoded, _, ok := strings.Cut(pipe, windowsPowerShellPipe)
	if !ok {
		t.Fatal("missing PowerShell reader")
	}
	payload, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	script, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(script)
}

func windowsBatchCommand(t *testing.T, ctx context.Context, command string) *exec.Cmd {
	t.Helper()

	file := filepath.Join(t.TempDir(), "sampler.cmd")
	if err := os.WriteFile(file, []byte("@echo off\r\n"+command+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return exec.CommandContext(ctx, "cmd.exe", "/d", "/s", "/c", file)
}
