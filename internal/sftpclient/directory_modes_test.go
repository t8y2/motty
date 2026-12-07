package sftpclient

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"motty/internal/scpclient"
)

// chmodAfterWriting sets a mode late enough that the contents can still be
// created, and restores access before the temporary directory is removed: a
// folder without owner write would otherwise fail its own cleanup.
func chmodAfterWriting(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
}

// restoreModeAfter only arranges for a folder to be writable again when the
// temporary directory is removed; it leaves the mode under test in place.
func restoreModeAfter(t *testing.T, path string) {
	t.Helper()
	t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
}

func writeModeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%s mode = %04o, want %04o", path, info.Mode().Perm(), want)
	}
}

func requireContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

// A folder copy carries the source mode of the folder itself, of the folders
// below it and of their files. A folder the source cannot be written to is
// copied after its contents, so it cannot lock the transfer out of itself.
func TestFolderCopyCarriesEveryDirectoryMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	worker, remoteRoot := newProtocolWorker(t)
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "bin", "run.sh"), "#!/bin/sh\n", 0o751)
	if err := os.MkdirAll(filepath.Join(sourceRoot, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(sourceRoot, "bin"), 0o501)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "empty"), 0o703)
	chmodAfterWriting(t, sourceRoot, 0o750)

	id, queued := worker.QueueUpload(sourceRoot, "tree", true, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}

	uploaded := filepath.Join(remoteRoot, "tree")
	restoreModeAfter(t, filepath.Join(uploaded, "bin"))
	requireMode(t, uploaded, 0o750)
	requireMode(t, filepath.Join(uploaded, "bin"), 0o501)
	requireMode(t, filepath.Join(uploaded, "bin", "run.sh"), 0o751)
	requireMode(t, filepath.Join(uploaded, "empty"), 0o703)
	requireContent(t, filepath.Join(uploaded, "bin", "run.sh"), "#!/bin/sh\n")

	downloaded := filepath.Join(t.TempDir(), "tree")
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(downloaded, "bin"), 0o755) })
	id, queued = worker.QueueDownload("tree", downloaded, true, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	requireMode(t, downloaded, 0o750)
	requireMode(t, filepath.Join(downloaded, "bin"), 0o501)
	requireMode(t, filepath.Join(downloaded, "bin", "run.sh"), 0o751)
	requireMode(t, filepath.Join(downloaded, "empty"), 0o703)
	requireContent(t, filepath.Join(downloaded, "bin", "run.sh"), "#!/bin/sh\n")
}

// A copy made earlier leaves the destination folders read-only. A later copy
// into that tree still has to be able to write, and the folders take their own
// previous mode back once it is done, not the source's.
func TestFolderUploadMergesIntoAReadOnlyDestination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	worker, remoteRoot := newProtocolWorker(t)
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "sub", "run.sh"), "version two\n", 0o750)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "sub"), 0o700)

	destination := filepath.Join(remoteRoot, "tree")
	writeModeFile(t, filepath.Join(destination, "sub", "run.sh"), "version one\n", 0o640)
	chmodAfterWriting(t, filepath.Join(destination, "sub"), 0o500)

	id, queued := worker.QueueUpload(sourceRoot, "tree", true, ExistingReplace)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	restoreModeAfter(t, filepath.Join(destination, "sub"))
	requireContent(t, filepath.Join(destination, "sub", "run.sh"), "version two\n")
	requireMode(t, filepath.Join(destination, "sub"), 0o500)
	requireMode(t, filepath.Join(destination, "sub", "run.sh"), 0o640)
}

