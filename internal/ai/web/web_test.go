package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"motty/internal/ai/tools"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func client(t *testing.T, handler func(*http.Request) (*http.Response, error)) *Client {
	t.Helper()
	c := New()
	c.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	c.http.Transport = roundTrip(handler)
	return c
}

func response(code int, ct, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{ct}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestWebFetchExtractsPublicPageAndPinsDNS(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	c := client(t, func(r *http.Request) (*http.Response, error) {
		ips, _ := r.Context().Value(pinnedKey{}).([]netip.Addr)
		if len(ips) != 1 || ips[0].String() != "8.8.8.8" || r.URL.Host != "example.com" || r.Method != "GET" {
			t.Fatalf("wrong request %s %+v", r.URL, ips)
		}
		return response(200, "text/html; charset=utf-8", `<html><head><title>DNS guide</title><style>hidden CSS</style></head><body><nav>menu</nav><main><h1>Resolve DNS</h1><p>Use <code>dig</code> to inspect.</p><a href="/manual">Manual</a><div hidden>secret</div><script>bad</script></main></body></html>`), nil
	})
	raw, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/guide"})
	var got fetchResult
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil {
		t.Fatalf("%s %v", raw, err)
	}
	if got.URL != "https://example.com/guide" || got.Title != "DNS guide" || !strings.Contains(got.Text, "Use dig to inspect.") ||
		!strings.Contains(got.Text, "Manual (https://example.com/manual)") || strings.Contains(got.Text, "hidden CSS") ||
		strings.Contains(got.Text, "menu") || strings.Contains(got.Text, "secret") || strings.Contains(got.Text, "bad") || strings.Count(got.Text, "Manual") != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestWebSearchAndRedirects(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte("https://docs.example.com/guide"))
	c := client(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "www.bing.com" {
			if r.URL.Query().Get("q") != "Linux DNS" || r.URL.Query().Get("format") != "rss" {
				t.Fatalf("wrong search %s", r.URL)
			}
			return response(200, "application/rss+xml", `<rss><channel><item><title>Guide</title><link>https://www.bing.com/ck/a?u=a1`+encoded+`</link><description>&lt;b&gt;Useful&lt;/b&gt; guide</description></item></channel></rss>`), nil
		}
		if r.URL.Path == "/redirect" {
			rsp := response(302, "", "")
			rsp.Header.Set("Location", "/final")
			return rsp, nil
		}
		if r.URL.Path == "/cross" {
			rsp := response(302, "", "")
			rsp.Header.Set("Location", "https://other.example.com/final")
			return rsp, nil
		}
		return response(200, "text/plain", "public"), nil
	})
	raw, err := c.Search(context.Background(), tools.WebSearchArgs{Query: "Linux DNS", Limit: 5})
	var got searchResult
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil || len(got.Results) != 1 || got.Results[0].URL != "https://docs.example.com/guide" || got.Results[0].Text != "Useful guide" {
		t.Fatalf("%s %v", raw, err)
	}
	raw, err = c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/redirect"})
	var page fetchResult
	if err != nil || json.Unmarshal([]byte(raw), &page) != nil || page.URL != "https://example.com/final" {
		t.Fatalf("%s %v", raw, err)
	}
	if _, err = c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/cross"}); err == nil || !strings.Contains(err.Error(), "same HTTPS origin") {
		t.Fatalf("cross-origin redirect: %v", err)
	}
}

func TestWebRefusesNonPublicAndFailures(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	calls := 0
	c := client(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return response(403, "text/plain", "forbidden"), nil
	})
	c.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "mixed.example.com":
			return []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}, nil
		case "private.example.com":
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	for _, target := range []string{"https://localhost/", "https://printer.local/", "https://127.0.0.1/", "https://[::1]/", "https://169.254.169.254/", "https://192.168.1.1/", "https://198.18.0.1/", "https://[fc00::1]/", "https://mixed.example.com/", "https://private.example.com/", "https://example.com:8443/", "http://example.com/", "https://user:pass@example.com/"} {
		if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: target}); err == nil {
			t.Fatalf("accepted %s", target)
		}
	}
	if calls != 0 {
		t.Fatalf("private request reached transport %d", calls)
	}
	for _, ip := range []string{"::ffff:192.168.1.1", "100.64.0.1", "192.0.2.1", "198.18.0.1", "2001:db8::1", "2002:7f00:1::", "64:ff9b::7f00:1"} {
		if public(netip.MustParseAddr(ip)) {
			t.Fatalf("accepted %s", ip)
		}
	}
	if !public(netip.MustParseAddr("8.8.8.8")) || !public(netip.MustParseAddr("2606:4700:4700::1111")) {
		t.Fatal("public IP refused")
	}
	if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("HTTP failure: %v", err)
	}
	c.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/"}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("network failure: %v", err)
	}
}

