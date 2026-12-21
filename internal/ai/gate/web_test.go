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
