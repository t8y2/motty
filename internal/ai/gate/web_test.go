package gate

import (
	"context"
	"errors"
	"testing"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

type webTestBackend struct {
	fakeBackend
	calls int
	err   error
}

func (b *webTestBackend) WebSearch(context.Context, tools.WebSearchArgs) (string, error) {
	b.calls++
	return "search result", b.err
}

func (b *webTestBackend) WebFetch(context.Context, tools.WebFetchArgs) (string, error) {
	b.calls++
	return "page result", b.err
}

func TestWebToolsRequireInAppCapabilityAndApproval(t *testing.T) {
	b := &webTestBackend{}
	asked := 0
	approve := false
	g := Gate{Backend: b, Policy: risk.Policy{Enabled: true, AutoUpTo: risk.High}, Approver: func(_ context.Context, request Request) (bool, string, error) {
		asked++
		if request.Tool != tools.NameWebSearch && request.Tool != tools.NameWebFetch || request.Kind != tools.Read || request.Session != "" || request.Summary == "" {
			t.Fatalf("wrong approval: %+v", request)
		}
		return approve, "", nil
	}}
	for _, call := range []struct{ name, raw string }{{tools.NameWebSearch, `{"query":"Linux DNS"}`}, {tools.NameWebFetch, `{"url":"https://example.com"}`}} {
		r := g.Run(context.Background(), call.name, []byte(call.raw))
		if !r.IsError || asked != 0 || b.calls != 0 {
			t.Fatalf("external caller reached web: %+v", r)
		}
	}
	g.WebEnabled = true
	for _, call := range []struct{ name, raw string }{{tools.NameWebSearch, `{"query":"Linux DNS"}`}, {tools.NameWebFetch, `{"url":"https://example.com"}`}} {
		r := g.Run(context.Background(), call.name, []byte(call.raw))
		if !r.Denied || b.calls != 0 {
			t.Fatalf("decline reached web: %+v", r)
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d times", asked)
	}
	approve = true
	for _, call := range []struct{ name, raw string }{{tools.NameWebSearch, `{"query":"Linux DNS"}`}, {tools.NameWebFetch, `{"url":"https://example.com"}`}} {
		r := g.Run(context.Background(), call.name, []byte(call.raw))
		if r.IsError || r.Text == "" {
			t.Fatalf("approved tool failed: %+v", r)
		}
	}
	if asked != 4 || b.calls != 2 {
		t.Fatalf("asked %d, called %d", asked, b.calls)
	}
	if r := g.Run(context.Background(), tools.NameWebFetch, []byte(`{"url":"http://example.com"}`)); !r.IsError || asked != 4 || b.calls != 2 {
		t.Fatalf("invalid call reached approval/backend: %+v", r)
	}
	b.err = errors.New("network failed")
	if r := g.Run(context.Background(), tools.NameWebFetch, []byte(`{"url":"https://example.com"}`)); !r.IsError || r.Text != "network failed" {
		t.Fatalf("lost network failure: %+v", r)
	}
}

func TestWebApprovalCoversTheRestOfTheRequest(t *testing.T) {
	backend := &webTestBackend{}
	asked := 0
	approve := false
	g := Gate{
		Backend: backend, WebEnabled: true, Consent: NewConsent(),
		Policy: risk.Policy{Enabled: true, AutoUpTo: risk.High},
		Approver: func(_ context.Context, request Request) (bool, string, error) {
			asked++
			if request.Tool != tools.NameWebSearch && request.Tool != tools.NameWebFetch {
				t.Fatalf("unexpected approval: %+v", request)
			}
			return approve, "", nil
		},
	}
	ctx := context.Background()
	// A declined call records no consent, so the next web call asks again.
	if r := g.Run(ctx, tools.NameWebSearch, []byte(`{"query":"one"}`)); !r.Denied || asked != 1 || backend.calls != 0 {
		t.Fatalf("first declined web call: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
	if r := g.Run(ctx, tools.NameWebFetch, []byte(`{"url":"https://example.com/one"}`)); !r.Denied || asked != 2 || backend.calls != 0 {
		t.Fatalf("second declined web call: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
	approve = true
	if r := g.Run(ctx, tools.NameWebSearch, []byte(`{"query":"two"}`)); r.IsError || asked != 3 || backend.calls != 1 {
		t.Fatalf("approved web call: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
	// Later web work in the same request runs without another question,
	// including different tools and arguments.
	if r := g.Run(ctx, tools.NameWebFetch, []byte(`{"url":"https://example.com/two"}`)); r.IsError || asked != 3 || backend.calls != 2 {
		t.Fatalf("later fetch asked again: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
	if r := g.Run(ctx, tools.NameWebSearch, []byte(`{"query":"three"}`)); r.IsError || asked != 3 || backend.calls != 3 {
		t.Fatalf("later search asked again: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
	// A new request starts with fresh consent and asks again.
	g.Consent = NewConsent()
	approve = false
	if r := g.Run(ctx, tools.NameWebFetch, []byte(`{"url":"https://example.com/three"}`)); !r.Denied || asked != 4 || backend.calls != 3 {
		t.Fatalf("new request reused consent: %+v, asked %d, calls %d", r, asked, backend.calls)
	}
}
