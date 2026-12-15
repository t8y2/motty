package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func TestDropOnLocalSideCopiesIntoFolderRowWithoutUploading(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	source := localFixture(t)
	paths := []string{filepath.Join(source, "report.txt"), filepath.Join(source, "photos")}
	dir := localFixture(t)
	if err := os.Mkdir(filepath.Join(dir, "archive"), 0o700); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, dir)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	panel := state.contextRect
	row := 1
	if view.lfolder.rows[row].entry.Name != "photos" {
		t.Fatal("missing local folder row")
	}
	event := gfx.FileDropEvent{
		Phase: gfx.FileDropOver, X: panel.X + 40, Y: panel.Y + 60, Paths: paths,
		Target: sftpListRowID(t, &view.lfolder, row),
	}
	if result := state.FileDrop(event); !result.Handled || !view.dropping || view.dropRow != row {
		t.Fatalf("local folder hover: %+v, row %d", result, view.dropRow)
	}
	event.Phase = gfx.FileDropDrop
	if result := state.FileDrop(event); !result.Handled || view.dropping || len(view.transfers) != 0 {
		t.Fatalf("local folder drop: %+v, transfers %v", result, view.transfers)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.localBusy })
	for _, root := range []string{filepath.Dir(paths[0]), filepath.Join(dir, "photos")} {
		for name, want := range map[string]string{"report.txt": "local report", "photos/a.jpg": "jpg"} {
			if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
				t.Fatalf("%s in %s = %q, %v", name, root, got, err)
			}
		}
	}
}

func TestLocalDropRejectsRecursiveCopiesAndExistingFolders(t *testing.T) {
	dir := localFixture(t)
	photos := filepath.Join(dir, "photos")
	for _, target := range []string{dir, photos} {
		if err := copyDroppedPath(dir, target); !errors.Is(err, errLocalCopyInside) {
			t.Fatalf("copy into %q: %v", target, err)
		}
	}
	other := localFixture(t)
	if err := copyDroppedPath(photos, other); !errors.Is(err, os.ErrExist) {
		t.Fatalf("copy into existing folder: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(other, "photos", "a.jpg")); err != nil || string(got) != "jpg" {
		t.Fatalf("existing folder changed: %q, %v", got, err)
	}
}

func TestLocalDropDoesNotFollowLinks(t *testing.T) {
	dir := localFixture(t)
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(filepath.Join(dir, "photos"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := copyDroppedPath(dir, link); !errors.Is(err, errLocalCopyInside) {
		t.Fatalf("copy into descendant via link: %v", err)
	}
	if err := copyDroppedPath(link, t.TempDir()); !errors.Is(err, sftpclient.ErrSymbolicLink) {
		t.Fatalf("copy of symlink: %v", err)
	}
}

func TestLocalDropRollsBackNestedLinkAndAllowsRetry(t *testing.T) {
	source, dir := localFixture(t), t.TempDir()
	// WalkDir visits a.jpg before the link, so there is already a file to undo.
	link := filepath.Join(source, "photos", "z-link")
	if err := os.Symlink("a.jpg", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := copyDroppedPath(source, dir); !errors.Is(err, sftpclient.ErrSymbolicLink) {
		t.Fatalf("nested link: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("destination after failed copy: %v, %v", entries, err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := copyDroppedPath(source, dir); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, filepath.Base(source), "photos", "a.jpg")); err != nil || string(got) != "jpg" {
		t.Fatalf("retried copy: %q, %v", got, err)
	}
}

func TestLocalDropRejectsSpecialFiles(t *testing.T) {
	if info, err := os.Lstat(os.DevNull); err != nil || info.Mode()&os.ModeDevice == 0 || !filepath.IsLocal(filepath.Base(os.DevNull)) {
		t.Skip("no null device in the filesystem")
	}
	if err := copyDroppedPath(os.DevNull, t.TempDir()); !errors.Is(err, sftpclient.ErrNotRegularFile) {
		t.Fatalf("copy of device: %v", err)
	}
}

func TestLocalDropErrorsAreLocalized(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		m := i18n.For(language)
		state := &State{messages: m}
		for err, want := range map[error]string{
			sftpclient.ErrSymbolicLink:   m.SFTPErrCopySymlink,
			sftpclient.ErrNotRegularFile: m.SFTPErrCopySpecialFile,
		} {
			if got := state.localFileError(err); got == "" || got != want || got == err.Error() {
				t.Errorf("%s: copy error %v displayed as %q, want %q", language, err, got, want)
			}
		}
	}
}

func TestLocalTerminalFileDropCopiesRefreshesAndReportsConflicts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	state, session := openLocal(t)
	state.Wake()
	state.Click(hitSFTPOpen)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	panel := state.contextRect
	source := filepath.Join(t.TempDir(), "test.txt")
	if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	event := gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: panel.X + 40, Y: panel.Y + 100, Paths: []string{source}}
	view := session.files
	if result := state.FileDrop(event); !result.Handled || !view.localBusy || state.modal != modalNone {
		t.Fatalf("file panel did not take the drop: %+v, modal %v", result, state.modal)
	}
	if result := state.FileDrop(event); result.Handled {
		t.Fatal("the busy panel let a second drop through to recording playback")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.localBusy })
	if len(view.lfolder.rows) != 1 || view.lfolder.rows[0].entry.Name != "test.txt" {
		t.Fatalf("listing after copy: %+v", view.lfolder.rows)
	}
	if err := os.WriteFile(source, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.FileDrop(event)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.localBusy })
	if !strings.Contains(view.errorText, state.messages.SFTPErrDirectoryExists) || !strings.Contains(view.errorText, "test.txt") {
		t.Fatalf("duplicate error = %q", view.errorText)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "test.txt")); err != nil || string(got) != "original" {
		t.Fatalf("existing destination = %q, %v", got, err)
	}
}
