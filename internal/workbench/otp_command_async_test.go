package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"motty/internal/otp"
	"motty/internal/sshconn"
)

func savedCommandOTP(t *testing.T, state *State, command string) {
	t.Helper()
	if err := state.secrets.vault.Set(prodOTPName, "cmd:"+command); err != nil {
		t.Fatal(err)
	}
}

// A failed helper must not keep scheduling 1 ms retries and hiding the manual
// dialog. The prompt stays unanswered and hands over to the user instead.
func TestCommandOTPFailureOpensManualPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	state, known := otpState(t)
	savedCommandOTP(t, state, "sh -c 'exit 3'")
	conn := connect(t, state, known)
	askForCode(state, conn, 1, "Verification code: ")
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session.pendingCommandOTP == nil {
		t.Fatal("the command request did not start for the code prompt")
	}
	waitUntil(t, state, "manual code prompt after helper failure", func() bool {
		return state.modal == modalPassword
	})
	if len(conn.passwords) != 0 {
		t.Fatalf("a failed helper submitted %q", conn.passwords)
	}
	if session.pendingCommandOTP != nil || !session.commandOTPFailed() {
		t.Fatal("helper failure was not recorded for this prompt")
	}
	for range 3 {
		state.Wake()
	}
	if state.modal != modalPassword || session.pendingCommandOTP != nil {
		t.Fatal("the failed helper was requeued instead of leaving the manual dialog")
	}
}

func TestCommandOTPTimeoutOpensManualPrompt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	restore := otp.SetCommandTimeoutForTest(80 * time.Millisecond)
	t.Cleanup(restore)
	state, known := otpState(t)
	savedCommandOTP(t, state, "sleep 30")
	conn := connect(t, state, known)
	start := time.Now()
	askForCode(state, conn, 1, "Verification code: ")
	waitUntil(t, state, "manual code prompt after helper timeout", func() bool {
		return state.modal == modalPassword
	})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timed-out helper took %s to hand back control", elapsed)
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if len(conn.passwords) != 0 || session.pendingCommandOTP != nil || !session.commandOTPFailed() {
		t.Fatalf("timeout left passwords=%q pending=%v failed=%v", conn.passwords, session.pendingCommandOTP != nil, session.commandOTPFailed())
	}
}

// A combined password+OTP dialog must report a helper failure instead of
// staying open silently after the user submits it.
func TestCommandOTPDialogFailureShowsPasswordError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	state, known := otpState(t)
	editProduction(t, state)
	typeInto(state, hitDialogPassword, "hunter2")
	state.Click(hitDialogOTPSection)
	state.Click(hitDialogAppendTOTP)
	typeInto(state, hitDialogOTP, "cmd:sh -c 'exit 3'")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving the command seed failed: %s", state.dialogError)
	}
	conn := connect(t, state, known)
	askForCode(state, conn, 1, "Password & verification code: ")
	waitUntil(t, state, "manual password dialog after helper failure", func() bool {
		return state.modal == modalPassword
	})
	if state.passwordFields[0].String() == "" {
		typeInto(state, hitPasswordField, "hunter2")
	}
	state.Click(hitPasswordSubmit)
	waitUntil(t, state, "password dialog error after helper failure", func() bool {
		return state.passwordError != ""
	})
	if len(conn.passwords) != 0 || len(conn.answers) != 0 {
		t.Fatalf("helper failure submitted an answer: passwords=%q answers=%q", conn.passwords, conn.answers)
	}
}

