//go:build windows

package localshell

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"motty/internal/term"
	"motty/internal/termsize"
)

var (
	conptyTestReadConsoleW  = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleW")
	conptyTestSetConsoleMod = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleMode")
)

func conptyTestReadLine() string {
	input := windows.Handle(os.Stdin.Fd())
	const cooked = windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT
	if r, _, e := conptyTestSetConsoleMod.Call(uintptr(input), uintptr(cooked)); r == 0 {
		panic(fmt.Sprintf("SetConsoleMode: %v", e))
	}
	buffer := make([]uint16, 1024)
	var read uint32
	if r, _, e := conptyTestReadConsoleW.Call(uintptr(input), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer))*2, uintptr(unsafe.Pointer(&read)), 0); r == 0 {
		panic(fmt.Sprintf("ReadConsoleW: %v", e))
	}
	return string(utf16.Decode(buffer[:read]))
}

func conptyTestPad(s string, width int) string {
	for len(s) < width {
		s += "x"
	}
	return s
}

// TestConPTYCookedResizeChild is a cooked console program with a line editor
// inside ConPTY, like an interactive REPL. It prints output wider than the
// initial terminal so widening reflows rows away, then waits for input.
func TestConPTYCookedResizeChild(t *testing.T) {
	if os.Getenv("MOTTY_TEST_COOKED_RESIZE_CHILD") != "1" {
		t.Skip("ConPTY cooked resize child only")
	}
	write := func(s string) {
		if _, err := os.Stdout.WriteString(s); err != nil {
			panic(err)
		}
	}
	write("setting\r\nsnippet\r\nsnippet-group\r\n")
	lines := [][]string{
		{
			conptyTestPad(`snippet|84.10|01a281c72c2f.0000.16153a4a|0|{"o":20,"d":{"name":"84.10","command":"5sx*h9P3r*","run":true,"group":"x"}}`, 115),
			conptyTestPad(`snippet|84.10|01a281c72c2f.0000.16153a4c|0|{"o":20,"d":{"name":"84.10","command":"5sx*h9P3r*","run":true,"group":"y"}}`, 107),
			conptyTestPad(`snippet-group|ES|01a281c72c2f.0027.16153a4a|0|{"o":49,"d":{"name":"ES","color":"#eab308","explicit":false}}`, 111),
			conptyTestPad(`snippet-group|docker|01a281c72c2f.0028.16153a4a|0|{"o":48,"d":{"name":"docker","color":"#22c55e","explicit":false}}`, 113),
			conptyTestPad(`snippet-group|shuqi|01a281c72c2f.0029.16153a4a|0|{"o":50,"d":{"name":"shuqi","color":"#f97316","explicit":false}}`, 115),
			conptyTestPad(`snippet-group|local|01a281c72c2f.002c.16153a4a|0|{"o":51,"d":{"name":"local","color":"#3b82f6","explicit":false}}`, 123),
		},
		{
			conptyTestPad(`snippet-group|ES|01a281c72c2f.0027.16153a4a|0|{"o":49,"d":{"name":"ES","color":"#eab308","explicit":false}}`, 107),
			conptyTestPad(`snippet-group|docker|01a281c72c2f.0028.16153a4a|0|{"o":48,"d":{"name":"docker","color":"#22c55e","explicit":false}}`, 115),
			conptyTestPad(`snippet-group|shuqi|01a281c72c2f.0029.16153a4a|0|{"o":50,"d":{"name":"shuqi","color":"#f97316","explicit":false}}`, 113),
			conptyTestPad(`snippet-group|local|01a281c72c2f.002c.16153a4a|0|{"o":51,"d":{"name":"local","color":"#3b82f6","explicit":false}}`, 111),
			conptyTestPad(`snippet-group|cloud|01a281c72c2f.002c.16153a4a|0|{"o":53,"d":{"name":"cloud","color":"#a855f7","explicit":false}}`, 123),
			conptyTestPad(`snippet-group|last|01a281c72c2f.002c.16153a4a|0|{"o":53,"d":{"name":"last","color":"#a855f7","explicit":false}}`, 115),
		},
	}
	for i, output := range lines {
		write("sqlite> ")
		got := conptyTestReadLine()
		write(fmt.Sprintf("GOT%d:%q\r\n", i, got))
		for _, line := range output {
			write(line + "\r\n")
		}
	}
	write("sqlite> ")
	_ = conptyTestReadLine()
	write("COOKED-RESIZE-DONE\r\n")
}

