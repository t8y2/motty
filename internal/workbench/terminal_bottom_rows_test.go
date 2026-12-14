package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

func TestTerminalBottomRowsResizeLocalPTY(t *testing.T) {
	state, session := openLocal(t)
	state.Wake()
	paintedTexts(state)
	cols, fullRows := session.term.screen.Size()
	for _, gap := range []int{3, 0} {
		state.terminalBottomRows = gap
		state.applyTerminalPadding()
		state.flushShellSizes()
		wantRows := fullRows - gap
		if gotCols, gotRows := session.term.screen.Size(); gotCols != cols || gotRows != wantRows {
			t.Fatalf("local screen = %dx%d, want %dx%d", gotCols, gotRows, cols, wantRows)
		}
		session.term.send([]byte("printf 'local-pty '; stty size\n"))
		localShellOutput(t, state, session, fmt.Sprintf("local-pty %d %d", wantRows, cols))
	}
}

func TestTerminalBottomRowsFollowDetectedSystemAndResizePTY(t *testing.T) {
	state, _, conn, shell := liveSession(t)
	session := &state.sessions[0]
	state.terminalBottomRows = 3
	paintedTexts(state)
	before := state.layoutForSession(session.ID)
	for _, tc := range []struct {
		system sshconn.RemoteSystem
		gap    int
	}{
		{sshconn.SystemUbuntu, 3},
		{sshconn.SystemWindows, 0},
	} {
		conn.set(func(status *sshconn.Status) { status.System = tc.system })
		state.Wake()
		canvas, _ := paintedTexts(state)
		state.flushShellSizes()
		wantRows := before.rows - tc.gap
		if cols, rows := session.term.screen.Size(); cols != before.cols || rows != wantRows {
			t.Fatalf("%s screen = %dx%d, want %dx%d", tc.system, cols, rows, before.cols, wantRows)
		}
		if got, want := shell.lastSize(), state.terminalSize(before.cols, wantRows); got != want {
			t.Fatalf("%s PTY = %+v, want %+v", tc.system, got, want)
		}
		hit, ok := canvas.HitBounds(terminalControlHit(session.ID))
		if want := before.area.Height - float32(tc.gap)*state.cellHeight; !ok || hit.Height != want {
			t.Fatalf("%s terminal hit = %+v, want height %v", tc.system, hit, want)
		}
	}
}

func TestTerminalBottomRowsSessionScope(t *testing.T) {
	state, session, _ := selectionState()
	state.terminalBottomRows = 8
	for _, tc := range []struct {
		name     string
		system   sshconn.RemoteSystem
		protocol hostProtocol
		terminal hostTerminal
		local    bool
		want     int
	}{
		{name: "linux ssh", system: sshconn.SystemLinux, want: 8},
		{name: "unknown ssh"}, {name: "windows ssh", system: sshconn.SystemWindows},
		{name: "mac ssh", system: sshconn.SystemDarwin},
		{name: "local mac", system: sshconn.SystemDarwin, local: true, want: 8},
		{name: "local linux", system: sshconn.SystemLinux, local: true, want: 8},
		{name: "local windows", system: sshconn.SystemWindows, local: true, want: 8},
		{name: "wsl", system: sshconn.SystemUbuntu, protocol: protocolWSL},
		{name: "desktop over ssh", system: sshconn.SystemWindows, protocol: protocolRDP},
		{name: "telnet", system: sshconn.SystemLinux, protocol: protocolTelnet},
		{name: "mosh", system: sshconn.SystemLinux, terminal: terminalMosh},
		{name: "et", system: sshconn.SystemLinux, terminal: terminalET},
	} {
		session.HostID = 0
		if tc.local {
			session.HostID = localHostID
		}
		session.host = Host{System: tc.system, Protocol: tc.protocol, Terminal: tc.terminal, ViaSSH: tc.protocol == protocolRDP}
		chrome, _ := state.terminalChromeForSession(session.ID)
		if chrome.bottomRows != tc.want {
			t.Errorf("%s reserved %d rows, want %d", tc.name, chrome.bottomRows, tc.want)
		}
	}
}

func TestTerminalBottomRowsShrinkInShortPanes(t *testing.T) {
	const cellHeight = 17.5
	pad := padNormal.padding()
	for _, available := range []int{4, 5, 7, 16} {
		bounds := gfx.Rect{Width: 800, Height: pad.top + float32(available)*cellHeight + pad.bottom}
		got := terminalPaneGeometry(bounds, 8, cellHeight, terminalChrome{bottomRows: 8}, pad)
		wantReserved := min(8, max(available-minTerminalRows, 0))
		if got.rows != max(minTerminalRows, available-wantReserved) || got.bottomGap != float32(wantReserved)*cellHeight {
			t.Errorf("%d available rows: %d usable, gap %v", available, got.rows, got.bottomGap)
		}
	}
}

// A full-screen program owns every row the pane affords: the margin is for the
// prompt on the main screen, so vim, less and tmux do not render above a blank
// strip. Entering or leaving the alternate screen refits the grid and tells the
// remote the new size, and the main screen takes its margin back afterwards.
func TestTerminalBottomRowsGiveTheAlternateScreenTheWholeHeight(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	session.host.System = sshconn.SystemLinux
	state.terminalBottomRows = 5
	state.fitTerminals()
	main := state.layoutForSession(session.ID)
	if main.bottomGap <= 0 {
		t.Fatalf("the main screen reserved no rows: %+v", main)
	}
	resizesBefore := shell.resizeCount()

	shell.say("\x1b[?1049h")
	state.Wake()

	alt := state.layoutForSession(session.ID)
	if alt.bottomGap != 0 || alt.rows <= main.rows {
		t.Fatalf("the alternate screen kept the margin: %+v -> %+v", main, alt)
	}
	if cols, rows := session.term.screen.Size(); cols != alt.cols || rows != alt.rows {
		t.Fatalf("screen = %dx%d, want %dx%d", cols, rows, alt.cols, alt.rows)
	}
	if shell.resizeCount() <= resizesBefore {
		t.Fatal("the whole-height size was not told to the remote")
	}
	if got, want := shell.lastSize(), state.terminalSize(alt.cols, alt.rows); got != want {
		t.Fatalf("PTY = %+v, want %+v", got, want)
	}

	shell.say("\x1b[?1049l")
	state.Wake()
	if restored := state.layoutForSession(session.ID); restored != main {
		t.Fatalf("leaving the alternate screen did not restore the margin: %+v -> %+v", main, restored)
	}
}

func TestTerminalBottomRowsSettingsPersistAndReset(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	clickSettingsChoiceInRow(t, state, state.messages.Tools.TerminalBottomRows, "3")
	if restored := newTestState(t, options); restored.terminalBottomRows != 3 {
		t.Fatalf("saved bottom rows = %d, want 3", restored.terminalBottomRows)
	}
	state.restoreSettingsDefaults(settingsTerminal)
	if restored := newTestState(t, options); restored.terminalBottomRows != 0 {
		t.Fatalf("reset bottom rows = %d, want 0", restored.terminalBottomRows)
	}
}
