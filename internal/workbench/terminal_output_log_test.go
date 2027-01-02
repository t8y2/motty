package workbench

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"motty/internal/term"
)

func runOutputLogStream(t *testing.T, chunks []string, layout string, seed string) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "output-log")
	if err != nil {
		t.Fatal(err)
	}
	if seed != "" {
		if _, err := file.WriteString(seed); err != nil {
			t.Fatal(err)
		}
	}
	fixed := time.Date(2026, 12, 30, 9, 54, 15, 0, time.UTC)
	options := testOptions(t)
	options.WallNow = func() time.Time { return fixed }
	state := newTestState(t, options)
	term := newTerminal(80, 24)
	term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true, timeLayout: layout}
	if layout != "" && seed != "" {
		term.outputLog.resumeLine(file)
	}
	for _, chunk := range chunks {
		state.withTerminalOutputLog(term, func() {
			term.writeRemote([]byte(chunk), 0)
		})
		state.flushTerminalOutputLog(term)
	}
	state.stopTerminalOutputLog(term)
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func assertNoBareCR(t *testing.T, out string) {
	t.Helper()
	for i := 0; i < len(out); i++ {
		if out[i] == '\r' && (i+1 >= len(out) || out[i+1] != '\n') {
			t.Fatalf("bare CR at offset %d in %q", i, out)
		}
	}
}

func TestOutputLogNormalizesCarriageReturns(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name:   "debian bash bracketed paste orphan CR after CRLF",
			chunks: []string{"root@host:~# whoami\r\n\x1b[?2004l\rroot\r\n\x1b[?2004hroot@host:~# "},
			want:   "root@host:~# whoami\r\nroot\r\nroot@host:~# ",
		},
		{
			name:   "consecutive CR before LF collapse to single CRLF",
			chunks: []string{"first\r\r\nsecond\r\r\r\n"},
			want:   "first\r\nsecond\r\n",
		},
		{
			name:   "leading orphan CR is dropped",
			chunks: []string{"\rhello\r\n"},
			want:   "hello\r\n",
		},
		{
			name:   "trailing orphan CR on stop is dropped",
			chunks: []string{"done\r"},
			want:   "done",
		},
		{
			name:   "trailing orphan CR after CRLF emits nothing extra on stop",
			chunks: []string{"done\r\n\x1b[?2004l\r"},
			want:   "done\r\n",
		},
		{
			name:   "shorter CR overwrite preserves untouched suffix",
			chunks: []string{"abcdef\rXY\r\n"},
			want:   "XYcdef\r\n",
		},
		{
			name:   "bare LF after inline CR stays bare LF",
			chunks: []string{"abcdef\rXY\n"},
			want:   "XYcdef\n",
		},
		{
			name:   "cursor up before stop does not re-emit already logged line",
			chunks: []string{"one\r\ntwo\r\n\x1b[1A"},
			want:   "one\r\ntwo\r\n",
		},
		{
			name:   "wide character overwrite matches terminal cell semantics",
			chunks: []string{"abcdef\r中\r\n中cdef\rX\r\na好def\r中\r\n"},
			want:   "中cdef\r\nX cdef\r\n中 def\r\n",
		},
		{
			name:   "CSI K and CSI 0 K across chunks erase to end of line",
			chunks: []string{"abcdef\rXY\x1b[", "K\r\nabcdef\rXY\x1b[0", "K\r\n"},
			want:   "XY\r\nXY\r\n",
		},
		{
			name:   "CSI 1 K across chunks erases start through cursor",
			chunks: []string{"abcdef\r\x1b[2C\x1b[", "1K\r\n"},
			want:   "   def\r\n",
		},
		{
			name:   "CSI 2 K across chunks erases entire line and preserves cursor",
			chunks: []string{"abc\x1b[2", "KX\r\n"},
			want:   "   X\r\n",
		},
		{
			name:   "DECSEL and out-of-range CSI K match terminal",
			chunks: []string{"abcdef\rXY\x1b[?0K\r\nabcdef\rXY\x1b[256K\r\n"},
			want:   "XY\r\nXYcdef\r\n",
		},
		{
			name:   "default 8-column tab after CR keeps existing cells",
			chunks: []string{"0123456789\r\tX\r\nabc\r\t\tX\r\n"},
			want:   "01234567X9\r\nabc             X\r\n",
		},
		{
			name:   "custom TBC and HTS tab stops match terminal",
			chunks: []string{"\x1b[3g\x1b[1;5H\x1bH\r\tx\r\n"},
			want:   "    x\r\n",
		},
		{
			name:   "backspace and CSI cursor horizontal moves match terminal",
			chunks: []string{"abc\bX\r\nabcdef\x1b[2GX\x1b[4GX\r\n"},
			want:   "abX\r\naXcXef\r\n",
		},
		{
			name:   "intentional blank lines are preserved",
			chunks: []string{"one\r\n\r\ntwo\n\nthree\r\n"},
			want:   "one\r\n\r\ntwo\n\n   three\r\n",
		},
		{
			name:   "escape sequences between CR and LF preserve single CRLF",
			chunks: []string{"ok\r\x1b[0m\x1b[?2004l\n"},
			want:   "ok\r\n",
		},
		{
			name:   "ESC E acts as CRLF",
			chunks: []string{"one\x1bEtwo\r\n"},
			want:   "one\r\ntwo\r\n",
		},
		{
			name:   "alternate screen does not pollute main screen log",
			chunks: []string{"main1\r\n\x1b[?1049hvim line\r\n\x1b[?1049lmain2\r\n"},
			want:   "main1\r\nmain2\r\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runOutputLogStream(t, tc.chunks, "", "")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			assertNoBareCR(t, got)

			// Rune-by-rune split (matching the already-decoded UTF-8 stream
			// passed to internal/term) must produce identical output.
			joined := strings.Join(tc.chunks, "")
			var split []string
			for i := 0; i < len(joined); {
				_, size := utf8.DecodeRuneInString(joined[i:])
				split = append(split, joined[i:i+size])
				i += size
			}
			gotSplit := runOutputLogStream(t, split, "", "")
			if gotSplit != tc.want {
				t.Fatalf("split got %q, want %q", gotSplit, tc.want)
			}
		})
	}
}

