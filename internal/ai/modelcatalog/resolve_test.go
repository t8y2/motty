package modelcatalog

import (
	"encoding/json"
	"testing"
)

func TestResolveExactModelIDForCustomProvider(t *testing.T) {
	var catalog Catalog
	if err := json.Unmarshal([]byte(`{"deepseek":{"models":{"deepseek-v4.1-flash-1017":{"limit":{"context":1048576,"input":1048576,"output":393216},"cost":{"input":0.15}}}}}`), &catalog); err != nil {
		t.Fatal(err)
	}

	got := Resolve(catalog, "custom-provider", "deepseek-v4.1-flash-1017", Overrides{})
	if want := (Limits{Context: 1048576, Input: 1048576, Output: 393216}); got.Limit != want {
		t.Fatalf("limits = %+v, want %+v", got.Limit, want)
	}
	if got.Cost.Input == nil || *got.Cost.Input != "0.15" || !got.Cost.FromCatalog {
		t.Fatalf("model price was not resolved: %+v", got.Cost)
	}
}

func TestResolveExactModelIDRequiresUnambiguousLimits(t *testing.T) {
	var catalog Catalog
	if err := json.Unmarshal([]byte(`{"one":{"models":{"shared-model":{"limit":{"context":128000,"output":8192}}}},"two":{"models":{"shared-model":{"limit":{"context":64000,"output":4096}}}}}`), &catalog); err != nil {
		t.Fatal(err)
	}

	got := Resolve(catalog, "custom-provider", "shared-model", Overrides{})
	if got.Limit.Context != 0 || got.Limit.Output != 0 {
		t.Fatalf("ambiguous model ID got limits %+v", got.Limit)
	}
}

func TestResolveExactModelIDKeepsManualOverrides(t *testing.T) {
	var catalog Catalog
	if err := json.Unmarshal([]byte(`{"deepseek":{"models":{"deepseek-v4.1-flash-1017":{"limit":{"context":1048576,"input":1048576,"output":393216}}}}}`), &catalog); err != nil {
		t.Fatal(err)
	}

	got := Resolve(catalog, "custom-provider", "deepseek-v4.1-flash-1017", Overrides{Model: Model{Limit: Limits{Context: 500000, Output: 64000}}})
	if want := (Limits{Context: 500000, Input: 500000, Output: 64000}); got.Limit != want {
		t.Fatalf("limits = %+v, want %+v", got.Limit, want)
	}
}
