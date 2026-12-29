package store

import (
	"errors"
	"testing"
)

func TestProviderCustomHeaderRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	want := Provider{ID: "p1", Name: "Relay", Kind: KindOpenAI, BaseURL: "https://relay.example.com/v1", HeaderName: "X-Custom-Header", HeaderValue: "routing-abc", HasKey: true, Enabled: true}
	if err := s.SaveProvider(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	byID, err := s.Providers()
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	got := byID[0]
	if got.HeaderName != want.HeaderName || got.HeaderValue != want.HeaderValue {
		t.Fatalf("header = %q/%q, want %q/%q", got.HeaderName, got.HeaderValue, want.HeaderName, want.HeaderValue)
	}
	// A value without a name is dropped on save.
	got.HeaderName, got.HeaderValue = "", "orphan"
	if err := s.SaveProvider(got); err != nil {
		t.Fatalf("resave: %v", err)
	}
	again, _ := s.Providers()
	if again[0].HeaderName != "" || again[0].HeaderValue != "" {
		t.Fatalf("orphan value kept: %q/%q", again[0].HeaderName, again[0].HeaderValue)
	}
}

func TestProviderCustomHeaderRejectsBadName(t *testing.T) {
	s, _ := openTemp(t)
	for _, name := range []string{"X Bad", "X:Bad", "X\tBad", "Xé"} {
		p := Provider{ID: "p1", Name: "Bad", Kind: KindOpenAI, BaseURL: "https://x.example.com", HeaderName: name, HeaderValue: "v"}
		if err := s.SaveProvider(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("header %q: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestProviderCustomHeaderRejectedForCLIKind(t *testing.T) {
	s, _ := openTemp(t)
	p := Provider{ID: "cli1", Name: "CLI", Kind: KindCodexCLI, HeaderName: "X-Custom-Header", HeaderValue: "v"}
	if err := s.SaveProvider(p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CLI provider with header: err = %v, want ErrInvalid", err)
	}
}
