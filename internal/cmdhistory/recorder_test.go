package cmdhistory

import (
	"strings"
	"testing"
	"time"

	"motty/internal/term"
)

// shell plays a terminal and the program behind it: output goes through the
// real emulator, keys go to the recorder, and the test decides what the program
// would echo back.
type shell struct {
	t      *testing.T
	screen *term.Terminal
	rec    Recorder
	now    time.Duration
}

func newShell(t *testing.T, cols int) *shell {
	return &shell{t: t, screen: term.New(cols, 10, 100), now: time.Second}
}

func (s *shell) out(text string) {
	s.screen.Write([]byte(text))
	s.rec.Output(s.now)
}

// prompt prints a prompt and lets the output settle, as a shell waiting does.
func (s *shell) prompt(text string) {
	s.out("\r\n" + text)
	s.now += 300 * time.Millisecond
}

func (s *shell) send(keys string) (string, bool) {
	return s.rec.Typed([]byte(keys), TermScreen{s.screen}, s.now)
}

// typeEchoed types text one key at a time and the terminal echoes each.
func (s *shell) typeEchoed(text string) {
	for _, r := range text {
		if command, ok := s.send(string(r)); ok {
			s.t.Fatalf("a key ended a line: %q", command)
		}
		s.out(string(r))
		s.now += 10 * time.Millisecond
	}
}

// typeHidden types text the program does not echo.
func (s *shell) typeHidden(text string) {
	for _, r := range text {
		s.send(string(r))
		s.now += 10 * time.Millisecond
	}
}

func (s *shell) enter() (string, bool) {
	command, ok := s.send("\r")
	s.out("\r\n")
	return command, ok
}

func (s *shell) wantRecorded(want string) {
	s.t.Helper()
	command, ok := s.enter()
	if !ok || command != want {
		s.t.Fatalf("recorded %q (%v), want %q", command, ok, want)
	}
}

func (s *shell) wantNothing() {
	s.t.Helper()
	if command, ok := s.enter(); ok {
		s.t.Fatalf("recorded %q, want nothing", command)
	}
}

func TestFastTypingAfterPromptCanBeSuggestedAndRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.out("\r\nuser@host:~$ ")
	s.rec.SetPromptOwned(true)
	s.now += 15 * time.Millisecond
	s.typeEchoed("git pull")
	line, ok := s.rec.Line(TermScreen{s.screen})
	if !ok || line != "git pull" {
		t.Fatalf("Line() = %q, %v, want %q, true", line, ok, "git pull")
	}
	s.wantRecorded("git pull")
}

func TestACommandAtAPromptIsRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("user@host:~$ ")
	s.typeEchoed("ls -la /var/log")
	s.wantRecorded("ls -la /var/log")
}

func TestInteractiveProgramInputStaysOutOfShellHistory(t *testing.T) {
	for _, prompt := range []string{"127.0.0.1:6379> ", "redis /run/redis.sock> ", "MySQL [shop]> ", "(gdb) "} {
		s := newShell(t, 80)
		s.prompt(prompt)
		s.typeEchoed("help")
		s.wantNothing()

		s.prompt("root# ")
		s.typeEchoed("pwd")
		s.wantRecorded("pwd")
	}
}

func TestAPasswordTypedWithoutEchoIsNeverRecorded(t *testing.T) {
	s := newShell(t, 80)
	// A prompt whose wording gives nothing away: only the missing echo does.
	s.prompt("Enter: ")
	s.typeHidden("hunter2")
	s.wantNothing()
	// The same with no wording and no echo, as `read -s x` does.
	s.prompt("")
	s.typeHidden("hunter2")
	s.wantNothing()
}

func TestAPromptThatAsksForASecretIsNeverRecordedEvenIfEchoed(t *testing.T) {
	for _, prompt := range []string{"[sudo] password for user: ", "Enter passphrase for key '/home/u/.ssh/id': ", "Verification code: ", "请输入密码: ", "請輸入密碼: ", "驗證碼: ", "OTP> "} {
		s := newShell(t, 80)
		s.prompt(prompt)
		s.typeEchoed("123456")
		s.wantNothing()
	}
	// The wording can be on the line above the prompt.
	s := newShell(t, 80)
	s.out("\r\nEnter the token for the deploy server")
	s.prompt("> ")
	s.typeEchoed("abc123")
	s.wantNothing()
}

