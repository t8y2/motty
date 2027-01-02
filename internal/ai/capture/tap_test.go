package capture

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	"motty/internal/shellkind"
)

const testNonce = "abc123"

func marker(code int) string { return fmt.Sprintf("GOPAI_%s%d", testNonce, code) }

type run struct {
	display string
	res     Result
}

func feedChunks(stream []byte, sizes func(i int) int, max int) run {
	t := NewTap(testNonce, max)
	var disp []byte
	for i := 0; len(stream) > 0; i++ {
		n := min(max1(sizes(i)), len(stream))
		d, _ := t.Feed(stream[:n])
		disp = append(disp, d...)
		stream = stream[n:]
	}
	disp = append(disp, t.Abort()...)
	return run{string(disp), t.Result()}
}

func max1(n int) int {
	if n < 1 {
		return 1
	}
	return n
}

func TestTapBasic(t *testing.T) {
	tests := []struct {
		name, in, display, output string
		code                      int
		done                      bool
	}{
		{"lf", "hi\n\n" + marker(0) + "\nPROMPT$ ", "hi\nPROMPT$ ", "hi", 0, true},
		{"crlf", "hi\r\n\r\n" + marker(7) + "\r\nPROMPT$ ", "hi\r\nPROMPT$ ", "hi", 7, true},
		{"no trailing newline in output", "hi\n" + marker(1) + "\n", "hi", "hi", 1, true},
		{"code 255", "x\n" + marker(255) + "\n", "x", "x", 255, true},
		{"code 1000", "\n" + marker(1000) + "\n", "", "", 1000, true},
		{"empty output", "\n" + marker(0) + "\n", "", "", 0, true},
		{"fake wrong nonce", "a\nGOPAI_zzz0\nb", "a\nGOPAI_zzz0\nb", "a\nGOPAI_zzz0\nb", -1, false},
		{"marker without leading newline", "aGOPAI_" + testNonce + "0\n", "aGOPAI_" + testNonce + "0\n", "aGOPAI_" + testNonce + "0", -1, false},
		{"no digits", "\nGOPAI_" + testNonce + "x\n", "\nGOPAI_" + testNonce + "x\n", "\nGOPAI_" + testNonce + "x", -1, false},
		{"echo pieces do not complete", "printf '\\n%s%s%d\\n' GOPAI_ " + testNonce + " $?\r\n", "printf '\\n%s%s%d\\n' GOPAI_ " + testNonce + " $?\r\n", "printf '\\n%s%s%d\\n' GOPAI_ " + testNonce + " $?", -1, false},
		{"incomplete marker", "a\n" + marker(3), "a\n" + marker(3), "a\n" + marker(3), -1, false},
		{"ansi", "\x1b[31mred\x1b[0m \x1b]0;title\x07ok\x1b]8;;http://x\x1b\\!\n" + "\n" + marker(0) + "\n", "\x1b[31mred\x1b[0m \x1b]0;title\x07ok\x1b]8;;http://x\x1b\\!\n", "red ok!", 0, true},
		{"cr overwrite", "10%\r50%\r100%\ndone\n\n" + marker(0) + "\n", "10%\r50%\r100%\ndone\n", "100%\ndone", 0, true},
		{"backspace", "abc\b\bXY\n\n" + marker(0) + "\n", "abc\b\bXY\n", "aXY", 0, true},
		{"erase with backspace", "ab\b \b\n\n" + marker(0) + "\n", "ab\b \b\n", "a", 0, true},
		{"EL", "hello\r\x1b[Kbye\n\n" + marker(0) + "\n", "hello\r\x1b[Kbye\n", "bye", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tp := NewTap(testNonce, 1000)
			d, done := tp.Feed([]byte(tc.in))
			disp := string(d) + string(tp.Abort())
			if tc.done {
				disp = string(d)
			}
			if disp != tc.display || done != tc.done {
				t.Errorf("display=%q done=%v; want %q %v", disp, done, tc.display, tc.done)
			}
			r := tp.Result()
			if r.Output != tc.output || r.ExitCode != tc.code || r.Done != tc.done {
				t.Errorf("result=%+v; want output %q code %d done %v", r, tc.output, tc.code, tc.done)
			}
		})
	}
}

func TestChunkingInvariant(t *testing.T) {
	streams := []string{
		"echoed line\r\nhi\r\nthere\r\n\r\n" + marker(5) + "\r\n$ ",
		"a\n\r\nGOPAI_" + testNonce + "\nGOPAI_x\n\n" + marker(0) + "\n" + "\n" + marker(9) + "\n",
		"\x1b[1;32mhi\x1b[m\r\n\r\n" + marker(0) + "\r\n\x1b]0;t\x1b\\",
		"x\r\n\r\nGOPAI_" + testNonce + "12\n",
		strings.Repeat("line\r\n", 50) + "\r\n" + marker(2) + "\r\n",
	}
	for si, s := range streams {
		whole := feedChunks([]byte(s), func(int) int { return len(s) }, 200)
		for _, size := range []int{1, 2, 3, 5, 7, 13} {
			got := feedChunks([]byte(s), func(int) int { return size }, 200)
			if got != whole {
				t.Errorf("stream %d size %d: %+v != %+v", si, size, got, whole)
			}
		}
	}
}

func TestMarkerSplitEverywhere(t *testing.T) {
	s := []byte("out\r\n\r\n" + marker(42) + "\r\nrest")
	for i := 0; i <= len(s); i++ {
		tp := NewTap(testNonce, 100)
		d1, _ := tp.Feed(s[:i])
		d1 = append([]byte(nil), d1...)
		d2, done := tp.Feed(s[i:])
		if string(d1)+string(d2) != "out\r\nrest" || !done {
			t.Fatalf("split %d: %q %v", i, string(d1)+string(d2), done)
		}
		if r := tp.Result(); r.ExitCode != 42 || r.Output != "out" {
			t.Fatalf("split %d: %+v", i, r)
		}
	}
}

