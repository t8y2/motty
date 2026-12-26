package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func transferTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	homeEnv := "HOME"
	switch runtime.GOOS {
	case "windows":
		homeEnv = "USERPROFILE"
	case "plan9":
		homeEnv = "home"
	}
	t.Setenv(homeEnv, home)
	return home
}

func TestValidateTransferRootsExpandsHomeRelativePath(t *testing.T) {
	home := transferTestHome(t)
	downloads := filepath.Join(home, "Downloads")
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	type rootCase struct {
		configured string
		absolute   string
	}
	tests := []rootCase{
		{configured: "~", absolute: home},
		{configured: "~/Downloads", absolute: downloads},
	}
	if runtime.GOOS == "windows" {
		tests = append(tests, rootCase{configured: `~\Downloads`, absolute: downloads})
	}
	for _, test := range tests {
		t.Run(test.configured, func(t *testing.T) {
			resolved, err := filepath.EvalSymlinks(test.absolute)
			if err != nil {
				t.Fatal(err)
			}
			validated, err := validateTransferRoots([]string{test.configured})
			if err != nil {
				t.Fatalf("validateTransferRoots: %v", err)
			}
			if len(validated) != 1 || validated[0].configured != test.absolute || validated[0].resolved != resolved {
				t.Fatalf("validated root = %#v, want configured %q and resolved %q", validated, test.absolute, resolved)
			}
			if _, err := resolveTransferPath(validated, filepath.Join(test.absolute, "file.txt"), false, false); err != nil {
				t.Fatalf("resolveTransferPath inside home-relative root: %v", err)
			}
			if _, err := resolveTransferPath(validated, filepath.Join(filepath.Dir(test.absolute), "outside.txt"), false, false); err == nil {
				t.Fatal("resolveTransferPath accepted a path outside the expanded root")
			}
		})
	}
}

func TestValidateTransferRootsKeepsSymlinkContainment(t *testing.T) {
	root := transferTestHome(t)
	real := filepath.Join(root, "real")
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	validated, err := validateTransferRoots([]string{"~/link"})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []string{link, resolved} {
		if _, err := resolveTransferPath(validated, filepath.Join(allowed, "new.txt"), false, false); err != nil {
			t.Fatalf("home-relative symlink root should accept %q: %v", allowed, err)
		}
	}
	if _, err := resolveTransferPath(validated, filepath.Join(outside, "new.txt"), false, false); err == nil {
		t.Fatal("resolved symlink root accepted an outside path")
	}
	escape := filepath.Join(real, "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveTransferPath(validated, filepath.Join(link, "escape", "new.txt"), false, false); err == nil {
		t.Fatal("home-relative root accepted a symbolic link escaping its directory")
	}
}

func TestValidateTransferRootsRejectsRelativeAndUnknownHomePaths(t *testing.T) {
	if _, err := validateTransferRoots([]string{"Downloads"}); err == nil {
		t.Fatal("relative transfer root was accepted")
	}
	if _, err := validateTransferRoots([]string{"~other/Downloads"}); err == nil {
		t.Fatal("~user transfer root was accepted")
	}
}
