package workbench

import (
	"encoding/json"
	"testing"

	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/store"
)

func TestModelLimits(t *testing.T) {
	var s State
	if err := json.Unmarshal([]byte(`{"p":{"models":{"m":{"limit":{"context":128000,"output":16384}}}}}`), &s.ai.catalog.data); err != nil {
		t.Fatal(err)
	}
	var old modelcatalog.Overrides
	if err := json.Unmarshal([]byte(`{"MaxTokens":512}`), &old); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{store.KindOpenAI, store.KindAnthropic} {
		p := store.Provider{ID: "p", Kind: kind}
		for _, c := range []struct {
			model          string
			override, want int
			bad            bool
		}{
			{"m", 0, 16384, false}, {"m", 8192, 8192, false}, {"unknown", 0, 0, false}, {"m", 130000, 0, true},
		} {
			v := old
			v.Limit.Output = c.override
			got, err := s.effectiveLimits(p, c.model, v)
			if (err != nil) != c.bad || !c.bad && got.Limit.Output != c.want {
				t.Errorf("%s %+v got %d %v", kind, c, got.Limit.Output, err)
			}
		}
	}
}

func TestModelLimitsForm(t *testing.T) {
	f := aiLimitsForm{mapping: "p/m"}
	fields := [7]string{"8192", "7168", "1024", "0", "2", "0.1", "0.25"}
	for i, x := range fields {
		f.values[i].Insert(x)
	}
	v, ok := f.parse()
	if !ok || v.Limit.Output != 1024 || v.Mapping != "p/m" || v.Cost.Input == nil || *v.Cost.Input != "0" || v.Cost.Write == nil || *v.Cost.Write != "0.25" || valuesOf(v) != fields {
		t.Fatal(v)
	}
}

func TestModelLimitsCatalogHints(t *testing.T) {
	var c modelcatalog.Catalog
	if e := json.Unmarshal([]byte(`{"openai":{"models":{"gpt-5":{"limit":{"context":400000,"input":272000,"output":128000},"cost":{"input":1.25,"output":10,"cache_read":0}}}}}`), &c); e != nil {
		t.Fatal(e)
	}
	var f aiLimitsForm
	got := f.catalogHints(c, store.Provider{BaseURL: "https://api.openai.com/v1"}, "gpt-5")
	if got != [7]string{"400000", "272000", "128000", "1.25", "10", "0", ""} {
		t.Fatal(got)
	}
	f.mapping = "openai/gpt-5"
	f.values[2].Insert("2048")
	if hints := f.catalogHints(c, store.Provider{ID: "custom"}, "alias"); hints[0] != "400000" || hints[2] != "128000" {
		t.Fatal(hints)
	}
	v, ok := f.parse()
	if !ok || v.Mapping != "openai/gpt-5" || v.Limit.Output != 2048 || v.Limit.Context != 0 || v.Cost.Input != nil {
		t.Fatal(v)
	}
}
