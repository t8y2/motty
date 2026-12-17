package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeContainerRunner struct {
	scripts []string
	run     func(script string) ([]byte, error)
	read    func(script string) (io.ReadCloser, error)
	write   func(script string) (io.WriteCloser, error)
}

func (runner *fakeContainerRunner) Run(_ context.Context, script string) ([]byte, error) {
	runner.scripts = append(runner.scripts, script)
	if runner.run != nil {
		return runner.run(script)
	}
	return nil, nil
}

func (runner *fakeContainerRunner) OpenRead(_ context.Context, script string) (io.ReadCloser, error) {
	runner.scripts = append(runner.scripts, script)
	if runner.read != nil {
		return runner.read(script)
	}
	return io.NopCloser(strings.NewReader("")), nil
}

func (runner *fakeContainerRunner) OpenWrite(_ context.Context, script string) (io.WriteCloser, error) {
	runner.scripts = append(runner.scripts, script)
	if runner.write != nil {
		return runner.write(script)
	}
	return nopWriteCloser{io.Discard}, nil
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestContainerRemoteListsAndStats(t *testing.T) {
	runner := &fakeContainerRunner{}
	runner.run = func(script string) ([]byte, error) {
		switch {
		case strings.Contains(script, "ls -lA"):
			if !strings.Contains(script, "'/data/'") {
				t.Errorf("listing did not add a trailing slash: %q", script)
			}
			return []byte("total 4\ndrwxr-xr-x 2 root root 4096 Dec 17 10:00 logs\n-rw-r--r-- 1 root root 12 Dec 17 10:00 app.log\n"), nil
		case strings.Contains(script, "ls -ldL"):
			if strings.Contains(script, "/data/link") {
				return []byte("lrwxrwxrwx 1 root root 9 Dec 17 10:00 /data/link -> /nowhere\n"), nil
			}
			return []byte("-rw-r--r-- 1 root root 12 Dec 17 10:00 /data/app.log\n"), nil
		case strings.Contains(script, "ls -ld"):
			return []byte("lrwxrwxrwx 1 root root 9 Dec 17 10:00 /data/link -> /data/app.log\n"), nil
		case script == "pwd":
			return []byte("/workspace\n"), nil
		}
		return nil, errors.New("unexpected script: " + script)
	}
	remote := OpenContainer(runner)
	defer remote.Close()
	if !IsContainer(remote) || !IsApproximate(remote) {
		t.Fatal("container backend not recognized")
	}
	if directory, err := remote.Getwd(); err != nil || directory != "/workspace" {
		t.Fatalf("Getwd = %q, %v", directory, err)
	}
	entries, err := remote.ReadDir("/data")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 2 || entries[0].Name() != "logs" || !entries[0].IsDir() || entries[1].Size() != 12 {
		t.Fatalf("ReadDir entries = %#v", entries)
	}
	info, err := remote.(interface {
		Stat(string) (os.FileInfo, error)
	}).Stat("/data/app.log")
	if err != nil || info.Size() != 12 {
		t.Fatalf("Stat = %#v, %v", info, err)
	}
	if _, err := remote.(interface {
		Stat(string) (os.FileInfo, error)
	}).Stat("/data/link"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat on link error = %v", err)
	}
}

func TestContainerRemoteRejectsUnsafePaths(t *testing.T) {
	runner := &fakeContainerRunner{}
	remote := OpenContainer(runner)
	defer remote.Close()
	if _, err := remote.ReadDir("/data\nrm -rf /"); err == nil {
		t.Fatal("newline path was accepted")
	}
	if _, err := remote.Open("/data\x00name"); err == nil {
		t.Fatal("NUL path was accepted")
	}
	if len(runner.scripts) != 0 {
		t.Fatalf("unsafe paths ran scripts: %q", runner.scripts)
	}
}

func TestContainerRemoteOperationsPassQuotedArguments(t *testing.T) {
	runner := &fakeContainerRunner{}
	remote := OpenContainer(runner)
	defer remote.Close()
	operations := []struct {
		run  func() error
		want string
	}{
		{func() error { return remote.(interface{ Mkdir(string) error }).Mkdir("/data/a b") }, "mkdir -p -- '/data/a b'"},
		{func() error { return remote.(interface{ Remove(string) error }).Remove("/data/a') ; id #") }, `rm -f -- '/data/a'\'') ; id #'`},
		{func() error {
			return remote.(interface {
				Symlink(string, string) error
			}).Symlink("../target", "/data/link")
		}, "ln -s -- '../target' '/data/link'"},
		{func() error {
			return remote.(interface {
				Rename(string, string) error
			}).Rename("/data/a", "/data/b")
		}, "mv -- '/data/a' '/data/b'"},
		{func() error {
			return remote.(interface {
				Chmod(string, os.FileMode) error
			}).Chmod("/data/a", 0o755)
		}, "chmod 0755 -- '/data/a'"},
	}
	for _, operation := range operations {
		if err := operation.run(); err != nil {
			t.Fatalf("operation failed: %v", err)
		}
		last := runner.scripts[len(runner.scripts)-1]
		if !strings.Contains(last, operation.want) {
			t.Errorf("script %q does not contain %q", last, operation.want)
		}
	}
}

func TestContainerRemoteMapsErrors(t *testing.T) {
	runner := &fakeContainerRunner{}
	runner.run = func(string) ([]byte, error) {
		return nil, errors.New("ls: cannot access '/missing': No such file or directory")
	}
	remote := OpenContainer(runner)
	defer remote.Close()
	_, err := remote.ReadDir("/missing")
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "/missing") {
		t.Fatalf("ReadDir error = %v", err)
	}
}