// Opening a multi-question dialog may prefill a local TOTP, but it must not
// run a cmd: helper before the user chooses to submit.
func TestCommandOTPNotRunBeforePasswordDialogSubmit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	state, known := otpState(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	script := filepath.Join(dir, "code.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho ran > "+marker+"\nprintf 123456\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	savedCommandOTP(t, state, script)
	conn := connect(t, state, known)
	conn.set(func(status *sshconn.Status) {
		status.Phase, status.Attempt, status.Round = sshconn.PhasePasswordPrompt, 1, 1
		status.Questions = []sshconn.Question{{Text: "Password: ", Secret: true}, {Text: "Verification code: ", Secret: true}}
		status.Endpoint = sshconn.Endpoint{Host: "prod.example.com", Port: 22, User: "deploy"}
	})
	state.Wake()
	if state.modal != modalPassword {
		t.Fatalf("multi-question dialog did not open: modal %v", state.modal)
	}
	if state.pendingDialogOTP != nil {
		t.Fatal("opening the dialog started a command OTP")
	}
	time.Sleep(150 * time.Millisecond)
	state.Wake()
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command helper ran before the dialog was submitted")
	}
	if strings.TrimSpace(state.passwordFields[1].String()) != "" {
		t.Fatal("the command OTP was prefetched into the dialog")
	}
}

// A result that belongs to the request's previous 30-second window must not be
// submitted. A fresh request for the new window produces the code that is sent.
func TestCommandOTPStaleWindowResultIsNotSubmitted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	world, options := newWorld(t)
	now := time.Unix(59, 0)
	options.WallNow = func() time.Time { return now }
	state := newTestState(t, options)
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	script := filepath.Join(dir, "code.sh")
	body := "#!/bin/sh\nn=$(cat " + count + " 2>/dev/null || echo 0)\nn=$((n+1))\necho $n > " + count + "\nsleep 0.1\nif [ $n = 1 ]; then printf 111111; else printf 222222; fi\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	savedCommandOTP(t, state, script)
	conn := connect(t, state, world)
	askForCode(state, conn, 1, "Verification code:")
	time.Sleep(180 * time.Millisecond)
	now = time.Unix(61, 0)
	waitUntil(t, state, "new-window code submission", func() bool { return len(conn.passwords) > 0 })
	if got := conn.passwords[0]; got != "222222" {
		t.Fatalf("submitted %q, want the new-window code 222222", got)
	}
}

// A helper request belongs to the prompt that started it. When that prompt is
// replaced, its late result must not answer the new connection state.
func TestPendingPromptCommandOTPIsDroppedWhenPromptChanges(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	state, known := otpState(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "code.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 0.2\nprintf 111111\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	savedCommandOTP(t, state, script)
	conn := connect(t, state, known)
	askForCode(state, conn, 1, "Verification code:")
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if session.pendingCommandOTP == nil {
		t.Fatal("the command request did not start")
	}
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseAuthenticating })
	state.Wake()
	if session.pendingCommandOTP != nil {
		t.Fatal("prompt change did not drop the pending command request")
	}
	time.Sleep(250 * time.Millisecond)
	state.Wake()
	if len(conn.passwords) != 0 {
		t.Fatalf("a stale prompt's helper submitted %q", conn.passwords)
	}
}

// A command OTP must reserve the same account window as a TOTP: a second tab
// sharing the command secret waits instead of typing the same code again.
func TestCommandOTPReservesTheSharedCodeWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	state, advance := totpTerminals(t)
	state.autofillRules.rules[0].SkipConfirm = true
	dir := t.TempDir()
	script := filepath.Join(dir, "code.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 0.05\nprintf shared-token\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := state.secrets.vault.Set(otpName(state.sessions[i].host), "cmd:sh "+script); err != nil {
			t.Fatal(err)
		}
		state.sessions[i].term.screen.Write([]byte("\r\nCode:"))
		state.sessions[i].term.autofill.Retry(state.now())
		state.scanAutofill(&state.sessions[i])
	}
	deadline := time.Now().Add(2 * time.Second)
	for state.sessions[0].term.shell.(*fakeShell).typed() == "" && time.Now().Before(deadline) {
		advance(10 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if got := state.sessions[0].term.shell.(*fakeShell).typed(); got != "shared-token\r" {
		t.Fatalf("first tab typed %q", got)
	}
	if got := state.sessions[1].term.shell.(*fakeShell).typed(); got != "" || state.sessions[1].term.totpWait == nil {
		t.Fatalf("second tab typed %q or did not wait (wait=%v)", got, state.sessions[1].term.totpWait != nil)
	}
}
