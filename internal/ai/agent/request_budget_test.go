package agent

import (
	"context"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"strings"
	"testing"
)

func TestRequestBudget(t *testing.T) {
	r := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("x", 10000)}, {Role: llm.RoleUser, Text: "new"}}}
	var v requestView
	cfg := Config{Limits: modelcatalog.Limits{Context: 1024}}
	if _, _, e := v.prepare(context.Background(), cfg, r, 1, false); e == nil {
		t.Fatal("must not silently drop rounds")
	}
	r.Messages = r.Messages[1:]
	view, s, e := v.prepare(context.Background(), cfg, r, 0, false)
	if e != nil || len(view.Messages) != 1 || s.Used >= s.Budget {
		t.Fatal(s, e)
	}
}

func TestDraftCannotTriggerPointlessSummary(t *testing.T) {
	p := &fakeProvider{}
	cfg := Config{Provider: p, AutoCompact: true, Limits: modelcatalog.Limits{Context: 8192}, MaxTokens: 1024}
	got, e := Run(t.Context(), cfg, compactHistory(), strings.Repeat("x", 30000), func(Event) {})
	if e == nil || len(p.reqs) != 0 || len(got) != 0 {
		t.Fatal(e, len(p.reqs))
	}
}
func TestUnusableCheckpointNotCommitted(t *testing.T) {
	cfg := Config{Provider: summaryProvider{t: t}, AutoCompact: true, Limits: modelcatalog.Limits{Context: 8192}, MaxTokens: 1024}
	cfg.OnCheckpoint = func(contextmgr.Checkpoint) error { t.Fatal("premature commit"); return nil }
	r := llm.Request{MaxTokens: 1024, Messages: append(compactHistory(), llm.Message{Role: llm.RoleUser, Text: strings.Repeat("x", 20700)})}
	var v requestView
	if _, _, e := v.prepare(t.Context(), cfg, r, 3, false); e == nil || !v.attempted {
		t.Fatal(e, v)
	}
}
func TestManualSingleCompletedRound(t *testing.T) {
	h := append(compactHistory()[:1], llm.Message{Role: llm.RoleAssistant, Text: "done"})
	cp, e := Compact(t.Context(), Config{Provider: summaryProvider{t: t}}, h, contextmgr.Checkpoint{})
	if e != nil || cp.Count != len(h) || len(cp.Apply(h)) != 1 {
		t.Fatal(cp, e)
	}
}

func TestAutomaticCompactionKeepsMeasuredBaseline(t *testing.T) {
	history := []llm.Message{
		{Role: llm.RoleUser, Text: strings.Repeat("old ", 5000)},
		{Role: llm.RoleAssistant, Text: "one"},
		{Role: llm.RoleUser, Text: "second"},
		{Role: llm.RoleAssistant, Text: "two"},
		{Role: llm.RoleUser, Text: "third"},
		{Role: llm.RoleAssistant, Text: "three"},
	}
	limits := modelcatalog.Limits{Context: 128000, Output: 1024}
	r := llm.Request{Model: "m", System: "system", Messages: history[:len(history)-1], MaxTokens: 1024}
	initial, _ := contextmgr.Measure(r, limits)
	anchor := contextmgr.NewAnchor("p", r, history[len(history)-1], llm.Usage{InputTokens: 20000, OutputTokens: 50}, initial)
	r.Messages = append(history, llm.Message{Role: llm.RoleUser, Text: "next"})
	cfg := Config{Provider: summaryProvider{t: t}, Model: "m", Limits: limits, MaxTokens: 1024, AutoCompact: true,
		Projection: contextmgr.Projection{Provider: "p", Anchor: anchor}}
	var committed contextmgr.Checkpoint
	cfg.OnCheckpoint = func(cp contextmgr.Checkpoint) error { committed = cp; return nil }
	var view requestView
	_, snap, err := view.project(t.Context(), cfg, r, len(history), true)
	before := 20050 + contextmgr.MessageTokens(r.Messages[len(history)])
	if err != nil || committed.Anchor == nil || committed.Before != before || committed.After != snap.Used || snap.Used >= before || snap.Next == nil ||
		len(committed.Events) != 1 || !committed.Events[0].Automatic || committed.Events[0].At != len(r.Messages) {
		t.Fatalf("before %d, checkpoint %+v, snapshot %+v, error %v", before, committed, snap, err)
	}
}

func TestLiveHandoffKeepsInstructionsAndDoesNotCommit(t *testing.T) {
	cfg := Config{Provider: summaryProvider{t: t}, AutoCompact: true, AutoPrune: true, Limits: modelcatalog.Limits{Context: 4096}, MaxTokens: 512}
	cfg.BeforeCompact = func(int) error { t.Fatal("live messages cannot enter durable checkpoint"); return nil }
	r := llm.Request{MaxTokens: 512, Messages: []llm.Message{
		{Role: llm.RoleUser, Text: "inspect only"},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "a", Name: "read", Arguments: strings.Repeat("x", 11000)}}},
		{Role: llm.RoleTool, ToolCallID: "a", Text: "result"},
		{Role: llm.RoleUser, Text: "also check y"},
	}}
	var v requestView
	for range 2 {
		q, s, e := v.prepare(t.Context(), cfg, r, 0, false)
		if e != nil || s.Used >= s.Budget || len(q.Messages) != 2 || !strings.Contains(q.Messages[0].Text, "goal") || !strings.Contains(q.Messages[0].Text, "inspect only") || q.Messages[1].Text != "also check y" {
			t.Fatal(s, e)
		}
	}
	if len(r.Messages) != 4 || r.Messages[0].Text != "inspect only" {
		t.Fatal("mutated history")
	}
}
