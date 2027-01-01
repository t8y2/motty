package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/adb"
	"motty/internal/i18n"

	"github.com/vivaui/viva/text"
)

func TestADBPairingEndpointHeightReservesPairingRows(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	state.editor.setProtocol(protocolADB)
	base := state.hostEndpointHeight(480)
	state.editor.adbPairOpen = true
	withPair := state.hostEndpointHeight(480)
	if want := base + hostFormRowHeight + 24; withPair != want {
		t.Fatalf("pairing endpoint height = %v, want %v", withPair, want)
	}
	state.editor.adbPairStatus = "paired"
	withStatus := state.hostEndpointHeight(480)
	if withStatus != withPair+24 {
		t.Fatalf("pairing status height = %v, want %v", withStatus, withPair+24)
	}
	state.editor.adbPairedHost = "192.0.2.1"
	if got := state.hostEndpointHeight(480); got != withPair+40 {
		t.Fatalf("pairing guidance height = %v, want %v", got, withPair+40)
	}
	state.editor.adbPairError = "failed"
	if got := state.hostEndpointHeight(480); got != withStatus {
		t.Fatalf("pairing error height = %v, want %v", got, withStatus)
	}
}

func TestADBDiscoveredOptions(t *testing.T) {
	tools := i18n.For(i18n.English).Tools
	devices := []adb.Device{
		{Serial: "192.168.1.42:37123", State: "device", Model: "Pixel_9"},
	}
	services := []adb.MDNSService{
		{Name: "adb-pixel", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.42:37123", IsConnect: true},
		{Name: "adb-tablet", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.50:40001", IsConnect: true},
		{Name: "studio-pair", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true},
	}

	options := adbDiscoveredOptions(devices, services, tools)
	if len(options) != 3 {
		t.Fatalf("adbDiscoveredOptions() returned %d options, want 3: %+v", len(options), options)
	}
	if options[0].Kind != adbDiscoveredDevice || options[0].Address != "192.168.1.42:37123" {
		t.Fatalf("unexpected first option: %+v", options[0])
	}
	if options[1].Kind != adbDiscoveredWirelessConnect || options[1].Address != "192.168.1.50:40001" || !strings.Contains(options[1].Label, tools.ADBWirelessConnectTag) {
		t.Fatalf("unexpected second option: %+v", options[1])
	}
	if options[2].Kind != adbDiscoveredWirelessPairing || options[2].Address != "192.168.1.50:41235" || !strings.Contains(options[2].Label, tools.ADBWirelessPairingTag) {
		t.Fatalf("unexpected third option: %+v", options[2])
	}
}

func TestADBDiscoveredOptionsSkipsDuplicates(t *testing.T) {
	tools := i18n.For(i18n.English).Tools
	devices := []adb.Device{
		{Serial: "adb-pixel._adb-tls-connect._tcp", State: "device", Model: "Pixel_9"},
	}
	services := []adb.MDNSService{
		{Name: "adb-pixel", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.42:37123", IsConnect: true},
		{Name: "adb-pixel", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.42:37124", IsConnect: true},
		{Name: "studio-pair", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true},
		{Name: "studio-pair-2", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true},
	}
	options := adbDiscoveredOptions(devices, services, tools)
	if len(options) != 2 {
		t.Fatalf("adbDiscoveredOptions() = %+v, want device and one pairing entry", options)
	}
	if options[0].Kind != adbDiscoveredDevice || options[1].Kind != adbDiscoveredWirelessPairing {
		t.Fatalf("unexpected options: %+v", options)
	}
}

func TestMatchingConnectAddress(t *testing.T) {
	services := []adb.MDNSService{
		{Name: "pair-svc", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true},
		{Name: "conn-svc", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.50:39876", IsConnect: true},
	}
	if got := matchingConnectAddress(services, nil, "192.168.1.50"); got != "192.168.1.50:39876" {
		t.Fatalf("matchingConnectAddress() = %q, want %q", got, "192.168.1.50:39876")
	}
	if got := matchingConnectAddress(services, nil, "10.0.0.2"); got != "" {
		t.Fatalf("matchingConnectAddress(other host) = %q, want empty", got)
	}
	// When a host advertises more than one connect endpoint, prefer the one
	// adb already lists instead of the first mDNS entry.
	services = append(services,
		adb.MDNSService{Name: "stale", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.50:39000", IsConnect: true},
		adb.MDNSService{Name: "live", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.50:39876", IsConnect: true},
	)
	devices := []adb.Device{{Serial: "192.168.1.50:39000", State: "device"}}
	if got := matchingConnectAddress(services, devices, "192.168.1.50"); got != "192.168.1.50:39000" {
		t.Fatalf("matchingConnectAddress(preferred device) = %q, want %q", got, "192.168.1.50:39000")
	}
}

func TestADBPairErrorMessages(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	if got := state.adbPairError(adb.ErrADBNotFound, "192.168.1.50:41235"); got != state.messages.Tools.ADBNotFound {
		t.Fatalf("adbPairError(ErrADBNotFound) = %q, want %q", got, state.messages.Tools.ADBNotFound)
	}
	if got := state.adbPairError(adb.ErrInvalidSelector, "bad"); got != state.messages.Tools.ADBPairInvalidAddress {
		t.Fatalf("adbPairError(ErrInvalidSelector) = %q, want %q", got, state.messages.Tools.ADBPairInvalidAddress)
	}
	if got := state.adbPairError(adb.ErrInvalidPairingCode, "192.168.1.50:41235"); got != state.messages.Tools.ADBPairInvalidCode {
		t.Fatalf("adbPairError(ErrInvalidPairingCode) = %q, want %q", got, state.messages.Tools.ADBPairInvalidCode)
	}
	if got := state.adbPairError(adb.ErrPairTimedOut, "192.168.1.50:41235"); got != fmt.Sprintf(state.messages.Tools.ADBPairTimeoutFmt, "192.168.1.50:41235") {
		t.Fatalf("adbPairError(ErrPairTimedOut) = %q", got)
	}
	if got := state.adbPairError(context.Canceled, "192.168.1.50:41235"); got != "" {
		t.Fatalf("adbPairError(canceled) = %q, want empty", got)
	}
	if got := state.adbPairError(errors.New("boom"), "192.168.1.50:41235"); !strings.Contains(got, "192.168.1.50:41235") {
		t.Fatalf("adbPairError(generic) = %q, want address in message", got)
	}
	if got := adbPairErrorDetail(errors.New("line one\nline two\tboom")); got != "line one line two boom" {
		t.Fatalf("adbPairErrorDetail() = %q, want whitespace collapsed", got)
	}
}

func TestADBScanAddressAfterPairing(t *testing.T) {
	devices := []adb.Device{{Serial: "USB123", State: "device"}}
	if got := adbScanAddress(devices, nil, "192.168.1.50"); got != "" {
		t.Fatalf("selected unrelated device %q", got)
	}
	if got := adbScanAddress(devices, nil, ""); got != "USB123" {
		t.Fatalf("ordinary scan selected %q", got)
	}
	devices[0].Serial = "192.168.1.50:39876"
	if got := adbScanAddress(devices, nil, "192.168.1.50"); got != devices[0].Serial {
		t.Fatalf("paired scan selected %q", got)
	}
}

func TestADBPairScanRequiresUniqueTarget(t *testing.T) {
	const host = "192.0.2.1"
	services := []adb.MDNSService{
		{Address: host + ":39001", IsConnect: true},
		{Address: host + ":39002", IsConnect: true},
	}
	online := adb.Device{Serial: host + ":39003", State: "device"}
	usb := adb.Device{Serial: "USB-other", State: "device"}
	for _, tc := range []struct {
		name     string
		devices  []adb.Device
		services []adb.MDNSService
		want     string
	}{
		{"multiple services", nil, services, ""},
		{"only offline", []adb.Device{{Serial: services[0].Address, State: "offline"}}, services[:1], ""},
		{"unauthorized", []adb.Device{{Serial: services[0].Address, State: "unauthorized"}}, services[:1], ""},
		{"USB and paired device without mDNS", []adb.Device{usb, online}, nil, online.Serial},
		{"stale service", []adb.Device{usb, online}, services[:1], online.Serial},
		{"two online endpoints", []adb.Device{online, {Serial: services[0].Address, State: "device"}}, services, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := adbScanAddress(tc.devices, tc.services, host); got != tc.want {
				t.Fatalf("selected %q, want %q", got, tc.want)
			}
		})
	}
}

func TestADBPairSuccessFillsConnectAddressAndShowsStatus(t *testing.T) {
	state := newTestState(t, Options{
		Invalidate: func() {},
		ADBDevices: func(context.Context, string) ([]adb.Device, error) {
			return []adb.Device{{Serial: "192.168.1.50:39876", State: "device", Model: "Pixel_9"}}, nil
		},
		ADBMDNSServices: func(context.Context) ([]adb.MDNSService, error) {
			return []adb.MDNSService{{Name: "adb-pixel", ServiceType: "_adb-tls-connect._tcp.", Address: "192.168.1.50:39876", IsConnect: true}}, nil
		},
		ADBPair: func(context.Context, string, string) error { return nil },
	})
	state.openNewHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.adbPairOpen = true
	state.editor.adbPairAddress.Insert("192.168.1.50:41235")
	state.editor.adbPairCode.Insert("123456")
	state.pairADBDevice()

	waitForCondition(t, time.Second, func() bool {
		state.drainAI()
		return !state.editor.adbPairing && !state.editor.adbScanning
	}, "pairing and refresh")

	if state.editor.adbPairOpen {
		t.Fatal("pairing section stayed open after a successful pair")
	}
	if state.editor.adbPairError != "" || state.dialogError != "" {
		t.Fatalf("unexpected errors: pair=%q dialog=%q", state.editor.adbPairError, state.dialogError)
	}
	if got := state.editor.value(fieldAddress); got != "192.168.1.50:39876" {
		t.Fatalf("address = %q, want paired connect address", got)
	}
	if want := fmt.Sprintf(state.messages.Tools.ADBPairSuccessFmt, "192.168.1.50"); state.editor.adbPairStatus != want {
		t.Fatalf("pair status = %q, want %q", state.editor.adbPairStatus, want)
	}
	if state.editor.adbPairedHost != "" {
		t.Fatalf("paired state lingered: host=%q", state.editor.adbPairedHost)
	}
}

func TestADBPairSuccessWithoutConnectAddressShowsGuidance(t *testing.T) {
	state := newTestState(t, Options{
		Invalidate: func() {},
		ADBDevices: func(context.Context, string) ([]adb.Device, error) {
			return nil, nil
		},
		ADBMDNSServices: func(context.Context) ([]adb.MDNSService, error) {
			return nil, nil
		},
		ADBPair: func(context.Context, string, string) error { return nil },
	})
	state.openNewHostDialog()
	state.editor.setProtocol(protocolADB)
	state.editor.adbPairOpen = true
	state.editor.adbPairAddress.Insert("192.168.1.50:41235")
	state.editor.adbPairCode.Insert("123456")
	state.pairADBDevice()

	waitForCondition(t, time.Second, func() bool {
		state.drainAI()
		return !state.editor.adbPairing && !state.editor.adbScanning
	}, "pairing refresh without devices")

	if state.dialogError != "" {
		t.Fatalf("dialogError = %q, want quiet guidance instead of an error", state.dialogError)
	}
	want := fmt.Sprintf(state.messages.Tools.ADBPairConnectMissingFmt, "192.168.1.50")
	if state.editor.adbPairStatus != want {
		t.Fatalf("pair status = %q, want %q", state.editor.adbPairStatus, want)
	}
	if state.editor.value(fieldAddress) != "" {
		t.Fatalf("address = %q, want empty", state.editor.value(fieldAddress))
	}
	if state.editor.adbPairedHost != "192.168.1.50" {
		t.Fatal("missing retry target after discovery completed")
	}
}

func TestADBProtocolSwitchCancelsPairingAndScan(t *testing.T) {
	state := newTestState(t, Options{Invalidate: func() {}})
	state.openNewHostDialog()
	state.editor.setProtocol(protocolADB)
	scanCtx, scanCancel := context.WithCancel(context.Background())
	pairCtx, pairCancel := context.WithCancel(context.Background())
	state.editor.adbScanCancel = scanCancel
	state.editor.adbScanning = true
	state.editor.adbPairCancel = pairCancel
	state.editor.adbPairing = true
	state.editor.adbPairOpen = true
	state.editor.adbPairedHost = "192.168.1.50"

	state.editor.setProtocol(protocolSSH)

	if scanCtx.Err() == nil || pairCtx.Err() == nil {
		t.Fatal("switching away from ADB did not cancel the running scan and pair")
	}
	if state.editor.adbScanning || state.editor.adbPairing || state.editor.adbPairOpen || state.editor.adbPairedHost != "" {
		t.Fatalf("ADB state survived the protocol switch: scanning=%v pairing=%v open=%v host=%q",
			state.editor.adbScanning, state.editor.adbPairing, state.editor.adbPairOpen, state.editor.adbPairedHost)
	}
}

func TestADBScanCallbackIgnoredAfterLeavingADB(t *testing.T) {
	state := newTestState(t, Options{Invalidate: func() {}})
	state.openNewHostDialog()
	state.editor.setProtocol(protocolADB)
	release := make(chan struct{})
	state.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		<-release
		return []adb.Device{{Serial: "192.168.1.99:5555", State: "device"}}, nil
	}
	state.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) { return nil, nil }
	posted := make(chan func(), 1)
	state.post = func(fn func()) { posted <- fn }
	state.scanADBDevices()
	state.editor.setProtocol(protocolSSH)
	state.editor.address.Insert("ssh.example")
	close(release)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("scan did not finish")
	}
	state.post = nil
	if got := state.editor.value(fieldAddress); got != "ssh.example" {
		t.Fatalf("stale scan callback changed the SSH address to %q", got)
	}
	if len(state.editor.adbDevices) != 0 {
		t.Fatalf("stale scan callback stored ADB devices: %+v", state.editor.adbDevices)
	}
}

func TestADBScanKeepsMDNSResultsWhenDiscoverFails(t *testing.T) {
	state := newTestState(t, Options{Invalidate: func() {}})
	state.openNewHostDialog()
	state.editor.setProtocol(protocolADB)
	state.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return nil, adb.ErrConnectFailed
	}
	state.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
		return []adb.MDNSService{{Name: "studio-pair", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true}}, nil
	}
	state.scanADBDevices()
	waitForCondition(t, time.Second, func() bool {
		state.drainAI()
		return !state.editor.adbScanning
	}, "scan completion after connect failure")
	if len(state.editor.adbMDNSServices) != 1 || state.editor.adbMDNSServices[0].Address != "192.168.1.50:41235" {
		t.Fatalf("mDNS services lost after connect failure: %+v", state.editor.adbMDNSServices)
	}
	if state.dialogError == "" {
		t.Fatal("connect failure produced no error message")
	}
}

func TestADBPairTogglePrefillsSinglePairingService(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	state.editor.setProtocol(protocolADB)
	state.editor.adbMDNSServices = []adb.MDNSService{
		{Name: "studio-pair", ServiceType: "_adb-tls-pairing._tcp.", Address: "192.168.1.50:41235", IsPairing: true},
	}
	if !state.clickHostProtocol(hitDialogADBPairToggle) {
		t.Fatal("pair toggle not handled")
	}
	if !state.editor.adbPairOpen {
		t.Fatal("pairing section did not open")
	}
	if got := state.editor.adbPairAddress.String(); got != "192.168.1.50:41235" {
		t.Fatalf("pairing address = %q, want discovered service", got)
	}
	if state.editor.pendingFocus != hitDialogADBPairCode {
		t.Fatalf("pendingFocus = %v, want pairing code field", state.editor.pendingFocus)
	}
}

func newADBPairTestState(t *testing.T) *State {
	s := newTestState(t, Options{
		Invalidate:      func() {},
		ADBDevices:      func(context.Context, string) ([]adb.Device, error) { return nil, nil },
		ADBMDNSServices: func(context.Context) ([]adb.MDNSService, error) { return nil, nil },
		ADBPair:         func(context.Context, string, string) error { return nil },
	})
	s.openNewHostDialog()
	s.editor.setProtocol(protocolADB)
	s.editor.label.Insert("pair-test")
	s.editor.adbPairOpen = true
	s.editor.adbPairAddress.Insert("192.0.2.1:41235")
	s.editor.adbPairCode.Insert("012345")
	return s
}

func waitForADBPairRefresh(t *testing.T, s *State) {
	waitForCondition(t, time.Second, func() bool {
		s.drainAI()
		return !s.editor.adbPairing && !s.editor.adbScanning
	}, "pairing refresh")
}

func TestADBPairInFlightCancel(t *testing.T) {
	s := newADBPairTestState(t)
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	s.options.ADBPair = func(ctx context.Context, _, _ string) error {
		started <- ctx
		select {
		case <-ctx.Done():
		case <-release:
		}
		return context.Canceled
	}
	s.pairADBDevice()
	var ctx context.Context
	select {
	case ctx = <-started:
	case <-time.After(time.Second):
		t.Fatal("pair did not start")
	}
	s.clickHostDialog(hitDialogCancel)
	if s.modal == modalNewHost {
		t.Fatal("dialog still open")
	}
	if ctx.Err() == nil || s.editor.adbPairCode.String() != "" {
		t.Errorf("after Cancel: ctx.Err=%v pairing=%v codeRetained=%v", ctx.Err(), s.editor.adbPairing, s.editor.adbPairCode.String() != "")
	}
}

func TestADBPairInFlightSave(t *testing.T) {
	s := newADBPairTestState(t)
	s.editor.address.Insert("USB-old")
	n := len(s.hosts)
	release := make(chan struct{})
	defer close(release)
	s.options.ADBPair = func(ctx context.Context, _, _ string) error {
		select {
		case <-ctx.Done():
		case <-release:
		}
		return context.Canceled
	}
	s.pairADBDevice()
	s.clickHostDialog(hitDialogSubmit)
	if len(s.hosts) > n {
		t.Errorf("saved %q during pairing, modal closed=%v", s.hosts[len(s.hosts)-1].Address, s.modal != modalNewHost)
	}
}

func TestADBPairInFlightEdit(t *testing.T) {
	s := newADBPairTestState(t)
	s.pairADBDevice()
	s.editor.adbPairAddress = text.Editor{}
	s.editor.adbPairAddress.Insert("192.0.2.2:40000")
	s.editor.address.Insert("USB-new")
	waitForADBPairRefresh(t, s)
	if !s.editor.adbPairOpen || s.editor.value(fieldAddress) != "USB-new" {
		t.Errorf("after editing pending request: open=%v selected=%q status=%q", s.editor.adbPairOpen, s.editor.value(fieldAddress), s.editor.adbPairStatus)
	}
}

func TestADBPairRetryAvoidsUnrelatedUSB(t *testing.T) {
	s := newADBPairTestState(t)
	s.pairADBDevice()
	waitForADBPairRefresh(t, s)
	s.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{{Serial: "USB-other", State: "device"}}, nil
	}
	s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
		return []adb.MDNSService{{Name: "phone", Address: "192.0.2.1:39876", IsConnect: true}}, nil
	}
	s.clickHostProtocol(hitDialogADBDetect)
	waitForADBPairRefresh(t, s)
	if got := s.editor.value(fieldAddress); got != "192.0.2.1:39876" {
		t.Errorf("retry selected %q", got)
	}
}

