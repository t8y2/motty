//go:build !windows && !darwin && !linux

package workbench

import (
	"os"
	"time"
)

func localCreationTime(dir string, info os.FileInfo) time.Time {

	return time.Time{}
}
