//go:build linux

package workbench

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"time"
)

func localCreationTime(dir string, info os.FileInfo) time.Time {
	var stat unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, filepath.Join(dir, info.Name()), unix.AT_SYMLINK_NOFOLLOW|unix.AT_STATX_DONT_SYNC, unix.STATX_BTIME, &stat) == nil && stat.Mask&unix.STATX_BTIME != 0 {
		return time.Unix(stat.Btime.Sec, int64(stat.Btime.Nsec))
	}
	return time.Time{}
}
