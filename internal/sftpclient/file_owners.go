package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"path"
	"sync"
	"sync/atomic"

	"github.com/pkg/sftp"
)

// errOwnerUnpreserved marks a replacement that cannot be given the original
// file's owner, or cannot be seen to have it. A save then writes in place, which
// keeps the original inode instead of replacing it with one owned by the session
// account. An upload stops and leaves the original as it is.
var errOwnerUnpreserved = errors.New("sftp: cannot preserve the file owner")

// fileOwners gives the files one transfer publishes the owners of the files they
// replace. The rename that publishes a staged file replaces the inode, so without
// this the file would end up owned by the account the session runs as.
type fileOwners struct {
	client transferRemote
	asked  atomic.Uint64 // how many listings were asked for

	mu     sync.Mutex
	listed map[string]ownerListing // the last one of each folder
}

// ownerListing is whose the files in a folder are, by name. The number is what
// asked was with this listing.
type ownerListing struct {
	number uint64
	owners map[string]*sftp.FileStat
}

func newFileOwners(client transferRemote) *fileOwners {
	return &fileOwners{client: client, listed: make(map[string]ownerListing)}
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
	// A replacement keeps this owner, so any listing that has the file will do.
	owners.mu.Lock()
	owner := owners.listed[path.Dir(name)].owners[path.Base(name)]
	owners.mu.Unlock()
	if owner == nil {
		var err error
		if owner, err = owners.ask(name, owners.asked.Load()); err != nil {
			return nil, fmt.Errorf("%w: %w", errOwnerUnpreserved, err)
		}
	}
	if owner == nil {
		return nil, fmt.Errorf("%w: the server does not report it", errOwnerUnpreserved)
	}
	return owner, nil
}

// carry gives the staged file the owner of the one it is about to replace. It then
// looks whether that worked, as a server can accept the change and ignore it. One
// that does not tell whose the staged file is may have done just that. since is what
// asked was once that file was complete: only what the server says about it after
// that counts. An earlier try can have left it there as another account, so the
// files beside it are no guide.
func (owners *fileOwners) carry(staged string, owner *sftp.FileStat, since uint64) error {
	if owner == nil {
		return nil
	}
	current, err := owners.ask(staged, since)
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
	if current, err = owners.ask(staged, owners.asked.Load()); err != nil {
		return err
	}
	if current == nil {
		return fmt.Errorf("%w: the server does not report it for the new file", errOwnerUnpreserved)
	}
	if !sameOwner(current, owner) {
		return fmt.Errorf("%w: the server left it at %d:%d", errOwnerUnpreserved, current.UID, current.GID)
	}
	return nil
}

func sameOwner(a, b *sftp.FileStat) bool { return a.UID == b.UID && a.GID == b.GID }

// ask is whose the file at name is, nil when the server does not tell. JumpServer
// leaves the owner out when it is asked about a path and only has it in a listing,
// so that is where to look next. Any that was asked for later than since will do:
// files that have to wait for one here share the next.
func (owners *fileOwners) ask(name string, since uint64) (*sftp.FileStat, error) {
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
	folder := path.Dir(name)
	owners.mu.Lock()
	defer owners.mu.Unlock()
	listing := owners.listed[folder]
	if listing.number <= since {
		listing = ownerListing{number: owners.asked.Add(1), owners: make(map[string]*sftp.FileStat)}
		infos, err := owners.client.ReadDir(folder)
		if errors.Is(err, os.ErrPermission) {
			// A folder that may not be listed does not tell either. What came
			// before the refusal is not all of it, so that counts for nothing.
			infos, err = nil, nil
		}
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			listing.owners[info.Name()] = reportedOwner(info)
		}
		owners.listed[folder] = listing
	}
	return listing.owners[path.Base(name)], nil
}
