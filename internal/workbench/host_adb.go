package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/vivaui/viva/text"

	"motty/internal/adb"
	"motty/internal/i18n"
)

// The device tab's screen-mirroring button, in the pane's tools.
var (
	adbHits      = tree.Feature("adb")
	hitADBMirror = tree.ID(adbHits, "mirror")
)

type adbDiscoveredKind uint8

const (
	adbDiscoveredDevice adbDiscoveredKind = iota
	adbDiscoveredWirelessConnect
	adbDiscoveredWirelessPairing
)

type adbDiscoveredOption struct {
	Kind    adbDiscoveredKind
	Address string
	Label   string
}

func adbDiscoveredOptions(devices []adb.Device, services []adb.MDNSService, tools i18n.ToolsMessages) []adbDiscoveredOption {
	options := make([]adbDiscoveredOption, 0, len(devices)+len(services))
	known := make(map[string]bool, len(devices))
	for _, device := range devices {
		known[strings.TrimSuffix(device.Serial, ".")] = true
		options = append(options, adbDiscoveredOption{
			Kind:    adbDiscoveredDevice,
			Address: device.Serial,
			Label:   device.Label(),
		})
	}
	seenConnect := make(map[string]bool)
	for _, service := range services {
		name, serial := adbMDNSSerials(service)
		if !service.IsConnect || known[service.Address] || known[name] || known[serial] || seenConnect[service.Address] {
			continue
		}
		seenConnect[service.Address] = true
		options = append(options, adbDiscoveredOption{
			Kind:    adbDiscoveredWirelessConnect,
			Address: service.Address,
			Label:   formatMDNSOptionLabel(service, tools.ADBWirelessConnectTag),
		})
	}
	seenPairing := make(map[string]bool)
	for _, service := range services {
		if !service.IsPairing || seenPairing[service.Address] {
			continue
		}
		seenPairing[service.Address] = true
		options = append(options, adbDiscoveredOption{
			Kind:    adbDiscoveredWirelessPairing,
			Address: service.Address,
			Label:   formatMDNSOptionLabel(service, tools.ADBWirelessPairingTag),
		})
	}
	return options
}

// adb may list a connected service by instance name or by its full mDNS name.
func adbMDNSSerials(service adb.MDNSService) (string, string) {
	name := strings.TrimSuffix(strings.TrimSpace(service.Name), ".")
	kind := strings.TrimSuffix(strings.TrimSpace(service.ServiceType), ".")
	if name == "" || kind == "" {
		return name, name
	}
	return name, name + "." + kind
}

func formatMDNSOptionLabel(service adb.MDNSService, tag string) string {
	label := service.Address
	if service.Name != "" {
		label += " · " + service.Name
	}
	if tag != "" {
		label += " (" + tag + ")"
	}
	return label
}

// clickADBMirror opens the active device tab's screen in scrcpy.
func (state *State) clickADBMirror() {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.host.Protocol != protocolADB {
		return
	}
	state.launchADBMirror(session.host)
}

