package cli

import (
	"errors"
	"reflect"
	"testing"

	"motty/internal/ai/llm"
)

func TestReadOpenCodeModels(t *testing.T) {
	raw := []byte("anthropic/claude-sonnet\r\nopenai/gpt-5.3-codex\n\nanthropic/claude-sonnet\nbad line\n")
	got, err := readOpenCodeModels(raw)
	want := []llm.ModelInfo{
		{ID: "anthropic/claude-sonnet", DisplayName: "anthropic/claude-sonnet"},
		{ID: "openai/gpt-5.3-codex", DisplayName: "openai/gpt-5.3-codex"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %+v, %v; want %+v", got, err, want)
	}
}

func TestReadOpenCodeModelsRejectsEmptyCatalog(t *testing.T) {
	got, err := readOpenCodeModels([]byte("bad line\n\n"))
	if got != nil || !errors.Is(err, ErrOpenCodeModelDiscovery) {
		t.Fatalf("models = %+v, err = %v", got, err)
	}
}
