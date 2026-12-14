package sftpclient

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveLinkAsKeepsTheDestinationThatAppearedAfterRead(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	if err := os.Symlink("../missing", filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	original := requireQueuedResult(t, worker.ReadLink("current"), worker, OperationReadLink)
	if original.Err != nil {
		t.Fatal(original.Err)
	}
	destination := filepath.Join(root, "snapshot")
	if err := os.WriteFile(destination, []byte("other file"), 0600); err != nil {
		t.Fatal(err)
	}
	result := requireQueuedResult(t, worker.SaveLinkAs("snapshot", original.Destination), worker, OperationSaveLinkAs)
	if result.Err == nil {
		t.Fatal("an occupied destination was accepted")
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "other file" {
		t.Fatalf("occupied destination changed: %q, %v", data, err)
	}
}

func TestSaveLinkAsKeepsTheSourceReplacementAfterRead(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	original := filepath.Join(root, "latest")
	target := filepath.Join(root, "missing")
	if err := os.Symlink(target, original); err != nil {
		t.Fatal(err)
	}
	result := requireQueuedResult(t, worker.ReadLink("latest"), worker, OperationReadLink)
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("new occupant"), 0600); err != nil {
		t.Fatal(err)
	}
	saved := requireQueuedResult(t, worker.SaveLinkAs("snapshot", filepath.ToSlash(result.Destination)), worker, OperationSaveLinkAs)
	if saved.Err != nil {
		t.Fatal(saved.Err)
	}
	if data, err := os.ReadFile(original); err != nil || string(data) != "new occupant" {
		t.Fatalf("source replacement changed: %q, %v", data, err)
	}
	if actual, err := os.Readlink(filepath.Join(root, "snapshot")); err != nil || filepath.ToSlash(actual) != filepath.ToSlash(target) {
		t.Fatalf("saved link target = %q, %v", actual, err)
	}
}

func TestSaveLinkAsRejectsAnOccupiedNameWhenOnlyTheNameChanges(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	targets := map[string]string{"original": "../missing", "occupied": "../another-missing"}
	for name, target := range targets {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	original := requireQueuedResult(t, worker.ReadLink("original"), worker, OperationReadLink)
	if original.Err != nil {
		t.Fatal(original.Err)
	}
	result := requireQueuedResult(t, worker.SaveLinkAs("occupied", original.Destination), worker, OperationSaveLinkAs)
	if result.Err == nil {
		t.Fatal("a name-only save replaced an existing link")
	}
	for name, want := range targets {
		got, err := os.Readlink(filepath.Join(root, name))
		if err != nil || filepath.ToSlash(got) != want {
			t.Errorf("%s target = %q, want %q; error %v", name, got, want, err)
		}
	}
}
