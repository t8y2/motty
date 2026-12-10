package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/term"
)

const testADBReporterPath = adbReporterPrefix + "TEST"

func TestADBStartupOpensOffWindowThread(t *testing.T) {
	var opener slowShellOpener = &adbConn{}
	if !opener.opensShellSlowly() {
		t.Fatal("ADB must open off window thread")
	}
}

func TestADBSFTPStartUsesTheShellDirectory(t *testing.T) {
	state := &State{}
	reported := &Session{term: &terminal{reportedDirectory: term.Cwd{Path: "/sdcard"}}}
	if got := state.adbSFTPStart(reported, "/old"); got != "/sdcard" {
		t.Fatalf("reported directory = %q, want /sdcard", got)
	}

	screen := term.New(80, 24, 0)
	screen.Write([]byte("\x1b]7;file://localhost/storage/emulated/0\x07"))
	working := &Session{term: &terminal{screen: screen, reportedDirectory: term.Cwd{Path: "/old"}}}
	if got := state.adbSFTPStart(working, "/old"); got != "/old" {
		t.Fatalf("screen directory = %q, want last verified /old", got)
	}

	if got := state.adbSFTPStart(nil, "/old"); got != "/old" {
		t.Fatalf("nil session = %q, want the fallback", got)
	}
	if got := state.adbSFTPStart(&Session{term: &terminal{reportedDirectory: term.Cwd{Path: "relative"}}}, "/old"); got != "/old" {
		t.Fatalf("relative report = %q, want the fallback", got)
	}
}

func TestADBSFTPStartRespectsFollowOff(t *testing.T) {
	state := &State{sftpFollowOff: true}
	screen := term.New(80, 24, 0)
	screen.Write([]byte("\x1b]7;file://localhost/sdcard\a"))
	session := &Session{term: &terminal{screen: screen, reportedDirectory: term.Cwd{Path: "/sdcard"}}}
	if got := state.adbSFTPStart(session, "/remembered"); got != "/remembered" {
		t.Fatalf("start = %q", got)
	}
}

func TestADBDirectoryFollowCoalescesWhileFilesBusy(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	session.host.Protocol = protocolADB
	view := session.files
	view.busy = true
	fake.shell(t).say(adbDirectoryReport(session.term.folderToken, "/skip") + adbDirectoryReport(session.term.folderToken, "/home/test/docs"))
	state.Wake()
	if view.path != "/home/test" {
		t.Fatalf("busy panel moved to %q", view.path)
	}
	view.busy = false
	state.Wake()
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	fake.shell(t).say(adbDirectoryReport(session.term.folderToken, "/home/test/docs"))
	state.Wake()
	if view.busy {
		t.Fatal("repeated prompt started another listing")
	}
}

func TestADBDirectoryFollowAfterSubmittingInSameDirectory(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	session.host.Protocol = protocolADB
	shell := fake.shell(t)
	report := adbDirectoryReport(session.term.folderToken, "/home/test/docs")
	shell.say(report)
	state.Wake()
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	state.navigateSFTPDirectory(session.files, "/home/test")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	shell.say(report)
	state.Wake()
	if session.files.path != "/home/test" || session.files.busy {
		t.Fatal("a prompt redraw undid manual browsing")
	}
	if !session.term.sendInput([]byte("cd /home/test/docs\r"), false, true) {
		t.Fatal("shell rejected cd")
	}
	shell.say(report)
	state.Wake()
	if session.files.path != "/home/test" || session.files.busy {
		t.Fatal("redrawn prompt consumed the submitted command")
	}
	shell.say(strings.Replace(report, ";/home/test/docs;file:", ";2;file:", 1))
	state.Wake()
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
}

type adbStartupFake struct {
	Shell
	chunks [][]byte
	writes []string
	reject bool
	done   chan struct{}
}

func (fake *adbStartupFake) Drain(dst []byte) []byte {
	if len(fake.chunks) == 0 {
		return dst
	}
	dst = append(dst, fake.chunks[0]...)
	fake.chunks = fake.chunks[1:]
	return dst
}
func (fake *adbStartupFake) Write(p []byte) bool {
	if fake.reject {
		return false
	}
	fake.writes = append(fake.writes, string(p))
	return true
}
func (*adbStartupFake) Close() {}

func (fake *adbStartupFake) Done() <-chan struct{} { return fake.done }

