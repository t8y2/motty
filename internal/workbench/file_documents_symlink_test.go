package workbench

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func requireWorkbenchSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("Windows account lacks symbolic-link privilege: %v", err)
		}
		t.Fatal(err)
	}
}

// A local link to a text file opens and saves the target, as a system editor
// does, and leaves the link pointing at it.
func TestLocalSymlinkXMLDocumentReadsAndSavesTheTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.xml")
	link := filepath.Join(dir, "current.xml")
	if err := os.WriteFile(target, []byte("<old/>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireWorkbenchSymlink(t, "config.xml", link)

	data, err := readLocalDocument(link, 20<<20)
	if err != nil || string(data) != "<old/>\n" {
		t.Fatalf("read = %q, %v; want the target's bytes", data, err)
	}
	revision := sftpclient.NewRevision(data, "")
	if err := saveLocalDocument(link, []byte("<new/>\n"), revision); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "<new/>\n" {
		t.Fatalf("target = %q, %v; want the saved bytes", got, err)
	}
	if current, err := os.Readlink(link); err != nil || current != "config.xml" {
		t.Fatalf("link = %q, %v; want config.xml", current, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("target mode = %v, %v; want 0600", info, err)
	}
}

// Opening a local link to an image shows the image its target holds.
func TestOpeningLocalSymlinkImageShowsTheImage(t *testing.T) {
	dir := testProfileDir(t)
	state := newTestState(t, Options{
		StatePath:      filepath.Join(dir, "state.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
	})
	_, session := addConnectedTestSession(t, state, 301, "local", "127.0.0.1")
	view := &sftpView{local: true, localOnly: true}
	session.files = view

	folder := t.TempDir()
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(folder, "shot.png")
	if err := os.WriteFile(target, pngData.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, "latest.png")
	requireWorkbenchSymlink(t, "shot.png", link)

	state.openFileWindow(view, link, true)
	deadline := time.Now().Add(5 * time.Second)
	var doc *fileDocument
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if len(state.documentTabs) == 1 {
			doc = state.documentTabs[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if doc == nil {
		t.Fatalf("viewer did not open the link; panel status %q", view.status.text)
	}
	if doc.name != "latest.png" || doc.image == nil || !doc.ready || doc.problem != "" {
		t.Fatalf("document = name %q image %v ready %v problem %q", doc.name, doc.image != nil, doc.ready, doc.problem)
	}
}

// A file removed after it was opened is still reported as changed on save,
// whether it was opened directly or through a link.
func TestLocalSaveReportsARemovedFileAsChanged(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "gone.xml")
	link := filepath.Join(dir, "gone-link.xml")
	requireWorkbenchSymlink(t, "gone.xml", link)
	revision := sftpclient.NewRevision([]byte("old"), "")
	for _, location := range []string{target, link} {
		if err := saveLocalDocument(location, []byte("new"), revision); !errors.Is(err, sftpclient.ErrRemoteChanged) {
			t.Fatalf("save %s = %v, want ErrRemoteChanged", filepath.Base(location), err)
		}
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("saving recreated the removed target: %v", err)
	}
}