func TestAWrappedSecretPromptIsJoinedInOrderWithoutExtraSpaces(t *testing.T) {
	// At 31 columns, the space after "verification" falls at the end of row 0.
	s := newShell(t, 31)
	s.prompt("Please enter your verification code: ")
	s.typeEchoed("123456")
	if line, ok := s.line(); ok {
		t.Fatalf("line = %q, want nothing", line)
	}
	s.wantNothing()

	// Wrapping across three rows must keep rows in screen order with no extra spaces.
	s = newShell(t, 12)
	s.prompt("Please enter verification code: ")
	s.typeEchoed("123456")
	if line, ok := s.line(); ok {
		t.Fatalf("line = %q, want nothing", line)
	}
	s.wantNothing()
}

// At 21 columns a wide character does not fit in the last cell of the first row
// and leaves it unwritten: 验证 and 码 are still one word.
func TestASecretPromptWrappedAtAWideCharacterIsRecognized(t *testing.T) {
	for _, cols := range []int{20, 21, 22} {
		s := newShell(t, cols)
		s.prompt("请输入本次登录的验证码： ")
		s.typeEchoed("123456")
		if line, ok := s.line(); ok {
			t.Errorf("%d columns: line = %q, want nothing", cols, line)
		}
		if command, ok := s.enter(); ok {
			t.Errorf("%d columns: recorded %q, want nothing", cols, command)
		}
	}
}

// The same unwritten cell is no part of a command, while a space typed at the
// edge is.
func TestACommandWrappedAtAWideCharacterKeepsItsText(t *testing.T) {
	for _, cols := range []int{20, 21, 22} {
		for _, command := range []string{"echo 一二三四五六七八九十", "echo 一二三四五 六七八九十", "echo 一二三四五六 七八九十"} {
			s := newShell(t, cols)
			s.prompt("$ ")
			s.typeEchoed(command)
			s.wantRecorded(command)
		}
	}
}

// The first command after a password prompt is a command, not an answer: su,
// sudo -i and ssh leave their question on the row above the child shell's own
// prompt, and that prompt is no continuation of it (#799).
func TestACommandBelowAPasswordPromptRowIsRecordedAndSuggestable(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("[user@host ~]$ ")
	s.typeEchoed("su - root")
	s.wantRecorded("su - root")
	s.out("密码： ")
	s.now += 300 * time.Millisecond
	s.typeHidden("hunter2")
	if command, ok := s.send("\r"); ok {
		t.Fatalf("the password was recorded as %q", command)
	}
	s.out("\r\n")
	s.out("[root@host ~]# ")
	s.now += 300 * time.Millisecond
	s.typeEchoed("doc")
	if line, ok := s.line(); !ok || line != "doc" {
		t.Fatalf("line = %q, %v", line, ok)
	}
	s.wantRecorded("doc")
}

func TestALineStartingWithASpaceIsNotRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	s.typeEchoed(" ls")
	s.wantNothing()
}

func TestCommandsThatCarryASecretAreNotRecorded(t *testing.T) {
	for _, command := range []string{
		"mysql -u root --password=hunter2", "mysql --password hunter2", "export DB_PASSWORD=hunter2",
		"curl -H 'Authorization: Basic abc' https://x", "curl -H 'Authorization: Bearer abc' https://x",
		"curl https://user:hunter2@example.com/x", "echo -----BEGIN RSA PRIVATE KEY-----", "AWS_SECRET_ACCESS_KEY=abc aws s3 ls",
		"git push https://ghp_abc@github.com/x?token=abc", "API_KEY=abc ./run", "sshpass -p hunter2 ssh host",
	} {
		s := newShell(t, 200)
		s.prompt("$ ")
		s.typeEchoed(command)
		if got, ok := s.enter(); ok {
			t.Errorf("%q was recorded as %q", command, got)
		}
	}
	for _, command := range []string{"ls -p", "grep -rn todo src", "docker run -p 80:80 nginx", "ssh user@host"} {
		s := newShell(t, 200)
		s.prompt("$ ")
		s.typeEchoed(command)
		s.wantRecorded(command)
	}
}

