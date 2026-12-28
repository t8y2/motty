package sshconn

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// TestBashIntegrationLeavesHistoryUntouched covers issue #3673: with a
// PROMPT_COMMAND such as history -a, Bash flushed the two-line activation's
// guard line to the history file before the second line removed it. It also
// checks in-memory history, where toggling history off and back on made Bash
// duplicate entries that were already present.
func TestBashIntegrationLeavesHistoryUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	for _, tc := range []struct {
		name string
		line func(dir string) string
	}{
		{
			name: "activation",
			line: func(dir string) string {
				return integrationActivation("bash", "issue3673", filepath.Join(dir, "init"), filepath.Join(dir, "removed"))
			},
		},
		{
			name: "pty-hook",
			line: func(string) string {
				return PtyDirectoryIntegration("issue3673", "")
			},
		},
	} {
		for _, historyOff := range []bool{false, true} {
			name := tc.name
			if historyOff {
				name += "/history-off"
			}
			// The one-entry file is Bash 3.2's boundary case: after the
			// delete the pending-append counter equals the list length, so
			// the stale counter survives and a later history -a re-appends
			// the sole entry (the macOS bundled bash reproduces this).
			for _, seed := range []string{"echo old\necho old2\n", "echo old\n", ""} {
				seedName := "two-entries"
				switch seed {
				case "echo old\n":
					seedName = "one-entry"
				case "":
					seedName = "empty"
				}
				t.Run(name+"/"+seedName, func(t *testing.T) {
					dir := t.TempDir()
					hist := filepath.Join(dir, ".bash_history")
					if err := os.WriteFile(hist, []byte(seed), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "init"), []byte("# stub integration\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					rc := "shopt -s histappend\nHISTFILE=" + shellQuote(hist) + "\nPROMPT_COMMAND='history -a'\n"
					if historyOff {
						rc += "set +o history\n"
					}
					rcFile := filepath.Join(dir, "rc")
					if err := os.WriteFile(rcFile, []byte(rc), 0o600); err != nil {
						t.Fatal(err)
					}
					// The history command records itself. Keep TMPDIR (which may
					// contain "motty-") out of the history we check below.
					const dump = "history.txt"
					line := strings.TrimSuffix(tc.line(dir), "\n")
					input := line + "\necho after\nhistory > " + shellQuote(dump) + "\nexit\n"
					cmd := exec.Command(bash, "--noprofile", "--rcfile", rcFile, "-i")
					cmd.Dir = dir
					cmd.Stdin = strings.NewReader(input)
					cmd.Stdout = io.Discard
					var stderr strings.Builder
					cmd.Stderr = &stderr
					cmd.Env = historyTestEnv(dir, hist)
					if err := cmd.Run(); err != nil {
						t.Fatalf("bash failed: %v\nstderr: %s", err, stderr.String())
					}
					dumpBytes, err := os.ReadFile(filepath.Join(dir, dump))
					if err != nil {
						t.Fatalf("reading history output: %v\nstderr: %s", err, stderr.String())
					}
					gotDump := string(dumpBytes)
					histBytes, err := os.ReadFile(hist)
					if err != nil {
						t.Fatal(err)
					}
					gotHist := string(histBytes)
					for label, got := range map[string]string{"in-memory": gotDump, "history file": gotHist} {
						if strings.Contains(got, "issue3673") || strings.Contains(got, "_motty_hist") || strings.Contains(got, "motty-") {
							t.Errorf("%s contains the integration line: %q", label, got)
						}
						for _, want := range []string{"echo old", "echo old2"} {
							if !strings.Contains(seed, want) {
								continue
							}
							if strings.Count(got, want+"\n") != 1 {
								t.Errorf("%s lost or duplicated %q: %q", label, want, got)
							}
						}
					}
					if historyOff {
						if strings.Contains(gotDump, "echo after") || gotHist != seed {
							t.Errorf("history changed while off: in-memory %q, file %q", gotDump, gotHist)
						}
					} else {
						if !strings.Contains(gotDump, "echo after") || !strings.Contains(gotHist, "echo after") {
							t.Errorf("history did not record the next command: in-memory %q, file %q", gotDump, gotHist)
						}
					}
				})
			}
		}
	}
}

func TestBashIntegrationPreservesUnflushedHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	for _, tc := range []struct {
		name string
		line func(dir string) string
	}{
		{"activation", func(dir string) string {
			return integrationActivation("bash", "issue3673", filepath.Join(dir, "init"), filepath.Join(dir, "removed"))
		}},
		{"pty-hook", func(string) string { return PtyDirectoryIntegration("issue3673", "") }},
	} {
		for _, timestamps := range []bool{false, true} {
			name := tc.name
			if timestamps {
				name += "/timestamps"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				hist := filepath.Join(dir, ".bash_history")
				if err := os.WriteFile(hist, []byte("echo old\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "init"), []byte("# stub integration\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				rc := filepath.Join(dir, "rc")
				config := "shopt -s histappend\nHISTFILE=" + shellQuote(hist) + "\n"
				if timestamps {
					config += "HISTTIMEFORMAT='%F %T '\n"
				}
				if err := os.WriteFile(rc, []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				const dump = "history.txt"
				input := "echo pending\n" + strings.TrimSuffix(tc.line(dir), "\n") + "\nhistory -a\necho after\nhistory > " + shellQuote(dump) + "\nexit\n"
				cmd := exec.Command(bash, "--noprofile", "--rcfile", rc, "-i")
				cmd.Dir, cmd.Stdin, cmd.Stdout = dir, strings.NewReader(input), io.Discard
				var stderr strings.Builder
				cmd.Stderr = &stderr
				cmd.Env = historyTestEnv(dir, hist)
				if err := cmd.Run(); err != nil {
					t.Fatalf("bash failed: %v\nstderr: %s", err, stderr.String())
				}
				data, err := os.ReadFile(hist)
				if err != nil {
					t.Fatal(err)
				}
				got := string(data)
				for _, want := range []string{"echo old\n", "echo pending\n", "echo after\n"} {
					if strings.Count(got, want) != 1 {
						t.Errorf("history file contains %q %d times: %q", want, strings.Count(got, want), got)
					}
				}
				if strings.Contains(got, "issue3673") || strings.Contains(got, "_motty_hist") {
					t.Errorf("history file contains the integration: %q", got)
				}
				if timestamps && !regexp.MustCompile(`(?m)^#[0-9]+\necho pending\n`).MatchString(got) {
					t.Errorf("pending command lost its timestamp: %q", got)
				}
			})
		}
	}
}

func historyTestEnv(home, hist string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "PROMPT_COMMAND" || name == "PS0" || name == "PS1" || name == "BASH_ENV" || name == "ENV" || strings.HasPrefix(name, "HIST") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+home,
		"HISTFILE="+hist,
		"HISTCONTROL=ignoredups",
		"TERM=dumb",
		"PS1=P> ",
		"LANG=C.UTF-8",
	)
}
