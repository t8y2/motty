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
func (suProbe) UploadIntegration(context.Context, string, string, string, string) (string, error) {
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
		{"su - alice", "(base) [bob@host ~]$ "}, {"su - alice", "[bob@host ~]$ "},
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

// A bare su or su user reaches an interactive prompt without replacing the
// environment. It needs the same directory hook as the login forms.
func TestManualSuWithoutLoginFlagFollowsChildDirectory(t *testing.T) {
	for _, line := range []string{"su", "su root"} {
		t.Run(line, func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			synctest.Test(t, func(t *testing.T) {
				now := time.Second
				state.options.Now = func() time.Duration { return now }
				tr := s.term
				s.startDirectory = "/home/user"

				state.typed(s, []byte(line))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte(line+"\r\n"+folderSyncMarker(s, "C")+"Password: "))
				now += time.Second
				state.advanceInjection(s, now)
				state.typed(s, []byte("example"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte("\r\nroot@server:~# "))
				if !tr.injection.holding() || tr.injection.subshell.pending {
					t.Fatalf("target prompt did not start the hook before typing: phase=%v pending=%+v", tr.injection.phase, tr.injection.subshell)
				}
				state.typed(s, []byte("cd '/srv/one two'"))
				state.typedKey(s, []byte("\r"))
				if strings.Contains(shell.typed(), "cd ") {
					t.Fatalf("cd bypassed the hook: %q", shell.typed())
				}
				synctest.Wait()
				state.advanceInjection(s, now)
				if !strings.Contains(shell.typed(), "motty-cwd;") {
					t.Fatalf("no directory hook for %q: phase=%v, pending=%+v, input=%q", line, tr.injection.phase, tr.injection.subshell, shell.typed())
				}
				if strings.Contains(shell.typed(), "cd ") {
					t.Fatalf("cd bypassed the ready marker: %q", shell.typed())
				}

				state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
				state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/root\a"))
				if !strings.HasSuffix(shell.typed(), "cd '/srv/one two'\r") {
					t.Fatalf("queued cd missing after hook: %q", shell.typed())
				}
				if tr.followPath != "/root" || s.startDirectory != "/home/user" {
					t.Fatalf("child %q, parent reconnect %q", tr.followPath, s.startDirectory)
				}
				state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/srv/one%20two\a"))
				if tr.followPath != "/srv/one two" || s.startDirectory != "/home/user" {
					t.Fatalf("child %q, parent reconnect %q", tr.followPath, s.startDirectory)
				}
			})
		})
	}
}

func TestManualSuDoesNotStartAtIntermediateOutput(t *testing.T) {
	for _, output := range []string{
		"root@host:~$ su root", "Password: ", "root@server's password: ",
		"Continue? [y/N] ", "su: warning: cannot change directory\r\n",
	} {
		t.Run(output, func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			state.typed(s, []byte("su root"))
			state.typedKey(s, []byte("\r"))
			state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+output))
			state.advanceInjection(s, state.now()+time.Second)
			if s.term.injection.holding() || strings.Contains(shell.typed(), "motty-cwd;") {
				t.Fatalf("hook started at %q: %q", output, shell.typed())
			}
		})
	}
}

func TestManualSuPrefixedTargetPrompt(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr := s.term
		state.typed(s, []byte("su alice"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("su alice\r\n"+folderSyncMarker(s, "C")+"(venv) alice@server:~$ "))
		if !tr.injection.holding() {
			t.Fatalf("prefixed target prompt not confirmed: %+v", tr.injection.subshell)
		}
		synctest.Wait()
		state.advanceInjection(s, now)
		if !strings.Contains(shell.typed(), "motty-cwd;") {
			t.Fatalf("no hook at prefixed target prompt: %q", shell.typed())
		}
	})
}

