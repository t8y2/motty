//go:build windows

package localshell

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"motty/internal/shellkind"
)

// denyExecuteFile creates a dummy executable whose NTFS ACL denies execution to
// the current user, reproducing a restricted default shell on Windows without
// altering system-wide Group Policy.
func denyExecuteFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("MZ"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := os.Getenv("USERNAME")
	if user == "" {
		t.Skip("USERNAME not set")
	}
	cmd := exec.Command("icacls", path, "/deny", user+":(RX)")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("icacls /deny failed: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("icacls", path, "/remove:d", user).Run()
		_ = os.Remove(path)
	})
	return path
}

func TestDefaultShellFallsBackToCmdWhenPowerShellIsRestricted(t *testing.T) {
	dir := t.TempDir()
	restricted := denyExecuteFile(t, dir, "powershell.exe")

	comspec, err := exec.LookPath("cmd.exe")
	if err != nil {
		t.Fatal(err)
	}
	// Put only the restricted powershell.exe on PATH and isolate LOCALAPPDATA so
	// pwsh.exe is not selected ahead of it.
	t.Setenv("PATH", dir)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("COMSPEC", comspec)

	if got := defaultShell(); !strings.EqualFold(got, restricted) {
		t.Fatalf("defaultShell() = %q, want restricted %q", got, restricted)
	}

	wakes := make(chan struct{}, 1)
	shell, err := Start(Config{
		Cols:           80,
		Rows:           24,
		DirectoryToken: "tok1992",
		Notify: func() {
			select {
			case wakes <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("default shell failed instead of falling back to cmd.exe: %v", err)
	}
	t.Cleanup(shell.Close)

	if shell.Kind() != shellkind.Cmd {
		t.Fatalf("shell.Kind() = %v, want %v", shell.Kind(), shellkind.Cmd)
	}
	if !shell.Write([]byte("echo fallback-ok\r\n")) {
		t.Fatal("Write refused")
	}
	untilWindows(t, shell, wakes, "fallback-ok")
}

func TestExplicitRestrictedShellDoesNotFallBack(t *testing.T) {
	dir := t.TempDir()
	restricted := denyExecuteFile(t, dir, "powershell.exe")

	shell, err := Start(Config{
		Shell: restricted,
		Cols:  80,
		Rows:  24,
	})
	if err == nil {
		shell.Close()
		t.Fatal("expected restricted explicit shell to fail")
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("err = %v, want ERROR_ACCESS_DENIED", err)
	}
}

func TestPolicyRestrictedShellFallsBackWithoutLeakingPrimaryArgs(t *testing.T) {
	for _, policyErr := range []error{
		windows.ERROR_ACCESS_DISABLED_BY_POLICY,
		windows.ERROR_ACCESS_DISABLED_NO_SAFER_UI_BY_POLICY,
	} {
		t.Run(policyErr.Error(), func(t *testing.T) {
			cmdPath, err := exec.LookPath("cmd.exe")
			if err != nil {
				t.Fatal(err)
			}
			var attempted []string
			previous := createProcessFn
			createProcessFn = func(appName, commandLine *uint16, procSecurity, threadSecurity *windows.SecurityAttributes, inheritHandles bool, creationFlags uint32, env *uint16, currentDir *uint16, startupInfo *windows.StartupInfo, outProcInfo *windows.ProcessInformation) error {
				cmdLine := windows.UTF16PtrToString(commandLine)
				attempted = append(attempted, cmdLine)
				if strings.Contains(strings.ToLower(cmdLine), "powershell.exe") {
					return policyErr
				}
				return previous(appName, commandLine, procSecurity, threadSecurity, inheritHandles, creationFlags, env, currentDir, startupInfo, outProcInfo)
			}
			t.Cleanup(func() { createProcessFn = previous })

			wakes := make(chan struct{}, 1)
			shell, err := Start(Config{
				Shell:          `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
				FallbackShells: []string{cmdPath},
				UserArgs:       []string{"-NoProfile"},
				DirectoryToken: "tok1992",
				Cols:           80,
				Rows:           24,
				Notify: func() {
					select {
					case wakes <- struct{}{}:
					default:
					}
				},
			})
			if err != nil {
				t.Fatalf("Start failed instead of falling back: %v", err)
			}
			t.Cleanup(shell.Close)

			if len(attempted) != 2 {
				t.Fatalf("attempted %d launches (%q), want 2", len(attempted), attempted)
			}
			if !strings.Contains(strings.ToLower(attempted[0]), "-encodedcommand") {
				t.Fatalf("primary powershell launch = %q, want PowerShell integration args", attempted[0])
			}
			if strings.Contains(strings.ToLower(attempted[1]), "-encodedcommand") || strings.Contains(strings.ToLower(attempted[1]), "-noprofile") {
				t.Fatalf("fallback cmd launch = %q, must not inherit PowerShell args", attempted[1])
			}
			if shell.Kind() != shellkind.Cmd {
				t.Fatalf("shell.Kind() = %v, want %v", shell.Kind(), shellkind.Cmd)
			}
			if !shell.Write([]byte("echo policy-fallback-ok\r\n")) {
				t.Fatal("Write refused")
			}
			untilWindows(t, shell, wakes, "policy-fallback-ok")
		})
	}
}

func TestNonPolicyErrorDoesNotFallBack(t *testing.T) {
	var attempts int
	previous := createProcessFn
	createProcessFn = func(appName, commandLine *uint16, procSecurity, threadSecurity *windows.SecurityAttributes, inheritHandles bool, creationFlags uint32, env *uint16, currentDir *uint16, startupInfo *windows.StartupInfo, outProcInfo *windows.ProcessInformation) error {
		attempts++
		return windows.ERROR_FILE_NOT_FOUND
	}
	t.Cleanup(func() { createProcessFn = previous })

	shell, err := Start(Config{
		Shell:          `C:\no-such-shell.exe`,
		FallbackShells: []string{`C:\Windows\System32\cmd.exe`},
		Cols:           80,
		Rows:           24,
	})
	if err == nil {
		shell.Close()
		t.Fatal("expected ERROR_FILE_NOT_FOUND to fail")
	}
	if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Fatalf("err = %v, want ERROR_FILE_NOT_FOUND", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (must not fall back on non-policy error)", attempts)
	}
}

func TestAllRestrictedCandidatesReturnFirstError(t *testing.T) {
	var attempts int
	previous := createProcessFn
	createProcessFn = func(appName, commandLine *uint16, procSecurity, threadSecurity *windows.SecurityAttributes, inheritHandles bool, creationFlags uint32, env *uint16, currentDir *uint16, startupInfo *windows.StartupInfo, outProcInfo *windows.ProcessInformation) error {
		attempts++
		if attempts == 1 {
			return windows.ERROR_ACCESS_DISABLED_BY_POLICY
		}
		return windows.ERROR_ACCESS_DENIED
	}
	t.Cleanup(func() { createProcessFn = previous })

	shell, err := Start(Config{
		Shell:          `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`,
		FallbackShells: []string{`C:\Windows\System32\cmd.exe`},
		Cols:           80,
		Rows:           24,
	})
	if err == nil {
		shell.Close()
		t.Fatal("expected failure when all candidates are restricted")
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DISABLED_BY_POLICY) {
		t.Fatalf("err = %v, want first error ERROR_ACCESS_DISABLED_BY_POLICY", err)
	}
}