func TestOutputLogCombiningMarksTrackLiveCells(t *testing.T) {
	chunks := make([]string, 0, outputLogMaxLine+101)
	for range outputLogMaxLine + 100 {
		chunks = append(chunks, "e\u0301\r")
	}
	chunks = append(chunks, "e\u0301\r\n")
	got := runOutputLogStream(t, chunks, "", "")
	if got != "e\u0301\r\n" {
		t.Fatalf("got %q, want %q", got, "e\u0301\r\n")
	}
}

func TestOutputLogTimestampsAndResumeLine(t *testing.T) {
	const stamp = "[2026-12-30 09:54:15] "
	layout := outputLogTimeSeconds.layout()
	cases := []struct {
		name  string
		seed  string
		input string
		want  string
	}{
		{
			name:  "empty file timestamps each line once across CR redraws",
			seed:  "",
			input: "old\rnew\r\n\x1b[?2004l\rnext\r\n",
			want:  stamp + "new\r\n" + stamp + "next\r\n",
		},
		{
			name:  "resume after existing trailing CR completes CRLF before next line",
			seed:  "old\r",
			input: "next\r\n",
			want:  "old\r\n" + stamp + "next\r\n",
		},
		{
			name:  "resume after partial line does not duplicate timestamp",
			seed:  "head",
			input: "tail\r\nsecond\r\n",
			want:  "headtail\r\n" + stamp + "second\r\n",
		},
		{
			name:  "resume after trailing LF timestamps first new line",
			seed:  "prev\n",
			input: "curr\r\n",
			want:  "prev\n" + stamp + "curr\r\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runOutputLogStream(t, []string{tc.input}, layout, tc.seed)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			assertNoBareCR(t, got)
		})
	}
}

func TestOutputLogOversizedLinesArePreserved(t *testing.T) {
	long := strings.Repeat("a", 65537)
	t.Run("committed oversized line with CRLF", func(t *testing.T) {
		got := runOutputLogStream(t, []string{long + "\r\n"}, "", "")
		if got != long+"\r\n" {
			t.Fatalf("len=%d, want %d", len(got), len(long)+2)
		}
		assertNoBareCR(t, got)
	})
	t.Run("unfinished oversized line flushed on stop", func(t *testing.T) {
		got := runOutputLogStream(t, []string{long}, "", "")
		if got != long {
			t.Fatalf("len=%d, want %d", len(got), len(long))
		}
		assertNoBareCR(t, got)
	})
}

func TestOutputLogCursorUpPreservesPendingRemoteLine(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name:   "same chunk",
			chunks: []string{"one\r\ntwo\x1b[1A"},
			want:   "one\r\ntwo",
		},
		{
			name:   "separate chunks",
			chunks: []string{"one\r\ntwo", "\x1b[1A"},
			want:   "one\r\ntwo",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runOutputLogStream(t, tc.chunks, "", "")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			assertNoBareCR(t, got)
		})
	}
}

func TestOutputLogExcludesLocalOnlyScreenWrites(t *testing.T) {
	t.Run("local write alone is not logged on stop", func(t *testing.T) {
		file, err := os.CreateTemp(t.TempDir(), "local-only")
		if err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, testOptions(t))
		term := newTerminal(80, 24)
		term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true}
		term.outputLog.markLiveLinePrefix(term)
		term.writeScreen([]byte("LOCAL-MESSAGE"))
		state.stopTerminalOutputLog(term)
		got, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("got %q, want empty", got)
		}
	})
	t.Run("local write after remote unfinished line does not leak", func(t *testing.T) {
		file, err := os.CreateTemp(t.TempDir(), "local-after-remote")
		if err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, testOptions(t))
		term := newTerminal(80, 24)
		term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true}
		term.outputLog.markLiveLinePrefix(term)
		state.withTerminalOutputLog(term, func() {
			term.writeRemote([]byte("one\r\ntwo"), 0)
		})
		term.writeScreen([]byte("LOCAL-SUFFIX"))
		state.stopTerminalOutputLog(term)
		got, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "one\r\ntwo" {
			t.Fatalf("got %q, want %q", got, "one\r\ntwo")
		}
	})
}

