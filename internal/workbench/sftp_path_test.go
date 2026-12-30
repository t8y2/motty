package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
)

func TestSFTPQuotedAddress(t *testing.T) {
	state, w, _, host, dir := dualSFTPFixture(t, 1)
	local := filepath.Join(dir, "two words")
	if err := os.Mkdir(local, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		view        *sftpView
		input, want string
	}{
		{w.testLocalView(), `"` + local + `"`, local},
		{w.testRemoteView(), `"/home/test/docs"`, "/home/test/docs"},
	} {
		folder := tc.view.active()
		*folder.pathInput() = *text.NewEditor(tc.input)
		state.submitSFTPPath(tc.view)
		dualWait(t, state, w, host.windows[0].view, func() bool {
			return !tc.view.busy && folder.navigation.id == 0
		})
		if folder.path != tc.want {
			t.Errorf("submitting %q opened %q, want %q", tc.input, folder.path, tc.want)
		}
	}
}

func TestUnquoteSFTPPath(t *testing.T) {
	for input, want := range map[string]string{
		`"C:\Program Files\tools"`: `C:\Program Files\tools`,
		`' notes '`:                " notes ",
		`""`:                       "",
		`"docs'`:                   `"docs'`,
		`"`:                        `"`,
		`a"b`:                      `a"b`,
		` file `:                   ` file `,
	} {
		if got := unquoteSFTPPath(input); got != want {
			t.Errorf("unquoteSFTPPath(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNormalizeRemotePathInput(t *testing.T) {
	winFolder := &sftpFolder{path: "/C:/Users"}
	winRootFromHistory := &sftpFolder{
		path:    "/",
		history: sftpHistory{entries: []sftpVisit{{path: "/C:/Users"}}},
	}
	posixFolder := &sftpFolder{path: "/home/test"}

	for _, tc := range []struct {
		name   string
		folder *sftpFolder
		input  string
		want   string
	}{
		{"windows backslash abs", winFolder, `C:\Users\Blizzard\Downloads`, "/C:/Users/Blizzard/Downloads"},
		{"windows slash abs", winFolder, "D:/work/motty", "/D:/work/motty"},
		{"windows drive root backslash", winFolder, `C:\`, "/C:/"},
		{"windows drive bare", winFolder, "C:", "/C:"},
		{"windows leading slash mixed separators", winFolder, `/C:\Users\Blizzard`, "/C:/Users/Blizzard"},
		{"windows relative backslash", winFolder, `Blizzard\Downloads`, "Blizzard/Downloads"},
		{"windows relative parent backslash", winFolder, `..\Public`, "../Public"},
		{"windows root detected from history", winRootFromHistory, `D:\Projects\app`, "/D:/Projects/app"},
		{"windows drive-relative without separator untouched", winFolder, "C:Downloads", "C:Downloads"},
		{"windows leading backslash untouched", winFolder, `\Users\Blizzard`, `\Users\Blizzard`},
		{"windows UNC path untouched", winFolder, `\\server\share`, `\\server\share`},
		{"posix server keeps drive-like input literal", posixFolder, `C:\Users\Blizzard\Downloads`, `C:\Users\Blizzard\Downloads`},
		{"posix server keeps backslash literal", posixFolder, `foo\bar`, `foo\bar`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeRemotePathInput(tc.folder, tc.input); got != tc.want {
				t.Fatalf("normalizeRemotePathInput(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSubmitSFTPPathAcceptsWindowsDrivePathsOnlyOnWindowsRemote(t *testing.T) {
	now := time.Now()
	state, _, w, _, remoteTab, remote, _ := openSFTPWorkspaceFixture(t)
	remote.mu.Lock()
	remote.entries["/C:"] = []os.FileInfo{workbenchFileInfo{name: "Users", mode: os.ModeDir | 0o755, when: now}}
	remote.entries["/C:/Users"] = []os.FileInfo{workbenchFileInfo{name: "Blizzard", mode: os.ModeDir | 0o755, when: now}}
	remote.entries["/C:/Users/Blizzard"] = []os.FileInfo{workbenchFileInfo{name: "Downloads", mode: os.ModeDir | 0o755, when: now}}
	remote.entries["/C:/Users/Blizzard/Downloads"] = nil
	remote.entries["/home/test/C:\\literal"] = nil
	remote.mu.Unlock()

	// On a POSIX path (/home/test), a backslash path stays literal and relative.
	folder := remoteTab.view.active()
	*folder.pathInput() = *text.NewEditor(`C:\literal`)
	state.submitSFTPPath(remoteTab.view)
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && folder.path == `/home/test/C:\literal`
	})

	// Once browsing a Windows SFTP remote (/C:/Users), submitting Windows drive
	// paths (with or without quotes) navigates directly instead of joining under /C:/Users.
	w.navigateTab(remoteTab, "/C:/Users")
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && folder.path == "/C:/Users"
	})
	for _, tc := range []struct {
		input string
		want  string
	}{
		{`C:\Users\Blizzard\Downloads`, "/C:/Users/Blizzard/Downloads"},
		{`"C:\Users\Blizzard"`, "/C:/Users/Blizzard"},
		{`C:\`, "/C:"},
		{`Users\Blizzard\Downloads`, "/C:/Users/Blizzard/Downloads"},
	} {
		*folder.pathInput() = *text.NewEditor(tc.input)
		state.submitSFTPPath(remoteTab.view)
		waitSFTPWorkspace(t, state, func() bool {
			return !remoteTab.view.busy && folder.path == tc.want
		})
	}
}
