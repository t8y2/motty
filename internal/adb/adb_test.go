package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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
		case "devices":
			os.Stdout.WriteString("List of devices attached\nR58M123 device model:Test_Phone transport_id:1\n")
		case "connect":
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
