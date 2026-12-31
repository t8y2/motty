package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func handleLogcatHelperShell(serial string, args []string) bool {
	if os.Getenv("MOTTY_ADB_LOGCAT_SHELL") != "1" {
		return false
	}
	if marker := os.Getenv("MOTTY_ADB_ARGS_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte(strings.Join(append([]string{"-s", serial, "shell"}, args...), "\n")), 0o600)
	}
	if legacy, ok := os.LookupEnv("MOTTY_ADB_SHELL_LEGACY_STDOUT"); ok {
		command := ""
		if len(args) > 0 {
			command = args[len(args)-1]
		}
		if strings.HasPrefix(strings.TrimSpace(command), "ps -A") {
			// Emulate old toolbox ps: unknown options exit 0 with no rows.
			return true
		}
		os.Stdout.WriteString(legacy)
		return true
	}
	if out := os.Getenv("MOTTY_ADB_SHELL_STDOUT"); out != "" {
		os.Stdout.WriteString(out)
	}
	if errOut := os.Getenv("MOTTY_ADB_SHELL_STDERR"); errOut != "" {
		os.Stderr.WriteString(errOut)
	}
	if codeText := os.Getenv("MOTTY_ADB_SHELL_EXIT"); codeText != "" {
		code, _ := strconv.Atoi(codeText)
		os.Exit(code)
	}
	return true
}

func handleLogcatHelperCommand(serial string, args []string) {
	if marker := os.Getenv("MOTTY_ADB_ARGS_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte(strings.Join(append([]string{"-s", serial, "logcat"}, args...), "\n")), 0o600)
	}
	if mode := os.Getenv("MOTTY_ADB_LOGCAT_REJECT_PID"); mode != "" {
		for _, arg := range args {
			if strings.HasPrefix(arg, "--pid=") {
				if mode == "stdout" {
					// Emulate Android 5/6 shell v1: stderr is merged into
					// stdout and exit code is not propagated (0).
					os.Stdout.WriteString("Unrecognized Option " + arg + "\n")
					os.Stdout.WriteString("Usage: logcat [options] [filterspecs]\n")
					os.Exit(0)
				}
				os.Stderr.WriteString("logcat: unrecognized option '" + arg + "'\n")
				os.Exit(1)
			}
		}
	}
	if os.Getenv("MOTTY_ADB_LOGCAT_OVERSIZED") == "1" {
		os.Stdout.WriteString("first line\n")
		os.Stdout.WriteString(strings.Repeat("x", 2048) + "\n")
		os.Stdout.WriteString("after oversized\n")
		return
	}
	if out := os.Getenv("MOTTY_ADB_LOGCAT_STDOUT"); out != "" {
		os.Stdout.WriteString(out)
	}
	if errOut := os.Getenv("MOTTY_ADB_LOGCAT_STDERR"); errOut != "" {
		os.Stderr.WriteString(errOut)
	}
	if os.Getenv("MOTTY_ADB_LOGCAT_HANG") == "1" {
		time.Sleep(30 * time.Second)
	}
	if codeText := os.Getenv("MOTTY_ADB_LOGCAT_EXIT"); codeText != "" {
		code, _ := strconv.Atoi(codeText)
		os.Exit(code)
	}
}

func TestLogcatArgsValidatesAndBuildsCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		opts    LogcatOptions
		want    []string
		wantErr error
	}{
		{
			name: "default",
			opts: LogcatOptions{},
			want: []string{"logcat", "-v", "threadtime"},
		},
		{
			name: "buffer and pid",
			opts: LogcatOptions{Buffer: LogcatBufferMain, PID: 4321},
			want: []string{"logcat", "-v", "threadtime", "-b", "main", "--pid=4321"},
		},
		{
			name: "crash buffer omits pid filter",
			opts: LogcatOptions{Buffer: LogcatBufferCrash, PID: 4321},
			want: []string{"logcat", "-v", "threadtime", "-b", "crash"},
		},
		{
			name: "default buffer omits pid filter",
			opts: LogcatOptions{PID: 4321},
			want: []string{"logcat", "-v", "threadtime"},
		},
		{
			name:    "invalid buffer",
			opts:    LogcatOptions{Buffer: LogcatBuffer("evil;rm")},
			wantErr: ErrInvalidLogcatBuffer,
		},
		{
			name:    "negative pid",
			opts:    LogcatOptions{PID: -1},
			wantErr: ErrInvalidLogcatPID,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LogcatArgs(tc.opts)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("LogcatArgs(%+v) err = %v, want %v", tc.opts, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LogcatArgs(%+v) unexpected err = %v", tc.opts, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LogcatArgs(%+v) = %q, want %q", tc.opts, got, tc.want)
			}
		})
	}
}

