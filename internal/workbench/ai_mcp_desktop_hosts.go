package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"motty/internal/ai/gate"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
	"motty/internal/configstore"
	"motty/internal/i18n"
)

const (
	mcpHostUpdate   = "host_update"
	mcpTerminalOpen = "terminal_open"
)

func desktopHostTools() []tools.Spec {
	return []tools.Spec{
		{
			Name: mcpHostUpdate, Kind: tools.HostWrite,
			Description: "Update the display label or SSH login name of an already authorized saved host. Pass host_id from list_hosts. Follows the HTTP MCP access level. On success, the saved change is immediately reflected in the host list. No existing SSH connection is reauthenticated.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"host_id":{"type":"string","minLength":1,"maxLength":256},"label":{"type":"string","minLength":1,"maxLength":256},"username":{"type":"string","minLength":1,"maxLength":256}},"required":["host_id"],"anyOf":[{"required":["label"]},{"required":["username"]}],"additionalProperties":false}`),
		},
		{
			Name: mcpTerminalOpen, Kind: tools.Exec,
			Description: "Open a new interactive SSH terminal in the desktop for an authorized host_id from list_hosts. Follows the HTTP MCP access level. The returned session_id is a terminal handle; wait for ready in list_sessions before running commands. A normal desktop authentication prompt may need attention.",
			Schema:      json.RawMessage(`{"type":"object","properties":{"host_id":{"type":"string","minLength":1,"maxLength":256}},"required":["host_id"],"additionalProperties":false}`),
		},
	}
}

type desktopHostArgs struct {
	ID       string  `json:"host_id"`
	Label    *string `json:"label,omitempty"`
	Username *string `json:"username,omitempty"`
}

func decodeDesktopHostArgs(name string, raw []byte) (a desktopHostArgs, err error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return a, errors.New("expected a host tool argument object")
	}
	for field, rawValue := range fields {
		if field != "host_id" && (name != mcpHostUpdate || (field != "label" && field != "username")) {
			return a, errors.New("unexpected argument for this host tool")
		}
		var value string
		if string(rawValue) == "null" || json.Unmarshal(rawValue, &value) != nil {
			return a, errors.New("host tool arguments must be strings")
		}
	}
	if json.Unmarshal(raw, &a) != nil || a.ID == "" || len(a.ID) > 256 {
		return a, errors.New("use a valid host_id from list_hosts")
	}
	if name == mcpHostUpdate && a.Label == nil && a.Username == nil {
		return a, errors.New("provide a label or username to update")
	}
	if a.Label != nil {
		*a.Label = strings.TrimSpace(*a.Label)
		if !validHostLabel(*a.Label) {
			return a, errors.New("label must be nonempty and contain no control characters")
		}
	}
	if a.Username != nil && (*a.Username == "" || len(*a.Username) > 256 ||
		strings.ContainsFunc(*a.Username, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })) {
		return a, errors.New("username must be nonempty and contain no whitespace or control characters")
	}
	return a, nil
}

func (state *State) desktopMCPHost(id string) (Host, error) {
	if state.agentHosts[id] {
		for _, host := range state.hosts {
			if host.CatalogID == id && host.isSSH() && !host.mosh() && !host.et() {
				return host, nil
			}
		}
	}
	return Host{}, errors.New("no authorized plain SSH host with that ID")
}

func (state *State) desktopTerminalPending() bool {
	return state.pendingWorkspace != 0 || state.pendingPane != 0 ||
		state.pendingDirectory != "" || state.pendingSplitFrom != 0 || state.pendingDuplicate.workspace != 0
}

func desktopHostFailure(err error) gate.Result {
	return gate.Result{Text: err.Error(), IsError: true}
}

