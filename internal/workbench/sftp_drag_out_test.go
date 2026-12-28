package workbench

import (
	"io"
	"os"
	"testing"

	"motty/internal/charset"
	"motty/internal/sftpclient"
)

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