func TestMarkerOnRedrawnRow(t *testing.T) {
	// A terminal relay can draw the marker row with a cursor move instead
	// of sending the wrapper's newline. Keep the move and the prompt redraw.
	for _, tc := range []struct{ before, after string }{
		{"hello\x1b[7;1H", "\r\n"},
		{"hello   \x1b[7;1H\x1b[0m\x1b[2K", "   \x1b[8;1H"},
		{"hello\r\n\x1b[K\x1b[1;1H\x1b[2S\x1b[22d", "\x1b[K\r\n"},
		{"hello\r\n\x1b[K\x1b[2S\x1b[A", "\x1b[K\r\n"},
		{"hello\x1b[7;1H\x1b[2S\x1b[22d", "\r\n"},
		{"hello\x1b[7;1H\x1b[A", "\r\n"},
		{"hello\x1b[1G\x1b[B", "\r\n"},
		{"hello\x1b[7;9H\x1b[2K\x1b[8D\x1b[A", "\r\n"},
		{"hello\x1b[7;9H\x1b[E\x1b[A", "\r\n"},
		{"hello\x1b[7;9H\x1b[F\x1b[B", "\r\n"},
		{"hello\x1b[7;9H\x1b[Z\x1b[A", "\r\n"},
		{"hello\x1b[7;9H\x1bE\x1b[A", "\r\n"},
		{"hello\x1b[7;1H\x1b7\x1b[8;9H\x1b8\x1b[A", "\r\n"},
		{"hello\x1b[1;7r\x1b[8;1H\x1bM\x1b[B", "\r\n"},
	} {
		stream := []byte(tc.before + marker(42) + tc.after + "$ ")
		want := tc.before + strings.TrimPrefix(tc.after, "\r\n") + "$ "
		for size := 1; size <= len(stream); size++ {
			got := feedChunks(stream, func(int) int { return size }, 100)
			if !got.res.Done || got.res.ExitCode != 42 || got.res.Output != "hello" || got.display != want {
				t.Fatalf("before %q, chunk %d: display=%q result=%+v", tc.before, size, got.display, got.res)
			}
		}
	}
}

func TestRedrawReplacesOnlyTheCurrentRow(t *testing.T) {
	for _, tc := range []struct{ before, want string }{
		{"loading 10%\x1b[1;1H\x1b[2Kloading 20%", "loading 20%"},
		{"\x1b[6;1Hone   \x1b[7;1H\x1b[2Kold\x1b[7;1H\x1b[0m\x1b[2Knew", "one\nnew"},
		{"\x1b[6;1Hone\x1b[7;1H\x1b[A\x1b[2Ktwo", "two"},
		{"\x1b[3;1Hlower\x1b[2;1H\x1b[2Kupper", "lower\nupper"},
		{"\x1b[2;1Hout1\x1b[3;1H\x1b[2Kout2\x1b[2;1H\x1b[2Kstatus", "out1\nout2\nstatus"},
		// A relay can change just an earlier row in the next frame.
		{"\x1b[2;1Hout1\x1b[3;1H\x1b[2Kout2\x1b[1;22r\x1b[24;1H\x1b[2Kfooter" +
			"\x1b[r\x1b[2;1H\x1b[0m\x1b[2Kstatus", "out1\nout2\nstatus"},
		{"\x1b[4;1Hone\x1b[24;1H\x1b[2Kfooter\x1b[5;1H\x1b[2Ktwo", "one\ntwo"},
		{"\x1b[1;22r\x1b[22;1Hone\r\ntwo", "one\ntwo"},
	} {
		stream := []byte(tc.before + "\r\n" + marker(0) + "\r\n")
		for size := 1; size <= len(stream); size++ {
			got := feedChunks(stream, func(int) int { return size }, 100)
			if !got.res.Done || got.res.Output != tc.want || got.display != tc.before {
				t.Fatalf("before %q, chunk %d: display=%q result=%+v", tc.before, size, got.display, got.res)
			}
		}
	}
}

func TestRedrawReturnsFromProgressRow(t *testing.T) {
	// APT reserves the last row, updates it around a saved cursor and
	// resumes normal output before it removes the scroll margin.
	for _, move := range []string{
		"\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 72%] \x1b[49m\x1b8",
		"\x1b7\x1b[0;23r\x1b8\x1b[1A\x1b7\x1b[24;0fprogress\x1b8",
		"\x1b[s\x1b[1;23r\x1b[24;1Hprogress\x1b[u",
		"\x1b[?1048h\x1b[1;23r\x1b[24;1Hprogress\x1b[?1048l",
		"\x1b[1;23r\x1b[24;1Hprogress\x1bc",
		"\x1b[1;23r\x1b[24;1Hprogress\x1b[!p",
		"\x1b[?1049h\x1b[1;23r\x1b[24;1Hprogress\x1b[?1049l",
	} {
		before := "begin\r\n" + move + "unpacking\r\nsetting up"
		stream := []byte(before + "\r\n" + marker(0) + "\r\n")
		for size := 1; size <= len(stream); size++ {
			got := feedChunks(stream, func(int) int { return size }, 100)
			if !got.res.Done || got.res.Output != "begin\nunpacking\nsetting up" || got.display != before {
				t.Fatalf("move %q, chunk %d: display=%q result=%+v", move, size, got.display, got.res)
			}
		}
	}
}

func TestRestoredOutputAndExplicitFooter(t *testing.T) {
	// A transcript may have scrolled before the first margin was set.
	// Saving an explicitly addressed footer row is different.
	lines := strings.Repeat("out\r\n", 24)
	plain := strings.Repeat("out\n", 24)
	for _, cursor := range []struct{ save, restore string }{
		{"\x1b7", "\x1b8"},
		{"\x1b[s", "\x1b[u"},
	} {
		bar := cursor.save + "\x1b[1;7r\x1b[8;1fprogress" + cursor.restore
		for _, tc := range []struct{ prefix, resumed, want string }{
			{lines + "un", "packing\r\n" + bar + "setting up", plain + "unpacking\nsetting up"},
			{lines + "old", "\r\x1b[2Knew", plain + "new"},
			{"begin\r\n\x1b[8;1H", "hidden\x1b[7;1Hvisible", "begin\nvisible"},
			{"begin\r\n\x1b[8;1f", "hidden\x1b[7;1Hvisible", "begin\nvisible"},
			{"begin\r\n\x1b[8d", "hidden\x1b[7;1Hvisible", "begin\nvisible"},
			{"begin\r\n\x1b[6B", "hidden\x1b[7;1Hvisible", "begin\nvisible"},
			{"begin\r\n\x1b[1;7r\x1b[8;1H", "hidden\x1b[7;1Hvisible", "begin\nvisible"},
			{"\x1b[1;8r" + lines, "hidden\x1b[7;1Hvisible", plain + "visible"},
		} {
			before := tc.prefix + bar + tc.resumed + "\x1b[8;1H" + marker(0) + "\x1b[7;1H"
			stream := []byte(before + "\r\n" + marker(42) + "\r\n$ ")
			for size := 1; size <= len(stream); size++ {
				got := feedChunks(stream, func(int) int { return size }, 4096)
				if !got.res.Done || got.res.ExitCode != 42 || got.res.Output != tc.want || got.display != before+"$ " {
					t.Fatalf("before %q, chunk %d: display=%q result=%+v, want %q", before, size, got.display, got.res, tc.want)
				}
			}
		}
	}
}

