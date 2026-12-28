package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"unicode"
	"unicode/utf8"

	"motty/internal/portforward"
)

// The port forward tools. forward_list reads the saved forwards,
// forward_update changes a saved local or remote forward's destination, and
// forward_create and forward_remove add or delete saved forwards. They are
// offered by the desktop HTTP server (for forwards whose SSH host is open to
// agents) and, under full access, by the window-free server; the in-app
// assistant does not get them.
const (
	NameForwardList   = "forward_list"
	NameForwardUpdate = "forward_update"
	NameForwardCreate = "forward_create"
	NameForwardRemove = "forward_remove"
)

// ForwardListArgs takes no fields.
type ForwardListArgs struct{}

// ForwardUpdateArgs is one change to a saved forward. Pointer fields tell an
// omitted destination from one supplied; only the fields given change.
type ForwardUpdateArgs struct {
	ForwardID       uint32  `json:"forward_id"`
	DestinationHost *string `json:"destination_host,omitempty"`
	DestinationPort *int    `json:"destination_port,omitempty"`
}

// ForwardCreateArgs is one saved forward to add. HostID names an authorized
// SSH host from list_hosts; BindAddress is the device-local listener address
// and defaults to 127.0.0.1.
type ForwardCreateArgs struct {
	HostID          string
	Label           string
	Mode            portforward.Mode
	LocalPort       uint16
	DestinationHost string
	DestinationPort uint16
	BindAddress     string
	AutoStart       bool
	Resume          bool
}

// ForwardRemoveArgs names the saved forward to remove.
type ForwardRemoveArgs struct {
	ForwardID uint32 `json:"forward_id"`
}

var forwardSpecs = []Spec{
	{
		Name:        NameForwardList,
		Description: "List saved port forwards with id, label, mode (local, remote, socks5, http-connect, remote-socks5), SSH host, bind address, local port, destination host and port, auto_start and resume. Desktop MCP lists only forwards whose SSH host is open to agents and adds runtime status; mcp-serve lists all saved forwards. Call this first for a forward_id.",
		Schema:      json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Kind:        Read,
	},
	{
		Name:        NameForwardUpdate,
		Description: "Change the destination host and/or port of a saved local or remote forward by forward_id from forward_list; omitted fields stay as saved. SOCKS5, HTTP CONNECT and remote SOCKS5 forwards have no destination. Desktop MCP saves at once and stops a running forward, like Motty's editor; start it again with forward_start or from the Forwards page. mcp-serve saves the change for Motty to apply on reload.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"forward_id":{"type":"integer","minimum":1,"description":"Forward id from forward_list."},` +
			`"destination_host":{"type":"string","minLength":1,"maxLength":1024,"description":"New destination host (IP address or host name) reachable as this forward's mode requires."},` +
			`"destination_port":{"type":"integer","minimum":1,"maximum":65535}` +
			`},"required":["forward_id"],"anyOf":[{"required":["destination_host"]},{"required":["destination_port"]}],"additionalProperties":false}`),
		Kind: HostWrite,
	},
	{
		Name: NameForwardCreate,
		Description: "Create a saved port forward for an authorized SSH host_id from list_hosts. " +
			"mode defaults to local; local and remote need destination_host and destination_port; socks5, http-connect and remote-socks5 have none. " +
			"bind_address defaults to 127.0.0.1. Desktop MCP saves it stopped; mcp-serve saves it for Motty to apply on reload.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"host_id":{"type":"string","minLength":1,"maxLength":256,"description":"Authorized SSH host id from list_hosts."},` +
			`"label":{"type":"string","minLength":1,"maxLength":256,"description":"Display name, unique among saved forwards."},` +
			`"mode":{"type":"string","enum":["local","remote","socks5","http-connect","remote-socks5"],"default":"local"},` +
			`"local_port":{"type":"integer","minimum":1,"maximum":65535,"description":"Listener port on Motty's machine (on the server for remote and remote-socks5 modes)."},` +
			`"destination_host":{"type":"string","minLength":1,"maxLength":1024,"description":"Target for local and remote forwards."},` +
			`"destination_port":{"type":"integer","minimum":1,"maximum":65535},` +
			`"bind_address":{"type":"string","maxLength":64,"description":"Listener IP address on this device; defaults to 127.0.0.1."},` +
			`"auto_start":{"type":"boolean","default":false},` +
			`"resume":{"type":"boolean","default":false}` +
			`},"required":["host_id","label","local_port"],"additionalProperties":false}`),
		Kind: HostWrite,
	},
	{
		Name: NameForwardRemove,
		Description: "Remove a saved port forward by forward_id from forward_list. " +
			"Desktop MCP stops it if it is running and follows the HTTP MCP access level; " +
			"mcp-serve saves the removal for Motty to apply on reload. This cannot be undone.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"forward_id":{"type":"integer","minimum":1,"description":"Forward id from forward_list."}` +
			`},"required":["forward_id"],"additionalProperties":false}`),
		Kind: HostWrite,
	},
}

// ForwardSpecs returns the port forward tools. The slice is a copy.
func ForwardSpecs() []Spec { return append([]Spec(nil), forwardSpecs...) }

// DecodeForwardList validates the empty argument object.
func DecodeForwardList(raw []byte) (ForwardListArgs, error) {
	var a ForwardListArgs
	if err := decode(raw, &struct{}{}); err != nil {
		return a, err
	}
	return a, nil
}

