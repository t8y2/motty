package workbench

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/adb"
	"motty/internal/sshconn"
)

func TestADBFormShowsOnlyDeviceControls(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogAddress); !ok {
		t.Fatal("ADB form has no device field")
	}
	if _, ok := hitByID(canvas, hitDialogADBDetect); !ok {
		t.Fatal("ADB form has no detect button")
	}
	for _, id := range []gfx.ID{hitDialogUser, hitDialogPort, hitDialogPassword, hitHostProxyConfigure, hitHostJumpConfigure, hitDialogTest} {
		if _, ok := hitByID(canvas, id); ok {
			t.Fatalf("ADB form painted unrelated control %v", id)
		}
	}
}

func TestADBHostRoundTripsWithoutSSHPortOrAccount(t *testing.T) {
	for _, selector := range []string{"R58M123", "192.168.1.8:5555"} {
		t.Run(selector, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.openHostDialog()
			state.editor.setProtocol(protocolADB)
			state.editor.label.Insert("Phone")
			state.editor.address.Insert(selector)
			state.Click(hitDialogSubmit)
			if state.modal != modalNone {
				t.Fatalf("submit error = %q", state.dialogError)
			}
			host := state.hosts[len(state.hosts)-1]
			if host.Protocol != protocolADB || host.Address != selector || host.Port != 0 || host.User != "" || host.target != selector {
				t.Fatalf("saved host = %+v", host)
			}
			transport := host.transport()
			if transport.Protocol != "adb" {
				t.Fatalf("transport = %+v", transport)
			}
			restored := Host{Address: selector}
			if !restored.applyTransport(transport) || restored.Protocol != protocolADB || restored.Port != 0 || restored.User != "" {
				t.Fatalf("restored host = %+v", restored)
			}
		})
	}
}

func TestADBHostRejectsInvalidSelectors(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.label.Insert("Phone")
	for _, selector := range []string{"", "--help", "two devices", "line\nbreak"} {
		state.editor.address = text.Editor{}
		state.editor.address.Insert(selector)
		if got := state.editor.validate(nil, 0, state.messages); got != state.messages.Tools.ADBInvalid {
			t.Errorf("selector %q error = %q", selector, got)
		}
	}
}

func TestADBDiscoveryPopulatesTheDevicePicker(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{{Serial: "R58M123", State: "device", Model: "OPPO_A92"}, {Serial: "192.168.1.8:5555", State: "offline"}}, nil
	}
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery", func() bool { return !state.editor.adbScanning })
	if !reflect.DeepEqual(state.editor.adbDevices, []adb.Device{{Serial: "R58M123", State: "device", Model: "OPPO_A92"}, {Serial: "192.168.1.8:5555", State: "offline"}}) {
		t.Fatalf("devices = %#v", state.editor.adbDevices)
	}
	state.editor.address.Insert("R58M123")
	paintedTexts(state)
	if got := state.editor.form.adbChoice; got != "R58M123 · OPPO A92" {
		t.Fatalf("selected device label = %q", got)
	}
}

func TestADBDiscoveryFillsTheOnlyConnectedDevice(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{{Serial: "R58M123", State: "device", Model: "OPPO_A92"}}, nil
	}
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery", func() bool { return !state.editor.adbScanning })
	if got := state.editor.value(fieldAddress); got != "R58M123" {
		t.Fatalf("the only device did not fill the field: %q", got)
	}
	if state.dialogError != "" {
		t.Fatalf("auto-selected device reported %q", state.dialogError)
	}
}

func TestADBDiscoveryLeavesTheFieldAloneWithSeveralDevices(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{{Serial: "R58M123", State: "device"}, {Serial: "192.168.1.8:5555", State: "offline"}}, nil
	}
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery", func() bool { return !state.editor.adbScanning })
	if got := state.editor.value(fieldAddress); got != "" {
		t.Fatalf("several devices filled the field: %q", got)
	}
}

