package adb

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func TestParseDevicesIgnoresDaemonNoiseAndKeepsDeviceState(t *testing.T) {
	output := "* daemon not running; starting now at tty:1\n" +
		"* daemon started successfully\n" +
		"List of devices attached\n" +
		"R58M123 device product:OPPO model:OPPO_A92 device:OPPO transport_id:1\n" +
		"192.168.1.8:5555 offline model:Pixel_8\n" +
		"USB99 no permissions (missing udev rules)\n" +
		"adb: failed to check device: no devices\n\n"
	want := []Device{
		{Serial: "R58M123", State: "device", Model: "OPPO_A92"},
		{Serial: "192.168.1.8:5555", State: "offline", Model: "Pixel_8"},
		{Serial: "USB99", State: "no permissions"},
	}
	if got := ParseDevices(output); !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseDevices() = %#v, want %#v", got, want)
	}
}

func TestParseDevicesDoesNotRepeatASerial(t *testing.T) {
	got := ParseDevices("serial device\nserial offline\n")
	if len(got) != 1 || got[0].Serial != "serial" || got[0].State != "device" {
		t.Fatalf("duplicate rows = %#v", got)
	}
}

func TestNormalizeSelectorAcceptsUSBWirelessAndMDNS(t *testing.T) {
	for _, value := range []string{"R58M123", "192.168.1.8:5555", "[fd00::8]:5555", "adb-R58M123-_adb-tls-connect._tcp"} {
		normalized, ok := NormalizeSelector(" " + value + " ")
		if !ok || normalized != value {
			t.Errorf("NormalizeSelector(%q) = %q, %v", value, normalized, ok)
		}
	}
}

func TestNormalizeSelectorRejectsEmptyOptionsAndWhitespace(t *testing.T) {
	for _, value := range []string{"", "--help", "two devices", "line\nbreak", "tab\tname", strings.Repeat("x", 257)} {
		if normalized, ok := NormalizeSelector(value); ok {
			t.Errorf("NormalizeSelector(%q) = %q, true", value, normalized)
		}
	}
}

func TestNetworkSelectorNeedsARealHostAndPort(t *testing.T) {
	for _, value := range []string{"192.168.1.8:5555", "[fd00::8]:5555"} {
		if !IsNetworkSelector(value) {
			t.Errorf("IsNetworkSelector(%q) = false", value)
		}
	}
	for _, value := range []string{"R58M123", "adb-device._tcp", "host:0", "host:65536", "host:http", ":5555"} {
		if IsNetworkSelector(value) {
			t.Errorf("IsNetworkSelector(%q) = true", value)
		}
	}
}

func TestDevicesRunsADBAndParsesItsOutput(t *testing.T) {
	executable := helperExecutable(t)
	client := Client{ADB: executable}
	devices, err := client.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Serial != "R58M123" || devices[0].State != "device" {
		t.Fatalf("devices = %#v", devices)
	}
}

func TestConnectUsesTheWirelessSelectorAsOneArgument(t *testing.T) {
	client := Client{ADB: helperExecutable(t)}
	if err := client.Connect(context.Background(), "192.168.1.8:5555"); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverConnectsAWirelessSelectorBeforeListing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "connect")
	t.Setenv("MOTTY_ADB_CONNECT_MARKER", marker)
	t.Setenv("MOTTY_ADB_HELPER_DEVICES", "List of devices attached\n192.168.1.8:5555 device model:Pixel_8\n")
	devices, err := (Client{ADB: helperExecutable(t)}).Discover(context.Background(), "192.168.1.8:5555")
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Serial != "192.168.1.8:5555" || devices[0].State != "device" {
		t.Fatalf("devices = %#v", devices)
	}
	if got := connectedSelectors(t, marker); !reflect.DeepEqual(got, []string{"192.168.1.8:5555"}) {
		t.Fatalf("adb connect was asked for %q", got)
	}
}

