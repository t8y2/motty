package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"aead.dev/minisign"
	vivaupdate "github.com/vivaui/viva/update"
	"motty/internal/update"
	"motty/internal/updatesign"
)

// runtimePackageFormat is a package format the Viva downloader accepts for the
// host the test runs on. Tests that download a synthetic archive use it; the
// archive's contents are unpacked by selfupdate, not by the format check.
func runtimePackageFormat() string {
	if runtime.GOOS == "linux" {
		return vivaupdate.FormatTarGz
	}
	return vivaupdate.FormatZIP
}

func assetFor(server *httptest.Server, body []byte) update.Asset {
	sum := sha256.Sum256(body)
	return update.Asset{
		Name: "motty-1.0.0-test.zip", URL: server.URL + "/pkg",
		SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body)),
		Format: runtimePackageFormat(),
	}
}

func serve(t *testing.T, body []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	t.Cleanup(server.Close)
	return server
}

func TestAPackageMustCarryTheReleaseSignature(t *testing.T) {
	publicKey, privateKey, err := minisign.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := releaseKey
	releaseKey = func() minisign.PublicKey { return publicKey }
	t.Cleanup(func() { releaseKey = previous })

	body := []byte("the package bytes")
	path := filepath.Join(t.TempDir(), "motty-1.0.0-test.zip")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	signature, err := updatesign.Sign(privateKey, bytes.NewReader(body), "1.0.0", "motty-1.0.0-test.zip", time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	good := update.Release{Version: "1.0.0", Asset: update.Asset{Name: "motty-1.0.0-test.zip", Signature: signature}}
	if err := verifyReleasePackage(path, good); err != nil {
		t.Fatalf("a signed package was refused: %v", err)
	}

	for name, release := range map[string]update.Release{
		"no signature":  {Version: "1.0.0", Asset: update.Asset{Name: "motty-1.0.0-test.zip"}},
		"other version": {Version: "1.0.1", Asset: update.Asset{Name: "motty-1.0.0-test.zip", Signature: signature}},
		"other file":    {Version: "1.0.0", Asset: update.Asset{Name: "motty-1.0.0-other.zip", Signature: signature}},
		"broken base64": {Version: "1.0.0", Asset: update.Asset{Name: "motty-1.0.0-test.zip", Signature: "!!"}},
	} {
		if err := verifyReleasePackage(path, release); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyReleasePackage(path, good); err == nil {
		t.Error("a changed package was accepted")
	}
}

func TestCleaningUpdatesKeepsTheDownloadOfTheReleaseBeingPrepared(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{failureFile, "1.2.3", "1.1.0", "helper"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	partial := filepath.Join(dir, "1.2.3", ".viva-update-"+strings.Repeat("a", 64)+".part")
	if err := os.WriteFile(partial, []byte("downloaded so far"), 0o600); err != nil {
		t.Fatal(err)
	}
	(&Updater{Dir: dir}).clean("1.2.3")
	for name, want := range map[string]bool{
		failureFile: true, "1.2.3": true, "1.1.0": false, "helper": false,
	} {
		_, err := os.Stat(filepath.Join(dir, name))
		if exists := err == nil; exists != want {
			t.Errorf("%s exists = %v, want %v", name, exists, want)
		}
	}
	if data, err := os.ReadFile(partial); err != nil || string(data) != "downloaded so far" {
		t.Fatalf("the partial download was disturbed: %q, %v", data, err)
	}
}

func zipOf(t *testing.T, entries map[string]string, symlink string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.zip")
	file, _ := os.Create(path)
	writer := zip.NewWriter(file)
	for name, body := range entries {
		w, err := writer.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if symlink != "" {
		header := &zip.FileHeader{Name: symlink}
		header.SetMode(os.ModeSymlink | 0o777)
		w, _ := writer.CreateHeader(header)
		w.Write([]byte("/etc/passwd"))
	}
	writer.Close()
	file.Close()
	return path
}

func TestAnArchiveCannotWriteOutsideItsDirectory(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractZip(zipOf(t, map[string]string{"Motty.app/Contents/MacOS/motty": "x"}, ""), dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "Motty.app", "Contents", "MacOS", "motty")); err != nil {
		t.Fatal(err)
	}
	for name, archive := range map[string]string{
		"parent":   zipOf(t, map[string]string{"../evil": "x"}, ""),
		"absolute": zipOf(t, map[string]string{"/tmp/evil": "x"}, ""),
		"symlink":  zipOf(t, map[string]string{"ok": "x"}, "link"),
	} {
		if err := ExtractZip(archive, filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("zip %s accepted", name)
		}
	}

	tarball := func(header tar.Header, body string) string {
		var buffer bytes.Buffer
		zipped := gzip.NewWriter(&buffer)
		writer := tar.NewWriter(zipped)
		header.Size = int64(len(body))
		writer.WriteHeader(&header)
		writer.Write([]byte(body))
		writer.Close()
		zipped.Close()
		path := filepath.Join(t.TempDir(), "a.tar.gz")
		os.WriteFile(path, buffer.Bytes(), 0o600)
		return path
	}
	if err := ExtractTarGz(tarball(tar.Header{Name: "motty/install.sh", Typeflag: tar.TypeReg, Mode: 0o755}, "#!/bin/sh"), filepath.Join(t.TempDir(), "out")); err != nil {
		t.Fatal(err)
	}
	for name, header := range map[string]tar.Header{
		"parent":  {Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644},
		"symlink": {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
	} {
		if err := ExtractTarGz(tarball(header, ""), filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("tar %s accepted", name)
		}
	}
}

func TestOnlyAStandardUserInstallationReplacesItself(t *testing.T) {
	writable := func(string) bool { return true }
	existing := func(set ...string) func(string) bool {
		return func(path string) bool {
			for _, want := range set {
				if filepath.ToSlash(path) == want {
					return true
				}
			}
			return false
		}
	}
	for _, test := range []struct {
		name string
		exe  string
		env  Env
		kind Kind
		why  Reason
	}{
		{"mac app", "/Applications/Motty.app/Contents/MacOS/motty", Env{GOOS: "darwin", Writable: writable}, KindMacApp, ReasonNone},
		{"mac bare binary", "/tmp/motty", Env{GOOS: "darwin", Writable: writable}, KindNone, ReasonNotUserInstall},
		{"mac read only", "/Applications/Motty.app/Contents/MacOS/motty", Env{GOOS: "darwin", Writable: func(string) bool { return false }}, KindNone, ReasonNotWritable},
		{"mac translocated", "/private/var/folders/x/AppTranslocation/ABC/d/Motty.app/Contents/MacOS/motty", Env{GOOS: "darwin", Writable: writable}, KindNone, ReasonTranslocated},
		{"linux user prefix", "/home/me/.local/bin/motty", Env{GOOS: "linux", Writable: writable, Exists: existing("/home/me/.local/share/applications/motty.desktop")}, KindLinuxPrefix, ReasonNone},
		{"linux appimage", "/tmp/.mount_MottyAbCdEf/usr/bin/motty", Env{GOOS: "linux", AppImage: "/home/me/Motty.AppImage", Writable: writable, Exists: existing("/tmp/.mount_MottyAbCdEf/usr/share/applications/motty.desktop")}, KindNone, ReasonAppImage},
		{"linux deb", "/usr/bin/motty", Env{GOOS: "linux", Writable: func(string) bool { return false }, Exists: existing()}, KindNone, ReasonSystemInstall},
		{"registered deb", "/usr/bin/motty", Env{GOOS: "linux", DebInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return true }}, KindLinuxDeb, ReasonNone},
		{"deb without polkit", "/usr/bin/motty", Env{GOOS: "linux", DebInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return false }}, KindLinuxDeb, ReasonAuthorizationUnavailable},
		{"registered rpm", "/usr/bin/motty", Env{GOOS: "linux", RPMInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return true }}, KindLinuxRPM, ReasonNone},
		{"rpm without polkit", "/usr/bin/motty", Env{GOOS: "linux", RPMInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return false }}, KindLinuxRPM, ReasonAuthorizationUnavailable},
		{"other dpkg path", "/opt/motty/bin/motty", Env{GOOS: "linux", DebInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return true }}, KindNone, ReasonSystemInstall},
		{"other rpm path", "/opt/motty/bin/motty", Env{GOOS: "linux", RPMInstalled: func(string) bool { return true }, PolkitAvailable: func() bool { return true }}, KindNone, ReasonSystemInstall},
		{"linux prefix with a space", "/home/my user/.local/bin/motty", Env{GOOS: "linux", Writable: writable, Exists: existing("/home/my user/.local/share/applications/motty.desktop")}, KindNone, ReasonNotUserInstall},
		{"linux system package", "/usr/bin/motty", Env{GOOS: "linux", Writable: writable}, KindNone, ReasonSystemInstall},
		{"other system", "/x/motty", Env{GOOS: "plan9"}, KindNone, ReasonNotUserInstall},
	} {
		t.Run(test.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && test.env.GOOS == "linux" {
				t.Skip("Linux absolute paths require POSIX filepath semantics")
			}
			install, why := Detect(test.exe, test.env)
			if install.Kind != test.kind || why != test.why {
				t.Errorf("%v %v, want %v %v", install.Kind, why, test.kind, test.why)
			}
			if install.Kind == KindLinuxDeb && install.Package() != update.PackageDeb {
				t.Errorf("registered DEB selected %v", install.Package())
			}
			if install.Kind == KindLinuxRPM && install.Package() != update.PackageRPM {
				t.Errorf("registered RPM selected %v", install.Package())
			}
		})
	}
}

