//go:build !windows

package workbench

import (
	"encoding/json"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/store"
	"motty/internal/ai/usage"
	"strings"
	"testing"
)

func TestHistoryHidesCostsButUsageStillShowsEstimate(t *testing.T) {
	s, _ := panelState(t, nil)
	withModel(t, s)
	s.ai.modelProvider, s.ai.modelName = "p", "gpt-x"
	if err := json.Unmarshal([]byte(`{"lab":{"models":{"gpt-x":{"cost":{"input":0.3,"output":1.2,"cache_read":0.006}}}}}`), &s.ai.catalog.data); err != nil {
		t.Fatal(err)
	}
	recorded, err := s.ai.store.CreateConversation("recorded", "")
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.ai.store.CreateConversation("old", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ai.store.RecordUsage(recorded.ID, usage.Record{ID: "r", Provider: "p", Model: "gpt-x", Tokens: llm.Usage{InputTokens: 1000000, OutputTokens: 1000000}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ai.store.AppendMessage(old.ID, store.StoredMessage{Role: "user", Text: strings.Repeat("a", 300)}); err != nil {
		t.Fatal(err)
	}
	s.aiPanelLoadHistory()
	s.ai.open = true
	s.ai.panel.history = true
	_, labels := paintAt(s, panelWide)
	historyText := strings.Join(labels, "\n")
	if !hasText(labels, "recorded") || !hasText(labels, "old") || strings.Contains(historyText, "$") || strings.Contains(historyText, "Estimated from saved messages") {
		t.Fatalf("history should show titles without costs: %v", labels)
	}
	s.aiOpenConversation(old.ID)
	s.ai.panel.history = false
	s.ai.meter.show()
	_, labels = paintAt(s, panelWide)
	if !strings.Contains(strings.Join(labels, "\n"), "Estimated from saved messages") {
		t.Fatalf("opened history estimate missing: %v", labels)
	}
}

func TestCostDoesNotRoundSmallAmountsToZero(t *testing.T) {
	s, _ := panelState(t, nil)
	if got := s.costText(nil); strings.Contains(got, "$0.0000") {
		t.Fatalf("missing usage shown as zero: %q", got)
	}
	r := usage.Record{NanoUSD: 300, Complete: true}
	if got := s.costText([]usage.Record{r}); !strings.Contains(got, "$0.0000003") {
		t.Fatalf("small cost rounded: %q", got)
	}
}

func TestRecordedCostDoesNotChangeWithCurrentPrices(t *testing.T) {
	s, _ := panelState(t, nil)
	if err := json.Unmarshal([]byte(`{"lab":{"models":{"gpt-x":{"cost":{"input":0.3}}}}}`), &s.ai.catalog.data); err != nil {
		t.Fatal(err)
	}
	record := usage.Record{
		Provider: "p", Model: "gpt-x", Tokens: llm.Usage{InputTokens: 1000000},
		NanoUSD: 100000000, Complete: true,
		Prices: modelcatalog.Prices{Input: numberForTest("0.1")},
	}
	if got := s.costText([]usage.Record{record}); got != "≈ $0.1000" {
		t.Fatalf("recorded cost changed with catalog: %q", got)
	}
	if got := s.usagePrices(record); got.Input == nil || got.Input.String() != "0.1" {
		t.Fatalf("recorded price source changed: %+v", got)
	}
	free := usage.Record{Provider: "p", Model: "gpt-x", Tokens: record.Tokens,
		Prices: modelcatalog.Prices{Input: numberForTest("0")}, Complete: true}
	if got := s.costText([]usage.Record{free}); got != "≈ $0.0000" {
		t.Fatalf("recorded free usage was repriced: %q", got)
	}
	unknown := usage.Record{Provider: "p", Model: "unknown", Tokens: record.Tokens, Complete: true}
	if got := s.costText([]usage.Record{unknown}); got == "≈ $0.0000" {
		t.Fatalf("unpriced legacy usage was reported as free: %q", got)
	}
}

func numberForTest(value string) *json.Number {
	n := json.Number(value)
	return &n
}
