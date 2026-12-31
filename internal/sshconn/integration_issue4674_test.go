package sshconn

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestDirectoryHooksHandleUnsetReadonlyAndLockedPrompts verifies Bash behavior
// when PROMPT_COMMAND is readonly while unset (which Bash 4.2's `declare -p`
// omits), when both PROMPT_COMMAND and PS1 are readonly (no fake ready marker),
// and ensures similarly named or value-matching readonly variables are ignored.
func TestDirectoryHooksHandleUnsetReadonlyAndLockedPrompts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	const token = "issue4674"
	ready := string(IntegrationReadyMarker(token))
	unavailable := string(IntegrationUnavailableMarker(token))

	for _, tc := range []struct {
		name            string
		setup           string
		wantMarker      string
		wantForbidden   string
		wantOSC7        bool
		wantPromptClear bool
	}{
		{
			name:            "readonly unset PROMPT_COMMAND uses PS1",
			setup:           "unset PROMPT_COMMAND; readonly PROMPT_COMMAND; PS1='user@host:~$ '",
			wantMarker:      ready,
			wantForbidden:   unavailable,
			wantOSC7:        true,
			wantPromptClear: true,
		},
		{
			name:            "posix mode readonly unset PROMPT_COMMAND uses PS1",
			setup:           "set -o posix; unset PROMPT_COMMAND; readonly PROMPT_COMMAND; PS1='user@host:~$ '",
			wantMarker:      ready,
			wantForbidden:   unavailable,
			wantOSC7:        true,
			wantPromptClear: true,
		},
		{
			name:          "readonly PROMPT_COMMAND and PS1 reports unavailable",
			setup:         "PROMPT_COMMAND=':'; readonly PROMPT_COMMAND; PS1='user@host:~$ '; readonly PS1",
			wantMarker:    unavailable,
			wantForbidden: ready,
			wantOSC7:      false,
		},
		{
			name:          "readonly unset PROMPT_COMMAND and readonly PS1 reports unavailable",
			setup:         "unset PROMPT_COMMAND; readonly PROMPT_COMMAND; PS1='user@host:~$ '; readonly PS1",
			wantMarker:    unavailable,
			wantForbidden: ready,
			wantOSC7:      false,
		},
		{
			name:          "unrelated readonly prefix and value still use PROMPT_COMMAND",
			setup:         "unset PROMPT_COMMAND; readonly PROMPT_COMMAND2=1; readonly OTHER='x PROMPT_COMMAND=y'; PS1='user@host:~$ '",
			wantMarker:    ready,
			wantForbidden: unavailable,
			wantOSC7:      true,
		},
	} {
		for _, mode := range []string{"pty", "upload"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				var line string
				if mode == "pty" {
					line = PtyDirectoryIntegration(token, "")
				} else {
					body := "_motty_runtime=" + shellQuote(dir) + "\n" +
						bashWithoutAllexport(bashHooks(directoryReportFunction(false), false)+"\n"+firstPromptEraseBash) + "\n"
					body = strings.ReplaceAll(body, "__MOTTY_INPUT_TOKEN__", token)
					body = strings.ReplaceAll(body, "__MOTTY_SUFFIX__", integrationSuffix+token)
					initFile := filepath.Join(dir, "init")
					if err := os.WriteFile(initFile, []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
					line = integrationActivation("bash", token, initFile, filepath.Join(dir, "removed"))
				}
				eval := "if [ -n \"${PROMPT_COMMAND-}\" ]; then eval \"$PROMPT_COMMAND\"; fi\neval \"printf '%s' \\\"$PS1\\\"\"\n"
				script := tc.setup + "\n" + line + eval + "printf '<<NEXT>>'\ncd /tmp\n" + eval
				var stderr strings.Builder
				cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
				cmd.Dir = "/"
				cmd.Env = append(cmd.Environ(), "HOSTNAME=host", "TMPDIR="+dir)
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("bash failed: %v\nstdout: %q\nstderr: %s", err, out, stderr.String())
				}
				if stderr.Len() != 0 {
					t.Fatalf("bash wrote to stderr: %q", stderr.String())
				}
				text := string(out)
				if !strings.Contains(text, tc.wantMarker) {
					t.Fatalf("missing marker %q in %q", tc.wantMarker, text)
				}
				if strings.Contains(text, tc.wantForbidden) {
					t.Fatalf("unexpected marker %q in %q", tc.wantForbidden, text)
				}
				if tc.wantPromptClear && !strings.Contains(text, ready+"\r\x1b[2K") {
					t.Fatalf("PS1 fallback did not clear replaced prompt row: %q", text)
				}
				first, second, ok := strings.Cut(text, "<<NEXT>>")
				if !ok {
					t.Fatalf("missing separator in %q", text)
				}
				if tc.wantOSC7 {
					if !strings.Contains(first, "\x1b]7;file://host/\a") || !strings.Contains(second, "\x1b]7;file://host/tmp\a") {
						t.Fatalf("missing OSC 7 reports: first=%q second=%q", first, second)
					}
				} else if strings.Contains(text, "\x1b]7;") {
					t.Fatalf("unexpected OSC 7 report when hooks cannot be installed: %q", text)
				}
			})
		}
	}
}