func TestCustomWindowsInstallsUseRegistrationAndWriteAccess(t *testing.T) {
	base := t.TempDir()
	local := filepath.Join(base, "AppData", "Local")
	standard := filepath.Join(local, "Programs", "Motty")
	custom := filepath.Join(base, "Other drive", "Program Files", "motty")
	programFiles := filepath.Join(base, "System Program Files")
	protected := filepath.Join(programFiles, "Motty")
	for _, test := range []struct {
		name, dir, user, machine string
		uninstaller, writable    bool
		why                      Reason
	}{
		{"legacy default", standard, "", "", true, true, ReasonNone},
		{"registered default", standard, standard, "", true, true, ReasonNone},
		{"registered custom", custom, custom, "", true, true, ReasonNone},
		{"case and trailing separator", custom, strings.ToUpper(custom) + string(filepath.Separator), "", true, true, ReasonNone},
		{"custom without registration", custom, "", "", true, true, ReasonNotUserInstall},
		{"copied installation", custom, standard, "", true, true, ReasonNotUserInstall},
		{"default copy registered elsewhere", standard, custom, "", true, true, ReasonNotUserInstall},
		{"child of registered directory", filepath.Join(custom, "copy"), custom, "", true, true, ReasonNotUserInstall},
		{"missing uninstaller", custom, custom, "", false, true, ReasonNotUserInstall},
		{"read only custom", custom, custom, "", true, false, ReasonNotWritable},
		{"writable per user in Program Files", protected, protected, "", true, true, ReasonNone},
		{"read only per user in Program Files", protected, protected, "", true, false, ReasonNotWritable},
		{"unregistered Program Files", protected, "", "", true, true, ReasonSystemInstall},
		{"all users custom", custom, "", custom, true, true, ReasonSystemInstall},
		{"all users takes precedence", custom, custom, custom, true, true, ReasonSystemInstall},
		{"separate machine installation", custom, custom, protected, true, true, ReasonNone},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := Env{
				GOOS: "windows", LocalAppData: local, ProgramFiles: []string{programFiles},
				WindowsUserDir: test.user, WindowsMachineDir: test.machine,
				Writable: func(dir string) bool {
					if dir != test.dir {
						t.Errorf("probed another directory: %s", dir)
					}
					return test.writable
				},
				Exists: func(path string) bool { return test.uninstaller && path == filepath.Join(test.dir, "Uninstall.exe") },
			}
			if test.dir == custom {
				env.LocalAppData = ""
			} // Custom installs do not depend on the default location.
			install, why := Detect(filepath.Join(test.dir, "motty.exe"), env)
			if why != test.why {
				t.Fatalf("reason=%v, want %v", why, test.why)
			}
			if why == ReasonNone && (install.Kind != KindWindowsSetup || install.Root != test.dir) {
				t.Fatalf("wrong target: %+v", install)
			}
		})
	}
}