func TestFooterEditsPreservePendingText(t *testing.T) {
	for _, cursor := range []struct{ save, restore string }{
		{"\x1b7", "\x1b8"},
		{"\x1b[s", "\x1b[u"},
	} {
		for _, footer := range []string{"\rprogress", "progress\b!"} {
			bar := cursor.save + "\x1b[1;7r\x1b[8;1f" + footer + cursor.restore
			// Editing the footer must not move the write position in "un".
			// The same controls in the command output still overwrite text.
			before := "begin\r\nun" + bar + "packing\r\nold\rnew\r\nab\bX"
			stream := []byte(before + "\r\n" + marker(42) + "\r\n")
			for size := 1; size <= len(stream); size++ {
				got := feedChunks(stream, func(int) int { return size }, 100)
				if !got.res.Done || got.res.ExitCode != 42 || got.res.Output != "begin\nunpacking\nnew\naX" || got.display != before {
					t.Errorf("bar %q, chunk %d: display=%q result=%+v", bar, size, got.display, got.res)
					break
				}
			}
		}
	}
}

func TestRedrawColumnUsesDisplayCells(t *testing.T) {
	for _, tc := range []struct {
		text string
		back int
		done bool
	}{
		{"中文", 4, true},
		{"中文", 3, false},
		{"e\u0301", 1, true},
		{"\t", 1, false},
	} {
		before := fmt.Sprintf("\x1b[7;1H%s\x1b[%dD\x1b[A", tc.text, tc.back)
		stream := []byte(before + marker(42) + "\r\n")
		for size := 1; size <= len(stream); size++ {
			got := feedChunks(stream, func(int) int { return size }, 100)
			want := string(stream)
			if tc.done {
				want = before
			}
			if got.res.Done != tc.done || got.display != want || tc.done && (got.res.ExitCode != 42 || got.res.Output != tc.text) {
				t.Fatalf("before %q, chunk %d: display=%q result=%+v", before, size, got.display, got.res)
			}
		}
	}
}

func TestVerticalMoveKeepsNonFirstColumn(t *testing.T) {
	for _, move := range []string{
		"\x1b[8;9H\x1b[A",
		"\x1b[8;9H\x1b[2K\x1b[22d",
		"\x1b[9G\x1b[B",
		"\x1b[5;1H\x1b[3C\x1b[A",
		"out\x1b[7;1H\x1b[2a\x1b[A",
		"out\x1b[7;1H\x1b[I\x1b[A",
		"out\x1b[7;10H\x1b[Z\x1b[A",
		"out\x1b[7;1H\x1b[3b\x1b[A",
		"中\x1b[7;1H\x1b[b\x1b[D\x1b[A",
		"\x1b[7;9H\x1b7\x1b[2;1H\x1b8\x1b[A",
		"\x1b[7;9H\x1b[s\x1b[2;1H\x1b[u\x1b[A",
		"\x1b[7;9H\x1b[?1049h\x1b[2;1H\x1b7\x1b[?1049l\x1b[A",
	} {
		before := move + marker(0) + "\r\n\x1b[9;1H"
		stream := []byte(before + marker(42) + "\r\n")
		for size := 1; size <= len(stream); size++ {
			got := feedChunks(stream, func(int) int { return size }, 100)
			if !got.res.Done || got.res.ExitCode != 42 || got.display != before {
				t.Fatalf("move %q, chunk %d: display=%q result=%+v", move, size, got.display, got.res)
			}
		}
	}
}

func TestRedrawIgnoresEchoStaleAndInlineMarkers(t *testing.T) {
	stream := "\x1b[7;1H" + string(Wrap("echo hello", testNonce)) +
		"\x1b[1;7r\x1b[8;1H\x1bD\x1b[A" + marker(0) + "\r\n" +
		"\x1b[7;1H\x1b[e\x1b[B" + marker(0) + "\r\n\x1b[r" +
		"out\r" + marker(0) + "\r\nx\b" + marker(0) + "\r\n" +
		"out\x1b[1G" + marker(0) + "\r\nout\x1b[3D" + marker(0) + "\r\n" +
		"\x1b[8;1HGOPAI_old0\r\n\x1b[31m" + marker(0) + "\r\n" +
		"\x1b[8;9H" + marker(0) + "\r\n"
	got := feedChunks([]byte(stream), func(int) int { return 1 }, 1000)
	if got.res.Done || got.display != stream {
		t.Fatalf("display=%q result=%+v", got.display, got.res)
	}
}

func TestHoldIsMinimal(t *testing.T) {
	tp := NewTap(testNonce, 100)
	d, _ := tp.Feed([]byte("abc\r\nGOPAI_ab"))
	if string(d) != "abc" {
		t.Fatalf("got %q", d)
	}
	d, _ = tp.Feed([]byte("X"))
	if string(d) != "\r\nGOPAI_abX" {
		t.Fatalf("got %q", d)
	}
}

func TestPassThroughAfterDone(t *testing.T) {
	tp := NewTap(testNonce, 100)
	_, done := tp.Feed([]byte("\n" + marker(0) + "\n"))
	if !done {
		t.Fatal("not done")
	}
	d, done := tp.Feed([]byte("\n" + marker(1) + "\nprompt"))
	if !done || string(d) != "\n"+marker(1)+"\nprompt" {
		t.Fatalf("got %q %v", d, done)
	}
	if tp.Result().ExitCode != 0 || tp.Result().Output != "" {
		t.Fatalf("%+v", tp.Result())
	}
}

func TestAbort(t *testing.T) {
	tp := NewTap(testNonce, 100)
	d, _ := tp.Feed([]byte("partial\r\nGOPAI_ab"))
	held := tp.Abort()
	if string(d)+string(held) != "partial\r\nGOPAI_ab" {
		t.Fatalf("%q %q", d, held)
	}
	d, done := tp.Feed([]byte("more"))
	if done || string(d) != "more" {
		t.Fatal("pass through after abort")
	}
	if r := tp.Result(); r.Done || r.ExitCode != -1 || !strings.HasPrefix(r.Output, "partial") {
		t.Fatalf("%+v", r)
	}
}

