package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
)

func stripOutputLogChunks(chunks []string) string {
	var strip outputLogStripper
	var out []byte
	for _, chunk := range chunks {
		out = strip.append(out, []byte(chunk), nil)
	}
	out = strip.finish(out)
	return string(out)
}

func TestOutputLogNormalizesCarriageReturns(t *testing.T) {
	tests := []struct {
		name   string
		chunks []string
		want   string
	}{
		{
			name: "debian bash bracketed paste orphan CR after CRLF",
			chunks: []string{
				"\x1b[?2004hroot@zuki:~# whoami\r\n\x1b[?2004l\rroot\r\n" +
					"\x1b[?2004hroot@zuki:~# date\r\n\x1b[?2004l\rWed Dec 30 09:54:12 AM PST 2026\r\n" +
					"\x1b[?2004hroot@zuki:~# ",
			},
			want: "root@zuki:~# whoami\r\nroot\r\nroot@zuki:~# date\r\nWed Dec 30 09:54:12 AM PST 2026\r\nroot@zuki:~# ",
		},
		{
			name:   "consecutive CR before LF collapses to single CRLF",
			chunks: []string{"first\r\r\nsecond\r\r\r\n"},
			want:   "first\r\nsecond\r\n",
		},
		{
			name:   "leading CR dropped at start and after newline",
			chunks: []string{"\rstart\r\n\r\rnext\n\rfinal\r\n"},
			want:   "start\r\nnext\nfinal\r\n",
		},
		{
			name:   "shorter CR overwrite preserves untouched suffix",
			chunks: []string{"abcdef\rXY\r\n"},
			want:   "XYcdef\r\n",
		},
		{
			name:   "shorter UTF-8 CR overwrite matches terminal cell width",
			chunks: []string{"你好世界\r甲\r\n", "abcdef\r中\r\n", "你好\rAB\r\n", "中cdef\rX\r\n", "a好def\r中\r\n"},
			want:   "甲好世界\r\n中cdef\r\nAB好\r\nX cdef\r\n中 def\r\n",
		},
		{
			name:   "shorter prompt redraw without erase preserves suffix",
			chunks: []string{"old-prompt# \r$ \r\n", "user@host:~$ \ruser@host:~$ ls\r\n"},
			want:   "$ d-prompt# \r\nuser@host:~$ ls\r\n",
		},
		{
			name:   "shorter prompt redraw with CSI K across chunks erases suffix",
			chunks: []string{"old-prompt# ", "\r\x1b[", "K", "$ ", "\r\n"},
			want:   "$ \r\n",
		},
		{
			name:   "shorter overwrite followed by CSI 0 K across chunks erases tail",
			chunks: []string{"abcdef\rXY", "\x1b[0", "K\r\n"},
			want:   "XY\r\n",
		},
		{
			name:   "CSI 1 K across chunks erases from start through cursor",
			chunks: []string{"abcdef\rXY", "\x1b[1", "K\r\n", "a中def\rX", "\x1b[", "1K\r\n"},
			want:   "   def\r\n   def\r\n",
		},
		{
			name:   "CSI 2 K across chunks erases entire line and preserves cursor",
			chunks: []string{"abcdef", "\x1b[", "2K\r\n", "abcdef", "\x1b[2", "K\rnew\r\n", "abcdef\r\x1b[2", "Knew\r\n", "abc", "\x1b[2KX\r\n"},
			want:   "\r\nnew\r\nnew\r\n   X\r\n",
		},
		{
			name:   "private or out-of-range CSI K does not erase suffix",
			chunks: []string{"abcdef\rXY\x1b[?0K\r\n", "abcdef\rXY\x1b[?2K\r\n", "abcdef\rXY\x1b[3K\r\n", "abcdef\rXY\x1b[0;2K\r\n", "abcdef\rXY\x1b[256K\r\n"},
			want:   "XYcdef\r\nXYcdef\r\nXYcdef\r\nXYcdef\r\nXYcdef\r\n",
		},
		{
			name:   "prompt redraw across chunks keeps only final line",
			chunks: []string{"user@host:~$ ", "\r", "\x1b[K", "user@host:~$ whoami", "\r", "\n"},
			want:   "user@host:~$ whoami\r\n",
		},
		{
			name:   "progress updates with erase keep only final text",
			chunks: []string{"Downloading 10%\r\x1b[KDownloading 50%\r\x1b[KDone!\r\n"},
			want:   "Done!\r\n",
		},
		{
			name:   "progress updates without erase preserve untouched suffix",
			chunks: []string{"Downloading 10%\rDownloading 50%\rDone!\r\n"},
			want:   "Done!oading 50%\r\n",
		},
		{
			name:   "intentional blank lines preserved",
			chunks: []string{"a\r\n\r\nb\n\nc\r\n\r\r\nd\r\n"},
			want:   "a\r\n\r\nb\n\nc\r\n\r\nd\r\n",
		},
		{
			name:   "escape sequence between CR and LF keeps line",
			chunks: []string{"kept\r\x1b[0m\n"},
			want:   "kept\r\n",
		},
		{
			name:   "trailing orphan CR dropped at finish",
			chunks: []string{"done\r"},
			want:   "done",
		},
		{
			name:   "orphan CR after newline dropped at finish",
			chunks: []string{"done\r\n\r"},
			want:   "done\r\n",
		},
		{
			name:   "bare LF and escape stripping preserved",
			chunks: []string{"\x1b[3", "1m设备\x1b[0m\n\x1b]0;title\x07\tcol\n"},
			want:   "设备\n\tcol\n",
		},
		{
			name:   "tab after CR moves to next 8-column stop keeping existing cells",
			chunks: []string{"0123456789\r\tX\r\n", "a\tb\r\tX\r\n", "\tcol\rX\r\n", "abc\r\t\tX\r\n"},
			want:   "01234567X9\r\na\tX\r\nX       col\r\nabc     \tX\r\n",
		},
		{
			name:   "bare LF after replacement text preserved",
			chunks: []string{"stale\rfresh\n"},
			want:   "fresh\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			joined := strings.Join(tc.chunks, "")
			got := stripOutputLogChunks(tc.chunks)
			if got != tc.want {
				t.Fatalf("chunks(%q) = %q, want %q", tc.chunks, got, tc.want)
			}
			// Byte-by-byte delivery must match single-chunk delivery.
			byteChunks := make([]string, len(joined))
			for i := 0; i < len(joined); i++ {
				byteChunks[i] = joined[i : i+1]
			}
			if byteGot := stripOutputLogChunks(byteChunks); byteGot != tc.want {
				t.Fatalf("byte-split(%q) = %q, want %q", joined, byteGot, tc.want)
			}
			if hasBareCR(got) {
				t.Fatalf("output contains bare CR: %q", got)
			}
		})
	}
}

