package workbench

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"motty/internal/charset"
	"motty/internal/ftpclient"
	"motty/internal/sftpclient"
)

type promiseFTPAccount struct {
	sftpclient.FTPAccount
	body     string
	size     int64
	current  int64
	closeErr error
}

func (account *promiseFTPAccount) Stat(name string) (ftpclient.Entry, error) {
	return ftpclient.Entry{Name: name, Size: account.size, Mode: 0o644}, nil
}

func (account *promiseFTPAccount) OpenRead(_ string, offset int64) (io.ReadCloser, error) {
	return &promiseFTPStream{Reader: strings.NewReader(account.body[offset:]), account: account}, nil
}

func (account *promiseFTPAccount) Close() error { return nil }

type promiseFTPStream struct {
	io.Reader
	account *promiseFTPAccount
}

func (stream *promiseFTPStream) Close() error {
	stream.account.size = stream.account.current
	return stream.account.closeErr
}

func TestFTPRemoteFilePromiseChecksCompletion(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	for _, tc := range []struct {
		name     string
		body     string
		current  int64
		closeErr error
		wantErr  error
	}{
		{name: "Complete", body: "0123456789", current: 10},
		{name: "ShortBody", body: "abc", current: 10, wantErr: io.ErrUnexpectedEOF},
		{name: "Aborted", body: "abc", current: 3, closeErr: aborted, wantErr: aborted},
		{name: "AbortedAfterFullBody", body: "0123456789", current: 10, closeErr: aborted, wantErr: aborted},
		{name: "Shrunk", body: "abc", current: 3},
		{name: "ShrunkToEmpty"},
	} {
		for _, size := range []int64{10, -1} {
			t.Run(tc.name+"/size="+fmt.Sprint(size), func(t *testing.T) {
				account := &promiseFTPAccount{body: tc.body, size: 10, current: tc.current, closeErr: tc.closeErr}
				remote := sftpclient.OpenFTP(func() (sftpclient.FTPAccount, error) { return account, nil }, "")
				promise := remoteFilePromise(func() (sftpclient.Remote, error) { return remote, nil },
					"notes.txt", "/notes.txt", size, func(err error) { t.Fatal(err) })
				reader, err := promise.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(reader)
				reader.Close()
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("promised read error = %v, want %v", err, tc.wantErr)
				}
				if err == nil && string(data) != tc.body {
					t.Fatalf("promised read = %q, want %q", data, tc.body)
				}
			})
		}
	}
}

func TestRemotePromisesDecodeLegacyEncodedNames(t *testing.T) {
	remote := testSFTPRemote()
	fileRaw, err := charset.EncodeFilename("报告.txt", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	folderRaw, err := charset.EncodeFilename("资料", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	childRaw, err := charset.EncodeFilename("说明.txt", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	remote.mu.Lock()
	remote.entries["/home/test"] = []os.FileInfo{
		workbenchFileInfo{name: fileRaw, size: 5, mode: 0o644},
		workbenchFileInfo{name: folderRaw, mode: os.ModeDir | 0o755},
	}
	remote.entries["/home/test/"+folderRaw] = []os.FileInfo{
		workbenchFileInfo{name: childRaw, size: 4, mode: 0o644},
	}
	remote.files["/home/test/"+fileRaw] = []byte("hello")
	remote.files["/home/test/"+folderRaw+"/"+childRaw] = []byte("test")
	remote.mu.Unlock()

	var failures []error
	promises := remotePromises(func() (sftpclient.Remote, error) { return remote, nil }, "/home/test",
		[]sftpclient.Entry{
			{Name: fileRaw, Size: 5, Mode: 0o644},
			{Name: folderRaw, Mode: os.ModeDir | 0o755},
		}, "GBK", func(err error) { failures = append(failures, err) })
	if len(failures) != 0 {
		t.Fatalf("promise failures = %v", failures)
	}
	if len(promises) != 2 || promises[0].Name != "报告.txt" || promises[1].Name != "资料" || !promises[1].Directory {
		t.Fatalf("promises = %+v", promises)
	}
	reader, err := promises[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(body) != "hello" {
		t.Fatalf("promised file = %q, %v", body, err)
	}
	children, err := promises[1].List()
	if err != nil || len(children) != 1 || children[0].Name != "说明.txt" {
		t.Fatalf("promised folder changes = %+v, %v", children, err)
	}
	reader, err = children[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	body, err = io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(body) != "test" {
		t.Fatalf("promised child = %q, %v", body, err)
	}
}
