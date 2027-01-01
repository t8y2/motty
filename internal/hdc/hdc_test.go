package hdc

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
	"strings"
	"testing"
	"time"

	"motty/internal/device"
)

func TestParseTargetsReadsPlainRows(t *testing.T) {
	output := "[Empty]\n" +
		"R58M123\n" +
		"192.168.1.8:5555\n" +
		"[fd00::8]:5555\n" +
		"R58M123\n" +
		"[Fail]Device not founded or connected.\n\n"
	want := []Device{
		{Serial: "R58M123", State: "device"},
		{Serial: "192.168.1.8:5555", State: "device"},
		{Serial: "[fd00::8]:5555", State: "device"},
	}
	if got := ParseTargets(output); !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseTargets() = %#v, want %#v", got, want)
	}
}

func TestParseTargetsReadsVerboseRows(t *testing.T) {
	output := "connect-key1            USB     Connected       localhost       hdc\n" +
		"127.0.0.1:5555          TCP     Offline         localhost       hdc\n" +
		"ABC                     USB     Unauthorized    My_Phone        hdc\n" +
		"XYZ                     USB     Ready           Test            hdc\n" +
		"THREE                   USB     Offline\n" +
		"FOUR                    USB     Connected       Pixel\n"
	want := []Device{
		{Serial: "connect-key1", State: "device", Model: "localhost"},
		{Serial: "127.0.0.1:5555", State: "offline", Model: "localhost"},
		{Serial: "ABC", State: "unauthorized", Model: "My_Phone"},
		{Serial: "XYZ", State: "device", Model: "Test"},
		{Serial: "THREE", State: "offline"},
		{Serial: "FOUR", State: "device", Model: "Pixel"},
	}
	if got := ParseTargets(output); !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseTargets() = %#v, want %#v", got, want)
	}
}

func TestParseTargetsEmptyOutputHasNoDevices(t *testing.T) {
	for _, output := range []string{"", "\n", "[Empty]\n", "[empty]\n", "[Fail]Device not founded or connected.\n"} {
		if got := ParseTargets(output); len(got) != 0 {
			t.Errorf("ParseTargets(%q) = %#v, want none", output, got)
		}
	}
}

func TestNormalizeSelectorAcceptsUSBWirelessAndIPPort(t *testing.T) {
	for _, value := range []string{"R58M123", "192.168.1.8:5555", "[fd00::8]:5555"} {
		normalized, ok := NormalizeSelector(" " + value + " ")
		if !ok || normalized != value {
			t.Errorf("NormalizeSelector(%q) = %q, %v", value, normalized, ok)
		}
	}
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
	for _, value := range []string{"R58M123", "host:0", "host:65536", "host:http", ":5555"} {
		if IsNetworkSelector(value) {
			t.Errorf("IsNetworkSelector(%q) = true", value)
		}
	}
}

func TestDevicesRunsHDCAndParsesItsOutput(t *testing.T) {
	client := Client{HDC: helperExecutable(t)}
	devices, err := client.Devices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Serial != "R58M123" || devices[0].State != "device" {
		t.Fatalf("devices = %#v", devices)
	}
}

func TestDiscoverConnectsAWirelessSelectorBeforeListing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "connect")
	t.Setenv("MOTTY_HDC_CONNECT_MARKER", marker)
	t.Setenv("MOTTY_HDC_HELPER_DEVICES", "192.168.1.8:5555 TCP Connected localhost hdc\n")
	devices, err := (Client{HDC: helperExecutable(t)}).Discover(context.Background(), "192.168.1.8:5555")
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Serial != "192.168.1.8:5555" || devices[0].State != "device" {
		t.Fatalf("devices = %#v", devices)
	}
	if got := connectedSelectors(t, marker); !reflect.DeepEqual(got, []string{"192.168.1.8:5555"}) {
		t.Fatalf("hdc tconn was asked for %q", got)
	}
}

