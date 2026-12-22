package agent

import (
	"context"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"strings"
	"testing"
)

type summaryProvider struct {
	llm.Provider
	t *testing.T
}

func (p summaryProvider) Stream(ctx context.Context, r llm.Request) (<-chan llm.Event, error) {
	if len(r.Tools) > 0 || strings.Contains(r.Messages[0].Text, "sensitive") {
		p.t.Fatal("unsafe summary")
	}
	ch := make(chan llm.Event, 2)
	ch <- llm.Event{Kind: llm.EventText, Text: "goal"}
	ch <- llm.Event{Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 100}}
	close(ch)
	return ch, nil
}
func TestManualCompact(t *testing.T) {
	h := []llm.Message{{Role: llm.RoleUser, Text: "token=sensitive " + strings.Repeat("a", 600)}, {Role: llm.RoleAssistant, Text: "ok"}, {Role: llm.RoleUser, Text: "second"}, {Role: llm.RoleAssistant, Text: "ok"}, {Role: llm.RoleUser, Text: "third"}}
	cp, e := Compact(context.Background(), Config{Provider: summaryProvider{t: t}, Model: "m"}, h, contextmgr.Checkpoint{})
	if e != nil || cp.Summary != "goal" || cp.Count != 2 || len(cp.Apply(h)) != 3 || cp.After >= cp.Before {
		t.Fatal(cp, e)
	}
}

func compactHistory() []llm.Message {
	return []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("界", 800) + "END"}, {Role: llm.RoleUser, Text: "b"}, {Role: llm.RoleUser, Text: "c"}}
}
func TestRejectFilteredSummary(t *testing.T) {
	p := &fakeProvider{turns: []turn{{events: []llm.Event{text("partial"), {Kind: llm.EventDone, StopReason: "content_filter"}}}}}
	cp, e := Compact(context.Background(), Config{Provider: p}, compactHistory(), contextmgr.Checkpoint{})
	if e == nil || cp.Count != 0 {
		t.Fatal(cp, e)
	}
}
func TestSummaryOverflowPreservesRemainder(t *testing.T) {
	p := &fakeProvider{turns: []turn{{err: &llm.HTTPError{StatusCode: 400, Body: "context_length_exceeded"}}, {events: []llm.Event{text("first"), done(5, 2)}}, {events: []llm.Event{text("final"), done(6, 2)}}}}
	calls := 0
	cp, e := Compact(context.Background(), Config{Provider: p, OnCompactUsage: func(llm.Usage) { calls++ }}, compactHistory(), contextmgr.Checkpoint{})
	if e != nil || calls != 2 || cp.Summary != "final" {
		t.Fatal(cp, calls, e)
	}
	first, second := p.reqs[1].Messages[0].Text, p.reqs[2].Messages[0].Text
	if len(first) >= len(p.reqs[0].Messages[0].Text) || strings.Count(first+second, "界") != 800 || !strings.Contains(second, "END") || !strings.Contains(second, "first") {
		t.Fatal("lost transcript")
	}
}

func TestManualSavingsExcludeUnchangedHeader(t *testing.T) {
	h := compactHistory()
	r := llm.Request{Model: "m", System: strings.Repeat("s", 3000), Messages: h[:2]}
	cfg := Config{Provider: summaryProvider{t: t}, Model: "m"}
	snap, _ := contextmgr.Measure(r, cfg.Limits)
	a := contextmgr.NewAnchor("p", r, h[2], llm.Usage{InputTokens: 5000}, snap)
	cfg.Projection = contextmgr.Projection{Anchor: a, Provider: "p", Preview: true}
	cp, e := Compact(t.Context(), cfg, h, contextmgr.Checkpoint{})
	if e != nil {
		t.Fatal(e)
	}
	r.Messages = cp.Apply(h)
	if cp.After != contextmgr.Estimate(r).Total() {
		t.Fatal(cp)
	}
}
