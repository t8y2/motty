//go:build !windows

package sshconn

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"

	"motty/internal/shellkind"
)

func TestUploadIntegrationAndHotReloadInRealBashAndZsh(t *testing.T) {
	shells := []struct {
		name        string
		bin         string
		args        []string
		promptEnv   string
		extraRC     string
		hookReset   string
		themeAppend string
	}{
		{
			name:        "bash",
			bin:         "bash",
			args:        []string{"--noprofile", "--norc", "-i"},
			promptEnv:   "PS1=motty-test$ ",
			extraRC:     "PROMPT_COMMAND='true'\n",
			hookReset:   "PROMPT_COMMAND='true'\nPS0=''\n",
			themeAppend: "user_theme() { PS1='v3> '; }\nPROMPT_COMMAND=\"$PROMPT_COMMAND\"$'\\n'user_theme\n",
		},
		{
			name:        "zsh",
			bin:         "zsh",
			args:        []string{"-f", "-i"},
			promptEnv:   "PS1=motty-test% ",
			extraRC:     "precmd() { :; }\n",
			hookReset:   "precmd() { :; }\nprecmd_functions=(user_z_hook)\npreexec_functions=()\nuser_z_hook() { :; }\n",
			themeAppend: "user_theme() { PS1='v3> '; }\nprecmd_functions+=(user_theme)\n",
		},
	}

	for _, tc := range shells {
		t.Run(tc.name, func(t *testing.T) {
			shellPath, err := exec.LookPath(tc.bin)
			if err != nil {
				t.Skipf("%s not installed: %v", tc.bin, err)
			}
			tmpDir := t.TempDir()
			zdotdir := t.TempDir()
			workDir := t.TempDir()
			subDir := filepath.Join(workDir, "sub")
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				t.Fatal(err)
			}

			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.version = "SSH-2.0-OpenSSH_9.6p1"
				server.exec = func(string) (string, uint32) { return "kernel=Linux\n", 0 }
				server.command = func(command string, channel ssh.Channel) {
					cmd := exec.Command("sh", "-c", command)
					cmd.Env = append(os.Environ(), "TMPDIR="+tmpDir, "SHELL="+shellPath)
					cmd.Stdin = channel
					var out strings.Builder
					cmd.Stdout = &out
					cmd.Stderr = &out
					runErr := cmd.Run()
					_, _ = io.WriteString(channel, out.String())
					status := uint32(0)
					if runErr != nil {
						status = 1
					}
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					_ = channel.Close()
				}
				server.shell = func(shell *fakeShell) {
					_, cols, rows, _, _ := shell.state()
					if cols <= 0 {
						cols = 120
					}
					if rows <= 0 {
						rows = 30
					}
					cmd := exec.Command(shellPath, tc.args...)
					cmd.Dir = workDir
					cmd.Env = append(os.Environ(),
						"TERM=xterm-256color",
						"TMPDIR="+tmpDir,
						"SHELL="+shellPath,
						"ZDOTDIR="+zdotdir,
						tc.promptEnv,
					)
					master, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
					if err != nil {
						_, _ = io.WriteString(shell.Channel, fmt.Sprintf("PTY_SKIP:%v\r\n", err))
						shell.exit(1)
						return
					}
					_, _ = io.WriteString(shell.Channel, "MOTD welcome banner\r\n")
					var once sync.Once
					closeAll := func() {
						once.Do(func() {
							_ = master.Close()
						})
					}
					go func() {
						_, _ = io.Copy(master, shell.Channel)
						closeAll()
					}()
					_, _ = io.Copy(shell.Channel, master)
					_ = cmd.Wait()
					closeAll()
					shell.exit(0)
				}
			})

			h := connect(t, server)
			watcher := openShell(t, h, 120, 30)
			initial := watcher.until("MOTD and prompt", func(output string) bool {
				return strings.Contains(output, "PTY_SKIP:") ||
					(strings.Contains(output, "MOTD welcome banner") && strings.Contains(output, "motty-test"))
			})
			if strings.Contains(initial, "PTY_SKIP:") {
				t.Skipf("pty unavailable: %s", initial)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			probedPath, kind, err := h.conn.ProbeShellResult(ctx)
			if err != nil || kind != shellkind.POSIX || probedPath != shellPath {
				t.Fatalf("ProbeShellResult = (%q, %v, %v), want (%q, POSIX, nil)", probedPath, kind, err, shellPath)
			}

			token := "motty_tok_1"
			scripts1 := [][]byte{
				[]byte("export MOTTY_HOST_TAGS='prod,web' MOTTY_HOST_LABEL='api-1'\n"),
				[]byte("alias first_ok='echo FIRST_OK'\nreturn 0\n"),
				[]byte("export LAYER_3=1\n"),
				[]byte("export LAYER_4=1\n"),
				[]byte("export LAYER_5=1\n"),
				[]byte("export LAYER_6=1\n"),
				[]byte("export LAYER_7=1\n"),
				[]byte("export LAYER_8=1\n"),
				[]byte(
					"alias rm='rm -i'\n" +
						"alias reload_alias='echo V1'\n" +
						"alias last_ok='echo LAST_OK'\n" +
						tc.extraRC,
				),
			}
			activation, err := h.conn.UploadIntegration(ctx, probedPath, token, "", scripts1)
			if err != nil {
				t.Fatalf("UploadIntegration: %v", err)
			}
			if !watcher.shell.Write([]byte(activation)) {
				t.Fatal("shell Write activation line failed")
			}

			readyMarker := string(IntegrationReadyMarker(token))
			afterReady := watcher.until("integration ready marker", func(output string) bool {
				return strings.Contains(output, readyMarker)
			})
			if !strings.Contains(afterReady, "MOTD welcome banner") {
				t.Fatalf("MOTD missing after activation: %q", afterReady)
			}
			assertTmpClean(t, tmpDir)

			// Verify layered profiles + early return isolation + MOTTY_HOST_TAGS + cwd + cd into subDir.
			verify1 := "first_ok; last_ok; reload_alias; printf 'TAGS:%s\\n' \"$MOTTY_HOST_TAGS\"; cd " + shellQuote(subDir) + "\r"
			if !watcher.shell.Write([]byte(verify1)) {
				t.Fatal("shell Write verify1 failed")
			}
			watcher.until("initial layered verification", func(output string) bool {
				return strings.Contains(output, "FIRST_OK") &&
					strings.Contains(output, "LAST_OK") &&
					strings.Contains(output, "V1") &&
					strings.Contains(output, "TAGS:prod,web") &&
					strings.Contains(output, "/sub\x07") &&
					strings.Contains(output, "\x1b]133;B;motty="+token)
			})

			// Hot reload #1: update alias, context tags, and reset PROMPT_COMMAND/precmd_functions.
			scripts2 := [][]byte{
				[]byte("export MOTTY_HOST_TAGS='staging' MOTTY_HOST_LABEL='api-1'\n"),
				[]byte("alias reload_alias='echo V2'\nPS1='v2> '\n" + tc.hookReset),
			}
			reload1, err := h.conn.UploadUserRC(ctx, probedPath, token, scripts2)
			if err != nil {
				t.Fatalf("UploadUserRC #1: %v", err)
			}
			if !watcher.shell.Write([]byte(reload1)) {
				t.Fatal("shell Write reload1 failed")
			}
			readyCount := strings.Count(watcher.until("reload #1 ready", func(output string) bool {
				return strings.Count(output, readyMarker) >= 2 && strings.Contains(output, "v2>")
			}), readyMarker)
			if readyCount < 2 {
				t.Fatalf("readyCount after reload #1 = %d, want >= 2", readyCount)
			}
			assertTmpClean(t, tmpDir)

			// Hot reload #2: verify appending a theme hook preserves hook ordering, keeps $PWD, and avoids duplicate hooks.
			scripts3 := [][]byte{
				[]byte("export MOTTY_HOST_TAGS='canary'\n"),
				[]byte("alias reload_alias='echo V3'\n" + tc.themeAppend),
			}
			reload2, err := h.conn.UploadUserRC(ctx, probedPath, token, scripts3)
			if err != nil {
				t.Fatalf("UploadUserRC #2: %v", err)
			}
			if !watcher.shell.Write([]byte(reload2)) {
				t.Fatal("shell Write reload2 failed")
			}
			afterReload2 := watcher.until("reload #2 ready", func(output string) bool {
				return strings.Count(output, readyMarker) >= 3 && strings.Contains(output, "v3>")
			})
			assertTmpClean(t, tmpDir)

			verifyReload := "reload_alias; printf 'TAGS2:%s PWD:%s\\n' \"$MOTTY_HOST_TAGS\" \"$(basename \"$PWD\")\"\r"
			if tc.name == "zsh" {
				verifyReload = "reload_alias; printf 'TAGS2:%s PWD:%s HOOKS:%d ORDER:%d,%d\\n' \"$MOTTY_HOST_TAGS\" \"$(basename \"$PWD\")\" ${#${(M)precmd_functions:#__motty_report}} ${precmd_functions[(Ie)user_theme]} ${precmd_functions[(Ie)__motty_report]}\r"
			}
			if !watcher.shell.Write([]byte(verifyReload)) {
				t.Fatal("shell Write verifyReload failed")
			}
			out2 := watcher.until("hot reload results", func(output string) bool {
				delta := output[len(afterReload2):]
				ok := strings.Contains(delta, "V3") &&
					strings.Contains(delta, "TAGS2:canary PWD:sub") &&
					strings.Contains(delta, "\x1b]7;file://") &&
					strings.Contains(delta, "\x1b]133;B;motty="+token)
				if tc.name == "zsh" {
					_, afterOrder, hasOrder := strings.Cut(delta, "TAGS2:canary PWD:sub HOOKS:1 ORDER:")
					if !hasOrder {
						ok = false
					} else {
						var themePos, reportPos int
						_, err := fmt.Sscanf(afterOrder, "%d,%d", &themePos, &reportPos)
						ok = ok && err == nil && themePos > 0 && themePos < reportPos
					}
				}
				// The profile in reload #1 replaced precmd/PS0/preexec; the reload
				// must have put the command start and finish reports back.
				return ok && strings.Contains(delta, "\x1b]133;C;motty="+token) &&
					strings.Contains(delta, "\x1b]133;D;0;motty="+token)
			})

			// Verify history does not record the activation payload (and Bash prunes the guard line too).
			if !watcher.shell.Write([]byte("history 2>/dev/null || fc -l 1\r")) {
				t.Fatal("shell Write history failed")
			}
			histOut := watcher.until("history check", func(output string) bool {
				return strings.Contains(output, "TAGS2:") && strings.Count(output, "v3>") >= 3
			})
			histDelta := histOut[len(out2):]
			if strings.Contains(histDelta, "rc_0") || strings.Contains(histDelta, "motty-shell") {
				t.Fatalf("history leaked activation payload: %q", histDelta)
			}
			if tc.name == "bash" && strings.Contains(histDelta, "motty-"+token) {
				t.Fatalf("bash history polluted with motty activation line: %q", histDelta)
			}

			watcher.shell.Write([]byte("exit\r"))
			watcher.waitDone()
		})
	}
}

func assertTmpClean(t *testing.T, tmpDir string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		leftovers, err := os.ReadDir(tmpDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(leftovers) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("temporary directory leftover %q in %s", filepath.Join(tmpDir, leftovers[0].Name()), tmpDir)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
