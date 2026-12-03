package sftpclient

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"motty/internal/scpclient"
)

// Run OpenSSH's real source and sink in a temporary directory, in place of
// the exec channel an SSH session supplies. No SSH server is required.
type editCommandChannel struct {
	io.ReadCloser
	stdin  io.WriteCloser
	cmd    *exec.Cmd
	stderr bytes.Buffer
	wait   func() error
}

func (c *editCommandChannel) Write(p []byte) (int, error) { return c.stdin.Write(p) }
func (c *editCommandChannel) CloseWrite() error           { return c.stdin.Close() }
func (c *editCommandChannel) Wait() error                 { return c.wait() }
func (c *editCommandChannel) Stderr() string              { return c.stderr.String() }
func (c *editCommandChannel) Close() error {
	_ = c.stdin.Close()
	_ = c.ReadCloser.Close()
	_ = c.cmd.Process.Kill()
	_ = c.wait()
	return nil
}

func localEditCommand(t *testing.T, command string) (scpclient.Channel, error) {
	cmd := exec.CommandContext(t.Context(), "sh", "-c", command)
	c := &editCommandChannel{cmd: cmd, wait: sync.OnceValue(cmd.Wait)}
	var err error
	c.ReadCloser, err = cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	c.stdin, err = cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = &c.stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	return c, nil
}

type interruptedEditUpload struct{ scpclient.Channel }

func (c interruptedEditUpload) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("edited")) {
		n, _ := c.Channel.Write(p[:2])
		return n, io.ErrClosedPipe
	}
	return c.Channel.Write(p)
}

func requireLocalSCP(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell and scp")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		t.Skip("OpenSSH scp unavailable")
	}
}

func TestSCPSavesEditedDocument(t *testing.T) {
	requireLocalSCP(t)
	for _, scenario := range []string{"save", "interrupted", "changed before save", "changed during upload", "replaced with symlink", "special mode", "permissions changed during final read"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			name := filepath.Join(dir, "it's a config.json")
			original := "\xef\xbb\xbfbefore\n"
			if err := os.WriteFile(name, []byte(original), 0640); err != nil {
				t.Fatal(err)
			}
			want := original
			wantMode := os.FileMode(0640)
			if scenario == "special mode" {
				wantMode |= os.ModeSticky
			}
			if err := os.Chmod(name, wantMode); err != nil {
				t.Fatal(err)
			}
			if scenario == "permissions changed during final read" {
				wantMode = 0600
			}
			reads := 0
			remote := NewSCP(func(command string) (scpclient.Channel, error) {
				if strings.HasPrefix(command, "scp -f ") {
					reads++
					if scenario == "permissions changed during final read" && reads == 3 {
						if err := os.Chmod(name, wantMode); err != nil {
							return nil, err
						}
					}
				}
				if strings.HasPrefix(command, "scp -t ") {
					switch scenario {
					case "changed before save":
						return nil, errors.New("started upload despite a stale revision")
					case "changed during upload":
						if err := os.WriteFile(name, []byte("other editor"), 0640); err != nil {
							return nil, err
						}
					case "replaced with symlink":
						if err := os.Rename(name, name+".other"); err != nil {
							return nil, err
						}
						if err := os.Symlink(name+".other", name); err != nil {
							return nil, err
						}
					case "interrupted":
						ch, err := localEditCommand(t, command)
						if err != nil {
							return nil, err
						}
						return interruptedEditUpload{ch}, nil
					}
				}
				return localEditCommand(t, command)
			})
			w := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer w.Close()
			w.OpenText(name)
			opened := <-w.Results()
			if opened.Err != nil || !opened.Document.UTF8BOM {
				t.Fatalf("opening: %+v", opened)
			}
			if scenario == "changed before save" {
				if err := os.WriteFile(name, []byte("other editor"), 0640); err != nil {
					t.Fatal(err)
				}
			}
			w.SaveText(name, "edited\n", opened.Document.Revision, true)
			saved := <-w.Results()
			switch scenario {
			case "save":
				if saved.Err != nil {
					t.Fatal(saved.Err)
				}
				want = "\xef\xbb\xbfedited\n"
			case "interrupted":
				if !errors.Is(saved.Err, io.ErrClosedPipe) {
					t.Fatalf("upload error = %v", saved.Err)
				}
			case "special mode":
				if saved.Err == nil {
					t.Fatal("saved a file with special permission bits")
				}
			case "changed before save", "changed during upload", "replaced with symlink", "permissions changed during final read":
				if !errors.Is(saved.Err, ErrRemoteChanged) {
					t.Fatalf("conflict = %v", saved.Err)
				}
				if scenario == "changed before save" || scenario == "changed during upload" {
					want = "other editor"
				}
				if scenario == "replaced with symlink" {
					if _, err := os.Readlink(name); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := os.ReadFile(name)
			if err != nil || string(got) != want {
				t.Fatalf("file = %q, %v; want %q", got, err, want)
			}
			info, err := os.Stat(name)
			if err != nil || info.Mode() != wantMode {
				t.Fatalf("mode = %v, %v", info, err)
			}
			matches, err := filepath.Glob(filepath.Join(dir, ".motty*"))
			if err != nil || len(matches) != 0 {
				t.Fatalf("staging files left: %v, %v", matches, err)
			}
		})
	}
}

func TestSCPSavesExternalEditorBytes(t *testing.T) {
	requireLocalSCP(t)
	name := filepath.Join(t.TempDir(), "external.bin")
	original := []byte{0, 0xff, 42}
	if err := os.WriteFile(name, original, 0600); err != nil {
		t.Fatal(err)
	}
	remote := NewSCP(func(command string) (scpclient.Channel, error) {
		return localEditCommand(t, command)
	})
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.OpenBinary(name)
	opened := <-worker.Results()
	if opened.Err != nil || !bytes.Equal(opened.Data, original) {
		t.Fatalf("open returned %x, %v", opened.Data, opened.Err)
	}
	edited := []byte{0xe9, 0, 0xff, 0x61}
	worker.SaveBinary(name, edited, sha256.Sum256(opened.Data))
	if result := <-worker.Results(); result.Err != nil {
		t.Fatal(result.Err)
	}
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, edited) {
		t.Fatalf("file = %x, %v; want %x", got, err, edited)
	}
}