func TestADBPairLoopbackDoesNotSelectExistingEmulator(t *testing.T) {
	const host = "127.0.0.1"
	old := adb.Device{Serial: host + ":5555", State: "device"}
	s := newADBPairTestState(t)
	s.editor.adbDevices = []adb.Device{old}
	s.editor.adbPairAddress = text.Editor{}
	s.editor.adbPairAddress.Insert(host + ":41235")
	s.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{old}, nil
	}
	s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
		return []adb.MDNSService{{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: old.Serial, IsConnect: true}}, nil
	}
	s.pairADBDevice()
	waitForADBPairRefresh(t, s)
	if got := s.editor.value(fieldAddress); got != "" {
		t.Fatalf("selected existing emulator %q for a new pairing", got)
	}
	if s.editor.adbPairedHost != host {
		t.Fatalf("paired host = %q, want %q", s.editor.adbPairedHost, host)
	}
	if want := fmt.Sprintf(s.messages.Tools.ADBPairConnectMissingFmt, host); s.editor.adbPairStatus != want {
		t.Fatalf("pair status = %q, want %q", s.editor.adbPairStatus, want)
	}

	// Once discovery reports a new endpoint on the same host, retry selects it.
	s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
		return []adb.MDNSService{
			{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: old.Serial, IsConnect: true},
			{Name: "new", ServiceType: "_adb-tls-connect._tcp.", Address: host + ":39876", IsConnect: true},
		}, nil
	}
	s.clickHostProtocol(hitDialogADBDetect)
	waitForADBPairRefresh(t, s)
	if got := s.editor.value(fieldAddress); got != host+":39876" {
		t.Fatalf("retry selected %q, want new endpoint", got)
	}
}