func TestEchoDropped(t *testing.T) {
	sent := Wrap("echo hi\necho there", testNonce)
	echo := strings.ReplaceAll(string(sent), "\n", "\r\n")
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.Feed([]byte(echo + "hi\r\nthere\r\n\r\n" + marker(0) + "\r\n"))
	if r := tp.Result(); r.Output != "hi\nthere" || r.ExitCode != 0 {
		t.Fatalf("%+v", r)
	}
	// No echo (stty -echo): nothing matches, nothing is dropped.
	tp = NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.Feed([]byte("hi\r\n\r\n" + marker(0) + "\r\n"))
	if r := tp.Result(); r.Output != "hi" {
		t.Fatalf("%+v", r)
	}
}

func TestDisplayShowsTheLogicalCommandInsteadOfTheWrapper(t *testing.T) {
	sent := Wrap("echo hi", testNonce)
	echo := strings.ReplaceAll(string(sent), "\n", "\r\n")
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("echo hi")
	display, done := tp.Feed([]byte(echo + "hi\r\n\r\n" + marker(0) + "\r\nPROMPT$ "))
	if !done || string(display) != "echo hi\r\nhi\r\nPROMPT$ " {
		t.Fatalf("display = %q, done %v", display, done)
	}
	if r := tp.Result(); r.Output != "hi" || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
}

func TestDisplayReplacesAContinuationPromptEcho(t *testing.T) {
	sent := Wrap("echo hi\necho there", testNonce)
	echo := strings.ReplaceAll(string(sent), "\n", "\r\n")
	echo = strings.Replace(echo, "}; printf", "> }; printf", 1)
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("echo hi\necho there")
	display, done := tp.Feed([]byte(echo + "hi\r\nthere\r\n\r\n" + marker(0) + "\r\n"))
	if !done || string(display) != "echo hi\r\necho there\r\nhi\r\nthere\r\n" {
		t.Fatalf("display = %q, done %v", display, done)
	}
}

// zshEcho replays how zsh's line editor echoes a freshly typed wrapper, as
// captured from a real zsh 5.9 pty: it toggles bracketed paste, redraws the
// first brace with a backspace, and prefixes the continuation line with the
// secondary prompt and cursor/colour reset sequences. Each typed line ends with
// a carriage-return pair before the line feed.
func zshEcho(sent []byte) string {
	lines := splitEcho(sent)
	var b strings.Builder
	for i, line := range lines {
		if i == 0 {
			b.WriteString("{\b")
		} else {
			b.WriteString("\r\x1b[0m\x1b[27m\x1b[24m\x1b[Jcursh> \x1b[K\x1b[?2004h")
			if i == len(lines)-1 {
				b.WriteString("}\b")
			}
		}
		b.WriteString(string(line))
		b.WriteString("\x1b[?2004l\r\r\n")
	}
	return b.String()
}

// A real zsh echo carries ANSI prompt redraws, bracketed-paste toggles and
// backspace overwrites. The display filter must see through them and replace the
// whole wrapper with the logical command instead of dumping the raw echo.
func TestDisplayReplacesAZshRedrawnEcho(t *testing.T) {
	sent := Wrap("df -h", testNonce)
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("df -h")
	display, done := tp.Feed([]byte(zshEcho(sent) + "out\r\n\r\n" + marker(0) + "\r\nPROMPT% "))
	if !done || string(display) != "df -h\r\nout\r\nPROMPT% " {
		t.Fatalf("display = %q, done %v", display, done)
	}
	for _, leak := range []string{"GOPAI_", "printf", "};", "cursh>", "\x1b["} {
		if strings.Contains(string(display), leak) {
			t.Fatalf("wrapper leaked %q: %q", leak, display)
		}
	}
	if r := tp.Result(); r.Output != "out" || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
}

// Zsh 5.9 advances past the right margin with a space, CR and EL. The
// first character of the next row can then be overwritten by a redraw.
// At 86 columns with a four-column prompt the last row in #4474 was
// just three characters, too short to identify the command on its own.
func TestZshSoftWrappedEcho(t *testing.T) {
	const command = " unlink /tmp/motty-check.aBcDef0123/sample.txt && rmdir /tmp/motty-check.aBcDef0123"
	const wrap = " \r\x1b[K"
	sent := Wrap(command, testNonce)
	echo := zshEcho(sent)
	end := strings.Index(echo, "\x1b[?2004l")
	for _, tc := range []struct{ name, raw string }{
		{"short redraw", echo[:end-3] + wrap + "1\r" + echo[end-3:]},
		{"one character", echo[:end-1] + wrap + echo[end-1:]},
		{"right margin", echo[:end] + wrap + "\x1b[K" + echo[end:]},
		{"multiple rows", strings.Replace(echo[:end-3], "/sample", "/s"+wrap+"a\rample", 1) + wrap + "1\r" + echo[end-3:]},
		{"status line", strings.Replace(echo, " $?", " "+wrap+"$\r$?", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := []byte(tc.raw + "out\r\n\r\n" + marker(7) + "\r\nPROMPT% ")
			for _, size := range []int{1, 13, len(stream)} {
				tap := NewTap(testNonce, 1000)
				tap.SetEcho(sent)
				tap.SetDisplay(command)
				tap.Retain(1024)
				var shown []byte
				for pending := stream; len(pending) > 0; {
					n := min(size, len(pending))
					d, _ := tap.Feed(pending[:n])
					shown = append(shown, d...)
					pending = pending[n:]
				}
				if string(shown) != command+"\r\nout\r\nPROMPT% " {
					t.Fatalf("chunk %d: display %q", size, shown)
				}
				if r := tap.Result(); !r.Done || r.ExitCode != 7 || r.Output != "out" || r.Retained != "out" {
					t.Fatalf("chunk %d: %+v", size, r)
				}
			}
		})
	}
}

func TestZshSoftWrapWithDifferentTextPassesThrough(t *testing.T) {
	const command = "echo hello123"
	sent := Wrap(command, testNonce)
	raw := strings.Replace(zshEcho(sent), "hello123", "other \r\x1b[K1\r123", 1)
	tap := NewTap(testNonce, 1000)
	tap.SetEcho(sent)
	tap.SetDisplay(command)
	d, done := tap.Feed([]byte(raw + "other123\r\n\r\n" + marker(0) + "\r\n"))
	if !done || string(d) != raw+"other123\r\n" {
		t.Fatalf("display = %q, done %v", d, done)
	}
}

