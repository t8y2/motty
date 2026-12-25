package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/autofill"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/vault"
	layoutcore "motty/internal/workspace"
)

func totpTerminals(t *testing.T) (*State, func(time.Duration)) {
	t.Helper()
	s := &State{messages: i18n.For(i18n.English), cellWidth: 8, cellHeight: 16, viewport: gfx.Size{Width: 800, Height: 500}}
	var elapsed time.Duration
	s.options.Now = func() time.Duration { return elapsed }
	s.options.WallNow = func() time.Time { return time.Unix(59, 0).Add(elapsed) }
	s.restoreAutofill(savedState{Autofill: []savedAutofill{
		{ID: "otp", Name: "Code", Pattern: "^Code:", Send: "otp", Enabled: true, Enter: true, WaitForTOTP: true},
		{ID: "a", Name: "Select A", Pattern: "^Select:", Send: "text", Enabled: true, Enter: true, Scope: []string{"A"}},
		{ID: "b", Name: "Select B", Pattern: "^Select:", Send: "text", Enabled: true, Enter: true, Scope: []string{"B"}},
	}})
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	s.secrets.vault = v
	changes := []vault.Change{{Name: autofillSecretName(s.autofillRules.rules[1]), Value: "1"}, {Name: autofillSecretName(s.autofillRules.rules[2]), Value: "2"}}
	for i, label := range []string{"A", "B", "C"} {
		host := Host{CatalogID: label, Label: label, Protocol: protocolSSH}
		a := Session{ID: uint32(i + 1), host: host, endpoint: sshconn.Endpoint{Host: "gateway", Port: 22, User: "tester"}, term: newTerminal(80, 8)}
		a.term.shell = &fakeShell{}
		s.sessions = append(s.sessions, a)
		changes = append(changes, vault.Change{Name: otpName(host), Value: "otpauth://totp/" + label + "?secret=" + testOTPSeed})
	}
	if err := v.Apply(changes); err != nil {
		t.Fatal(err)
	}
	s.fitTerminals()
	return s, func(d time.Duration) {
		elapsed += d
		s.Wake()
	}
}

func confirmRule(t *testing.T, s *State, i int, line, id string) {
	t.Helper()
	a := &s.sessions[i]
	a.term.screen.Write([]byte("\r\n" + line))
	a.term.autofill.Retry(s.now())
	s.scanAutofill(a)
	if s.modal != modalAutofillConfirm || s.autofillRules.ask.rule.ID != id {
		t.Fatalf("expected confirmation for %s", id)
	}
	s.clickAutofillConfirm(hitAutofillAllow)
}

func TestAutofillTOTPWaitAcrossHosts(t *testing.T) {
	s, advance := totpTerminals(t)
	var delay time.Duration
	s.options.PostAfter = func(d time.Duration, _ func()) func() { delay = d; return func() {} }
	confirmRule(t, s, 0, "Code:", "otp")
	confirmRule(t, s, 0, "Select:", "a")
	confirmRule(t, s, 1, "Code:", "otp")
	confirmRule(t, s, 2, "Code:", "otp")
	a, b, c := s.sessions[0].term, s.sessions[1].term, s.sessions[2].term
	if c.totpWait == nil || s.totpWaitLabel(c.totpWait, time.Second) != "Next code in 1s · Cancel" {
		t.Fatal("countdown should report the next period without promising a send")
	}
	advance(999 * time.Millisecond)
	if delay != time.Second || a.shell.(*fakeShell).typed() != testOTPCode+"\r1\r" || b.shell.(*fakeShell).typed() != "" || c.shell.(*fakeShell).typed() != "" {
		t.Fatal("the first time step must be used only by A")
	}
	advance(time.Millisecond)
	confirmRule(t, s, 1, "Select:", "b")
	if b.shell.(*fakeShell).typed() != "359152\r2\r" || c.shell.(*fakeShell).typed() != "" || delay != 30*time.Second {
		t.Fatal("B should select its own asset and C should wait for a third step")
	}
	if c.totpWait == nil || s.totpWaitLabel(c.totpWait, delay) != "Code used by another session · Next in 30s · Cancel" {
		t.Fatal("missing explanation for another period of waiting")
	}
	advance(30 * time.Second)
	if c.shell.(*fakeShell).typed() != "969429\r" || c.totpWait != nil {
		t.Fatal("C did not send exactly once")
	}
}