func TestDiscoverLeavesSelectorsHDCAlreadyListsAlone(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "connect")
	t.Setenv("MOTTY_HDC_CONNECT_MARKER", marker)
	client := Client{HDC: helperExecutable(t)}
	for _, selector := range []string{"", "R58M123", "two devices"} {
		devices, err := client.Discover(context.Background(), selector)
		if err != nil {
			t.Fatalf("Discover(%q) error = %v", selector, err)
		}
		if len(devices) != 1 || devices[0].Serial != "R58M123" {
			t.Fatalf("Discover(%q) devices = %#v", selector, devices)
		}
	}
	if got := connectedSelectors(t, marker); got != nil {
		t.Fatalf("hdc tconn ran for selectors hdc already lists: %q", got)
	}
}

func TestDiscoverReportsAWirelessSelectorThatIsNotInTheList(t *testing.T) {
	t.Setenv("MOTTY_HDC_HELPER_DEVICES", "R58M123 USB Connected localhost hdc\n")
	devices, err := (Client{HDC: helperExecutable(t)}).Discover(context.Background(), "192.168.1.8:5555")
	if !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("Discover error = %v, want %v", err, ErrConnectFailed)
	}
	if len(devices) != 1 || devices[0].Serial != "R58M123" {
		t.Fatalf("a failed connect hid the devices hdc knows: %#v", devices)
	}
}

func TestExecutableFindsHDCInDefaultLocation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the Unix fallback layout")
	}
	home := t.TempDir()
	t.Setenv("PATH", "")
	for _, name := range []string{"OHOS_SDK_HOME", "OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "HDC_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	stubLoginShellEnv(t, shellEnv{})

	var sdkDir string
	if runtime.GOOS == "darwin" {
		sdkDir = filepath.Join(home, "Library", "OpenHarmony", "Sdk", "default", "toolchains")
	} else {
		sdkDir = filepath.Join(home, ".local", "bin")
	}
	hdcPath := filepath.Join(sdkDir, executableName("hdc", runtime.GOOS))
	if err := os.MkdirAll(sdkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hdcPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, hdcPath)
	}
	if got != hdcPath {
		t.Fatalf("Executable() = %q, want %q", got, hdcPath)
	}
}

func TestExecutableFindsHDCFromLoginShellPATH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	for _, name := range []string{"OHOS_SDK_HOME", "OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "HDC_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	customDir := filepath.Join(t.TempDir(), "custom-tools")
	hdcPath := filepath.Join(customDir, executableName("hdc", runtime.GOOS))
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hdcPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{path: customDir})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, hdcPath)
	}
	if got != hdcPath {
		t.Fatalf("Executable() = %q, want %q", got, hdcPath)
	}
}

func TestExecutableFindsHDCFromLoginShellSDKRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	for _, name := range []string{"OHOS_SDK_HOME", "OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "HDC_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	sdkRoot := filepath.Join(t.TempDir(), "command-line-tools", "sdk")
	toolchains := filepath.Join(sdkRoot, "default", "openharmony", "toolchains")
	hdcPath := filepath.Join(toolchains, executableName("hdc", runtime.GOOS))
	if err := os.MkdirAll(toolchains, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hdcPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{devecoSDKHome: sdkRoot})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, hdcPath)
	}
	if got != hdcPath {
		t.Fatalf("Executable() = %q, want %q", got, hdcPath)
	}
}

func TestExecutableFindsHDCFromEnvironmentSDKRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "HDC_HOME"} {
		t.Setenv(name, "")
	}
	sdkRoot := filepath.Join(t.TempDir(), "openharmony")
	toolchains := filepath.Join(sdkRoot, "toolchains")
	hdcPath := filepath.Join(toolchains, executableName("hdc", runtime.GOOS))
	if err := os.MkdirAll(toolchains, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hdcPath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OHOS_SDK_HOME", sdkRoot)
	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{})
	got, err := (Client{}).Executable()
	if err != nil {
		t.Fatalf("Executable() error = %v, want %q", err, hdcPath)
	}
	if got != hdcPath {
		t.Fatalf("Executable() = %q, want %q", got, hdcPath)
	}
}