func TestOutputLogManualStartSkipsExistingPromptPrefix(t *testing.T) {
	t.Run("exact prefix match skipped", func(t *testing.T) {
		file, err := os.CreateTemp(t.TempDir(), "manual-prefix")
		if err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, testOptions(t))
		term := newTerminal(80, 24)
		term.write([]byte("old line\r\nuser@host:~$ "))
		term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true}
		term.outputLog.markLiveLinePrefix(term)
		state.withTerminalOutputLog(term, func() {
			term.write([]byte("whoami\r\nroot\r\n\x1b[1A"))
		})
		state.stopTerminalOutputLog(term)
		got, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "whoami\r\nroot\r\n" {
			t.Fatalf("got %q, want %q", got, "whoami\r\nroot\r\n")
		}
	})
	t.Run("partial prefix mismatch keeps whole rewritten line", func(t *testing.T) {
		file, err := os.CreateTemp(t.TempDir(), "manual-prefix-mismatch")
		if err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, testOptions(t))
		term := newTerminal(80, 24)
		term.write([]byte("user@host:~$ "))
		term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true}
		term.outputLog.markLiveLinePrefix(term)
		state.withTerminalOutputLog(term, func() {
			term.write([]byte("\ruser@other:~$ cmd\r\n"))
		})
		state.stopTerminalOutputLog(term)
		got, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "user@other:~$ cmd\r\n" {
			t.Fatalf("got %q, want %q", got, "user@other:~$ cmd\r\n")
		}
	})
}

func TestOutputLogMultiplePendingLiveLinesPreservedOnStop(t *testing.T) {
	// CUU (CSI 1 A) preserves column 3 after "two", so "three" appends to "one".
	got := runOutputLogStream(t, []string{"one\r\ntwo\x1b[1Athree\x1b[1B"}, "", "")
	if got != "one\r\ntwo\nonethree" {
		t.Fatalf("got %q, want %q", got, "one\r\ntwo\nonethree")
	}
	assertNoBareCR(t, got)
}

func TestOutputLogCursorUpBeforeStopDoesNotLeakPriorLine(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "cursor-up-prior")
	if err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, testOptions(t))
	term := newTerminal(80, 24)
	term.write([]byte("old1\r\nold2"))
	term.outputLog = terminalOutputLog{file: file, path: file.Name(), active: true}
	term.outputLog.markLiveLinePrefix(term)
	state.withTerminalOutputLog(term, func() {
		term.write([]byte("\x1b[1A"))
	})
	state.stopTerminalOutputLog(term)
	got, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("got %q, want empty", got)
	}
}

func FuzzOutputLogNormalized(f *testing.F) {
	f.Add([]byte("cmd\r\n\x1b[?2004l\rroot\r\n"))
	f.Add([]byte("abcdef\r中\x1b[K\r\n"))
	f.Add([]byte("a\r\tb\r\x1b[2Kc\r\n"))
	f.Add([]byte("first\r\r\nsecond\r\r\r\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		whole := runOutputLogBytes(data, len(data))
		for i := 0; i < len(whole); i++ {
			if whole[i] == '\r' && (i+1 >= len(whole) || whole[i+1] != '\n') {
				t.Fatalf("bare CR at offset %d for %q -> %q", i, data, whole)
			}
		}
		if len(data) > 0 && len(data) <= 64 {
			byByte := runOutputLogBytes(data, 1)
			if !bytes.Equal(whole, byByte) {
				t.Fatalf("chunk split mismatch for %q: whole=%q byByte=%q", data, whole, byByte)
			}
		}
	})
}

func runOutputLogBytes(data []byte, step int) []byte {
	var logger terminalOutputLog
	logger.active = true
	screen := newTerminal(80, 24)
	screen.screen.SetLogLine(func(chunk []byte, id uint64, kind term.LogLineState) {
		logger.handleLogEvent(chunk, id, kind, nil)
	})
	if step <= 0 || step >= len(data) {
		screen.write(data)
	} else {
		for i := 0; i < len(data); i += step {
			end := min(i+step, len(data))
			screen.write(data[i:end])
		}
	}
	screen.screen.SnapshotLogLine()
	screen.screen.SetLogLine(nil)
	for i := range logger.liveLines {
		line := logger.liveLines[i]
		ended := i+1 < len(logger.liveLines)
		logger.appendChunk(line.text, line.id, ended, false, nil)
	}
	logger.liveLines = nil
	logger.liveBytes = 0
	return logger.pending
}