// scanADBDevices refreshes the host form's device list off the window thread.
// A wireless selector typed in the device field is connected first, since adb
// lists a wireless device only once it is connected. A result for a dialog
// that has since closed or loaded another host is ignored.
func (state *State) scanADBDevices() {
	editor := &state.editor
	if editor.adbScanning {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	editor.adbScanCancel = cancel
	editor.adbScanning = true
	editor.adbScanGeneration++
	generation := editor.adbScanGeneration
	state.dialogError = ""
	scan, mdnsScan, selector := state.options.ADBDevices, state.options.ADBMDNSServices, editor.value(fieldAddress)
	go func() {
		defer cancel()
		devices, err := scan(ctx, selector)
		var services []adb.MDNSService
		if mdnsScan != nil && ctx.Err() == nil && !errors.Is(err, adb.ErrADBNotFound) {
			if found, mdnsErr := mdnsScan(ctx); mdnsErr == nil {
				services = found
			} else if err == nil && len(devices) == 0 {
				err = mdnsErr
			}
		}
		state.aiPost(func(state *State) {
			editor := &state.editor
			if generation != editor.adbScanGeneration || state.modal != modalNewHost || editor.protocol != protocolADB {
				return
			}
			editor.adbScanning = false
			editor.adbScanCancel = nil
			editor.adbDevices = devices
			editor.adbMDNSServices = services
			if selector != "" || editor.adbPairOpen || editor.value(fieldAddress) != "" {
				editor.adbPairedHost = ""
				editor.adbPairStatus = ""
				editor.adbPairKnownDevices = nil
			}
			pairedHost := editor.adbPairedHost
			pairedDevices, pairedServices := devices, services
			if pairedHost != "" {
				if editor.adbPairKnownDevices != nil {
					pairedDevices, pairedServices = adbNewPairEndpoints(devices, services, editor.adbPairKnownDevices)
				} else if isLoopbackADBHost(pairedHost) {
					// Several emulators can share loopback with different
					// forwarded ports; without a pre-pair snapshot the
					// endpoint cannot be attributed to the new pairing.
					pairedDevices, pairedServices = nil, nil
				}
			}
			if err != nil {
				state.dialogError = state.adbError(err, selector)
			} else if len(devices) == 0 && len(services) == 0 && pairedHost == "" {
				state.dialogError = state.messages.Tools.ADBNoDevices
			} else if !editor.adbPairing && selector == "" && editor.value(fieldAddress) == "" {
				if address := adbScanAddress(pairedDevices, pairedServices, pairedHost); address != "" {
					editor.address = text.Editor{}
					editor.address.Insert(address)
				}
			}
			// Retry discovery only for the paired phone until a target is selected.
			if pairedHost != "" {
				if editor.value(fieldAddress) == "" {
					editor.adbPairStatus = fmt.Sprintf(state.messages.Tools.ADBPairConnectMissingFmt, pairedHost)
				} else {
					editor.adbPairedHost = ""
					editor.adbPairStatus = fmt.Sprintf(state.messages.Tools.ADBPairSuccessFmt, pairedHost)
					editor.adbPairKnownDevices = nil
				}
			}
		})
	}()
}

// adbPairKnownDevices records endpoints that existed before a pair completes
// and should not be attributed to the new pairing (for example an already
// connected emulator sharing a loopback host). A nil result means discovery
// never ran before the pair; an empty non-nil map means it did and found no
// prior endpoints to exclude.
func adbPairKnownDevices(devices []adb.Device, services []adb.MDNSService, target, pairAddress string) map[string]struct{} {
	target = strings.TrimSuffix(strings.TrimSpace(target), ".")
	if devices == nil && services == nil && target == "" {
		return nil
	}
	known := make(map[string]struct{}, len(devices)+len(services)+1)
	add := func(key string) {
		key = strings.TrimSuffix(strings.TrimSpace(key), ".")
		if key != "" {
			known[key] = struct{}{}
		}
	}
	has := func(key string) bool {
		key = strings.TrimSuffix(strings.TrimSpace(key), ".")
		if key == "" {
			return false
		}
		_, ok := known[key]
		return ok
	}
	add(target)
	for _, device := range devices {
		add(device.Serial)
	}
	// A phone with wireless debugging enabled may already advertise its
	// connect service while the pairing code is shown. Match the pairing
	// service's instance name so that connect service stays attributable.
	pairedName := ""
	pairAddress = strings.TrimSuffix(strings.TrimSpace(pairAddress), ".")
	for _, service := range services {
		if service.IsPairing && strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(service.Address), "."), pairAddress) {
			pairedName = strings.TrimSuffix(strings.TrimSpace(service.Name), ".")
			break
		}
	}
	for _, service := range services {
		if !service.IsConnect {
			continue
		}
		name, serial := adbMDNSSerials(service)
		if pairedName != "" && strings.EqualFold(name, pairedName) {
			continue
		}
		attached := has(service.Address) || has(name) || has(serial)
		host, _, err := net.SplitHostPort(strings.TrimSuffix(strings.TrimSpace(service.Address), "."))
		if !attached && (err != nil || !isLoopbackADBHost(host)) {
			continue
		}
		add(service.Address)
		add(name)
		add(serial)
	}
	return known
}

func isLoopbackADBHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func adbNewPairEndpoints(devices []adb.Device, services []adb.MDNSService, known map[string]struct{}) ([]adb.Device, []adb.MDNSService) {
	if len(known) == 0 {
		return devices, services
	}
	freshDevices := make([]adb.Device, 0, len(devices))
	for _, device := range devices {
		if _, ok := known[strings.TrimSuffix(strings.TrimSpace(device.Serial), ".")]; ok {
			continue
		}
		freshDevices = append(freshDevices, device)
	}
	freshServices := make([]adb.MDNSService, 0, len(services))
	name, serial := "", ""
	for _, service := range services {
		name, serial = adbMDNSSerials(service)
		_, byAddress := known[strings.TrimSuffix(strings.TrimSpace(service.Address), ".")]
		_, byName := known[name]
		_, bySerial := known[serial]
		if byAddress || byName || bySerial {
			continue
		}
		freshServices = append(freshServices, service)
	}
	return freshDevices, freshServices
}

func adbScanAddress(devices []adb.Device, services []adb.MDNSService, pairedHost string) string {
	if pairedHost != "" {
		return matchingConnectAddress(services, devices, pairedHost)
	}
	if len(devices) == 1 && devices[0].State == "device" {
		return devices[0].Serial
	}
	return ""
}

// Prefer a unique online serial to an unverified mDNS endpoint.
func matchingConnectAddress(services []adb.MDNSService, devices []adb.Device, host string) string {
	bySerial := make(map[string]adb.Device, len(devices))
	var fallback, online string
	ambiguous := false
	for _, device := range devices {
		bySerial[strings.TrimSuffix(device.Serial, ".")] = device
		if h, _, err := net.SplitHostPort(device.Serial); err == nil && h == host && device.State == "device" {
			if online != "" && online != device.Serial {
				return ""
			}
			online = device.Serial
		}
	}
	for _, service := range services {
		if !service.IsConnect {
			continue
		}
		serviceHost, _, err := net.SplitHostPort(service.Address)
		if err != nil || serviceHost != host {
			continue
		}
		listed := false
		name, serial := adbMDNSSerials(service)
		for _, key := range [...]string{service.Address, name, serial} {
			device, ok := bySerial[key]
			if !ok {
				continue
			}
			listed = true
			if device.State != "device" {
				continue
			}
			if online != "" && online != device.Serial {
				return ""
			}
			online = device.Serial
		}
		if !listed {
			if fallback != "" && fallback != service.Address {
				ambiguous = true
			}
			fallback = service.Address
		}
	}
	if online != "" || ambiguous {
		return online
	}
	return fallback
}

