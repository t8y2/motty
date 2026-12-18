package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"motty/internal/ai/contextmgr"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
)

func TestFailedRequestsWithoutUsageDoNotRecordCosts(t *testing.T) {
	p := &fakeProvider{turns: []turn{{err: errors.New("connection failed")}}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.OnRequest = func(contextmgr.Snapshot, llm.Usage) {
		t.Fatal("failed request without usage must not enter the ledger")
	}
	if _, err := Run(t.Context(), cfg, nil, "hello", func(Event) {}); err == nil {
		t.Fatal("expected provider failure")
	}
}

func TestUsageAnchorInsideAgent(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c1", tools.NameTerminalExec, lsArgs), {Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 12000, CacheReadTokens: 9000, CacheWriteTokens: 1000, OutputTokens: 42}}}},
		{events: []llm.Event{text("ok"), done(13000, 10)}},
	}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.Limits.Context = 128000
	var snaps []contextmgr.Snapshot
	cfg.OnRequest = func(s contextmgr.Snapshot, _ llm.Usage) { snaps = append(snaps, s) }
	if _, err := Run(context.Background(), cfg, nil, "go", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	second := p.reqs[1].Messages
	want := 12042 + contextmgr.MessageTokens(second[len(second)-1])
	if snaps[1].Used != want {
		t.Fatalf("next request used %d, want %d including local result only", snaps[1].Used, want)
	}
}

func TestMeasuredUsageTriggersCompression(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{call("c1", tools.NameTerminalExec, lsArgs), done(110000, 10)}},
		{events: []llm.Event{text("summary"), done(1000, 10)}},
		{events: []llm.Event{text("ok"), done(13000, 10)}},
	}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.AutoCompact = true
	cfg.Limits.Context = 128000
	h := []llm.Message{}
	for range 3 {
		h = append(h, llm.Message{Role: llm.RoleUser, Text: strings.Repeat("x", 1000)}, llm.Message{Role: llm.RoleAssistant, Text: "ack"})
	}
	if _, err := Run(context.Background(), cfg, h, "go", func(Event) {}); err != nil {
		t.Fatal(err)
	}
	if len(p.reqs) != 3 || p.reqs[1].System != summaryPrompt {
		t.Fatalf("expected summary at measured threshold; calls=%d", len(p.reqs))
	}
}

func TestUsageAnchorAcrossRunsWithMissingUsage(t *testing.T) {
	p := &fakeProvider{turns: []turn{
		{events: []llm.Event{text("one"), done(6000, 30)}},
		{events: []llm.Event{text("two"), done(0, 0)}},
		{events: []llm.Event{text("three"), done(7000, 20)}},
	}}
	cfg := newCfg(p, &fakeBackend{}, true)
	cfg.Limits.Context = 128000
	var snap contextmgr.Snapshot
	cfg.OnRequest = func(s contextmgr.Snapshot, _ llm.Usage) { snap = s }
	var history []llm.Message
	for i, q := range []string{"first", "second", "third"} {
		added, e := Run(context.Background(), cfg, history, q, func(Event) {})
		if e != nil {
			t.Fatal(e)
		}
		if i > 0 {
			want := 6030
			for _, m := range p.reqs[i].Messages[2:] {
				want += contextmgr.MessageTokens(m)
			}
			if snap.Used != want || snap.Measured != 6030 {
				t.Fatalf("run %d: used %d, measured %d, want %d", i, snap.Used, snap.Measured, want)
			}
		}
		history = append(history, added...)
		cfg.Projection.Anchor = snap.Next
	}
	if snap.Next.Measured != 7020 {
		t.Fatal("latest successful usage did not replace the anchor")
	}
}
