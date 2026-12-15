package gate

import (
	"context"
	"encoding/json"

	"motty/internal/ai/tools"
)

// ForwardManageBackend is optional: a backend that has no saved forwards (or
// was not given access to them) leaves the port forward tools unavailable.
type ForwardManageBackend interface {
	ListForwards(context.Context, tools.ForwardListArgs) (string, error)
	UpdateForward(context.Context, tools.ForwardUpdateArgs) (string, error)
}

// runForwardManageTool serves the saved port forward tools. Reading and changing
// the saved forwards both follow the same full-access gate as the host catalog:
// without it the caller is refused, and a backend that was not given the saved
// forwards reports the tools unavailable.
func (g Gate) runForwardManageTool(ctx context.Context, name string, raw json.RawMessage) Result {
	b, ok := g.Backend.(ForwardManageBackend)
	if !g.ForwardManageEnabled || !ok {
		return Result{Text: "port forward tools are unavailable", IsError: true}
	}
	if g.ForwardWriteFullAccess && g.Mode != ModeAllowAll {
		return Result{Text: "port forward tools require full access", IsError: true, Denied: true}
	}
	var value string
	var err error
	if name == tools.NameForwardList {
		a, e := tools.DecodeForwardList(raw)
		if e != nil {
			return forwardFailure("validation_error", e)
		}
		value, err = b.ListForwards(ctx, a)
	} else {
		a, e := tools.DecodeForwardUpdate(raw)
		if e != nil {
			return forwardFailure("validation_error", e)
		}
		value, err = b.UpdateForward(ctx, a)
	}
	var status struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal([]byte(value), &status)
	// A domain failure carries its precise status even alongside a Go error;
	// only a transport failure without a structured result needs a fallback.
	if err != nil && status.Status == "" {
		return forwardFailure("storage_error", err)
	}
	okStatus := status.Status == "ok" || status.Status == "saved"
	return Result{Text: value, IsError: err != nil || !okStatus}
}

func forwardFailure(status string, err error) Result {
	raw, _ := json.Marshal(map[string]any{"status": status, "message": err.Error()})
	return Result{Text: string(raw), IsError: true}
}
