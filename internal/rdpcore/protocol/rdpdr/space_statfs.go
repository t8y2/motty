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

// canUnlink reports whether this user may remove file from dir: dir can be
// written (access(2) with W_OK) and, when dir is sticky, this user owns the
// file or dir. Motty.
func canUnlink(dir, file string) bool {
	if syscall.Access(dir, 2) != nil { // W_OK
		return false
	}
	var ds, fs syscall.Stat_t
	if syscall.Stat(dir, &ds) != nil || ds.Mode&syscall.S_ISVTX == 0 {
		return true
	}
	uid := uint32(syscall.Getuid())
	return uid == 0 || ds.Uid == uid || syscall.Lstat(file, &fs) == nil && fs.Uid == uid
}