func TestExecutableReportsMissingHDC(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PATH", "")
	for _, name := range []string{"OHOS_SDK_HOME", "OHOS_BASE_SDK_HOME", "DEVECO_SDK_HOME", "HDC_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	stubFallbackLocations(t)
	stubLoginShellEnv(t, shellEnv{})
	if _, err := (Client{}).Executable(); !errors.Is(err, ErrHDCNotFound) {
		t.Fatalf("Executable() error = %v, want %v", err, ErrHDCNotFound)
	}
}

func TestHDCCandidatePathsCoverPlatformLocations(t *testing.T) {
	darwinPaths := hdcCandidatePaths("darwin", "/Users/zjf", "")
	for _, want := range []string{
		"/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc",
		"/opt/homebrew/bin/hdc",
		"/usr/local/bin/hdc",
	} {
		if !slices.Contains(darwinPaths, want) {
			t.Errorf("darwin paths %v missing %q", darwinPaths, want)
		}
	}
	linuxPaths := hdcCandidatePaths("linux", "/home/alice", "")
	for _, want := range []string{
		filepath.Join("/home/alice", "command-line-tools", "sdk", "default", "openharmony", "toolchains", "hdc"),
		"/usr/local/bin/hdc",
	} {
		if !slices.Contains(linuxPaths, want) {
			t.Errorf("linux paths %v missing %q", linuxPaths, want)
		}
	}
}

func TestParseShellEnvExtractsPATHAndSDKRoots(t *testing.T) {
	output := "welcome to zsh\n" +
		"PATH=/usr/bin:/bin\n" +
		"PATH=/Users/zjf/command-line-tools/sdk/default/openharmony/toolchains:/usr/bin\n" +
		"OHOS_SDK_HOME=/Users/zjf/openharmony\n" +
		"OHOS_BASE_SDK_HOME=/opt/ohos-base\n" +
		"DEVECO_SDK_HOME=/Users/zjf/command-line-tools/sdk\n" +
		"HDC_HOME=/Users/zjf/hdc-toolchains\n"
	got := parseShellEnv(output)
	want := shellEnv{
		path:            "/Users/zjf/command-line-tools/sdk/default/openharmony/toolchains:/usr/bin",
		ohosSDKHome:     "/Users/zjf/openharmony",
		ohosBaseSDKHome: "/opt/ohos-base",
		devecoSDKHome:   "/Users/zjf/command-line-tools/sdk",
		hdcHome:         "/Users/zjf/hdc-toolchains",
	}
	if got != want {
		t.Fatalf("parseShellEnv() = %#v, want %#v", got, want)
	}
}

func TestRunnerRunReportsExitStatusAndOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	runner := Runner{HDC: shellHelperHDC(t), Serial: "device-1"}
	out, err := runner.Run("printf listed; echo denied >&2; exit 1")
	if err == nil || !strings.Contains(err.Error(), "denied") || !strings.Contains(err.Error(), "exit status 1") {
		t.Fatalf("Run error = %v, want the command message and status", err)
	}
	if !strings.Contains(string(out), "listed") {
		t.Fatalf("Run output = %q, want it to keep the command output", out)
	}
	out, err = runner.Run("printf ok")
	if err != nil || string(out) != "ok" {
		t.Fatalf("Run success = %q, %v", out, err)
	}
}