func TestRecalledAndCompletedLinesAreRecordedAsTheyEndedUp(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	s.send("\x1b[A") // Up
	s.out("echo recalled")
	s.wantRecorded("echo recalled")

	s.prompt("$ ")
	s.typeEchoed("ls /et")
	s.send("\t")
	s.out("c/")
	s.wantRecorded("ls /etc/")

	// Recalled, then edited: Up, delete a key, type another.
	s.prompt("$ ")
	s.send("\x1b[A")
	s.out("make test")
	s.send("\x7f")
	s.out("\b \b")
	s.typeEchoed("ts")
	s.wantRecorded("make tests")

	// An arrow key at a prompt that does not echo leaves nothing to record.
	s.prompt("Enter: ")
	s.send("\x1b[A")
	s.typeHidden("hunter2")
	s.wantNothing()
}

func TestNothingIsRecordedOnTheAlternateScreen(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	s.out("\x1b[?1049h")
	s.now += time.Second
	s.typeEchoed("ihello")
	s.wantNothing()
}

func TestTypingAfterExitingAlternateScreenWithoutEnterIsSuggestableAndRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	s.typeEchoed("git log")
	s.wantRecorded("git log")

	// Pager (such as less for git log) enters alternate screen; user navigates
	// and quits with 'q' without pressing Enter.
	s.out("\x1b[?1049hcommit 123456\r\n:")
	s.now += time.Second
	s.send("j")
	s.send("q")
	s.out("\x1b[?1049l")

	// Back on the primary screen at a fresh shell prompt.
	s.prompt("$ ")
	s.typeEchoed("git s")
	if line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen}); !ok || line != "git s" {
		t.Fatalf("after alt-screen exit, LineAllowingSuggestion() = %q, %v; want %q, true", line, ok, "git s")
	}
	if line, ok := s.rec.Line(TermScreen{s.screen}); !ok || line != "git s" {
		t.Fatalf("after alt-screen exit, Line() = %q, %v; want %q, true", line, ok, "git s")
	}
	s.typeEchoed("tatus")
	s.wantRecorded("git status")

	// UnknownInput on the alternate screen must not poison the next primary line either.
	s.out("\x1b[?1049h")
	s.now += time.Second
	s.rec.UnknownInput(TermScreen{s.screen}, s.now)
	s.out("\x1b[?1049l")
	s.prompt("$ ")
	s.typeEchoed("ls")
	if line, ok := s.rec.Line(TermScreen{s.screen}); !ok || line != "ls" {
		t.Fatalf("after alt-screen UnknownInput, Line() = %q, %v; want %q, true", line, ok, "ls")
	}
	s.wantRecorded("ls")
}

func TestALongCommandIsJoinedAcrossWrappedRows(t *testing.T) {
	s := newShell(t, 20)
	s.prompt("$ ")
	// Wraps onto three rows, with a space falling at a row's end.
	command := "echo aaaaaaaaaa bbbbbbbbbbbbbbbbbbbb cc"
	s.typeEchoed(command)
	s.wantRecorded(command)

	// A prompt that itself wraps.
	s = newShell(t, 20)
	s.prompt("user@a-long-host:~/projects/x$ ")
	s.typeEchoed("ls")
	s.wantRecorded("ls")

	// At the bottom of the screen the line scrolls as it wraps.
	s = newShell(t, 20)
	s.out(strings.Repeat("\r\nfiller", 12))
	s.prompt("$ ")
	s.typeEchoed(command)
	s.wantRecorded(command)
}

func TestConsecutiveDuplicatesAreRecordedOnce(t *testing.T) {
	s := newShell(t, 80)
	for i := 0; i < 3; i++ {
		s.prompt("$ ")
		s.typeEchoed("ls")
		if i == 0 {
			s.wantRecorded("ls")
		} else {
			s.wantNothing()
		}
	}
	s.prompt("$ ")
	s.typeEchoed("pwd")
	s.wantRecorded("pwd")
	s.prompt("$ ")
	s.typeEchoed("ls")
	s.wantRecorded("ls")
}