// runDesktopHostTool runs only on the HTTP hub. It does not give the in-app or
// windowless backends new capabilities, and checks consent against the same
// host before and after the question in the desktop.
func (hub *AIHub) runDesktopHostTool(ctx context.Context, name string, raw []byte) gate.Result {
	access := hub.gate()
	if access.Mode == gate.ModeObserve {
		return gate.Result{Text: "this connection is read-only", IsError: true, Denied: true}
	}
	a, err := decodeDesktopHostArgs(name, raw)
	if err != nil {
		return desktopHostFailure(err)
	}
	window, _, err := hub.resolve(ctx, "")
	if err != nil {
		return desktopHostFailure(err)
	}
	state := window.state
	var language i18n.Language
	host, err := aiCall(state, ctx, func() (Host, error) {
		language = state.language
		return state.desktopMCPHost(a.ID)
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	open, update := "Open a new interactive SSH terminal", "Update the saved SSH profile"
	label, login := "\nNew label: ", "\nReplace the SSH login name (value hidden)"
	format := "%s\nHost: %s (%s:%d)"
	if language == i18n.Russian {
		open, update = "Открыть новый интерактивный терминал SSH", "Изменить сохранённый профиль SSH"
		label, login = "\nНовое название: ", "\nЗаменить имя пользователя SSH (значение скрыто)"
		format = "%s\nХост: %s (%s:%d)"
	}
	kind, summary := tools.Exec, open
	if name == mcpHostUpdate {
		kind, summary = tools.HostWrite, update
		if a.Label != nil {
			summary += label + *a.Label
		}
		if a.Username != nil {
			summary += login
		}
	}
	// Keep any approval in the same window whose authorized host we resolved.
	access.Approver = func(ctx context.Context, request gate.Request) (bool, string, error) {
		if window.show != nil {
			state.aiPost(func(*State) { window.show() })
		}
		return state.aiApprover(ctx, request)
	}
	if denied := access.AuthorizeAction(ctx, gate.Request{
		Tool: name, Kind: kind, SessionLabel: host.Label,
		Summary:    fmt.Sprintf(format, summary, host.Label, host.Address, host.Port),
		Assessment: risk.Assessment{Level: risk.Medium},
	}); denied != nil {
		return *denied
	}
	result, err := aiCall(state, ctx, func() (any, error) {
		current, err := state.desktopMCPHost(a.ID)
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(host, current) {
			return nil, errors.New("host changed during this request; list hosts and try again")
		}
		if name == mcpHostUpdate {
			return state.desktopMCPUpdateHost(current, a)
		}
		// These fields belong to an existing desktop action. Do not let an
		// MCP request consume its pane, inherit a split, or share a transport.
		if state.desktopTerminalPending() {
			return nil, errors.New("a desktop terminal action is already pending")
		}
		current.ShareTabs = false
		session := state.newHostSession(current)
		if session == nil {
			return nil, errors.New("could not create a terminal tab")
		}
		session.mcpOwner = gate.OutputOwner(ctx)
		state.invalidateWindow()
		status := "connecting"
		if aiSessionInfo(session).Ready {
			status = "ready"
		}
		return map[string]string{"session_id": hubHandle(window.id, sessionHandle(session.ID)), "status": status}, nil
	})
	if err != nil {
		return desktopHostFailure(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return desktopHostFailure(err)
	}
	return gate.Result{Text: string(data), Structured: data}
}

func (state *State) desktopMCPUpdateHost(previous Host, a desktopHostArgs) (map[string]string, error) {
	if state.hostDialogMode == hostDialogEdit && state.hostDialogID == previous.ID && state.modal != modalNone {
		return nil, errors.New("finish editing this host in the desktop before updating it through MCP")
	}
	updated := previous
	if a.Label != nil {
		updated.Label = *a.Label
		for _, other := range state.hosts {
			if other.ID != updated.ID && sameHostGroup(other, updated) &&
				strings.EqualFold(strings.TrimSpace(other.Label), updated.Label) {
				return nil, errors.New("another host in that group already uses this label")
			}
		}
	}
	if a.Username != nil {
		updated.User = *a.Username
	}
	if err := state.saveEditedHost(updated, previous, true); err != nil {
		if errors.Is(err, configstore.ErrConflict) {
			_ = state.refreshShared()
			state.invalidateWindow()
			return nil, errors.New("host update conflict; list hosts again before retrying")
		}
		// Storage errors can include record data; don't return them to MCP.
		return nil, errors.New("could not save the host; check the desktop")
	}
	state.invalidateWindow()
	return map[string]string{"host_id": updated.CatalogID, "status": "saved"}, nil
}

// A login can itself be a one-time credential. Preserve ordinary user@address
// output, but don't put a BHost login ticket into an MCP listing.
func mcpDisplayAddress(address string) string {
	if strings.HasPrefix(address, "b64>>") {
		if _, endpoint, ok := strings.Cut(address, "@"); ok {
			return endpoint
		}
		return ""
	}
	return address
}