func TestADBDetectConnectsTheTypedWirelessSelector(t *testing.T) {
	options := testOptions(t)
	asked := make(chan string, 1)
	options.ADBDevices = func(_ context.Context, selector string) ([]adb.Device, error) {
		asked <- selector
		return []adb.Device{{Serial: selector, State: "device", Model: "Pixel_8"}}, nil
	}
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.address.Insert("192.168.1.8:5555")
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery", func() bool { return !state.editor.adbScanning })
	if got := <-asked; got != "192.168.1.8:5555" {
		t.Fatalf("detection was asked about %q", got)
	}
	if state.dialogError != "" {
		t.Fatalf("the connected selector reported %q", state.dialogError)
	}
	if got := state.editor.value(fieldAddress); got != "192.168.1.8:5555" {
		t.Fatalf("detection replaced the typed selector with %q", got)
	}
}

func TestADBDetectReportsAWirelessSelectorADBRefused(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{{Serial: "R58M123", State: "device"}}, fmt.Errorf("%w: 192.168.1.8:5555", adb.ErrConnectFailed)
	}
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.address.Insert("192.168.1.8:5555")
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery", func() bool { return !state.editor.adbScanning })
	if want := fmt.Sprintf(state.messages.Tools.ADBConnectFailedFmt, "192.168.1.8:5555"); state.dialogError != want {
		t.Fatalf("refused connect error = %q, want %q", state.dialogError, want)
	}
	if !reflect.DeepEqual(state.editor.adbDevices, []adb.Device{{Serial: "R58M123", State: "device"}}) {
		t.Fatalf("a refused connect hid the devices adb knows: %#v", state.editor.adbDevices)
	}
}

func TestADBDiscoveryFailureDoesNotPreventSavingASerial(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context, string) ([]adb.Device, error) { return nil, adb.ErrADBNotFound }
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.label.Insert("Phone")
	state.editor.address.Insert("R58M123")
	hosts := len(state.hosts)
	state.scanADBDevices()
	waitUntil(t, state, "ADB discovery failure", func() bool { return !state.editor.adbScanning })
	if state.dialogError != state.messages.Tools.ADBNotFound {
		t.Fatalf("discovery error = %q", state.dialogError)
	}
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || len(state.hosts) != hosts+1 {
		t.Fatalf("manual serial was not saved: modal=%v error=%q", state.modal, state.dialogError)
	}
}

func TestADBConnectionCopyUsesSelectorAndProtocol(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{Protocol: protocolADB, Address: "R58M123"}
	if got := connectionAddressAndPort(host); got != "R58M123" {
		t.Fatalf("copy address = %q", got)
	}
	if got := connectionProtocolName(host); got != "ADB" {
		t.Fatalf("copy protocol = %q", got)
	}
	if got := state.connectionCopyUsername(host); got != "" {
		t.Fatalf("copy username = %q", got)
	}
}

func TestADBHostOpensATab(t *testing.T) {
	options := testOptions(t)
	options.ADBConn = func(Host, func()) Connection {
		// A connection that stays on the connection page: this proves the host
		// became a tab, without starting adb or a shell.
		return &streamConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}, cancel: func() {}}
	}
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	session := state.openHostSession(host)
	if session == nil {
		t.Fatal("an ADB host opened no tab")
	}
	if session.Address != "R58M123" || session.host.Protocol != protocolADB || session.conn == nil {
		t.Fatalf("ADB tab = %+v", session)
	}
}

func TestADBHostMenuOpensScreenMirroring(t *testing.T) {
	options := testOptions(t)
	launched := make(chan string, 1)
	options.LaunchADBMirror = func(serial string) error { launched <- serial; return nil }
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	rightClickHost(state, host.ID)
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitHostMenuMirror); !ok || hit.Disabled {
		t.Fatalf("ADB host menu has no screen mirroring row: %+v found=%v", hit, ok)
	}
	chooseMenu(t, state, hitHostMenuMirror)
	select {
	case got := <-launched:
		if got != "R58M123" {
			t.Fatalf("launched selector = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the menu did not launch scrcpy")
	}
	waitUntil(t, state, "ADB mirror launch", func() bool { return len(state.adbMirroring) == 0 })
	if want := fmt.Sprintf(state.messages.Tools.ADBMirrorLaunchedFmt, host.Label); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}
}

func TestADBMirrorFailureExplainsAMissingScrcpy(t *testing.T) {
	options := testOptions(t)
	options.LaunchADBMirror = func(string) error { return adb.ErrScrcpyNotFound }
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	rightClickHost(state, host.ID)
	chooseMenu(t, state, hitHostMenuMirror)
	waitUntil(t, state, "ADB mirror failure", func() bool { return len(state.adbMirroring) == 0 })
	if state.status != state.messages.Tools.ADBScrcpyNotFound {
		t.Fatalf("status = %q", state.status)
	}
}

