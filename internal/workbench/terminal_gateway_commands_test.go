package workbench

import (
	"strings"
	"testing"
)

func TestGatewayCommandBlocksRespectSessionAndIntegrationSettings(t *testing.T) {
	state := &State{}
	session := &Session{host: Host{Protocol: protocolSSH, InteractiveOnly: true}}
	for _, banner := range []string{"SSH-2.0-JumpServer", "SSH-2.0-KoKo", "SSH-2.0-Go"} {
		session.serverVersion = banner
		if !state.gatewayCommandBlocks(session) {
			t.Fatalf("no passive detection for %s", banner)
		}
	}
	state.shellIntegration = shellIntegrationOff
	session.host.ShellIntegration = shellIntegrationPreserveHistory
	if !state.gatewayCommandBlocks(session) {
		t.Fatal("host preserve-history override should allow passive detection")
	}
	for _, change := range []func(){
		func() { session.host.ShellIntegration = shellIntegrationOff }, func() { state.shellIntegration = shellIntegrationOff },
		func() { session.host.DeviceConsole = true }, func() { session.deviceConsole = true },
		func() { session.serverVersion = "SSH-2.0-OpenSSH_9.1" }, func() { session.containerCommand = "attach" },
	} {
		session = &Session{host: Host{Protocol: protocolSSH}, serverVersion: "SSH-2.0-JumpServer"}
		state.shellIntegration = shellIntegrationStandard
		change()
		if state.gatewayCommandBlocks(session) {
			t.Fatal("passive detection enabled outside the gateway shell")
		}
	}
}

func TestGatewayCommandBlockRequiresAnEchoAndFollowingPrompt(t *testing.T) {
	tr := commandTestTerminal(t, 30, 8)
	tr.gatewayBlocks = true
	shell := &fakeShell{}
	tr.shell = shell
	receive := func(s string) { tr.screen.Write([]byte(s)); tr.gatewayCommandOutput() }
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

func TestGatewayCommandBlockIncludesMainScreenApplication(t *testing.T) {
	tr := commandTestTerminal(t, 40, 8)
	tr.gatewayBlocks = true
	shell := &fakeShell{}
	tr.shell = shell
	receive := func(s string) { tr.screen.Write([]byte(s)); tr.gatewayCommandOutput() }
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

func TestGatewayCommandRejectsAmbiguousInput(t *testing.T) {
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
			tr.gatewayBlocks = true
			tr.shell = &fakeShell{}
			tr.screen.Write([]byte(tc.prompt))
			tr.send([]byte(tc.input))
			tr.screen.Write([]byte(tc.output + "user@host:~$ "))
			tr.gatewayCommandOutput()
			if tr.screen.CommandBlockList().Len() != 0 {
				t.Fatal("inferred a command from ambiguous activity")
			}
		})
	}
}