// A second plain su from a directory-only child installs its own hook. No
// parent 133 C arrives for this line: the child's prompt is the only proof.
func TestManualSuFromChildWithoutLoginFlagInstallsItsOwnHook(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr := s.term
		s.startDirectory = "/home/alice"

		// alice --su--> root
		state.typed(s, []byte("su"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("su\r\n"+folderSyncMarker(s, "C")+"Password: "))
		now += time.Second
		state.advanceInjection(s, now)
		state.typed(s, []byte("example"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("\r\nroot@server:~# "))
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
		state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/root\a"))
		if !tr.atCleanNestedPrompt() {
			t.Fatal("child prompt is not recognized as a nested shell prompt")
		}

		// root --su alice--> business user (plain su), then cd into the app dir.
		before := shell.typed()
		state.typed(s, []byte("su alice"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("\r\nalice@server:~$ "))
		if !tr.injection.holding() {
			t.Fatalf("second target prompt did not start the hook: %+v", tr.injection.subshell)
		}
		state.typed(s, []byte("cd /opt/app"))
		state.typedKey(s, []byte("\r"))
		if strings.Contains(strings.TrimPrefix(shell.typed(), before), "cd /opt/app") {
			t.Fatalf("nested cd bypassed the hook: %q", shell.typed())
		}
		synctest.Wait()
		state.advanceInjection(s, now)
		added := strings.TrimPrefix(shell.typed(), before)
		if !strings.Contains(added, "motty-cwd;") {
			t.Fatalf("second switch installed no hook: added=%q", added)
		}
		state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
		state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/opt/app\a"))
		if !strings.HasSuffix(shell.typed(), "cd /opt/app\r") {
			t.Fatalf("nested cd did not follow hook: %q", shell.typed())
		}
		if tr.reportedDirectory.Path != "/opt/app" || tr.followPath != "/opt/app" {
			t.Fatalf("reported %q, follow %q, want /opt/app", tr.reportedDirectory.Path, tr.followPath)
		}
		if s.startDirectory != "/home/alice" {
			t.Fatalf("parent reconnect path changed to %q", s.startDirectory)
		}
	})
}

// emptyPathSuProbe fails the re-injection after a manual switch has been
// armed: no user shell is found, so the hook line is never typed.
type emptyPathSuProbe struct{ suProbe }

func (emptyPathSuProbe) ProbeUserShell(context.Context, string) string { return "" }

// A failed switch from a directory-only child must not lose the child's
// token-bound directory reports: the child shell still owns the terminal.
func TestManualSuFromChildFailedSwitchKeepsChildDirectory(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(map[bool]string{false: "valid target shell", true: "no target shell"}[empty], func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			synctest.Test(t, func(t *testing.T) {
				now := time.Second
				state.options.Now = func() time.Duration { return now }
				tr := s.term
				s.startDirectory = "/home/alice"

				state.typed(s, []byte("su"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte("su\r\n"+folderSyncMarker(s, "C")+"Password: "))
				now += time.Second
				state.advanceInjection(s, now)
				state.typed(s, []byte("example"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte("\r\nroot@server:~# "))
				now += time.Second
				state.advanceInjection(s, now)
				synctest.Wait()
				state.advanceInjection(s, now)
				state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
				state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/root\a"))

				if empty {
					s.conn = emptyPathSuProbe{suProbe{s.conn}}
				}
				state.typed(s, []byte("su alice"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte("\r\nalice@server's password: "))
				now += time.Second
				state.advanceInjection(s, now)
				state.typed(s, []byte("wrong"))
				state.typedKey(s, []byte("\r"))
				before := shell.typed()
				state.applyOutput(s, []byte("\r\nPermission denied.\r\nroot@server:~# "))
				now += time.Second
				state.advanceInjection(s, now)
				synctest.Wait()
				state.advanceInjection(s, now)
				if strings.Contains(strings.TrimPrefix(shell.typed(), before), "motty-cwd;") || tr.injection.subshell.pending || tr.injection.subshellActive {
					t.Fatalf("original prompt received target hook: phase=%v pending=%+v input=%q", tr.injection.phase, tr.injection.subshell, shell.typed())
				}
				if !tr.injection.childDirectory {
					t.Fatalf("failed switch dropped the child directory state: phase=%v, probe=%+v", tr.injection.phase, tr.injection.probe)
				}
				state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/opt/app\a"))
				if tr.followPath != "/opt/app" || s.startDirectory != "/home/alice" {
					t.Fatalf("child %q, parent reconnect %q", tr.followPath, s.startDirectory)
				}
			})
		})
	}
}

func TestManualSudoFollowsChildDirectoryUntilTheParentReturns(t *testing.T) {
	cases := []struct {
		line       string
		prompt     string
		childPath  string
		wantUser   string
		wantPresrv bool
	}{
		{"sudo -i", "root@server:~# ", "/etc/nginx", "root", false},
		{"sudo --login", "root@server:~# ", "/var/log", "root", false},
		{"sudo -s", "root@server:/home/user# ", "/etc", "root", true},
		{"sudo --shell", "root@server:/home/user# ", "/tmp", "root", true},
		{"sudo su", "root@server:/home/user# ", "/srv/app", "root", false},
		{"sudo su -", "root@server:~# ", "/opt/data", "root", false},
		{"sudo -E -s", "root@server:/home/user# ", "/var/lib", "root", true},
		{"sudo -H -i", "root@server:~# ", "/usr/local", "root", false},
		{"sudo -K -i", "root@server:~# ", "/etc/ssl", "root", false},
		{"sudo -i --", "root@server:~# ", "/usr/share", "root", false},
		{"sudo --preserve-env=FOO,BAR -s", "root@server:/home/user# ", "/opt/env", "root", true},
		{"command sudo -i", "root@server:~# ", "/var/tmp", "root", false},
		{"sudo -u alice -i", "alice@server:~$ ", "/home/alice/work", "alice", false},
		{"sudo -iu alice", "alice@server:~$ ", "/home/alice/bin", "alice", false},
		{"sudo -u bob su - alice", "alice@server:~$ ", "/opt/alice", "alice", false},
	}
	for _, tc := range cases {
		t.Run(tc.line, func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			synctest.Test(t, func(t *testing.T) {
				now := time.Second
				state.options.Now = func() time.Duration { return now }
				tr := s.term
				s.startDirectory = "/home/user"

				state.typed(s, []byte(tc.line))
				state.typedKey(s, []byte("\r"))
				if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != tc.wantUser || tr.injection.subshell.preserveEnvShell != tc.wantPresrv {
					t.Fatalf("unexpected subshell state for %q: %+v", tc.line, tr.injection.subshell)
				}
				state.applyOutput(s, []byte(tc.line+"\r\n"+folderSyncMarker(s, "C")+"[sudo] password for user: "))
				now += time.Second
				state.advanceInjection(s, now)
				if got := shell.typed(); got != tc.line+"\r" || tr.injection.holding() {
					t.Fatalf("input at password prompt: %q", got)
				}
				state.typed(s, []byte("example"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte("\r\n"+tc.prompt))
				now += time.Second
				state.advanceInjection(s, now)
				synctest.Wait()
				state.advanceInjection(s, now)
				if !strings.Contains(shell.typed(), "motty-cwd;") {
					t.Fatalf("missing child hook for %q: phase=%v pending=%+v input=%q", tc.line, tr.injection.phase, tr.injection.subshell, shell.typed())
				}

				report := func(path string) string {
					return "\x1b]777;motty-cwd;" + tr.folderToken + ";su;file://host" + path + "\a"
				}
				state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
				state.applyOutput(s, []byte(report(tc.childPath)))
				if tr.followPath != tc.childPath || s.startDirectory != "/home/user" {
					t.Fatalf("child %q (want %q), parent reconnect %q", tr.followPath, tc.childPath, s.startDirectory)
				}

				state.typed(s, []byte("exit"))
				state.typedKey(s, []byte("\r"))
				state.applyOutput(s, []byte(folderSyncMarker(s, "A")+"\x1b]7;file://host/home/user\auser@host:~$ "+folderSyncMarker(s, "B")+report("/late")))
				if tr.followPath != "/home/user" || !tr.integrated {
					t.Fatalf("parent did not resume after %q: %q", tc.line, tr.followPath)
				}
			})
		})
	}
}

func TestManualSudoRejectsNonInteractiveAndUnsafeForms(t *testing.T) {
	cases := []string{
		"sudo -i ls",
		"sudo -i -- ls",
		"sudo -s whoami",
		"sudo --preserve-env= -s",
		"sudo su -c whoami",
		"sudo su -s /bin/sh",
		"sudo -i; cat",
		"sudo -i;cat",
		"sudo -s && ls",
		"sudo -u alice",
		"sudo -b -i",
		"sudo -u -i",
		"sudo --user -i",
		"sudo --unknown -i",
		"sudo -i $(whoami)",
	}
	for _, line := range cases {
		t.Run(line, func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			state.typed(s, []byte(line))
			state.typedKey(s, []byte("\r"))
			if s.term.injection.subshell.pending {
				t.Fatalf("unexpectedly armed subshell for %q: %+v", line, s.term.injection.subshell)
			}
			state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+"root@host:~# "))
			state.advanceInjection(s, state.now()+time.Second)
			if s.term.injection.holding() || shell.typed() != line+"\r" {
				t.Fatalf("unexpected activation for %q: %q", line, shell.typed())
			}
		})
	}
}