func TestADBStartupBoundsAndRetriesInput(t *testing.T) {
	fake := &adbStartupFake{reject: true}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	if !shell.Write(make([]byte, 4<<20)) || shell.Write([]byte("overflow")) {
		t.Fatal("startup queue is not bounded")
	}
	shell.mu.Lock()
	shell.release()
	if len(shell.pending) != 4<<20 {
		t.Fatal("rejected input was lost")
	}
	shell.mu.Unlock()
	shell.mu.Lock()
	fake.reject = false
	shell.release()
	shell.mu.Unlock()
	if len(shell.pending) != 0 {
		t.Fatal("accepted input retained")
	}
	shell.Close()
	fake = &adbStartupFake{reject: true}
	shell = newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("first"))
	shell.mu.Lock()
	shell.release()
	shell.mu.Unlock()
	shell.Write([]byte("second"))
	shell.mu.Lock()
	fake.reject = false
	shell.release()
	shell.mu.Unlock()
	if got := strings.Join(fake.writes[len(fake.writes)-1:], ""); got != "firstsecond" {
		t.Fatalf("input order=%q", got)
	}
}

func TestADBProtocolRepliesBypassStartup(t *testing.T) {
	fake := &adbStartupFake{}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("pwd\n"))
	terminal := &terminal{shell: shell}
	if !terminal.answerQuery([]byte("\x1b[?62c")) {
		t.Fatal("protocol reply rejected")
	}
	if len(fake.writes) != 1 || fake.writes[0] != "\x1b[?62c" {
		t.Fatalf("protocol writes=%q", fake.writes)
	}
	if string(shell.pending) != "pwd\n" {
		t.Fatal("user input escaped")
	}
}

func sendADBStartup(t *testing.T, shell *adbStartupShell) {
	t.Helper()
	if shell.promptAt.IsZero() {
		t.Fatal("native prompt was not recognized")
	}
	shell.promptAt = time.Now().Add(-time.Millisecond)
	shell.Drain(nil)
	if !shell.sent {
		t.Fatal("startup command was not sent")
	}
}

func settleADBReady(fake *adbStartupFake, shell *adbStartupShell, token string) {
	fake.chunks = [][]byte{[]byte(adbDirectoryReport(token, "/"))}
	shell.Drain(nil)
}

func TestADBWaitsForShellOwnedReadinessMarker(t *testing.T) {
	for _, chunks := range [][]string{
		{"Welcome!\r\n", "More welcome text\r\n", "dev:", "/ ", "# "},
		{"dev:", "/ ", "$ "},
		{"\x1b[32mdev:/", " #\x1b[0m "},
	} {
		fake := &adbStartupFake{}
		shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
		shell.Write([]byte("pwd\n"))
		for index, chunk := range chunks {
			fake.chunks = [][]byte{[]byte(chunk)}
			shell.Drain(nil)
			if len(fake.writes) != 0 {
				t.Fatalf("input released by banner or prompt fragment %d", index)
			}
		}
		sendADBStartup(t, shell)
		settleADBReady(fake, shell, "test-token")
		if len(fake.writes) != 2 || fake.writes[1] != "pwd\n" {
			t.Fatalf("released writes=%q", fake.writes)
		}
		shell.Close()
	}
}

func adbDirectoryReport(token, path string) string {
	return "\x1b]777;motty-cwd;" + token + ";" + path + ";file://localhost" + path + "\a"
}

func TestADBIgnoresDirectoryReportsFromProgramsAndNestedShells(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	session.host.Protocol = protocolADB
	terminal := fake.shell(t)
	terminal.say("\x1b]7;file://localhost/program\a")
	state.Wake()
	if got := state.adbSFTPStart(session, "/remembered"); got != "/remembered" {
		t.Fatalf("unverified initial report selected %q", got)
	}
	terminal.say(adbDirectoryReport(session.term.folderToken, "/home/test/docs"))
	state.Wake()
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	terminal.say("\x1b]7;file://localhost/program\a" + adbDirectoryReport("nested-token", "/nested"))
	state.Wake()
	if got := state.adbSFTPStart(session, "/remembered"); got != "/home/test/docs" || session.files.path != got || session.files.busy {
		t.Fatalf("unverified report moved files: start=%q current=%q busy=%v", got, session.files.path, session.files.busy)
	}
	terminal.say(adbDirectoryReport(session.term.folderToken, "/home/test"))
	state.Wake()
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
}