func TestClearLogcatArgsValidatesAndBuildsCommand(t *testing.T) {
	got, err := ClearLogcatArgs(LogcatBufferDefault)
	if err != nil || !reflect.DeepEqual(got, []string{"logcat", "-c"}) {
		t.Fatalf("ClearLogcatArgs(default) = %q, %v", got, err)
	}
	got, err = ClearLogcatArgs(LogcatBufferSystem)
	if err != nil || !reflect.DeepEqual(got, []string{"logcat", "-b", "system", "-c"}) {
		t.Fatalf("ClearLogcatArgs(system) = %q, %v", got, err)
	}
	if _, err := ClearLogcatArgs(LogcatBuffer("bad")); !errors.Is(err, ErrInvalidLogcatBuffer) {
		t.Fatalf("ClearLogcatArgs(bad) err = %v", err)
	}
}

func TestNormalizePackageName(t *testing.T) {
	for _, valid := range []string{
		"com.example.app",
		"com.example.app:remote",
		"org.foo_bar-1.svc",
		"  com.demo.app  ",
	} {
		got, ok := NormalizePackageName(valid)
		if !ok || got != strings.TrimSpace(valid) {
			t.Errorf("NormalizePackageName(%q) = %q, %v", valid, got, ok)
		}
	}
	for _, invalid := range []string{
		"",
		"-s",
		"com.example.app;id",
		"com.example app",
		"com.example\napp",
		"com.example$(id)",
		"包名",
		strings.Repeat("a", 257),
	} {
		if got, ok := NormalizePackageName(invalid); ok {
			t.Errorf("NormalizePackageName(%q) = %q, true", invalid, got)
		}
	}
}

func TestParsePIDsDeduplicatesAndIgnoresGarbage(t *testing.T) {
	got := ParsePIDs(" 1234  5678 1234 0 -5 abc 9012\r\n")
	want := []int{1234, 5678, 9012}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParsePIDs() = %v, want %v", got, want)
	}
	if got := ParsePIDs("not a pid"); got != nil {
		t.Fatalf("ParsePIDs(invalid) = %v, want nil", got)
	}
}

func TestStreamLogcatDeliversLinesPassesWirelessSerialAndArgs(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "args")
	t.Setenv("MOTTY_ADB_ARGS_MARKER", marker)
	t.Setenv("MOTTY_ADB_LOGCAT_STDOUT", "12-24 20:45:01.123  1234  5678 I Demo: hello\n12-24 20:45:01.456  1234  5678 E Demo: boom\n")

	client := Client{ADB: helperExecutable(t)}
	var started atomic.Bool
	var lines []string
	err := client.StreamLogcat(
		context.Background(),
		"",
		"192.168.1.8:5555",
		LogcatOptions{Buffer: LogcatBufferMain, PID: 1234},
		4096,
		func() { started.Store(true) },
		func(line []byte) bool {
			lines = append(lines, string(line))
			return true
		},
	)
	if err != nil {
		t.Fatalf("StreamLogcat() error = %v", err)
	}
	if !started.Load() {
		t.Fatal("onStart was not called")
	}
	wantLines := []string{
		"12-24 20:45:01.123  1234  5678 I Demo: hello\n",
		"12-24 20:45:01.456  1234  5678 E Demo: boom\n",
	}
	if !reflect.DeepEqual(lines, wantLines) {
		t.Fatalf("lines = %q, want %q", lines, wantLines)
	}
	rawArgs, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{"-s", "192.168.1.8:5555", "logcat", "-v", "threadtime", "-b", "main", "--pid=1234"}
	if got := strings.Split(string(rawArgs), "\n"); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("adb args = %q, want %q", got, wantArgs)
	}
}