// TestBashDebugTrapFallbackWithoutRuntimeDir ensures an empty _motty_runtime
// (for example when TMPDIR becomes invalid before sourcing the upload) never
// redirects trap -p DEBUG to /debug-trap, still preserves a user DEBUG trap,
// and does not eval unrelated output from functrace-enabled DEBUG traps.
func TestBashDebugTrapFallbackWithoutRuntimeDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	for _, tc := range []struct {
		name      string
		functrace bool
	}{
		{name: "normal", functrace: false},
		{name: "functrace", functrace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Run with empty _motty_runtime and forceTrap=true (Bash < 4.4 path).
			// Use a temp dir only to hold the marker file that guards against eval.
			marker := filepath.Join(t.TempDir(), "evaled")
			setup := "trap 'echo USER_DEBUG_FIRED' DEBUG\n"
			if tc.functrace {
				setup = "set -o functrace\ntrap 'echo \"touch " + marker + "\"' DEBUG\n"
			}
			script := setup + "_motty_runtime=\n" +
				strings.ReplaceAll(strings.ReplaceAll(bashHooks(directoryReportFunction(false), true), "__MOTTY_INPUT_TOKEN__", "tok"), "__MOTTY_SUFFIX__", integrationSuffix+"tok") +
				"\ntrap -p DEBUG\n"
			var stderr strings.Builder
			cmd := exec.Command(bash, "--noprofile", "--norc", "-c", script)
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("bash failed: %v\nstdout: %q\nstderr: %s", err, out, stderr.String())
			}
			if _, statErr := os.Stat("/debug-trap"); statErr == nil {
				t.Fatal("created /debug-trap at filesystem root")
			}
			if strings.Contains(stderr.String(), "/debug-trap") {
				t.Fatalf("attempted to access /debug-trap: %q", stderr.String())
			}
			if tc.functrace {
				if _, statErr := os.Stat(marker); statErr == nil {
					t.Fatal("evaluated DEBUG trap stdout via __motty_unquote")
				}
			} else {
				if !strings.Contains(string(out), "USER_DEBUG_FIRED") {
					t.Fatalf("lost user DEBUG trap when _motty_runtime was empty: %q", out)
				}
			}
			if !strings.Contains(string(out), "__motty_debug") {
				t.Fatalf("did not install __motty_debug trap: %q", out)
			}
			if !strings.Contains(string(out), string(IntegrationCommandStartMarker("tok"))) {
				t.Fatalf("missing initial OSC 133;C marker: %q", out)
			}
		})
	}
}

// TestUploadIntegrationSurvivesStartupNoise frames the directory returned by
// UploadIntegration so stdout emitted by a remote .bashrc on non-interactive
// exec channels does not break the upload or leak temporary directories.
func TestUploadIntegrationSurvivesStartupNoise(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash unavailable: %v", err)
	}
	dir := t.TempDir()
	env := append(os.Environ(), "HOME="+dir, "TMPDIR="+dir)
	cut := false
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.command = func(command string, channel ssh.Channel) {
			// Simulate a remote .bashrc printing noise before the command runs.
			cmd := exec.Command("sh", "-c", "printf 'WELCOME_NOISE\\n'\n"+command)
			cmd.Env, cmd.Stdin, cmd.Stdout = env, channel, channel
			if cut {
				data, _ := io.ReadAll(channel)
				cmd.Stdin = bytes.NewReader(data[:len(data)/2])
			}
			status := uint32(0)
			if cmd.Run() != nil {
				status = 1
			}
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
			_ = channel.Close()
		}
	})
	h := connect(t, server)
	line, err := h.conn.UploadIntegration(context.Background(), bash, "toknoise", "", "")
	if err != nil {
		t.Fatalf("UploadIntegration failed with startup noise: %v", err)
	}
	cleanup := IntegrationCleanup(line)
	if cleanup == "" {
		t.Fatalf("missing cleanup command in %q", line)
	}
	if _, err := h.conn.RunCommand(context.Background(), cleanup, 4096); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "motty-*")); len(left) != 0 {
		t.Fatalf("leaked temp directories after cleanup: %v", left)
	}

	// Truncated upload must still fail and leave nothing behind.
	cut = true
	if _, err := h.conn.UploadIntegration(context.Background(), bash, "toknoise", "", ""); err == nil {
		t.Fatal("expected truncated upload to fail")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "motty-*")); len(left) != 0 {
		t.Fatalf("leaked temp directories after truncated upload: %v", left)
	}
}