func TestAutofillTOTPWaitCanceled(t *testing.T) {
	for _, reason := range []string{"button", "input", "prompt", "disabled", "credential", "endpoint", "disconnect", "replacement shell"} {
		t.Run(reason, func(t *testing.T) {
			s, advance := totpTerminals(t)
			confirmRule(t, s, 0, "Code:", "otp")
			confirmRule(t, s, 1, "Code:", "otp")
			a := &s.sessions[1]
			term := a.term
			if term.totpWait == nil {
				t.Fatal("not waiting")
			}
			want := ""
			switch reason {
			case "button":
				s.clickCancelTOTPWait(hitCancelTOTPWait.At(int(a.ID)))
			case "input":
				term.sendRawInput([]byte("x\r"))
				want = "x\r"
			case "prompt":
				term.screen.Write([]byte("\r\nExpired\r\nCode:"))
			case "disabled":
				s.autofillRules.rules[0].Enabled = false
				s.refreshAutofillArmed()
			case "credential":
				if err := s.secrets.vault.Set(otpName(a.host), "MFRGGZDFMZTWQ2LKNNWG23TPOI"); err != nil {
					t.Fatal(err)
				}
			case "endpoint":
				a.endpoint.User = "other"
			case "replacement shell":
				term.shell = &fakeShell{}
			case "disconnect":
				a.disconnected = true
			}
			advance(time.Second)
			if term.totpWait != nil || term.shell.(*fakeShell).typed() != want {
				t.Fatal("stale OTP sent or still pending")
			}
		})
	}
}

func TestAutofillTOTPWaitOptIn(t *testing.T) {
	s, _ := totpTerminals(t)
	var original savedState
	s.saveAutofillRules(&original)
	s.restoreAutofill(original)
	if !s.autofillRules.rules[0].WaitForTOTP {
		t.Fatal("lost TOTP preference")
	}

	s.openAutofillDialog(s.autofillRules.rules[0])
	s.clickAutofillDialog(hitAutofillWaitForTOTP)
	s.clickAutofillDialog(hitAutofillSubmit)
	var saved savedState
	s.saveAutofillRules(&saved)
	s.restoreAutofill(saved)
	for i := range 2 {
		confirmRule(t, s, i, "Code:", "otp")
		if s.sessions[i].term.shell.(*fakeShell).typed() != testOTPCode+"\r" {
			t.Fatal("disabled rule delayed a code")
		}
	}
}

func TestAutofillTOTPWaitIsolation(t *testing.T) {
	for _, reason := range []string{"different user", "different seed", "failed write", "HOTP"} {
		t.Run(reason, func(t *testing.T) {
			s, _ := totpTerminals(t)
			a, b := &s.sessions[0], &s.sessions[1]
			switch reason {
			case "different user":
				b.endpoint.User = "other"
			case "different seed":
				if err := s.secrets.vault.Set(otpName(b.host), "MFRGGZDFMZTWQ2LKNNWG23TPOI"); err != nil {
					t.Fatal(err)
				}
			case "failed write":
				a.term.shell.(*fakeShell).refuse = true
			case "HOTP":
				for _, session := range []*Session{a, b} {
					if err := s.secrets.vault.Set(otpName(session.host), "otpauth://hotp/test?counter=1&secret="+testOTPSeed); err != nil {
						t.Fatal(err)
					}
				}
			}
			confirmRule(t, s, 0, "Code:", "otp")
			confirmRule(t, s, 1, "Code:", "otp")
			if b.term.totpWait != nil || b.term.shell.(*fakeShell).typed() == "" {
				t.Fatal("unrelated or unsent code caused a delay")
			}
		})
	}
}

func TestAutofillTOTPWaitRedraw(t *testing.T) {
	for _, action := range []string{"cancel", "rejected", "prompt changed"} {
		t.Run(action, func(t *testing.T) {
			s, advance := totpTerminals(t)
			confirmRule(t, s, 0, "Code:", "otp")
			confirmRule(t, s, 1, "Code: 20s", "otp")
			b := &s.sessions[1]
			sh := b.term.shell.(*fakeShell)
			want := ""
			switch action {
			case "cancel":
				s.clickCancelTOTPWait(hitCancelTOTPWait.At(int(b.ID)))
			case "rejected":
				advance(time.Second)
				want = "359152\r"
				sh.say("\r\nInvalid code\r\n")
				advance(0)
				advance(autofill.Pause)
			}
			sh.say("\rCode: 19s")
			advance(0)
			advance(autofill.Pause)
			if b.term.totpWait != nil || s.modal != modalNone {
				t.Fatal("redraw restarted the challenge")
			}
			advance(time.Minute)
			if got := sh.typed(); got != want {
				t.Fatalf("sent %q after redraw, want %q", got, want)
			}
		})
	}
}

