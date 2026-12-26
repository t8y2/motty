package cloudsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// Version is one older copy of the backup kept on the service.
type Version struct {
	// ID names the copy on the service; pass it to GetVersion.
	ID string `json:"id"`
	// When is when the backup in this copy was made.
	When time.Time `json:"when"`
	// Size is how many bytes the copy holds, when the service reports it.
	Size int64 `json:"size,omitempty"`
}

// VersionedStore is a Store that can keep older copies of the backup beside the
// one sync replaces. A service that cannot keep more than one file does not
// implement it; callers leave it out of their version history.
type VersionedStore interface {
	// PutVersion stores data as a version copy named after when and its
	// content. Storing the same copy again replaces it with itself, so a retry
	// does not make a duplicate.
	PutVersion(ctx context.Context, when time.Time, data []byte) error
	// Versions lists the version copies kept beside the main backup. A service
	// with no copies answers an empty list, not an error. The order is not
	// promised; use SortVersions.
	Versions(ctx context.Context) ([]Version, error)
	// GetVersion downloads the copy ID names from Versions.
	GetVersion(ctx context.Context, id string) ([]byte, error)
}

// VersionPruner is a service that can delete old version copies. Gist and a
// Git repository keep their history themselves, so they do not implement it.
type VersionPruner interface {
	// PruneVersions keeps the newest keep copies and deletes the older ones.
	// It never deletes the main backup.
	PruneVersions(ctx context.Context, keep int) error
}

const versionStampLayout = "20060102-150405"

// versionParts splits a backup path into its folder (with its trailing slash)
// and the stem and extension of its name.
func versionParts(canonical string) (dir, stem, ext string) {
	dir, base := path.Split(canonical)
	ext = path.Ext(base)
	stem = strings.TrimSuffix(base, ext)
	return dir, stem, ext
}

// VersionPrefix is what every version copy of canonical starts with. A service
// that lists by prefix can ask for it to avoid reading the whole folder.
func VersionPrefix(canonical string) string {
	dir, stem, _ := versionParts(canonical)
	return dir + stem + "."
}

// VersionPath is where the version copy of canonical made at when with data
// lives: beside the backup, same folder and extension, named after the time and
// a short content hash so two copies made in the same second do not collide.
func VersionPath(canonical string, when time.Time, data []byte) string {
	dir, stem, ext := versionParts(canonical)
	digest := sha256.Sum256(data)
	return fmt.Sprintf("%s%s.%s-%s%s", dir, stem, when.UTC().Format(versionStampLayout), hex.EncodeToString(digest[:6]), ext)
}

// ParseVersionPath says whether candidate is a version copy of canonical and
// returns when that copy was made.
func ParseVersionPath(canonical, candidate string) (time.Time, bool) {
	prefix := VersionPrefix(canonical)
	if !strings.HasPrefix(candidate, prefix) {
		return time.Time{}, false
	}
	_, _, ext := versionParts(canonical)
	rest := candidate[len(prefix):]
	if ext != "" {
		if !strings.HasSuffix(rest, ext) {
			return time.Time{}, false
		}
		rest = strings.TrimSuffix(rest, ext)
	}
	// The stamp is 15 characters, then a dash and a 12-character hex digest.
	const stampLen = len(versionStampLayout)
	const digestLen = 12
	if len(rest) != stampLen+1+digestLen || rest[stampLen] != '-' {
		return time.Time{}, false
	}
	for index, char := range rest[:stampLen] {
		if index == 8 {
			if char != '-' {
				return time.Time{}, false
			}
			continue
		}
		if char < '0' || char > '9' {
			return time.Time{}, false
		}
	}
	for _, char := range rest[stampLen+1:] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return time.Time{}, false
		}
	}
	when, err := time.ParseInLocation(versionStampLayout, rest[:stampLen], time.UTC)
	if err != nil {
		return time.Time{}, false
	}
	return when, true
}

// SortVersions puts versions newest first, as the restore picker shows them.
func SortVersions(versions []Version) {
	slices.SortFunc(versions, func(left, right Version) int {
		if left.When.Equal(right.When) {
			return strings.Compare(right.ID, left.ID)
		}
		if left.When.After(right.When) {
			return -1
		}
		return 1
	})
}
