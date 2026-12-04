package localshell

import (
	"os"
	"runtime"
	"strings"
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
		return localSystemFrom(runtime.GOOS, "", nil)
	}
	return localSystemFrom("linux", osReleaseID(os.ReadFile), existingMarkers(systemid.MarkerPaths(), markerExists))
}

// localSystemFrom names a system from the facts read from this machine's files,
// so a test can cover every platform and distribution without the host running
// the test being that platform.
func localSystemFrom(goos, osReleaseID string, markers []string) systemid.System {
	if goos != "linux" {
		return systemid.Parse(goos)
	}
	return systemid.Classify("linux", osReleaseID, markers)
}

// osReleaseFiles are read in order, and the first one with an ID wins.
var osReleaseFiles = [...]string{"/etc/os-release", "/usr/lib/os-release"}

// osReleaseID is the ID= field of the first os-release file that has one, or ""
// when none of the files names a system.
func osReleaseID(readFile func(string) ([]byte, error)) string {
	for _, path := range osReleaseFiles {
		data, err := readFile(path)
		if err != nil {
			continue
		}
		if id := parseOSReleaseID(data); id != "" {
			return id
		}
	}
	return ""
}

// parseOSReleaseID is the ID= value in an os-release file, lowercased and
// unquoted, or "" when the file has none.
func parseOSReleaseID(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || key != "ID" {
			continue
		}
		return strings.ToLower(strings.Trim(strings.TrimSpace(value), `"'`))
	}
	return ""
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
