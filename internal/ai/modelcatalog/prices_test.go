package modelcatalog

import (
	"encoding/json"
	"testing"
)

func TestModelPricesPreferAuthorRegardlessOfConnection(t *testing.T) {
	var c Catalog
	if err := json.Unmarshal([]byte(`{
		"deepseek":{"models":{"deepseek-flash":{"canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0.15,"output":0.6,"cache_read":0.003}}}},
		"alibaba-token-plan-cn":{"models":{"deepseek-v4.1-flash-1017":{"canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0,"output":0}}}},
		"gateway":{"models":{"deepseek-v4.1-flash-1017":{"canonical_model_id":"deepseek/deepseek-v4.1-flash-1017","cost":{"input":0.3,"output":1.2}}}}
	}`), &c); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"alibaba-token-plan-cn", "gateway", "unknown"} {
		m := Resolve(c, provider, "deepseek-v4.1-flash-1017", Overrides{})
		if !m.Cost.FromCatalog || m.Cost.Input == nil || *m.Cost.Input != "0.15" || m.Cost.Output == nil || *m.Cost.Output != "0.6" {
			t.Fatalf("%s: unexpected price %+v", provider, m.Cost)
		}
	}
}

func TestModelPricesUseCommonNonzeroRateWithoutAuthor(t *testing.T) {
	var c Catalog
	if err := json.Unmarshal([]byte(`{
		"a":{"models":{"m":{"canonical_model_id":"lab/m","cost":{"input":0.3,"output":1.2,"cache_read":0.006}}}},
		"b":{"models":{"m":{"canonical_model_id":"lab/m","cost":{"input":0.3,"output":1.2,"cache_read":0.006}}}},
		"c":{"models":{"m":{"canonical_model_id":"lab/m","cost":{"input":0.15,"output":0.6}}}},
		"free":{"models":{"m":{"canonical_model_id":"lab/m","cost":{"input":0,"output":0}}}}
	}`), &c); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"m", "lab/m"} {
		p, ok := c.ModelPrices(name)
		if !ok || p.Input == nil || *p.Input != "0.3" || p.Output == nil || *p.Output != "1.2" {
			t.Fatalf("%s: %+v, %v", name, p, ok)
		}
	}
}

func TestModelPricesDoNotPreferZeroAuthorOverPaidMatches(t *testing.T) {
	var c Catalog
	if err := json.Unmarshal([]byte(`{"lab":{"models":{"official":{"canonical_model_id":"lab/m","cost":{"input":0,"output":0}}}},"gateway":{"models":{"m":{"canonical_model_id":"lab/m","cost":{"input":0.3,"output":1.2}}}}}`), &c); err != nil {
		t.Fatal(err)
	}
	p, ok := c.ModelPrices("m")
	if !ok || p.Input == nil || *p.Input != "0.3" {
		t.Fatalf("price: %+v, %v", p, ok)
	}
}

func TestModelPricesHandleFreeAmbiguousAndManualPrices(t *testing.T) {
	var c Catalog
	if err := json.Unmarshal([]byte(`{
		"a":{"models":{"free":{"cost":{"input":0,"output":0}},"alias":{"canonical_model_id":"one/m","cost":{"input":1,"output":2}}}},
		"b":{"models":{"alias":{"canonical_model_id":"two/m","cost":{"input":3,"output":4}}}}
	}`), &c); err != nil {
		t.Fatal(err)
	}
	if p, ok := c.ModelPrices("free"); !ok || p.Input == nil || *p.Input != "0" {
		t.Fatalf("free price: %+v, %v", p, ok)
	}
	for _, name := range []string{"alias", "missing"} {
		if p, ok := c.ModelPrices(name); ok {
			t.Fatalf("%s resolved ambiguously: %+v", name, p)
		}
	}
	manual := json.Number("7")
	m := Resolve(c, "a", "free", Overrides{Model: Model{Cost: Prices{Input: &manual}}, Mapping: "b/alias"})
	if !m.Cost.Manual || m.Cost.Input == nil || *m.Cost.Input != "7" || m.Cost.Output == nil || *m.Cost.Output != "0" {
		t.Fatalf("manual price not preserved: %+v", m.Cost)
	}
}