func TestManualShellSwitchPasswordlessSudo(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr := s.term
		s.startDirectory = "/home/user"

		state.typed(s, []byte("sudo -i"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("sudo -i\r\n"+folderSyncMarker(s, "C")+"root@server:~# "))
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		if !strings.Contains(shell.typed(), "motty-cwd;") {
			t.Fatalf("missing child hook for passwordless sudo -i: %q", shell.typed())
		}
		state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
		state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/root\a"))
		if tr.followPath != "/root" || s.startDirectory != "/home/user" {
			t.Fatalf("child %q, parent reconnect %q", tr.followPath, s.startDirectory)
		}
	})
}

func TestManualSuAfterTabCompletionHistoryAndEditing(t *testing.T) {
	cases := []struct {
		name  string
		setup func(state *State, s *Session)
	}{
		{
			name: "tab completion with trailing space",
			setup: func(state *State, s *Session) {
				state.typed(s, []byte("su - dock"))
				state.applyOutput(s, []byte("su - dock"))
				state.typedKey(s, []byte("\t"))
				state.applyOutput(s, []byte("eruser "))
			},
		},
		{
			name: "history recall with up arrow",
			setup: func(state *State, s *Session) {
				state.typedKey(s, []byte("\x1b[A"))
				state.applyOutput(s, []byte("su - dockeruser"))
			},
		},
		{
			name: "cursor movement with left arrow",
			setup: func(state *State, s *Session) {
				state.typed(s, []byte("su - dockeruser"))
				state.applyOutput(s, []byte("su - dockeruser"))
				state.typedKey(s, []byte("\x1b[D"))
				state.applyOutput(s, []byte("\b"))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, s, shell := manualSuSession(t)
			synctest.Test(t, func(t *testing.T) {
				now := time.Second
				state.options.Now = func() time.Duration { return now }
				tr := s.term
				s.startDirectory = "/root/data"

				tc.setup(state, s)
				if tr.inputGuard.known {
					t.Fatal("expected editing/completion key to clear inputGuard.known")
				}
				state.typedKey(s, []byte("\r"))
				if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "dockeruser" {
					t.Fatalf("expected manual su to dockeruser to be armed, got %+v", tr.injection.subshell)
				}
				state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "C")+"dockeruser@server:~$ "))
				now += time.Second
				state.advanceInjection(s, now)
				synctest.Wait()
				state.advanceInjection(s, now)
				if !strings.Contains(shell.typed(), "motty-cwd;") {
					t.Fatalf("missing child hook after %s: %q", tc.name, shell.typed())
				}
				state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
				state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/home/dockeruser\a"))
				if tr.followPath != "/home/dockeruser" || s.startDirectory != "/root/data" {
					t.Fatalf("child %q, parent reconnect %q", tr.followPath, s.startDirectory)
				}
			})
		})
	}
}