func TestRunnerFileStreamsUseHDCFileTransfer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	runner := Runner{HDC: shellHelperHDC(t), Serial: "device-1"}
	remote := filepath.Join(t.TempDir(), "file.bin")

	writer, err := runner.OpenWrite(remote, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("first\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(remote); err != nil || string(data) != "first\n" {
		t.Fatalf("sent data = %q, %v", data, err)
	}

	writer, err = runner.OpenWrite(remote, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("second\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(remote); err != nil || string(data) != "first\nsecond\n" {
		t.Fatalf("appended data = %q, %v", data, err)
	}

	reader, err := runner.OpenRead(remote)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if string(data) != "first\nsecond\n" {
		t.Fatalf("received data = %q", data)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	if reader, err := runner.OpenRead(missing); err == nil {
		_ = reader.Close()
		t.Fatal("OpenRead of a missing file succeeded")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenRead missing error = %v, want os.ErrNotExist", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if writer, err := runner.OpenWriteContext(ctx, remote, false); err == nil {
		_, _ = writer.Write([]byte("cancelled"))
		if err := writer.Close(); err == nil {
			t.Fatal("cancelled send succeeded")
		}
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled open error = %v, want context.Canceled", err)
	}
}

func TestRunnerWriteModesKeepCreateExclusiveAndAppendDistinct(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	runner := Runner{HDC: shellHelperHDC(t), Serial: "device-1"}
	ctx := context.Background()

	newPath := filepath.Join(t.TempDir(), "new.txt")
	writer, err := runner.OpenWriteMode(ctx, newPath, device.WriteExclusive)
	if err != nil {
		t.Fatalf("exclusive create of a new file: %v", err)
	}
	if _, err := writer.Write([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(newPath); err != nil || string(data) != "one" {
		t.Fatalf("exclusive create data = %q, %v", data, err)
	}
	if writer, err := runner.OpenWriteMode(ctx, newPath, device.WriteExclusive); err == nil {
		_ = writer.Close()
		t.Fatal("exclusive create of an existing file succeeded")
	} else if !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create error = %v, want os.ErrExist", err)
	}

	missingAppend := filepath.Join(t.TempDir(), "missing.txt")
	writer, err = runner.OpenWriteMode(ctx, missingAppend, device.WriteAppend)
	if err != nil {
		t.Fatalf("append to a missing file: %v", err)
	}
	if _, err := writer.Write([]byte("fresh")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(missingAppend); err != nil || string(data) != "fresh" {
		t.Fatalf("append created data = %q, %v", data, err)
	}
	writer, err = runner.OpenWriteMode(ctx, missingAppend, device.WriteAppend)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("more")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(missingAppend); err != nil || string(data) != "freshmore" {
		t.Fatalf("appended data = %q, %v", data, err)
	}

	writer, err = runner.OpenWriteMode(ctx, missingAppend, device.WriteTruncate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("replace")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(missingAppend); err != nil || string(data) != "replace" {
		t.Fatalf("truncate data = %q, %v", data, err)
	}

	denied := filepath.Join(t.TempDir(), "denied", "file")
	if writer, err := runner.OpenWriteMode(ctx, denied, device.WriteAppend); err == nil {
		_ = writer.Close()
		t.Fatal("append to a denied path succeeded")
	} else if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("genuine recv failure was treated as missing: %v", err)
	}
}

func TestOpenReadContextCancelsFileRecv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	runner := Runner{HDC: shellHelperHDC(t), Serial: "device-1"}
	remote := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(remote, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTY_HDC_SLOW_RECV", "1")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	reader, err := runner.OpenReadContext(ctx, remote)
	if err == nil {
		_ = reader.Close()
		t.Fatal("cancelled receive succeeded")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("receive error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancelled receive took %v", elapsed)
	}
}

func TestOutputBoundsAndReportsFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	client := Client{HDC: shellHelperHDC(t)}
	out, err := client.Output(context.Background(), client.HDC, "device-1", "printf hello", 10)
	if err != nil || string(out) != "hello" {
		t.Fatalf("Output = %q, %v", out, err)
	}
	if _, err := client.Output(context.Background(), client.HDC, "device-1", "printf 123456789012345", 5); err == nil {
		t.Fatal("Output over the limit succeeded")
	}
	if _, err := client.Output(context.Background(), client.HDC, "device-1", "echo bad >&2; exit 4", 100); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("Output failure = %v", err)
	}
}

func TestStreamShellHandsOverLinesAndStopsCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	client := Client{HDC: shellHelperHDC(t)}
	var lines []string
	err := client.StreamShell(context.Background(), client.HDC, "device-1", "printf 'a\\nb\\n'", 100, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"a", "b"}) {
		t.Fatalf("streamed lines = %#v", lines)
	}
	lines = nil
	err = client.StreamShell(context.Background(), client.HDC, "device-1", "printf 'a\\nb\\n'", 100, func(line []byte) bool {
		lines = append(lines, string(line))
		return false
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(lines, []string{"a"}) {
		t.Fatalf("stopped stream lines = %#v", lines)
	}
}

func helperExecutable(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTTY_HDC_HELPER", "1")
	return executable
}

// shellHelperHDC writes a fake hdc that runs shell commands locally and copies
// files for `hdc file send` and `hdc file recv`.
func shellHelperHDC(t *testing.T) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "hdc")
	script := `#!/bin/sh
if [ "$1" = "-t" ]; then shift 2; fi
case "$1" in
shell)
	shift
	exec /bin/sh -c "$1" 2>&1
	;;
file)
	action="$2"
	first="$3"
	second="$4"
	case "$action" in
	send)
		cp "$first" "$second"
		echo "FileTransfer finish"
		;;
	recv)
		case "$first" in
		*denied*)
			echo "Permission denied" >&2
			exit 1
			;;
		esac
		if [ -n "$MOTTY_HDC_SLOW_RECV" ]; then sleep 5; fi
		cp "$first" "$second"
		echo "FileTransfer finish"
		;;
	*)
		echo "[Fail]Unknown file option: $action"
		exit 1
		;;
	esac
	;;
*)
	echo "[Fail]Unknown operation command"
	exit 1
	;;
esac
`
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return program
}

