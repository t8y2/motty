package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Enabling the SSH config sync imports hosts reached through Include, with
// relative paths resolved from the root config's directory: both for a nested
// Include and when ~/.ssh/config is a symlink into a dotfiles tree.
func TestSSHSyncImportsIncludedHosts(t *testing.T) {
	for _, tc := range []struct {
		name    string
		symlink bool
	}{
		{name: "nested-relative-include"},
		{name: "symlinked-config", symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.symlink && runtime.GOOS == "windows" {
				t.Skip("symlinks need privileges on Windows")
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			sshDir := filepath.Join(home, ".ssh")
			if err := os.MkdirAll(filepath.Join(sshDir, "config.d", "work"), 0o700); err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(sshDir, "config")
			if tc.symlink {
				target := filepath.Join(t.TempDir(), "config")
				if err := os.WriteFile(target, []byte("Include config.d/*.conf\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, root); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(root, []byte("Include config.d/*.conf\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sshDir, "config.d", "work.conf"), []byte("Include config.d/work/nested.conf\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sshDir, "config.d", "work", "nested.conf"), []byte("Host work\n    HostName work.example\n    User deploy\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			options := freshOptions(t)
			options.SSHConfigPath = root
			state := newTestState(t, options)
			state.clickSSHSync(hitSettingsSSHSyncToggle)
			if !state.sshSync.file.Enabled {
				t.Fatalf("sync did not turn on: %s", state.status)
			}
			for _, host := range state.hosts {
				if host.Label == "work" && host.Address == "work.example" && host.User == "deploy" {
					return
				}
			}
			t.Fatalf("included host was not synced: hosts=%+v status=%s", state.hosts, state.status)
		})
	}
}
