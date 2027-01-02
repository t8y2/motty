package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/shellkind"
)

func TestLocalTerminalPathsUseShellQuoting(t *testing.T) {
	otherShellWant := `'C:\docs\it'\''s.txt' `
	if runtime.GOOS == "windows" {
		otherShellWant = `"C:\docs\it's.txt" `
	}
	for _, tc := range []struct {
		name string
		kind shellkind.Kind
		path string
		want string
	}{
		{"PowerShell expression", shellkind.PowerShell, `C:\docs\$(Write-Output INJECTION).txt`, `'C:\docs\$(Write-Output INJECTION).txt' `},
		{"PowerShell quotes", shellkind.PowerShell, `C:\docs\it's ‘quoted’ ‚and‛.txt`, `'C:\docs\it''s ‘‘quoted’’ ‚‚and‛‛.txt' `},
		{"POSIX", shellkind.POSIX, `C:\docs\it's.txt`, `'C:\docs\it'\''s.txt' `},
		{"cmd", shellkind.Cmd, `C:\docs\report.txt`, `"C:\docs\report.txt" `},
		{"Nushell keeps platform quoting", shellkind.Nushell, `C:\docs\it's.txt`, otherShellWant},
		{"fish keeps platform quoting", shellkind.Fish, `C:\docs\it's.txt`, otherShellWant},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			session.HostID = localHostID
			session.term.shell = kindShell{fakeShell: shell, kind: tc.kind}
			if !dropFilesOnTerminal(t, state, session, tc.path).Handled {
				t.Fatal("terminal did not consume the drop")
			}
			if got := shell.typed(); got != tc.want {
				t.Fatalf("drop wrote %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLocalTerminalPowerShellPathsRoundTrip(t *testing.T) {
	program, err := exec.LookPath("pwsh")
	if err != nil && runtime.GOOS == "windows" {
		program, err = exec.LookPath("powershell.exe")
	}
	if err != nil {
		t.Skip("PowerShell is not installed")
	}
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.HostID = localHostID
	session.term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
	paths := []string{
		`C:\docs\$(Write-Output INJECTION).txt`,
		`C:\docs\it's ‘quoted’ ‚and‛.txt`,
		"C:\\docs\\`$HOME 项目.txt",
	}
	if !session.sendTerminalPaths(true, paths) {
		t.Fatal("paths were not sent")
	}
	// Interpret the actual terminal input as arguments to a harmless command.
	// Expansion, lost quotes or split arguments change the JSON round trip.
	script := `[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); ` +
		`function Test-Paths { ConvertTo-Json -Compress -InputObject @($args) }; Test-Paths ` + shell.typed()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("PowerShell: %v\n%s", err, output)
	}
	var got []string
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatalf("PowerShell output %q: %v", output, err)
	}
	if !reflect.DeepEqual(got, paths) {
		t.Fatalf("PowerShell received %q, want %q", got, paths)
	}
}

func TestLocalTerminalDropRejectsWholeBatchWithControlCharacters(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.HostID = localHostID
	for _, path := range []string{"/docs/a\nb", "/a\rb/docs", "/docs/a\x1bb", "/docs/a\x7fb"} {
		if !dropFilesOnTerminal(t, state, session, "/docs/ok", path).Handled {
			t.Fatal("terminal did not consume the drop")
		}
		if got := shell.typed(); got != "" {
			t.Fatalf("drop with %q wrote %q", path, got)
		}
	}
	dropFilesOnTerminal(t, state, session, "/docs/ok", "/docs/项目 A")
	want := "'/docs/ok' '/docs/项目 A' "
	if runtime.GOOS == "windows" {
		want = "\"/docs/ok\" \"/docs/项目 A\" "
	}
	if got := shell.typed(); got != want {
		t.Fatalf("valid drop wrote %q, want %q", got, want)
	}
}

func TestInsertSFTPPathsRejectsControlsBeforeWriting(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	for _, local := range []bool{false, true} {
		if local {
			session.HostID = localHostID
		}
		for _, tc := range []struct{ dir, name string }{
			{"/docs", "a\rb"},
			{"/docs", "a\tb"},
			{"/a\nb", "notes"},
		} {
			entries := []sftpclient.Entry{{Name: "ok"}, {Name: tc.name}}
			sent := state.insertSFTPPaths(session, local, tc.dir, entries)
			if sent || shell.typed() != "" {
				t.Fatalf("local=%v, dir=%q, name=%q: sent=%v, wrote %q", local, tc.dir, tc.name, sent, shell.typed())
			}
		}
	}
}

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

// A file dropped on a remote terminal whose upload cannot start must not fall
// into recording playback: the page's recording drop area stops at terminal
// panes.
func TestDroppingAFileOnATerminalWithoutAFolderIsNotPlayedAsARecording(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("plain file"), 0o600); err != nil {
		t.Fatal(err)
	}
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&gfx.Canvas{}, size)
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	x, y := bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
	if over := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: x, Y: y}); over.Handled {
		t.Fatal("a terminal that cannot upload accepted the hover as a recording drop")
	}
	if drop := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: x, Y: y, Paths: []string{file}}); drop.Handled {
		t.Fatal("a terminal that cannot upload accepted the drop as a recording")
	}
	if state.playback != nil || state.modal == modalRecordingPlayback {
		t.Fatal("a plain file dropped on a terminal opened recording playback")
	}
	for _, item := range state.fileNotices.items {
		if item.title == state.messages.RecordingOpen {
			t.Fatalf("dropping on a terminal reported a recording failure: %+v", item)
		}
	}
}