func TestMain(m *testing.M) {
	if os.Getenv("MOTTY_HDC_HELPER") == "1" {
		switch os.Args[1] {
		case "list":
			if output, ok := os.LookupEnv("MOTTY_HDC_HELPER_DEVICES"); ok {
				os.Stdout.WriteString(output)
				return
			}
			os.Stdout.WriteString("R58M123 USB Connected localhost hdc\n")
		case "tconn":
			if marker := os.Getenv("MOTTY_HDC_CONNECT_MARKER"); marker != "" {
				if file, err := os.OpenFile(marker, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					file.WriteString(os.Args[2] + "\n")
					file.Close()
				}
			}
			if os.Getenv("MOTTY_HDC_CONNECT_FAIL") == "1" {
				os.Stdout.WriteString("[Fail]Connect failed\n")
				return
			}
			os.Stdout.WriteString("Connect OK\n")
		}
		return
	}
	os.Exit(m.Run())
}

func connectedSelectors(t *testing.T, marker string) []string {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		return nil
	}
	return strings.Fields(string(data))
}

func stubFallbackLocations(t *testing.T) {
	t.Helper()
	previous := hdcFallbackPaths
	hdcFallbackPaths = func(string, string, string) []string { return nil }
	t.Cleanup(func() { hdcFallbackPaths = previous })
}

func stubLoginShellEnv(t *testing.T, env shellEnv) {
	t.Helper()
	previous := readLoginShellEnv
	readLoginShellEnv = func() shellEnv { return env }
	t.Cleanup(func() { readLoginShellEnv = previous })
}

// Ensure the helper script path is executable and the test does not hang on a
// missing shell.
func TestShellHelperRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	if err := exec.Command(shellHelperHDC(t), "-t", "dev", "shell", "echo hi").Run(); err != nil {
		t.Fatalf("helper script failed: %v", err)
	}
}