func TestDiscoverLeavesSelectorsADBAlreadyListsAlone(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "connect")
	t.Setenv("MOTTY_ADB_CONNECT_MARKER", marker)
	client := Client{ADB: helperExecutable(t)}
	for _, selector := range []string{"", "R58M123", "adb-R58M123-_adb-tls-connect._tcp", "two devices"} {
		devices, err := client.Discover(context.Background(), selector)
		if err != nil {
			t.Fatalf("Discover(%q) error = %v", selector, err)
		}
		if len(devices) != 1 || devices[0].Serial != "R58M123" {
			t.Fatalf("Discover(%q) devices = %#v", selector, devices)
		}
	}
	if got := connectedSelectors(t, marker); got != nil {
		t.Fatalf("adb connect ran for selectors adb already lists: %q", got)
	}
}

// adb reports a refused connection in its output and, on some versions, still
// exits 0: the device list is what tells whether the connect took.
func TestDiscoverReportsAWirelessSelectorThatIsNotInTheList(t *testing.T) {
	for _, exitStatus := range []string{"0", "1"} {
		t.Run("connect exits "+exitStatus, func(t *testing.T) {
			t.Setenv("MOTTY_ADB_CONNECT_EXIT", exitStatus)
			t.Setenv("MOTTY_ADB_HELPER_DEVICES", "List of devices attached\nR58M123 device model:Test_Phone\n")
			devices, err := (Client{ADB: helperExecutable(t)}).Discover(context.Background(), "192.168.1.8:5555")
			if !errors.Is(err, ErrConnectFailed) {
				t.Fatalf("Discover error = %v, want %v", err, ErrConnectFailed)
			}
			if len(devices) != 1 || devices[0].Serial != "R58M123" {
				t.Fatalf("a failed connect hid the devices adb knows: %#v", devices)
			}
		})
	}
}

func TestDownloadWaitsForADBReadCompletion(t *testing.T) {
	for _, test := range []struct {
		name     string
		exitCode int
		want     string
	}{
		{name: "complete", want: "payload"},
		{name: "failed after partial output", exitCode: 1, want: "previous contents"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runner := Runner{ADB: helperExecutable(t), Serial: "test-device"}
			t.Setenv("MOTTY_ADB_READ_EXIT", strconv.Itoa(test.exitCode))
			worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
				return sftpclient.OpenDevice(runner), nil
			}, nil)
			defer worker.Close()

			target := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(target, []byte("previous contents"), 0o600); err != nil {
				t.Fatal(err)
			}
			if !worker.Download("/file", target) {
				t.Fatal("ADB download was not queued")
			}

			select {
			case result := <-worker.Results():
				var exitErr *exec.ExitError
				if test.exitCode == 0 {
					if result.Err != nil {
						t.Fatal(result.Err)
					}
				} else if !errors.As(result.Err, &exitErr) || exitErr.ExitCode() != test.exitCode {
					t.Fatalf("download error = %v, want exit status %d", result.Err, test.exitCode)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("ADB download did not finish")
			}

			got, err := os.ReadFile(target)
			if err != nil || string(got) != test.want {
				t.Fatalf("destination = %q, err = %v, want %q", got, err, test.want)
			}
		})
	}
}

func connectedSelectors(t *testing.T, marker string) []string {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		return nil
	}
	return strings.Fields(string(data))
}

func TestScrcpyCommandPassesTheSelectorWithoutAShell(t *testing.T) {
	command := scrcpyCommand("scrcpy", "R58M123")
	want := []string{"scrcpy", "--serial", "R58M123"}
	if !reflect.DeepEqual(command.Args, want) {
		t.Fatalf("scrcpy args = %q, want %q", command.Args, want)
	}
}