func TestADBStartupHoldsInputUntilVerifiedReport(t *testing.T) {
	fake := &adbStartupFake{chunks: [][]byte{[]byte("device:/ # ")}}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("first"))
	shell.Drain(nil)
	sendADBStartup(t, shell)
	shell.mu.Lock()
	ready, writes := shell.ready, len(fake.writes)
	shell.mu.Unlock()
	if ready || writes != 1 {
		t.Fatal("startup released before the shell marker")
	}
	shell.Write([]byte("second"))
	fake.chunks = [][]byte{[]byte(adbDirectoryReport("wrong", "/"))}
	shell.Drain(nil)
	if len(fake.writes) != 1 {
		t.Fatalf("wrong token released input: %q", fake.writes)
	}
	fake.chunks = [][]byte{[]byte(adbDirectoryReport("test-token", "/"))}
	shell.Drain(nil)
	if len(fake.writes) != 2 || fake.writes[1] != "firstsecond" {
		t.Fatalf("writes = %q", fake.writes)
	}
}

func TestADBCustomPromptIdleFallbackReleasesInput(t *testing.T) {
	fake := &adbStartupFake{chunks: [][]byte{[]byte("custom prompt> ")}}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("queued"))
	shell.Drain(nil)
	if len(fake.writes) != 0 {
		t.Fatal("custom prompt triggered startup")
	}
	shell.Write([]byte("pwd\n"))
	shell.mu.Lock()
	shell.idleAt = time.Now().Add(-time.Millisecond)
	shell.mu.Unlock()
	shell.Drain(nil)
	shell.mu.Lock()
	ready := shell.ready
	shell.mu.Unlock()
	if !ready {
		t.Fatal("custom prompt did not fall back to plain input")
	}
	if got := strings.Join(fake.writes, ""); got != "queuedpwd\n" {
		t.Fatalf("queued input was not released: %q", fake.writes)
	}
}

func TestADBStartupRetriesWithoutFurtherOutput(t *testing.T) {
	fake := &adbStartupFake{reject: true}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("first"))
	shell.mu.Lock()
	shell.release()
	shell.mu.Unlock()
	shell.Write([]byte("second"))
	shell.mu.Lock()
	fake.reject = false
	shell.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		shell.mu.Lock()
		received := strings.Join(fake.writes, "")
		shell.mu.Unlock()
		if received == "firstsecond" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("input was lost or reordered after rejection")
}

func TestADBStartupStopsRetryingEndedShell(t *testing.T) {
	fake := &adbStartupFake{reject: true, done: make(chan struct{})}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("pending"))
	close(fake.done)
	shell.mu.Lock()
	shell.release()
	pending := len(shell.pending)
	shell.mu.Unlock()
	if pending != 0 || len(fake.writes) != 0 {
		t.Fatal("ended shell retained input or attempted a write")
	}
}

func TestADBBannerMatchingPromptDoesNotReleaseInput(t *testing.T) {
	fake := &adbStartupFake{chunks: [][]byte{[]byte("device:/ # "), []byte("\r\nWelcome banner continues\r\n"), []byte("device:/ # ")}}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("queued"))
	shell.Drain(nil)
	shell.Drain(nil)
	if len(fake.writes) != 0 {
		t.Fatal("prompt-shaped banner released input")
	}
	shell.Drain(nil)
	if len(fake.writes) != 0 {
		t.Fatal("prompt-shaped banner released input")
	}
	sendADBStartup(t, shell)
	settleADBReady(fake, shell, "test-token")
	if len(fake.writes) != 2 || fake.writes[1] != "queued" {
		t.Fatalf("marker did not release input: %q", fake.writes)
	}
}

func TestADBRecordingRedactsFragmentedToken(t *testing.T) {
	const token = "test-token"
	const prefix = "device output\x1b]777;motty-cwd;"
	const suffix = ";1;file://localhost/\a"
	report := prefix + token + suffix
	for split := 0; split <= len(report); split++ {
		first, tail := redactADBRecording([]byte(report[:split]), nil, token)
		second, tail := redactADBRecording([]byte(report[split:]), tail, token)
		if got := string(first) + string(second); got != prefix+"[redacted]"+suffix || len(tail) != 0 {
			t.Fatalf("split %d: recording = %q, tail = %q", split, got, tail)
		}
	}
	if strings.Contains(adbStartup(testADBReporterPath), token) {
		t.Fatal("startup command contains token")
	}
}