func TestStreamLogcatSkipsOversizedLinesWithoutStopping(t *testing.T) {
	t.Setenv("MOTTY_ADB_LOGCAT_OVERSIZED", "1")
	client := Client{ADB: helperExecutable(t)}
	var lines []string
	err := client.StreamLogcat(context.Background(), "", "R58M123", LogcatOptions{}, 128, nil, func(line []byte) bool {
		lines = append(lines, strings.TrimSpace(string(line)))
		return true
	})
	if err != nil {
		t.Fatalf("StreamLogcat() error = %v", err)
	}
	want := []string{"first line", "after oversized"}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}

func TestStreamLogcatStopsCleanlyOnCallbackFalseAndCancel(t *testing.T) {
	t.Run("callback returns false", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_LOGCAT_STDOUT", "line1\nline2\n")
		t.Setenv("MOTTY_ADB_LOGCAT_HANG", "1")
		client := Client{ADB: helperExecutable(t)}
		var lines []string
		start := time.Now()
		err := client.StreamLogcat(context.Background(), "", "R58M123", LogcatOptions{}, 1024, nil, func(line []byte) bool {
			lines = append(lines, strings.TrimSpace(string(line)))
			return false
		})
		if err != nil {
			t.Fatalf("StreamLogcat() error = %v, want nil", err)
		}
		if len(lines) != 1 || lines[0] != "line1" {
			t.Fatalf("lines = %q", lines)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("StreamLogcat took too long to stop: %v", time.Since(start))
		}
	})

	t.Run("context canceled", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_LOGCAT_STDOUT", "ready\n")
		t.Setenv("MOTTY_ADB_LOGCAT_HANG", "1")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		client := Client{ADB: helperExecutable(t)}
		start := time.Now()
		err := client.StreamLogcat(ctx, "", "R58M123", LogcatOptions{}, 1024, nil, func(line []byte) bool {
			cancel()
			return true
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("StreamLogcat() error = %v, want context.Canceled", err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("StreamLogcat took too long to cancel: %v", time.Since(start))
		}
	})
}

func TestStreamLogcatReportsStderrOnNonZeroExit(t *testing.T) {
	t.Setenv("MOTTY_ADB_LOGCAT_STDERR", "error: device 'R58M123' not found\n")
	t.Setenv("MOTTY_ADB_LOGCAT_EXIT", "1")
	client := Client{ADB: helperExecutable(t)}
	err := client.StreamLogcat(context.Background(), "", "R58M123", LogcatOptions{}, 1024, nil, func([]byte) bool {
		return true
	})
	if err == nil || !strings.Contains(err.Error(), "device 'R58M123' not found") {
		t.Fatalf("StreamLogcat() err = %v", err)
	}
}

func TestStreamLogcatRetriesWithoutPIDOnOldAndroid(t *testing.T) {
	for _, mode := range []string{"1", "stdout"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			t.Setenv("MOTTY_ADB_LOGCAT_STDOUT", "12-24 20:45:01.123  1234  5678 I Demo: hello\n")
			t.Setenv("MOTTY_ADB_LOGCAT_REJECT_PID", mode)
			client := Client{ADB: helperExecutable(t)}
			var lines []string
			err := client.StreamLogcat(context.Background(), "", "R58M123", LogcatOptions{Buffer: LogcatBufferMain, PID: 1234}, 1024, nil, func(line []byte) bool {
				lines = append(lines, string(line))
				return true
			})
			if err != nil {
				t.Fatalf("StreamLogcat() err = %v", err)
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "Demo: hello") {
				t.Fatalf("lines = %q", lines)
			}
		})
	}
}

