package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
		if !isNetworkSelector(value) {
			t.Errorf("isNetworkSelector(%q) = false", value)
		}
	}
	for _, value := range []string{"R58M123", "adb-device._tcp", "host:0", "host:65536", "host:http", ":5555"} {
		if isNetworkSelector(value) {
			t.Errorf("isNetworkSelector(%q) = true", value)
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

func TestScrcpyEnvironmentFindsTheResolvedADB(t *testing.T) {
	t.Setenv("PATH", "/existing/bin")
	environment := envWithADB("/sdk/platform-tools/adb")
	want := "PATH=" + filepath.Join("/sdk", "platform-tools") + string(os.PathListSeparator) + "/existing/bin"
	found := false
	for _, entry := range environment {
		if entry == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("environment does not contain %q: %q", want, environment)
	}
}

func TestMissingToolsHaveDistinctErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := (Client{ADB: missing}).Devices(context.Background()); err == nil {
		t.Fatal("Devices accepted a missing adb executable")
	}
	if err := (Client{ADB: helperExecutable(t), Scrcpy: missing}).Launch("R58M123"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Launch error = %v, want a start failure", err)
	}
	if err := (Client{Scrcpy: missing}).Launch("--help"); !errors.Is(err, ErrInvalidSelector) {
		t.Fatalf("Launch option error = %v", err)
	}
}

func TestLaunchRejectsAnInvalidSelectorBeforeStarting(t *testing.T) {
	if err := (Client{Scrcpy: helperExecutable(t)}).Launch("bad selector"); !errors.Is(err, ErrInvalidSelector) {
		t.Fatalf("Launch error = %v", err)
	}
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