func TestADBRecordingPreservesOrdinaryOutputEndingInTokenPrefix(t *testing.T) {
	const token = "test-token"
	for _, output := range []string{"device output tes", "device output test-token"} {
		safe, tail := redactADBRecording([]byte(output), nil, token)
		if string(safe) != output || len(tail) != 0 {
			t.Fatalf("output %q: recording = %q, tail = %q", output, safe, tail)
		}
	}
}

func TestADBDisconnectRedactsFinalRecordingOutput(t *testing.T) {
	for _, split := range []bool{false, true} {
		name := "complete"
		if split {
			name = "fragmented"
		}
		t.Run(name, func(t *testing.T) {
			state, session, fake, _ := openTestSFTP(t)
			session.host.Protocol = protocolADB
			session.term.recording.start(state.now())
			token := session.term.folderToken
			prefix := "last output\r\n\x1b]777;motty-cwd;"
			suffix := ";1;file://localhost/data\a"
			final := prefix + token + suffix
			if split {
				cut := len(prefix) + len(token)/2
				state.recordShellOutput(session, []byte(final[:cut]))
				final = final[cut:]
			}
			fake.shell(t).say(final)
			state.closeDisconnectedShell(session)
			var recorded strings.Builder
			for _, event := range session.term.recording.events {
				if event.direction == terminalRecordingOutput {
					recorded.Write(event.data)
				}
			}
			if got, want := recorded.String(), prefix+"[redacted]"+suffix; got != want {
				t.Fatalf("recorded output = %q, want %q", got, want)
			}
		})
	}
}

func TestADBStartupIdleFallbackReleasesQueuedInput(t *testing.T) {
	fake := &adbStartupFake{}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("pwd\n"))
	shell.mu.Lock()
	shell.idleAt = time.Now().Add(-time.Millisecond)
	shell.mu.Unlock()
	shell.Drain(nil)
	shell.mu.Lock()
	ready, pending := shell.ready, len(shell.pending)
	shell.mu.Unlock()
	if !ready || pending != 0 {
		t.Fatalf("idle shell did not fall back: ready=%v pending=%d", ready, pending)
	}
	if got := strings.Join(fake.writes, ""); got != "pwd\n" {
		t.Fatalf("queued input was not released: %q", fake.writes)
	}
}

func TestADBStartupOutputResetsTheIdleFallback(t *testing.T) {
	fake := &adbStartupFake{}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("pwd\n"))
	shell.mu.Lock()
	shell.idleAt = time.Now().Add(-time.Millisecond)
	shell.mu.Unlock()
	fake.chunks = [][]byte{[]byte("device banner without a prompt\r\n")}
	shell.Drain(nil)
	shell.mu.Lock()
	ready, idleAt := shell.ready, shell.idleAt
	shell.mu.Unlock()
	if ready || !idleAt.After(time.Now()) {
		t.Fatal("output did not postpone the idle fallback")
	}
	if len(fake.writes) != 0 {
		t.Fatalf("input escaped after output: %q", fake.writes)
	}
}

func TestADBStartupSentIdleFallbackReleasesInput(t *testing.T) {
	fake := &adbStartupFake{chunks: [][]byte{[]byte("device:/ # ")}}
	shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
	defer shell.Close()
	shell.Write([]byte("queued"))
	shell.Drain(nil)
	sendADBStartup(t, shell)
	shell.Write([]byte("second"))
	shell.mu.Lock()
	shell.idleAt = time.Now().Add(-time.Millisecond)
	shell.mu.Unlock()
	shell.Drain(nil)
	shell.mu.Lock()
	ready, plain := shell.ready, shell.plainShell
	shell.mu.Unlock()
	if !ready || !plain {
		t.Fatalf("sent shell did not fall back: ready=%v plain=%v", ready, plain)
	}
	if !strings.Contains(strings.Join(fake.writes, ""), "queuedsecond") {
		t.Fatalf("queued input was not released: %q", fake.writes)
	}
	if shell.directoryFollowing() {
		t.Fatal("fallback shell still follows directories")
	}
}

func TestADBStartupFallbackStopsDirectoryFollowing(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	session.host.Protocol = protocolADB
	previous := session.term.shell
	shell := &adbStartupShell{Shell: previous, ready: true, plainShell: true}
	session.term.shell = shell
	defer func() { session.term.shell = previous }()
	before := session.files.path
	fake.shell(t).say(adbDirectoryReport(session.term.folderToken, "/home/test/docs"))
	state.Wake()
	if session.files.path != before {
		t.Fatalf("fallback shell moved the panel to %q", session.files.path)
	}
}
