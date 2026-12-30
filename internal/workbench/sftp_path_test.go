package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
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

func TestNormalizeWindowsSFTPPath(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"windows backslash abs", `C:\Users\Blizzard\Downloads`, "/C:/Users/Blizzard/Downloads"},
		{"windows slash abs", "D:/work/motty", "/D:/work/motty"},
		{"windows drive root backslash", `C:\`, "/C:/"},
		{"windows drive bare", "C:", "/C:"},
		{"windows leading slash mixed separators", `/C:\Users\Blizzard`, "/C:/Users/Blizzard"},
		{"windows relative backslash", `Blizzard\Downloads`, "Blizzard/Downloads"},
		{"windows relative parent backslash", `..\Public`, "../Public"},
		{"windows drive-relative without separator untouched", "C:Downloads", "C:Downloads"},
		{"windows drive-relative with subdirectory untouched", "C:Downloads\\logs", "C:Downloads\\logs"},
		{"windows leading backslash untouched", `\Users\Blizzard`, `\Users\Blizzard`},
		{"windows UNC path untouched", `\\server\share`, `\\server\share`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeWindowsSFTPPath(tc.input); got != tc.want {
				t.Fatalf("normalizeWindowsSFTPPath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestSubmitSFTPPathAcceptsWindowsDrivePaths(t *testing.T) {
	for _, protocol := range []struct {
		name  string
		value hostProtocol
	}{
		{"ssh", protocolSSH},
		{"sftp", protocolSFTP},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			now := time.Now()
			state, _, w, _, remoteTab, remote, _ := openSFTPWorkspaceFixture(t)
			remoteTab.session.host.Protocol = protocol.value
			remoteTab.session.conn.(*fakeConn).set(func(status *sshconn.Status) {
				status.System = sshconn.SystemWindows
			})
			remote.mu.Lock()
			remote.entries["/C:"] = []os.FileInfo{workbenchFileInfo{name: "Users", mode: os.ModeDir | 0o755, when: now}}
			remote.entries["/C:/Users"] = []os.FileInfo{workbenchFileInfo{name: "Blizzard", mode: os.ModeDir | 0o755, when: now}}
			remote.entries["/C:/Users/Blizzard"] = []os.FileInfo{workbenchFileInfo{name: "Downloads", mode: os.ModeDir | 0o755, when: now}}
			remote.entries["/C:/Users/Blizzard/Downloads"] = nil
			remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "C:", mode: os.ModeDir | 0o755, when: now}}
			remote.mu.Unlock()

			folder := remoteTab.view.active()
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

			// The server root has no drive prefix. A drive previously seen on this
			// Windows connection still identifies the path syntax there.
			w.navigateTab(remoteTab, "/")
			waitSFTPWorkspace(t, state, func() bool { return !remoteTab.view.busy && folder.path == "/" })
			*folder.pathInput() = *text.NewEditor("C:/Users")
			state.submitSFTPPath(remoteTab.view)
			waitSFTPWorkspace(t, state, func() bool { return !remoteTab.view.busy && folder.path == "/C:/Users" })
		})
	}
}

func TestSubmitSFTPPathKeepsLiteralNamesOnNonWindowsRemote(t *testing.T) {
	for _, system := range []struct {
		name  string
		value sshconn.RemoteSystem
	}{
		{"linux", sshconn.SystemLinux},
		{"unknown", sshconn.SystemUnknown},
	} {
		t.Run(system.name, func(t *testing.T) {
			state, _, w, _, tab, remote, _ := openSFTPWorkspaceFixture(t)
			// Saved host information may come from a previous connection.
			tab.session.host.System = sshconn.SystemWindows
			tab.session.conn.(*fakeConn).set(func(status *sshconn.Status) {
				status.System = system.value
			})

			remote.mu.Lock()
			remote.entries["/C:/Users"] = nil
			remote.entries["/C:/Users/foo\\bar"] = nil
			remote.entries["/C:/Users/foo/bar"] = nil
			remote.entries["/home/test/foo\\bar"] = nil
			remote.entries["/home/test/foo/bar"] = nil
			remote.entries["/home/test/C:\\literal"] = nil
			remote.mu.Unlock()

			folder := tab.view.active()
			for _, location := range []string{"/C:/Users", "/home/test"} {
				w.navigateTab(tab, location)
				waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && folder.path == location })
				*folder.pathInput() = *text.NewEditor("foo\\bar")
				state.submitSFTPPath(tab.view)
				waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy })
				if want := location + "/foo\\bar"; folder.path != want {
					t.Fatalf("opened %q, want literal directory %q", folder.path, want)
				}
			}
			w.navigateTab(tab, "/home/test")
			waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && folder.path == "/home/test" })
			*folder.pathInput() = *text.NewEditor("C:\\literal")
			state.submitSFTPPath(tab.view)
			waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy })
			if want := "/home/test/C:\\literal"; folder.path != want {
				t.Fatalf("opened %q, want literal directory %q", folder.path, want)
			}
		})
	}
}
