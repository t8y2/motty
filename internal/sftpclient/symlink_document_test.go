package sftpclient

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Opening a document follows a symbolic link to the regular file it names, so
// a link to an XML file or an image opens like the file itself.
func TestOpenDocumentFollowsSymbolicLinkToRegularFile(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	content := []byte("<root>示例</root>\n")
	if err := os.WriteFile(filepath.Join(root, "data.xml"), content, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("data.xml", filepath.Join(root, "link.xml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("link.xml", filepath.Join(root, "chain.xml")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link.xml", "chain.xml"} {
		result := requireQueuedResult(t, worker.OpenDocument(name, 20<<20), worker, OperationOpenDocument)
		if result.Err != nil {
			t.Fatalf("%s: %v", name, result.Err)
		}
		if !bytes.Equal(result.Data, content) {
			t.Fatalf("%s = %q, want %q", name, result.Data, content)
		}
	}

	if err := os.WriteFile(filepath.Join(root, "large.bin"), bytes.Repeat([]byte("x"), 20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("large.bin", filepath.Join(root, "large-link.bin")); err != nil {
		t.Fatal(err)
	}
	if result := requireQueuedResult(t, worker.OpenDocument("large-link.bin", 10), worker, OperationOpenDocument); !errors.Is(result.Err, ErrPreviewFileTooLarge) {
		t.Fatalf("over-limit link = %v, want ErrPreviewFileTooLarge", result.Err)
	}

	if err := os.Symlink("missing.xml", filepath.Join(root, "dangling.xml")); err != nil {
		t.Fatal(err)
	}
	if result := requireQueuedResult(t, worker.OpenDocument("dangling.xml", 20<<20), worker, OperationOpenDocument); result.Err == nil {
		t.Fatal("dangling link opened")
	}

	if err := os.Mkdir(filepath.Join(root, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("folder", filepath.Join(root, "folder-link")); err != nil {
		t.Fatal(err)
	}
	if result := requireQueuedResult(t, worker.OpenDocument("folder-link", 20<<20), worker, OperationOpenDocument); !errors.Is(result.Err, ErrNotRegularFile) {
		t.Fatalf("folder link = %v, want ErrNotRegularFile", result.Err)
	}
}

// A save through a link replaces the target's bytes and keeps the link, as a
// system editor does.
func TestSaveDocumentKeepsSymbolicLinkAndWritesTarget(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	target := filepath.Join(root, "config.xml")
	if err := os.WriteFile(target, []byte("<old/>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("config.xml", filepath.Join(root, "current.xml")); err != nil {
		t.Fatal(err)
	}
	opened := requireQueuedResult(t, worker.OpenDocument("current.xml", 20<<20), worker, OperationOpenDocument)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	revision := NewRevision(opened.Data, opened.EndpointIdentity)
	revision.Epoch = opened.ClientEpoch
	saved := requireQueuedResult(t, worker.SaveDocument("current.xml", []byte("<new/>\n"), revision, 20<<20), worker, OperationSaveDocument)
	if saved.Err != nil {
		t.Fatal(saved.Err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "<new/>\n" {
		t.Fatalf("target = %q, %v", got, err)
	}
	if link, err := os.Readlink(filepath.Join(root, "current.xml")); err != nil || link != "config.xml" {
		t.Fatalf("link = %q, %v; want config.xml", link, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("target mode = %v, %v; want 0600", info, err)
	}
}

// A link whose target vanished after opening is reported as a change, not
// recreated, and the link itself is kept.
func TestSaveDocumentThroughDanglingSymlinkReportsAChange(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	target := filepath.Join(root, "gone.xml")
	if err := os.WriteFile(target, []byte("<old/>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("gone.xml", filepath.Join(root, "current.xml")); err != nil {
		t.Fatal(err)
	}
	opened := requireQueuedResult(t, worker.OpenDocument("current.xml", 20<<20), worker, OperationOpenDocument)
	if opened.Err != nil {
		t.Fatal(opened.Err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	revision := NewRevision(opened.Data, opened.EndpointIdentity)
	revision.Epoch = opened.ClientEpoch
	saved := requireQueuedResult(t, worker.SaveDocument("current.xml", []byte("<new/>\n"), revision, 20<<20), worker, OperationSaveDocument)
	if !errors.Is(saved.Err, ErrRemoteChanged) {
		t.Fatalf("save through dangling link = %v, want ErrRemoteChanged", saved.Err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("saving recreated the removed target: %v", err)
	}
	if link, err := os.Readlink(filepath.Join(root, "current.xml")); err != nil || link != "gone.xml" {
		t.Fatalf("link = %q, %v; want gone.xml", link, err)
	}
}
