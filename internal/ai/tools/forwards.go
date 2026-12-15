package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"motty/internal/portforward"
)

// The port forward tools. forward_list reads the saved forwards and
// forward_update changes a saved local or remote forward's destination. They
// are offered by the desktop HTTP server (for forwards whose SSH host is open to
// agents) and, under full access, by the window-free server; the in-app
// assistant does not get them.
const (
	NameForwardList   = "forward_list"
	NameForwardUpdate = "forward_update"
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

var forwardSpecs = []Spec{
	{
		Name:        NameForwardList,
		Description: "List saved port forwards with id, label, mode (local, remote, socks5, http-connect), SSH host, bind address, local port, destination host and port, auto_start and resume. Desktop MCP lists only forwards whose SSH host is open to agents and adds runtime status; mcp-serve lists all saved forwards. Call this first for a forward_id.",
		Schema:      json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Kind:        Read,
	},
	{
		Name:        NameForwardUpdate,
		Description: "Change the destination host and/or port of a saved local or remote forward by forward_id from forward_list; omitted fields stay as saved. SOCKS5 and HTTP CONNECT forwards have no destination. Desktop MCP saves at once and stops a running forward, as Motty's editor does; start it again from the Forwards page. mcp-serve saves the change for Motty to apply on reload.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"forward_id":{"type":"integer","minimum":1,"description":"Forward id from forward_list."},` +
			`"destination_host":{"type":"string","minLength":1,"maxLength":1024,"description":"New destination host (IP address or host name) reachable as this forward's mode requires."},` +
			`"destination_port":{"type":"integer","minimum":1,"maximum":65535}` +
			`},"required":["forward_id"],"anyOf":[{"required":["destination_host"]},{"required":["destination_port"]}],"additionalProperties":false}`),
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
