package workbench

import "testing"

func BenchmarkCommandLayout(b *testing.B) {
	t := newTerminalWithScrollback(120, 40, 20000)
	t.screen.SetPromptToken("t")
	t.setCommandBlocks(true)
	for range 4000 {
		t.screen.Write([]byte(commandTestA + "$ " + commandTestB + "cmd\r\n" + commandTestC + "output\r\n" + commandTestD))
	}
	t.screen.Write([]byte(commandTestA + "$ " + commandTestB))
	if len(t.screen.CommandBlocks()) != 4000 {
		b.Fatal("missing command history")
	}
	t.commandLayout(40)
	b.ReportAllocs()
	for b.Loop() {
		t.screen.Write([]byte("\rx"))
		t.commandLayout(40)
	}
}