func TestConPTYCookedInputStaysOnItsPromptAfterResize(t *testing.T) {
	conptyTree(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const cols, rows = 111, 15
	shell, wakes := startWindows(t, Config{
		Cols: cols, Rows: rows,
		Shell: executable,
		Args:  []string{"-test.run=^TestConPTYCookedResizeChild$"},
		Env:   []string{"MOTTY_TEST_COOKED_RESIZE_CHILD=1"},
	})
	screen := term.New(cols, rows, 200)
	screen.SetIsolatedScreenReflow(shell.IsolatedScreenReflow())
	screen.SetReply(func(reply []byte) { shell.Write(append([]byte(nil), reply...)) })

	var raw []byte
	pump := func() {
		if chunk := shell.Drain(nil); len(chunk) > 0 {
			raw = append(raw, chunk...)
			screen.Write(chunk)
		}
	}
	wait := func(done func() bool, what string) {
		t.Helper()
		deadline := time.After(15 * time.Second)
		for {
			pump()
			if done() {
				return
			}
			select {
			case <-wakes:
			case <-time.After(50 * time.Millisecond):
			case <-deadline:
				t.Fatalf("timed out waiting for %s; screen:\n%s", what, screen.Text())
			}
		}
	}
	waitOutput := func(mark int, text string) {
		t.Helper()
		wait(func() bool { return strings.Contains(string(raw[mark:]), text) }, fmt.Sprintf("output %q", text))
	}
	promptRow := func() string {
		for y := rows - 1; y >= 0; y-- {
			if row := screen.RowText(y); strings.HasPrefix(row, "sqlite> ") {
				return strings.TrimRight(row, " ")
			}
		}
		return ""
	}

	wait(func() bool { return strings.Count(string(raw), "sqlite> ") >= 1 }, "the first prompt")
	shell.Write([]byte("select * from records where kind ='snippet' limit 1 ;\r"))
	wait(func() bool { return strings.Count(string(raw), "sqlite> ") >= 2 }, "the second prompt")
	shell.Write([]byte("select * from records where kind ='snippet-group' limit 1 ;\r"))
	wait(func() bool { return strings.Count(string(raw), "sqlite> ") >= 3 }, "the third prompt")

	shell.Write([]byte("select * from reco"))
	wait(func() bool { return strings.Contains(promptRow(), "select * from reco") }, "typed input at the prompt")

	mark := len(raw)
	isolated := shell.IsolatedScreenReflow()
	if !isolated {
		t.Fatal("a cooked console prompt did not report isolated screen reflow")
	}
	screen.SetIsolatedScreenReflow(isolated)
	screen.Resize(120, rows)
	shell.Resize(termsize.Size{Cols: 120, Rows: rows})
	waitOutput(mark, "select * from reco")
	// Let the redisplay that follows the resize finish before typing again.
	time.Sleep(100 * time.Millisecond)
	pump()

	shell.Write([]byte("rds"))
	wait(func() bool { return strings.Contains(promptRow(), "select * from records") }, "appended input at the prompt")
	if got := promptRow(); got != "sqlite> select * from records" {
		t.Fatalf("prompt row after resize = %q, want %q\nscreen:\n%s", got, "sqlite> select * from records", screen.Text())
	}

	mark = len(raw)
	shell.Write([]byte("\x1b[A"))
	waitOutput(mark, "select * from records where kind ='snippet-group' limit 1 ;")
	wait(func() bool {
		return promptRow() == "sqlite> select * from records where kind ='snippet-group' limit 1 ;"
	}, "recalled history at the prompt")
	shell.Write([]byte("\r"))
}

func TestConPTYCmdPromptInputStaysOnPromptAfterResize(t *testing.T) {
	conptyTree(t)
	const cols, rows = 111, 15
	shell, wakes := startWindows(t, Config{Cols: cols, Rows: rows, DirectoryToken: "token"})
	screen := term.New(cols, rows, 200)
	screen.SetPromptToken("token")
	screen.SetIsolatedScreenReflow(shell.IsolatedScreenReflow())
	screen.SetReply(func(reply []byte) { shell.Write(append([]byte(nil), reply...)) })
	var raw []byte
	pump := func() {
		if chunk := shell.Drain(nil); len(chunk) > 0 {
			raw = append(raw, chunk...)
			screen.Write(chunk)
		}
	}
	wait := func(done func() bool, what string) {
		t.Helper()
		deadline := time.After(15 * time.Second)
		for {
			pump()
			if done() {
				return
			}
			select {
			case <-wakes:
			case <-time.After(50 * time.Millisecond):
			case <-deadline:
				t.Fatalf("timed out waiting for %s; screen:\n%s", what, screen.Text())
			}
		}
	}
	wait(func() bool { return strings.Count(string(raw), "133;B") >= 1 }, "the first cmd prompt")
	long := strings.Repeat("x", 115)
	shell.Write([]byte("for /L %i in (1,1,30) do @echo " + long + "\r"))
	wait(func() bool { return strings.Count(string(raw), "133;B") >= 2 }, "the output")
	shell.Write([]byte("echo abc"))
	wait(func() bool { return strings.Contains(screen.Text(), "echo abc") }, "typed cmd input")
	mark := len(raw)
	isolated := shell.IsolatedScreenReflow()
	if !isolated {
		t.Fatal("a cooked console prompt did not report isolated screen reflow")
	}
	screen.SetIsolatedScreenReflow(isolated)
	screen.Resize(120, rows)
	shell.Resize(termsize.Size{Cols: 120, Rows: rows})
	wait(func() bool { return len(raw) > mark && strings.Contains(string(raw[mark:]), "echo abc") }, "resized cmd redisplay")
	time.Sleep(100 * time.Millisecond)
	pump()
	shell.Write([]byte("def"))
	wait(func() bool { return strings.Contains(screen.Text(), "echo abcdef") }, "appended cmd input")
	found := false
	for y := 0; y < rows; y++ {
		if strings.HasSuffix(strings.TrimSpace(screen.RowText(y)), ">echo abcdef") {
			found = true
		}
	}
	if !found {
		t.Fatalf("prompt and input are not on one row; screen:\n%s", screen.Text())
	}
	shell.Write([]byte("\r"))
}

// PSReadLine reads console input in raw mode and redraws its own prompt after
// a resize. That console is not in cooked line-input mode, so the terminal
// reflows normally and the redraw stays on the prompt row instead of leaving a
// copy where isolated screen reflow would have moved it.
func TestConPTYPowerShellPromptInputStaysOnPromptAfterResize(t *testing.T) {
	conptyTree(t)
	const cols, rows = 111, 15
	shell, wakes := startWindows(t, Config{Cols: cols, Rows: rows, Shell: "powershell.exe", DirectoryToken: "token"})
	screen := term.New(cols, rows, 200)
	screen.SetPromptToken("token")
	screen.SetReply(func(reply []byte) { shell.Write(append([]byte(nil), reply...)) })
	var raw []byte
	pump := func() {
		if chunk := shell.Drain(nil); len(chunk) > 0 {
			raw = append(raw, chunk...)
			screen.Write(chunk)
		}
	}
	wait := func(done func() bool, what string) {
		t.Helper()
		deadline := time.After(20 * time.Second)
		for {
			pump()
			if done() {
				return
			}
			select {
			case <-wakes:
			case <-time.After(50 * time.Millisecond):
			case <-deadline:
				t.Fatalf("timed out waiting for %s; screen:\n%s", what, screen.Text())
			}
		}
	}
	wait(func() bool { return strings.Count(string(raw), "133;B") >= 1 }, "the first PowerShell prompt")
	shell.Write([]byte("1..30 | ForEach-Object { 'x' * 115 }\r"))
	wait(func() bool { return strings.Count(string(raw), "133;B") >= 2 }, "the output")
	shell.Write([]byte("echo abc"))
	wait(func() bool { return strings.Contains(screen.Text(), "echo abc") }, "typed PowerShell input")
	if shell.IsolatedScreenReflow() {
		t.Fatal("a raw-input PowerShell prompt reported cooked console input")
	}
	screen.SetIsolatedScreenReflow(shell.IsolatedScreenReflow())
	screen.Resize(120, rows)
	shell.Resize(termsize.Size{Cols: 120, Rows: rows})
	time.Sleep(150 * time.Millisecond)
	pump()
	shell.Write([]byte("def"))
	wait(func() bool {
		for y := 0; y < rows; y++ {
			row := strings.TrimSpace(screen.RowText(y))
			if strings.HasPrefix(row, "PS ") && strings.HasSuffix(row, "echo abcdef") {
				return true
			}
		}
		return false
	}, "PowerShell input after resize at its prompt")
	shell.Write([]byte("\r"))
}
