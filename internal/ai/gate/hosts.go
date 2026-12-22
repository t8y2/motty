package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// HostManageBackend is optional: a backend that was not given a host catalog to
// manage leaves the host tools unavailable.
type HostManageBackend interface {
	QueryHosts(context.Context, tools.HostQueryArgs) (string, error)
	EditHost(context.Context, tools.HostEditArgs) (string, error)
}

// runHostManageTool serves the saved host catalog tools. The window-free server
// sets HostWriteFullAccess, so both tools require AllowAll there: reading the
// whole catalog is as powerful as changing it. The in-app agent leaves it false
// in Agent mode; its reads need the usual risk decision and each edit asks for
// approval first.
func (g Gate) runHostManageTool(ctx context.Context, name string, raw json.RawMessage) Result {
	b, ok := g.Backend.(HostManageBackend)
	if !g.HostManageEnabled || !ok {
		return Result{Text: "host catalog tools are unavailable", IsError: true}
	}
	if g.HostWriteFullAccess && g.Mode != ModeAllowAll {
		return Result{Text: "host catalog tools require full access", IsError: true, Denied: true}
	}
	var value string
	var err error
	if name == tools.NameHostQuery {
		a, e := tools.DecodeHostQuery(raw)
		if e != nil {
			return hostFailure("validation_error", e)
		}
		value, err = b.QueryHosts(ctx, a)
	} else {
		a, e := tools.DecodeHostEdit(raw)
		if e != nil {
			return hostFailure("validation_error", e)
		}
		if !g.HostWriteFullAccess {
			summary, assessment := hostEditApproval(ctx, b, a)
			if denied := g.ask(ctx, name, tools.HostWrite, "", summary, assessment); denied != nil {
				return *denied
			}
		}
		value, err = b.EditHost(ctx, a)
	}
	var status struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal([]byte(value), &status)
	// A domain failure carries its precise status even alongside a Go error;
	// only a transport failure without a structured result needs a fallback.
	if err != nil && status.Status == "" {
		return hostFailure("storage_error", err)
	}
	okStatus := status.Status == "ok" || status.Status == "saved"
	return Result{Text: value, IsError: err != nil || !okStatus}
}

func hostFailure(status string, err error) Result {
	raw, _ := json.Marshal(map[string]any{"status": status, "message": err.Error()})
	return Result{Text: string(raw), IsError: true}
}