func TestADBHostFormSavesAutoMirror(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.label.Insert("Phone")
	state.editor.address.Insert("R58M123")
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogADBAutoMirror); !ok {
		t.Fatal("the ADB form does not offer automatic screen mirroring")
	}
	state.Click(hitDialogADBAutoMirror)
	if !state.editor.autoMirror {
		t.Fatal("the checkbox did not turn on")
	}
	state.Click(hitDialogSubmit)
	host := state.hosts[len(state.hosts)-1]
	if !host.AutoMirror {
		t.Fatalf("saved host = %+v", host)
	}
	if transport := host.transport(); !transport.AutoMirror {
		t.Fatalf("saved transport = %+v", transport)
	}
	restored := Host{Address: "R58M123"}
	if !restored.applyTransport(host.transport()) || !restored.AutoMirror {
		t.Fatalf("restored host = %+v", restored)
	}
}

func TestADBHostFormHidesAutoMirrorFromOtherProtocols(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolSSH)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogADBAutoMirror); ok {
		t.Fatal("an SSH host offers ADB screen mirroring")
	}
}

func TestADBAutoMirrorOpensOnceWhenTheHostConnects(t *testing.T) {
	options := testOptions(t)
	launched := make(chan string, 2)
	options.LaunchADBMirror = func(serial string) error { launched <- serial; return nil }
	options.ADBConn = func(Host, func()) Connection {
		return &streamConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}, cancel: func() {}}
	}
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB, AutoMirror: true})
	session := state.openHostSession(host)
	if session == nil {
		t.Fatal("an ADB host opened no tab")
	}
	state.apply(session, sshconn.Status{Version: 2, Phase: sshconn.PhaseConnected})
	select {
	case got := <-launched:
		if got != "R58M123" {
			t.Fatalf("mirrored serial = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("connecting did not open the screen")
	}
	waitUntil(t, state, "automatic mirror", func() bool { return len(state.adbMirroring) == 0 })
	state.apply(session, sshconn.Status{Version: 3, Phase: sshconn.PhaseConnected})
	select {
	case <-launched:
		t.Fatal("the same session opened a second screen")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestADBTabOffersScreenMirroringInItsTools(t *testing.T) {
	options := testOptions(t)
	launched := make(chan string, 1)
	options.LaunchADBMirror = func(serial string) error { launched <- serial; return nil }
	options.ADBConn = func(Host, func()) Connection {
		return &streamConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}, cancel: func() {}}
	}
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	session := state.openHostSession(host)
	if session == nil {
		t.Fatal("an ADB host opened no tab")
	}
	state.activeSessionID, state.activeSection = session.ID, sectionTerminal
	// The pane's tools are painted once the tab has a terminal; the connection
	// stays on its page, which is enough for the tool itself.
	session.term = &terminal{}
	var list [maxBarTools]barTool
	found := false
	for _, tool := range state.activeTerminalTools(session, &list) {
		if tool.id == hitADBMirror {
			found = true
		}
	}
	if !found {
		t.Fatal("the ADB tab has no screen-mirroring tool")
	}
	state.Click(hitADBMirror)
	select {
	case got := <-launched:
		if got != "R58M123" {
			t.Fatalf("mirrored serial = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the tool did not open the screen")
	}
}

func TestADBConnectionPageOffersScreenMirroring(t *testing.T) {
	options := testOptions(t)
	launched := make(chan string, 1)
	options.LaunchADBMirror = func(serial string) error { launched <- serial; return nil }
	options.ADBConn = func(Host, func()) Connection {
		return &streamConn{status: sshconn.Status{Version: 1, Phase: sshconn.PhaseConnecting}, cancel: func() {}}
	}
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	if session := state.openHostSession(host); session == nil {
		t.Fatal("an ADB host opened no tab")
	}
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitConnMirror); !ok {
		t.Fatal("the connection page has no screen-mirroring button")
	}
	state.Click(hitConnMirror)
	select {
	case got := <-launched:
		if got != "R58M123" {
			t.Fatalf("mirrored serial = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the connection page did not open the screen")
	}
}
