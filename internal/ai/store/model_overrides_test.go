package store

import (
	"encoding/json"
	"motty/internal/ai/modelcatalog"
	"testing"
)

func TestModelOverrides(t *testing.T) {
	s, _ := openTemp(t)
	if e := s.SaveProvider(Provider{ID: "p", Kind: KindOpenAI, Name: "OpenAI"}); e != nil {
		t.Fatal(e)
	}
	zero := json.Number("0")
	v := modelcatalog.Overrides{Model: modelcatalog.Model{Limit: modelcatalog.Limits{Context: 8192}, Cost: modelcatalog.Prices{Input: &zero}}}
	if e := s.SaveOverrides("p", "m", v); e != nil {
		t.Fatal(e)
	}
	if e := s.SaveModels("p", []Model{{Name: "m"}}); e != nil {
		t.Fatal(e)
	}
	got, e := s.Overrides("p", "m")
	if e != nil || got.Limit.Context != 8192 || got.Cost.Input == nil || *got.Cost.Input != "0" {
		t.Fatal(got, e)
	}
	if e = s.DeleteProvider("p"); e != nil {
		t.Fatal(e)
	}
	if got, e = s.Overrides("p", "m"); e != nil || got.Limit.Context != 0 {
		t.Fatal(got, e)
	}
}
