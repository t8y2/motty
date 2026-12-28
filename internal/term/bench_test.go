package term

import (
	"strings"
	"testing"
)

func benchWrite(b *testing.B, stream []byte) { benchWriteClock(b, stream, nil) }

func benchWriteClock(b *testing.B, stream []byte, clock func() int64) {
	term := New(120, 40, DefaultScrollback)
	if clock != nil {
		term.SetClockMillis(clock)
	}
	b.ReportAllocs()
	cpu := startCPU()
	for b.Loop() {
		term.Write(stream)
	}
	cpu.report(b, len(stream))
}

// Plain text flooding the screen, as `cat` of a log file does.
func BenchmarkWritePlainText(b *testing.B) {
	line := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 3)[:100] + "\r\n"
	benchWrite(b, []byte(strings.Repeat(line, 1000)))
}

// Colored output, as `ls --color` or a build log: an SGR pair every few bytes.
func BenchmarkWriteColoredText(b *testing.B) {
	line := "\x1b[01;34mdirectory\x1b[0m  \x1b[01;32mexecutable\x1b[0m  plain.txt  \x1b[38;5;208marchive.tar.gz\x1b[0m  \x1b[48;2;10;20;30mhighlight\x1b[0m\r\n"
	benchWrite(b, []byte(strings.Repeat(line, 1000)))
}

func BenchmarkWriteCJKText(b *testing.B) {
	line := strings.Repeat("中文输出和 mixed English 文字，", 5) + "\r\n"
	benchWrite(b, []byte(strings.Repeat(line, 1000)))
}

// Lines scrolling the whole way through the scrollback, as `seq` or a build log
// does: every row is trimmed, pushed and recycled, not just drawn.
func BenchmarkWriteScrollback(b *testing.B) {
	var sb strings.Builder
	for i := range 20000 {
		sb.WriteString(itoa(i) + "\r\n")
	}
	benchWrite(b, []byte(sb.String()))
}

// Full-width lines through the scrollback: trimming and recycling touch the
// whole row, so this is the worst case for both.
func BenchmarkWriteScrollbackWide(b *testing.B) {
	benchWrite(b, []byte(strings.Repeat(strings.Repeat("x", 119)+"\r\n", 20000)))
}

// Cursor-addressed redraws, as vim or htop do: every cell positioned and styled.
func BenchmarkWriteFullScreenRedraw(b *testing.B) {
	benchWrite(b, fullScreenRedraw())
}

// The same frame with the line gutter on: every line it writes is stamped, and
// the clock must still be asked only once per Write.
func BenchmarkWriteFullScreenRedrawStamped(b *testing.B) {
	benchWriteClock(b, fullScreenRedraw(), func() int64 { return 1700000000 })
}

func fullScreenRedraw() []byte {
	var sb strings.Builder
	sb.WriteString("\x1b[H")
	for row := 1; row <= 40; row++ {
		sb.WriteString("\x1b[" + itoa(row) + ";1H\x1b[7m status \x1b[0m\x1b[K some text on this row \x1b[32mgreen\x1b[0m")
	}
	return []byte(sb.String())
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// Reading a row costs nothing: it is a view into the grid.
func BenchmarkRow(b *testing.B) {
	term := New(120, 40, 100)
	term.Write([]byte(strings.Repeat("x", 120*40)))
	b.ReportAllocs()
	var sink Row
	for b.Loop() {
		for y := 0; y < 40; y++ {
			sink = term.Row(y)
		}
	}
	_ = sink
}

// A long unbroken line, as in minified JSON or a base64 payload.
func BenchmarkWriteWrappedASCII(b *testing.B) {
	benchWrite(b, []byte(strings.Repeat("abcdefgh", 8192)))
}

func TestWrappedASCIIBurstMatchesCellWritesAfterReflow(t *testing.T) {
	for _, prefix := range []string{"", "界界界\r", "a\u0301\r", "1234567", "\x1b[?7l", "\x1b[4h", "\x1b]8;;https://example.org\x07"} {
		burst, single := New(7, 3, 30), New(7, 3, 30)
		burst.Write([]byte(prefix))
		single.Write([]byte(prefix))
		text := []byte(strings.Repeat("abc dEF ", 7) + "z")
		burst.Write(text)
		for _, b := range text {
			single.print(rune(b))
		}
		for _, screen := range []*Terminal{burst, single} {
			screen.Write([]byte("\x1b[2b"))
			screen.Resize(11, 4)
		}
		if burst.Cursor() != single.Cursor() || string(burst.AppendRetainedText(nil)) != string(single.AppendRetainedText(nil)) {
			t.Fatalf("prefix %q: burst %q at %v, single %q at %v", prefix, burst.AppendRetainedText(nil), burst.Cursor(), single.AppendRetainedText(nil), single.Cursor())
		}
	}
}
