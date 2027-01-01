package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
)

func TestImportSSHConfigResolvesIncludesForNativePicksOnly(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	relative := filepath.Join(dir, "rel.conf")
	absolute := filepath.Join(t.TempDir(), "abs.conf")
	for path, text := range map[string]string{
		config:   fmt.Sprintf("Include rel.conf\nInclude %q\nHost picked\n    HostName picked.example.com\n", filepath.ToSlash(absolute)),
		relative: "Host relative\n    HostName relative.example.com\n",
		absolute: "Host absolute\n    HostName absolute.example.com\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, test := range []struct {
		name         string
		contentOnly  bool
		wantHosts    []string
		wantWarnings int
	}{
		{"path picker", false, []string{"relative.example.com", "absolute.example.com", "picked.example.com"}, 0},
		{"content picker", true, []string{"picked.example.com"}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			options := testOptions(t)
			if test.contentOnly {
				// Use the offscreen adapter to deliver a FileRef. This picker
				// exercises the same contents-only branch as the browser.
				options.PickFiles = app.OpenFilesAsync
				options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
					t.Fatal("content picker used the native path picker")
					return nil, nil
				}
			} else {
				options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{config}, nil }
			}
			state := newTestState(t, options)
			if test.contentOnly {
				driver := modalEventDriver(t, state)
				if err := driver.QueueOpenFiles([]string{config}, nil); err != nil {
					t.Fatal(err)
				}
			}

			before := len(state.hosts)
			state.Click(hitImportSSHConfig)
			state.Wake()
			var imported []string
			for _, host := range state.hosts[before:] {
				imported = append(imported, host.Address)
			}
			if !slices.Equal(imported, test.wantHosts) {
				t.Fatalf("imported hosts = %v, want %v", imported, test.wantHosts)
			}
			if state.modal != modalHostImportResult || state.hostImportResult.visible != test.wantWarnings {
				t.Fatalf("modal = %v, warnings = %v, want %d import warnings",
					state.modal, state.hostImportResult.warnings, test.wantWarnings)
			}
		})
	}
}
