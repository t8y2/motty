package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestSFTPNameToneFollowsTheMode(t *testing.T) {
	for _, c := range []struct {
		mode os.FileMode
		want sftpNameTone
		why  string
	}{
		{0o644, sftpNamePlain, "a plain file"},
		{0o600, sftpNamePlain, "a file only its owner may read"},
		{0o400, sftpNamePlain, "a read-only file"},
		{0o755, sftpNameExecutable, "a program"},
		{0o700, sftpNameExecutable, "a program only its owner may run"},
		{0o111, sftpNameExecutable, "an execute-only file is a program first"},
		{0o000, sftpNameUnreadable, "a file nobody may read"},
		{0o200, sftpNameUnreadable, "a writable file nobody may read"},
		{0o4755, sftpNameExecutable, "a set-user-id program"},
		{os.ModeDir | 0o755, sftpNamePlain, "a folder carries an execute bit like every other"},
		{os.ModeDir | 0o000, sftpNamePlain, "a folder is not colored for what its mode says"},
		{os.ModeSymlink | 0o777, sftpNamePlain, "a link's mode is the link's, not its target's"},
		{os.ModeNamedPipe | 0o644, sftpNamePlain, "a pipe is not a program"},
	} {
		if got := sftpNameToneFor(c.mode); got != c.want {
			t.Errorf("%s (%v) = %d, want %d", c.why, c.mode, got, c.want)
		}
	}
}

// TestLocalPanelPaintsNamesByTheirPermissions reads the colors the panel gives
// the name column: the mode is what the list already has, so nothing else on the
// window has to be asked for it.
func TestLocalPanelPaintsNamesByTheirPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the file modes this test needs are not a Windows file's")
	}
	state, session, _, _ := openTestSFTP(t)
	dir := t.TempDir()
	files := map[string]os.FileMode{"run.sh": 0o755, "plain.txt": 0o644, "secret.txt": 0o000}
	for name, mode := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	view := openLocalPane(t, state, session, dir)
	if sftpLocalRowIndexOrNegative(view, "run.sh") < 0 {
		t.Fatal("the fixture's files are not on the local side")
	}
	canvas, _ := paintedTexts(state)
	want := map[string]gfx.Color{
		"run.sh":     state.pal.success,
		"plain.txt":  state.pal.text,
		"secret.txt": state.pal.danger,
	}
	seen := map[string]bool{}
	for _, text := range canvas.Texts() {
		color, ok := want[text.Value]
		if !ok {
			continue
		}
		seen[text.Value] = true
		if text.Style.Color != color {
			t.Errorf("%s is painted in %v, want %v", text.Value, text.Style.Color, color)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("the panel did not paint the name of %s", name)
		}
	}
}
