package store

import (
	"errors"
	"testing"
)

func TestProviderCustomHeaderRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	// The values are vault-backed and never reach the store: the record keeps
	// the names and the has_header_values flag, whatever the caller passed.
	want := Provider{ID: "p1", Name: "Relay", Kind: KindOpenAI, BaseURL: "https://relay.example.com/v1",
		Headers:         []ProviderHeader{{Name: "X-Custom-Header", Value: "tenant-1"}, {Name: "X-Route", Value: "b"}},
		HasHeaderValues: true, HasKey: true, Enabled: true}
	if err := s.SaveProvider(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	byID, err := s.Providers()
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	got := byID[0]
	if got.ID != want.ID || len(got.Headers) != 2 || got.Headers[0].Name != "X-Custom-Header" || got.Headers[1].Name != "X-Route" {
		t.Fatalf("headers = %v", got.Headers)
	}
	for _, h := range got.Headers {
		if h.Value != "" {
			t.Fatalf("header %q carried a value into the record", h.Name)
		}
	}
	if !got.HasHeaderValues {
		t.Fatalf("has_header_values not stored")
	}

	// Clearing every header clears the flag too.
	got.Headers = nil
	got.HasHeaderValues = false
	if err := s.SaveProvider(got); err != nil {
		t.Fatalf("resave: %v", err)
	}
	again, _ := s.Providers()
	if len(again[0].Headers) != 0 || again[0].HasHeaderValues {
		t.Fatalf("cleared headers kept: %+v flag=%t", again[0].Headers, again[0].HasHeaderValues)
	}
}

func TestProviderCustomHeaderRejectsBadName(t *testing.T) {
	s, _ := openTemp(t)
	for _, name := range []string{"X Bad", "X:Bad", "X/Bad", "X\tBad", "Xé"} {
		p := Provider{ID: "p1", Name: "Bad", Kind: KindOpenAI, BaseURL: "https://x.example.com", Headers: []ProviderHeader{{Name: name, Value: "v"}}}
		if err := s.SaveProvider(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("header %q: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestProviderCustomHeaderRejectedForCLIKind(t *testing.T) {
	s, _ := openTemp(t)
	p := Provider{ID: "cli1", Name: "CLI", Kind: KindCodexCLI, Headers: []ProviderHeader{{Name: "X-Custom-Header", Value: "v"}}}
	if err := s.SaveProvider(p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CLI provider with header: err = %v, want ErrInvalid", err)
	}
}

func TestProviderRejectsAmbiguousOrInvalidHeaderValues(t *testing.T) {
	s, _ := openTemp(t)
	for _, headers := range [][]ProviderHeader{
		{{Name: "X-Gateway"}, {Name: "x-gateway"}},
		{{Name: "X-Gateway", Value: "multiline\r\nvalue"}},
	} {
		p := Provider{ID: "p1", Name: "Gateway", Kind: KindOpenAI, Headers: headers}
		if err := s.SaveProvider(p); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
	}
}
