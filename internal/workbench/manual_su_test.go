package workbench

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

type suProbe struct{ Connection }

func (suProbe) ProbeUserShell(context.Context, string) string { return "/bin/bash" }
func (suProbe) UploadIntegration(context.Context, string, string, string) (string, error) {
	panic("a manual user switch must not source a file uploaded by the login user")
}

func manualSuSession(t *testing.T) (*State, *Session, *fakeShell) {
	t.Helper()
	state, _, _, shell := liveSession(t)
	s := &state.sessions[0]
	s.conn = suProbe{s.conn}
	s.term.integrated = true
	s.term.injection = terminalInjection{phase: injectionDone, probe: shellProbe{kind: shellkind.POSIX, path: "/bin/bash"}}
	seedIdlePrompt(t, state, s, shell)
	return state, s, shell
}

func TestManualSuFollowsChildDirectoryUntilTheParentReturns(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr := s.term
		s.startDirectory = "/home/user"
		state.typed(s, []byte("su -"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("su -\r\n"+folderSyncMarker(s, "C")+"Password: "))
		now += time.Second
		state.advanceInjection(s, now)
		if got := shell.typed(); got != "su -\r" || tr.injection.holding() {
			t.Fatalf("input at password prompt: %q", got)
		}
		state.typed(s, []byte("example"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("\r\nroot@server:~# "))
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		if !strings.Contains(shell.typed(), "motty-cwd;") {
			t.Fatalf("missing child hook, phase=%v, pending=%+v, input=%q", tr.injection.phase, tr.injection.subshell, shell.typed())
		}
		report := func(token, path string) string {
			return "\x1b]777;motty-cwd;" + token + ";su;file://host" + path + "\a"
		}
		state.typed(s, []byte("cd '/srv/one two'"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
		state.applyOutput(s, []byte(report(tr.folderToken, "/root")))
		if tr.submittedLines != 1 || !strings.HasSuffix(shell.typed(), "cd '/srv/one two'\r") {
			t.Fatalf("lost queued command, submitted=%d", tr.submittedLines)
		}
		state.applyOutput(s, []byte(report(tr.folderToken, "/srv/one%20two")))
		state.applyOutput(s, []byte(report("wrong", "/wrong")+"\x1b]7;file://host/other\a"))
		if tr.followPath != "/srv/one two" || s.startDirectory != "/home/user" {
			t.Fatalf("child %q, reconnect %q", tr.followPath, s.startDirectory)
		}
		state.sftpFollowOff = true
		state.applyOutput(s, []byte(report(tr.folderToken, "/srv/next")))
		if tr.followPath != "/srv/one two" || tr.reportedDirectory.Path != "/srv/next" {
			t.Fatal("disabling panel following must still track the terminal drop target")
		}
		state.sftpFollowOff = false
		state.terminalDirectory(s.ID, term.Cwd{Path: "/untrusted"})
		if tr.followPath != "/srv/next" {
			t.Fatalf("resuming panel following used %q", tr.followPath)
		}
		state.typed(s, []byte("exit"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte(folderSyncMarker(s, "A")+"\x1b]7;file://host/home/user\auser@host:~$ "+folderSyncMarker(s, "B")+report(tr.folderToken, "/late")))
		if tr.followPath != "/home/user" || !tr.integrated {
			t.Fatalf("parent did not resume: %q", tr.followPath)
		}
		state.typed(s, []byte("su - alice"))
		state.typedKey(s, []byte("\r"))
		if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "alice" {
			t.Fatalf("second switch not armed, submitted=%d", tr.submittedLines)
		}
	})
}

func TestManualSuRecognizesChildPromptWithShellContext(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		state.typed(s, []byte("su - alice"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+"\x1b[32m(chroot)(work env)\x1b[0m alice@host:~$ "))
		if screenShowsPOSIXPrompt(s.term.screen, "") {
			t.Fatal("initial login accepted a prefixed prompt without a target account")
		}
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		if !strings.Contains(shell.typed(), "motty-cwd;") {
			t.Fatalf("missing directory hook at the child prompt: %q", shell.typed())
		}
		state.applyOutput(s, sshconn.IntegrationReadyMarker(s.term.folderToken))
		state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+s.term.folderToken+";su;file://host/home/alice\a"))
		if got := s.term.followPath; got != "/home/alice" {
			t.Fatalf("followed %q instead of the child's home", got)
		}
	})
}

func TestManualSuNeverTypesIntoAnUnconfirmedShell(t *testing.T) {
	for _, tc := range []struct{ line, output string }{
		{"su -c whoami", "root@host:~# "}, {"su -; cat", "root@host:~# "}, {"su -", "Continue? [y/N] "}, {"su -", "Password: "}, {"su -", "\x1b[?1049hroot@host:~# "},
		{"su - alice", "(work) bob@host:~$ "}, {"su - alice", "(work) [usmshell]$ "}, {"su - alice", "(work) alice@host: Continue? [y/N] "},
	} {
		state, s, shell := manualSuSession(t)
		state.typed(s, []byte(tc.line))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+tc.output))
		state.advanceInjection(s, state.now()+time.Second)
		if s.term.injection.holding() || shell.typed() != tc.line+"\r" {
			t.Fatalf("unexpected activation for %q, %q", tc.line, tc.output)
		}
	}
}

func TestManualSuAbandonsFailedLoginAndLateProbe(t *testing.T) {
	for _, late := range []bool{false, true} {
		state, s, shell := manualSuSession(t)
		synctest.Test(t, func(t *testing.T) {
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			state.typed(s, []byte("su -"))
			state.typedKey(s, []byte("\r"))
			state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+"Password: "))
			state.typed(s, []byte("example"))
			state.typedKey(s, []byte("\r"))
			if late {
				state.applyOutput(s, []byte("\r\nroot@host:~# "))
				now += time.Second
				state.advanceInjection(s, now)
				if !s.term.injection.holding() {
					t.Fatal("probe not started")
				}
				synctest.Wait()
			}
			state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "A")+"user@host:~$ "+folderSyncMarker(s, "B")))
			now += time.Second
			state.advanceInjection(s, now)
			if shell.typed() != "su -\rexample\r" || !s.term.promptReady || s.term.injection.holding() {
				t.Fatalf("late=%v, prompt=%v, input=%q", late, s.term.promptReady, shell.typed())
			}
		})
	}
}
