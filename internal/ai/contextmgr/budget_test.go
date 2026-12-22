package contextmgr

import (
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"strings"
	"testing"
)

func TestContextBudget(t *testing.T) {
	for _, c := range [][4]int{{128000, 0, 8192, 115968}, {400000, 272000, 8192, 267904}, {8192, 0, 1024, 6922}, {0, 0, 0, 0}} {
		n, e := Budget(c[0], c[1], c[2])
		if e != nil || n != c[3] {
			t.Fatal(c, n, e)
		}
	}
	if _, e := Budget(8192, 0, 8192); e == nil {
		t.Fatal("reserve exceeds window")
	}
	if Estimate(llm.Request{System: "中文", Messages: []llm.Message{{Role: llm.RoleTool, Text: "output"}}}).Results == 0 {
		t.Fatal("missing output")
	}
}

func TestProjectedToolBudget(t *testing.T) {
	req := llm.Request{Messages: []llm.Message{{Role: llm.RoleTool, Text: strings.Repeat("x", 60000)}}}
	view, s, e := Project(req, modelcatalog.Limits{Context: 64000}, true, false)
	if e != nil || s.Results > 4100 || len(view.Messages[0].Text) >= 60000 || len(req.Messages[0].Text) != 60000 {
		t.Fatal(e, s)
	}
}

func TestUnknownWindowPreservesToolResults(t *testing.T) {
	text := strings.Repeat("x", 60000)
	req := llm.Request{Messages: []llm.Message{{Role: llm.RoleTool, Text: text}}}
	view, _, err := Project(req, modelcatalog.Limits{}, true, false)
	if err != nil || view.Messages[0].Text != text {
		t.Fatalf("unknown window changed tool output: length %d, error %v", len(view.Messages[0].Text), err)
	}
}

func TestModelOutputCeiling(t *testing.T) {
	l := modelcatalog.Limits{Context: 8192, Output: 8192}
	for _, maximum := range []int{0, 1024, 8192} {
		s, err := Measure(llm.Request{MaxTokens: maximum, Messages: []llm.Message{{Role: llm.RoleUser, Text: "hello"}}}, l)
		if err != nil || s.Budget <= s.Used {
			t.Fatal(s, err)
		}
		want := maximum
		if maximum == 8192 {
			want = 8192 - s.Used - 246
		}
		if got := s.OutputLimit(maximum); got != want {
			t.Fatal(got, want)
		}
	}
}
