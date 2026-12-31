package sftpclient

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

// remoteFolders looks after the permission bits of the folders one transfer
// writes into. A folder has to be open to its owner while it is being filled, and
// every way a transfer can end has to leave it with the bits it should keep.
type remoteFolders struct {
	worker                 *Worker
	client                 transferRemote
	generation, transferID uint64
	// strict is for merging an archive, which has always given its folders their
	// final mode even when it stops short, and reported a refusal. An ordinary
	// transfer does not fail over that, as it does not for a file, but only over a
	// request that is never answered.
	strict bool

	mu   sync.Mutex
	list []remoteFolder // a folder comes after the one that holds it
	// tooOpen are new folders that the server made open to more accounts than their
	// source, and refused to close to them. Nothing may go into these.
	tooOpen []string
}

type remoteFolder struct {
	path string
	// made is for a folder that the transfer made, this time or when it was tried before.
	made bool
	// now is what the folder has, unknownMode while the server has not said.
	now os.FileMode
	// final is what it keeps once everything is in it, and partial what it keeps
	// when the transfer stops short.
	final, partial os.FileMode
}

// unknownMode is no mode a folder can have, unlike zero.
const unknownMode = os.ModeType

// add makes a folder ready to be filled. info describes a folder that was there
// before the transfer, which gets its own mode back in the end. It is nil for one
// the transfer just made, which ends up with the mode of its source.
func (folders *remoteFolders) add(source directoryMode, info os.FileInfo) error {
	folder := remoteFolder{path: source.path, now: unknownMode}
	if folders.recall(folder.path) {
		// If it is there by now, then only because the transfer made it.
		info = nil
	}
	var err error
	switch {
	case info != nil:
		folder.now = chmodBits(info)
		folder.final, folder.partial = folder.now, folder.now
		if folder.now&0o300 != 0o300 {
			// A refusal is left for the write to report, which may work anyway.
			if err = folders.setMode(&folder, folder.now|0o700); !errors.Is(err, ErrUploadFinalizeTimeout) {
				err = nil
			}
		}
	case source.skip:
		return nil
	default:
		// Without a word from the server, its default is taken to be the usual one.
		folder.made = true
		folder.final, folder.partial = source.mode.Perm(), source.mode.Perm()&0o755
		if !IsFTP(folders.client) {
			err = folders.limit(&folder)
		}
	}
	folders.mu.Lock()
	folders.list = append(folders.list, folder)
	folders.mu.Unlock()
	return err
}

// limit takes from a new folder what the server's default gives to accounts its
// source shuts out, and leaves what the source allows beyond that for when the
// folder is complete. It runs before anything is in the folder, because a transfer
// that loses its connection cannot do it later, and nothing goes into the folder
// where the server refuses it. FTP has to do without: looking a folder up can cost
// it a data connection, and still end in a guess at the mode.
func (folders *remoteFolders) limit(folder *remoteFolder) error {
	name, made := folder.path, os.FileMode(0)
	err := folders.request("stat", func() error {
		info, err := folders.client.Lstat(name)
		if err == nil {
			made = chmodBits(info)
		}
		return err
	})
	if errors.Is(err, ErrUploadFinalizeTimeout) {
		return err
	}
	if made&0o700 != 0o700 && made&0o077&^folder.final == 0 {
		// The server did not say, or there is nothing to take.
		return nil
	}
	folder.now = made
	folder.partial = made&^(os.ModePerm&^folder.final) | folder.final&0o700
	err = folders.setMode(folder, folder.partial|0o700)
	if err == nil || errors.Is(err, ErrUploadFinalizeTimeout) {
		return err
	}
	folders.mu.Lock()
	folders.tooOpen = append(folders.tooOpen, name)
	folders.mu.Unlock()
	return fmt.Errorf("sftp: the server keeps %s open to more accounts than its source: %w", name, err)
}

// finish leaves every folder with the mode it should keep, deepest first, so a
// mode that removes write or search access cannot close the transfer out of the
// folders below it. cause is what stopped the transfer short, if anything did.
// A cancel leaves the connection open, so it puts the folders back like any other
// failure. A folder that stayed too open is taken away again before that: the next
// transfer would find it there and fill it.
func (folders *remoteFolders) finish(cause error) error {
	for _, name := range folders.tooOpen {
		if folders.worker.canceled(folders.generation) {
			break
		}
		remover, ok := folders.client.(remoteDirectoryRemover)
		if ok && folders.request("rmdir", func() error { return remover.RemoveDirectory(name) }) == nil {
			// What has that name from now on is not the transfer's.
			folders.list = slices.DeleteFunc(folders.list, func(folder remoteFolder) bool { return folder.path == name })
		}
	}
	failures := []error{cause}
	for index := range slices.Backward(folders.list) {
		if folders.worker.canceled(folders.generation) {
			break
		}
		folder := &folders.list[index]
		mode := folder.final
		if cause != nil && !folders.strict {
			mode = folder.partial
		}
		err := folders.setMode(folder, mode)
		silent := errors.Is(err, ErrUploadFinalizeTimeout)
		if silent || err != nil && folders.strict {
			failures = append(failures, err)
		}
		if silent {
			break
		}
	}
	if len(failures) > 1 {
		cause = errors.Join(failures...)
	}
	if cause != nil {
		folders.remember()
	}
	return cause
}

// remember keeps the new folders that may still be open to more accounts than their
// source for another try of the transfer, by itself or with Retry. That one finds
// them there, and would fill them like folders that always were.
func (folders *remoteFolders) remember() {
	worker := folders.worker
	worker.mu.Lock()
	defer worker.mu.Unlock()
	record := worker.transferLocked(folders.transferID)
	if record == nil {
		return
	}
	for _, folder := range folders.list {
		if folder.made && (folder.now == unknownMode || folder.now&0o077&^folder.final != 0) {
			record.openFolders = append(record.openFolders, folder.path)
		}
	}
}

// recall says whether the transfer made the folder that is there now and could not
// close it, a moment ago or when it was tried before. The folder is new once more
// then, so its name is taken off the lists.
func (folders *remoteFolders) recall(name string) bool {
	take := func(list *[]string) bool {
		before := len(*list)
		*list = slices.DeleteFunc(*list, func(folder string) bool { return folder == name })
		return len(*list) < before
	}
	folders.mu.Lock()
	found := take(&folders.tooOpen)
	folders.mu.Unlock()
	worker := folders.worker
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if record := worker.transferLocked(folders.transferID); record != nil {
		found = take(&record.openFolders) || found
	}
	return found
}

// setMode does nothing for a folder that already has mode.
func (folders *remoteFolders) setMode(folder *remoteFolder, mode os.FileMode) error {
	if folder.now == mode {
		return nil
	}
	name := folder.path
	err := folders.request("chmod", func() error { return folders.client.Chmod(name, mode) })
	if err == nil {
		folder.now = mode
	} else if errors.Is(err, ErrUploadFinalizeTimeout) {
		folder.now = unknownMode
	}
	return err
}

// request waits as long as the commit of an upload does for each of its steps,
// but once the user gave up, only for the moment a canceled upload gets.
func (folders *remoteFolders) request(stage string, action func() error) error {
	worker := folders.worker
	window := worker.finalizeWindow()
	if worker.canceledByUser(folders.transferID) {
		window = min(window, worker.cancelGrace)
	}
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	return worker.finalizeWithin(&timer, window, folders.generation, folders.transferID, stage, action)
}

// chmodBits are the bits of a described path that Chmod can set.
func chmodBits(info os.FileInfo) os.FileMode {
	return info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
}