func TestLaunchStartsScrcpyWithTheSelector(t *testing.T) {
	executable := helperExecutable(t)
	marker := filepath.Join(t.TempDir(), "scrcpy")
	t.Setenv("MOTTY_SCRCPY_HELPER", "1")
	t.Setenv("MOTTY_SCRCPY_MARKER", marker)
	client := Client{ADB: executable, Scrcpy: executable}
	if err := client.Launch("R58M123"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		if err == nil {
			if string(data) != "R58M123" {
				t.Fatalf("scrcpy serial = %q", data)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("scrcpy did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLaunchRejectsAnInvalidSelectorBeforeStarting(t *testing.T) {
	if err := (Client{Scrcpy: helperExecutable(t)}).Launch("bad selector"); !errors.Is(err, ErrInvalidSelector) {
		t.Fatalf("Launch error = %v", err)
	}
}

func TestExecutableFindsADBInDefaultSDKLocation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	localAppData := filepath.Join(home, "AppData", "Local")
	t.Setenv("LOCALAPPDATA", localAppData)

	var sdkDir string
	switch runtime.GOOS {
	case "darwin":
		sdkDir = filepath.Join(home, "Library", "Android", "sdk", "platform-tools")
	case "windows":
		sdkDir = filepath.Join(localAppData, "Android", "Sdk", "platform-tools")
	default:
		sdkDir = filepath.Join(home, "Android", "Sdk", "platform-tools")
	}
	adbPath := filepath.Join(sdkDir, executableName("adb", runtime.GOOS))
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubLoginShellEnv(t, shellEnv{})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, adbPath)
	}
	if got != adbPath {
		t.Fatalf("Executable() = %q, want %q", got, adbPath)
	}
}

func TestExecutableFindsADBFromLoginShellPATH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))

	customDir := filepath.Join(t.TempDir(), "custom-tools")
	adbPath := filepath.Join(customDir, executableName("adb", runtime.GOOS))
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{path: customDir})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, adbPath)
	}
	if got != adbPath {
		t.Fatalf("Executable() = %q, want %q", got, adbPath)
	}
}

func TestExecutableFindsADBFromLoginShellAndroidHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))

	sdkRoot := filepath.Join(t.TempDir(), "android-sdk")
	platformTools := filepath.Join(sdkRoot, "platform-tools")
	adbPath := filepath.Join(platformTools, executableName("adb", runtime.GOOS))
	if err := os.MkdirAll(platformTools, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{androidHome: sdkRoot})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, adbPath)
	}
	if got != adbPath {
		t.Fatalf("Executable() = %q, want %q", got, adbPath)
	}
}

func TestScrcpyExecutableFindsScrcpyFromLoginShellPATH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	customDir := filepath.Join(t.TempDir(), "custom-scrcpy")
	scrcpyPath := filepath.Join(customDir, executableName("scrcpy", runtime.GOOS))
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scrcpyPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{path: customDir})
	got, err := (Client{}).ScrcpyExecutable()
	if err != nil {
		t.Fatalf("ScrcpyExecutable() error = %v, want %q", err, scrcpyPath)
	}
	if got != scrcpyPath {
		t.Fatalf("ScrcpyExecutable() = %q, want %q", got, scrcpyPath)
	}
}