func TestWebFetchAllowsTUNFakeIPOnlyFromDNS(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	calls := 0
	c := client(t, func(r *http.Request) (*http.Response, error) {
		calls++
		ips, _ := r.Context().Value(pinnedKey{}).([]netip.Addr)
		want := map[string]string{"tun.example.com": "198.18.0.7", "tun6.example.com": "fc00::1"}[r.URL.Hostname()]
		if want == "" || len(ips) != 1 || ips[0].String() != want {
			t.Fatalf("wrong pinned addresses %v for %s", ips, r.URL.Hostname())
		}
		return response(200, "text/plain", "via TUN"), nil
	})
	c.lookup = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "tun.example.com":
			return []netip.Addr{netip.MustParseAddr("198.18.0.7")}, nil
		case "tun6.example.com":
			return []netip.Addr{netip.MustParseAddr("fc00::1")}, nil
		case "mixed.example.com":
			return []netip.Addr{netip.MustParseAddr("198.18.0.7"), netip.MustParseAddr("10.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	for _, target := range []string{"https://tun.example.com/", "https://tun6.example.com/"} {
		raw, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: target})
		var got fetchResult
		if err != nil || json.Unmarshal([]byte(raw), &got) != nil || got.Text != "via TUN" {
			t.Fatalf("%s: %s %v", target, raw, err)
		}
	}
	if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://mixed.example.com/"}); err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("mixed fake and private address accepted: %v", err)
	}
	for _, target := range []string{"https://198.18.0.7/", "https://[fc00::1]/"} {
		if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: target}); err == nil || !strings.Contains(err.Error(), "only public internet") {
			t.Fatalf("literal fake IP accepted: %s", target)
		}
	}
	if calls != 2 {
		t.Fatalf("transport called %d times", calls)
	}
}

func TestWebTextLimitAndBinary(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	c := client(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/binary" {
			return response(200, "application/octet-stream", "binary"), nil
		}
		return response(200, "text/plain", strings.Repeat("界", maxText)), nil
	})
	raw, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/text"})
	var got fetchResult
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil || !got.Truncated || len(got.Text) > maxText || !strings.HasPrefix(got.Text, "界") || strings.ContainsRune(got.Text, '\uFFFD') {
		t.Fatalf("limit: %d %v %v", len(got.Text), got.Truncated, err)
	}
	if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/binary"}); err == nil {
		t.Fatal("accepted binary")
	}
}

// Bing sends visitors in mainland China from www.bing.com to cn.bing.com; a
// search follows it there, and reads the result links cn.bing.com wraps.
func TestWebSearchFollowsBingRegionalRedirect(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte("https://docs.example.com/guide"))
	c := client(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "www.bing.com":
			rsp := response(302, "", "")
			rsp.Header.Set("Location", "https://cn.bing.com/search?"+r.URL.RawQuery)
			return rsp, nil
		case "cn.bing.com":
			if r.URL.Query().Get("q") != "Linux DNS" || r.URL.Query().Get("format") != "rss" {
				t.Fatalf("wrong search %s", r.URL)
			}
			return response(200, "text/xml; charset=utf-8", `<rss><channel><item><title>Guide</title><link>https://cn.bing.com/ck/a?u=a1`+encoded+`</link><description>Useful guide</description></item></channel></rss>`), nil
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})
	raw, err := c.Search(context.Background(), tools.WebSearchArgs{Query: "Linux DNS", Limit: 5})
	var got searchResult
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil || len(got.Results) != 1 || got.Results[0].URL != "https://docs.example.com/guide" {
		t.Fatalf("%s %v", raw, err)
	}
}

// Only the search may follow Bing to another host; a fetch still stops at a
// redirect off its own host, and a search still stops at any other host.
func TestWebRedirectAllowanceStaysNarrow(t *testing.T) {
	if !native {
		t.Skip("native web access is not available in a browser")
	}
	c := client(t, func(r *http.Request) (*http.Response, error) {
		rsp := response(302, "", "")
		switch {
		case r.URL.Host == "www.bing.com":
			rsp.Header.Set("Location", "https://evil.example.com/search")
		case r.URL.Host == "example.com":
			rsp.Header.Set("Location", "https://cn.bing.com/search?q=x")
		default:
			t.Fatalf("followed a redirect to %s", r.URL)
		}
		return rsp, nil
	})
	if _, err := c.Search(context.Background(), tools.WebSearchArgs{Query: "x", Limit: 5}); err == nil || !strings.Contains(err.Error(), "same HTTPS origin") {
		t.Fatalf("search followed a redirect off Bing: %v", err)
	}
	if _, err := c.Fetch(context.Background(), tools.WebFetchArgs{URL: "https://example.com/page"}); err == nil || !strings.Contains(err.Error(), "same HTTPS origin") {
		t.Fatalf("fetch followed a redirect to Bing: %v", err)
	}
}
