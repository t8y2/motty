package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/text/encoding/simplifiedchinese"

	"motty/internal/charset"
	"motty/internal/sshconn"
)

// encodingLiveSession is liveSession for a host with a remote charset. The
// encoding has to be on the saved host before the shell is opened, as the
// dialog would have saved it.
func encodingLiveSession(t testing.TB, encoding string) (*State, *world, *fakeConn, *fakeShell) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts[0].Encoding = encoding
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	return state, world, fake, shell
}

// gbkBytes encodes text with x/text directly, independently of the decoder
// under test, so a shared mistake in the codec mapping cannot hide a bug.
func gbkBytes(t testing.TB, text string) []byte {
	t.Helper()
	data, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatalf("encode %q as GBK: %v", text, err)
	}
	return data
}

// TestGB18030OutputIsDecodedToTheScreen is the reported bug: a server whose
// LANG is GB18030 sends `ls -lrt` output in GB18030, which must not be a row
// of replacement characters.
func TestGB18030OutputIsDecodedToTheScreen(t *testing.T) {
	state, world, _, shell := encodingLiveSession(t, "GB18030")
	shell.say(string(gbkBytes(t, "总计 中文目录\r\n")))
	state.Wake()
	screen := screenText(state, 0)
	if !strings.Contains(screen, "总计 中文目录") {
		t.Fatalf("GB18030 output was not decoded:\n%q", screen)
	}
	if strings.Contains(screen, "\uFFFD") {
		t.Fatalf("GB18030 output produced replacement characters:\n%q", screen)
	}
	// A host with an explicit remote charset must not ask the server to switch
	// its locale to UTF-8: the flag reaches sshconn through ShellConfig.
	if len(world.conns) == 0 || len(world.conns[0].configs) == 0 || !world.conns[0].configs[0].SkipUTF8Locale {
		t.Fatal("the SSH session was not told to keep the server's locale")
	}
}

func TestUTF8OutputIsUntouched(t *testing.T) {
	state, _, _, shell := encodingLiveSession(t, "")
	shell.say("总计 中文目录\r\n")
	state.Wake()
	if !strings.Contains(screenText(state, 0), "总计 中文目录") {
		t.Fatalf("UTF-8 output changed:\n%q", screenText(state, 0))
	}
}

func TestGBKOutputSplitAcrossReads(t *testing.T) {
	// Drain can end in the middle of a multibyte character. The two halves must
	// join into one character on the screen, not two replacement runes.
	state, _, _, shell := encodingLiveSession(t, "GBK")
	data := gbkBytes(t, "中文\r\n")
	shell.say(string(data[:3]))
	state.Wake()
	shell.say(string(data[3:]))
	state.Wake()
	if !strings.Contains(screenText(state, 0), "中文") {
		t.Fatalf("split GBK output was not rejoined:\n%q", screenText(state, 0))
	}
	if strings.Contains(screenText(state, 0), "\uFFFD") {
		t.Fatalf("split GBK output produced replacement characters:\n%q", screenText(state, 0))
	}
}

func TestTypedChineseIsEncodedForTheRemoteCharset(t *testing.T) {
	state, _, _, shell := encodingLiveSession(t, "GB18030")
	state.terminalText(state.sessions[0].ID, app.TextEvent{Kind: app.TextInsert, Text: "中文"})
	typed := shell.typed()
	want := gbkBytes(t, "中文")
	if !strings.Contains(typed, string(want)) {
		t.Fatalf("typed Chinese was not encoded to GB18030: %q (want %q)", typed, want)
	}
	if strings.Contains(typed, "中文") {
		t.Fatalf("UTF-8 Chinese leaked into the remote stream: %q", typed)
	}
}

func TestControlKeysAreNotReencoded(t *testing.T) {
	state, _, _, shell := encodingLiveSession(t, "GB18030")
	state.terminalText(state.sessions[0].ID, app.TextEvent{Kind: app.TextInsert, Text: "echo"})
	// Enter is a plain carriage return; encoding must leave it byte-identical.
	if !state.sessions[0].term.writeShellInput([]byte("\r")) {
		t.Fatal("Enter was not written to the shell")
	}
	if !strings.Contains(shell.typed(), "echo\r") {
		t.Fatalf("Enter did not reach the shell unchanged: %q", shell.typed())
	}
}

