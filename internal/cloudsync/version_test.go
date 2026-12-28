package cloudsync

import (
	"strings"
	"testing"
	"time"
)

func TestVersionPathRoundTrips(t *testing.T) {
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	for _, canonical := range []string{"motty/backup.mottybak", "backup.mottybak", "motty/backup", "my backups/ü 1.mottybak"} {
		t.Run(canonical, func(t *testing.T) {
			first := VersionPath(canonical, when, []byte("one"))
			if got, ok := ParseVersionPath(canonical, first); !ok || !got.Equal(when) {
				t.Fatalf("ParseVersionPath(%q) = %v, %v; want %v", first, got, ok, when)
			}
			if !strings.HasPrefix(first, VersionPrefix(canonical)) {
				t.Fatalf("%q does not start with %q", first, VersionPrefix(canonical))
			}
			second := VersionPath(canonical, when, []byte("two"))
			if first == second {
				t.Fatalf("two contents in the same second got the same path %q", first)
			}
			if _, ok := ParseVersionPath(canonical, canonical); ok {
				t.Fatalf("the backup itself %q read as a version", canonical)
			}
		})
	}
}

func TestVersionPathRejectsOtherFiles(t *testing.T) {
	canonical := "motty/backup.mottybak"
	good := VersionPath(canonical, time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC), []byte("one"))
	for _, candidate := range []string{
		"motty/backup.mottybak",
		"motty/other.20261225-144605-deadbeef1234.mottybak",
		"other/backup.20261225-144605-deadbeef1234.mottybak",
		"motty/backup.20261225-144605-DEADBEEF1234.mottybak",
		"motty/backup.20261225-144605-deadbeef1234.txt",
		"motty/backup.20261325-144605-deadbeef1234.mottybak",
		"motty/backup.20261225-144605-deadbeef1234.mottybak.bak",
	} {
		if _, ok := ParseVersionPath(canonical, candidate); ok && candidate != good {
			t.Errorf("%q read as a version of %q", candidate, canonical)
		}
	}
	if _, ok := ParseVersionPath(canonical, good); !ok {
		t.Fatalf("%q was not read as a version", good)
	}
}

func TestSortVersionsNewestFirst(t *testing.T) {
	oldest := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	versions := []Version{
		{ID: "b", When: oldest.Add(time.Hour)},
		{ID: "a", When: oldest},
		{ID: "c", When: oldest.Add(2 * time.Hour)},
	}
	SortVersions(versions)
	if versions[0].ID != "c" || versions[1].ID != "b" || versions[2].ID != "a" {
		t.Fatalf("sorted = %+v", versions)
	}
}