func TestAutofillTOTPWaitLoginCommand(t *testing.T) {
	s, advance := totpTerminals(t)
	confirmRule(t, s, 0, "Code:", "otp")
	b := s.sessions[1].term
	sh := b.shell.(*fakeShell)
	b.login.arm("hostname")
	var wake func()
	s.options.PostAfter = func(_ time.Duration, f func()) func() { wake = f; return func() {} }
	sh.say("Code:")
	advance(0)
	advance(autofill.Pause)
	advance(loginCommandQuiet)
	if s.modal != modalAutofillConfirm || sh.typed() != "" {
		t.Fatal("login command ran while asking for confirmation")
	}
	s.clickAutofillConfirm(hitAutofillAllow)
	advance(loginCommandQuiet)
	if wake == nil || b.totpWait == nil || sh.typed() != "" {
		t.Fatal("login command ran during the countdown")
	}
	// Fire the scheduled wake at the period boundary, without a paint.
	now := time.Second
	s.options.Now = func() time.Duration { return now }
	s.options.WallNow = func() time.Time { return time.Unix(59, 0).Add(now) }
	wake()
	s.Wake()
	if got := sh.typed(); got != "359152\r" {
		t.Fatalf("input before the next prompt = %q", got)
	}
	settle := func(output string) {
		sh.say(output)
		s.Wake()
		now += loginCommandQuiet
		s.Wake()
	}
	for _, output := range []string{"\r\n", "Verifying...", "\r\nWelcome\r\n"} {
		settle(output)
		if got := sh.typed(); got != "359152\r" {
			t.Fatalf("login command sent during verification after %q: %q", output, got)
		}
	}
	settle("Select:")
	if s.modal != modalAutofillConfirm || sh.typed() != "359152\r" {
		t.Fatal("login command ran at the asset menu")
	}
	s.clickAutofillConfirm(hitAutofillAllow)
	settle("\r\nConnecting...")
	if got := sh.typed(); got != "359152\r2\r" {
		t.Fatalf("login command sent before entering B: %q", got)
	}
	settle("\r\nuser@B:~$ ")
	if got := sh.typed(); got != "359152\r2\rhostname\r" {
		t.Fatalf("login sequence = %q", got)
	}
}

func TestAutofillSelectionBeforeLoginCommand(t *testing.T) {
	for _, test := range []struct{ name, pattern, prompt string }{
		{"shell", "", "user@B:~$ "},
		{"configured", "^Device ready>", "Device ready> "},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, advance := totpTerminals(t)
			b := s.sessions[1].term
			b.login.arm("hostname")
			b.login.prompt = compileLoginPrompt(test.pattern)
			sh := b.shell.(*fakeShell)
			settle := func(line string) {
				sh.say("\r\n" + line)
				advance(0)
				advance(loginCommandQuiet)
			}
			// The first rule can be a text rule, with no OTP challenge at all.
			settle("Select:")
			if s.modal != modalAutofillConfirm || sh.typed() != "" {
				t.Fatal("login command reached the initial selection menu")
			}
			s.clickAutofillConfirm(hitAutofillAllow)
			settle("Checking access...")
			if test.pattern != "" {
				settle("user@jump:~$ ")
			}
			if got := sh.typed(); got != "2\r" {
				t.Fatalf("input before reaching the selected asset = %q", got)
			}
			settle(test.prompt)
			if got := sh.typed(); got != "2\rhostname\r" {
				t.Fatalf("input after reaching the selected asset = %q", got)
			}
		})
	}
}

func TestAutofillTOTPWaitScrollback(t *testing.T) {
	s, advance := totpTerminals(t)
	confirmRule(t, s, 0, "Code:", "otp")
	b := s.sessions[1].term
	b.screen.Write([]byte(strings.Repeat("banner\r\n", 64)))
	confirmRule(t, s, 1, "Code:", "otp")
	if !b.screen.Scroll(8) || !b.scrolledBack() {
		t.Fatal("expected history above the live prompt")
	}
	advance(time.Second)
	if got := b.shell.(*fakeShell).typed(); got != "359152\r" || !b.scrolledBack() {
		t.Fatalf("input while reading history = %q, view offset = %d", got, b.screen.ViewOffset())
	}
}

