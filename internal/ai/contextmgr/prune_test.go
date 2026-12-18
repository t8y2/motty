package contextmgr

import (
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPruneTools(t *testing.T) {
	big := strings.Repeat("日志", 10000)
	src := []llm.Message{{Role: llm.RoleUser}, {Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "x"}}}, {Role: llm.RoleTool, ToolCallID: "x", Text: big}, {Role: llm.RoleUser}, {Role: llm.RoleUser}}
	got, n := Prune(src, 100, nil)
	if n != 1 || len(got) != len(src) || src[2].Text != big || got[2].ToolCallID != "x" || !utf8.ValidString(got[2].Text) || Tokens(got[2].Text) > 100 {
		t.Fatal(n)
	}
	if _, n = Prune(got, 100, nil); n != 0 {
		t.Fatal("not idempotent")
	}
	if _, n = Prune(src, 100, map[string]bool{"x": true}); n != 0 {
		t.Fatal("protected")
	}
}

func TestLiveToolsFitAndStayClipped(t *testing.T) {
	r := llm.Request{Model: "m", MaxTokens: 1024, Messages: []llm.Message{{Role: llm.RoleUser, Text: "inspect"}}}
	for _, id := range []string{"a", "b"} {
		r.Messages = append(r.Messages, llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: "logs"}}}, llm.Message{Role: llm.RoleTool, ToolCallID: id, Text: strings.Repeat("x", 18000)})
	}
	l := modelcatalog.Limits{Context: 8192}
	v, s, e := Project(r, l, true, false)
	if e != nil || s.Used >= s.Budget || len(v.Messages) != 5 || len(r.Messages[2].Text) != 18000 {
		t.Fatal(s, e)
	}
	reply := llm.Message{Role: llm.RoleAssistant, Text: "ok"}
	a := NewAnchor("", v, reply, llm.Usage{InputTokens: 2000}, s)
	r.Messages = append(r.Messages, reply)
	next, n, _ := (Projection{Anchor: a}).Project(r, l, true, false)
	if n.Measured == 0 || next.Messages[2].Text != v.Messages[2].Text || next.Messages[4].ToolCallID != "b" {
		t.Fatal(n)
	}
}

func TestPruneUsesToolStatus(t *testing.T) {
	logs := strings.Repeat("日志", 500)
	src := []llm.Message{{Role: llm.RoleTool, Text: "no errors " + logs}, {Role: llm.RoleTool, Text: "访问拒绝 " + logs, ToolFailed: true}, {Role: llm.RoleUser}, {Role: llm.RoleUser}}
	got, n := Prune(src, 128, nil)
	if n != 1 || got[1].Text != src[1].Text || got[0].Text == src[0].Text {
		t.Fatal(n)
	}
}
