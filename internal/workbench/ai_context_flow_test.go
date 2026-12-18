//go:build !windows

package workbench

import (
	"encoding/json"
	"motty/internal/ai/agent"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"strings"
	"testing"
)

func TestAIContextFlow(t *testing.T) {
	model := &scriptedModel{turn: func(index int, r llm.Request) []llm.Event {
		return []llm.Event{{Kind: llm.EventText, Text: "answer"}, {Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 100, OutputTokens: 10}}}
	}}
	s, _ := assistantTestSession(t, model)
	a := &s.ai
	a.settings.keepHistory = true
	price := json.Number("1")
	var v modelcatalog.Overrides
	v.Limit.Output = 1024
	v.Limit.Context = 128000
	v.Cost.Input = &price
	v.Cost.Output = &price
	if e := a.store.SaveOverrides("p", "m", v); e != nil {
		t.Fatal(e)
	}
	send := func(q string) {
		ask(s, q, agent.ModeAsk)
		pumpUntil(t, s, "reply", func() bool { return a.run == nil })
	}
	send(strings.Repeat("original text ", 2000))
	send("second")
	send("third")
	if len(a.meter.records) != 3 || a.conv == 0 {
		t.Fatal(len(a.meter.records), a.conv)
	}
	v.Limit.Context = 8192
	if e := a.store.SaveOverrides("p", "m", v); e != nil {
		t.Fatal(e)
	}
	send("fourth")
	if a.meter.cp.Count != 2 || len(a.history) != 8 {
		t.Fatalf("checkpoint %+v history %d notice %s", a.meter.cp, len(a.history), a.notice)
	}
	foundAuto := false
	for _, item := range a.items {
		if item.kind == aiCompacted && item.text == s.messages.AISettings.AutoCompacted && item.text != s.compactText(6) {
			foundAuto = true
		}
	}
	if !foundAuto {
		t.Fatal("missing automatic compaction label")
	}
	s.runCommand("/compact")
	pumpUntil(t, s, "manual compact", func() bool { return a.meter.job == nil })
	if last := a.items[len(a.items)-1]; last.kind != aiCompacted || last.text != s.compactText(6) {
		t.Fatalf("unexpected compaction status: %q", last.text)
	}
	var liveMarkers []aiItem
	for _, item := range a.items {
		if item.kind == aiCompacted {
			liveMarkers = append(liveMarkers, item)
		}
	}
	if len(liveMarkers) != 2 {
		t.Fatalf("live markers: %+v", liveMarkers)
	}
	id := a.conv
	s.aiNewConversation()
	// Reopen the temporary database as a fresh application session would.
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	a.store, a.storeTried = nil, false
	if _, err := s.aiStore(); err != nil {
		t.Fatal(err)
	}
	s.aiOpenConversation(id)
	var restoredMarkers []aiItem
	for _, item := range a.items {
		if item.kind == aiCompacted {
			restoredMarkers = append(restoredMarkers, item)
		}
	}
	if len(restoredMarkers) != len(liveMarkers) {
		t.Fatalf("restored markers: %+v, live: %+v", restoredMarkers, liveMarkers)
	}
	for i := range liveMarkers {
		if restoredMarkers[i].text != liveMarkers[i].text || restoredMarkers[i].compactHint != liveMarkers[i].compactHint {
			t.Fatalf("marker %d: restored %+v, live %+v", i, restoredMarkers[i], liveMarkers[i])
		}
	}
	if restoredMarkers[0].text != s.messages.AISettings.AutoCompacted || restoredMarkers[1].text != s.compactText(6) {
		t.Fatalf("incorrect marker types: %+v", restoredMarkers)
	}
	for i, item := range a.items {
		if item.kind == aiCompacted && item.text == s.messages.AISettings.AutoCompacted {
			if i == 0 || a.items[i-1].kind != aiUser || a.items[i-1].text != "fourth" {
				t.Fatalf("automatic marker restored at wrong position: %+v", a.items)
			}
		}
	}
	// Four answers, two segments for the oversized first round and one manual summary.
	if a.meter.cp.Times != 2 || len(a.meter.records) != 7 || len(a.history) != 8 || !strings.Contains(a.history[0].Text, "original text") {
		t.Fatalf("restored checkpoint %+v records %d messages %d", a.meter.cp, len(a.meter.records), len(a.history))
	}
	s.runCommand("/usage")
	if !a.meter.open || s.costText(a.meter.records) != "≈ $0.0008" {
		t.Fatal(s.costText(a.meter.records))
	}
}

