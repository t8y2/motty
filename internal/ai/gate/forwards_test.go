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

func (forwardStub) CreateForward(context.Context, tools.ForwardCreateArgs) (string, error) {
	return `{"status":"saved"}`, nil
}

func (forwardStub) RemoveForward(context.Context, tools.ForwardRemoveArgs) (string, error) {
	return `{"status":"saved"}`, nil
}

func TestForwardToolsRequireFullAccess(t *testing.T) {
	update := json.RawMessage(`{"forward_id":1,"destination_host":"10.0.0.2"}`)
	create := json.RawMessage(`{"host_id":"host_a","label":"Database","local_port":15432,"destination_host":"10.0.0.5","destination_port":5432}`)
	remove := json.RawMessage(`{"forward_id":1}`)
	list := json.RawMessage(`{}`)
	for _, mode := range []Mode{ModeAsk, ModeObserve} {
		g := Gate{Backend: forwardStub{}, ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: mode}
		for name, raw := range map[string]json.RawMessage{
			tools.NameForwardUpdate: update, tools.NameForwardCreate: create, tools.NameForwardRemove: remove,
		} {
			if result := g.runForwardManageTool(context.Background(), name, raw); !result.IsError || !result.Denied {
				t.Fatalf("mode %v let %s through: %+v", mode, name, result)
			}
		}
		if result := g.runForwardManageTool(context.Background(), tools.NameForwardList, list); !result.IsError {
			t.Fatalf("mode %v let forward_list through: %+v", mode, result)
		}
	}
	g := Gate{Backend: forwardStub{}, ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: ModeAllowAll}
	for name, raw := range map[string]json.RawMessage{
		tools.NameForwardUpdate: update, tools.NameForwardList: list,
		tools.NameForwardCreate: create, tools.NameForwardRemove: remove,
	} {
		if result := g.runForwardManageTool(context.Background(), name, raw); result.IsError {
			t.Fatalf("full access refused %s: %+v", name, result)
		}
	}
}

func TestForwardToolsUnavailableWithoutBackend(t *testing.T) {
	g := Gate{ForwardManageEnabled: true, ForwardWriteFullAccess: true, Mode: ModeAllowAll}
	if result := g.runForwardManageTool(context.Background(), tools.NameForwardList, json.RawMessage(`{}`)); !result.IsError {
		t.Fatalf("a backend without forwards answered: %+v", result)
	}
}