func TestContainerRemoteStreamsReadAndResumesWrite(t *testing.T) {
	runner := &fakeContainerRunner{}
	runner.run = func(script string) ([]byte, error) {
		if strings.Contains(script, "ls -ld") {
			return []byte("-rw-r--r-- 1 root root 4 Dec 17 10:00 /data/file\n"), nil
		}
		return nil, nil
	}
	runner.read = func(script string) (io.ReadCloser, error) {
		switch {
		case strings.Contains(script, "exec cat -- '/data/file'"):
			return io.NopCloser(strings.NewReader("data")), nil
		case strings.Contains(script, "exec tail -c +5 -- '/data/file'"):
			return io.NopCloser(strings.NewReader("rest")), nil
		}
		t.Fatalf("read script = %q", script)
		return nil, nil
	}
	var written bytes.Buffer
	runner.write = func(script string) (io.WriteCloser, error) {
		if !strings.Contains(script, "exec cat >> '/data/file'") {
			t.Fatalf("append script = %q", script)
		}
		return nopWriteCloser{&written}, nil
	}
	remote := OpenContainer(runner)
	defer remote.Close()

	reader, err := remote.Open("/data/file")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	contents, err := io.ReadAll(reader)
	if err != nil || string(contents) != "data" {
		t.Fatalf("Open read = %q, %v", contents, err)
	}
	reader.Close()

	resumed, err := remote.Open("/data/file")
	if err != nil {
		t.Fatalf("Open for resume: %v", err)
	}
	if position, err := resumed.(io.Seeker).Seek(4, io.SeekStart); err != nil || position != 4 {
		t.Fatalf("resume download seek = %d, %v", position, err)
	}
	rest, err := io.ReadAll(resumed)
	if err != nil || string(rest) != "rest" {
		t.Fatalf("resumed read = %q, %v", rest, err)
	}
	resumed.Close()

	file, err := remote.(transferRemote).OpenTransferFile("/data/file", os.O_WRONLY|os.O_APPEND)
	if err != nil {
		t.Fatalf("OpenTransferFile: %v", err)
	}
	if position, err := file.Seek(4, io.SeekStart); err != nil || position != 4 {
		t.Fatalf("resume position = %d, %v", position, err)
	}
	if _, err := file.Write([]byte("more")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if written.String() != "more" {
		t.Fatalf("appended bytes = %q", written.String())
	}
}

func TestContainerRemoteCloseCancelsContext(t *testing.T) {
	runner := &fakeContainerRunner{}
	runner.run = func(string) ([]byte, error) {
		return nil, errors.New("cancelled")
	}
	remote := OpenContainer(runner)
	remote.Close()
	start := time.Now()
	if _, err := remote.Getwd(); err == nil {
		t.Fatal("Getwd after Close succeeded")
	}
	if time.Since(start) > time.Second {
		t.Fatal("closed remote did not fail promptly")
	}
}
