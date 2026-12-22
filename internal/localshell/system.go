package localshell

import (
	"os"
	"runtime"
	"sync"

	"motty/internal/systemid"
)

// LocalSystem is this machine's system, named the way a remote host's is: the
// kernel family on macOS, Windows, FreeBSD and AIX, and on Linux the
// distribution from /etc/os-release, with the marker files an appliance leaves
// taking precedence over the distribution it borrows its userland from. It is
// read once: the system cannot change while the process runs, and a local
// terminal is painted on every frame.
func LocalSystem() systemid.System { return localSystem() }

var localSystem = sync.OnceValue(readLocalSystem)

func readLocalSystem() systemid.System {
	if runtime.GOOS != "linux" {
		return localSystemFrom(runtime.GOOS, systemid.Release{}, nil)
	}
	return localSystemFrom("linux", osRelease(os.ReadFile), existingMarkers(systemid.MarkerPaths(), markerExists))
}

// localSystemFrom names a system from the facts read from this machine's files,
// so a test can cover every platform and distribution without the host running
// the test being that platform.
func localSystemFrom(goos string, release systemid.Release, markers []string) systemid.System {
	if goos != "linux" {
		return systemid.Parse(goos)
	}
	return systemid.Classify("linux", release, markers)
}

// Prefer the administrator's release file over the vendor's copy.
func osRelease(readFile func(string) ([]byte, error)) systemid.Release {
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		if r := systemid.ParseRelease(string(data)); r != (systemid.Release{}) {
			return r
		}
	}
	return systemid.Release{}
}

// existingMarkers returns the marker files that exist, in the order they are
// read, so a NAS or a Proxmox install is named by its marker and not by the
// distribution whose userland it borrows.
func existingMarkers(paths []string, exists func(string) bool) []string {
	markers := make([]string, 0, len(paths))
	for _, path := range paths {
		if exists(path) {
			markers = append(markers, path)
		}
	}
	return markers
}

func markerExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
