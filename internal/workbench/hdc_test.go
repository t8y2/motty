package workbench

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"

	"motty/internal/hdc"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func TestHDCHostRoundTripAndValidation(t *testing.T) {
	host := Host{Label: "Harmony", Address: " 127.0.0.1:5555 ", Protocol: protocolHDC, User: "root", Port: 22, AutoMirror: true}
	host.normalizeEndpoint()
	if host.Address != "127.0.0.1:5555" || host.User != "" || host.Port != 0 || host.AutoMirror {
		t.Fatalf("normalized HDC host = %+v", host)
	}
	transport := host.transport()
	if transport.Protocol != "hdc" || transport.AutoMirror || transport.Proxy != nil || transport.Credential != "" {
		t.Fatalf("saved HDC transport = %+v", transport)
	}
	var restored Host
	restored.Address = host.Address
	if !restored.applyTransport(transport) || restored.Protocol != protocolHDC {
		t.Fatal("saved HDC host did not round-trip")
	}
	for _, valid := range []string{"HDC123", "127.0.0.1:5555", "[fd00::8]:5555"} {
		if !validEndpoint(protocolHDC, valid) {
			t.Errorf("HDC selector %q was rejected", valid)
		}
	}
	for _, invalid := range []string{"", "-t", "two devices", "line\nbreak"} {
		if validEndpoint(protocolHDC, invalid) {
			t.Errorf("HDC selector %q was accepted", invalid)
		}
	}
	broken := Host{Address: "two devices"}
	if broken.applyTransport(savedTransport{Protocol: "hdc"}) {
		t.Fatal("saved invalid HDC selector was accepted")
	}
	if hostSheetProtocolOf(Host{Protocol: protocolHDC}) != "hdc" {
		t.Fatal("Excel export does not name the HDC protocol")
	}
	if transport, ok := hostSheetTransport("hdc"); !ok || transport.Protocol != "hdc" {
		t.Fatal("Excel import does not read the HDC protocol")
	}
	saved := savedHost{ID: "host_hdc", Label: "Harmony", Address: "HDC123", savedTransport: savedTransport{Protocol: "hdc"}}
	hosts, _ := decodeHosts([]savedHost{saved}, nil, 1)
	if len(hosts) != 1 || hosts[0].Protocol != protocolHDC || hosts[0].Address != "HDC123" {
		t.Fatalf("decoded HDC hosts = %+v", hosts)
	}
	if protocolHostProtocol("hdc") != protocolHDC {
		t.Fatal("headless catalog does not name the HDC protocol")
	}
}

func TestHDCFormBuildsAHostWithNoPortOrMirror(t *testing.T) {
	state := newTestState(t, testOptions(t))
	editor := &state.editor
	editor.reset()
	editor.setProtocol(protocolHDC)
	if editor.connectionType() != connectionHDC {
		t.Fatal("editor protocol did not select the HDC connection type")
	}
	editor.address.Insert("bad selector")
	if got := editor.validate(state.hosts, 0, state.messages); got != state.messages.Tools.HDCInvalid {
		t.Fatalf("validation error = %q, want %q", got, state.messages.Tools.HDCInvalid)
	}
	editor.address = text.Editor{}
	editor.address.Insert("127.0.0.1:5555")
	if got := editor.validate(state.hosts, 0, state.messages); got != "" {
		t.Fatalf("valid HDC selector was rejected: %q", got)
	}
	host := editor.host(0)
	if host.Protocol != protocolHDC || host.Port != 0 || host.User != "" || host.Credential != "" || host.AutoMirror {
		t.Fatalf("built HDC host = %+v", host)
	}
	if rows := state.hostEndpointRows(); rows != 2 {
		t.Fatalf("HDC endpoint rows = %d, want 2", rows)
	}
	state.openNewHostDialog()
	chooseNewHostType(state, connectionHDC)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogADBDetect); !ok {
		t.Fatal("HDC form has no device detection button")
	}
	if _, ok := hitByID(canvas, hitDialogADBAutoMirror); ok {
		t.Fatal("HDC form shows the Android screen-mirroring checkbox")
	}
}

func TestHDCDeviceScanFillsASingleConnectedDevice(t *testing.T) {
	options := testOptions(t)
	var scannedSelector string
	options.HDCDevices = func(_ context.Context, selector string) ([]hdc.Device, error) {
		scannedSelector = selector
		return []hdc.Device{{Serial: "HDC123", State: "device"}}, nil
	}
	state := newTestState(t, options)
	state.openNewHostDialog()
	chooseNewHostType(state, connectionHDC)
	state.scanADBDevices()
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return state.editor.value(fieldAddress) == "HDC123"
	}, "HDC scan did not fill the connected device")
	if scannedSelector != "" {
		t.Fatalf("scan selector = %q, want empty", scannedSelector)
	}
	if state.dialogError != "" {
		t.Fatalf("dialog error = %q", state.dialogError)
	}
	if len(state.editor.adbDevices) != 1 || state.editor.adbDevices[0].Serial != "HDC123" {
		t.Fatalf("detected devices = %#v", state.editor.adbDevices)
	}
}

func TestHDCScanExplainsMissingHDC(t *testing.T) {
	options := testOptions(t)
	options.HDCDevices = func(context.Context, string) ([]hdc.Device, error) {
		return nil, hdc.ErrHDCNotFound
	}
	state := newTestState(t, options)
	state.openNewHostDialog()
	chooseNewHostType(state, connectionHDC)
	state.scanADBDevices()
	waitForCondition(t, 2*time.Second, func() bool {
		state.drainAI()
		return !state.editor.adbScanning && state.dialogError != ""
	}, "HDC scan did not report the missing executable")
	if state.dialogError != state.messages.Tools.HDCNotFound {
		t.Fatalf("dialog error = %q, want %q", state.dialogError, state.messages.Tools.HDCNotFound)
	}
}

func TestHDCConnectionChecksTargetsAndOpensTheFileBackend(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	binDir := t.TempDir()
	program := filepath.Join(binDir, "hdc")
	script := `#!/bin/sh
if [ "$1" = "list" ] && [ "$2" = "targets" ]; then
	echo "HDC123 USB Connected localhost hdc"
	exit 0
fi
if [ "$1" = "tconn" ]; then
	echo "Connect OK"
	exit 0
fi
echo "[Fail]Unknown operation command"
exit 1
`
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	state := newTestState(t, testOptions(t))

	host := Host{Protocol: protocolHDC, Address: "HDC123"}
	host.normalizeEndpoint()
	conn := state.newHDCConn(host, nil)
	waitForCondition(t, 5*time.Second, func() bool {
		return conn.Status().Phase == sshconn.PhaseConnected
	}, "HDC connection did not connect")
	if conn.Status().Method != "hdc" {
		t.Fatalf("connection method = %q, want hdc", conn.Status().Method)
	}
	remote, err := conn.OpenSFTP()
	if err != nil {
		t.Fatal(err)
	}
	if !sftpclient.IsDevice(remote) {
		t.Fatal("HDC connection did not open the device file backend")
	}
	_ = remote.Close()

	missing := Host{Protocol: protocolHDC, Address: "MISSING"}
	missing.normalizeEndpoint()
	failed := state.newHDCConn(missing, nil)
	waitForCondition(t, 5*time.Second, func() bool {
		return failed.Status().Phase == sshconn.PhaseFailed
	}, "missing HDC device did not fail")
	if err := failed.Status().Err; err == nil || !strings.Contains(err.Error(), "HDC device MISSING is not connected") {
		t.Fatalf("missing device error = %v", err)
	}
}