func TestStreamLogcatDoesNotMisclassifyThreadtimeUsageLine(t *testing.T) {
	want := "12-24 20:45:01.123  1234  5678 I Demo: unrecognized option --pid=1234\n"
	t.Setenv("MOTTY_ADB_LOGCAT_STDOUT", want)
	marker := filepath.Join(t.TempDir(), "logcat-args")
	t.Setenv("MOTTY_ADB_ARGS_MARKER", marker)
	client := Client{ADB: helperExecutable(t)}
	var lines []string
	err := client.StreamLogcat(context.Background(), "", "R58M123", LogcatOptions{Buffer: LogcatBufferMain, PID: 1234}, 1024, nil, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	})
	if err != nil {
		t.Fatalf("StreamLogcat() err = %v", err)
	}
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "--pid=1234") {
		t.Fatalf("unexpected retry without --pid: %s", string(raw))
	}
}

func TestClearLogcatPassesBufferAndReportsError(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "clear-args")
	t.Setenv("MOTTY_ADB_ARGS_MARKER", marker)
	client := Client{ADB: helperExecutable(t)}
	if err := client.ClearLogcat(context.Background(), "", "192.168.1.8:5555", LogcatBufferCrash); err != nil {
		t.Fatalf("ClearLogcat() error = %v", err)
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-s", "192.168.1.8:5555", "logcat", "-b", "crash", "-c"}
	if got := strings.Split(string(raw), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("clear args = %q, want %q", got, want)
	}

	t.Setenv("MOTTY_ADB_LOGCAT_STDERR", "failed to clear the 'crash' log")
	t.Setenv("MOTTY_ADB_LOGCAT_EXIT", "1")
	err = client.ClearLogcat(context.Background(), "", "192.168.1.8:5555", LogcatBufferCrash)
	if err == nil || !strings.Contains(err.Error(), "failed to clear") {
		t.Fatalf("ClearLogcat() err = %v", err)
	}
}

func TestResolvePackagePIDs(t *testing.T) {
	t.Run("multiple pids", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "pidof-args")
		t.Setenv("MOTTY_ADB_LOGCAT_SHELL", "1")
		t.Setenv("MOTTY_ADB_ARGS_MARKER", marker)
		t.Setenv("MOTTY_ADB_SHELL_STDOUT", "1234 5678\n")
		client := Client{ADB: helperExecutable(t)}
		pids, err := client.ResolvePackagePIDs(context.Background(), "", "R58M123", "com.example.app")
		if err != nil {
			t.Fatalf("ResolvePackagePIDs() err = %v", err)
		}
		if !reflect.DeepEqual(pids, []int{1234, 5678}) {
			t.Fatalf("pids = %v, want [1234 5678]", pids)
		}
		raw, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"-s", "R58M123", "shell", "pidof 'com.example.app'"}
		if got := strings.Split(string(raw), "\n"); !reflect.DeepEqual(got, want) {
			t.Fatalf("pidof args = %q, want %q", got, want)
		}
	})

	t.Run("not running exits 1 silently", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_LOGCAT_SHELL", "1")
		t.Setenv("MOTTY_ADB_SHELL_EXIT", "1")
		client := Client{ADB: helperExecutable(t)}
		_, err := client.ResolvePackagePIDs(context.Background(), "", "R58M123", "com.example.app")
		if !errors.Is(err, ErrProcessNotFound) {
			t.Fatalf("err = %v, want ErrProcessNotFound", err)
		}
	})

	t.Run("adb transport error is not masked as not found", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_LOGCAT_SHELL", "1")
		t.Setenv("MOTTY_ADB_SHELL_STDERR", "error: device offline\n")
		t.Setenv("MOTTY_ADB_SHELL_EXIT", "1")
		client := Client{ADB: helperExecutable(t)}
		_, err := client.ResolvePackagePIDs(context.Background(), "", "R58M123", "com.example.app")
		if err == nil || errors.Is(err, ErrProcessNotFound) || !strings.Contains(err.Error(), "device offline") {
			t.Fatalf("err = %v, want device offline error", err)
		}
	})

	t.Run("merged stdout error is not masked as not found", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_LOGCAT_SHELL", "1")
		t.Setenv("MOTTY_ADB_SHELL_STDOUT", "/system/bin/sh: pidof: not found\n")
		t.Setenv("MOTTY_ADB_SHELL_EXIT", "1")
		client := Client{ADB: helperExecutable(t)}
		_, err := client.ResolvePackagePIDs(context.Background(), "", "R58M123", "com.example.app")
		if err == nil || errors.Is(err, ErrProcessNotFound) || !strings.Contains(err.Error(), "pidof: not found") {
			t.Fatalf("err = %v, want pidof not found error", err)
		}
	})

	t.Run("invalid package rejected", func(t *testing.T) {
		client := Client{ADB: helperExecutable(t)}
		if _, err := client.ResolvePackagePIDs(context.Background(), "", "R58M123", "bad;cmd"); !errors.Is(err, ErrInvalidPackageName) {
			t.Fatalf("err = %v, want ErrInvalidPackageName", err)
		}
	})
}