func TestPastedLinesAndTypedAheadKeysAreNotRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	if _, ok := s.send("ls\rpwd\r"); ok {
		t.Fatal("two lines at once were recorded")
	}
	s.prompt("$ ")
	s.out("ls\r\npwd")
	s.send("\x1b[200~line one\nline two\x1b[201~")
	s.wantNothing()

	// Keys pressed while output is still arriving belong to no prompt yet.
	s.out("\r\nrunning...")
	s.now += 5 * time.Millisecond
	s.typeEchoed("whoami")
	s.wantNothing()
}

func TestInputThatIsNotAtAPromptIsNotRecorded(t *testing.T) {
	// `cat > file` reads lines from column zero.
	s := newShell(t, 80)
	s.prompt("")
	s.typeEchoed("PASSWORD_FILE_BODY")
	s.wantNothing()
	// Ctrl+C abandons the line; the next one is a fresh start.
	s.prompt("$ ")
	s.typeEchoed("sleep 100")
	s.send("\x03")
	s.out("^C")
	s.prompt("$ ")
	s.typeEchoed("ls")
	s.wantRecorded("ls")
}

func TestARightHandPromptAndGreySuggestionsAreNotPartOfTheCommand(t *testing.T) {
	// zsh: a right prompt at the end of the row.
	s := newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.typeEchoed("ls")
	s.wantRecorded("ls")

	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("\x1b7\x1b[2K\r$ git status\x1b[30G12:00:00\x1b8\x1b[11C") // the shell redraws the line
	s.wantRecorded("git status")

	// fish: the rest of a suggestion in grey after what was typed.
	s = newShell(t, 40)
	s.prompt("$ ")
	s.typeEchoed("git ch")
	s.out("\x1b7\x1b[90meckout\x1b[0m\x1b8")
	s.wantRecorded("git ch")

	s = newShell(t, 40)
	s.prompt("$ ")
	s.send("\x1b[A")
	s.out("ls\x1b7\x1b[90m -la\x1b[0m\x1b8")
	s.wantRecorded("ls")

	// Right-hand prompt with a grey suggestion after the cursor.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("ls\x1b7\x1b[90m -la\x1b[0m\x1b8")
	s.wantRecorded("ls")

	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.typeEchoed("git ch")
	s.out("\x1b7\x1b[90meckout\x1b[0m\x1b8")
	s.wantRecorded("git ch")

	// A grey argument before the cursor is part of the command even when
	// the same style is used for a suggestion after it.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("echo \x1b[90mhello\x1b[0m\x1b7\x1b[90m world\x1b[0m\x1b8")
	s.wantRecorded("echo hello")

	// A regular argument after the cursor is also part of the command.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("echo hello\x1b[5D")
	s.wantRecorded("echo hello")

	// Right-hand prompt cleared on redraw must not strip matching command text.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("\x1b[2K\r$ echo 12:00:00")
	s.wantRecorded("echo 12:00:00")

	// A wrapped continuation row ending at the old right-prompt column keeps its text.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	wrapped := strings.Repeat("a", 38) + strings.Repeat("b", 29) + "12:00:00"
	s.out("\x1b[2K\r$ " + wrapped)
	s.wantRecorded(wrapped)

	// A command that reaches the old right prompt's column and spells the same
	// text there is the command's own.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	same := strings.Repeat("a", 27) + "12:00:00"
	s.out("\x1b[2K\r$ " + same)
	s.wantRecorded(same)

	// A wrapped row keeps matching text even when the cursor is back on it.
	s = newShell(t, 40)
	s.prompt("$ \x1b7\x1b[30G12:00:00\x1b8")
	s.send("\x1b[A")
	s.out("\x1b[2K\r$ " + strings.Repeat("a", 27) + "12:00:00   more\x1b[A\x1b[5G")
	s.wantRecorded(strings.Repeat("a", 27) + "12:00:00")
}

func TestAPromptOfSeveralLinesIsRead(t *testing.T) {
	s := newShell(t, 60)
	s.out("\r\n~/projects/motty on main")
	s.prompt("\r\n❯ ")
	s.typeEchoed("go test ./...")
	s.wantRecorded("go test ./...")
}

func TestAnOverlongCommandIsNotRecorded(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("$ ")
	long := "echo " + strings.Repeat("x", MaxCommand)
	for i := 0; i < len(long); i += 70 {
		s.typeEchoed(long[i:min(i+70, len(long))])
	}
	if command, ok := s.enter(); ok {
		t.Fatalf("a %d byte command was recorded: %.20q", len(command), command)
	}
}

