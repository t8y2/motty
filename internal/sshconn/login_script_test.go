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
		// More output than the terminal hides, over some time.
		"noisy": "alias first='echo first-ok'\nnoise() { printf 'NOISE%.0s' {1..20000}; printf 'NOISE%.0s' {1..20000} >&2; }\nnoise; sleep 1; noise",
		// A connection that drops while the script runs leaves nothing behind.
		"killed": "alias first='echo first-ok'\nkill -9 $$",
	}
	for name, flags := range map[string][]string{"bash": {"--noprofile", "--norc", "-i"}, "zsh": {"-f", "-i"}} {
		t.Run(name, func(t *testing.T) {
			// A chroot or a minimal server may have no /dev/fd.
			if got := loginScript(name, "true", "token1"); strings.Contains(got, "/dev/fd") {
				t.Errorf("the script needs /dev/fd: %q", got)
			}
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s unavailable: %v", name, err)
			}
			dir := filepath.Join(t.TempDir(), "it's")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			cut := false
			env := append(os.Environ(), "HOME="+dir, "TMPDIR="+dir, "HISTFILE="+filepath.Join(dir, "history"))
			server := startServer(t, func(server *testServer) {
				server.password = "secret"
				server.command = func(command string, channel ssh.Channel) {
					cmd := exec.Command("sh", "-c", command)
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
			left := func() []string {
				names, _ := filepath.Glob(filepath.Join(dir, "motty-*"))
				return names
			}
			for kind, script := range scripts {
				line, err := h.conn.UploadIntegration(context.Background(), shell, "token1", "", script)
				if err != nil {
					t.Fatal(err)
				}
				input, wants := line, []string{"hooks-ok", string(IntegrationReadyMarker("token1"))}
				if kind == "killed" {
					wants = nil
				}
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
				if names := left(); len(names) != 0 {
					t.Errorf("%s: left on the server: %v", kind, names)
				}
				if strings.Contains(string(out), "NOISE") {
					t.Errorf("%s: the script's output is shown", kind)
				}
				if strings.Contains(string(out), "NOT-REACHED") {
					t.Error("return did not end the script")
				}
			}
			// A line that is never typed.
			line, err := h.conn.UploadIntegration(context.Background(), shell, "token1", "", "true")
			if err != nil || len(left()) != 1 {
				t.Fatalf("upload: %v, on the server: %v", err, left())
			}
			if _, err := h.conn.RunCommand(context.Background(), IntegrationCleanup(line), 4096); err != nil || len(left()) != 0 {
				t.Errorf("cleanup: %v, left on the server: %v", err, left())
			}
			cut = true
			if _, err := h.conn.UploadIntegration(context.Background(), shell, "token1", "", "true"); err == nil || len(left()) != 0 {
				t.Errorf("a cut upload: %v, left on the server: %v", err, left())
			}
		})
	}
}
