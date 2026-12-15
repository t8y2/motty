package gate

import (
	"context"
	"encoding/json"
	"testing"

	"motty/internal/ai/tools"
)

// forwardStub answers the saved forwards without any session machinery.
// Embedding Backend gives it every other method the interface needs; none is
// called.
type forwardStub struct{ Backend }

func (forwardStub) ListForwards(context.Context, tools.ForwardListArgs) (string, error) {
	return `{"status":"ok","forwards":[]}`, nil
}

func (forwardStub) UpdateForward(context.Context, tools.ForwardUpdateArgs) (string, error) {
	return `{"status":"saved"}`, nil
}

func TestForwardToolsRequireFullAccess(t *testing.T) {
	update := json.RawMessage(`{"forward_id":1,"destination_host":"10.0.0.2"}`)
	list := json.RawMessage(`{}`)
	for _, mode := range []Mode{ModeAsk, ModeObserve} {
		g := Gate{Backend: forwardStub{}, ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: mode}
		if result := g.runForwardManageTool(context.Background(), tools.NameForwardUpdate, update); !result.IsError || !result.Denied {
			t.Fatalf("mode %v let forward_update through: %+v", mode, result)
		}
		if result := g.runForwardManageTool(context.Background(), tools.NameForwardList, list); !result.IsError {
			t.Fatalf("mode %v let forward_list through: %+v", mode, result)
		}
	}
	g := Gate{Backend: forwardStub{}, ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: ModeAllowAll}
	if result := g.runForwardManageTool(context.Background(), tools.NameForwardUpdate, update); result.IsError {
		t.Fatalf("full access refused forward_update: %+v", result)
	}
	if result := g.runForwardManageTool(context.Background(), tools.NameForwardList, list); result.IsError {
		t.Fatalf("full access refused forward_list: %+v", result)
	}
}

func TestForwardToolsUnavailableWithoutBackend(t *testing.T) {
	g := Gate{ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: ModeAllowAll}
	if result := g.runForwardManageTool(context.Background(), tools.NameForwardList, json.RawMessage(`{}`)); !result.IsError {
		t.Fatalf("a backend without forwards answered: %+v", result)
	}
}
