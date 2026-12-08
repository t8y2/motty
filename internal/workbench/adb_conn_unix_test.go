//go:build !windows

package workbench

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/adb"
	"motty/internal/localshell"
	"motty/internal/sshconn"
	"motty/internal/term"
)

func TestInstallDirectoryReporterWritesTheScript(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "adb")
	out := filepath.Join(dir, "script")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat > \"$MOTTY_TEST_OUT\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTY_TEST_OUT", out)
	conn := &adbConn{serial: "phone"}
	if !conn.installDirectoryReporter(context.Background(), program, testADBReporterPath, "test-token") {
		t.Fatal("installDirectoryReporter reported failure")
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != strings.Replace(adbShellReporter, "$MOTTY_ADB_TOKEN", shellQuote("test-token"), 1) {
		t.Fatalf("script = %q, want %q", data, adbShellReporter)
	}
}

func TestInstallDirectoryReporterReportsFailure(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "adb")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	conn := &adbConn{serial: "phone"}
	if conn.installDirectoryReporter(context.Background(), program, testADBReporterPath, "test-token") {
		t.Fatal("installDirectoryReporter reported success for a failing adb")
	}
}

func TestInstallDirectoryReporterCancellation(t *testing.T) {
	program := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if (&adbConn{serial: "phone"}).installDirectoryReporter(ctx, program, testADBReporterPath, "test-token") {
		t.Fatal("blocked installation succeeded")
	}
	if time.Since(start) > time.Second {
		t.Fatal("installation ignored cancellation")
	}
}

