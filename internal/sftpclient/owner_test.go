package sftpclient

import (
	"errors"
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
	if strings.HasPrefix(path.Base(name), ".motty.") && strings.HasSuffix(name, ".part") {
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

// A server may omit the UID/GID pair in READDIR even though it supplies it
// in LSTAT. pkg/sftp then returns a non-nil FileStat with both IDs zero.
type sparseOwnerRemote struct {
	*ownerRemote
	explicit bool
}

type explicitOwnerInfo struct{ os.FileInfo }

func (info explicitOwnerInfo) Uid() uint32 { return info.Sys().(*sftp.FileStat).UID }
func (info explicitOwnerInfo) Gid() uint32 { return info.Sys().(*sftp.FileStat).GID }

func (client sparseOwnerRemote) ReadDir(dir string) ([]os.FileInfo, error) {
	infos, err := client.remote.ReadDir(dir)
	for i, info := range infos {
		if info.Mode().IsRegular() {
			stat := *info.Sys().(*sftp.FileStat)
			stat.UID, stat.GID = 0, 0
			infos[i] = ownedInfo{FileInfo: info, stat: &stat}
		}
	}
	return infos, err
}

func (client sparseOwnerRemote) Lstat(name string) (os.FileInfo, error) {
	info, err := client.ownerRemote.Lstat(name)
	if err != nil || !strings.HasSuffix(name, ".part") {
		if err == nil && client.explicit {
			return explicitOwnerInfo{info}, nil
		}
		return info, err
	}
	stat := *info.Sys().(*sftp.FileStat)
	stat.UID, stat.GID = 1000, 1000
	return ownedInfo{FileInfo: info, stat: &stat}, nil
}

func TestFolderUploadRechecksMissingListedOwner(t *testing.T) {
	for _, test := range []struct {
		name     string
		uid, gid uint32
		explicit bool
	}{
		{"different", 4242, 4343, false},
		{"same", 1000, 1000, false},
		{"root group", 4242, 0, false},
		{"root user", 0, 4343, false},
		{"still unknown", 0, 0, false},
		{"explicit root", 0, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var server *ownerRemote
			worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
				server = &ownerRemote{remote: base, ownerUID: test.uid, ownerGID: test.gid}
				return sparseOwnerRemote{server, test.explicit}
			})
			source := t.TempDir()
			target := filepath.Join(root, "tree", "config")
			writeModeFile(t, target, "original", 0o640)
			writeModeFile(t, filepath.Join(source, "config"), "replacement", 0o600)
			id, ok := worker.QueueUpload(source, "tree", true, ExistingReplace)
			result := queueResult(t, id, ok, worker)
			if test.uid == 0 && test.gid == 0 && !test.explicit {
				if len(server.chowns) != 0 {
					t.Fatalf("changed ownership to an unconfirmed identity: %v", server.chowns)
				}
				if !errors.Is(result.Err, errOwnerUnpreserved) {
					t.Fatalf("ambiguous owner: %v", result.Err)
				}
				requireContent(t, target, "original")
				return
			}
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			if test.uid == 1000 && test.gid == 1000 {
				if len(server.chowns) != 0 {
					t.Fatalf("unnecessary owner change: %v", server.chowns)
				}
			} else if len(server.chowns) != 1 || server.chowns[0].uid != test.uid || server.chowns[0].gid != test.gid {
				t.Fatalf("owner changes = %v, want %d:%d", server.chowns, test.uid, test.gid)
			}
			requireContent(t, target, "replacement")
		})
	}
}

func TestFolderUploadRestoresDirectoryModesAfterChownRefused(t *testing.T) {
	for _, source := range []string{"local", "remote"} {
		t.Run(source, func(t *testing.T) { testRefusedFolderChown(t, source == "remote") })
	}
}

func testRefusedFolderChown(t *testing.T, copyRemote bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return sparseOwnerRemote{ownerRemote: &ownerRemote{remote: base, ownerUID: 4242, ownerGID: 4343, chownErr: os.ErrPermission}}
	})
	source := filepath.Join(t.TempDir(), "tree")
	tree := filepath.Join(root, "tree")
	nested := filepath.Join(tree, "nested")
	target := filepath.Join(nested, "config")
	writeModeFile(t, target, "original", 0o640)
	writeModeFile(t, filepath.Join(source, "nested", "config"), "replacement", 0o600)
	chmodAfterWriting(t, nested, 0o500)
	chmodAfterWriting(t, tree, 0o550)
	var id uint64
	var ok bool
	if copyRemote {
		id, ok = worker.QueueRemoteCopy(RemoteCopyRequest{
			Source: remoteSourceFor(filepath.Dir(source)), SourceRoot: "tree", Sources: []string{"tree"},
			Destination: ".", Recursive: true, Policy: ExistingReplace,
		})
	} else {
		id, ok = worker.QueueUpload(source, "tree", true, ExistingReplace)
	}
	if result := queueResult(t, id, ok, worker); !errors.Is(result.Err, errOwnerUnpreserved) || !errors.Is(result.Err, os.ErrPermission) {
		t.Fatalf("upload error = %v, want ownership refusal", result.Err)
	}
	requireContent(t, target, "original")
	requireMode(t, target, 0o640)
	requireMode(t, nested, 0o500)
	requireMode(t, tree, 0o550)
	if files, err := os.ReadDir(nested); err != nil || len(files) != 1 {
		t.Fatalf("after failed upload: %v, %v", files, err)
	}
}

func TestUploadRestoresOwnershipOnlyOnTheStagedReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership is not a Windows file property")
	}
	var server *ownerRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		server = &ownerRemote{remote: base, ownerUID: 4242, ownerGID: 4343}
		return server
	})
	const name = "shared.conf"
	local := filepath.Join(t.TempDir(), name)
	writeModeFile(t, local, "new\n", 0o600)
	id, ok := worker.QueueUpload(local, name, false, ExistingFail)
	if result := queueResult(t, id, ok, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	if len(server.chowns) != 0 {
		t.Fatalf("changed ownership of a new file: %v", server.chowns)
	}
	writeModeFile(t, local, "changed\n", 0o600)
	id, ok = worker.QueueUpload(local, name, false, ExistingReplace)
	if result := queueResult(t, id, ok, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	if len(server.chowns) != 1 {
		t.Fatalf("owner changes = %v, want one", server.chowns)
	}
	change := server.chowns[0]
	if change.uid != 4242 || change.gid != 4343 || !strings.HasSuffix(change.path, ".part") {
		t.Fatalf("owner change = %+v, want 4242:4343 on the staged file", change)
	}
	requireContent(t, filepath.Join(root, name), "changed\n")
}

func TestUploadLeavesOriginalWhenOwnerChangeIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX ownership is not a Windows file property")
	}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return &ownerRemote{remote: base, ownerUID: 4242, ownerGID: 4343, chownErr: os.ErrPermission}
	})
	target := filepath.Join(root, "shared.conf")
	writeModeFile(t, target, "before\n", 0o640)
	local := filepath.Join(t.TempDir(), "shared.conf")
	writeModeFile(t, local, "after\n", 0o600)
	id, ok := worker.QueueUpload(local, "shared.conf", false, ExistingReplace)
	if result := queueResult(t, id, ok, worker); !errors.Is(result.Err, errOwnerUnpreserved) {
		t.Fatalf("upload error = %v, want ownership failure", result.Err)
	}
	requireContent(t, target, "before\n")
	requireMode(t, target, 0o640)
	if matches, _ := filepath.Glob(filepath.Join(root, ".motty.*.part")); len(matches) != 0 {
		t.Fatalf("temporary files = %v", matches)
	}
}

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
