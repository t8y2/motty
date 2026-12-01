//go:build !windows

package localshell

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"motty/internal/termsize"
)

// defaultShell is the user's login shell, else sh.
func defaultShell() string {
	if program := os.Getenv("SHELL"); program != "" {
		return program
	}
	return "/bin/sh"
}

func startBackend(config Config) (backend, error) {
	program := config.Shell
	if program == "" {
		program = defaultShell()
	}
	args := config.Args
	if args == nil {
		args = []string{"-l"}
	}
	args = append(slices.Clone(args), config.UserArgs...)
	cmd := exec.Command(program, args...)
	cmd.Dir = config.Dir
	if cmd.Dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cmd.Dir = home
		}
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	cmd.Env = append(cmd.Env, config.Env...)
	cmd.Env = withUTF8Locale(cmd.Env)
	size := &pty.Winsize{
		Cols: uint16(max(config.Cols, 1)), Rows: uint16(max(config.Rows, 1)),
		X: pixel16(config.PixelWidth), Y: pixel16(config.PixelHeight),
	}
	master, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return backend{}, err
	}
	return backend{
		io:         master,
		foreground: func() ([]string, bool) { return foregroundArgs(master) },
		resize: func(size termsize.Size) {
			control, err := master.SyscallConn()
			if err != nil {
				return
			}
			// A queued resize can overlap Close. Control holds a reference to
			// the descriptor until the ioctl returns, so it cannot be destroyed
			// or recycled for another file while the resize is in flight.
			_ = control.Control(func(fd uintptr) {
				_ = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{
					Col: uint16(size.Cols), Row: uint16(size.Rows),
					Xpixel: pixel16(size.PixelWidth), Ypixel: pixel16(size.PixelHeight),
				})
			})
		},
		wait: func() (int, error) {
			err := cmd.Wait()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				if code := exit.ExitCode(); code > 0 {
					return code, nil
				}
				return 0, nil // ended by our own hangup or a signal: not a failure to report
			}
			return 0, err
		},
		hangup: func() { _ = cmd.Process.Signal(syscall.SIGHUP) },
		kill:   func() { _ = cmd.Process.Kill() },
	}, nil
}

// pixel16 is a pixel dimension as the pty window size holds it: a uint16, and
// nothing the terminal can measure comes near its limit.
func pixel16(value int) uint16 { return uint16(min(max(value, 0), 65535)) }
