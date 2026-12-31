package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// shellRunner runs the listing in a local shell with a fake `ls`, for the adb
// and the container backend alike.
type shellRunner struct{ bin string }

func (runner shellRunner) run(script string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+runner.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = strings.TrimSpace(stdout.String())
		}
		return stdout.Bytes(), errors.New(message)
	}
	return stdout.Bytes(), nil
}

type shellDeviceRunner struct{ shellRunner }

func (runner shellDeviceRunner) Run(command string) ([]byte, error) { return runner.run(command) }
func (shellDeviceRunner) OpenRead(string) (io.ReadCloser, error)    { return nil, ErrUnsupported }
func (shellDeviceRunner) OpenWrite(string, bool) (io.WriteCloser, error) {
	return nil, ErrUnsupported
}

type shellContainerRunner struct{ shellRunner }

func (runner shellContainerRunner) Run(_ context.Context, script string) ([]byte, error) {
	return runner.run(script)
}
func (shellContainerRunner) OpenRead(context.Context, string) (io.ReadCloser, error) {
	return nil, ErrUnsupported
}
func (shellContainerRunner) OpenWrite(context.Context, string) (io.WriteCloser, error) {
	return nil, ErrUnsupported
}
func (shellContainerRunner) AcquireWrite(context.Context) (func(), error) {
	return func() {}, nil
}

func TestReadDirWhenLsReportsAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	const rows = `echo "total 8"
echo "drwxr-xr-x 2 root root 4096 2026-12-06 11:00 data"
echo "-rw-r--r-- 1 root root    5 2026-12-06 11:00 notes.txt"
`
	for _, test := range []struct {
		name, ls string
		want     []string
		wantErr  error
	}{
		{name: "one entry is denied", want: []string{"data", "notes.txt"},
			ls: `echo "ls: //init.rc: Permission denied" >&2` + "\n" + rows + "exit 1\n"},
		{name: "the folder is denied", wantErr: os.ErrPermission,
			ls: `echo "ls: /data/: Permission denied" >&2; echo "total 0"; exit 1` + "\n"},
		{name: "the folder is missing", wantErr: os.ErrNotExist,
			ls: `echo "ls: /data/: No such file or directory" >&2; exit 1` + "\n"},
		// The shell goes away with ls, as when the connection drops.
		{name: "the listing is cut off", ls: rows + "kill -9 $PPID\n", wantErr: errAny},
	} {
		t.Run(test.name, func(t *testing.T) {
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "ls"), []byte("#!/bin/sh\n"+test.ls), 0o755); err != nil {
				t.Fatal(err)
			}
			container := OpenContainer(shellContainerRunner{shellRunner{bin}})
			defer container.Close()
			for name, remote := range map[string]Remote{
				"adb":       OpenDevice(shellDeviceRunner{shellRunner{bin}}),
				"container": container,
			} {
				infos, err := remote.ReadDir("/")
				if test.wantErr != nil {
					if err == nil || test.wantErr != errAny && !errors.Is(err, test.wantErr) {
						t.Errorf("%s: ReadDir = %d entries, %v, want %v", name, len(infos), err, test.wantErr)
					}
					continue
				}
				if err != nil {
					t.Errorf("%s: ReadDir: %v", name, err)
					continue
				}
				var got []string
				for _, info := range infos {
					got = append(got, info.Name())
				}
				if strings.Join(got, ",") != strings.Join(test.want, ",") {
					t.Errorf("%s: names = %q, want %q", name, got, test.want)
				}
			}
		})
	}
}

var errAny = errors.New("any error")