// On a narrow terminal zsh scrolls a long echoed line horizontally and redraws
// only its tail. The visible tail is still the end of the wrapper line, so the
// display filter replaces it rather than falling back to the raw echo.
func TestDisplayReplacesAHorizontallyScrolledEcho(t *testing.T) {
	sent := Wrap("df -h", testNonce)
	tail := "GOPAI_ " + testNonce + " $?"
	scrolled := "{\b{ df -h" + "\x1b[?2004l\r\r\n" +
		"\r\x1b[0m\x1b[27m\x1b[24m\x1b[Jcursh> \x1b[K\x1b[?2004h}\b}; printf '\\n%s%s%d\\n' " +
		"\r\x1b[K" + tail + "\x1b[?2004l\r\r\n"
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("df -h")
	display, done := tp.Feed([]byte(scrolled + "out\r\n\r\n" + marker(0) + "\r\nPROMPT% "))
	if !done || string(display) != "df -h\r\nout\r\nPROMPT% " {
		t.Fatalf("display = %q, done %v", display, done)
	}
}

func TestScrolledEchoBeforeRedrawnOutput(t *testing.T) {
	// The line editor skips an existing space, leaving "<abc123 $?" on
	// screen. A relay then clears the *next* row to draw the output.
	const tail = "<abc123 \r<abc123\x1b[C$?"
	const move = "\x1b[4;1H"
	const clear = "\x1b[2K"
	for _, tc := range []struct{ before, want string }{
		{tail + move + clear + "hello", "hello"},
		{tail + move + "\x1b[0m" + clear + "old" + move + clear + "新", "新"},
		{"first" + move + clear + "second", "first\nsecond"},
	} {
		stream := []byte("{ echo hello\r\n" + tc.before + "\r\n\r\n" + marker(42) + "\r\n")
		for cut := 0; cut <= len(stream); cut++ {
			tp := NewTap(testNonce, 1024)
			tp.SetEcho(Wrap("echo hello", testNonce))
			tp.Feed(stream[:cut])
			tp.Feed(stream[cut:])
			if r := tp.Result(); !r.Done || r.ExitCode != 42 || r.Output != tc.want {
				t.Fatalf("before %q, split %d: %+v, want %q", tc.before, cut, r, tc.want)
			}
		}
	}
}

// On a narrow terminal zsh's single-line editor keeps each wrapper line on one
// row and scrolls it sideways, redrawing only the visible window behind a '<'
// marker. Both wrapper lines can be wider than the terminal. The display filter
// must still replace the whole echo with the logical command: what the user
// sees must not be a scrolled tail.
func TestDisplayReplacesANarrowTerminalsScrolledWrapper(t *testing.T) {
	const command = "echo one two three four five six seven eight nine ten eleven twelve"
	sent := Wrap(command, testNonce)
	// Captured from a real zsh 5.9 pty at 40 columns with SINGLE_LINE_ZLE.
	scrolled := "{ echo one two three four \r<e two three four f\x1b[Kive six seven eight" +
		"\x1b[35Dsix\x1b[1Csev\x1b[1Cn\x1b[1Ceight \x1b[Knine ten eleven twe" +
		"\x1b[37Dne ten \x1b[1Cl\x1b[1Cven twel\x1b[Kve\x1b[?2004l\r\r\n" +
		"\r\x1b[Jcursh> \x1b[?2004h}; printf '\\n%s%s%d\\n' GOPAI_ a\r<s%s%d\\n'" +
		"\x1b[1CGOPAI_\x1b[1Cab\x1b[Kc123 $?\x1b[?2004l\r\r\n"
	output := "one two three four five six seven eight nine ten eleven twelve\r\n"
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay(command)
	display, done := tp.Feed([]byte(scrolled + output + "\r\n" + marker(0) + "\r\nuser@nas:~$ "))
	want := command + "\r\n" + output + "user@nas:~$ "
	if !done || string(display) != want {
		t.Fatalf("display = %q, done %v; want %q", display, done, want)
	}
	for _, leak := range []string{"GOPAI_", "printf", "cursh>", "};", "\x1b[", "<e two"} {
		if strings.Contains(string(display), leak) {
			t.Fatalf("wrapper leaked %q: %q", leak, display)
		}
	}
	if r := tp.Result(); r.Output != strings.TrimSuffix(output, "\r\n") || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
}

// A shell that echoes nothing prints its first output line straight away. Even
// when that line is the tail of the wrapper line, it must not be taken for a
// scrolled echo and hidden behind the command.
func TestDisplayKeepsTheFirstOutputLineOfAnEchoingNothingShell(t *testing.T) {
	const command = "echo hello world"
	sent := Wrap(command, testNonce)
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay(command)
	display, done := tp.Feed([]byte("hello world\r\n\r\n" + marker(0) + "\r\nPROMPT$ "))
	if !done || string(display) != "hello world\r\nPROMPT$ " {
		t.Fatalf("display = %q, done %v", display, done)
	}
}

func TestDisplayFlushesHeldEchoOnAbort(t *testing.T) {
	sent := Wrap("echo hi", testNonce)
	echo := strings.ReplaceAll(string(sent), "\n", "\r\n")
	partial := echo[:len(echo)/2]
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("echo hi")
	if display, _ := tp.Feed([]byte(partial)); len(display) != 0 {
		t.Fatalf("displayed %q before the echo was complete", display)
	}
	if got := string(tp.Abort()); got != partial {
		t.Fatalf("abort display = %q, want the held echo %q", got, partial)
	}
}

func TestDisplayFallsBackToTheRawEchoWhenTheShellDiffers(t *testing.T) {
	sent := Wrap("echo hi", testNonce)
	echo := strings.ReplaceAll(string(sent), "\n", "\r\n")
	raw := strings.Replace(echo, "echo hi", "echo bye", 1)
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("echo hi")
	display, done := tp.Feed([]byte(raw + "bye\r\n\r\n" + marker(0) + "\r\n"))
	if !done || string(display) != raw+"bye\r\n" {
		t.Fatalf("display = %q, done %v; want raw echo", display, done)
	}
}

