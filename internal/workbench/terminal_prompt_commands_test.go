package workbench

import (
	"strings"
	"testing"
)

func TestPromptCommandBlocksFollowSessionSettings(t *testing.T) {
	state := &State{}
	for _, banner := range []string{
		"SSH-2.0-JumpServer", "SSH-2.0-KoKo", "SSH-2.0-Go",
		"SSH-2.0-OpenSSH_9.1", "SSH-2.0-dropbear_2022.83",
	} {
		session := &Session{host: Host{Protocol: protocolSSH}, serverVersion: banner}
		if !state.promptCommandBlocks(session) {
			t.Fatalf("no passive detection for %s", banner)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*State, *Session)
	}{
		{"integration off", func(s *State, _ *Session) { s.shellIntegrationOff = true }},
		{"host opt out", func(_ *State, s *Session) { s.host.NoShellIntegration = true }},
		{"device console setting", func(_ *State, s *Session) { s.host.DeviceConsole = true }},
		{"device console session", func(_ *State, s *Session) { s.deviceConsole = true }},
		{"device banner", func(_ *State, s *Session) { s.serverVersion = "SSH-2.0-Huawei-1.5" }},
		{"container command", func(_ *State, s *Session) { s.containerCommand = "attach" }},
		{"telnet", func(_ *State, s *Session) { s.host.Protocol = protocolTelnet }},
		{"local", func(_ *State, s *Session) { s.HostID = localHostID }},
		{"mosh", func(_ *State, s *Session) { s.host.Terminal = terminalMosh }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{}
			session := &Session{host: Host{Protocol: protocolSSH}, serverVersion: "SSH-2.0-JumpServer"}
			tc.change(state, session)
			if state.promptCommandBlocks(session) {
				t.Fatal("passive detection enabled outside an interactive SSH shell")
			}
		})
	}
}

func TestPromptCommandPromptNeedsHostFormOnlyOnMenuableServers(t *testing.T) {
	for _, tc := range []struct {
		name, prompt string
		menu, want   bool
	}{
		{"standard host prompt", "root@box:~# ", false, true},
		{"standard bash default", "bash-4.4# ", false, true},
		{"standard bare root prompt", "# ", false, true},
		{"gateway host prompt", "root@box:~# ", true, true},
		{"gateway bare prompt", "# ", true, false},
		{"menu prompt", "asset> ", false, false},
		{"password prompt", "user@box password: ", false, false},
		{"program prompt", "mysql> ", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := commandTestTerminal(t, 40, 8)
			tr.promptBlocks = true
			tr.promptMenu = tc.menu
			tr.screen.Write([]byte(tc.prompt))
			if got := tr.promptCommandPrompt(); got != tc.want {
				t.Fatalf("prompt %q on menuable=%v = %v, want %v", tc.prompt, tc.menu, got, tc.want)
			}
		})
	}
}

func TestPromptCommandBlockRecordsAnUnintegratedStandardShell(t *testing.T) {
	tr := commandTestTerminal(t, 40, 8)
	tr.promptBlocks = true
	shell := &fakeShell{}
	tr.shell = shell
	receive := func(s string) { tr.screen.Write([]byte(s)); tr.promptCommandOutput() }
	receive("bash-4.4$ ")
	tr.send([]byte("ls -l\r"))
	receive("ls -l\r\ntotal 0\r\nfile\r\nbash-4.4$ ")
	blocks := tr.screen.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable || blocks[0].End-blocks[0].HiddenStart != 2 {
		t.Fatalf("standard unintegrated shell block = %+v, want two hidden output rows", blocks)
	}
	if string(shell.input) != "ls -l\r" || tr.commandReporting {
		t.Fatalf("passive detection changed shell input %q or claimed command reporting", shell.input)
	}
}

