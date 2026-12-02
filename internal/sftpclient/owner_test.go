package sftpclient

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

// ownerRemote presents every file as owned by another account, the way a file
// created by root or a service user looks to the account that opens it, and
// answers the ownership change a save makes on the staged replacement.
type ownerRemote struct {
	remote
	ownerUID, ownerGID uint32
	chownErr           error
	chowns             []chownCall
}

func (client *ownerRemote) Lstat(name string) (os.FileInfo, error) {
	info, err := client.remote.Lstat(name)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(path.Base(name), ".motty.edit-") {
		return info, nil
	}
	stat, ok := info.Sys().(*sftp.FileStat)
	if !ok || stat == nil {
		return info, nil
	}
	owned := *stat
	owned.UID, owned.GID = client.ownerUID, client.ownerGID
	return ownedInfo{FileInfo: info, stat: &owned}, nil
}

func (client *ownerRemote) Chown(name string, uid, gid uint32) error {
	client.chowns = append(client.chowns, chownCall{path: name, uid: uid, gid: gid})
	return client.chownErr
}

type ownedInfo struct {
	os.FileInfo
	stat *sftp.FileStat
}

func (info ownedInfo) Sys() any { return info.stat }

func TestWorkerSavesTextWithTheOriginalOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership is not a Windows file property")
	}
	var owner *ownerRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		owner = &ownerRemote{remote: base, ownerUID: 4242, ownerGID: 4343}
		return owner
	})
	remotePath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(remotePath, []byte("before\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if !worker.OpenText("config.yaml") {
		t.Fatal("open was not queued")
	}
	opened := waitResult(t, worker)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	if !worker.SaveText("config.yaml", "after\n", opened.Document.Revision, false) {
		t.Fatal("save was not queued")
	}
	saved := waitResult(t, worker)
	if saved.Err != nil {
		t.Fatalf("save = %+v", saved)
	}
	if owner == nil || len(owner.chowns) != 1 {
		t.Fatalf("owner changes = %+v, want one request for the staged file", owner)
	}
	change := owner.chowns[0]
	if change.uid != 4242 || change.gid != 4343 {
		t.Fatalf("owner change = %+v, want 4242:4343", change)
	}
	if !strings.HasPrefix(path.Base(change.path), ".motty.edit-") {
		t.Fatalf("owner changed %q, want the staged replacement", change.path)
	}
	if content, err := os.ReadFile(remotePath); err != nil || string(content) != "after\n" {
		t.Fatalf("remote = %q, %v", content, err)
	}
}

func TestWorkerSavesTextInPlaceWhenTheOwnerCannotBePreserved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership is not a Windows file property")
	}
	var owner *ownerRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		owner = &ownerRemote{remote: base, ownerUID: 4242, ownerGID: 4343, chownErr: os.ErrPermission}
		return owner
	})
	remotePath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(remotePath, []byte("before\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	if !worker.OpenText("config.yaml") {
		t.Fatal("open was not queued")
	}
	opened := waitResult(t, worker)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	if !worker.SaveText("config.yaml", "after\n", opened.Document.Revision, false) {
		t.Fatal("save was not queued")
	}
	saved := waitResult(t, worker)
	if saved.Err != nil {
		t.Fatalf("save = %+v", saved)
	}
	after, err := os.Stat(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("a save that cannot preserve the owner must keep the original file")
	}
	if after.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 640", after.Mode().Perm())
	}
	if content, err := os.ReadFile(remotePath); err != nil || string(content) != "after\n" {
		t.Fatalf("remote = %q, %v", content, err)
	}
	if owner == nil || len(owner.chowns) != 1 {
		t.Fatalf("owner changes = %+v, want one refused request", owner)
	}
	if matches, _ := filepath.Glob(filepath.Join(root, ".motty.*.part")); len(matches) != 0 {
		t.Fatalf("temporary files = %v", matches)
	}
}

func TestWorkerDoesNotChangeOwnershipWhenTheOwnerAlreadyMatches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership is not a Windows file property")
	}
	var owner *ownerRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		owner = &ownerRemote{remote: base, ownerUID: uint32(os.Getuid()), ownerGID: uint32(os.Getgid())}
		return owner
	})
	remotePath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(remotePath, []byte("before\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if !worker.OpenText("config.yaml") {
		t.Fatal("open was not queued")
	}
	opened := waitResult(t, worker)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	if !worker.SaveText("config.yaml", "after\n", opened.Document.Revision, false) {
		t.Fatal("save was not queued")
	}
	if saved := waitResult(t, worker); saved.Err != nil {
		t.Fatalf("save = %+v", saved)
	}
	if owner == nil || len(owner.chowns) != 0 {
		t.Fatalf("owner changes = %+v, want none", owner)
	}
}