func (s *shell) line() (string, bool) { return s.rec.Line(TermScreen{s.screen}) }

func (s *shell) linePrompt() (string, string, bool) {
	return s.rec.LinePrompt(TermScreen{s.screen})
}

func TestTheLineComesWithThePromptItWasTypedAfter(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("user@host:~$ ")
	if _, prompt, ok := s.linePrompt(); ok || prompt != "" {
		t.Fatalf("a line nobody has typed in yet is %q (%v)", prompt, ok)
	}
	s.typeEchoed("git s")
	line, prompt, ok := s.linePrompt()
	if !ok || line != "git s" || prompt != "user@host:~$" {
		t.Fatalf("line=%q prompt=%q ok=%v", line, prompt, ok)
	}

	// A prompt that wraps is one prompt: the continuation rows count too.
	s = newShell(t, 20)
	s.prompt("user@a-long-host:~/projects/x$ ")
	s.typeEchoed("ls")
	line, prompt, ok = s.linePrompt()
	if !ok || line != "ls" || prompt != "user@a-long-host:~/projects/x$" {
		t.Fatalf("wrapped prompt line=%q prompt=%q ok=%v", line, prompt, ok)
	}
}

func TestTheLineBeingTypedIsAvailableToSuggestFor(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("user@host:~$ ")
	if line, ok := s.line(); ok {
		t.Fatalf("a line nobody has typed in yet is %q", line)
	}
	s.typeEchoed("git ch")
	if line, ok := s.line(); !ok || line != "git ch" {
		t.Fatalf("line = %q, %v", line, ok)
	}
	// A line completed by the shell is read off the screen, not from the keys.
	s.send("\t")
	s.out("eckout")
	if line, ok := s.line(); !ok || line != "git checkout" {
		t.Fatalf("after completion line = %q, %v", line, ok)
	}
}

func TestNoLineIsOfferedWhereAnythingSecretOrNotTheShellsOwnCouldBe(t *testing.T) {
	s := newShell(t, 80)
	s.prompt("Enter: ")
	s.typeHidden("hunter2")
	if line, ok := s.line(); ok {
		t.Fatalf("a password nobody saw echoed is %q", line)
	}
	s = newShell(t, 80)
	s.prompt("[sudo] password for user: ")
	s.typeEchoed("abc")
	if line, ok := s.line(); ok {
		t.Fatalf("an answer to a password prompt is %q", line)
	}
	s = newShell(t, 80)
	s.prompt("$ ")
	s.typeEchoed(" ls")
	if line, ok := s.line(); ok {
		t.Fatalf("a line kept out of history on purpose is %q", line)
	}
	// The shell's own suggestion sits to the right of the cursor.
	s = newShell(t, 80)
	s.prompt("$ ")
	s.typeEchoed("git ")
	s.out("\x1b[90mstatus\x1b[0m\x1b[6D")
	if line, ok := s.line(); ok {
		t.Fatalf("with the shell suggesting, line = %q", line)
	}
	if line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen}); !ok || line != "git " {
		t.Fatalf("LineAllowingSuggestion() = %q, %v, want %q, true", line, ok, "git ")
	}
	if line, prompt, ok := s.rec.LinePromptAllowingSuggestion(TermScreen{s.screen}); !ok || line != "git " || prompt != "$" {
		t.Fatalf("LinePromptAllowingSuggestion() = %q, %q, %v, want %q, %q, true", line, prompt, ok, "git ", "$")
	}
	if !s.rec.ShellSuggestion(TermScreen{s.screen}) {
		t.Fatal("ShellSuggestion() = false while the shell paints its suggestion after the cursor")
	}
	// Moving left into normal text is still not at the end of the line.
	s.out("checkout\x1b[8D")
	if line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen}); ok {
		t.Fatalf("with normal text after cursor, LineAllowingSuggestion() = %q", line)
	}
	// A full-screen program owns the screen.
	s = newShell(t, 80)
	s.prompt("$ ")
	s.typeEchoed("vi")
	s.out("\x1b[?1049h")
	if line, ok := s.line(); ok {
		t.Fatalf("on the alternate screen line = %q", line)
	}
}