func TestOnlyAnUnmanagedWindowsPortableCopyReplacesItsExecutable(t *testing.T) {
	base := t.TempDir()
	user := filepath.Join(base, "AppData", "Local")
	root := filepath.Join(base, "portable")
	scoop := filepath.Join(base, "scoop")
	for _, test := range []struct {
		name, dir, registered                   string
		marker, writable, uninstaller, manifest bool
		wantKind                                Kind
		wantReason                              Reason
	}{
		{"portable", root, "", true, true, false, false, KindWindowsPortable, ReasonNone},
		{"without marker", root, "", false, true, false, false, KindNone, ReasonNotUserInstall},
		{"read only", root, "", true, false, false, false, KindNone, ReasonNotWritable},
		{"registered", root, root, true, true, true, false, KindWindowsSetup, ReasonNone},
		{"registered without uninstaller", root, root, true, true, false, false, KindNone, ReasonNotUserInstall},
		{"copied installer", root, "", true, true, true, false, KindNone, ReasonNotUserInstall},
		{"scoop default", filepath.Join(scoop, "apps", "motty", "current"), "", true, true, false, false, KindNone, ReasonNotUserInstall},
		{"scoop version", filepath.Join(scoop, "apps", "motty", "1.2.3"), "", true, true, false, false, KindNone, ReasonNotUserInstall},
		{"scoop metadata", root, "", true, true, false, true, KindNone, ReasonNotUserInstall},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := Env{
				GOOS: "windows", LocalAppData: user, ScoopRoots: []string{scoop},
				Writable: func(string) bool { return test.writable },
				IsDir:    func(path string) bool { return test.marker && path == filepath.Join(test.dir, "motty-data") },
				Exists: func(path string) bool {
					return (test.uninstaller && path == filepath.Join(test.dir, "Uninstall.exe")) ||
						(test.manifest && path == filepath.Join(test.dir, "manifest.json"))
				},
				WindowsUserDir: test.registered,
			}
			install, reason := Detect(filepath.Join(test.dir, "motty.exe"), env)
			if install.Kind != test.wantKind || reason != test.wantReason {
				t.Fatalf("%+v, %v; want %v, %v", install, reason, test.wantKind, test.wantReason)
			}
			if install.Kind == KindWindowsPortable && install.Package() != update.PackagePortable {
				t.Fatal("portable copy selected the installer")
			}
		})
	}
}

