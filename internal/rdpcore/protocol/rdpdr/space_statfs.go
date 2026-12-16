//go:build linux || darwin

package rdpdr

import "syscall"

// diskSpace returns the size of the file system holding dir and the bytes
// free to an unprivileged user on it. Motty.
func diskSpace(dir string) (total, free uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, false
	}
	block := uint64(st.Bsize)
	return st.Blocks * block, st.Bavail * block, true
}