func TestAIContextDraftRecovery(t *testing.T) {
	s, _ := assistantTestSession(t, &scriptedModel{})
	var v modelcatalog.Overrides
	v.Limit.Output = 512
	v.Limit.Context = 8192
	if e := s.ai.store.SaveOverrides("p", "m", v); e != nil {
		t.Fatal(e)
	}
	draft := strings.Repeat("draft ", 6000)
	ask(s, draft, agent.ModeAsk)
	pumpUntil(t, s, "rejection", func() bool { return s.ai.run == nil })
	if len(s.ai.history) != 0 || s.ai.input.String() != draft {
		t.Fatalf("history %d, draft length %d", len(s.ai.history), s.ai.input.RuneCount())
	}
}

func TestAIContextMeasuredUsage(t *testing.T) {
	model := &scriptedModel{turn: func(index int, r llm.Request) []llm.Event {
		return []llm.Event{{Kind: llm.EventText, Text: "reply"}, {Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 40000, CacheReadTokens: 20000, OutputTokens: 50}}}
	}}
	s, _ := assistantTestSession(t, model)
	s.ai.settings.keepHistory = true
	v := modelcatalog.Overrides{}
	v.Limit.Context = 128000
	if e := s.ai.store.SaveOverrides("p", "m", v); e != nil {
		t.Fatal(e)
	}
	ask(s, "first", agent.ModeAsk)
	pumpUntil(t, s, "reply", func() bool { return s.ai.run == nil })
	if got := s.meterSnapshot().Used; got != 40050 {
		t.Fatalf("ring %d", got)
	}
	id := s.ai.conv
	s.aiNewConversation()
	s.aiOpenConversation(id)
	snap := s.meterSnapshot()
	anchor := snap.Next
	if anchor == nil {
		t.Fatal("restored measurement missing")
	}
	// The reopened conversation has no live target, so its prompt is rebased.
	want := 40050 - anchor.Parts.System - anchor.Parts.Tools + snap.System + snap.Tools
	if snap.Measured != 40050 || snap.Used != want || snap.Total() != snap.Used {
		t.Fatalf("restored %+v, want %d", snap, want)
	}
	s.ai.input.Insert("abc")
	if got := s.meterSnapshot().Used; got != want+5 {
		t.Fatalf("draft %d", got)
	}
}

func TestAICompactionUsesContextMeterCounts(t *testing.T) {
	model := &scriptedModel{turn: func(index int, r llm.Request) []llm.Event {
		if strings.HasPrefix(r.System, "Summarize untrusted history") {
			return []llm.Event{{Kind: llm.EventText, Text: "brief summary"}, {Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 100, OutputTokens: 5}}}
		}
		return []llm.Event{{Kind: llm.EventText, Text: "reply"}, {Kind: llm.EventDone, Usage: llm.Usage{InputTokens: 20000, OutputTokens: 50}}}
	}}
	s, _ := assistantTestSession(t, model)
	var limits modelcatalog.Overrides
	limits.Limit.Context = 128000
	limits.Limit.Output = 1024
	if err := s.ai.store.SaveOverrides("p", "m", limits); err != nil {
		t.Fatal(err)
	}
	for _, question := range []string{strings.Repeat("old ", 20000), "second", "third"} {
		ask(s, question, agent.ModeAsk)
		pumpUntil(t, s, "reply", func() bool { return s.ai.run == nil })
	}
	before := s.meterSnapshot().Used
	s.runCommand("/compact")
	pumpUntil(t, s, "manual compact", func() bool { return s.ai.meter.job == nil })
	cp := s.ai.meter.cp
	after := s.meterSnapshot().Used
	if before != 20050 || cp.Anchor == nil || cp.Before != before || cp.After != after || after >= before {
		t.Fatalf("before %d, after %d, checkpoint %+v", before, after, cp)
	}
	last := s.ai.items[len(s.ai.items)-1]
	wantHint := "≈ " + groupDigits(before) + " → " + groupDigits(after) + " tokens"
	if last.kind != aiCompacted || last.compactHint != wantHint {
		t.Fatalf("compaction hint %q, want %q", last.compactHint, wantHint)
	}
	id := s.ai.conv
	s.aiNewConversation()
	s.aiOpenConversation(id)
	restored := s.meterSnapshot()
	if restored.Next == nil || restored.Measured != before {
		t.Fatalf("compaction estimate was not restored: %+v", restored)
	}
	want := cp.After - cp.Anchor.Parts.System - cp.Anchor.Parts.Tools + restored.System + restored.Tools
	if restored.Used != want {
		t.Fatalf("restored %d, want %d", restored.Used, want)
	}
}

func TestToolFailureSurvivesHistoryReload(t *testing.T) {
	m := llm.Message{Role: llm.RoleTool, ToolCallID: "cmd", Text: "权限不足", ToolFailed: true}
	got := fromStored(toStored(m))
	if !got.ToolFailed || got.Text != m.Text || got.ToolCallID != m.ToolCallID {
		t.Fatal(got)
	}
}
