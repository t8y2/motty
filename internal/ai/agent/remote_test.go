package agent

import (
	"encoding/json"
	"reflect"
	"testing"

	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/tools"
)

func TestRemoteMessagesPreserveToolFailures(t *testing.T) {
	original := []llm.Message{{Role: llm.RoleTool, ToolCallID: "call", Text: "permission denied", ToolFailed: true}}
	data, err := json.Marshal(EncodeMessages(original))
	if err != nil {
		t.Fatal(err)
	}
	var wire []RemoteMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	got := DecodeMessages(wire)
	if len(got) != 1 || !got[0].ToolFailed || got[0].ToolCallID != "call" {
		t.Fatalf("tool failure lost in relay transport: %+v", got)
	}
}

func TestRemoteStartPreservesContextState(t *testing.T) {
	anchor := &contextmgr.Anchor{
		Provider: "provider", Model: "model", Window: 8192, Count: 3, Measured: 1200,
		Cuts: map[int]contextmgr.Cut{1: {Limit: 512, Digest: [32]byte{1, 2}}},
	}
	start := RemoteStart{
		Limits:     modelcatalog.Limits{Context: 8192, Output: 1024},
		Projection: contextmgr.Projection{Provider: "provider", Anchor: anchor},
		Checkpoint: contextmgr.Checkpoint{Summary: "summary", Count: 2, Anchor: anchor,
			Events: []contextmgr.CompactionEvent{{At: 3, Automatic: true}}},
		AutoPrune: true, AutoCompact: true, Tools: []tools.Spec{},
	}
	data, err := json.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	var got RemoteStart
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(start, got) {
		t.Fatalf("context state changed in transit: %+v", got)
	}
}