func hasBareCR(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' && (i+1 >= len(s) || s[i+1] != '\n') {
			return true
		}
	}
	return false
}

func TestOutputLogOversizedLineFlushesWithoutBareCR(t *testing.T) {
	prefix := strings.Repeat("a", outputLogMaxLine+128)
	got := stripOutputLogChunks([]string{prefix + "\r\n", "ok\r\n"})
	want := prefix + "\r\nok\r\n"
	if got != want {
		t.Fatalf("oversized CRLF mismatch: len=%d want=%d bareCR=%v", len(got), len(want), hasBareCR(got))
	}

	got = stripOutputLogChunks([]string{prefix + "\rnext\r\n"})
	want = prefix + "\r\nnext\r\n"
	if got != want {
		t.Fatalf("oversized CR redraw mismatch: len=%d want=%d bareCR=%v", len(got), len(want), hasBareCR(got))
	}

	atCap := strings.Repeat("a", outputLogMaxLine)
	got = stripOutputLogChunks([]string{atCap + "\r中\r\n"})
	want = "中" + atCap[2:] + "\r\n"
	if got != want {
		t.Fatalf("at-cap multibyte CR overwrite mismatch: len=%d want=%d bareCR=%v", len(got), len(want), hasBareCR(got))
	}
}

func BenchmarkOutputLogStripperWideOverwrite64K(b *testing.B) {
	line := strings.Repeat("a", outputLogMaxLine)
	redraw := "\r" + strings.Repeat("中", outputLogMaxLine/2) + "\r\n"
	src := []byte(line + redraw)
	var strip outputLogStripper
	var dst []byte
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dst = strip.append(dst[:0], src, nil)
		dst = strip.finish(dst)
	}
}

