package cli

import (
	"bytes"
	"encoding/json"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestCodexModelCatalog checks pagination, picker visibility, and identity.
func TestCodexModelCatalog(t *testing.T) {
	responses := strings.NewReader(`{"id":1,"result":{}}
{"method":"notice"}
{"id":2,"result":{"data":[{"id":"alias","model":"gpt-new","displayName":"GPT New"},{"model":"hidden","hidden":true}],"nextCursor":"next"}}
{"id":3,"result":{"data":[{"model":"gpt-new"},{"model":"gpt-other"}],"nextCursor":null}}`)
	var requests bytes.Buffer
	got, err := readCodexModels(&requests, responses)
	want := []llm.ModelInfo{{ID: "gpt-new", DisplayName: "GPT New"}, {ID: "gpt-other"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("catalog = %+v, %v; want %+v", got, err, want)
	}
	decoder := json.NewDecoder(&requests)
	for index, method := range []string{"initialize", "initialized", "model/list", "model/list"} {
		var request struct {
			Method string `json:"method"`
			Params struct {
				Cursor        string `json:"cursor"`
				IncludeHidden bool   `json:"includeHidden"`
			} `json:"params"`
		}
		if err := decoder.Decode(&request); err != nil || request.Method != method {
			t.Fatalf("request %d = %+v, %v; want %s", index, request, err, method)
		}
		if request.Params.IncludeHidden || (index == 3 && request.Params.Cursor != "next") {
			t.Fatalf("unexpected catalog parameters: %+v", request.Params)
		}
	}
}

// TestInstalledCodexModelCatalog verifies the live CLI without submitting a prompt.
func TestInstalledCodexModelCatalog(t *testing.T) {
	if os.Getenv("MOTTY_TEST_INSTALLED_CLI") != "1" {
		t.Skip("opt-in installed CLI compatibility test")
	}
	provider := New(store.KindCodexCLI, "")
	models, err := provider.Models(t.Context())
	if err != nil || len(models) < 2 || models[0].ID != "default" || models[1].DisplayName == "" {
		t.Fatalf("expected the CLI default and a named model, got %d entries: %v", len(models), err)
	}
	t.Logf("Codex returned %d selectable models", len(models)-1)
}