func TestAutofillTOTPWaitDrainsOutput(t *testing.T) {
	for _, test := range []struct {
		name, tail, want string
		backlogged       bool
	}{
		{"unchanged", "\x1b[0m", "359152\r", false},
		{"expired", "\r\nExpired", "", false},
		{"backlogged", "\r\nExpired", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, advance := totpTerminals(t)
			confirmRule(t, s, 0, "Code:", "otp")
			confirmRule(t, s, 1, "Code:", "otp")
			b := s.sessions[1].term
			sh := b.shell.(*fakeShell)
			if test.backlogged {
				// The entire local buffer drains, but the shell still has output.
				b.rx = make([]byte, maxPumpBacklog)
				sh.say(test.tail)
			} else {
				s.options.Invalidate = func() {}
				b.pumpBudget = 0 // force exactly one slice in the first wake
				sh.say(strings.Repeat("\x00", pumpSlice) + test.tail)
			}
			advance(time.Second)
			if b.totpWait == nil || sh.typed() != "" {
				t.Fatal("partial output must neither send nor cancel")
			}
			advance(0)
			if got := sh.typed(); got != test.want || b.totpWait != nil {
				t.Fatalf("after draining output got %q, want %q", got, test.want)
			}
		})
	}
}

func TestAutofillTOTPWaitReload(t *testing.T) {
	for _, edit := range []string{"unrelated", "pattern", "deleted", "approval revoked"} {
		t.Run(edit, func(t *testing.T) {
			s, advance := totpTerminals(t)
			confirmRule(t, s, 0, "Code:", "otp")
			b := s.sessions[1].term
			if edit == "approval revoked" {
				s.autofillRules.rules[0].SkipConfirm = true
				b.shell.(*fakeShell).say("Code:")
				advance(0)
				advance(autofill.Pause)
			} else {
				confirmRule(t, s, 1, "Code:", "otp")
			}
			if b.totpWait == nil {
				t.Fatal("expected countdown")
			}
			var saved savedState
			s.saveAutofillRules(&saved)
			want := ""
			switch edit {
			case "unrelated":
				saved.Autofill[1].Name = "New name"
				want = "359152\r"
			case "pattern":
				saved.Autofill[0].Pattern = "^Code:.*"
			case "deleted":
				saved.Autofill = saved.Autofill[1:]
			case "approval revoked":
				saved.AutofillApprovals = nil
			}
			s.restoreAutofill(saved)
			advance(time.Second)
			if got := b.shell.(*fakeShell).typed(); got != want || b.totpWait != nil {
				t.Fatalf("after reload got %q, want %q", got, want)
			}
		})
	}
}

func TestAutofillTOTPWaitMoveTab(t *testing.T) {
	s, advance := totpTerminals(t)
	advance(time.Hour)
	var stopped bool
	s.options.PostAfter = func(time.Duration, func()) func() { return func() { stopped = true } }
	confirmRule(t, s, 0, "Code:", "otp")
	confirmRule(t, s, 1, "Code:", "otp")
	b := &s.sessions[1]
	tab, pane, err := s.deck.Create("B")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.deck.Bind(tab, pane, layoutcore.SessionID(b.ID)); err != nil {
		t.Fatal(err)
	}
	payload, ok := s.detachWorkspace(tab)
	if !ok || !stopped || payload.sessions[0].term.totpWait != nil {
		t.Fatal("tab carried the old window's timer")
	}
	target := &State{messages: s.messages, nextSessionID: 10, cellWidth: 8, cellHeight: 16, viewport: s.viewport}
	target.options.WallNow = s.options.WallNow
	if !target.attachPayload(payload, tabDrop{kind: dropReorder}) || target.status != s.messages.Autofill.StatusTOTPCanceled {
		t.Fatal("missing cancellation notice in the destination window")
	}
	advance(time.Minute)
	target.Wake()
	if got := target.sessions[0].term.shell.(*fakeShell).typed(); got != "" {
		t.Fatalf("moved tab sent %q", got)
	}
}

func TestCommandOTPOffTheWindowThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell command")
	}
	s, advance := totpTerminals(t)
	s.autofillRules.rules[0].SkipConfirm = true
	script := filepath.Join(t.TempDir(), "otp.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 0.3\nprintf alpha-token\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.secrets.vault.Set(otpName(s.sessions[0].host), "cmd:sh "+script); err != nil {
		t.Fatal(err)
	}
	sh := s.sessions[0].term.shell.(*fakeShell)
	start := time.Now()
	s.sessions[0].term.screen.Write([]byte("\r\nCode:"))
	s.sessions[0].term.autofill.Retry(s.now())
	s.scanAutofill(&s.sessions[0])
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("scanAutofill blocked for %s while helper was running", time.Since(start))
	}
	if sh.typed() != "" || s.sessions[0].term.totpWait == nil {
		t.Fatal("prompt should stay pending while the helper runs")
	}
	deadline := time.Now().Add(2 * time.Second)
	for sh.typed() == "" && time.Now().Before(deadline) {
		advance(10 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if sh.typed() != "alpha-token\r" {
		t.Fatalf("typed %q, want the helper's token", sh.typed())
	}
}
