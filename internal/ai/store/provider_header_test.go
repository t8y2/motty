package store

import (
	"errors"
	"slices"
	"testing"
)

func TestProviderCustomHeaderRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	want := Provider{ID: "p1", Name: "Relay", Kind: KindOpenAI, BaseURL: "https://relay.example.com/v1", Headers: []ProviderHeader{{Name: "X-Custom-Header", Value: "tenant-1"}, {Name: "X-Route", Value: "b"}}, HasKey: true, Enabled: true}
	if err := s.SaveProvider(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	byID, err := s.Providers()
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	got := byID[0]
	if !slices.Equal(got.Headers, want.Headers) {
		t.Fatalf("headers = %v, want %v", got.Headers, want.Headers)
	}
	// A value without a name is dropped on save.
	got.Headers = []ProviderHeader{{Name: "", Value: "orphan"}, {Name: "X-Keep", Value: "v"}}
	if err := s.SaveProvider(got); err != nil {
		t.Fatalf("resave: %v", err)
	}
	again, _ := s.Providers()
	if want := []ProviderHeader{{Name: "X-Keep", Value: "v"}}; !slices.Equal(again[0].Headers, want) {
		t.Fatalf("headers = %v, want %v", again[0].Headers, want)
	}
}

func TestProviderCustomHeaderRejectsBadName(t *testing.T) {
	s, _ := openTemp(t)
	for _, name := range []string{"X Bad", "X:Bad", "X\tBad", "Xé"} {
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