func TestShellConfigSkipsUTF8LocaleForLegacyCharset(t *testing.T) {
	// The fake connection records the ShellConfig openShell built.
	_, world, _, _ := encodingLiveSession(t, "Big5")
	if len(world.conns) == 0 || len(world.conns[0].configs) == 0 {
		t.Fatal("no shell config was recorded")
	}
	if !world.conns[0].configs[0].SkipUTF8Locale {
		t.Fatal("a Big5 host must not request a UTF-8 LANG")
	}
}

func TestShellConfigKeepsUTF8LocaleByDefault(t *testing.T) {
	_, world, _, _ := encodingLiveSession(t, "")
	if len(world.conns) == 0 || len(world.conns[0].configs) == 0 {
		t.Fatal("no shell config was recorded")
	}
	if world.conns[0].configs[0].SkipUTF8Locale {
		t.Fatal("a UTF-8 host must keep asking the server for a UTF-8 locale")
	}
}

func TestLiveEncodingSwitchDecodesAfterRedrawAndEncodesInput(t *testing.T) {
	state, _, _, shell := encodingLiveSession(t, "")
	session := &state.sessions[0]

	// Remote server emits GB18030 while the session is still on UTF-8.
	shell.say(string(gbkBytes(t, "总计 中文目录\r\n")))
	state.Wake()
	if !strings.Contains(screenText(state, 0), "\uFFFD") {
		t.Fatalf("expected garbled output before switching encoding:\n%q", screenText(state, 0))
	}

	// Switch the live session to GB18030 without reconnecting.
	if !state.setSessionEncoding(session, "GB18030") {
		t.Fatal("setSessionEncoding(GB18030) returned false")
	}
	if session.term.encoding != "GB18030" || session.host.Encoding != "GB18030" {
		t.Fatalf("session encoding = (%q, %q), want GB18030", session.term.encoding, session.host.Encoding)
	}
	if state.hosts[0].Encoding != "" {
		t.Fatalf("switching a live session changed the saved host to %q", state.hosts[0].Encoding)
	}
	if !strings.Contains(state.status, "GB18030") {
		t.Fatalf("status = %q, want GB18030 mention", state.status)
	}
	if state.pendingFocus != state.activeTerminalFocusHit() {
		t.Fatalf("focus was not restored to active terminal after switching encoding")
	}

	// The remote shell redraws in GB18030.
	shell.say("\x1b[2J\x1b[H" + string(gbkBytes(t, "总计 中文目录\r\n")))
	state.Wake()
	screen := screenText(state, 0)
	if !strings.Contains(screen, "总计 中文目录") || strings.Contains(screen, "\uFFFD") {
		t.Fatalf("output after live switch to GB18030 was not decoded cleanly:\n%q", screen)
	}

	// Typed Chinese must now be encoded as GB18030.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "中文"})
	if !strings.Contains(shell.typed(), string(gbkBytes(t, "中文"))) {
		t.Fatalf("typed text was not encoded as GB18030: %q", shell.typed())
	}

	// Switch back to UTF-8 on the fly.
	if !state.setSessionEncoding(session, charset.UTF8) {
		t.Fatal("setSessionEncoding(UTF-8) returned false")
	}
	if session.term.encoding != "" || session.term.decoder != nil {
		t.Fatalf("switching back to UTF-8 left encoding=%q decoder=%v", session.term.encoding, session.term.decoder)
	}
	shell.say("\x1b[2J\x1b[H回归 UTF-8\r\n")
	state.Wake()
	if !strings.Contains(screenText(state, 0), "回归 UTF-8") {
		t.Fatalf("output after switching back to UTF-8 was not decoded:\n%q", screenText(state, 0))
	}
}

func TestLiveEncodingSwitchDropsPartialMultibyteState(t *testing.T) {
	state, _, _, shell := encodingLiveSession(t, "GBK")
	session := &state.sessions[0]

	partial := gbkBytes(t, "中")
	shell.say(string(partial[:1]))
	state.Wake()

	if !state.setSessionEncoding(session, charset.UTF8) {
		t.Fatal("setSessionEncoding(UTF-8) returned false")
	}
	shell.say("你好\r\n")
	state.Wake()
	screen := screenText(state, 0)
	if !strings.Contains(screen, "你好") || strings.Contains(screen, "\uFFFD") {
		t.Fatalf("stale partial GBK byte leaked after switching to UTF-8:\n%q", screen)
	}
}

