package contextmgr

import (
	"encoding/json"
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
)

func TestAnchorPrefixValidation(t *testing.T) {
	l := modelcatalog.Limits{Context: 128000}
	r := llm.Request{Model: "m", System: "system", Tools: []llm.ToolSpec{{Name: "read"}}, Messages: []llm.Message{{Role: llm.RoleUser, Text: "private text", Images: []llm.Image{{Data: []byte{1}}}}}}
	reply := llm.Message{Role: llm.RoleAssistant, Text: "done"}
	snap, _ := Measure(r, l)
	a := NewAnchor("p", r, reply, llm.Usage{InputTokens: 10000, OutputTokens: 20}, snap)
	raw, e := json.Marshal(a)
	if e != nil || strings.Contains(string(raw), "private text") {
		t.Fatal("raw history in ledger")
	}
	var restored Anchor
	if e = json.Unmarshal(raw, &restored); e != nil {
		t.Fatal(e)
	}
	r.Messages = append(r.Messages, reply, llm.Message{Role: llm.RoleUser, Text: "abc"})
	p := Projection{Provider: "p", Anchor: &restored}
	_, s, _ := p.Project(r, l, false, false)
	if s.Measured != 10020 || s.Used != 10025 {
		t.Fatal(s)
	}
	for _, name := range []string{"model", "provider", "system", "tools", "text", "image", "reply", "thinking", "window"} {
		t.Run(name, func(t *testing.T) {
			q := r
			q.Messages = append([]llm.Message(nil), r.Messages...)
			v := p
			limits := l
			switch name {
			case "provider":
				v.Provider = "another"
			case "model":
				q.Model = "new"
			case "system":
				q.System += "!"
			case "tools":
				q.Tools = nil
			case "text":
				q.Messages[0].Text = "changed"
			case "image":
				q.Messages[0].Images = nil
			case "reply":
				q.Messages[1].Text = "different"
			case "thinking":
				q.Messages[1].Thinking = []llm.ThinkingBlock{{Text: "more"}}
			case "window":
				limits.Context = 8192
			}
			_, s, _ := v.Project(q, limits, false, false)
			if s.Measured != 0 || s.Used != Estimate(q).Total() {
				t.Fatal(s)
			}
		})
	}
}
func TestAnchorDiscardedWhenPruningChangesPrefix(t *testing.T) {
	l := modelcatalog.Limits{Context: 128000}
	r := llm.Request{Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Text: "start"}, {Role: llm.RoleTool, Text: strings.Repeat("x", 6000)}}}
	reply := llm.Message{Role: llm.RoleAssistant, Text: "ok"}
	snap, _ := Measure(r, l)
	p := Projection{Anchor: NewAnchor("", r, reply, llm.Usage{InputTokens: 100000, OutputTokens: 50}, snap)}
	r.Messages = append(r.Messages, reply, llm.Message{Role: llm.RoleUser, Text: "two"}, llm.Message{Role: llm.RoleUser, Text: "three"})
	view, s, _ := p.Project(r, l, true, false)
	if s.Measured != 0 || s.Used != Estimate(view).Total() || len(view.Messages[1].Text) >= 6000 {
		t.Fatal(s)
	}
}

func TestAnchorPartialUsage(t *testing.T) {
	r := llm.Request{Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Text: "hello"}}}
	l := modelcatalog.Limits{Context: 128000}
	reply := llm.Message{Role: llm.RoleAssistant, Text: "reply"}
	s, _ := Measure(r, l)
	for _, u := range []llm.Usage{{}, {OutputTokens: 50}, {InputTokens: 50, CacheReadTokens: 51}} {
		if a := NewAnchor("", r, reply, u, s); a != nil {
			t.Fatal("unusable count became an anchor")
		}
	}
	a := NewAnchor("", r, reply, llm.Usage{InputTokens: 2000}, s)
	r.Messages = append(r.Messages, reply)
	_, got, _ := (Projection{Anchor: a}).Project(r, l, false, false)
	if got.Measured != 2000 || got.Used != 2000+MessageTokens(reply) {
		t.Fatalf("measured %d, used %d", got.Measured, got.Used)
	}
}