func TestADBOpenShellKeepsStartupOutOfUserInput(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "adb")
	banner := "Device-specific welcome\n设备提示：help\nSM-S9110:/ #"
	t.Setenv("MOTTY_TEST_BANNER", banner)
	script := `#!/bin/sh
case "$4" in 'cat > '*) cat >/dev/null; exit 0;; esac
[ "$#" -eq 4 ] || exit 9
stty -echo
printf '%s ' "$MOTTY_TEST_BANNER"
IFS= read -r init
case "$init" in ENV=*' exec sh') ;; *) exit 10;; esac
printf '%s\n' "$init"
printf '\033[1A\r\033[2K\033]777;motty-cwd;test-token;1;file://localhost/\aSM-S9110:/ # '
IFS= read -r line
printf 'INPUT:%s\n' "$line"
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	conn := &adbConn{serial: "phone-B", client: adb.Client{ADB: program}}
	shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 120, Rows: 24, IntegrationToken: "test-token"})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	if !shell.Write([]byte("pwd\n")) {
		t.Fatal("early input rejected")
	}
	var raw []byte
	deadline := time.After(5 * time.Second)
	running := true
	for running {
		raw = shell.Drain(raw)
		select {
		case <-shell.Done():
			running = false
		case <-deadline:
			t.Fatal("shell did not exit")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	raw = shell.Drain(raw)
	output := strings.ReplaceAll(string(raw), "\r", "")
	for _, want := range []string{banner, "INPUT:pwd"} {
		if !strings.Contains(output, want) {
			t.Fatalf("missing %q in %q", want, output)
		}
	}

	screen := term.New(120, 24, 0)
	screen.Write(raw)
	for row := 0; row < 24; row++ {
		if strings.Contains(screen.RowText(row), "ENV=") {
			t.Fatal("startup command remains on screen")
		}
	}
	if got := screen.RowText(0); !strings.Contains(got, "Device-specific welcome") {
		t.Fatalf("welcome was removed: %q", got)
	}

}

func TestADBReporterEmitsEncodedDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "space % # ? 中文")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(script, []byte(adbShellReporter), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(adbTestMksh(t), "-i")
	cmd.Env = append(os.Environ(), "ENV="+script, "MOTTY_ADB_TOKEN=test-token")
	cmd.Dir = dir
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Even a child explicitly given the parent's prompt and variables must not report.
	nested := "printf 'exit\\n' | (cd /tmp && export PS1 _motty_adb_token _motty_adb_pid && " + shellQuote(cmd.Path) + " -i)"
	cmd.Stdin = strings.NewReader(nested + "\ncd /\nexit\n")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("reporter: %v: %s", err, output)
	}
	screen := term.New(80, 24, 0)
	var paths, prompts []string
	screen.SetPromptToken("test-token")
	screen.SetShellDirectory(func(cwd term.Cwd, prompt string) {
		paths = append(paths, cwd.Path)
		prompts = append(prompts, prompt)
	})
	screen.Write(output)
	if len(paths) != 3 || paths[0] != dir || paths[1] != dir || paths[2] != "/" {
		t.Fatalf("directory reports = %q; output = %q", paths, output)
	}
	if prompts[0] == prompts[1] || prompts[1] == prompts[2] {
		t.Fatalf("mksh reused a prompt ID: %q", prompts)
	}
}

func TestADBInstallFailureFallsBackToPlainShell(t *testing.T) {
	for _, mode := range []string{"failure", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			program := filepath.Join(t.TempDir(), "adb")
			install := "exit 1"
			if mode != "failure" {
				install = "exec sleep 30"
			}
			script := "#!/bin/sh\ncase \"$4\" in 'cat > '*) " + install + ";; esac\nprintf 'Native welcome\\n'\n"
			if err := os.WriteFile(program, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" {
				time.AfterFunc(30*time.Millisecond, cancel)
			}
			conn := &adbConn{ctx: ctx, client: adb.Client{ADB: program}, serial: "phone"}
			shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24, IntegrationToken: "test-token"})
			if mode == "cancel" {
				if err == nil {
					shell.Close()
					t.Fatal("cancelled connection started a shell")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer shell.Close()
			select {
			case <-shell.Done():
			case <-time.After(time.Second):
				t.Fatal("fallback shell did not finish")
			}
			if !strings.Contains(string(shell.Drain(nil)), "Native welcome") {
				t.Fatal("fallback lost welcome")
			}
		})
	}
}

func TestADBStartupRenderingAndInputProtection(t *testing.T) {
	cleanup, err := exec.Command(adbTestMksh(t), "-c", adbShellReporter).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{20, 80} {
		for _, fragmented := range []bool{false, true} {
			t.Run(fmt.Sprintf("width%d/fragmented%t", width, fragmented), func(t *testing.T) {
				fake := &adbStartupFake{}
				shell := newADBStartupShell(fake, 80, 24, "test-token", testADBReporterPath)
				defer shell.Close()
				shell.Write([]byte("pwd\n"))
				if len(fake.writes) != 0 {
					t.Fatal("input escaped before startup")
				}
				banner := "Welcome device!\r\nNative banner.\r\ndev:/ # "
				fake.chunks = [][]byte{[]byte(banner)}
				screen := term.New(width, 24, 0)
				screen.Write(shell.Drain(nil))
				sendADBStartup(t, shell)
				echo := strings.TrimSpace(adbStartup(testADBReporterPath))
				if len(echo) >= width {
					echo = "<" + echo[len(echo)-width+2:]
				}
				output := "\r\x1b[2K" + echo + "\r\n" + string(cleanup) + adbDirectoryReport("test-token", "/") + "dev:/ # "
				if fragmented {
					for _, b := range []byte(output) {
						fake.chunks = append(fake.chunks, []byte{b})
					}
				} else {
					fake.chunks = [][]byte{[]byte(output)}
				}
				for len(fake.chunks) > 0 {
					screen.Write(shell.Drain(nil))
				}
				if len(fake.writes) != 2 || fake.writes[1] != "pwd\n" {
					t.Fatalf("input order=%q", fake.writes)
				}
				if !strings.HasPrefix(screen.RowText(0), "Welcome device!") || !strings.HasPrefix(screen.RowText(1), "Native banner.") || !strings.HasPrefix(screen.RowText(2), "dev:/ #") {
					t.Fatalf("rendered screen: %q / %q / %q", screen.RowText(0), screen.RowText(1), screen.RowText(2))
				}
				for row := 0; row < 24; row++ {
					if strings.Contains(screen.RowText(row), "ENV=") || strings.Contains(screen.RowText(row), "exec sh") || strings.Contains(screen.RowText(row), "motty") {
						t.Fatalf("startup visible: %q", screen.RowText(row))
					}
				}
			})
		}
	}
}

func TestADBReporterPreservesPromptDelimiters(t *testing.T) {
	for _, native := range []string{"device:/ # ", "\x02\r\x02\x1b[32m\x02device:/ # \x02\x1b[0m\x02"} {
		command := "PS1=" + shellQuote(native) + "\n" + adbShellReporter + "\nprintf '%s' \"$PS1\""
		output, err := exec.Command(adbTestMksh(t), "-c", command).Output()
		if err != nil {
			t.Fatal(err)
		}
		d := byte(1)
		suffix := native
		if len(native) > 1 && native[1] == '\r' {
			d = native[0]
			suffix = native[2:]
		}
		prompt := string(output)
		prefix := string([]byte{d, '\r', d})
		if !strings.Contains(prompt, prefix+"$(if ") || !strings.HasSuffix(prompt, string(d)+suffix) {
			t.Fatalf("incorrect delimiter wrapping: %q", prompt)
		}
	}
}

func adbTestMksh(t *testing.T) string {
	t.Helper()
	executable, err := exec.LookPath("mksh")
	if err != nil {
		t.Skip("requires mksh")
	}
	return executable
}

func TestADBReporterInMkshLineEditor(t *testing.T) {
	for _, width := range []int{20, 80} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "env")
			if err := os.WriteFile(script, []byte(adbShellReporter), 0600); err != nil {
				t.Fatal(err)
			}
			shell, err := localshell.Start(localshell.Config{Shell: adbTestMksh(t), Args: []string{"-i"}, Cols: width, Rows: 24, Env: []string{"ENV=" + script, "MOTTY_ADB_TOKEN=test-token", "PS1=device:/ # "}})
			if err != nil {
				t.Fatal(err)
			}
			defer shell.Close()
			screen := term.New(width, 24, 0)
			var all []byte
			wait := func(want string) {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				var raw []byte
				for time.Now().Before(deadline) {
					chunk := shell.Drain(nil)
					raw = append(raw, chunk...)
					all = append(all, chunk...)
					screen.Write(chunk)
					if strings.Contains(string(raw), want) || strings.Contains(screen.RowText(screen.Cursor().Y), want) {
						return
					}
					time.Sleep(time.Millisecond)
				}
				t.Fatalf("missing %q; output=%q", want, raw)
			}
			wait("device:/ # ")
			shell.Write([]byte("                    printf OKX"))
			wait("OKX")
			shell.Write([]byte("\x7f\r"))
			wait("\adevice:/ # ")
			cursor := screen.Cursor()
			row := cursor.Y
			if cursor.X == 0 {
				row--
			} // mksh puts wide prompts on their own line.
			if got := strings.TrimSpace(screen.RowText(row)); got != "OKdevice:/ #" {
				t.Fatalf("redrawn prompt=%q cursor=%+v rows=%q/%q/%q raw=%q", got, cursor, screen.RowText(0), screen.RowText(1), screen.RowText(2), all)
			}
			if cursor.X != 0 && cursor.X != len("OKdevice:/ # ") {
				t.Fatalf("prompt cursor=%d", cursor.X)
			}
		})
	}
}

func TestADBReporterCleanupIsIsolatedPerSession(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "adb")
	script := `#!/bin/sh
