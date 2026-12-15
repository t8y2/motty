package tools

import (
	"encoding/json"
	"testing"
)

// The port forward tools belong only to the desktop HTTP server and to the
// window-free server that asks for them with full access; the in-app catalog
// must not carry them.
func TestForwardToolsAreOfferedOnlyWhereAsked(t *testing.T) {
	if specNamed(Headless(HeadlessOptions{}), NameForwardList) || specNamed(Headless(HeadlessOptions{Commands: true, Hosts: true}), NameForwardUpdate) {
		t.Fatal("port forward tools offered without Forwards")
	}
	offered := Headless(HeadlessOptions{Forwards: true})
	for _, name := range []string{NameForwardList, NameForwardUpdate} {
		if !specNamed(offered, name) {
			t.Fatalf("%s missing from a full-access headless catalog", name)
		}
	}
	specs := ForwardSpecs()
	if len(specs) != 2 {
		t.Fatalf("ForwardSpecs returned %d tools", len(specs))
	}
	for _, spec := range specs {
		full, ok := Lookup(spec.Name)
		if !ok || full.Name != spec.Name || full.Kind != spec.Kind {
			t.Fatalf("%s not found by Lookup or has another kind", spec.Name)
		}
		if len(spec.Description) > 400 {
			t.Errorf("%s description length %d exceeds the headless limit", spec.Name, len(spec.Description))
		}
		if !json.Valid(spec.Schema) {
			t.Errorf("%s schema is not JSON", spec.Name)
		}
	}
	if specNamed(All(), NameForwardUpdate) || specNamed(InApp(), NameForwardUpdate) || specNamed(Targeted(), NameForwardList) {
		t.Fatal("port forward tools leaked into an in-app or window catalog")
	}
}

func TestDecodeForwardListAndUpdate(t *testing.T) {
	if _, err := DecodeForwardList([]byte(`{}`)); err != nil {
		t.Fatalf("empty forward_list arguments were refused: %v", err)
	}
	if _, err := DecodeForwardList([]byte(`{"query":"db"}`)); err == nil {
		t.Fatal("forward_list accepted an unknown field")
	}
	for _, raw := range []string{
		`{"forward_id":3,"destination_host":"10.0.0.7"}`,
		`{"forward_id":3,"destination_host":" db.internal ","destination_port":5433}`,
		`{"forward_id":3,"destination_port":3306}`,
	} {
		if _, err := DecodeForwardUpdate([]byte(raw)); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	args, err := DecodeForwardUpdate([]byte(`{"forward_id":3,"destination_host":" db.internal "}`))
	if err != nil || args.DestinationHost == nil || *args.DestinationHost != "db.internal" {
		t.Fatalf("host was not trimmed: %+v, %v", args, err)
	}
	for _, raw := range []string{
		`{}`,
		`{"forward_id":0,"destination_host":"10.0.0.7"}`,
		`{"forward_id":3}`,
		`{"forward_id":3,"destination_host":""}`,
		`{"forward_id":3,"destination_host":"10.0.0.7 8"}`,
		`{"forward_id":3,"destination_host":"db\tinternal"}`,
		`{"forward_id":3,"destination_port":0}`,
		`{"forward_id":3,"destination_port":65536}`,
		`{"forward_id":3,"destination_host":"10.0.0.7","other":1}`,
	} {
		if _, err := DecodeForwardUpdate([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