func TestDisplayIsChunkIndependent(t *testing.T) {
	sent := Wrap("echo hi\necho there", testNonce)
	stream := strings.ReplaceAll(string(sent), "\n", "\r\n") + "hi\r\nthere\r\n\r\n" + marker(0) + "\r\nPROMPT$ "
	whole := feedDisplay([]byte(stream), len(stream))
	for _, size := range []int{1, 2, 3, 5, 7, 13} {
		if got := feedDisplay([]byte(stream), size); got != whole {
			t.Errorf("size %d: display %q, want %q", size, got, whole)
		}
	}
}

func feedDisplay(stream []byte, size int) string {
	tp := NewTap(testNonce, 1000)
	sent := Wrap("echo hi\necho there", testNonce)
	tp.SetEcho(sent)
	tp.SetDisplay("echo hi\necho there")
	var display []byte
	for len(stream) > 0 {
		n := min(size, len(stream))
		d, _ := tp.Feed(stream[:n])
		display = append(display, d...)
		stream = stream[n:]
	}
	return string(display)
}

func TestTruncation(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&sb, "line %04d\n", i)
	}
	stream := sb.String() + "\n" + marker(0) + "\n"
	for _, size := range []int{len(stream), 1, 17} {
		r := feedChunks([]byte(stream), func(int) int { return size }, 200)
		if !r.res.Truncated || !r.res.Done {
			t.Fatalf("size %d: %+v", size, r.res)
		}
		if !strings.HasPrefix(r.res.Output, "line 0000\n") || !strings.HasSuffix(r.res.Output, "line 0999") ||
			!strings.Contains(r.res.Output, "bytes omitted ...]") {
			t.Fatalf("size %d: %q", size, r.res.Output)
		}
		if len(r.res.Output) > 200+40 {
			t.Fatalf("too long: %d", len(r.res.Output))
		}
		if !strings.Contains(r.res.Output, "[... 9800 bytes omitted ...]") {
			t.Fatalf("omitted count: %q", r.res.Output)
		}
	}
	short := feedChunks([]byte("small\n\n"+marker(0)+"\n"), func(int) int { return 3 }, 200)
	if short.res.Truncated || short.res.Output != "small" {
		t.Fatalf("%+v", short.res)
	}
}

func TestRetainedOutputSurvivesPreviewTruncationAndSplitInput(t *testing.T) {
	output := strings.Repeat("MCPLOG:中文日志\n", 10000)
	stream := []byte(output + "\n" + marker(7) + "\n")
	for _, size := range []int{len(stream), 1, 17, 4096} {
		tap := NewTap(testNonce, 64<<10)
		tap.Retain(4 << 20)
		for len(stream) > 0 {
			chunk := min(size, len(stream))
			tap.Feed(stream[:chunk])
			stream = stream[chunk:]
		}
		result := tap.Result()
		if !result.Truncated || result.RetainLost || result.Retained != strings.TrimSuffix(output, "\n") || result.ExitCode != 7 {
			t.Fatalf("size %d: preview=%d retained=%d lost=%t exit=%d", size, len(result.Output), len(result.Retained), result.RetainLost, result.ExitCode)
		}
		stream = []byte(output + "\n" + marker(7) + "\n")
	}
}

func TestRetentionBudgetDoesNotClaimLostOutputIsReadable(t *testing.T) {
	tap := NewTap(testNonce, 64)
	tap.Retain(100)
	tap.Feed([]byte(strings.Repeat("line\n", 100) + "\n" + marker(0) + "\n"))
	result := tap.Result()
	if !result.Truncated || !result.RetainLost || result.Retained != "" {
		t.Fatalf("unexpected retained output: %+v", result)
	}
}

func TestLongLineCanBePagedWithinTheRetentionBudget(t *testing.T) {
	line := strings.Repeat("中文日志", 12000)
	tap := NewTap(testNonce, 64<<10)
	tap.Retain(4 << 20)
	tap.Feed([]byte(line + "\n\n" + marker(0) + "\n"))
	result := tap.Result()
	if !result.Truncated || result.RetainLost || result.Retained != line {
		t.Fatalf("long line: lost=%t preview=%d retained=%d", result.RetainLost, len(result.Output), len(result.Retained))
	}
}

func TestWrappedShellEchoDoesNotEnterRetainedOutput(t *testing.T) {
	sent := Wrap("echo '"+strings.Repeat("x", 140)+"'", testNonce)
	lines := splitEcho(sent)
	stream := []byte("shell redraw fragment\r\n> " + string(lines[len(lines)-1]) + "\r\nMCPLOG:0001:中文日志\r\n\r\n" + marker(7) + "\r\n")
	for _, size := range []int{1, 11, len(stream)} {
		tap := NewTap(testNonce, 100)
		tap.Retain(1024)
		tap.SetEcho(sent)
		for pending := stream; len(pending) > 0; {
			chunk := min(size, len(pending))
			tap.Feed(pending[:chunk])
			pending = pending[chunk:]
		}
		result := tap.Result()
		if !result.Done || result.Retained != "MCPLOG:0001:中文日志" || result.Output != result.Retained || result.ExitCode != 7 {
			t.Fatalf("size %d: %+v", size, result)
		}
	}
}

func TestIncompleteEchoFallsBackToCapturedOutput(t *testing.T) {
	tap := NewTap(testNonce, 100)
	tap.SetEcho(Wrap("echo hi", testNonce))
	tap.Feed([]byte("real output\n"))
	tap.Abort()
	if result := tap.Result(); result.Output != "real output" {
		t.Fatalf("incomplete echo was lost: %+v", result)
	}
}

func BenchmarkRetainedTap(b *testing.B) {
	stream := []byte(strings.Repeat("MCPLOG:中文日志\n", 10000) + "\n" + marker(0) + "\n")
	b.ReportAllocs()
	b.SetBytes(int64(len(stream)))
	for range b.N {
		tap := NewTap(testNonce, 64<<10)
		tap.Retain(4 << 20)
		tap.Feed(stream)
		if !tap.Result().Done {
			b.Fatal("capture did not complete")
		}
	}
}

func TestLongLineBounded(t *testing.T) {
	tp := NewTap(testNonce, 100)
	tp.Feed(bytes.Repeat([]byte("x"), 1<<20))
	tp.Feed([]byte("\n\n" + marker(0) + "\n"))
	r := tp.Result()
	if !r.Truncated || len(r.Output) > 200 || !r.Done {
		t.Fatalf("%d %+v", len(r.Output), r.Truncated)
	}
}

