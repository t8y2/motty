package tools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestWebCatalogAndDecoders(t *testing.T) {
	for _, spec := range webSpecs {
		found, ok := Lookup(spec.Name)
		if !ok || found.Name != spec.Name || !slices.ContainsFunc(InApp(), func(s Spec) bool { return s.Name == spec.Name }) ||
			slices.ContainsFunc(All(), func(s Spec) bool { return s.Name == spec.Name }) ||
			slices.ContainsFunc(Headless(HeadlessOptions{Commands: true, WriteFiles: true, LocalFiles: true}), func(s Spec) bool { return s.Name == spec.Name }) {
			t.Fatalf("wrong catalog for %s", spec.Name)
		}
		var schema struct {
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(spec.Schema, &schema); err != nil || len(schema.Required) != 1 {
			t.Fatalf("%s: invalid schema: %+v %v", spec.Name, schema, err)
		}
	}
	for _, raw := range []string{`{}`, `{"query":" "}`, `{"query":"ok","limit":0}`, `{"query":"ok","limit":11}`, `{"query":"ok","limit":null}`, `{"query":"x","url":"https://example.com"}`} {
		if _, err := DecodeWebSearch([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"url":"http://example.com"}`, `{"url":"https://user:pass@example.com"}`, `{"url":"https://example.com/#fragment"}`, `{"url":"https://example.com\n"}`, `{"url":"https://example.com","query":"x"}`} {
		if _, err := DecodeWebFetch([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if a, err := DecodeWebSearch([]byte(`{"query":"  Linux DNS  "}`)); err != nil || a.Query != "Linux DNS" || a.Limit != 5 {
		t.Fatalf("%+v %v", a, err)
	}
	if a, err := DecodeWebFetch([]byte(`{"url":"https://example.com/docs?q=test"}`)); err != nil || !strings.Contains(a.URL, "q=test") {
		t.Fatalf("%+v %v", a, err)
	}
}