// A host confined to its interactive session cannot receive dropped files over
// SFTP; the terminal says so instead of treating the file as a recording.
func TestDroppingAFileOnAnInteractiveOnlyTerminalExplainsWhyItCannotUpload(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.InteractiveOnly = true
	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("plain file"), 0o600); err != nil {
		t.Fatal(err)
	}
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&gfx.Canvas{}, size)
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	x, y := bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
	if over := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: x, Y: y}); !over.Handled {
		t.Fatal("an interactive-only terminal did not accept the hover")
	}
	if state.terminalDrop != (terminalDrop{}) {
		t.Fatalf("an interactive-only terminal showed an upload target: %+v", state.terminalDrop)
	}
	if drop := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: x, Y: y, Paths: []string{file}}); !drop.Handled {
		t.Fatal("an interactive-only terminal did not take the drop")
	}
	if len(state.fileNotices.items) == 0 {
		t.Fatal("an interactive-only terminal gave no reason for refusing the drop")
	}
	notice := state.fileNotices.items[len(state.fileNotices.items)-1]
	if notice.title != session.Title || notice.detail != state.messages.SFTPErrInteractiveOnly {
		t.Fatalf("drop notice = %+v, want title %q detail %q", notice, session.Title, state.messages.SFTPErrInteractiveOnly)
	}
	if state.playback != nil || state.modal == modalRecordingPlayback {
		t.Fatal("an interactive-only terminal opened recording playback")
	}
}

// Playback keeps taking a recording dropped on a page that is neither a
// terminal nor a file panel.
func TestDroppingARecordingOutsideTerminalsStillPlaysIt(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.activeSection = sectionHosts
	recording := terminalRecording{cols: 80, rows: 24, active: true}
	recording.append(0, terminalRecordingOutput, []byte("hello\r\n"))
	path := filepath.Join(t.TempDir(), "demo.cast")
	if err := os.WriteFile(path, encodeAsciicast(&recording, "demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	if drop := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: 700, Y: 450, Paths: []string{path}}); !drop.Handled {
		t.Fatal("a recording dropped on the hosts page was not accepted")
	}
	if state.modal != modalRecordingPlayback || state.playback == nil || state.playback.title != "demo" {
		t.Fatalf("playback modal=%v play=%+v", state.modal, state.playback)
	}
}