func TestWindowsInstallsAreRecognisedByTheirInstallerDirectory(t *testing.T) {
	env := Env{GOOS: "windows", LocalAppData: `C:\Users\me\AppData\Local`, Writable: func(string) bool { return true }, Exists: func(string) bool { return true }}
	if filepath.Separator != '\\' {
		t.Skip("Windows paths")
	}
	if install, why := Detect(`C:\Users\me\AppData\Local\Programs\Motty\motty.exe`, env); install.Kind != KindWindowsSetup || why != ReasonNone {
		t.Errorf("installer directory: %v %v", install.Kind, why)
	}
	if _, why := Detect(`C:\Tools\motty.exe`, env); why != ReasonNotUserInstall {
		t.Errorf("portable: %v", why)
	}
	env.ProgramFiles = []string{`C:\Program Files`}
	if _, why := Detect(`C:\Program Files\Motty\motty.exe`, env); why != ReasonSystemInstall {
		t.Errorf("Program Files: %v", why)
	}
}

func TestSignaturesAreReadFromTheSystemsOwnReports(t *testing.T) {
	signed := "Executable=/x\nIdentifier=dev.motty.app\nAuthority=Developer ID Application: Someone (ABCDE12345)\nAuthority=Developer ID Certification Authority\nTeamIdentifier=ABCDE12345\n"
	if identity, err := parseCodesign(signed); err != nil || identity.Team != "ABCDE12345" {
		t.Errorf("signed: %+v %v", identity, err)
	}
	for name, report := range map[string]string{
		"ad hoc":      "Signature=adhoc\nTeamIdentifier=not set\n",
		"development": "Authority=Apple Development: x (Y)\nTeamIdentifier=ABCDE12345\n",
		"empty":       "",
	} {
		if _, err := parseCodesign(report); !errors.Is(err, ErrUnsigned) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAJobSurvivesItsCommandLine(t *testing.T) {
	job := Job{Kind: KindMacApp, PID: 4242, Staged: "/a b/New.app", Root: "/Applications/Motty.app", Exe: "/Applications/Motty.app/Contents/MacOS/motty", Dir: "/d"}
	args := job.Arguments()
	if args[0] != Command {
		t.Fatalf("first argument %q", args[0])
	}
	got, err := ParseJob(args[1:])
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, job) {
		t.Fatalf("got %+v, want %+v", got, job)
	}
	if _, err := ParseJob([]string{"--kind=mac-app"}); err == nil {
		t.Fatal("an incomplete job was accepted")
	}
}

func fakeApp(t *testing.T, dir, name, marker string) string {
	t.Helper()
	app := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "MacOS", "motty"), []byte(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	return app
}

func TestTheNewBundleReplacesTheOldOneAndAFailureLeavesTheOldOne(t *testing.T) {
	apps, staging := t.TempDir(), t.TempDir()
	root := fakeApp(t, apps, "Motty.app", "old")
	next := fakeApp(t, staging, "Motty.app", "new")
	job := Job{Kind: KindMacApp, Staged: next, Root: root, Dir: staging}
	if err := job.applyMac(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "Contents", "MacOS", "motty")); string(data) != "new" {
		t.Fatalf("installed %q", data)
	}
	if entries, _ := os.ReadDir(apps); len(entries) != 1 {
		t.Fatalf("leftovers beside the app: %v", entries)
	}

	// A bundle that is missing cannot be placed; the app that is there stays.
	failing := Job{Kind: KindMacApp, Staged: filepath.Join(staging, "Gone.app"), Root: root, Dir: staging}
	if err := failing.applyMac(); err == nil {
		t.Fatal("a missing bundle was installed")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "Contents", "MacOS", "motty")); string(data) != "new" {
		t.Fatalf("the installed app was disturbed: %q", data)
	}
}

