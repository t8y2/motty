package localshell

import (
	"errors"
	"slices"
	"testing"

	"motty/internal/systemid"
)

func TestParseOSReleaseID(t *testing.T) {
	for _, test := range []struct {
		name string
		data string
		want string
	}{
		{"plain", "ID=deepin\n", "deepin"},
		{"double quoted", "ID=\"openEuler\"\n", "openeuler"},
		{"single quoted", "ID='deepin'\n", "deepin"},
		{"whitespace", "  ID=deepin  \n", "deepin"},
		{"first ID wins", "ID=deepin\nID=ubuntu\n", "deepin"},
		{"no ID", "PRETTY_NAME=\"Deepin 25\"\nNAME=\"Deepin\"\n", ""},
		{"empty", "", ""},
	} {
		if got := parseOSReleaseID([]byte(test.data)); got != test.want {
			t.Errorf("%s: parseOSReleaseID(%q) = %q, want %q", test.name, test.data, got, test.want)
		}
	}
}

func TestOSReleaseIDUsesTheFirstFileThatNamesASystem(t *testing.T) {
	files := map[string]string{
		// /etc/os-release exists but has no ID, so the fallback file is read.
		"/etc/os-release":     "NAME=\"Deepin\"\n",
		"/usr/lib/os-release": "ID=deepin\n",
	}
	readFile := func(path string) ([]byte, error) {
		data, ok := files[path]
		if !ok {
			return nil, errors.New("missing")
		}
		return []byte(data), nil
	}
	if got := osReleaseID(readFile); got != "deepin" {
		t.Fatalf("osReleaseID() = %q, want deepin", got)
	}
}

func TestOSReleaseIDStopsAtTheFirstFileWithAnID(t *testing.T) {
	var read []string
	readFile := func(path string) ([]byte, error) {
		read = append(read, path)
		if path == "/etc/os-release" {
			return []byte("ID=ubuntu\n"), nil
		}
		return nil, errors.New("missing")
	}
	if got := osReleaseID(readFile); got != "ubuntu" {
		t.Fatalf("osReleaseID() = %q, want ubuntu", got)
	}
	if !slices.Equal(read, []string{"/etc/os-release"}) {
		t.Fatalf("osReleaseID read %v, want only /etc/os-release", read)
	}
}

func TestOSReleaseIDIsEmptyWhenNoFileHasOne(t *testing.T) {
	readFile := func(string) ([]byte, error) { return nil, errors.New("missing") }
	if got := osReleaseID(readFile); got != "" {
		t.Fatalf("osReleaseID() = %q, want empty", got)
	}
}

func TestExistingMarkersKeepsTheOrderTheyAreRead(t *testing.T) {
	got := existingMarkers([]string{"/a", "/b", "/c"}, func(path string) bool { return path != "/b" })
	if want := []string{"/a", "/c"}; !slices.Equal(got, want) {
		t.Fatalf("existingMarkers() = %v, want %v", got, want)
	}
}

func TestLocalSystemFromNamesEveryPlatform(t *testing.T) {
	for goos, want := range map[string]systemid.System{
		"darwin":  systemid.Darwin,
		"windows": systemid.Windows,
		"freebsd": systemid.FreeBSD,
		"aix":     systemid.AIX,
		"linux":   systemid.Linux,
	} {
		if got := localSystemFrom(goos, "", nil); got != want {
			t.Errorf("localSystemFrom(%q) = %v, want %v", goos, got, want)
		}
	}
	if got := localSystemFrom("linux", "deepin", nil); got != systemid.Deepin {
		t.Errorf("localSystemFrom(linux, deepin) = %v, want %v", got, systemid.Deepin)
	}
	if got := localSystemFrom("linux", "debian", []string{"/usr/trim"}); got != systemid.FnOS {
		t.Errorf("localSystemFrom(linux, debian, /usr/trim) = %v, want %v", got, systemid.FnOS)
	}
}
