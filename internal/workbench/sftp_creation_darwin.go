//go:build darwin

package workbench

import (
	"os"
	"syscall"
	"time"
)

func localCreationTime(dir string, info os.FileInfo) time.Time {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(stat.Birthtimespec.Sec, stat.Birthtimespec.Nsec)
	}
	return time.Time{}
}