func TestPromptCommandBlockRequiresAnEchoAndFollowingPrompt(t *testing.T) {
	tr := commandTestTerminal(t, 30, 8)
	tr.promptBlocks = true
	tr.promptMenu = true
	shell := &fakeShell{}
	tr.shell = shell
	receive := func(s string) { tr.screen.Write([]byte(s)); tr.promptCommandOutput() }
	receive("asset> ")
	tr.send([]byte("one\r"))
	receive("one\r\nconnecting...\r\n[root@host ~]# ")
	if tr.screen.CommandBlockList().Len() != 0 {
		t.Fatal("recorded a menu selection")
	}
	cmd := strings.Repeat("x", 35)
	tr.send([]byte(cmd))
	receive(cmd)
	tr.sendKey([]byte("\r"))
	receive("\r\nfirst\r\nsecond\r\n[root@host")
	if tr.screen.CommandBlockList().Len() != 0 {
		t.Fatal("incomplete prompt finished the block")
	}
	receive(" /tmp]# ")
	blocks := tr.screen.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable || blocks[0].HiddenStart-blocks[0].Start != 2 || blocks[0].End-blocks[0].HiddenStart != 2 {
		t.Fatalf("wrapped command or next prompt swallowed: %+v", blocks)
	}
	if string(shell.input) != "one\r"+cmd+"\r" || tr.commandReporting || tr.screen.AtPrompt() || tr.integrated {
		t.Fatal("visual detection wrote to the gateway or claimed a trusted prompt")
	}
	tr.screen.Resize(50, 8)
	if blocks = tr.screen.CommandBlocks(); len(blocks) != 1 || !blocks[0].Foldable {
		t.Fatalf("lost block after reflow: %+v", blocks)
	}
}

func TestPromptCommandBlockIncludesMainScreenApplication(t *testing.T) {
	tr := commandTestTerminal(t, 40, 8)
	tr.promptBlocks = true
	tr.promptMenu = true
	shell := &fakeShell{}
	tr.shell = shell
	receive := func(s string) { tr.screen.Write([]byte(s)); tr.promptCommandOutput() }
	receive("root@host:~# ")
	tr.send([]byte("top\r"))
	receive("top\r\n\x1b[?1h\x1b=\x1b[?25l\x1b[H\x1b[2Jtop - first frame\r\n")
	receive("root@host:~# ") // A prompt-shaped row still belongs to the program.
	if tr.screen.CommandBlockList().Len() != 0 {
		t.Fatal("finished the command before the application exited")
	}
	tr.sendKey([]byte("q"))
	receive("\x1b[?1l\x1b>\x1b[?25h\r\nroot@host:~# ")
	blocks := tr.screen.CommandBlocks()
	if len(blocks) != 1 || !blocks[0].Foldable || blocks[0].End-blocks[0].HiddenStart != 2 {
		t.Fatalf("main-screen application output was not captured: %+v", blocks)
	}
	if got := string(shell.input); got != "top\rq" {
		t.Fatalf("gateway received unexpected input %q", got)
	}
}

func TestPromptCommandRejectsAmbiguousInput(t *testing.T) {
	for _, tc := range []struct{ name, prompt, input, output string }{
		{"menu", "# ", "1\r", "1\r\nlogin\r\n"},
		{"password", "user@host password: ", "private\r", "\r\nwelcome\r\n"},
		{"no echo", "root@box:~# ", "secret\r", "\r\nwelcome\r\n"},
		{"interrupt", "root@box:~# ", "abc\x03", "abc^C\r\ninterrupted\r\n"},
		{"paste", "root@box:~# ", "a\nb\r", "a\r\nb\r\n"},
		{"no output", "root@box:~# ", "true\r", "true\r\n"},
		{"alternate", "\x1b[?1049hroot@box:~# ", "foo\r", "foo\r\nbar\r\n\x1b[?1049l"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := commandTestTerminal(t, 40, 8)
			tr.promptBlocks = true
			tr.promptMenu = true
			tr.shell = &fakeShell{}
			tr.screen.Write([]byte(tc.prompt))
			tr.send([]byte(tc.input))
			tr.screen.Write([]byte(tc.output + "user@host:~$ "))
			tr.promptCommandOutput()
			if tr.screen.CommandBlockList().Len() != 0 {
				t.Fatal("inferred a command from ambiguous activity")
			}
		})
	}
}

func TestPromptCommandFallbackLeavesTrustedMarkersAuthoritative(t *testing.T) {
	for _, tc := range []struct {
		name             string
		commandReporting bool
		setPrompt        bool
	}{
		{"command start reported", true, false},
		{"prompt markers present", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := commandTestTerminal(t, 40, 8)
			tr.promptBlocks = true
			tr.commandReporting = tc.commandReporting
			tr.shell = &fakeShell{}
			receive := func(s string) { tr.screen.Write([]byte(s)); tr.promptCommandOutput() }
			marker := func(s string) string {
				if !tc.setPrompt {
					return s
				}
				return commandTestA + s + commandTestB
			}
			receive(marker("root@host:~# "))
			tr.send([]byte("echo hi\r"))
			receive("echo hi\r\nhi\r\n" + marker("root@host:~# "))
			if tr.screen.CommandBlockList().Len() != 0 {
				t.Fatal("passive fallback recorded a command the shell's markers own")
			}
		})
	}
}