func TestARightHandPromptDoesNotHideTheLine(t *testing.T) {
	s := newShell(t, 40)
	s.out("\r\n$ " + strings.Repeat(" ", 28) + "12:30\x1b[3G")
	s.now += 300 * time.Millisecond
	s.typeEchoed("ls")
	if line, ok := s.line(); !ok || line != "ls" {
		t.Fatalf("with a right-hand prompt line = %q, %v", line, ok)
	}
	if s.rec.ShellSuggestion(TermScreen{s.screen}) {
		t.Fatal("a right-hand prompt was reported as the shell's inline suggestion")
	}
}

func TestCompletionWithGreySuggestionBeforeRightPrompt(t *testing.T) {
	const grey = "\x1b[90mt status --short\x1b[39m\x1b[16D"
	for _, tc := range []struct {
		name     string
		prompt   string
		typed    string
		keys     string
		redraw   string
		want     bool
		wantLine string
	}{
		{name: "default grey without shell integration", redraw: grey, want: true},
		{name: "dim grey", redraw: "\x1b[2mt status --short\x1b[22m\x1b[16D", want: true},
		{name: "indexed grey", redraw: "\x1b[38;5;242mt status --short\x1b[39m\x1b[16D", want: true},
		{name: "truecolor grey", redraw: "\x1b[38;2;128;128;128mt status --short\x1b[39m\x1b[16D", want: true},
		{name: "wide chars and combining marks", prompt: "你$ \x1b7\x1b[28G中e\u030112:00 \x1b8", typed: "echo 你", redraw: "\x1b[90m好\x1b[39m\x1b[2D", want: true, wantLine: "echo 你"},
		{name: "partially grey right prompt", prompt: "$ \x1b7\x1b[27G\x1b[90mat \x1b[39m12:00\x1b8", redraw: grey, want: true},
		{name: "all grey right prompt", prompt: "$ \x1b7\x1b[30G\x1b[90m12:00\x1b[39m\x1b8", redraw: grey, want: true},
		{name: "normal text before all grey right prompt", prompt: "$ \x1b7\x1b[30G\x1b[90m12:00\x1b[39m\x1b8", redraw: "test\x1b[4D"},
		{name: "normal text", redraw: "test\x1b[4D"},
		{name: "normal text after grey", redraw: grey + "\x1b[16C!\x1b[17D"},
		{name: "unreported custom color", redraw: "\x1b[31mtest\x1b[39m\x1b[4D"},
		{name: "changed right prompt", redraw: grey + "\x1b7\x1b[30G12:01\x1b8"},
		{name: "shifted right prompt", redraw: grey + "\x1b7\x1b[30G 12:00\x1b8"},
		{name: "after editing", keys: "\x1b[D", redraw: grey},
		{name: "echo does not match keys", keys: "t", redraw: grey},
		{name: "wrapped suggestion", redraw: "\x1b[90m" + strings.Repeat("x", 42) + "\x1b[39m\x1b[A\x1b[5G"},
		{name: "leading space", typed: " gi", redraw: grey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShell(t, 40)
			prompt := tc.prompt
			if prompt == "" {
				prompt = "$ \x1b7\x1b[30G12:00\x1b8"
			}
			typed := tc.typed
			if typed == "" {
				typed = "gi"
			}
			wantLine := tc.wantLine
			if wantLine == "" {
				wantLine = typed
			}
			s.prompt(prompt)
			s.typeEchoed(typed)
			screen := TermScreen{s.screen}
			if typed[0] != ' ' {
				if line, ok := s.rec.LineAllowingSuggestion(screen); !ok || line != wantLine {
					t.Fatalf("before redraw: line = %q, %v", line, ok)
				}
			}
			s.send(tc.keys)
			s.out(tc.redraw)
			if line, ok := s.rec.LineAllowingSuggestion(screen); ok != tc.want || ok && line != wantLine {
				t.Fatalf("after redraw: line = %q, %v, want visibility %v", line, ok, tc.want)
			}
			if s.rec.ShellSuggestion(screen) != tc.want {
				t.Fatalf("want shell suggestion %v", tc.want)
			}
			if _, ok := s.line(); ok {
				t.Fatal("inline completion would overlap the text after the cursor")
			}
		})
	}

	t.Run("clearing suggestion restores plain line", func(t *testing.T) {
		s := newShell(t, 40)
		s.prompt("$ \x1b7\x1b[30G12:00\x1b8")
		s.typeEchoed("gi")
		s.out(grey)
		screen := TermScreen{s.screen}
		if !s.rec.ShellSuggestion(screen) {
			t.Fatal("expected shell suggestion while grey suffix is visible")
		}
		s.out(strings.Repeat(" ", 16) + "\x1b[16D")
		if line, ok := s.line(); !ok || line != "gi" {
			t.Fatalf("after clearing grey suffix: line = %q, %v", line, ok)
		}
		if s.rec.ShellSuggestion(screen) {
			t.Fatal("did not expect shell suggestion after clearing grey suffix")
		}
	})

	t.Run("resized narrower than right prompt", func(t *testing.T) {
		s := newShell(t, 40)
		s.prompt("$ \x1b7\x1b[30G12:00\x1b8")
		s.typeEchoed("gi")
		s.out(grey)
		s.screen.Resize(20, 10)
		if line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen}); ok {
			t.Fatalf("after resize narrower than right prompt: line = %q, %v", line, ok)
		}
	})
}

