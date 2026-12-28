//go:build linux

package selfupdate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"motty/internal/update"
)

// DebCommand is invoked only through Polkit, using the dpkg-owned executable.
const DebCommand = "install-deb"

func debInstalled(path string) bool {
	if path != "/usr/bin/motty" {
		return false
	}
	output, err := exec.Command("/usr/bin/dpkg-query", "-S", "--", path).Output()
	if err != nil || !dpkgOwnsMotty(string(output), path) {
		return false
	}
	output, err = exec.Command("/usr/bin/dpkg-query", "-W", "-f=${db:Status-Abbrev}", "motty").Output()
	return err == nil && dpkgInstalled(string(output))
}

// dpkgOwnsMotty reports whether dpkg-query -S named the motty package for path.
func dpkgOwnsMotty(output, path string) bool {
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		pkg, file, ok := strings.Cut(line, ": ")
		if ok && file == path && (pkg == "motty" || pkg == "motty:"+runtime.GOARCH) {
			return true
		}
	}
	return false
}

// dpkgInstalled reports whether the package's status abbrev says it is
// installed, whether or not it is held.
func dpkgInstalled(output string) bool {
	output = strings.TrimSpace(output)
	return len(output) >= 2 && output[1] == 'i'
}

func (job Job) applyDeb() error {
	if job.Exe != "/usr/bin/motty" || job.Root != "/usr/bin" || !debInstalled(job.Exe) || !polkitAvailable() {
		return ErrUnsupported
	}
	cmd := debInstallCommand(job)
	output, err := cmd.CombinedOutput()
	return debInstallError(err, output)
}

func debInstallCommand(job Job) *exec.Cmd {
	return polkitInstallCommand(job, DebCommand)
}

func debInstallError(err error, output []byte) error {
	return packageInstallError(err, output)
}

// RunPrivilegedDeb copies the untrusted user's file into a root-owned private
// directory, verifies that copy, then passes only that copy to dpkg.
func RunPrivilegedDeb(path, version, signature string) error {
	if os.Geteuid() != 0 || !debInstalled("/usr/bin/motty") || !update.Newer(update.Current, version) {
		return ErrUnsupported
	}
	name := update.VersionedNamePackage(version, "linux", runtime.GOARCH, update.PackageDeb)
	if name == "" || filepath.Base(path) != name {
		return ErrUnsupported
	}
	dir, err := os.MkdirTemp("/tmp", "motty-deb-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	trusted := filepath.Join(dir, name)
	if err := copyVerifiedPackage(path, trusted, update.Release{Version: version, Asset: update.Asset{Name: name, Signature: signature}}); err != nil {
		return err
	}
	output, err := exec.Command("/usr/bin/dpkg", "--install", trusted).CombinedOutput()
	if err != nil {
		return fmt.Errorf("dpkg: %w: %s", err, debFailure(output))
	}
	return nil
}

func debFailure(output []byte) string {
	return packageFailure(output)
}

func copyVerifiedDeb(path, trusted string, release update.Release) error {
	return copyVerifiedPackage(path, trusted, release)
}
