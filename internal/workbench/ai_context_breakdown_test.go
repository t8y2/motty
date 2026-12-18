//go:build !windows

package workbench

import (
	"motty/internal/ai/agent"
	"motty/internal/ai/usage"
	"strings"
	"testing"
)

func TestContextPreviewIncludesPromptAndToolDefinitions(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	for _, mode := range []agent.Mode{agent.ModeAsk, agent.ModeAgent} {
		s.ai.mode = mode
		s.updateAIMeter()
		v := s.meterSnapshot()
		if v.System <= 0 || v.Tools <= 0 || v.Used != v.Total() {
			t.Fatalf("mode %v: %+v", mode, v)
		}
	}
}

func TestModelCostRowsHideInternalProviderIDs(t *testing.T) {
	s, _ := panelState(t, nil)
	s.ai.meter.records = []usage.Record{
		{Provider: "p0123456789abcdef", Model: "model-x"},
		{Provider: "p9876543210abcdef", Model: "model-y"},
	}
	var labels []string
	s.declareModelCosts(func(k, v string) { labels = append(labels, k) })
	found := map[string]bool{}
	for _, label := range labels {
		if label == "model-x" || label == "model-y" {
			found[label] = true
		}
		if strings.Contains(label, "p0123456789abcdef") || strings.Contains(label, "p9876543210abcdef") {
			t.Fatalf("internal ID shown: %q", label)
		}
	}
	if len(found) != 2 {
		t.Fatalf("model names missing from labels: %v", labels)
	}
}
