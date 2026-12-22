package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type closeErrTransferRemote struct {
	remote
	closeErr error
}

func (client closeErrTransferRemote) OpenTransferFile(remotePath string, flags int) (TransferFile, error) {
	file, err := client.remote.OpenTransferFile(remotePath, flags)
	if err != nil {
		return nil, err
	}
	return &closeErrTransferFile{TransferFile: file, closeErr: client.closeErr}, nil
}

type closeErrTransferFile struct {
	TransferFile
	closeErr error
}

func (file *closeErrTransferFile) Close() error {
	_ = file.TransferFile.Close()
	return file.closeErr
}

type legacyCloseErrRemote struct {
	base     Remote
	closeErr error
}

func (r legacyCloseErrRemote) ReadDir(path string) ([]os.FileInfo, error) {
	return r.base.ReadDir(path)
}
func (r legacyCloseErrRemote) Getwd() (string, error) { return r.base.Getwd() }
func (r legacyCloseErrRemote) Close() error           { return r.base.Close() }
func (r legacyCloseErrRemote) Open(path string) (io.ReadCloser, error) {
	rc, err := r.base.Open(path)
	if err != nil {
		return nil, err
	}
	return closeErrReadCloser{ReadCloser: rc, closeErr: r.closeErr}, nil
}

type closeErrReadCloser struct {
	io.ReadCloser
	closeErr error
}

func (rc closeErrReadCloser) Close() error {
	_ = rc.ReadCloser.Close()
	return rc.closeErr
}

func TestDownloadCloseErrorAfterCommitCompletes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "EOF", closeErr: io.EOF},
		{name: "CloseFailure", closeErr: errors.New("channel closed on handle close")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
				return closeErrTransferRemote{remote: base, closeErr: tc.closeErr}
			})
			defer worker.Close()

			payload := bytes.Repeat([]byte("xlsx-data-"), 820)
			remotePath := "20261221.xlsx"
			if err := os.WriteFile(filepath.Join(root, remotePath), payload, 0o777); err != nil {
				t.Fatal(err)
			}
			localPath := filepath.Join(t.TempDir(), remotePath)

			if !worker.Download(remotePath, localPath) {
				t.Fatal("Download returned false")
			}
			result := waitResult(t, worker)
			if result.Err != nil {
				t.Fatalf("result.Err = %v, want nil after committed download", result.Err)
			}
			snaps := worker.Transfers(nil)
			if len(snaps) == 0 || snaps[0].State != TransferCompleted {
				t.Fatalf("transfer snapshot = %+v, want TransferCompleted", snaps)
			}
			got, err := os.ReadFile(localPath)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("downloaded file mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
			}
		})
	}
}

func TestLegacyDownloadCloseErrorAfterCommitCompletes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "EOF", closeErr: io.EOF},
		{name: "CloseFailure", closeErr: errors.New("close failed after commit")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
				return legacyCloseErrRemote{base: base, closeErr: tc.closeErr}
			})
			defer worker.Close()

			payload := bytes.Repeat([]byte("legacy-data-"), 128)
			remotePath := "report.xlsx"
			if err := os.WriteFile(filepath.Join(root, remotePath), payload, 0o644); err != nil {
				t.Fatal(err)
			}
			localPath := filepath.Join(t.TempDir(), remotePath)

			if !worker.Download(remotePath, localPath) {
				t.Fatal("Download returned false")
			}
			result := waitResult(t, worker)
			if result.Err != nil {
				t.Fatalf("result.Err = %v, want nil after committed legacy download", result.Err)
			}
			got, err := os.ReadFile(localPath)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("downloaded file mismatch: err=%v len=%d want=%d", err, len(got), len(payload))
			}
		})
	}
}
