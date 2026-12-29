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

// RPMCommand is invoked only through Polkit, using the rpm-owned executable.
const RPMCommand = "install-rpm"

func rpmInstalled(path string) bool {
	if path != "/usr/bin/motty" {
		return false
	}
	output, err := exec.Command("/usr/bin/rpm", "-qf", "--qf", "%{NAME}", "--", path).Output()
	return err == nil && strings.TrimSpace(string(output)) == "motty"
}

func (job Job) applyRPM() error {
	if job.Exe != "/usr/bin/motty" || job.Root != "/usr/bin" || !rpmInstalled(job.Exe) || !polkitAvailable() {
		return ErrUnsupported
	}
	cmd := rpmInstallCommand(job)
	output, err := cmd.CombinedOutput()
	return rpmInstallError(err, output)
}

func rpmInstallCommand(job Job) *exec.Cmd {
	return polkitInstallCommand(job, RPMCommand)
}

// Release RPMs are verified against Motty's embedded minisign key in
// copyVerifiedPackage before rpm runs; they do not carry OpenPGP signatures,
// so RPM 6+ (for example Fedora 45, where %_pkgverify_level is "all") rejects
// them unless --nosignature is passed. Header and payload digests stay checked.
func rpmUpgradeCommand(trusted string) *exec.Cmd {
	return exec.Command("/usr/bin/rpm", "--upgrade", "--nosignature", trusted)
}

func rpmInstallError(err error, output []byte) error {
	return packageInstallError(err, output)
}

// RunPrivilegedRPM copies the untrusted user's file into a root-owned private
// directory, verifies that copy, then passes only that copy to rpm.
func RunPrivilegedRPM(path, version, signature string) error {
	if os.Geteuid() != 0 || !rpmInstalled("/usr/bin/motty") || !update.Newer(update.Current, version) {
		return ErrUnsupported
	}
	name := update.VersionedNamePackage(version, "linux", runtime.GOARCH, update.PackageRPM)
	if name == "" || filepath.Base(path) != name {
		return ErrUnsupported
	}
	dir, err := os.MkdirTemp("/tmp", "motty-rpm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	trusted := filepath.Join(dir, name)
	if err := copyVerifiedPackage(path, trusted, update.Release{Version: version, Asset: update.Asset{Name: name, Signature: signature}}); err != nil {
		return err
	}
	output, err := rpmUpgradeCommand(trusted).CombinedOutput()
	if err != nil {
		return fmt.Errorf("rpm: %w: %s", err, rpmFailure(output))
	}
	return nil
}

func rpmFailure(output []byte) string {
	return packageFailure(output)
}
