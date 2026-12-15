package sftpclient

import (
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// countingReadRemote wraps the test remote and counts every byte read back
// through a transfer file, so a test can tell whether a resume re-downloaded
// the partial it already has.
type countingReadRemote struct {
	remote
	reads *atomic.Int64
}

func (client countingReadRemote) OpenTransferFile(remotePath string, flags int) (TransferFile, error) {
	file, err := client.remote.OpenTransferFile(remotePath, flags)
	if err != nil {
		return nil, err
	}
	return &countingReadFile{TransferFile: file, reads: client.reads}, nil
}

type countingReadFile struct {
	TransferFile
	reads *atomic.Int64
}

func (file *countingReadFile) Read(p []byte) (int, error) {
	n, err := file.TransferFile.Read(p)
	file.reads.Add(int64(n))
	return n, err
}

func (file *countingReadFile) ReadAt(p []byte, off int64) (int, error) {
	at, ok := file.TransferFile.(io.ReaderAt)
	if !ok {
		return 0, io.ErrNoProgress
	}
	n, err := at.ReadAt(p, off)
	file.reads.Add(int64(n))
	return n, err
}

func countingWorker(t *testing.T) (*Worker, string, *atomic.Int64) {
	t.Helper()
	reads := &atomic.Int64{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return countingReadRemote{remote: base, reads: reads}
	})
	return worker, root, reads
}

// sourceModTime returns a file's modification time, the identity a resume
// records for the source.
func sourceModTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}