func TestLimitedBufferCapsMemory(t *testing.T) {
	buf := &limitedBuffer{limit: 8}
	n, err := buf.Write([]byte("1234567890"))
	if err != nil || n != 10 {
		t.Fatalf("Write() = %d, %v", n, err)
	}
	if buf.String() != "12345678" {
		t.Fatalf("String() = %q, want 12345678", buf.String())
	}
}

func TestParseProcessList(t *testing.T) {
	modern := "  PID NAME\n 100 [kworker/0:1]\n 200 system_server\n 305 com.example.app\n 305 com.example.app\n 410 com.android.systemui\n 500 ps\n"
	procs := ParseProcessList(modern)
	want := []LogcatProcess{
		{PID: 410, Name: "com.android.systemui"},
		{PID: 305, Name: "com.example.app"},
		{PID: 200, Name: "system_server"},
	}
	if !reflect.DeepEqual(procs, want) {
		t.Fatalf("modern ParseProcessList() = %+v, want %+v", procs, want)
	}

	legacy := "USER     PID   PPID  VSIZE  RSS     WCHAN    PC         NAME\nu0_a55   1234  400   100000 50000 ffffffff 00000000 S com.legacy.app\nroot     2     0     0      0     ffffffff 00000000 S [kthreadd]\n"
	legacyProcs := ParseProcessList(legacy)
	wantLegacy := []LogcatProcess{{PID: 1234, Name: "com.legacy.app"}}
	if !reflect.DeepEqual(legacyProcs, wantLegacy) {
		t.Fatalf("legacy ParseProcessList() = %+v, want %+v", legacyProcs, wantLegacy)
	}
}

func TestListProcessesFallsBackToLegacyPS(t *testing.T) {
	t.Setenv("MOTTY_ADB_LOGCAT_SHELL", "1")
	t.Setenv("MOTTY_ADB_SHELL_LEGACY_STDOUT", "USER PID PPID VSIZE RSS WCHAN PC S NAME\nu0_a55 1234 400 100000 50000 ffffffff 00000000 S com.legacy.app\n")
	client := Client{ADB: helperExecutable(t)}
	procs, err := client.ListProcesses(context.Background(), "", "R58M123")
	if err != nil {
		t.Fatalf("ListProcesses() err = %v", err)
	}
	want := []LogcatProcess{{PID: 1234, Name: "com.legacy.app"}}
	if !reflect.DeepEqual(procs, want) {
		t.Fatalf("ListProcesses() = %+v, want %+v", procs, want)
	}
}

func FuzzParsePIDs(f *testing.F) {
	for _, seed := range []string{"", "1234", "1234 5678 1234", "0 -1 abc", "999999999999999999999"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		seen := make(map[int]bool)
		for _, pid := range ParsePIDs(input) {
			if pid <= 0 {
				t.Fatalf("non-positive pid %d", pid)
			}
			if seen[pid] {
				t.Fatalf("duplicate pid %d", pid)
			}
			seen[pid] = true
		}
	})
}
