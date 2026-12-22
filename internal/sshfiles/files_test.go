package sshfiles

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/sftpclient"
)

type fakeEndpointRemote struct {
	cwd     string
	files   map[string]string
	entries []os.FileInfo
	wdErr   error
	dirErr  error
	closed  bool
}

type fakeFileInfo struct {
	name string
	size int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Unix(1700000000, 0) }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func (r *fakeEndpointRemote) Getwd() (string, error) { return r.cwd, r.wdErr }
func (r *fakeEndpointRemote) ReadDir(string) ([]os.FileInfo, error) {
	if r.dirErr != nil {
		return nil, r.dirErr
	}
	return r.entries, nil
}
func (r *fakeEndpointRemote) Open(path string) (io.ReadCloser, error) {
	if body, ok := r.files[path]; ok {
		return io.NopCloser(strings.NewReader(body)), nil
	}
	return nil, os.ErrNotExist
}
func (r *fakeEndpointRemote) Close() error {
	r.closed = true
	return nil
}

func TestRemotesShareEndpointIdentityUnknownFallsBackToListing(t *testing.T) {
	sameA := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "notes.txt", size: 5}}}
	sameB := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "notes.txt", size: 5}}}
	same, idA, idB := remotesShareEndpointIdentity(sameA, sameB)
	if !same || idA != "" || idB != "" {
		t.Fatalf("expected unknown identity with matching cwd/entries to match, got same=%v idA=%q idB=%q", same, idA, idB)
	}

	diffDir := &fakeEndpointRemote{cwd: "/root", entries: sameA.entries}
	if same, _, _ := remotesShareEndpointIdentity(sameA, diffDir); same {
		t.Fatal("expected unknown identity with different cwd to return false")
	}

	diffEntries := &fakeEndpointRemote{cwd: "/home/user", entries: []os.FileInfo{fakeFileInfo{name: "other.txt", size: 1}}}
	if same, _, _ := remotesShareEndpointIdentity(sameA, diffEntries); same {
		t.Fatal("expected unknown identity with different entries to return false")
	}

	wdErr := &fakeEndpointRemote{cwd: "/home/user", wdErr: errors.New("timeout")}
	if same, _, _ := remotesShareEndpointIdentity(sameA, wdErr); !same {
		t.Fatal("expected unknown identity with Getwd error to keep dedicated transport")
	}
}

func TestRemotesShareEndpointIdentityMismatchRejects(t *testing.T) {
	hostA := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-a",
			"/etc/machine-id":                 "machine-a",
		},
	}
	hostB := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-b",
			"/etc/machine-id":                 "machine-b",
		},
	}
	if same, _, _ := remotesShareEndpointIdentity(hostA, hostB); same {
		t.Fatal("expected different host identities to return false even with identical empty dirs")
	}

	unknown := &fakeEndpointRemote{cwd: "/home/user"}
	if same, _, _ := remotesShareEndpointIdentity(hostA, unknown); same {
		t.Fatal("expected mixed known/unknown host identities to return false")
	}

	hostAClone := &fakeEndpointRemote{
		cwd: "/home/user",
		files: map[string]string{
			"/proc/sys/kernel/random/boot_id": "boot-a",
			"/etc/machine-id":                 "machine-a",
		},
	}
	if same, idA, idB := remotesShareEndpointIdentity(hostA, hostAClone); !same || idA == "" || idA != idB {
		t.Fatalf("expected matching host identities to match, got same=%v idA=%q idB=%q", same, idA, idB)
	}
}

func TestResolveFileEndpointTransientPrimaryError(t *testing.T) {
	primary := &ssh.Client{}
	dedicatedClient := &ssh.Client{}
	dedicated := &fakeEndpointRemote{cwd: "/home/user"}
	reopened := &fakeEndpointRemote{cwd: "/home/user"}
	calls := 0
	open := func(_ context.Context, c *ssh.Client) (sftpclient.Remote, error) {
		if c == primary {
			return nil, errors.New("temporary timeout")
		}
		calls++
		return reopened, nil
	}
	gotClient, gotRemote, primaryUnavailable, _, err := resolveFileEndpointWithIdentity(context.Background(), open, primary, dedicatedClient, dedicated)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotClient != dedicatedClient || gotRemote != reopened {
		t.Fatalf("expected reopened dedicated transport, got client=%p remote=%v", gotClient, gotRemote)
	}
	if primaryUnavailable {
		t.Fatal("transient primary error must not latch primaryUnavailable=true")
	}
	if calls != 1 {
		t.Fatalf("expected dedicated reopen once, got %d", calls)
	}
}