func TestADBCandidateDirsCoverPlatformSDKAndPackageManagers(t *testing.T) {
	darwinDirs := adbCandidateDirs("darwin", "/Users/zjf", "")
	for _, want := range []string{
		filepath.Join("/Users/zjf", "Library", "Android", "sdk", "platform-tools"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	} {
		if !slices.Contains(darwinDirs, want) {
			t.Errorf("darwin dirs %v missing %q", darwinDirs, want)
		}
	}

	linuxDirs := adbCandidateDirs("linux", "/home/alice", "")
	for _, want := range []string{
		filepath.Join("/home/alice", "Android", "Sdk", "platform-tools"),
		"/usr/local/bin",
	} {
		if !slices.Contains(linuxDirs, want) {
			t.Errorf("linux dirs %v missing %q", linuxDirs, want)
		}
	}

	winDirs := adbCandidateDirs("windows", `C:\Users\alice`, `C:\Users\alice\AppData\Local`)
	for _, want := range []string{
		filepath.Join(`C:\Users\alice\AppData\Local`, "Android", "Sdk", "platform-tools"),
		filepath.Join(`C:\Users\alice`, "scoop", "shims"),
	} {
		if !slices.Contains(winDirs, want) {
			t.Errorf("windows dirs %v missing %q", winDirs, want)
		}
	}
}

func TestScrcpyCandidatePathsCoverPlatformLocations(t *testing.T) {
	darwinPaths := scrcpyCandidatePaths("darwin", "/Users/zjf")
	for _, want := range []string{
		"/Applications/scrcpy.app/Contents/MacOS/scrcpy",
		"/opt/homebrew/bin/scrcpy",
		"/usr/local/bin/scrcpy",
	} {
		if !slices.Contains(darwinPaths, want) {
			t.Errorf("darwin scrcpy paths %v missing %q", darwinPaths, want)
		}
	}
}

func TestParseShellEnvExtractsPATHAndAndroidRoots(t *testing.T) {
	output := "welcome to zsh\n" +
		"PATH=/usr/bin:/bin\n" +
		"PATH=/Users/zjf/Library/Android/sdk/platform-tools:/opt/homebrew/bin:/usr/bin\n" +
		"ANDROID_HOME=/Users/zjf/Library/Android/sdk\n" +
		"ANDROID_SDK_ROOT=/opt/android-sdk\n"
	got := parseShellEnv(output)
	want := shellEnv{
		path:           "/Users/zjf/Library/Android/sdk/platform-tools:/opt/homebrew/bin:/usr/bin",
		androidHome:    "/Users/zjf/Library/Android/sdk",
		androidSDKRoot: "/opt/android-sdk",
	}
	if got != want {
		t.Fatalf("parseShellEnv() = %#v, want %#v", got, want)
	}
}

func stubFallbackLocations(t *testing.T) {
	t.Helper()
	previousADB := adbFallbackDirs
	previousScrcpy := scrcpyFallbackPaths
	adbFallbackDirs = func(string, string, string) []string { return nil }
	scrcpyFallbackPaths = func(string, string) []string { return nil }
	t.Cleanup(func() {
		adbFallbackDirs = previousADB
		scrcpyFallbackPaths = previousScrcpy
	})
}

func stubLoginShellEnv(t *testing.T, env shellEnv) {
	t.Helper()
	previous := readLoginShellEnv
	readLoginShellEnv = func() shellEnv { return env }
	t.Cleanup(func() { readLoginShellEnv = previous })
}

func helperExecutable(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTY_ADB_HELPER", "1")
	return executable
}

func TestMain(m *testing.M) {
	if os.Getenv("MOTTY_SCRCPY_HELPER") == "1" && len(os.Args) > 2 && os.Args[1] == "--serial" {
		if marker := os.Getenv("MOTTY_SCRCPY_MARKER"); marker != "" {
			_ = os.WriteFile(marker, []byte(os.Args[2]), 0o600)
		}
		return
	}
	if os.Getenv("MOTTY_ADB_HELPER") == "1" {
		switch os.Args[1] {
		case "-s":
			switch os.Args[3] {
			case "shell":
				if handleLogcatHelperShell(os.Args[2], os.Args[4:]) {
					return
				}
				os.Stdout.WriteString("-rw------- 1 shell shell 7 2026-12-06 11:00 /file\n")
			case "exec-out":
				if os.Getenv("MOTTY_ADB_READ_EXIT") == "1" {
					os.Stdout.WriteString("pay")
					os.Exit(1)
				}
				os.Stdout.WriteString("payload")
			case "logcat":
				handleLogcatHelperCommand(os.Args[2], os.Args[4:])
				return
			}
		case "devices":
			if output, ok := os.LookupEnv("MOTTY_ADB_HELPER_DEVICES"); ok {
				os.Stdout.WriteString(output)
				return
			}
			os.Stdout.WriteString("List of devices attached\nR58M123 device model:Test_Phone transport_id:1\n")
		case "mdns":
			if status := os.Getenv("MOTTY_ADB_MDNS_EXIT"); status != "" {
				os.Stderr.WriteString("unknown command mdns\n")
				code, _ := strconv.Atoi(status)
				os.Exit(code)
			}
			output := os.Getenv("MOTTY_ADB_HELPER_MDNS")
			if output == "" {
				output = "List of discovered mdns services\n"
			}
			os.Stdout.WriteString(output)
		case "pair":
			if marker := os.Getenv("MOTTY_ADB_PAIR_MARKER"); marker != "" {
				input, err := io.ReadAll(os.Stdin)
				if err != nil || len(os.Args) != 3 {
					os.Exit(2)
				}
				_ = os.WriteFile(marker, []byte(os.Args[2]+"\n"+string(input)), 0o600)
			}
			if sleep := os.Getenv("MOTTY_ADB_PAIR_SLEEP_MS"); sleep != "" {
				ms, _ := strconv.Atoi(sleep)
				time.Sleep(time.Duration(ms) * time.Millisecond)
			}
			if output := os.Getenv("MOTTY_ADB_HELPER_PAIR_OUTPUT"); output != "" {
				os.Stdout.WriteString(output)
			}
			if status := os.Getenv("MOTTY_ADB_HELPER_PAIR_EXIT"); status != "" {
				code, _ := strconv.Atoi(status)
				os.Exit(code)
			}
		case "connect":
			if marker := os.Getenv("MOTTY_ADB_CONNECT_MARKER"); marker != "" {
				if file, err := os.OpenFile(marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					file.WriteString(os.Args[2] + "\n")
					file.Close()
				}
			}
			if status := os.Getenv("MOTTY_ADB_CONNECT_EXIT"); status != "" {
				os.Stdout.WriteString("cannot connect to " + os.Args[2] + ": Connection refused\n")
				code, _ := strconv.Atoi(status)
				os.Exit(code)
			}
			if os.Args[2] != "192.168.1.8:5555" {
				os.Exit(2)
			}
		}
		return
	}
	os.Exit(m.Run())
}

func FuzzParseDevices(f *testing.F) {
	for _, seed := range []string{"", "List of devices attached\n", "serial device model:Phone\n", "* daemon started successfully\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, output string) {
		for _, device := range ParseDevices(output) {
			if device.Serial == "" || device.State == "" {
				t.Fatalf("incomplete device: %#v", device)
			}
			if strings.ContainsAny(device.Serial, " \t\r\n") {
				t.Fatalf("serial contains whitespace: %q", device.Serial)
			}
		}
	})
}

// The `ls` of older Android versions exits 1 when a single entry is denied. The
// listing it printed must reach the file backend.
func TestRunReturnsTheOutputOfAFailedCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	program := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nshift 3\nexec /bin/sh -c \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := (Runner{ADB: program, Serial: "phone-B"}).Run("echo listed; echo denied >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("Run error = %v, want the message of the command", err)
	}
	if string(out) != "listed\n" {
		t.Fatalf("Run output = %q", out)
	}
}

func TestOpenWriteContextQuotesPathAndCancels(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	program := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nshift 3\nexec /bin/sh -c \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	runner := Runner{ADB: program, Serial: "phone-B"}
	destination := filepath.Join(t.TempDir(), "space ' quote")
	for _, appendMode := range []bool{false, true} {
		writer, err := runner.OpenWriteContext(context.Background(), destination, appendMode)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = writer.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
		if err = writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(destination); err != nil || string(data) != "datadata" {
		t.Fatalf("data=%q, err=%v", data, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if writer, err := runner.OpenWriteContext(ctx, destination, false); err == nil {
		writer.Close()
		t.Fatal("cancelled write started")
	}
}
