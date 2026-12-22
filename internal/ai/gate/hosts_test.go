package gate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// hostStub answers the host catalog without any session machinery. Embedding
// Backend gives it every other method the interface needs; none is called.
type hostStub struct {
	Backend
	edits *int
}

func (s hostStub) QueryHosts(_ context.Context, a tools.HostQueryArgs) (string, error) {
	if a.Action == "read" {
		return `{"status":"ok","host":{"id":"host_x","protocol":"ssh","label":"Box","address":"10.0.0.5","port":22,"user":"root"}}`, nil
	}
	return `{"status":"ok","hosts":[]}`, nil
}

func (s hostStub) EditHost(context.Context, tools.HostEditArgs) (string, error) {
	if s.edits != nil {
		*s.edits++
	}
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

func TestInAppHostEditsAskBeforeChangingTheCatalog(t *testing.T) {
	for _, tc := range []struct {
		name      string
		raw       string
		level     risk.Level
		summary   string
		approved  bool
		wantError bool
		wantDeny  bool
	}{
		{
			name: "create", raw: `{"action":"create","label":"Lab","address":"192.168.14.138","user":"root"}`,
			level: risk.Medium, summary: "Create saved host: Lab (ssh root@192.168.14.138)", approved: true,
		},
		{
			name: "update", raw: `{"action":"update","host_id":"host_x","port":2222}`,
			level: risk.Medium, summary: "Changes: port=2222", approved: true,
		},
		{
			name: "delete", raw: `{"action":"delete","host_id":"host_x"}`,
			level: risk.High, summary: "Delete saved host: Box (host_x, root@10.0.0.5:22, ssh)", approved: true,
		},
		{
			name: "declined", raw: `{"action":"create","label":"Lab","address":"192.168.14.138"}`,
			level: risk.Medium, summary: "Create saved host: Lab", approved: false, wantError: true, wantDeny: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edits := 0
			var requests []Request
			g := Gate{
				Backend: hostStub{edits: &edits}, HostManageEnabled: true, Mode: ModeAsk,
				Policy: risk.Policy{Enabled: true, AutoUpTo: risk.Low},
				Approver: func(_ context.Context, request Request) (bool, string, error) {
					requests = append(requests, request)
					return tc.approved, "", nil
				},
			}
			result := g.runHostManageTool(context.Background(), tools.NameHostEdit, json.RawMessage(tc.raw))
			if result.IsError != tc.wantError || result.Denied != tc.wantDeny {
				t.Fatalf("result = %+v, want error=%v denied=%v", result, tc.wantError, tc.wantDeny)
			}
			if len(requests) != 1 {
				t.Fatalf("approval requests = %d, want 1", len(requests))
			}
			request := requests[0]
			if request.Tool != tools.NameHostEdit || request.Kind != tools.HostWrite || request.Assessment.Level != tc.level ||
				!strings.Contains(request.Summary, tc.summary) {
				t.Fatalf("approval request = %+v", request)
			}
			wantEdits := 1
			if !tc.approved {
				wantEdits = 0
			}
			if edits != wantEdits {
				t.Fatalf("edits = %d, want %d", edits, wantEdits)
			}
		})
	}
	// A declined catalog read still executes as a read tool; edits are the ones
	// that need permission.
	queried := false
	g := Gate{
		Backend: hostStub{}, HostManageEnabled: true, Mode: ModeAsk,
		Approver: func(context.Context, Request) (bool, string, error) {
			queried = true
			return false, "", nil
		},
	}
	if result := g.runHostManageTool(context.Background(), tools.NameHostQuery, json.RawMessage(`{"action":"hosts"}`)); result.IsError || queried {
		t.Fatalf("host_query = %+v, approval asked = %v", result, queried)
	}
}
