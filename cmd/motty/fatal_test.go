//go:build darwin || windows || linux

package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/crashlog"
	"motty/internal/diag"
)

func TestRussianStartupFailurePreservesTechnicalDetails(t *testing.T) {
	t.Setenv(languageVariable, "ru_RU.UTF-8")
	t.Setenv("LC_ALL", "zh-CN")
	err := errors.New("synthetic failure: E123")
	title, body := fatalText(launchLanguage(), err, "test/logs")
	if !strings.Contains(title, "Не удалось запустить") || !strings.Contains(body, err.Error()) ||
		!strings.Contains(body, "test/logs") || !strings.Contains(body, "motty.log") {
		t.Fatalf("Russian startup notice = %q: %q", title, body)
	}
	_, body = fatalText(launchLanguage(), err, "")
	if body != err.Error() {
		t.Fatalf("unexpected log instructions without a log: %q", body)
	}
}

type writeFunc func([]byte) (int, error)

func (fn writeFunc) Write(p []byte) (int, error) { return fn(p) }

func TestLogOutputContinuesWhenStderrFails(t *testing.T) {
	dir := t.TempDir()
	session, err := crashlog.Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)

	recent := diag.NewLog(16, 4096)
	failing := writeFunc(func([]byte) (int, error) {
		return 0, errors.New("write /dev/stderr: The handle is invalid.")
	})
	out := logOutput(failing, recent, session)

	direct := []byte("motty: started pid=42\n")
	if n, err := out.Write(direct); err != nil || n != len(direct) {
		t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, len(direct))
	}

	logger := log.New(out, "", 0)
	logger.Print("viva render device: direct3d")
	session.Close()

	lines := strings.Join(recent.Lines(), "\n")
	if !strings.Contains(lines, "motty: started pid=42") || !strings.Contains(lines, "viva render device: direct3d") {
		t.Fatalf("recent log missing lines: %q", lines)
	}

	logged, err := os.ReadFile(filepath.Join(dir, "motty.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "motty: started pid=42") || !strings.Contains(string(logged), "viva render device: direct3d") {
		t.Fatalf("motty.log missing lines: %q", logged)
	}
}

func TestLogOutputContinuesAfterShortWriteAndSkipsNil(t *testing.T) {
	shortWriter := writeFunc(func(p []byte) (int, error) {
		if len(p) > 1 {
			return 1, nil
		}
		return len(p), nil
	})
	var sink bytes.Buffer
	out := logOutput(shortWriter, nil, &sink)

	payload := []byte("motty: exiting normally\n")
	if n, err := out.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, len(payload))
	}
	if sink.String() != string(payload) {
		t.Fatalf("sink = %q, want %q", sink.String(), payload)
	}
}

func TestLogOutputWritesToHealthyStderrAndAllSinks(t *testing.T) {
	dir := t.TempDir()
	session, err := crashlog.Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)

	var stderr bytes.Buffer
	recent := diag.NewLog(16, 4096)
	logger := log.New(logOutput(&stderr, recent, session), "", 0)
	logger.Print("motty: healthy output")
	session.Close()

	if !strings.Contains(stderr.String(), "motty: healthy output") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if lines := strings.Join(recent.Lines(), "\n"); !strings.Contains(lines, "motty: healthy output") {
		t.Fatalf("recent = %q", lines)
	}
	logged, err := os.ReadFile(filepath.Join(dir, "motty.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "motty: healthy output") {
		t.Fatalf("motty.log = %q", logged)
	}
}

func TestLogOutputContinuesWhenFileWriterIsClosed(t *testing.T) {
	closed, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	session, err := crashlog.Start(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)

	recent := diag.NewLog(16, 4096)
	logger := log.New(logOutput(closed, recent, session), "", 0)
	logger.Print("motty: after closed stderr")
	session.Close()

	if lines := strings.Join(recent.Lines(), "\n"); !strings.Contains(lines, "motty: after closed stderr") {
		t.Fatalf("recent = %q", lines)
	}
	logged, err := os.ReadFile(filepath.Join(dir, "motty.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logged), "motty: after closed stderr") {
		t.Fatalf("motty.log = %q", logged)
	}
}