func TestADBPairLoopbackWithoutSnapshotLeavesTargetEmpty(t *testing.T) {
	const host = "127.0.0.1"
	s := newADBPairTestState(t)
	s.editor.adbPairAddress = text.Editor{}
	s.editor.adbPairAddress.Insert(host + ":41235")
	old := adb.Device{Serial: host + ":5555", State: "device"}
	s.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
		return []adb.Device{old}, nil
	}
	s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
		return []adb.MDNSService{{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: old.Serial, IsConnect: true}}, nil
	}
	s.pairADBDevice()
	waitForADBPairRefresh(t, s)
	if got := s.editor.value(fieldAddress); got != "" {
		t.Fatalf("selected unattributed loopback endpoint %q", got)
	}
	if s.editor.adbPairedHost != host {
		t.Fatalf("paired host = %q, want %q", s.editor.adbPairedHost, host)
	}
	if want := fmt.Sprintf(s.messages.Tools.ADBPairConnectMissingFmt, host); s.editor.adbPairStatus != want {
		t.Fatalf("pair status = %q, want %q", s.editor.adbPairStatus, want)
	}
}

func TestADBPairKeepsPreAdvertisedConnectService(t *testing.T) {
	t.Run("loopback matching pairing name", func(t *testing.T) {
		const host = "127.0.0.1"
		old := adb.Device{Serial: host + ":5555", State: "device"}
		services := []adb.MDNSService{
			{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: old.Serial, IsConnect: true},
			{Name: "phone", ServiceType: "_adb-tls-pairing._tcp.", Address: host + ":41235", IsPairing: true},
			{Name: "phone", ServiceType: "_adb-tls-connect._tcp.", Address: host + ":39876", IsConnect: true},
		}
		s := newADBPairTestState(t)
		s.editor.adbDevices = []adb.Device{old}
		s.editor.adbMDNSServices = services
		s.editor.adbPairAddress = text.Editor{}
		s.editor.adbPairAddress.Insert(host + ":41235")
		s.options.ADBDevices = func(context.Context, string) ([]adb.Device, error) {
			return []adb.Device{old}, nil
		}
		s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
			return services, nil
		}
		s.pairADBDevice()
		waitForADBPairRefresh(t, s)
		if got := s.editor.value(fieldAddress); got != host+":39876" {
			t.Fatalf("selected %q, want %q", got, host+":39876")
		}
	})

	t.Run("LAN pre-advertised connect service", func(t *testing.T) {
		const host = "192.168.1.50"
		services := []adb.MDNSService{
			{Name: "studio-pair", ServiceType: "_adb-tls-pairing._tcp.", Address: host + ":41235", IsPairing: true},
			{Name: "adb-pixel", ServiceType: "_adb-tls-connect._tcp.", Address: host + ":39876", IsConnect: true},
		}
		s := newADBPairTestState(t)
		s.editor.adbMDNSServices = services
		s.editor.adbPairAddress = text.Editor{}
		s.editor.adbPairAddress.Insert(host + ":41235")
		s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
			return services, nil
		}
		s.pairADBDevice()
		waitForADBPairRefresh(t, s)
		if got := s.editor.value(fieldAddress); got != host+":39876" {
			t.Fatalf("selected %q, want %q", got, host+":39876")
		}
	})

	t.Run("loopback unlinked pre-existing connect service excluded", func(t *testing.T) {
		const host = "127.0.0.1"
		services := []adb.MDNSService{
			{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: host + ":5555", IsConnect: true},
		}
		s := newADBPairTestState(t)
		s.editor.adbMDNSServices = services
		s.editor.adbPairAddress = text.Editor{}
		s.editor.adbPairAddress.Insert(host + ":41235")
		s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) {
			return services, nil
		}
		s.pairADBDevice()
		waitForADBPairRefresh(t, s)
		if got := s.editor.value(fieldAddress); got != "" {
			t.Fatalf("selected unattributed loopback service %q", got)
		}
	})
}

func TestADBPairPrefersOnlineMDNSSerial(t *testing.T) {
	svc := []adb.MDNSService{
		{Name: "old", ServiceType: "_adb-tls-connect._tcp.", Address: "192.0.2.1:39001", IsConnect: true},
		{Name: "live", ServiceType: "_adb-tls-connect._tcp.", Address: "192.0.2.1:39002", IsConnect: true},
	}
	devices := []adb.Device{{Serial: "192.0.2.1:39001", State: "offline"}, {Serial: "live._adb-tls-connect._tcp", State: "device"}}
	if got := adbScanAddress(devices, svc, "192.0.2.1"); got != devices[1].Serial {
		t.Errorf("selected %q, live serial=%q", got, devices[1].Serial)
	}
}

func TestADBScanReportsMDNSFailureWhenNoDevices(t *testing.T) {
	s := newADBPairTestState(t)
	s.options.ADBMDNSServices = func(context.Context) ([]adb.MDNSService, error) { return nil, errors.New("mdns unavailable") }
	s.scanADBDevices()
	waitForADBPairRefresh(t, s)
	if s.dialogError != s.messages.Tools.ADBDiscoveryFailed {
		t.Fatalf("unexpected discovery message %q", s.dialogError)
	}
}