name=${4##*/}
name=${name%?}
case "$4" in
 'cat > '*) cat > "$MOTTY_TEST_DEVICE/$name"; exit ;;
 'rm -f '*) if [ ! -f "$MOTTY_TEST_DEVICE/$name.retry" ]; then
  touch "$MOTTY_TEST_DEVICE/$name.retry"
  exit 1
 fi
 rm -f "$MOTTY_TEST_DEVICE/$name"; exit ;;
esac
stty -echo
if [ "$2" = "native" ]; then
	printf 'device:/ # '
 IFS= read -r init
 printf '\033]777;motty-cwd;test-token;1;file://localhost/\adevice:/ # '
else
 printf 'custom> '
fi
while IFS= read -r input; do
 [ "$input" = exit ] && exit 0
done
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTY_TEST_DEVICE", dir)
	open := func(serial string) *adbStartupShell {
		t.Helper()
		conn := &adbConn{serial: serial, client: adb.Client{ADB: program}}
		shell, err := conn.OpenShell(sshconn.ShellConfig{Cols: 80, Rows: 24, IntegrationToken: "test-token"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(shell.Close)
		return shell.(*adbStartupShell)
	}
	file := func(shell *adbStartupShell) string { return filepath.Join(dir, filepath.Base(shell.reporterPath)) }
	waitRemoved := func(shell *adbStartupShell) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			shell.Drain(nil)
			if _, err := os.Stat(file(shell)); os.IsNotExist(err) {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("reporter left behind at %s", file(shell))
	}
	first, second, native := open("custom"), open("custom"), open("native")
	seen := make(map[string]bool)
	for _, shell := range []*adbStartupShell{first, second, native} {
		if seen[file(shell)] {
			t.Fatal("reporter path was reused")
		}
		seen[file(shell)] = true
		if _, err := os.Stat(file(shell)); err != nil {
			t.Fatal(err)
		}
	}
	first.Drain(nil)
	first.mu.Lock()
	first.idleAt = time.Now().Add(-time.Millisecond)
	first.mu.Unlock()
	first.Drain(nil)
	first.Close()
	waitRemoved(first)
	waitRemoved(native)
	if _, err := os.Stat(file(second)); err != nil {
		t.Fatalf("another session's reporter was removed: %v", err)
	}
	second.Close()
	waitRemoved(second)
}