func TestAMacUpdateRemovesItsHelperBundleCopy(t *testing.T) {
	dir := t.TempDir()
	helperApp := fakeApp(t, filepath.Join(dir, "helper"), "Motty.app", "helper")
	job := Job{Kind: KindMacApp, Staged: filepath.Join(dir, "staged.app"), Dir: dir}
	job.removeLeftovers()
	if _, err := os.Stat(helperApp); !os.IsNotExist(err) {
		t.Fatalf("helper app bundle survived the update: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "helper")); !os.IsNotExist(err) {
		t.Fatalf("helper directory survived the update: %v", err)
	}
}

func TestAFailedMacUpdateAlsoRemovesItsHelperBundleCopy(t *testing.T) {
	dir := t.TempDir()
	helperApp := fakeApp(t, filepath.Join(dir, "helper"), "Motty.app", "helper")
	job := Job{Kind: KindMacApp, Dir: dir}
	if err := job.fail(errors.New("disk full"), false); err == nil {
		t.Fatal("fail returned no error")
	}
	if _, err := os.Stat(helperApp); !os.IsNotExist(err) {
		t.Fatalf("helper app bundle survived a failed update: %v", err)
	}
}

func TestAFailedUpdateIsRememberedOnceAndTheOldProgramIsStarted(t *testing.T) {
	dir := t.TempDir()
	started := 0
	job := Job{Kind: KindMacApp, Dir: dir, starter: func() error { started++; return nil }}
	if err := job.fail(errors.New("disk full"), true); err == nil || started != 1 {
		t.Fatalf("err %v, started %d", err, started)
	}
	if reason := TakeFailure(dir); reason != "disk full" {
		t.Fatalf("reason %q", reason)
	}
	if reason := TakeFailure(dir); reason != "" {
		t.Fatalf("the failure came back: %q", reason)
	}
	(&Updater{Dir: dir}).clean("")
}

func TestFailedDebInstallationKeepsTheDownloadAndRestartsAsTheUser(t *testing.T) {
	dir := t.TempDir()
	packageFile := filepath.Join(dir, "motty_1.2.3_amd64.deb")
	if err := os.WriteFile(packageFile, []byte("download"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := false
	job := Job{Kind: KindLinuxDeb, Dir: dir, Staged: packageFile, starter: func() error { started = true; return nil }}
	if err := job.fail(errors.New("authorization cancelled"), true); err == nil || !started {
		t.Fatalf("failed installation did not restart: %v, %v", err, started)
	}
	if _, err := os.Stat(packageFile); err != nil || TakeFailure(dir) != "authorization cancelled" {
		t.Fatalf("download or failure reason lost: %v", err)
	}
}

func TestFailedRPMInstallationKeepsTheDownloadAndRestartsAsTheUser(t *testing.T) {
	dir := t.TempDir()
	packageFile := filepath.Join(dir, "motty-1.2.3-1.x86_64.rpm")
	if err := os.WriteFile(packageFile, []byte("download"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := false
	job := Job{Kind: KindLinuxRPM, Dir: dir, Staged: packageFile, starter: func() error { started = true; return nil }}
	if err := job.fail(errors.New("package manager busy"), true); err == nil || !started {
		t.Fatalf("failed installation did not restart: %v, %v", err, started)
	}
	if _, err := os.Stat(packageFile); err != nil || TakeFailure(dir) != "package manager busy" {
		t.Fatalf("download or failure reason lost: %v", err)
	}
}

func TestAHelperThatDiesAtOnceIsReportedAndOneThatIsReadyIsNot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helpers here are shell scripts")
	}
	launch := func(script string) (string, error) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "bin", "motty")
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		install := Install{Kind: KindLinuxPrefix, Exe: exe, Root: dir}
		updates := filepath.Join(dir, "updates")
		return updates, (&Updater{Dir: updates}).Launch(Staged{Install: install, Path: dir}, func() {})
	}
	updates, err := launch("exit 3")
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("a helper that exited at once was accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(updates, helperDirName)); !os.IsNotExist(err) {
		t.Fatalf("failed launch left its staged helper behind: %v", err)
	}
	if _, err := launch("echo ready; sleep 1"); err != nil {
		t.Fatalf("a helper that waits was refused: %v", err)
	}
}

func TestAFailedLaunchRemovesTheStagedHelper(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "motty.exe")
	if err := os.WriteFile(exe, []byte("not an executable"), 0o755); err != nil {
		t.Fatal(err)
	}
	updates := filepath.Join(dir, "updates")
	install := Install{Kind: KindWindowsPortable, Exe: exe, Root: dir}
	if err := (&Updater{Dir: updates}).Launch(Staged{Install: install, Path: dir}, func() {}); err == nil {
		t.Fatal("an invalid helper executable was accepted")
	}
	if _, err := os.Stat(filepath.Join(updates, helperDirName)); !os.IsNotExist(err) {
		t.Fatalf("failed launch left its staged helper behind: %v", err)
	}
}

func TestTheMacHelperIsACopyOfTheWholeBundle(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundles are copied with ditto")
	}
	root := fakeApp(t, t.TempDir(), "Motty.app", "program")
	if err := os.WriteFile(filepath.Join(root, "Contents", "Info.plist"), []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	install := Install{Kind: KindMacApp, Root: root, Exe: filepath.Join(root, "Contents", "MacOS", "motty")}
	helper, err := stageHelper(install, filepath.Join(t.TempDir(), "helper"))
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(helper); string(data) != "program" || filepath.Base(helper) != "motty" {
		t.Fatalf("helper %s holds %q", helper, data)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(helper), "..", "Info.plist")); err != nil {
		t.Fatalf("the helper was taken out of its bundle: %v", err)
	}
}
