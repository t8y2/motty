package agent

import (
	"context"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"strings"
	"testing"
)

func TestAutoCompact(t *testing.T) {
	for _, c := range []struct {
		n              int
		prune, compact bool
	}{{69, false, false}, {70, true, false}, {84, true, false}, {85, true, true}, {100, true, true}} {
		a, b := thresholds(contextmgr.Snapshot{Used: c.n, Budget: 100})
		if a != c.prune || b != c.compact {
			t.Fatal(c)
		}
	}
	err := &llm.HTTPError{StatusCode: 400, Body: "context_length_exceeded"}
	if isOverflow(&llm.HTTPError{StatusCode: 401, Body: err.Body}) || isOverflow(&llm.HTTPError{StatusCode: 400, Body: "bad request"}) {
		t.Fatal("not overflow")
	}
	h := []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("old ", 500)}, {Role: llm.RoleAssistant, Text: "ok"}, {Role: llm.RoleUser, Text: "second"}, {Role: llm.RoleAssistant, Text: "ok"}, {Role: llm.RoleUser, Text: "third"}, {Role: llm.RoleAssistant, Text: "ok"}}
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c1", tools.NameTerminalExec, lsArgs), done(10, 1)}},
		{err: err},
		{events: []llm.Event{text("goal"), done(50, 2)}},
		{events: []llm.Event{text("finished"), done(30, 3)}},
	}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.AutoCompact = true
	cfg.Limits.Context = 128000
	commits := 0
	cfg.OnCheckpoint = func(cp contextmgr.Checkpoint) error { commits++; return nil }
	starts := 0
	got, e := Run(context.Background(), cfg, h, "go", func(ev Event) {
		if ev.Kind == EventToolStart {
			starts++
		}
		if ev.Kind == EventDone && ev.UsageIncomplete {
			t.Error("a rejected request without usage should not mark successful usage incomplete")
		}
	})
	if e != nil || len(got) != 4 || commits != 1 || starts != 1 || len(p.reqs) != 4 || len(p.reqs[2].Tools) != 0 {
		t.Fatal(e, len(got), commits, starts, len(p.reqs))
	}
}

func TestRejectOversizedDraft(t *testing.T) {
	cfg := newCfg(&fakeProvider{}, &fakeBackend{}, true)
	cfg.Limits.Context = 8192
	got, e := Run(context.Background(), cfg, nil, strings.Repeat("x", 40000), func(Event) {})
	if e == nil || len(got) != 0 {
		t.Fatalf("unexpected history size %d", len(got))
	}
}
func TestOptionalCompactionFailure(t *testing.T) {
	cfg := Config{AutoCompact: true, Provider: &fakeProvider{}, Model: "m"}
	cfg.Limits.Context = 10000
	r := llm.Request{MaxTokens: 1000, Messages: []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("a", 23000)}, {Role: llm.RoleUser, Text: "b"}, {Role: llm.RoleUser, Text: "c"}}}
	var v requestView
	got, s, e := v.prepare(context.Background(), cfg, r, 3, false)
	if e != nil || len(got.Messages) != 3 || s.Used*100 < s.Budget*85 {
		t.Fatal(e, s)
	}
}

func TestUnknownWindowRecovery(t *testing.T) {
	rejected := &llm.HTTPError{StatusCode: 400, Body: "context_length_exceeded"}
	for _, enabled := range []bool{false, true} {
		p := &fakeProvider{turns: []turn{{err: rejected}, {events: []llm.Event{text("goal"), done(1, 1)}}, {events: []llm.Event{text("done"), done(1, 1)}}}}
		got, e := Run(t.Context(), Config{Provider: p, AutoCompact: enabled}, compactHistory(), "retry", func(Event) {})
		if enabled {
			if e != nil || len(p.reqs) != 3 || len(got) != 2 {
				t.Fatal(e, len(p.reqs), len(got))
			}
		} else if e == nil || len(p.reqs) != 1 || len(got) != 0 {
			t.Fatal("rejected draft entered history")
		}
	}
}

func TestStreamOverflowClassification(t *testing.T) {
	if !isOverflow(&llm.ProviderError{Code: "context_length_exceeded", Message: "invalid input"}) || isOverflow(&llm.ProviderError{Code: "rate_limit_exceeded"}) {
		t.Fatal("stream error classification")
	}
}