func TestManualSuFromChildAfterTabCompletion(t *testing.T) {
	state, s, shell := manualSuSession(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		tr := s.term

		state.typed(s, []byte("su - alice"))
		state.typedKey(s, []byte("\r"))
		state.applyOutput(s, []byte("su - alice\r\n"+folderSyncMarker(s, "C")+"alice@host:~$ "))
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		state.applyOutput(s, sshconn.IntegrationReadyMarker(tr.folderToken))
		state.applyOutput(s, []byte("\x1b]777;motty-cwd;"+tr.folderToken+";su;file://host/home/alice\a"))
		if !tr.injection.childDirectory || !tr.inputGuard.trackChild {
			t.Fatalf("expected child directory tracking, childDirectory=%v trackChild=%v", tr.injection.childDirectory, tr.inputGuard.trackChild)
		}

		state.typed(s, []byte("su - bo"))
		state.applyOutput(s, []byte("su - bo"))
		state.typedKey(s, []byte("\t"))
		state.applyOutput(s, []byte("b "))
		state.typedKey(s, []byte("\r"))
		if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "bob" || !tr.injection.subshell.fromChild {
			t.Fatalf("expected nested manual su to bob to be armed, got %+v", tr.injection.subshell)
		}
		state.applyOutput(s, []byte("\r\nbob@host:~$ "))
		now += time.Second
		state.advanceInjection(s, now)
		synctest.Wait()
		state.advanceInjection(s, now)
		if strings.Count(shell.typed(), "motty-cwd;") < 2 {
			t.Fatalf("missing nested child hook after tab completion: %q", shell.typed())
		}
	})
}

func TestManualSuAfterTabRejectsUnsafeAndPasswordRows(t *testing.T) {
	t.Run("non-interactive su after tab", func(t *testing.T) {
		state, s, _ := manualSuSession(t)
		state.typed(s, []byte("su -c wh"))
		state.applyOutput(s, []byte("su -c wh"))
		state.typedKey(s, []byte("\t"))
		state.applyOutput(s, []byte("oami "))
		state.typedKey(s, []byte("\r"))
		if s.term.injection.subshell.pending {
			t.Fatalf("unexpectedly armed subshell: %+v", s.term.injection.subshell)
		}
	})
	t.Run("reverse search prompt", func(t *testing.T) {
		state, s, _ := manualSuSession(t)
		state.typedKey(s, []byte("\x12"))
		state.applyOutput(s, []byte("\r(reverse-i-search)`su': su - dockeruser"))
		state.typedKey(s, []byte("\r"))
		if s.term.injection.subshell.pending {
			t.Fatalf("unexpectedly armed subshell from reverse-i-search: %+v", s.term.injection.subshell)
		}
	})
}