func TestOutputLogTimestampsWithCarriageReturnNormalization(t *testing.T) {
	state := newTestState(t, testOptions(t))
	wall := time.Date(2026, 12, 30, 9, 54, 12, 0, time.Local)
	state.options.WallNow = func() time.Time { return wall }
	saved := state.snapshot()
	saved.OutputLogTimestamp = string(outputLogTimeSeconds)
	state.restoreShared(saved)

	t.Run("redraw refreshes timestamp and orphan CR adds no blank line", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "session.log")
		state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
		term := newTerminal(80, 24)
		term.shell = &fakeShell{done: make(chan struct{})}
		session := &Session{ID: 1, Title: "debian", term: term}
		state.toggleTerminalOutputLog(session)
		state.appendTerminalOutputLog(term, []byte("\x1b[?2004hroot@zuki:~# whoami\r\n\x1b[?2004l\r"))
		wall = wall.Add(time.Second)
		state.appendTerminalOutputLog(term, []byte("root\r\n"))
		state.appendTerminalOutputLog(term, []byte("stale prompt"))
		wall = wall.Add(2 * time.Second)
		state.appendTerminalOutputLog(term, []byte("\rfinal prompt\r"))
		state.stopTerminalOutputLog(term)

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "[2026-12-30 09:54:12] root@zuki:~# whoami\r\n" +
			"[2026-12-30 09:54:13] root\r\n" +
			"[2026-12-30 09:54:15] final prompt"
		if string(data) != want {
			t.Fatalf("log = %q, want %q", data, want)
		}
	})

	t.Run("resume after existing trailing CR completes CRLF without doubling CR", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "existing-cr.log")
		if err := os.WriteFile(path, []byte("old\r"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
		term := newTerminal(80, 24)
		term.shell = &fakeShell{done: make(chan struct{})}
		session := &Session{ID: 2, Title: "debian", term: term}
		state.toggleTerminalOutputLog(session)
		state.appendTerminalOutputLog(term, []byte("\r\nnext\r\n"))
		state.stopTerminalOutputLog(term)

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "old\r\n[2026-12-30 09:54:15] next\r\n"
		if string(data) != want {
			t.Fatalf("log = %q, want %q", data, want)
		}
	})

	t.Run("resume after existing trailing CR completes CRLF before printable text", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "existing-cr-text.log")
		if err := os.WriteFile(path, []byte("old\r"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
		term := newTerminal(80, 24)
		term.shell = &fakeShell{done: make(chan struct{})}
		session := &Session{ID: 4, Title: "debian", term: term}
		state.toggleTerminalOutputLog(session)
		state.appendTerminalOutputLog(term, []byte("next\r\n"))
		state.stopTerminalOutputLog(term)

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "old\r\n[2026-12-30 09:54:15] next\r\n"
		if string(data) != want {
			t.Fatalf("log = %q, want %q", data, want)
		}
	})

	t.Run("resume after existing partial line keeps prefix on CR redraw", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "existing-partial.log")
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
		term := newTerminal(80, 24)
		term.shell = &fakeShell{done: make(chan struct{})}
		session := &Session{ID: 3, Title: "debian", term: term}
		state.toggleTerminalOutputLog(session)
		state.appendTerminalOutputLog(term, []byte("\rnext\r\n"))
		state.stopTerminalOutputLog(term)

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "old\r\n[2026-12-30 09:54:15] next\r\n"
		if string(data) != want {
			t.Fatalf("log = %q, want %q", data, want)
		}
	})
}

func TestManualOutputLogWritesNormalizedFileWithoutOrphanCR(t *testing.T) {
	state := newTestState(t, testOptions(t))
	path := filepath.Join(t.TempDir(), "session.txt")
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return path, nil }
	term := newTerminal(80, 24)
	term.shell = &fakeShell{done: make(chan struct{})}
	session := &Session{ID: 1, Title: "debian", term: term}

	state.toggleTerminalOutputLog(session)
	state.appendTerminalOutputLog(term, []byte("\x1b[?2004hroot@zuki:~# whoami\r\n\x1b[?2004l\rroot\r\r\nroot@zuki:~# \rroot@zuki:~# "))
	state.toggleTerminalOutputLog(session)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "root@zuki:~# whoami\r\nroot\r\nroot@zuki:~# "
	if string(data) != want {
		t.Fatalf("log = %q, want %q", data, want)
	}
}

func TestOutputLogCombiningMarkBudgetTracksLiveCells(t *testing.T) {
	var strip outputLogStripper
	var out []byte
	chunk := []byte("e\u0301\r")
	for i := 0; i < outputLogMaxLine+100; i++ {
		out = strip.append(out, chunk, nil)
	}
	if strip.combiningCount != 1 {
		t.Fatalf("live combiningCount = %d, want 1", strip.combiningCount)
	}
	out = strip.append(out, []byte("e\u0301\r\n"), nil)
	out = strip.finish(out)
	if strip.combiningCount != 0 {
		t.Fatalf("post-flush combiningCount = %d, want 0", strip.combiningCount)
	}
	if got, want := string(out), "e\u0301\r\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func FuzzOutputLogStripper(f *testing.F) {
	f.Add([]byte("\x1b[?2004hroot@host:~# whoami\r\n\x1b[?2004l\rroot\r\n"), 3)
	f.Add([]byte("a\r\r\nb\rc\r\x1b[0m\nd\r"), 1)
	f.Add([]byte("\r\n\r\r\x1b]0;title\x07text\r"), 5)
	f.Fuzz(func(t *testing.T, data []byte, split int) {
		whole := stripOutputLogChunks([]string{string(data)})
		if hasBareCR(whole) {
			t.Fatalf("bare CR in output %q for input %q", whole, data)
		}
		if strings.ContainsRune(whole, 0x1b) {
			t.Fatalf("ESC leaked in output %q for input %q", whole, data)
		}
		if split <= 0 || split > len(data) {
			split = len(data) / 2
		}
		if len(data) > 0 && split > 0 {
			var chunks []string
			for i := 0; i < len(data); i += split {
				end := min(i+split, len(data))
				chunks = append(chunks, string(data[i:end]))
			}
			if got := stripOutputLogChunks(chunks); got != whole {
				t.Fatalf("split(%d) = %q, want %q for input %q", split, got, whole, data)
			}
		}
	})
}