func TestMeasuredBreakdownIncludesPromptAndToolsOnce(t *testing.T) {
	r := llm.Request{Model: "m", System: strings.Repeat("s", 300), Tools: []llm.ToolSpec{{Name: "read", Description: strings.Repeat("t", 600)}}, Messages: []llm.Message{{Role: llm.RoleUser, Text: strings.Repeat("x", 1800)}, {Role: llm.RoleTool, Text: strings.Repeat("y", 300)}}}
	l := modelcatalog.Limits{Context: 128000}
	s, _ := Measure(r, l)
	reply := llm.Message{Role: llm.RoleAssistant, Text: "done"}
	a := NewAnchor("p", r, reply, llm.Usage{InputTokens: 500, OutputTokens: 40}, s)
	r.Messages = append(r.Messages, reply, llm.Message{Role: llm.RoleUser, Text: "next"})
	_, got, err := (Projection{Provider: "p", Anchor: a}).Project(r, l, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.System <= 0 || got.Tools <= 0 || got.Results <= 0 || got.Total() != got.Used || got.Used != 540+MessageTokens(r.Messages[len(r.Messages)-1]) {
		t.Fatalf("inconsistent measured breakdown: %+v total=%d", got, got.Total())
	}
	// Older saved anchors contain independently estimated parts.
	a.Parts = s.Breakdown
	a.Parts.Messages += MessageTokens(reply)
	_, got, _ = (Projection{Provider: "p", Anchor: a}).Project(r, l, false, false)
	if got.Total() != got.Used {
		t.Fatalf("legacy anchor: %+v total=%d", got, got.Total())
	}
}

func TestComposerRebasesChangedHeader(t *testing.T) {
	l := modelcatalog.Limits{Context: 128000}
	r := llm.Request{Model: "m", System: "old system", Tools: []llm.ToolSpec{{Name: "read"}}, Messages: []llm.Message{{Role: llm.RoleUser, Text: "hello"}}}
	s, _ := Measure(r, l)
	reply := llm.Message{Role: llm.RoleAssistant, Text: "reply"}
	a := NewAnchor("p", r, reply, llm.Usage{InputTokens: 1000, OutputTokens: 20}, s)
	r.Messages = append(r.Messages, reply)
	r.System = "a different system prompt"
	r.Tools = nil
	_, strict, _ := (Projection{Provider: "p", Anchor: a}).Project(r, l, false, false)
	if strict.Measured != 0 {
		t.Fatal("changed header must invalidate a dispatched request's anchor")
	}
	_, preview, _ := (Projection{Provider: "p", Anchor: a, RebaseHeader: true}).Project(r, l, false, false)
	current := Estimate(llm.Request{System: r.System, Tools: r.Tools})
	want := 1020 - a.Parts.System - a.Parts.Tools + current.System + current.Tools
	if preview.Measured != 1020 || preview.Used != want || preview.Total() != want || preview.Tools != 0 {
		t.Fatalf("preview %+v, want %d", preview, want)
	}
}

func TestCompactionRebasesMeasuredContext(t *testing.T) {
	l := modelcatalog.Limits{Context: 128000}
	r := llm.Request{Model: "m", System: strings.Repeat("s", 300), Tools: []llm.ToolSpec{{Name: "read"}}, Messages: []llm.Message{
		{Role: llm.RoleUser, Text: strings.Repeat("old ", 5000)},
		{Role: llm.RoleAssistant, Text: "answer"},
		{Role: llm.RoleUser, Text: "recent"},
	}}
	initial, _ := Measure(r, l)
	reply := llm.Message{Role: llm.RoleAssistant, Text: "done"}
	anchor := NewAnchor("p", r, reply, llm.Usage{InputTokens: 20000, OutputTokens: 50}, initial)
	r.Messages = append(r.Messages, reply)
	p := Projection{Provider: "p", Anchor: anchor}
	beforeReq, before, _ := p.Project(r, l, false, false)
	afterReq := r
	afterReq.Messages = []llm.Message{{Role: llm.RoleUser, Text: "summary"}, r.Messages[2], reply}
	after, _ := Measure(afterReq, l)
	rebased := RebaseAfterCompaction(anchor, beforeReq, afterReq, before, after)
	if rebased == nil || rebased.Total() >= before.Used || rebased.Total() == after.Used {
		t.Fatalf("before %+v, after %+v, anchor %+v", before, after, rebased)
	}
	raw, err := json.Marshal(Checkpoint{Count: 2, Summary: "summary", Anchor: rebased})
	if err != nil {
		t.Fatal(err)
	}
	var saved Checkpoint
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	_, got, _ := (Projection{Provider: "p", Anchor: saved.Anchor}).Project(afterReq, l, false, false)
	if got.Measured != before.Measured || got.Used != rebased.Total() || got.Total() != got.Used {
		t.Fatalf("restored %+v, want %d", got, rebased.Total())
	}
}
