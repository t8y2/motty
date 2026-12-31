//go:build linux

package selfupdate

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"aead.dev/minisign"
	"motty/internal/update"
	"motty/internal/updatesign"
)

func TestRPMAuthorizationUsesTheRegisteredProgram(t *testing.T) {
	job := Job{Kind: KindLinuxRPM, PID: 42, Exe: "/usr/bin/motty", Root: "/usr/bin", Dir: "/home/user/updates", Staged: "/home/user/package.rpm", Version: "1.2.3", Signature: "signed"}
	if want := []string{"/usr/bin/pkexec", "/usr/bin/motty", "install-rpm", "--path=/home/user/package.rpm", "--version=1.2.3", "--signature=signed"}; !reflect.DeepEqual(rpmInstallCommand(job).Args, want) {
		t.Fatalf("authorization command: %q", rpmInstallCommand(job).Args)
	}
	parsed, err := ParseJob(job.Arguments()[1:])
	if err != nil || !reflect.DeepEqual(parsed, job) {
		t.Fatalf("the RPM job did not survive its command line: %+v, %v", parsed, err)
	}
	if _, err := ParseJob([]string{"--kind=linux-rpm", "--pid=42", "--staged=/home/user/package.rpm", "--root=/usr/bin", "--exe=/usr/bin/motty", "--dir=/home/user/updates"}); err == nil {
		t.Fatal("an unsigned RPM update job was accepted")
	}
}

func TestRPMUpgradeDisablesOnlyOpenPGPSignatureCheck(t *testing.T) {
	trusted := "/tmp/motty-rpm-123/motty-1.2.3-1.x86_64.rpm"
	want := []string{"/usr/bin/rpm", "--upgrade", "--nosignature", trusted}
	if got := rpmUpgradeCommand(trusted).Args; !reflect.DeepEqual(got, want) {
		t.Fatalf("rpm upgrade command = %q, want %q", got, want)
	}
}

func TestRPMFailureReportsThePackageManagersReason(t *testing.T) {
	output := []byte("error: can't create transaction lock on /var/lib/rpm/.rpm.lock (Resource temporarily unavailable)\n")
	if got := rpmFailure(output); !strings.Contains(got, "lock") {
		t.Fatalf("the lock failure was hidden: %s", got)
	}
}

func TestRPMAuthorizationCancellationIsNotSuccess(t *testing.T) {
	for _, status := range []string{"126", "127", "1"} {
		output, err := exec.Command("/bin/sh", "-c", "exit "+status).CombinedOutput()
		failure := rpmInstallError(err, output)
		if failure == nil {
			t.Fatalf("exit %s reported success", status)
		}
		if status != "1" && !strings.Contains(failure.Error(), "authorization") {
			t.Fatalf("exit %s did not explain cancellation: %v", status, failure)
		}
	}
}

func TestPrivilegedCopyVerifiesBeforeRpm(t *testing.T) {
	name := update.VersionedNamePackage("1.2.3", "linux", runtime.GOARCH, update.PackageRPM)
	if name == "" {
		t.Skip("no RPM package for this architecture")
	}
	publicKey, privateKey, err := minisign.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := releaseKey
	releaseKey = func() minisign.PublicKey { return publicKey }
	t.Cleanup(func() { releaseKey = previous })

	content := []byte("signed test package")
	signature, err := updatesign.Sign(privateKey, bytes.NewReader(content), "1.2.3", name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	release := update.Release{Version: "1.2.3", Asset: update.Asset{Name: name, Signature: signature}}
	dir := t.TempDir()
	source, trusted := filepath.Join(dir, name), filepath.Join(dir, "trusted.rpm")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyVerifiedPackage(source, trusted, release); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("swapped"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyReleasePackage(trusted, release); err != nil {
		t.Fatalf("swapping the user copy changed the privileged package: %v", err)
	}
	if err := copyVerifiedPackage(source, filepath.Join(dir, "rejected.rpm"), release); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("tampered RPM was accepted: %v", err)
	}
	if err := os.Symlink(trusted, filepath.Join(dir, "linked.rpm")); err != nil {
		t.Fatal(err)
	}
	if err := copyVerifiedPackage(filepath.Join(dir, "linked.rpm"), filepath.Join(dir, "linked-target.rpm"), release); err == nil {
		t.Fatal("a symlinked source was accepted")
	}
}
