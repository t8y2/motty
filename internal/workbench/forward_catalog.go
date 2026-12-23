package workbench

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"motty/internal/ai/tools"
	"motty/internal/portforward"
)

// forwardView is one saved forward as the MCP tools report it. The desktop
// server adds the runtime status; the window-free server has no listener to
// report.
type forwardView struct {
	ID              uint32 `json:"id"`
	Label           string `json:"label"`
	Mode            string `json:"mode"`
	HostLabel       string `json:"host_label"`
	HostAddress     string `json:"host_address"`
	HostUser        string `json:"host_user,omitempty"`
	HostPort        uint16 `json:"host_port"`
	BindAddress     string `json:"bind_address"`
	LocalPort       uint16 `json:"local_port"`
	DestinationHost string `json:"destination_host,omitempty"`
	DestinationPort uint16 `json:"destination_port,omitempty"`
	AutoStart       bool   `json:"auto_start"`
	Resume          bool   `json:"resume"`
	ViaShell        bool   `json:"via_shell,omitempty"`
	Status          string `json:"status,omitempty"`
	Error           string `json:"error,omitempty"`
}

func forwardViewMode(mode portforward.Mode) string {
	switch mode {
	case portforward.ModeRemote:
		return "remote"
	case portforward.ModeSOCKS5:
		return "socks5"
	case portforward.ModeHTTPConnect:
		return "http-connect"
	default:
		return "local"
	}
}

func forwardStatusName(status forwardStatus) string {
	switch status {
	case forwardWaiting:
		return "waiting"
	case forwardStarting:
		return "starting"
	case forwardRunning:
		return "running"
	case forwardRunningError, forwardStoppedError:
		return "error"
	case forwardHostUnavailable:
		return "host_unavailable"
	default:
		return "stopped"
	}
}

func forwardViewOf(forward forwardRecord, includeStatus bool) forwardView {
	view := forwardView{
		ID: forward.ID, Label: forward.Label, Mode: forwardViewMode(forward.Mode),
		HostLabel: forward.HostLabel, HostAddress: mcpDisplayAddress(forward.HostAddress),
		HostUser: forward.HostUser, HostPort: forward.HostPort,
		BindAddress: forward.listenHost(), LocalPort: forward.LocalPort,
		DestinationHost: forward.DestinationHost, DestinationPort: forward.DestinationPort,
		AutoStart: forward.AutoStart, Resume: forward.Resume, ViaShell: forward.ViaShell,
	}
	if includeStatus {
		view.Status = forwardStatusName(forward.status)
		if forward.lastError != "" && (forward.status == forwardStoppedError || forward.status == forwardRunningError) {
			view.Error = forward.lastError
		}
	}
	return view
}

// savedForwardOf is the saved record of a runtime forward.
func savedForwardOf(forward forwardRecord) savedForward {
	return savedForward{
		ID: forward.ID, UID: forward.UID, Label: forward.Label, Mode: forward.savedMode(), HostLabel: forward.HostLabel, HostAddress: forward.HostAddress,
		HostUser: forward.HostUser, HostPort: forward.HostPort, LocalPort: forward.LocalPort,
		DestinationHost: forward.DestinationHost, DestinationPort: forward.DestinationPort,
		Resume: forward.Resume, AutoStart: forward.AutoStart, ViaShell: forward.ViaShell, Relay: forward.Relay,
	}
}

// forwardRecordFromSaved builds the runtime record of one saved forward, using
// the same validity rules as restoring the list at start.
func forwardRecordFromSaved(entry savedForward, id uint32) (forwardRecord, bool) {
	mode, modeOK := restoreForwardMode(entry.Mode)
	if !modeOK || entry.Label == "" || entry.HostAddress == "" || entry.HostPort == 0 || entry.LocalPort == 0 {
		return forwardRecord{}, false
	}
	if (mode == portforward.ModeLocal || mode == portforward.ModeRemote) && (entry.DestinationHost == "" || entry.DestinationPort == 0) {
		return forwardRecord{}, false
	}
	forward := forwardRecord{
		ID: id, UID: entry.UID, Label: entry.Label, Mode: mode,
		HostLabel: entry.HostLabel, HostAddress: entry.HostAddress, HostUser: entry.HostUser, HostPort: entry.HostPort,
		LocalPort: entry.LocalPort, Resume: entry.Resume, AutoStart: entry.AutoStart, ViaShell: entry.ViaShell, Relay: entry.Relay,
	}
	if !modeUsesServerDestination(mode) {
		forward.ViaShell, forward.Relay = false, ""
	}
	if mode == portforward.ModeLocal || mode == portforward.ModeRemote {
		forward.DestinationHost, forward.DestinationPort = entry.DestinationHost, entry.DestinationPort
	}
	return forward, true
}

// savedForwardNumbers assigns the runtime numbers a saved list restores with:
// the number saved with each valid forward, or the lowest free one for an older
// record that has none.
func savedForwardNumbers(saved []savedForward) []uint32 {
	wanted := make([]uint32, len(saved))
	for index, entry := range saved {
		wanted[index] = entry.ID
	}
	numbers := recordNumbers(wanted)
	next := uint32(1)
	for index, entry := range saved {
		if _, ok := forwardRecordFromSaved(entry, 0); !ok {
			continue
		}
		if numbers[index] == 0 {
			numbers[index] = freeRecordNumber(numbers, &next)
		}
	}
	return numbers
}

