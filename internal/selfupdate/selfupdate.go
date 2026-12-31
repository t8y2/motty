// Package selfupdate replaces the running program with a newer release and starts
// it again. It downloads the package a release names, holds it to its checksum
// and, on the systems that sign their programs, to the signer of the running
// copy; then a helper that outlives the program swaps the files in place.
//
// User-owned installations and self-managed Windows portable copies are replaced
// directly. A dpkg- or rpm-registered Linux package instead goes through
// Polkit and the system package manager; everything else can still have its
// package downloaded and checked for the user to install, or use the download
// page where the feed has no package that fits the installation.
package selfupdate

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"motty/internal/datadir"
	"motty/internal/update"
)

// Kind is the way this installation is replaced.
type Kind uint8

const (
	KindNone Kind = iota
	KindMacApp
	KindWindowsSetup
	KindWindowsPortable
	KindLinuxPrefix
	KindLinuxDeb
	KindLinuxRPM
)

func (kind Kind) String() string {
	switch kind {
	case KindMacApp:
		return "mac-app"
	case KindWindowsSetup:
		return "windows-setup"
	case KindWindowsPortable:
		return "windows-portable"
	case KindLinuxPrefix:
		return "linux-prefix"
	case KindLinuxDeb:
		return "linux-deb"
	case KindLinuxRPM:
		return "linux-rpm"
	}
	return "none"
}

func parseKind(name string) Kind {
	for _, kind := range []Kind{KindMacApp, KindWindowsSetup, KindWindowsPortable, KindLinuxPrefix, KindLinuxDeb, KindLinuxRPM} {
		if kind.String() == name {
			return kind
		}
	}
	return KindNone
}

// Reason says why an installation cannot replace itself. ReasonNone means it can.
type Reason uint8

const (
	ReasonNone Reason = iota
	// ReasonNotUserInstall is a copy Motty does not own, such as a development
	// build or a portable copy managed by another installer.
	ReasonNotUserInstall
	// ReasonNotWritable is a standard installation the user cannot change.
	ReasonNotWritable
	// ReasonTranslocated is a macOS app running from the temporary place the
	// system copies a downloaded, never moved app to.
	ReasonTranslocated
	// ReasonSystemInstall is a system-owned installation not supported by the
	// authorized package path. Its package manager or installer must replace it.
	ReasonSystemInstall
	// ReasonAuthorizationUnavailable is a registered Linux package without pkexec.
	ReasonAuthorizationUnavailable
	// ReasonAppImage is an AppImage: its executable lives on a read-only
	// mount and the bundle is replaced by downloading the new one.
	ReasonAppImage
)

// Install is where the running program lives and how it is replaced.
type Install struct {
	Kind Kind
	// Exe is the running program, links resolved.
	Exe string
	// Root is what gets replaced: the .app bundle, the Windows install directory
	// or the Linux prefix.
	Root string
}

// Env is what Detect asks of the system, so a test can describe any machine.
type Env struct {
	GOOS         string
	LocalAppData string   // %LOCALAPPDATA% on Windows
	ProgramFiles []string // %ProgramFiles% and its variants
	// WindowsUserDir and WindowsMachineDir come from the NSIS uninstall entry
	// for this application, in the same 64-bit registry view as the installer.
	WindowsUserDir    string
	WindowsMachineDir string
	ScoopRoots        []string
	Writable          func(dir string) bool
	Exists            func(path string) bool
	IsDir             func(path string) bool
	DebInstalled      func(path string) bool
	RPMInstalled      func(path string) bool
	PolkitAvailable   func() bool
	// AppImage is $APPIMAGE, set by the AppImage runtime to the bundle's path.
	AppImage string
}