func TestCompletionWithCustomZshSuggestionColor(t *testing.T) {
	const color = "\x1b[38;2;211;170;141m"
	for _, tc := range []struct {
		name        string
		redraw      string
		report      string
		paint       string
		foreign     bool
		unowned     bool
		rightPrompt bool
		moveCursor  bool
		want        bool
	}{
		{name: "custom color", redraw: color + " status\x1b[0m\x1b[7D", want: true},
		{name: "indexed palette color", redraw: color + " status\x1b[0m\x1b[7D", report: "240", paint: "\x1b[38;5;240m", want: true},
		{name: "with right prompt", redraw: color + " status\x1b[0m\x1b[7D", rightPrompt: true, want: true},
		{name: "wrapped suggestion", redraw: color + strings.Repeat("x", 42) + "\x1b[0m\x1b[A\x1b[6G", want: true},
		{name: "foreign report", redraw: color + " status\x1b[0m\x1b[7D", foreign: true},
		{name: "prompt not owned", redraw: color + " status\x1b[0m\x1b[7D", unowned: true},
		{name: "normal text after suggestion", redraw: color + " status\x1b[0m extra\x1b[13D"},
		{name: "cursor inside real text in suggestion color", redraw: color + " status\x1b[0m\x1b[7D", moveCursor: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShell(t, 40)
			s.screen.SetPromptToken("owner")
			token := "owner"
			if tc.foreign {
				token = "foreign"
			}
			report := tc.report
			if report == "" {
				report = "#d3aa8d"
			}
			s.out("\x1b]777;motty-suggestion;" + token + ";" + report + "\x07")
			prompt := "$ "
			if tc.rightPrompt {
				prompt += "\x1b7\x1b[30G12:00\x1b8"
			}
			s.prompt(prompt)
			if !tc.unowned {
				s.rec.SetPromptOwned(true)
			}
			s.typeEchoed("git")
			if line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen}); !ok || line != "git" {
				t.Fatalf("before suggestion redraw, line = %q, %v", line, ok)
			}
			if tc.moveCursor {
				s.send("\x1b[D")
			}
			redraw := tc.redraw
			if tc.paint != "" {
				redraw = tc.paint + strings.TrimPrefix(tc.redraw, color)
			}
			s.out(redraw)
			line, ok := s.rec.LineAllowingSuggestion(TermScreen{s.screen})
			if ok != tc.want || ok && line != "git" {
				t.Fatalf("LineAllowingSuggestion() = %q, %v, want visibility %v", line, ok, tc.want)
			}
			if line, ok := s.line(); ok {
				t.Fatalf("inline completion overlaps the shell suggestion at %q", line)
			}
			if got := s.rec.ShellSuggestion(TermScreen{s.screen}); got != tc.want {
				t.Fatalf("ShellSuggestion() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSuggestContinuesWithTheMostRecentCommandThatStartsTheSame(t *testing.T) {
	entries := []Entry{{Command: "git status"}, {Command: "git checkout main"}, {Command: "git checkout dev"}}
	if rest, ok := Suggest(entries, "git c"); !ok || rest != "heckout main" {
		t.Fatalf("rest = %q, %v", rest, ok)
	}
	if _, ok := Suggest(entries, "git status"); ok {
		t.Fatal("a command that is already complete has nothing to add")
	}
	if _, ok := Suggest(entries, "ls"); ok {
		t.Fatal("no command starts that way")
	}
	if _, ok := Suggest([]Entry{{Command: "mysql --password hunter2"}}, "mysql --password"); ok {
		t.Fatal("a line that reads like a secret was suggested for")
	}
}

func TestSuggestAllReturnsUpToMaxMatchesNewestFirst(t *testing.T) {
	entries := []Entry{{Command: "git status"}, {Command: "git checkout main"}, {Command: "git checkout dev"}, {Command: "git config"}}
	matches := SuggestAll(entries, "git c", 2)
	if len(matches) != 2 || matches[0] != "heckout main" || matches[1] != "heckout dev" {
		t.Fatalf("matches = %q", matches)
	}
	if got := SuggestAll(entries, "git c", 10); len(got) != 3 {
		t.Fatalf("without the cap every match returns, got %q", got)
	}
	if got := SuggestAll(entries, "git c", 0); got != nil {
		t.Fatalf("a zero cap returns nothing, got %q", got)
	}
	if got := SuggestAll(entries, "", 5); got != nil {
		t.Fatalf("an empty line returns nothing, got %q", got)
	}
	if got := SuggestAll([]Entry{{Command: "mysql --password hunter2"}}, "mysql --password", 5); got != nil {
		t.Fatal("a line that reads like a secret was suggested for")
	}
	if got := SuggestAll(entries, "git status", 5); got != nil {
		t.Fatal("a command that is already complete has nothing to add")
	}
}

func TestSubmittedEcho(t *testing.T) {
	const command = "echo 你好 world"
	s := newShell(t, 12)
	s.prompt("host$ ")
	at, _ := s.screen.CurrentLogical()
	s.rec.Submitted([]byte("\x1b[200~"+command+"\x1b[201~\r"), s.screen)
	for _, chunk := range []string{"echo ", "你好", " world", "\r"} {
		s.out(chunk)
		if got, _ := s.rec.SubmittedEcho(s.screen); got != "" {
			t.Fatalf("premature record %q", got)
		}
	}
	s.out("\n" + strings.Repeat("output\r\n", 20) + "host$ ")
	if got, line := s.rec.SubmittedEcho(s.screen); got != command || line != at {
		t.Fatalf("got %q at %d, want %q at %d", got, line, command, at)
	}
	if got, _ := s.rec.SubmittedEcho(s.screen); got != "" {
		t.Fatalf("recorded twice: %q", got)
	}
}

func TestSubmittedEchoRejectsUnverifiedInput(t *testing.T) {
	for _, tc := range []struct{ name, prompt, input, echo string }{
		{"silent", "host$ ", "hidden", "\r\nhidden"},
		{"partial", "host$ ", "hidden", "hid"},
		{"concealed", "host$ ", "hidden", "\x1b[8mhidden\x1b[0m"},
		{"password", "Password: ", "hidden", "hidden"},
		{"wrapped password", "Enter password now: ", "hidden", "hidden"},
		{"token", "host$ ", "TOKEN=value", "TOKEN=value"},
		{"space", "host$ ", " private", " private"},
		{"multiple", "host$ ", "abc\rdef", "abc"},
		{"changed prompt", "host$ ", "pwd", "\rother$ pwd"},
		{"reset", "host$ ", "pwd", "pwd"},
		{"interrupted", "host$ ", "pwd", "pwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShell(t, 14)
			s.prompt(tc.prompt)
			s.rec.Submitted([]byte(tc.input+"\r"), s.screen)
			switch tc.name {
			case "reset":
				s.rec.Reset()
			case "interrupted":
				s.send("x")
			}
			s.out(tc.echo + "\r\nhost$ ")
			if got, _ := s.rec.SubmittedEcho(s.screen); got != "" {
				t.Fatalf("recorded %q", got)
			}
		})
	}
}