func TestTerminalToolbarEncodingMenuSwitchesLiveSession(t *testing.T) {
	state, _, _, _ := encodingLiveSession(t, "")
	state.activeSection = sectionTerminal
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	tool, ok := offeredTerminalTool(state, hitTerminalEncoding)
	if !ok {
		t.Fatal("terminal toolbar does not offer encoding switcher")
	}
	if tool.style != iconButtonQuiet || !strings.Contains(tool.hint, charset.UTF8) {
		t.Fatalf("default encoding tool = %+v", tool)
	}

	state.Click(hitTerminalEncoding)
	if !state.encodingMenu.open {
		t.Fatal("clicking toolbar encoding button did not open encoding menu")
	}

	canvas.Reset()
	state.Paint(&canvas, size)
	gbkIndex := slices.Index(charset.Encodings, "GBK")
	if gbkIndex < 0 {
		t.Fatal("GBK missing from charset.Encodings")
	}
	state.Click(hitTerminalEncodingMenu.At(gbkIndex))
	if state.encodingMenu.open {
		t.Fatal("encoding menu stayed open after picking an encoding")
	}
	if state.sessions[0].term.encoding != "GBK" {
		t.Fatalf("encoding = %q, want GBK", state.sessions[0].term.encoding)
	}
	tool, ok = offeredTerminalTool(state, hitTerminalEncoding)
	if !ok || tool.style != iconButtonQuiet || !strings.Contains(tool.hint, "GBK") {
		t.Fatalf("GBK encoding tool = %+v, want quiet style with GBK hint", tool)
	}
}

func TestTerminalContextMenuOffersEncodingSubmenu(t *testing.T) {
	state, _, _, _ := encodingLiveSession(t, "")
	session := &state.sessions[0]
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	rightClick(state, session, 400, 300)
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	wantLabel := fmt.Sprintf(state.messages.Tools.EncodingTipFmt, charset.UTF8)
	found := false
	for _, hit := range canvas.Hits() {
		if hit.Label == wantLabel {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("terminal context menu did not render encoding submenu %q", wantLabel)
	}
}

func TestMoshSessionDisablesLiveEncodingSwitch(t *testing.T) {
	state, _, _, _ := encodingLiveSession(t, "")
	session := &state.sessions[0]
	session.host.Protocol = protocolSSH
	session.host.Terminal = terminalMosh
	if state.sessionSupportsEncoding(session) {
		t.Fatal("mosh session must not support live encoding switch")
	}
	if state.setSessionEncoding(session, "GBK") {
		t.Fatal("setSessionEncoding succeeded on a mosh session")
	}
	tool, ok := offeredTerminalTool(state, hitTerminalEncoding)
	if !ok || !tool.disabled {
		t.Fatalf("mosh encoding tool = %+v, want disabled", tool)
	}
}

func TestLiveEncodingSwitchOffersOnlyShellHosts(t *testing.T) {
	state, _, _, _ := encodingLiveSession(t, "")
	session := &state.sessions[0]
	for _, protocol := range []hostProtocol{protocolSSH, protocolTelnet, protocolSerial} {
		session.host.Protocol = protocol
		if !state.sessionSupportsEncoding(session) {
			t.Fatalf("protocol %d must offer the live encoding switch", protocol)
		}
	}
	session.host.Protocol = protocolWSL
	if state.sessionSupportsEncoding(session) || state.setSessionEncoding(session, "GBK") {
		t.Fatal("a WSL session has no remote charset to switch")
	}
}

func TestLiveEncodingSwitchStaysWithItsTab(t *testing.T) {
	state, _, _, _ := encodingLiveSession(t, "")
	session := &state.sessions[0]
	if !state.setSessionEncoding(session, "GBK") {
		t.Fatal("setSessionEncoding(GBK) returned false")
	}
	if session.host.Encoding != "GBK" {
		t.Fatalf("tab host encoding = %q; a reconnect of the tab would lose the choice", session.host.Encoding)
	}
	if state.hosts[0].Encoding != "" {
		t.Fatalf("saved host encoding = %q, want it untouched", state.hosts[0].Encoding)
	}
}
