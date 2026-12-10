package gate

import (
	"context"
	"encoding/json"
	"testing"

	"motty/internal/ai/tools"
)

// hostStub answers the host catalog without any session machinery. Embedding
// Backend gives it every other method the interface needs; none is called.
type hostStub struct{ Backend }

func (hostStub) QueryHosts(context.Context, tools.HostQueryArgs) (string, error) {
	return `{"status":"ok","hosts":[]}`, nil
}

func (hostStub) EditHost(context.Context, tools.HostEditArgs) (string, error) {
	return `{"status":"saved"}`, nil
}

func TestHostCatalogToolsRequireFullAccess(t *testing.T) {
	raw := json.RawMessage(`{"action":"delete","host_id":"host_x"}`)
	query := json.RawMessage(`{"action":"hosts"}`)
	for _, mode := range []Mode{ModeAsk, ModeObserve} {
		g := Gate{Backend: hostStub{}, HostManageEnabled: true, HostWriteFullAccess: true, Mode: mode}
		if result := g.runHostManageTool(context.Background(), tools.NameHostEdit, raw); !result.IsError || !result.Denied {
			t.Fatalf("mode %v let host_edit through: %+v", mode, result)
		}
		if result := g.runHostManageTool(context.Background(), tools.NameHostQuery, query); !result.IsError {
			t.Fatalf("mode %v let host_query through: %+v", mode, result)
		}
	}
	g := Gate{Backend: hostStub{}, HostManageEnabled: true, HostWriteFullAccess: true, Mode: ModeAllowAll}
	if result := g.runHostManageTool(context.Background(), tools.NameHostEdit, raw); result.IsError {
		t.Fatalf("full access refused host_edit: %+v", result)
	}
}

func TestHostCatalogToolsUnavailableWithoutBackend(t *testing.T) {
	g := Gate{HostManageEnabled: true, HostWriteFullAccess: true, Mode: ModeAllowAll}
	if result := g.runHostManageTool(context.Background(), tools.NameHostQuery, json.RawMessage(`{"action":"hosts"}`)); !result.IsError {
		t.Fatalf("a backend without the catalog answered: %+v", result)
	}
}