// pairADBDevice runs `adb pair <host:port>` off the window thread and
// refreshes discovered devices on success.
func (state *State) pairADBDevice() {
	editor := &state.editor
	if editor.adbPairing {
		return
	}
	address, ok := adb.NormalizeSelector(editor.adbPairAddress.String())
	if !ok || !adb.IsNetworkSelector(address) {
		editor.adbPairStatus = ""
		editor.adbPairedHost = ""
		editor.adbPairKnownDevices = nil
		editor.adbPairError = state.messages.Tools.ADBPairInvalidAddress
		return
	}
	code, ok := adb.NormalizePairingCode(editor.adbPairCode.String())
	if !ok {
		editor.adbPairStatus = ""
		editor.adbPairedHost = ""
		editor.adbPairKnownDevices = nil
		editor.adbPairError = state.messages.Tools.ADBPairInvalidCode
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	editor.adbPairCancel = cancel
	editor.adbPairing = true
	editor.adbPairGeneration++
	generation := editor.adbPairGeneration
	editor.adbPairError = ""
	editor.adbPairStatus = ""
	editor.adbPairedHost = ""
	editor.adbPairKnownDevices = nil
	state.dialogError = ""
	pair := state.options.ADBPair
	selector := editor.value(fieldAddress)
	rawAddress, rawCode := editor.adbPairAddress.String(), editor.adbPairCode.String()
	go func() {
		defer cancel()
		err := pair(ctx, address, code)
		state.aiPost(func(state *State) {
			editor := &state.editor
			if generation != editor.adbPairGeneration || state.modal != modalNewHost || editor.protocol != protocolADB {
				return
			}
			editor.adbPairing = false
			editor.adbPairCancel = nil
			if editor.value(fieldAddress) != selector || editor.adbPairAddress.String() != rawAddress ||
				editor.adbPairCode.String() != rawCode {
				return
			}
			if err != nil {
				if message := state.adbPairError(err, address); message != "" {
					editor.adbPairError = message
				}
				return
			}
			knownDevices := adbPairKnownDevices(editor.adbDevices, editor.adbMDNSServices, editor.value(fieldAddress), address)
			editor.cancelADBScan()
			editor.adbPairKnownDevices = knownDevices
			pairedHost := address
			if host, _, splitErr := net.SplitHostPort(address); splitErr == nil {
				pairedHost = host
			}
			editor.adbPairedHost = pairedHost
			editor.adbPairStatus = fmt.Sprintf(state.messages.Tools.ADBPairSuccessFmt, pairedHost)
			// The freshly paired device is the target; clear any address
			// auto-filled from an earlier scan so the refresh can fill it.
			editor.address = text.Editor{}
			state.scanADBDevices()
		})
	}()
}

// adbError explains a failed detection in the dialog.
func (state *State) adbError(err error, selector string) string {
	switch {
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	case errors.Is(err, adb.ErrConnectFailed):
		return fmt.Sprintf(state.messages.Tools.ADBConnectFailedFmt, selector)
	}
	return state.messages.Tools.ADBDiscoveryFailed
}

// adbPairError explains a failed wireless pairing in the dialog.
func (state *State) adbPairError(err error, address string) string {
	switch {
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	case errors.Is(err, adb.ErrInvalidSelector):
		return state.messages.Tools.ADBPairInvalidAddress
	case errors.Is(err, adb.ErrInvalidPairingCode):
		return state.messages.Tools.ADBPairInvalidCode
	case errors.Is(err, adb.ErrPairTimedOut):
		return fmt.Sprintf(state.messages.Tools.ADBPairTimeoutFmt, strings.TrimSpace(address))
	case errors.Is(err, context.Canceled):
		return ""
	default:
		message := fmt.Sprintf(state.messages.Tools.ADBPairFailedFmt, strings.TrimSpace(address))
		if detail := adbPairErrorDetail(err); detail != "" {
			message += " (" + detail + ")"
		}
		return message
	}
}

// adbPairErrorDetail keeps the adb output that explains a failed pairing,
// without the redundant sentinel prefix and capped to keep the dialog readable.
func adbPairErrorDetail(err error) string {
	if err == nil {
		return ""
	}
	detail := strings.Join(strings.Fields(err.Error()), " ")
	if errors.Is(err, adb.ErrPairFailed) {
		detail = strings.TrimSpace(strings.TrimPrefix(detail, adb.ErrPairFailed.Error()+":"))
	}
	const maxDetail = 160
	runes := []rune(detail)
	if len(runes) > maxDetail {
		detail = string(runes[:maxDetail]) + "…"
	}
	return detail
}

// launchADBMirror opens scrcpy for one host. The action is explicit, so the
// window is never spawned by connecting; a second request for the same host
// while the first is starting is ignored. The result is a notice on the window
// thread, since the launch runs off it.
func (state *State) launchADBMirror(host Host) {
	key := host.CatalogID
	if key == "" {
		key = host.Address
	}
	if state.adbMirroring == nil {
		state.adbMirroring = make(map[string]bool)
	}
	if state.adbMirroring[key] {
		return
	}
	state.adbMirroring[key] = true
	launch, selector := state.options.LaunchADBMirror, host.Address
	go func() {
		err := launch(selector)
		state.aiPost(func(state *State) {
			delete(state.adbMirroring, key)
			if err != nil {
				state.showActionFailure(state.messages.Tools.ADBMirror, err, state.adbMirrorError(err))
				return
			}
			state.showActionInfo(state.messages.Tools.ADBMirror, fmt.Sprintf(state.messages.Tools.ADBMirrorLaunchedFmt, host.Label))
		})
	}()
}

// adbMirrorError explains a launch that failed.
func (state *State) adbMirrorError(err error) string {
	switch {
	case errors.Is(err, adb.ErrScrcpyNotFound):
		return state.messages.Tools.ADBScrcpyNotFound
	case errors.Is(err, adb.ErrADBNotFound):
		return state.messages.Tools.ADBNotFound
	default:
		return state.messages.Tools.ADBMirrorFailed
	}
}