// savedForwardRecordID is the configuration record id of a saved forward: the
// key the "forwards" entity encoder derives from its fields.
func savedForwardRecordID(entry savedForward) string {
	if entry.UID != "" {
		return joinKey("uid", entry.UID)
	}
	return savedForwardConnectionID(entry)
}

// savedForwardConnectionID names a saved forward by what it connects, whatever
// the record that carries it is called: two records that listen on the same port
// of the same host for the same destination cannot both run, so a new forward
// that would repeat one is refused.
func savedForwardConnectionID(entry savedForward) string {
	destinationPort := ""
	if entry.DestinationPort != 0 {
		destinationPort = strconv.Itoa(int(entry.DestinationPort))
	}
	return joinKey(entry.Mode, entry.HostAddress, entry.HostUser, strconv.Itoa(int(entry.HostPort)),
		strconv.Itoa(int(entry.LocalPort)), entry.DestinationHost, destinationPort)
}

// forwardRecordKey names a forward in the saved store from its encoded fields,
// the way savedForwardRecordID names one from its record: a record that carries
// a uid is that uid, and one saved before the field existed keeps the identity
// its connection settings give it.
func forwardRecordKey(fields map[string]json.RawMessage) string {
	if uid := fieldText(fields, "uid"); uid != "" {
		return joinKey("uid", uid)
	}
	return joinKey(fieldText(fields, "mode"), fieldText(fields, "host_address"), fieldText(fields, "host_user"), fieldText(fields, "host_port"),
		fieldText(fields, "local_port"), fieldText(fields, "destination_host"), fieldText(fields, "destination_port"))
}

// savedForwardBindKey names the device-local listener address entry uses.
func savedForwardBindKey(entry savedForward) string {
	forward, ok := forwardRecordFromSaved(entry, 0)
	if !ok {
		return ""
	}
	return forwardBindKey(forward)
}

// savedForwardBindKeyLegacy names the entry an address for this forward was
// kept under before records carried a uid; forwardBindAddressFrom still reads
// it, so a change to the forward must move or drop it too.
func savedForwardBindKeyLegacy(entry savedForward) string {
	forward, ok := forwardRecordFromSaved(entry, 0)
	if !ok {
		return ""
	}
	return forwardBindKeyLegacy(forward)
}

// applyForwardDestination applies a destination change to forward. It reports
// changed=false when the requested destination is the one the forward already
// has, and refuses forwards whose clients choose the destination.
func applyForwardDestination(forward *forwardRecord, a tools.ForwardUpdateArgs) (changed bool, err error) {
	if forward.Mode != portforward.ModeLocal && forward.Mode != portforward.ModeRemote {
		return false, errors.New("only local and remote forwards have a destination host and port")
	}
	host, port := forward.DestinationHost, forward.DestinationPort
	if a.DestinationHost != nil {
		host = strings.TrimSpace(*a.DestinationHost)
		if !portforward.ValidDestinationHost(host) {
			return false, errors.New("destination_host must be non-empty without spaces or control characters")
		}
	}
	if a.DestinationPort != nil {
		if *a.DestinationPort < 1 || *a.DestinationPort > 65535 {
			return false, errors.New("destination_port must be between 1 and 65535")
		}
		port = uint16(*a.DestinationPort)
	}
	if host == forward.DestinationHost && port == forward.DestinationPort {
		return false, nil
	}
	forward.DestinationHost, forward.DestinationPort = host, port
	return true, nil
}

// forwardRecordFromCreate builds a new runtime record from validated tool
// arguments and the authorized host it travels through.
func forwardRecordFromCreate(a tools.ForwardCreateArgs, host Host, id uint32) forwardRecord {
	forward := forwardRecord{
		ID: id, UID: newForwardUID(), Label: a.Label, Mode: a.Mode,
		HostLabel: host.Label, HostAddress: host.Address, HostUser: host.User, HostPort: host.Port,
		BindAddress: bindAddressForSave(a.BindAddress), LocalPort: a.LocalPort,
		AutoStart: a.AutoStart, Resume: a.Resume,
	}
	if a.Mode == portforward.ModeLocal || a.Mode == portforward.ModeRemote {
		forward.DestinationHost, forward.DestinationPort = a.DestinationHost, a.DestinationPort
	}
	return forward
}

// validateNewForward refuses a name already used and a record that would share
// its configuration identity with an existing forward, since the saved store
// keys a forward by its mode, host, listener port and destination.
func validateNewForward(existing []forwardRecord, forward forwardRecord) error {
	key := savedForwardConnectionID(savedForwardOf(forward))
	for _, other := range existing {
		if strings.EqualFold(other.Label, forward.Label) {
			return errors.New("a forward already uses that label")
		}
		if savedForwardConnectionID(savedForwardOf(other)) == key {
			return errors.New("a forward with the same mode, host, local port and destination already exists")
		}
	}
	return nil
}
