package tools

import "testing"

func specNamed(specs []Spec, name string) bool {
	for _, spec := range specs {
		if spec.Name == name {
			return true
		}
	}
	return false
}

// The host catalog tools belong only to the window-free server that asks for
// them, and only under full access; every other catalog must not carry them.
func TestHostCatalogToolsAreOfferedOnlyWhenAsked(t *testing.T) {
	if specNamed(Headless(HeadlessOptions{}), NameHostEdit) || specNamed(Headless(HeadlessOptions{Commands: true, Notes: true}), NameHostQuery) {
		t.Fatal("host catalog tools offered without Hosts")
	}
	offered := Headless(HeadlessOptions{Hosts: true})
	for _, name := range []string{NameHostQuery, NameHostEdit} {
		if !specNamed(offered, name) {
			t.Fatalf("%s missing from a full-access headless catalog", name)
		}
		spec, ok := Lookup(name)
		if !ok || spec.Name != name {
			t.Fatalf("%s not found by Lookup", name)
		}
	}
	if specNamed(All(), NameHostEdit) || specNamed(Targeted(), NameHostEdit) {
		t.Fatal("host catalog tools leaked into an in-app catalog")
	}
}

func TestDecodeHostEditRejectsMisplacedFields(t *testing.T) {
	if _, err := DecodeHostEdit([]byte(`{"action":"delete","host_id":"x","label":"y"}`)); err == nil {
		t.Fatal("delete accepted a label")
	}
	if _, err := DecodeHostEdit([]byte(`{"action":"group_delete","name":"g","host_id":"x"}`)); err == nil {
		t.Fatal("group_delete accepted host_id")
	}
	if _, err := DecodeHostEdit([]byte(`{"action":"create","label":"a"}`)); err == nil {
		t.Fatal("create accepted no address")
	}
	if _, err := DecodeHostEdit([]byte(`{"action":"create","label":"a","address":"b","protocol":"gopher"}`)); err == nil {
		t.Fatal("create accepted an unknown protocol")
	}
	if _, err := DecodeHostQuery([]byte(`{"action":"read"}`)); err == nil {
		t.Fatal("read accepted no id")
	}
}