func TestManualSuIgnoresTrailingGreySuggestionAfterEditing(t *testing.T) {
	state, s, _ := manualSuSession(t)
	tr := s.term
	state.typed(s, []byte("su -"))
	state.applyOutput(s, []byte("su -\x1b[2m dockeruser\x1b[0m\x1b[11D"))
	state.typedKey(s, []byte("\x1b[D"))
	state.applyOutput(s, []byte("\b"))
	if tr.inputGuard.known {
		t.Fatal("expected cursor movement to clear inputGuard.known")
	}
	state.typedKey(s, []byte("\r"))
	if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "root" {
		t.Fatalf("expected targetUser root ignoring grey suggestion, got %+v", tr.injection.subshell)
	}
}

func TestManualSuFollowsWrappedLineAfterTabCompletion(t *testing.T) {
	state, s, _ := manualSuSession(t)
	tr := s.term
	// Resize so the prompt plus "su - dockeruser" wraps onto a continuation row.
	tr.screen.Resize(20, 24)
	state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "A")+"user@host:~$ "+folderSyncMarker(s, "B")))
	state.typed(s, []byte("su - dock"))
	state.applyOutput(s, []byte("su - dock"))
	state.typedKey(s, []byte("\t"))
	state.applyOutput(s, []byte("eruser "))
	if tr.inputGuard.known {
		t.Fatal("expected tab completion to clear inputGuard.known")
	}
	state.typedKey(s, []byte("\r"))
	if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "dockeruser" {
		t.Fatalf("expected wrapped manual su to dockeruser to be armed, got %+v", tr.injection.subshell)
	}
}

func TestManualSuIgnoresWrappedGreySuggestion(t *testing.T) {
	state, s, _ := manualSuSession(t)
	tr := s.term
	tr.screen.Resize(20, 24)
	state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "A")+"u@h:~$ "+folderSyncMarker(s, "B")))
	state.typed(s, []byte("su -"))
	// "u@h:~$ su -" is 11 cols; the dim suggestion wraps past col 20.
	state.applyOutput(s, []byte("su -\x1b[2m dockeruser\x1b[0m"))
	// Move cursor back to right after "su -" (1 row up, to col 11).
	state.applyOutput(s, []byte("\x1b[1A\x1b[12G"))
	state.typedKey(s, []byte("\x1b[D"))
	if tr.inputGuard.known {
		t.Fatal("expected cursor movement to clear inputGuard.known")
	}
	state.typedKey(s, []byte("\r"))
	if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "root" {
		t.Fatalf("expected targetUser root ignoring wrapped grey suggestion, got %+v", tr.injection.subshell)
	}
}

func TestManualSuPreservesDimTypedArgumentBeforeCursor(t *testing.T) {
	state, s, _ := manualSuSession(t)
	tr := s.term
	state.typed(s, []byte("su - dockeruser"))
	state.applyOutput(s, []byte("su - \x1b[2mdockeruser\x1b[0m"))
	state.typedKey(s, []byte("\x1b[D"))
	if tr.inputGuard.known {
		t.Fatal("expected cursor movement to clear inputGuard.known")
	}
	state.typedKey(s, []byte("\r"))
	if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "dockeruser" {
		t.Fatalf("expected targetUser dockeruser preserved before cursor, got %+v", tr.injection.subshell)
	}
}

func TestManualSuWithWrappedPromptAfterEditing(t *testing.T) {
	state, s, _ := manualSuSession(t)
	tr := s.term
	tr.screen.Resize(20, 24)
	state.applyOutput(s, []byte("\r\n"+folderSyncMarker(s, "A")+"long-username@host:~/dir# "+folderSyncMarker(s, "B")))
	state.typed(s, []byte("su - dock"))
	state.applyOutput(s, []byte("su - dock"))
	state.typedKey(s, []byte("\t"))
	state.applyOutput(s, []byte("eruser "))
	if tr.inputGuard.known {
		t.Fatal("expected tab completion to clear inputGuard.known")
	}
	state.typedKey(s, []byte("\r"))
	if !tr.injection.subshell.pending || tr.injection.subshell.targetUser != "dockeruser" {
		t.Fatalf("expected wrapped prompt switch to dockeruser to be armed, got %+v", tr.injection.subshell)
	}
}