// hostEditApproval is what the user sees before the in-app agent changes the
// saved host catalog. The summary names the connection or group and every
// requested change; secrets are never part of these arguments.
func hostEditApproval(ctx context.Context, b HostManageBackend, a tools.HostEditArgs) (string, risk.Assessment) {
	switch a.Action {
	case "create":
		protocol := "ssh"
		if a.Protocol != nil && *a.Protocol != "" {
			protocol = *a.Protocol
		}
		target := hostApprovalValue(stringValue(a.Address))
		if user := hostApprovalValue(stringValue(a.User)); user != "" && target != "" {
			target = user + "@" + target
		}
		if a.Port != nil && target != "" {
			target += fmt.Sprintf(":%d", *a.Port)
		}
		summary := "Create saved host: " + hostApprovalValue(stringValue(a.Label))
		if target != "" {
			summary += " (" + protocol + " " + target + ")"
		} else {
			summary += " (" + protocol + ")"
		}
		return summary, risk.Assessment{Level: risk.Medium, Reasons: []string{"Adds a connection to the saved host list; nothing connects automatically."}}
	case "update":
		summary := "Update saved host: " + hostApprovalTarget(ctx, b, a.HostID)
		var changes []string
		if a.Protocol != nil {
			changes = append(changes, "protocol="+*a.Protocol)
		}
		if a.Label != nil {
			changes = append(changes, "label="+hostApprovalValue(*a.Label))
		}
		if a.Address != nil {
			changes = append(changes, "address="+hostApprovalValue(*a.Address))
		}
		if a.Port != nil {
			changes = append(changes, fmt.Sprintf("port=%d", *a.Port))
		}
		if a.User != nil {
			changes = append(changes, "user="+hostApprovalValue(*a.User))
		}
		if a.Group != nil {
			changes = append(changes, "group="+hostApprovalValue(*a.Group))
		}
		if a.Tags != nil {
			changes = append(changes, "tags")
		}
		if a.Notes != nil {
			changes = append(changes, "notes")
		}
		if a.CredentialID != nil {
			changes = append(changes, "credential_id")
		}
		if a.JumpHostID != nil {
			changes = append(changes, "jump_host_id")
		}
		if a.ProxyProfileID != nil {
			changes = append(changes, "proxy_profile_id")
		}
		if a.TLS != nil {
			changes = append(changes, fmt.Sprintf("tls=%t", *a.TLS))
		}
		if len(changes) > 0 {
			summary += "\nChanges: " + strings.Join(changes, ", ")
		}
		return summary, risk.Assessment{Level: risk.Medium, Reasons: []string{"Changes the saved connection settings; open terminals keep their current session."}}
	case "delete":
		return "Delete saved host: " + hostApprovalTarget(ctx, b, a.HostID),
			risk.Assessment{Level: risk.High, Reasons: []string{"Removes the connection from the saved host list and deletes its own stored secrets. This cannot be undone."}}
	case "group_create":
		summary := "Create host group: " + hostApprovalValue(*a.Name)
		if parent := strings.TrimSpace(stringValue(a.Parent)); parent != "" {
			summary += " in " + hostApprovalValue(parent)
		}
		return summary, risk.Assessment{Level: risk.Medium, Reasons: []string{"Changes the saved host catalog on this computer."}}
	case "group_rename":
		return "Rename host group: " + hostApprovalValue(*a.Name) + " -> " + hostApprovalValue(*a.NewName),
			risk.Assessment{Level: risk.Medium, Reasons: []string{"Changes the saved host catalog on this computer."}}
	case "group_move":
		parent := strings.TrimSpace(stringValue(a.Parent))
		if parent == "" {
			parent = "(root)"
		}
		return "Move host group: " + hostApprovalValue(*a.Name) + " -> " + hostApprovalValue(parent),
			risk.Assessment{Level: risk.Medium, Reasons: []string{"Changes the saved host catalog on this computer."}}
	case "group_delete":
		return "Delete host group: " + hostApprovalValue(*a.Name),
			risk.Assessment{Level: risk.Medium, Reasons: []string{"Removes an empty group from the saved host catalog."}}
	}
	return "Change the saved host catalog", risk.Assessment{Level: risk.Medium}
}

// hostApprovalTarget names a saved host for an approval card, with its label,
// address and protocol when the catalog still has it.
func hostApprovalTarget(ctx context.Context, b HostManageBackend, id string) string {
	raw, err := b.QueryHosts(ctx, tools.HostQueryArgs{Action: "read", ID: id})
	if err != nil {
		return id
	}
	var response struct {
		Host struct {
			Protocol string `json:"protocol"`
			Label    string `json:"label"`
			Address  string `json:"address"`
			Port     uint16 `json:"port"`
			User     string `json:"user"`
		} `json:"host"`
	}
	if json.Unmarshal([]byte(raw), &response) != nil || response.Host.Label == "" {
		return id
	}
	host := response.Host
	label := hostApprovalValue(host.Label)
	endpoint := hostApprovalValue(host.Address)
	if user := hostApprovalValue(host.User); user != "" && endpoint != "" {
		endpoint = user + "@" + endpoint
	}
	if host.Port != 0 && endpoint != "" {
		endpoint += fmt.Sprintf(":%d", host.Port)
	}
	parts := []string{hostApprovalValue(id)}
	if endpoint != "" {
		parts = append(parts, endpoint)
	}
	if protocol := hostApprovalValue(host.Protocol); protocol != "" {
		parts = append(parts, protocol)
	}
	return label + " (" + strings.Join(parts, ", ") + ")"
}

func hostApprovalValue(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, value)
	if runes := []rune(value); len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return value
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
