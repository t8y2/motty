package workbench

import (
	"testing"
	"time"
)

func TestForegroundSSHHost(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"ssh", "test-tx"}, "test-tx"},
		{[]string{"/usr/bin/ssh", "-p", "2222", "user@example.com"}, "example.com"},
		{[]string{`C:\Windows\System32\OpenSSH\SSH.EXE`, "-J", "user@jump", "-i", "my key", "-o", "HostName=internal", "-vtp2222", "--", "Test-TX", "tmux", "attach"}, "Test-TX"},
		{[]string{"ssh", "-Fconfig", "-luser", "ssh://demo@[2001:db8::1]:2222/"}, "2001:db8::1"},
		{[]string{"ssh", "-o", "ProxyCommand=ssh -W %h:%p gateway", "ops@prod"}, "prod"},
		{[]string{"ssh", "-i", "keyfile"}, ""},
		{[]string{"ssh", "-Z", "unknown", "prod"}, ""},
		{[]string{"ssh", "-G", "example.com"}, ""},
		{[]string{"ssh", "-W", "host:22", "gateway"}, ""},
		{[]string{"ssh", "host\nextra"}, ""},
		{[]string{"ssh-add", "keyfile"}, ""},
		{[]string{"bash", "-c", "ssh test-tx"}, ""},
		{[]string{"ssh"}, ""},
	} {
		if got := foregroundSSHHost(tc.args); got != tc.want {
			t.Errorf("foregroundSSHHost(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

type tabForegroundShell struct {
	fakeShell
	args []string
}

func (s *tabForegroundShell) ForegroundArgs() ([]string, bool) { return s.args, true }

func TestLocalSSHLabelFollowsForegroundWithoutRenaming(t *testing.T) {
	state := &State{activeSection: sectionTerminal}
	var now time.Duration
	state.options.Now = func() time.Duration { return now }
	id, pane, err := state.deck.Create("Local")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.deck.Bind(id, pane, 1); err != nil {
		t.Fatal(err)
	}
	state.sessions = []Session{{ID: 1, HostID: localHostID, term: newTerminal(80, 24)}}
	session := &state.sessions[0]
	shell := &tabForegroundShell{args: []string{"bash"}}
	session.term.shell = shell
	check := func(want string) {
		t.Helper()
		if got := state.tabLabel(activeTab(state)); got != want {
			t.Fatalf("tab = %q, want %q", got, want)
		}
	}
	// The shell echoed the command before OpenSSH was the foreground job.
	state.syncLocalForeground(session, true, false)
	check("Local")
	shell.args = []string{"ssh", "test-tx"}
	now += foregroundProbeGap
	state.syncLocalForeground(session, false, false)
	check("test-tx")
	if state.tabBaseLabel(activeTab(state)) != "Local" {
		t.Fatal("temporary SSH destination leaked into the rename or save name")
	}
	session.term.triggerTitle = "Deploy"
	check("Deploy")
	session.term.triggerTitle = ""
	state.tabTitleMode = tabTitleTerminal
	session.term.screen.Write([]byte("\x1b]2;remote title\x07"))
	check("remote title")
	state.tabTitleMode = tabTitleDirectory
	session.term.reportedDirectory.Path = "/project"
	session.term.reportedHome = "/home/demo"
	check("/project")
	state.tabTitleMode = tabTitleConnection
	check("test-tx")
	shell.args = []string{"bash"}
	now += foregroundProbeGap
	state.syncLocalForeground(session, true, false)
	check("Local")
	shell.args = []string{"ssh", "other"}
	now += foregroundProbeGap
	state.syncLocalForeground(session, true, false)
	check("other")
	if err := state.deck.Rename(id, "Pinned"); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.SetNamed(id, true); err != nil {
		t.Fatal(err)
	}
	check("Pinned")
	state.syncLocalForeground(session, false, true)
	check("Pinned")
}

func TestSplitTabListsLocalSSHDestinations(t *testing.T) {
	state := threeVisiblePaneState(t)
	tab := activeTab(state)
	for i, pane := range state.deck.Panes(tab.ID, nil) {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		if !ok {
			t.Fatal("missing session")
		}
		session.HostID = localHostID
		session.host.localShell = "bash"
		session.foreground.sshHost = []string{"one", "two", "one"}[i]
	}
	if got := state.tabLabel(tab); got != "one|two" {
		t.Fatalf("split tab = %q, want one|two", got)
	}
}