// DecodeForwardUpdate validates one destination change.
func DecodeForwardUpdate(raw []byte) (ForwardUpdateArgs, error) {
	var w struct {
		ForwardID       *uint32 `json:"forward_id"`
		DestinationHost *string `json:"destination_host"`
		DestinationPort *int    `json:"destination_port"`
	}
	if err := decode(raw, &w); err != nil {
		return ForwardUpdateArgs{}, err
	}
	if w.ForwardID == nil || *w.ForwardID == 0 {
		return ForwardUpdateArgs{}, errors.New("forward_id is required (from forward_list)")
	}
	if w.DestinationHost == nil && w.DestinationPort == nil {
		return ForwardUpdateArgs{}, errors.New("provide destination_host, destination_port, or both")
	}
	a := ForwardUpdateArgs{ForwardID: *w.ForwardID}
	if w.DestinationHost != nil {
		host := strings.TrimSpace(*w.DestinationHost)
		if !portforward.ValidDestinationHost(host) {
			return ForwardUpdateArgs{}, fmt.Errorf("destination_host must be 1-%d bytes without spaces or control characters", portforward.MaxDestinationHostBytes)
		}
		a.DestinationHost = &host
	}
	if w.DestinationPort != nil {
		if *w.DestinationPort < 1 || *w.DestinationPort > 65535 {
			return ForwardUpdateArgs{}, errors.New("destination_port must be between 1 and 65535")
		}
		port := *w.DestinationPort
		a.DestinationPort = &port
	}
	return a, nil
}

// DecodeForwardCreate validates a new saved forward.
func DecodeForwardCreate(raw []byte) (ForwardCreateArgs, error) {
	var w struct {
		HostID          *string `json:"host_id"`
		Label           *string `json:"label"`
		Mode            *string `json:"mode"`
		LocalPort       *int    `json:"local_port"`
		DestinationHost *string `json:"destination_host"`
		DestinationPort *int    `json:"destination_port"`
		BindAddress     *string `json:"bind_address"`
		AutoStart       *bool   `json:"auto_start"`
		Resume          *bool   `json:"resume"`
	}
	if err := decode(raw, &w); err != nil {
		return ForwardCreateArgs{}, err
	}
	if w.HostID == nil {
		return ForwardCreateArgs{}, errors.New("host_id is required (from list_hosts)")
	}
	hostID := strings.TrimSpace(*w.HostID)
	if hostID == "" || len(hostID) > 256 || strings.ContainsFunc(hostID, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return ForwardCreateArgs{}, errors.New("host_id must be an authorized SSH host id from list_hosts")
	}
	if w.Label == nil {
		return ForwardCreateArgs{}, errors.New("label is required")
	}
	label := strings.TrimSpace(*w.Label)
	if label == "" || len(label) > 256 || !utf8.ValidString(label) || strings.ContainsFunc(label, unicode.IsControl) {
		return ForwardCreateArgs{}, errors.New("label must be 1-256 bytes without control characters")
	}
	mode := portforward.ModeLocal
	if w.Mode != nil {
		switch strings.TrimSpace(*w.Mode) {
		case "local":
			mode = portforward.ModeLocal
		case "remote":
			mode = portforward.ModeRemote
		case "socks5":
			mode = portforward.ModeSOCKS5
		case "http-connect":
			mode = portforward.ModeHTTPConnect
		case "remote-socks5":
			mode = portforward.ModeRemoteSOCKS5
		default:
			return ForwardCreateArgs{}, errors.New("mode must be local, remote, socks5, http-connect or remote-socks5")
		}
	}
	if w.LocalPort == nil || *w.LocalPort < 1 || *w.LocalPort > 65535 {
		return ForwardCreateArgs{}, errors.New("local_port must be between 1 and 65535")
	}
	a := ForwardCreateArgs{
		HostID: hostID, Label: label, Mode: mode, LocalPort: uint16(*w.LocalPort),
	}
	if !portforward.UsesClientDestination(mode) {
		if w.DestinationHost == nil {
			return ForwardCreateArgs{}, errors.New("destination_host is required for a local or remote forward")
		}
		host := strings.TrimSpace(*w.DestinationHost)
		if !portforward.ValidDestinationHost(host) {
			return ForwardCreateArgs{}, fmt.Errorf("destination_host must be 1-%d bytes without spaces or control characters", portforward.MaxDestinationHostBytes)
		}
		if w.DestinationPort == nil || *w.DestinationPort < 1 || *w.DestinationPort > 65535 {
			return ForwardCreateArgs{}, errors.New("destination_port must be between 1 and 65535")
		}
		a.DestinationHost, a.DestinationPort = host, uint16(*w.DestinationPort)
	} else if w.DestinationHost != nil || w.DestinationPort != nil {
		return ForwardCreateArgs{}, errors.New("destination_host and destination_port are only for local and remote forwards")
	}
	if w.BindAddress != nil {
		address := strings.TrimSpace(*w.BindAddress)
		if address != "" && (net.ParseIP(address) == nil || strings.ContainsFunc(address, unicode.IsControl)) {
			return ForwardCreateArgs{}, errors.New("bind_address must be a literal IP address or empty")
		}
		a.BindAddress = address
	}
	if w.AutoStart != nil {
		a.AutoStart = *w.AutoStart
	}
	if w.Resume != nil {
		a.Resume = *w.Resume
	}
	return a, nil
}

// DecodeForwardRemove validates a forward removal.
func DecodeForwardRemove(raw []byte) (ForwardRemoveArgs, error) {
	var w struct {
		ForwardID *uint32 `json:"forward_id"`
	}
	if err := decode(raw, &w); err != nil {
		return ForwardRemoveArgs{}, err
	}
	if w.ForwardID == nil || *w.ForwardID == 0 {
		return ForwardRemoveArgs{}, errors.New("forward_id is required (from forward_list)")
	}
	return ForwardRemoveArgs{ForwardID: *w.ForwardID}, nil
}
