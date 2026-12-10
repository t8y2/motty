package gate

import (
	"context"
	"encoding/json"

	"motty/internal/ai/tools"
)

// HostManageBackend is optional: a backend that was not given a host catalog to
// manage leaves the host tools unavailable.
type HostManageBackend interface {
	QueryHosts(context.Context, tools.HostQueryArgs) (string, error)
	EditHost(context.Context, tools.HostEditArgs) (string, error)
}

// runHostManageTool serves the saved host catalog tools. Reading the whole
// catalog is as powerful as changing it, so both follow the same full-access
// gate as note_edit: without it the caller is refused, and a backend that was
// not given a catalog reports the tools unavailable.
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
