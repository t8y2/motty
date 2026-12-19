package sftpclient

import (
	"io/fs"
	"slices"
	"testing"
)

func TestSortEntriesFoldersFirstThenNameIgnoringCase(t *testing.T) {
	entries := []Entry{
		{Name: "b.txt"},
		{Name: "Zeta", Mode: fs.ModeDir},
		{Name: "B.txt"},
		{Name: "中文.txt"},
		{Name: "alpha", Mode: fs.ModeDir},
		{Name: "a.txt"},
		{Name: "A.txt"},
	}
	SortEntries(entries)
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name)
	}
	want := []string{"alpha", "Zeta", "A.txt", "a.txt", "B.txt", "b.txt", "中文.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestSortEntriesPreservesMetadataAcrossCycles(t *testing.T) {
	entries := []Entry{
		{Name: "z", Owner: "one", Size: 42}, {Name: "notes", Group: "dev"},
		{Name: "a", LinkTarget: "subdir", LinkDir: true, Mode: fs.ModeSymlink},
		{Name: "A", Mode: fs.ModeDir}, {Name: "m", LinkBroken: true},
	}
	want := []Entry{entries[3], entries[2], entries[4], entries[1], entries[0]}
	SortEntries(entries)
	if !slices.Equal(entries, want) {
		t.Fatalf("sorting moved a name without its metadata: %+v", entries)
	}
}
