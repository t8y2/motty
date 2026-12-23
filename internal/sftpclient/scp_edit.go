package sftpclient

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"

	"motty/internal/scpclient"
)

func (remote *scpRemote) editFileInfo(name string, limit int) (scpclient.Item, error) {
	info, err := remote.client.Stat(name, false)
	if errors.Is(err, os.ErrNotExist) || (err == nil && (!info.Mode.IsRegular() || info.Size > int64(limit))) {
		return info, fmt.Errorf("%w: %s", ErrRemoteChanged, name)
	}
	return info, err
}

// SCP cannot open a file exclusively or rename it through the wire protocol.
// Stage the edit in a private sibling directory and publish it with one move.
func (worker *Worker) replaceSCPDocument(remote *scpRemote, name string, content []byte, revision Revision, limit int, generation uint64) error {
	// A save through a symbolic link writes the file it names and keeps the
	// link, as a system editor does.
	target, err := resolveRemotePath(remote, name)
	if err != nil {
		return err
	}
	name = target
	original, err := remote.editFileInfo(name, limit)
	if err != nil {
		return err
	}
	if original.Mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("scp: cannot preserve special permission bits on %s", name)
	}
	if err := worker.checkDocumentRevision(remote, name, revision, limit, generation); err != nil {
		return err
	}

	parent := path.Dir(name)
	dir := path.Join(parent, ".motty-edit-"+rand.Text())
	if err := remote.run("mkdir -m 700 -- {}", dir); err != nil {
		return err
	}
	staged := path.Join(dir, path.Base(name))
	committed := false
	defer func() {
		if !committed {
			_ = remote.Remove(staged)
		}
		_ = remote.RemoveDirectory(dir)
	}()
	// Writing into a copy preserves its permissions (including ACLs on systems
	// where cp -p carries them). Never publish a copy whose ownership changed.
	if err := remote.run("cp -p -- {} {}", name, staged); err != nil {
		return err
	}
	if err := remote.writeNew(staged, content, original.Mode.Perm()); err != nil {
		return err
	}
	copyInfo, err := remote.client.Stat(staged, false)
	if err != nil {
		return err
	}
	if copyInfo.Mode != original.Mode || copyInfo.UID != original.UID || copyInfo.GID != original.GID {
		return fmt.Errorf("scp: cannot preserve permissions or ownership of %s", name)
	}
	if copyInfo.Size != int64(len(content)) {
		return fmt.Errorf("scp: incomplete upload of %s", name)
	}

	// Check the file type before reading and the permissions again after the
	// read, which can take time on a slow connection.
	if _, err := remote.editFileInfo(name, limit); err != nil {
		return err
	}
	if err := worker.checkDocumentRevision(remote, name, revision, limit, generation); err != nil {
		return err
	}
	current, err := remote.editFileInfo(name, limit)
	if err != nil {
		return err
	}
	if current.Mode != original.Mode || current.UID != original.UID || current.GID != original.GID || current.Size != original.Size {
		return fmt.Errorf("%w: %s", ErrRemoteChanged, name)
	}
	if worker.canceled(generation) {
		return ErrCanceled
	}
	// Both files have the same basename. Naming the parent as the destination
	// makes mv fail if that basename has become a directory.
	if err := remote.run("mv -f -- {} {}", staged, parent); err != nil {
		return err
	}
	committed = true
	return nil
}
