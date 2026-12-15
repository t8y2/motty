//go:build linux

package localshell

import (
	"os"

	"golang.org/x/sys/unix"
)

// enablePTYUTF8 sets IUTF8 on a newly allocated Linux PTY so n_tty erases
// whole UTF-8 characters in canonical mode instead of single bytes.
func enablePTYUTF8(master *os.File) {
	termios, err := unix.IoctlGetTermios(int(master.Fd()), unix.TCGETS)
	if err != nil {
		return
	}
	termios.Iflag |= unix.IUTF8
	_ = unix.IoctlSetTermios(int(master.Fd()), unix.TCSETS, termios)
}

func ptyHasIUTF8(master *os.File) (bool, error) {
	termios, err := unix.IoctlGetTermios(int(master.Fd()), unix.TCGETS)
	if err != nil {
		return false, err
	}
	return termios.Iflag&unix.IUTF8 != 0, nil
}