// SystemEnv describes the machine this runs on.
func SystemEnv() Env {
	var programFiles []string
	for _, name := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"} {
		if dir := os.Getenv(name); dir != "" {
			programFiles = append(programFiles, dir)
		}
	}
	userDir, machineDir := windowsInstallDirs()
	var scoopRoots []string
	if root := os.Getenv("SCOOP"); root != "" {
		scoopRoots = append(scoopRoots, root)
	}
	if root := os.Getenv("SCOOP_GLOBAL"); root != "" {
		scoopRoots = append(scoopRoots, root)
	}
	if programData := os.Getenv("ProgramData"); programData != "" {
		scoopRoots = append(scoopRoots, filepath.Join(programData, "scoop"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		scoopRoots = append(scoopRoots, filepath.Join(home, "scoop"))
	}
	return Env{
		GOOS: runtime.GOOS, LocalAppData: os.Getenv("LOCALAPPDATA"), ProgramFiles: programFiles,
		WindowsUserDir: userDir, WindowsMachineDir: machineDir, ScoopRoots: scoopRoots,
		Writable: writable, Exists: exists, IsDir: isDir, DebInstalled: debInstalled,
		RPMInstalled: rpmInstalled, PolkitAvailable: polkitAvailable,
		AppImage: os.Getenv("APPIMAGE"),
	}
}

// under reports whether path is inside dir.
func under(path, dir string) bool {
	relative, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func scoopOwned(dir string, env Env) bool {
	for _, root := range env.ScoopRoots {
		if root != "" && under(dir, filepath.Join(root, "apps")) {
			return true
		}
	}
	return env.Exists != nil && (env.Exists(filepath.Join(dir, "install.json")) || env.Exists(filepath.Join(dir, "manifest.json")))
}

// writable reports whether files can be made in dir.
func writable(dir string) bool {
	file, err := os.CreateTemp(dir, ".motty-write-*")
	if err != nil {
		return false
	}
	name := file.Name()
	file.Close()
	return os.Remove(name) == nil
}

// linuxPrefix is what install.sh accepts in a prefix.
var linuxPrefix = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// Detect says how the program at exe (links resolved) is replaced, or why it
// cannot be.
func Detect(exe string, env Env) (Install, Reason) {
	install := Install{Exe: exe}
	switch env.GOOS {
	case "darwin":
		// <Name>.app/Contents/MacOS/<exe>
		macOS := filepath.Dir(exe)
		contents := filepath.Dir(macOS)
		bundle := filepath.Dir(contents)
		if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
			return install, ReasonNotUserInstall
		}
		if strings.Contains(exe, "/AppTranslocation/") {
			return install, ReasonTranslocated
		}
		if !env.Writable(filepath.Dir(bundle)) {
			return install, ReasonNotWritable
		}
		install.Kind, install.Root = KindMacApp, bundle
	case "windows":
		dir := filepath.Dir(exe)
		if !strings.EqualFold(filepath.Base(exe), "motty.exe") {
			return install, ReasonNotUserInstall
		}
		registered := env.WindowsUserDir != "" && strings.EqualFold(filepath.Clean(dir), filepath.Clean(env.WindowsUserDir))
		if env.WindowsMachineDir != "" && strings.EqualFold(filepath.Clean(dir), filepath.Clean(env.WindowsMachineDir)) {
			return install, ReasonSystemInstall
		}
		for _, root := range env.ProgramFiles {
			if !registered && root != "" && under(exe, root) {
				return install, ReasonSystemInstall
			}
		}
		// A custom location must match the per-user installer's record, not
		// merely contain a copied Uninstall.exe. Keep the old default-location
		// detection only when no user installation is registered elsewhere.
		programs := filepath.Join(env.LocalAppData, "Programs")
		legacyDefault := env.WindowsUserDir == "" && env.LocalAppData != "" && strings.EqualFold(filepath.Dir(dir), programs)
		uninstaller := env.Exists(filepath.Join(dir, "Uninstall.exe"))
		if !((registered || legacyDefault) && uninstaller) {
			if registered || legacyDefault || uninstaller ||
				scoopOwned(dir, env) || env.IsDir == nil || !env.IsDir(filepath.Join(dir, datadir.PortableName)) {
				return install, ReasonNotUserInstall
			}
			if !env.Writable(dir) || !env.Writable(filepath.Join(dir, datadir.PortableName)) {
				return install, ReasonNotWritable
			}
			install.Kind, install.Root = KindWindowsPortable, dir
			return install, ReasonNone
		}
		if !env.Writable(dir) {
			return install, ReasonNotWritable
		}
		install.Kind, install.Root = KindWindowsSetup, dir
	case "linux":
		if env.AppImage != "" {
			return install, ReasonAppImage
		}
		if exe == "/usr/bin/motty" {
			kind := KindNone
			switch {
			case env.DebInstalled != nil && env.DebInstalled(exe):
				kind = KindLinuxDeb
			case env.RPMInstalled != nil && env.RPMInstalled(exe):
				kind = KindLinuxRPM
			}
			if kind != KindNone {
				install.Kind, install.Root = kind, filepath.Dir(exe)
				if env.PolkitAvailable == nil || !env.PolkitAvailable() {
					return install, ReasonAuthorizationUnavailable
				}
				return install, ReasonNone
			}
		}
		for _, root := range []string{"/usr", "/opt", "/snap", "/var/lib/flatpak"} {
			if under(exe, root) {
				return install, ReasonSystemInstall
			}
		}
		// <prefix>/bin/<exe>, with the menu entry install.sh makes under the prefix.
		bin := filepath.Dir(exe)
		prefix := filepath.Dir(bin)
		desktop := filepath.Join(prefix, "share", "applications", filepath.Base(exe)+".desktop")
		if filepath.Base(bin) != "bin" || !linuxPrefix.MatchString(prefix) || !env.Exists(desktop) {
			return install, ReasonNotUserInstall
		}
		if !env.Writable(bin) {
			return install, ReasonNotWritable
		}
		install.Kind, install.Root = KindLinuxPrefix, prefix
	default:
		return install, ReasonNotUserInstall
	}
	return install, ReasonNone
}

// Package describes which release asset belongs to this installation.
func (install Install) Package() update.Package {
	switch install.Kind {
	case KindLinuxDeb:
		return update.PackageDeb
	case KindLinuxRPM:
		return update.PackageRPM
	case KindWindowsPortable:
		return update.PackagePortable
	}
	return update.PackageArchive
}
