package workbench

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/adb"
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
	options.ADBDevices = func(context.Context) ([]adb.Device, error) {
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

func TestADBDiscoveryFailureDoesNotPreventSavingASerial(t *testing.T) {
	options := testOptions(t)
	options.ADBDevices = func(context.Context) ([]adb.Device, error) { return nil, adb.ErrADBNotFound }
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

func TestADBConnectLaunchesOnceWithoutCreatingATab(t *testing.T) {
	options := testOptions(t)
	started := make(chan string, 2)
	release := make(chan struct{})
	options.LaunchADB = func(selector string) error {
		started <- selector
		<-release
		return nil
	}
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	state.pendingWorkspace, state.pendingPane, state.pendingSplitFrom = 17, 23, 29
	sessions, active := len(state.sessions), state.activeSessionID

	if opened := state.openHostSession(host); opened != nil {
		t.Fatalf("ADB created a session: %+v", opened)
	}
	if opened := state.openHostSession(host); opened != nil {
		t.Fatalf("second ADB open created a session: %+v", opened)
	}
	if got := <-started; got != "R58M123" {
		t.Fatalf("launched selector = %q", got)
	}
	select {
	case <-started:
		t.Fatal("ADB launched twice while the first launch was pending")
	default:
	}
	close(release)
	waitUntil(t, state, "ADB launch", func() bool { return len(state.adbLaunching) == 0 })
	if len(state.sessions) != sessions || state.activeSessionID != active || state.pendingWorkspace != 17 || state.pendingPane != 23 || state.pendingSplitFrom != 29 {
		t.Fatal("ADB launch changed terminal structure or pending state")
	}
	if state.status != "Opened Phone with scrcpy." {
		t.Fatalf("status = %q", state.status)
	}
}

func TestADBLaunchFailureLeavesTerminalStructureUntouched(t *testing.T) {
	options := testOptions(t)
	options.LaunchADB = func(string) error { return errors.New("device unauthorized") }
	state := newTestState(t, options)
	host := addStreamHost(state, Host{Label: "Phone", Address: "R58M123", Protocol: protocolADB})
	if opened := state.openHostSession(host); opened != nil {
		t.Fatalf("ADB created a session: %+v", opened)
	}
	waitUntil(t, state, "ADB launch failure", func() bool { return len(state.adbLaunching) == 0 })
	if len(state.sessions) != 0 || state.activeSessionID != 0 {
		t.Fatal("failed ADB launch created terminal state")
	}
	if state.status != state.messages.Tools.ADBLaunchFailed {
		t.Fatalf("status = %q", state.status)
	}
}

func TestADBHostsAreRejectedFromWorkspaces(t *testing.T) {
	plan := WorkspaceLaunchPlan{Hosts: []Host{{Protocol: protocolADB, Address: "R58M123"}}}
	if err := validateWorkspaceLaunchPlan(plan); err != ErrWorkspaceLaunchADB {
		t.Fatalf("workspace error = %v", err)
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