// Uploading over an existing tree must not take the source's permissions away
// from what is already there: a deployed folder and file keep the modes their
// owner gave them, while entries the upload creates take the source mode.
func TestFolderUploadKeepsExistingDestinationModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	worker, remoteRoot := newProtocolWorker(t)
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "existing.txt"), "version two\n", 0o750)
	writeModeFile(t, filepath.Join(sourceRoot, "added.txt"), "added\n", 0o640)
	if err := os.MkdirAll(filepath.Join(sourceRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourceRoot, "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(sourceRoot, "sub"), 0o700)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "newdir"), 0o710)
	chmodAfterWriting(t, sourceRoot, 0o750)

	destination := filepath.Join(remoteRoot, "tree")
	writeModeFile(t, filepath.Join(destination, "existing.txt"), "version one\n", 0o640)
	if err := os.MkdirAll(filepath.Join(destination, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(destination, "sub"), 0o705)
	chmodAfterWriting(t, destination, 0o775)

	id, queued := worker.QueueUpload(sourceRoot, "tree", true, ExistingReplace)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	restoreModeAfter(t, filepath.Join(destination, "sub"))
	requireContent(t, filepath.Join(destination, "existing.txt"), "version two\n")
	requireMode(t, destination, 0o775)
	requireMode(t, filepath.Join(destination, "existing.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "sub"), 0o705)
	requireMode(t, filepath.Join(destination, "added.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "newdir"), 0o710)
}

// Downloading over an existing tree follows the same rule as uploading: the
// destination keeps its own modes, and only entries the download creates take
// the source mode.
func TestFolderDownloadKeepsExistingLocalModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	worker, remoteRoot := newProtocolWorker(t)
	sourceRoot := filepath.Join(remoteRoot, "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "existing.txt"), "version two\n", 0o750)
	writeModeFile(t, filepath.Join(sourceRoot, "added.txt"), "added\n", 0o640)
	if err := os.MkdirAll(filepath.Join(sourceRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourceRoot, "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(sourceRoot, "sub"), 0o700)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "newdir"), 0o710)
	chmodAfterWriting(t, sourceRoot, 0o750)

	destination := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(destination, "existing.txt"), "version one\n", 0o640)
	if err := os.MkdirAll(filepath.Join(destination, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(destination, "sub"), 0o705)
	chmodAfterWriting(t, destination, 0o775)

	id, queued := worker.QueueDownload("tree", destination, true, ExistingReplace)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	restoreModeAfter(t, filepath.Join(destination, "sub"))
	requireContent(t, filepath.Join(destination, "existing.txt"), "version two\n")
	requireMode(t, destination, 0o775)
	requireMode(t, filepath.Join(destination, "existing.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "sub"), 0o705)
	requireMode(t, filepath.Join(destination, "added.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "newdir"), 0o710)
}

// A server-to-server copy leaves an existing destination tree's permissions
// alone as well, and gives only newly created entries the source mode.
func TestRemoteCopyKeepsExistingDestinationModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	sourceRoot := t.TempDir()
	writeModeFile(t, filepath.Join(sourceRoot, "tree", "existing.txt"), "version two\n", 0o750)
	writeModeFile(t, filepath.Join(sourceRoot, "tree", "added.txt"), "added\n", 0o640)
	if err := os.MkdirAll(filepath.Join(sourceRoot, "tree", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourceRoot, "tree", "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(sourceRoot, "tree", "sub"), 0o700)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "tree", "newdir"), 0o710)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "tree"), 0o750)

	worker, destinationRoot := newProtocolWorker(t)
	destination := filepath.Join(destinationRoot, "tree")
	writeModeFile(t, filepath.Join(destination, "existing.txt"), "version one\n", 0o640)
	if err := os.MkdirAll(filepath.Join(destination, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(destination, "sub"), 0o705)
	chmodAfterWriting(t, destination, 0o775)

	id, queued := worker.QueueRemoteCopy(RemoteCopyRequest{
		Source:      remoteSourceFor(sourceRoot),
		SourceRoot:  "tree",
		Sources:     []string{"tree"},
		Destination: ".",
		Recursive:   true,
		Policy:      ExistingReplace,
	})
	if !queued {
		t.Fatal("remote copy was not queued")
	}
	result := waitTransferResult(t, worker)
	if result.TransferID != id || result.Err != nil {
		t.Fatalf("remote copy result = %+v", result)
	}
	restoreModeAfter(t, filepath.Join(destination, "sub"))
	requireContent(t, filepath.Join(destination, "existing.txt"), "version two\n")
	requireMode(t, destination, 0o775)
	requireMode(t, filepath.Join(destination, "existing.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "sub"), 0o705)
	requireMode(t, filepath.Join(destination, "added.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "newdir"), 0o710)
}

// The SCP fallback carries modes in the protocol, so it restores the modes of
// entries that already existed after the sink applied the source's.
func TestSCPUploadKeepsExistingDestinationModes(t *testing.T) {
	requireLocalSCP(t)
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "existing.txt"), "version two\n", 0o750)
	writeModeFile(t, filepath.Join(sourceRoot, "added.txt"), "added\n", 0o640)
	if err := os.MkdirAll(filepath.Join(sourceRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourceRoot, "newdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(sourceRoot, "sub"), 0o700)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "newdir"), 0o710)
	chmodAfterWriting(t, sourceRoot, 0o750)

	destination := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(destination, "existing.txt"), "version one\n", 0o640)
	if err := os.MkdirAll(filepath.Join(destination, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	chmodAfterWriting(t, filepath.Join(destination, "sub"), 0o705)
	chmodAfterWriting(t, destination, 0o775)

	remote := NewSCP(func(command string) (scpclient.Channel, error) {
		return localEditCommand(t, command)
	})
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	id, queued := worker.QueueUpload(sourceRoot, destination, true, ExistingReplace)
	if result := queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatal(result.Err)
	}
	restoreModeAfter(t, filepath.Join(destination, "sub"))
	requireContent(t, filepath.Join(destination, "existing.txt"), "version two\n")
	requireMode(t, destination, 0o775)
	requireMode(t, filepath.Join(destination, "existing.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "sub"), 0o705)
	requireMode(t, filepath.Join(destination, "added.txt"), 0o640)
	requireMode(t, filepath.Join(destination, "newdir"), 0o710)
}

// Server-to-server copies write into a destination of their own, so they carry
// folder modes there too.
func TestRemoteCopyCarriesDirectoryModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	sourceRoot := t.TempDir()
	writeModeFile(t, filepath.Join(sourceRoot, "tree", "sub", "run.sh"), "#!/bin/sh\n", 0o751)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "tree", "sub"), 0o500)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "tree"), 0o710)

	worker, destinationRoot := newProtocolWorker(t)
	id, queued := worker.QueueRemoteCopy(RemoteCopyRequest{
		Source:      remoteSourceFor(sourceRoot),
		SourceRoot:  "tree",
		Sources:     []string{"tree"},
		Destination: ".",
		Recursive:   true,
		Policy:      ExistingFail,
	})
	if !queued {
		t.Fatal("remote copy was not queued")
	}
	result := waitTransferResult(t, worker)
	if result.TransferID != id || result.Err != nil {
		t.Fatalf("remote copy result = %+v", result)
	}
	copied := filepath.Join(destinationRoot, "tree")
	restoreModeAfter(t, filepath.Join(copied, "sub"))
	requireMode(t, copied, 0o710)
	requireMode(t, filepath.Join(copied, "sub"), 0o500)
	requireMode(t, filepath.Join(copied, "sub", "run.sh"), 0o751)
	requireContent(t, filepath.Join(copied, "sub", "run.sh"), "#!/bin/sh\n")
}

// Carrying a folder's mode is best-effort, as it is for a file: a gateway that
// refuses every SETSTAT must not fail a copy whose contents arrived.
func TestFolderUploadFinishesWhenTheServerRefusesDirectoryModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	refusing := &chmodRefusingRemote{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		refusing.remote = base
		return refusing
	})
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "sub", "run.sh"), "contents\n", 0o700)

	id, queued := worker.QueueUpload(sourceRoot, "tree", true, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if refusing.chmodCalls == 0 {
		t.Fatal("the upload never tried to apply the folder mode")
	}
	requireContent(t, filepath.Join(root, "tree", "sub", "run.sh"), "contents\n")
}

// The SCP fallback writes through OpenSSH's sink, which carries modes in the
// protocol; the local side still has to create each folder writable and apply
// its own mode last.
func TestSCPDownloadCarriesDirectoryModes(t *testing.T) {
	requireLocalSCP(t)
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	sourceRoot := filepath.Join(t.TempDir(), "tree")
	writeModeFile(t, filepath.Join(sourceRoot, "sub", "run.sh"), "#!/bin/sh\n", 0o751)
	chmodAfterWriting(t, filepath.Join(sourceRoot, "sub"), 0o501)
	chmodAfterWriting(t, sourceRoot, 0o750)

	remote := NewSCP(func(command string) (scpclient.Channel, error) {
		return localEditCommand(t, command)
	})
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	target := filepath.Join(t.TempDir(), "tree")
	id, queued := worker.QueueDownload(sourceRoot, target, true, ExistingFail)
	if !queued {
		t.Fatal("download was not queued")
	}
	result := queueResult(t, id, queued, worker)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	restoreModeAfter(t, filepath.Join(target, "sub"))
	requireMode(t, target, 0o750)
	requireMode(t, filepath.Join(target, "sub"), 0o501)
	requireMode(t, filepath.Join(target, "sub", "run.sh"), 0o751)
	requireContent(t, filepath.Join(target, "sub", "run.sh"), "#!/bin/sh\n")
}
