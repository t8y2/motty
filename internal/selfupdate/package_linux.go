//go:build linux

package selfupdate

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"motty/internal/update"
)

func polkitAvailable() bool {
	_, err := os.Stat("/usr/bin/pkexec")
	return err == nil
}

// polkitInstallCommand builds the desktop-authorized entrypoint command. It
// invokes the installed root-owned motty as the privileged program, never the
// user-owned helper or staged package.
func polkitInstallCommand(job Job, command string) *exec.Cmd {
	return exec.Command("/usr/bin/pkexec", job.Exe, command, "--path="+job.Staged, "--version="+job.Version, "--signature="+job.Signature)
}

func packageInstallError(err error, output []byte) error {
	if err == nil {
		return nil
	}
	var status *exec.ExitError
	if errors.As(err, &status) && (status.ExitCode() == 126 || status.ExitCode() == 127) {
		return errors.New("system authorization was cancelled or unavailable; the downloaded package is kept for retry")
	}
	return fmt.Errorf("package manager failed: %w: %s", err, packageFailure(output))
}

func packageFailure(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "error:") || strings.Contains(lower, "failed") || strings.Contains(lower, "unable to") {
			return strings.TrimSpace(line)
		}
	}
	return firstLine(string(output))
}

// copyVerifiedPackage copies the untrusted user's file into a root-owned
// private directory and verifies that copy against the release signature
// before any package manager receives it.
func copyVerifiedPackage(path, trusted string, release update.Release) error {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	source := os.NewFile(uintptr(fd), path)
	defer source.Close()
	stat, err := source.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > 1<<29 {
		return ErrUnsupported
	}
	file, err := os.OpenFile(trusted, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, source, stat.Size()+1)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := verifyReleasePackage(trusted, release); err != nil {
		return fmt.Errorf("package signature rejected: %w", err)
	}
	return nil
}