func TestWrapShape(t *testing.T) {
	cases := []struct{ in, want string }{
		{"echo hi", "{ echo hi\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"echo hi # c\n\n", "{ echo hi # c\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"echo hi \\", "{ echo hi\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"echo hi \\\\", "{ echo hi \\\\\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"", "{ :\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"a\r\nb\rc\x15d\x03\x1b", "{ a\nb\ncd\n}; printf '\\n%s%s%d\\n' GOPAI_ n1 $?\n"},
		{"a", "{ a\n}; printf '\\n%s%s%d\\n' GOPAI_ n-1;x $?\n"},
	}
	for i, c := range cases {
		nonce := "n1"
		if i == len(cases)-1 {
			nonce = "n-1;x"
			c.want = "{ a\n}; printf '\\n%s%s%d\\n' GOPAI_ n1x $?\n"
		}
		if got := string(Wrap(c.in, nonce)); got != c.want {
			t.Errorf("%q: got %q want %q", c.in, got, c.want)
		}
	}
	w := Wrap("echo hi", testNonce)
	if bytes.Contains(w, []byte("GOPAI_"+testNonce)) {
		t.Fatal("wrapper contains contiguous marker")
	}
	for _, b := range w {
		if b < 0x20 && b != '\n' && b != '\t' {
			t.Fatalf("control byte %x", b)
		}
	}
}

func TestEchoOfWrapperNeverCompletes(t *testing.T) {
	w := Wrap("echo hi", testNonce)
	echo := strings.ReplaceAll(string(w), "\n", "\r\n")
	tp := NewTap(testNonce, 100)
	for i := 0; i < len(echo); i++ {
		if _, done := tp.Feed([]byte{echo[i]}); done {
			t.Fatal("completed by echo")
		}
	}
}

func FuzzTapChunking(f *testing.F) {
	f.Add([]byte("hi\r\n\r\n"+marker(0)+"\r\n"), uint8(3))
	f.Add([]byte("\x1b[31m\x1b]0;a\x07x\b\r\n\nGOPAI_abc1239\n"), uint8(1))
	f.Add([]byte("\r\nGOPAI_abc\r\nGOPAI_abc12\r"), uint8(2))
	f.Fuzz(func(t *testing.T, data []byte, size uint8) {
		whole := feedChunks(data, func(int) int { return len(data) + 1 }, 128)
		part := feedChunks(data, func(int) int { return int(size) }, 128)
		if whole != part {
			t.Fatalf("whole %+v part %+v", whole, part)
		}
		r := rand.New(rand.NewSource(int64(size)))
		rnd := feedChunks(data, func(int) int { return r.Intn(9) }, 128)
		if rnd != whole {
			t.Fatalf("random %+v whole %+v", rnd, whole)
		}
	})
}

func BenchmarkTap1MiB(b *testing.B) {
	line := []byte("\x1b[32mthe quick brown fox jumps over the lazy dog\x1b[0m 0123456789\r\n")
	var stream []byte
	for len(stream) < 1<<20 {
		stream = append(stream, line...)
	}
	stream = append(stream, "\r\n"+marker(0)+"\r\n"...)
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tp := NewTap(testNonce, 64<<10)
		for p := stream; len(p) > 0; {
			n := min(4096, len(p))
			tp.Feed(p[:n])
			p = p[n:]
		}
		if !tp.Result().Done {
			b.Fatal("not done")
		}
	}
}

func TestWrapForRefusesShellsWithNoWrapper(t *testing.T) {
	for _, kind := range []shellkind.Kind{shellkind.Cmd, shellkind.Fish, shellkind.Nushell} {
		sent, err := WrapFor(kind, "hostname", "n1")
		var unsupported ErrUnsupportedShell
		if !errors.As(err, &unsupported) || unsupported.Kind != kind || sent != nil {
			t.Errorf("%v: WrapFor = %q, %v; want ErrUnsupportedShell and nothing to type", kind, sent, err)
		}
		if !strings.Contains(err.Error(), kind.String()) {
			t.Errorf("%v: the error does not name the shell: %v", kind, err)
		}
	}
}

func TestWrapForUnknownShellKeepsThePOSIXWrapper(t *testing.T) {
	got, err := WrapFor(shellkind.Unknown, "echo hi", "n1")
	if err != nil || string(got) != string(Wrap("echo hi", "n1")) {
		t.Fatalf("WrapFor(Unknown) = %q, %v; want the POSIX wrapper", got, err)
	}
}

func TestConsoleWrapperSendsTheCommandExactlyAsTyped(t *testing.T) {
	tests := map[string]string{
		"show version": "show version\r",
		"a\nb":         "a\rb\r",
		"":             "\r",
		"a\\":          "a\\\r",
	}
	for command, want := range tests {
		sent, err := WrapFor(shellkind.Console, command, "n1")
		if err != nil || string(sent) != want {
			t.Errorf("WrapFor(Console, %q) = %q, %v; want %q", command, sent, err, want)
		}
		if strings.Contains(string(sent), "GOPAI_") || strings.Contains(string(sent), "printf") || strings.Contains(string(sent), "};") {
			t.Errorf("WrapFor(Console, %q) leaked a shell wrapper: %q", command, sent)
		}
	}
}

func TestConsoleTapLeavesThePromptOutOfTheOutput(t *testing.T) {
	tests := []struct {
		name, command, stream, want string
	}{
		{"command with output", "show version", "Switch#show version\r\nVersion 1.0\r\nSwitch#", "Version 1.0"},
		{"command with no output", "terminal length 0", "Switch#terminal length 0\r\nSwitch#", ""},
	}
	for _, tc := range tests {
		sent, err := WrapFor(shellkind.Console, tc.command, "")
		if err != nil {
			t.Fatal(err)
		}
		tap := NewConsoleTap(4096)
		tap.SetEcho(sent)
		display, done := tap.Feed([]byte(tc.stream))
		if done || string(display) != tc.stream {
			t.Fatalf("%s: display = %q done=%v; want the stream unchanged", tc.name, display, done)
		}
		tap.FinishConsole("Switch#", -1)
		result := tap.Result()
		if !result.Done || result.ExitCode != -1 || result.Output != tc.want {
			t.Errorf("%s: result = %+v; want done, no exit status, output %q", tc.name, result, tc.want)
		}
	}
}

