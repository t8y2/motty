package tools

import (
	"encoding/json"
	"errors"
	"strings"
)

// The host catalog tools. host_query reads the saved hosts and their groups;
// host_edit creates, changes and removes them. They mirror note_query and
// note_edit: one read tool and one write tool whose action names the operation,
// so a client sees one entry for reading the catalog and one for changing it.
// They are offered by the window-free server (motty mcp-serve) under full
// access and by the in-app assistant in Agent mode, where each edit asks the
// user's approval through the gate.
const (
	NameHostQuery = "host_query"
	NameHostEdit  = "host_edit"
)

// HostSelectorProtocols are the protocol names host_create and host_update
// accept. "ssh" is the default; an empty string means the same.
var HostSelectorProtocols = []string{"ssh", "telnet", "serial", "vnc", "rdp", "spice", "wsl", "adb", "hdc", "web"}

// HostQueryArgs selects what to read from the saved catalog.
type HostQueryArgs struct {
	Action string `json:"action"` // hosts, groups or read
	ID     string `json:"id,omitempty"`
	Query  string `json:"query,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// HostEditArgs is one change to the saved catalog. Pointer fields tell an
// omitted attribute from one cleared explicitly: an omitted field stays as it
// is, an empty string through a pointer clears it.
type HostEditArgs struct {
	Action string `json:"action"`
	HostID string `json:"host_id,omitempty"`

	Protocol *string   `json:"protocol,omitempty"`
	Label    *string   `json:"label,omitempty"`
	Address  *string   `json:"address,omitempty"`
	Port     *int      `json:"port,omitempty"`
	User     *string   `json:"user,omitempty"`
	Group    *string   `json:"group,omitempty"`
	Tags     *[]string `json:"tags,omitempty"`
	Notes    *string   `json:"notes,omitempty"`
	// CredentialID names a saved shared credential the host signs in with. It is
	// validated against the saved credentials; the secret itself is never read,
	// written or returned here.
	CredentialID *string `json:"credential_id,omitempty"`
	// JumpHostID files the host behind an existing SSH host as a jump route.
	// An empty string through a pointer removes the route.
	JumpHostID *string `json:"jump_host_id,omitempty"`
	// ProxyProfileID names a saved outbound proxy profile the host is reached
	// through. An empty string through a pointer goes back to the default route.
	ProxyProfileID *string `json:"proxy_profile_id,omitempty"`
	// TLS turns on TLS for a SPICE host, which then connects to the server's
	// TLS port.
	TLS *bool `json:"tls,omitempty"`

	// Group operations.
	Name    *string `json:"name,omitempty"`
	NewName *string `json:"new_name,omitempty"`
	Parent  *string `json:"parent,omitempty"`
}

var hostSpecs = []Spec{
	{
		Name:        NameHostQuery,
		Description: "Read the saved host catalog. action hosts lists every saved host with its stable id, PROTOCOL, name, address, port, login, group path, tags, notes, credential_id and jump_host_id, never a secret; action groups lists the group paths; action read returns one host by id. Filter hosts with query (matches name, address or group). Pages use offset (default 0) and limit (default 50, max 200); a page carries next_offset, null at the end. Use a host id from here in host_edit.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["hosts","groups","read"]},` +
			`"id":{"type":"string","maxLength":256},` +
			`"query":{"type":"string","maxLength":256},` +
			`"offset":{"type":"integer","minimum":0},` +
			`"limit":{"type":"integer","minimum":1,"maximum":200}` +
			`},"required":["action"],"additionalProperties":false}`),
		Kind: Read,
	},
	{
		Name:        NameHostEdit,
		Description: "Change the saved host catalog. action create needs label and address (protocol defaults to ssh); update changes only the fields given for host_id; delete requires an exact host_id and never a wildcard. Host fields: protocol (ssh, telnet, serial, vnc, rdp, spice, wsl, adb, hdc, web), label, address, port, user, group, tags, notes, credential_id (an existing saved credential, checked; its secret is never seen), jump_host_id (an existing SSH host to route through), proxy_profile_id (an existing saved outbound proxy profile; empty clears it), tls (a SPICE host connects to the server's TLS port; other protocols refuse it). Group actions: group_create (name, optional parent), group_rename (name, new_name), group_move (name, parent), group_delete (name; only an empty group). create refuses a repeat of the same name in the same group; for a protocol other than SSH it also refuses the same address, port and protocol, while SSH profiles may share an address and port. A new host is not opened to agents. delete refuses a host that is the jump host of another, and a host with an open connection or forward in Motty. Passwords, private keys and other secrets are never accepted: use credential_id for an existing saved credential, and tell the user to enter any missing secret in Motty when connecting. Returns the saved host id.",
		Schema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["create","update","delete","group_create","group_rename","group_move","group_delete"]},` +
			`"host_id":{"type":"string","maxLength":256},` +
			`"protocol":{"type":"string","enum":["ssh","telnet","serial","vnc","rdp","spice","wsl","adb","hdc","web"]},` +
			`"label":{"type":"string","maxLength":256},` +
			`"address":{"type":"string","maxLength":1024},` +
			`"port":{"type":"integer","minimum":1,"maximum":65535},` +
			`"user":{"type":"string","maxLength":256},` +
			`"group":{"type":"string","maxLength":1024},` +
			`"tags":{"type":"array","items":{"type":"string","maxLength":64},"maxItems":64},` +
			`"notes":{"type":"string","maxLength":65536},` +
			`"credential_id":{"type":"string","maxLength":256},` +
			`"jump_host_id":{"type":"string","maxLength":256},` +
			`"proxy_profile_id":{"type":"string","maxLength":256},` +
			`"tls":{"type":"boolean"},` +
			`"name":{"type":"string","maxLength":1024},` +
			`"new_name":{"type":"string","maxLength":1024},` +
			`"parent":{"type":"string","maxLength":1024}` +
			`},"required":["action"],"additionalProperties":false}`),
		Kind: HostWrite,
	},
}

// hostEditAllowed names the fields each action takes, matching the advertised
// schema. A field outside the action's set is refused rather than ignored, so a
// misspelled or misplaced argument cannot silently do nothing.
var hostEditAllowed = map[string]string{
	"create":       " protocol label address port user group tags notes credential_id jump_host_id proxy_profile_id tls ",
	"update":       " host_id protocol label address port user group tags notes credential_id jump_host_id proxy_profile_id tls ",
	"delete":       " host_id ",
	"group_create": " name parent ",
	"group_rename": " name new_name ",
	"group_move":   " name parent ",
	"group_delete": " name ",
}

func DecodeHostQuery(raw []byte) (HostQueryArgs, error) {
	var a HostQueryArgs
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	switch a.Action {
	case "hosts", "groups":
	case "read":
		if strings.TrimSpace(a.ID) == "" {
			return a, errors.New("read requires id")
		}
	default:
		return a, errors.New("unknown host_query action")
	}
	if a.Offset < 0 || a.Limit < 0 || a.Limit > 200 {
		return a, errors.New("invalid pagination")
	}
	if a.Limit == 0 {
		a.Limit = 50
	}
	return a, nil
}

func DecodeHostEdit(raw []byte) (HostEditArgs, error) {
	var a HostEditArgs
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	allowed, known := hostEditAllowed[a.Action]
	if !known {
		return a, errors.New("unknown host_edit action")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return a, err
	}
	for key := range fields {
		if key != "action" && !strings.Contains(allowed, " "+key+" ") {
			return a, errors.New("field is not supported for this action: " + key)
		}
	}
	switch a.Action {
	case "create":
		if a.Label == nil || strings.TrimSpace(*a.Label) == "" || a.Address == nil || strings.TrimSpace(*a.Address) == "" {
			return a, errors.New("create requires label and address")
		}
	case "update", "delete":
		if strings.TrimSpace(a.HostID) == "" {
			return a, errors.New(a.Action + " requires host_id")
		}
	case "group_create":
		if a.Name == nil || strings.TrimSpace(*a.Name) == "" {
			return a, errors.New("group_create requires name")
		}
	case "group_rename":
		if a.Name == nil || strings.TrimSpace(*a.Name) == "" || a.NewName == nil || strings.TrimSpace(*a.NewName) == "" {
			return a, errors.New("group_rename requires name and new_name")
		}
	case "group_move", "group_delete":
		if a.Name == nil || strings.TrimSpace(*a.Name) == "" {
			return a, errors.New(a.Action + " requires name")
		}
	}
	if a.Protocol != nil && !validHostProtocol(*a.Protocol) {
		return a, errors.New("unknown protocol: " + *a.Protocol)
	}
	if a.Port != nil && (*a.Port < 1 || *a.Port > 65535) {
		return a, errors.New("port must be between 1 and 65535")
	}
	return a, nil
}

func validHostProtocol(name string) bool {
	if name == "" {
		return true
	}
	for _, known := range HostSelectorProtocols {
		if name == known {
			return true
		}
	}
	return false
}
