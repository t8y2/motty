package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func organizedDownloadFixture(t *testing.T) (*State, *Session, string) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	state.sftpDownloadDirectory = t.TempDir()
	state.options.WallNow = func() time.Time { return time.Date(2026, 12, 4, 0, 15, 0, 0, time.Local) }
	session.endpoint.Host = "build.example"
	session.host.Address = "next-connection.example"
	state.clickFilesSettings(hitSettingsDownloadByHostDate)
	return state, session, filepath.Join(state.sftpDownloadDirectory, "build.example", "2026-12-04")
}

func TestSFTPDownloadByHostDateGroupsFilesAndFolders(t *testing.T) {
	state, session, folder := organizedDownloadFixture(t)
	for _, name := range []string{"docs", "notes.txt"} {
		clickSFTPRow(t, state, session.files, name)
	}
	state.Click(hitSFTPDownload)
	waitDownloadCompleted(t, state, session, 2)
	for name, want := range map[string]string{"notes.txt": "hello world", "docs/guide.md": "guide\n"} {
		got, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil || string(got) != want {
			t.Fatalf("downloaded %s = %q, %v", name, got, err)
		}
	}
}

func TestSFTPDownloadByHostDateChecksConflictsInTheDatedFolder(t *testing.T) {
	state, session, folder := organizedDownloadFixture(t)
	if err := os.MkdirAll(filepath.Join(folder, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	clickSFTPRow(t, state, session.files, "docs")
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPDownload)
	if session.files.dialog != sftpDialogDownloadConflict || session.files.downloadConflictCount != 2 {
		t.Fatalf("conflict dialog %v for %d entries", session.files.dialog, session.files.downloadConflictCount)
	}
	state.Click(hitSFTPDialogSubmit)
	waitDownloadCompleted(t, state, session, 2)
	for name, want := range map[string]string{"notes.txt": "mine", "notes (1).txt": "hello world", "docs (1)/guide.md": "guide\n"} {
		got, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
}

func TestSFTPDownloadByHostDateStopsAtUnusableFolder(t *testing.T) {
	state, session, folder := organizedDownloadFixture(t)
	if err := os.WriteFile(filepath.Dir(folder), []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPDownload)
	if len(session.files.transfers) != 0 || !strings.Contains(session.files.errorText, "build.example") {
		t.Fatalf("unusable directory queued %d transfers, error %q", len(session.files.transfers), session.files.errorText)
	}
}

func TestSFTPDownloadByHostDateKeepsServerNamesInOneComponent(t *testing.T) {
	for _, address := range []string{"2001:db8::1", "..", "../build.example", `..\outside`, "CON"} {
		t.Run(address, func(t *testing.T) {
			state, session, _ := organizedDownloadFixture(t)
			session.endpoint.Host = address
			clickSFTPRow(t, state, session.files, "notes.txt")
			state.Click(hitSFTPDownload)
			waitDownloadCompleted(t, state, session, 1)
			servers, err := os.ReadDir(state.sftpDownloadDirectory)
			if err != nil || len(servers) != 1 || !servers[0].IsDir() {
				t.Fatalf("server %q produced %v, %v", address, servers, err)
			}
			name := servers[0].Name()
			if !filepath.IsLocal(name) || strings.ContainsAny(name, `<>:"/\|?*`) || name == "CON" || name == "build.example" {
				t.Fatalf("server %q produced an unsafe or ambiguous folder name %q", address, name)
			}
			got, err := os.ReadFile(filepath.Join(state.sftpDownloadDirectory, name, "2026-12-04", "notes.txt"))
			if err != nil || string(got) != "hello world" {
				t.Fatalf("server %q download = %q, %v", address, got, err)
			}
		})
	}
}

func TestSFTPDownloadByHostDateRejectsServerLinkOutsideDownloads(t *testing.T) {
	state, session, folder := organizedDownloadFixture(t)
	outside := t.TempDir()
	if runtime.GOOS == "windows" {
		// Directory junctions exercise the same boundary without requiring
		// the Windows privilege for creating symbolic links.
		relative, err := filepath.Rel(state.sftpDownloadDirectory, outside)
		if err != nil {
			t.Fatal(err)
		}
		link := exec.Command("cmd", "/d", "/c", "mklink", "/J", "build.example", relative)
		link.Dir = state.sftpDownloadDirectory
		if output, err := link.CombinedOutput(); err != nil {
			t.Fatalf("create directory junction: %v (%s)", err, output)
		}
	} else if err := os.Symlink(outside, filepath.Dir(folder)); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPDownload)
	if len(session.files.transfers) != 0 || session.files.errorText == "" {
		t.Fatalf("linked directory queued %d transfers, error %q", len(session.files.transfers), session.files.errorText)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("outside contents = %v, %v", entries, err)
	}
}

func TestSFTPDownloadByHostDateUsesPickerDirectoryButHonorsSaveAs(t *testing.T) {
	state, session, _ := organizedDownloadFixture(t)
	state.sftpDownloadDirectory = ""
	picked := t.TempDir()
	explicitFile := filepath.Join(picked, "custom.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return explicitFile, nil }
	clickSFTPRow(t, state, session.files, "notes.txt")
	state.Click(hitSFTPDownload)
	waitDownloadCompleted(t, state, session, 1)
	if got, err := os.ReadFile(explicitFile); err != nil || string(got) != "hello world" {
		t.Fatalf("Save As %q: %q, %v", explicitFile, got, err)
	}
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return picked, nil }
	clickSFTPRow(t, state, session.files, "notes.txt")
	clickSFTPRow(t, state, session.files, "docs")
	state.Click(hitSFTPDownload)
	waitDownloadCompleted(t, state, session, 2)
	if got, err := os.ReadFile(filepath.Join(picked, "build.example", "2026-12-04", "docs", "guide.md")); err != nil || string(got) != "guide\n" {
		t.Fatalf("picked folder: %q, %v", got, err)
	}
}

func TestSFTPDownloadByHostDateSettings(t *testing.T) {
	options := testOptions(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvFiles)))
	id := hitSettingsDownloadByHostDate
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 2000})
	if _, ok := hitByID(&canvas, id); !ok {
		t.Fatal("Files settings do not offer organizing downloads")
	}
	if state.sftpDownloadByHostDate {
		t.Fatal("download organization defaults to enabled")
	}
	state.Click(id)
	restored := newTestState(t, options)
	if !restored.sftpDownloadByHostDate {
		t.Fatal("Files settings did not restore the download choice")
	}
	restored.restoreSettingsDefaults(settingsFiles)
	if restored.sftpDownloadByHostDate {
		t.Fatal("Files defaults left download organization enabled")
	}
}
