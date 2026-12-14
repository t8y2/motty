//go:build darwin

package localshell

import (
	"os"

	"golang.org/x/sys/unix"
)

// enablePTYUTF8 sets IUTF8 on a newly allocated macOS PTY so the kernel line
// discipline erases whole UTF-8 characters in canonical mode, matching
// Terminal.app and other modern terminals.
func enablePTYUTF8(master *os.File) {
	termios, err := unix.IoctlGetTermios(int(master.Fd()), unix.TIOCGETA)
	if err != nil {
		return
	}
	termios.Iflag |= unix.IUTF8
	_ = unix.IoctlSetTermios(int(master.Fd()), unix.TIOCSETA, termios)
}

func ptyHasIUTF8(master *os.File) (bool, error) {
	termios, err := unix.IoctlGetTermios(int(master.Fd()), unix.TIOCGETA)
	if err != nil {
		return false, err
	}
	return termios.Iflag&unix.IUTF8 != 0, nil
}