func TestPowerShellWrapperInvariants(t *testing.T) {
	for _, command := range []string{"hostname", "a\nb", `dir C:\`, "", "x `"} {
		sent, err := WrapFor(shellkind.PowerShell, command, "n1")
		if err != nil {
			t.Fatal(err)
		}
		text := string(sent)
		// What is typed ends the line the way Enter does, and has no bare line
		// feed that PSReadLine would not take as a line break.
		if strings.Contains(text, "\n") || !strings.HasSuffix(text, "\r") {
			t.Errorf("%q: lines must be separated by carriage returns only: %q", command, text)
		}
		// The terminal's echo must never contain the contiguous marker.
		if strings.Contains(text, markerPrefix+"n1") {
			t.Errorf("%q: the echoed line contains the marker: %q", command, text)
		}
	}
	if got := DisplayCommandFor(shellkind.PowerShell, `dir C:\`); got != `dir C:\` {
		t.Errorf("a trailing backslash is part of a PowerShell path, got %q", got)
	}
	if got := DisplayCommandFor(shellkind.PowerShell, "dir `"); got != "dir" {
		t.Errorf("a pending backtick continuation is dropped, got %q", got)
	}
	if got := DisplayCommandFor(shellkind.PowerShell, ""); got != "$null" {
		t.Errorf("an empty command is a no-op, got %q", got)
	}
}

// A PowerShell echo that repeats the line, as PSReadLine redraws it, must not
// stop the tap from finding the marker, and the echo stays out of the output.
func TestPowerShellEchoIsLeftOutOfTheOutput(t *testing.T) {
	sent, err := WrapFor(shellkind.PowerShell, "hostname", "n1")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(sent), "\r"), "\r")
	stream := "PS C:\\> " + lines[0] + "\r\n>> " + lines[1] + "\r\nBOX\r\n\r\nGOPAI_n10\r\nPS C:\\> "
	tp := NewTap("n1", 4096)
	tp.SetEcho(sent)
	var shown []byte
	for i := 0; i < len(stream); i += 7 {
		display, _ := tp.Feed([]byte(stream[i:min(i+7, len(stream))]))
		shown = append(shown, display...)
	}
	r := tp.Result()
	if !r.Done || r.ExitCode != 0 || r.Output != "BOX" {
		t.Fatalf("got %+v", r)
	}
	if strings.Contains(string(shown), "GOPAI_n1") {
		t.Fatalf("the marker was shown: %q", shown)
	}
}

func TestTapPageReadsWhileRunningAndReportsDroppedOutput(t *testing.T) {
	tap := NewTap("n", 1<<16)
	tap.RetainWindow(64)
	tap.SetEcho(Wrap("x", "n"))
	feed := func(s string) { tap.Feed([]byte(s)) }
	feed(strings.ReplaceAll(string(Wrap("x", "n")), "\n", "\r\n"))
	feed("one\r\ntwo\r\npart")

	page := tap.Page(0, 1024)
	if page.Data != "one\ntwo\n" || page.Next != len(page.Data) || page.Total != page.Next || page.Pending != "part" {
		t.Fatalf("running page %+v", page)
	}
	if again := tap.Page(page.Next, 1024); again.Data != "" || again.Next != page.Next {
		t.Fatalf("a page at the end must be empty and not move: %+v", again)
	}
	// Reading in small steps never splits a character and never loops.
	feed("\r\n界界界界界界界界界界界界界界界界界界界界界界界界界界界界界\r\n")
	var got strings.Builder
	for offset, steps := 0, 0; ; steps++ {
		p := tap.Page(offset, 4)
		got.WriteString(p.Data)
		if p.Next == offset || steps > 1000 {
			break
		}
		if !utf8.ValidString(p.Data) {
			t.Fatalf("page split a character: %q", p.Data)
		}
		offset = p.Next
	}
	// Pushing the window past twice its size drops the oldest bytes, and the
	// absolute offsets say so.
	for range 10 {
		feed("0123456789012345678901234567890123456789\r\n")
	}
	late := tap.Page(0, 1024)
	if late.Start == 0 || late.Total < 200 || late.Total-late.Start > 128 {
		t.Fatalf("expected dropped output to be reported through Start: %+v", late)
	}
	if got.Len() == 0 {
		t.Fatal("small pages returned nothing")
	}
}

func TestDisplayToleratesPromptOutputBeforeTheWrapperEcho(t *testing.T) {
	sent := Wrap("df -h", testNonce)
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("df -h")
	stream := "arch%\r\n" + zshEcho(sent) + "out\r\n\r\n" + marker(0) + "\r\nPROMPT% "
	display, done := tp.Feed([]byte(stream))
	if !done {
		t.Fatal("the command did not finish")
	}
	for _, leak := range []string{"GOPAI_", "printf", "};", "cursh>", "\x1b["} {
		if strings.Contains(string(display), leak) {
			t.Fatalf("wrapper leaked %q into %q", leak, display)
		}
	}
	if !strings.Contains(string(display), "df -h") {
		t.Fatalf("logical command missing from %q", display)
	}
}

func TestDisplayReplacesASyntaxHighlightedRedraw(t *testing.T) {
	sent := Wrap("free -h", testNonce)
	highlight := " \x1b[49D\x1b[33m}\x1b[39m\x1b[2C\x1b[32mp\x1b[32mr\x1b[32mi\x1b[32mn\x1b[32mt\x1b[32mf\x1b[39m \x1b[33m'\x1b[33m\\\x1b[33mn\x1b[33m%\x1b[33ms\x1b[33m%\x1b[33ms\x1b[33m%\x1b[33md\x1b[33m\\\x1b[33mn\x1b[33m'\x1b[39m\x1b[27C"
	stream := "{\b{ free -h\x1b[?2004l\r\r\n" +
		"\r\x1b[0m\x1b[27m\x1b[24m\x1b[Jcursh> \x1b[K\x1b[?2004h}\b}; printf '\\n%s%s%d\\n' GOPAI_ " + testNonce + " $?" + highlight + "\x1b[?2004l\r\r\n" +
		"out\r\n\r\n" + marker(0) + "\r\nPROMPT% "
	tp := NewTap(testNonce, 1000)
	tp.SetEcho(sent)
	tp.SetDisplay("free -h")
	display, done := tp.Feed([]byte(stream))
	if !done || !strings.Contains(string(display), "free -h") {
		t.Fatalf("display = %q, done %v", display, done)
	}
	for _, leak := range []string{"GOPAI_", "printf", "};", "cursh>"} {
		if strings.Contains(string(display), leak) {
			t.Fatalf("wrapper leaked %q into %q", leak, display)
		}
	}
	if r := tp.Result(); r.Output != "out" || r.ExitCode != 0 {
		t.Fatalf("result = %+v", r)
	}
}
