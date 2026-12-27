package sshconn

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// TestLoginScriptRunsBeforeTheIntegration uploads through a server that runs the real
// command and activates the result in a real shell, the way a terminal does.
func TestLoginScriptRunsBeforeTheIntegration(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	if got := loginScript("bash", "", "token1"); got != "" {
		t.Fatalf("a host without a script must get the integration unchanged, got %q", got)
	}
	scripts := map[string]string{
		"return":       "alias first='echo first-ok'\ntypeset -a LIST; LIST=(a b)\nexport LAST=last-ok\nread -r TYPED\nreturn 1\necho NOT-REACHED",
		"syntax error": "if then",
	}
	for name, flags := range map[string][]string{"bash": {"--noprofile", "--norc", "-i"}, "zsh": {"-f", "-i"}} {
		t.Run(name, func(t *testing.T) {
			// A chroot or a minimal server may have no /dev/fd.
			if got := loginScript(name, "true", "token1"); strings.Contains(got, "/dev/") {
				t.Errorf("the script needs a device file: %q", got)
			}
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s unavailable: %v", name, err)
			}
			dir := t.TempDir()
			env := append(os.Environ(), "HOME="+dir, "TMPDIR="+dir, "HISTFILE="+filepath.Join(dir, "history"))
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.command = func(command string, channel ssh.Channel) {
					cmd := exec.Command("sh", "-c", command)
					cmd.Env, cmd.Stdin, cmd.Stdout = env, channel, channel
					status := uint32(0)
					if cmd.Run() != nil {
						status = 1
					}
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					_ = channel.Close()
				}
			})
			h := connect(t, server)
			for kind, script := range scripts {
				line, err := h.conn.UploadIntegration(context.Background(), shell, "token1", "", script)
				if err != nil {
					t.Fatal(err)
				}
				input, wants := line, []string{"hooks-ok", string(IntegrationReadyMarker("token1"))}
				if kind == "return" {
					// The script's read takes the line after the activation: its
					// stdin is the terminal, not the script.
					input += "typed-ok\nfirst\necho \"${#LIST[@]} $LAST $TYPED\"\n"
					wants = append(wants, "first-ok", "2 last-ok typed-ok")
				}
				cmd := exec.Command(shell, flags...)
				cmd.Env = env
				cmd.Stdin = strings.NewReader(input + "type __motty_report >/dev/null && echo hooks-ok\nexit\n")
				out, _ := cmd.CombinedOutput()
				for _, want := range wants {
					if !strings.Contains(string(out), want) {
						t.Errorf("%s: missing %q in %q", kind, want, out)
					}
				}
				if strings.Contains(string(out), "NOT-REACHED") {
					t.Error("return did not end the script")
				}
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "motty-*")); len(left) != 0 {
				t.Errorf("left on the server: %v", left)
			}
		})
	}
}
