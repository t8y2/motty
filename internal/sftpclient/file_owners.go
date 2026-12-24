package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path"
	"sync"

	"github.com/pkg/sftp"
)

// errOwnerUnpreserved marks a replacement that cannot be given the original
// file's owner. A save then writes in place, which keeps the original inode
// instead of replacing it with one owned by the session account. An upload stops
// and leaves the original as it is.
var errOwnerUnpreserved = errors.New("sftp: cannot preserve the file owner")

// fileOwners gives the files one transfer publishes the owners of the files they
// replace. The rename that publishes a staged file replaces the inode, so without
// this the file would end up owned by the account the session runs as.
type fileOwners struct {
	client transferRemote

	mu sync.Mutex
	// listed has the owners that listings told, by path. The path of a folder
	// with a slash after it stands for what the session makes in that folder,
	// which all has one owner.
	listed map[string]*sftp.FileStat
}

func newFileOwners(client transferRemote) *fileOwners {
	return &fileOwners{client: client, listed: make(map[string]*sftp.FileStat)}
}

// original is the owner a replacement of the file at name has to be given. info
// is the description the transfer already has of that file. The owner is nil on a
// remote whose files have no numeric one to carry over (FTP, a container), and an
// error where they do and the server does not say which.
func (owners *fileOwners) original(name string, info os.FileInfo) (*sftp.FileStat, error) {
	if _, numeric := info.Sys().(*sftp.FileStat); !numeric {
		return nil, nil
	}
	if owner := reportedOwner(info); owner != nil {
		return owner, nil
	}
	owner, err := owners.ask(name, path.Clean(name))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errOwnerUnpreserved, err)
	}
	if owner == nil {
		return nil, fmt.Errorf("%w: the server does not report it", errOwnerUnpreserved)
	}
	return owner, nil
}

// carry gives the staged file the owner of the one it is about to replace. It then
// looks whether that worked, as a server can accept the change and ignore it. Only
// one that tells nothing of the staged file is taken at its word.
func (owners *fileOwners) carry(staged string, owner *sftp.FileStat) error {
	if owner == nil {
		return nil
	}
	current, err := owners.ask(staged, path.Dir(staged)+"/")
	if err != nil {
		return err
	}
	if current != nil && sameOwner(current, owner) {
		return nil
	}
	changer, ok := owners.client.(interface {
		Chown(string, uint32, uint32) error
	})
	if !ok {
		return fmt.Errorf("%w: the server cannot change ownership", errOwnerUnpreserved)
	}
	if err := changer.Chown(staged, owner.UID, owner.GID); err != nil {
		return fmt.Errorf("%w: %w", errOwnerUnpreserved, err)
	}
	owners.mu.Lock()
	delete(owners.listed, path.Clean(staged))
	owners.mu.Unlock()
	if current, err = owners.ask(staged, path.Clean(staged)); err != nil {
		return err
	}
	if current != nil && !sameOwner(current, owner) {
		return fmt.Errorf("%w: the server left it at %d:%d", errOwnerUnpreserved, current.UID, current.GID)
	}
	return nil
}

func sameOwner(a, b *sftp.FileStat) bool { return a.UID == b.UID && a.GID == b.GID }

// ask is whose the file at name is, nil when the server does not tell. JumpServer
// leaves the owner out when it is asked about a path and only has it in a listing,
// so that is where to look next, unless an earlier one told what key stands for.
func (owners *fileOwners) ask(name, key string) (*sftp.FileStat, error) {
	info, exists, err := remoteLstat(owners.client, name)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("sftp: file disappeared: %s", name)
	}
	if owner := reportedOwner(info); owner != nil {
		return owner, nil
	}
	owners.mu.Lock()
	defer owners.mu.Unlock()
	if owner := owners.listed[key]; owner != nil {
		return owner, nil
	}
	folder := path.Dir(name)
	infos, err := owners.client.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, info := range infos {
		owners.listed[path.Join(folder, info.Name())] = reportedOwner(info)
	}
	owners.listed[key] = owners.listed[path.Clean(name)]
	return owners.listed[key], nil
}
