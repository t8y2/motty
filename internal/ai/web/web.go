// Package web implements the in-app agent's public, native-only web access.
package web

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"motty/internal/ai/tools"
)

const (
	maxBody = 2 << 20
	maxText = 16 << 10
)

var defaultClient = New()

type lookup func(context.Context, string) ([]netip.Addr, error)

type Client struct {
	http   *http.Client
	lookup lookup
	search string
}

type pinnedKey struct{}

// New makes a client that connects directly to validated public addresses.
// Proxies are deliberately not followed: their DNS would otherwise bypass the
// address validation and could reach a private network.
func New() *Client {
	transport := &http.Transport{
		DialContext:           dialPublic,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   2,
		ExpectContinueTimeout: time.Second,
	}
	return &Client{
		http: &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		lookup: resolve,
		search: "https://www.bing.com/search",
	}
}

func Default() *Client { return defaultClient }

func resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	ips, _ := ctx.Value(pinnedKey{}).([]netip.Addr)
	if len(ips) == 0 {
		return nil, errors.New("public address was not validated")
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
		err = e
	}
	return nil, err
}

var deniedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

// tunFakeIP lists the reserved ranges TUN proxies commonly use for fake-IP
// mode: RFC 2544 benchmarking for IPv4 and the unassigned part of unique local
// addresses for IPv6. The proxy answers DNS with an address here and maps it
// back to the real destination when the app connects. Only resolved hostnames
// may use these ranges; a literal address in one stays blocked as non-public.
var tunFakeIP = []netip.Prefix{
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("fc00::/18"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range deniedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func resolvedPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if public(ip) {
		return true
	}
	for _, prefix := range tunFakeIP {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func (c *Client) addresses(ctx context.Context, u *url.URL) ([]netip.Addr, error) {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || strings.ContainsAny(host, "%/\\") || !strings.Contains(host, ".") ||
		host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home") ||
		strings.HasSuffix(host, ".home.arpa") || strings.HasSuffix(host, ".localdomain") {
		return nil, errors.New("only public internet hosts are allowed")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !public(ip) {
			return nil, errors.New("only public internet addresses are allowed")
		}
		return []netip.Addr{ip}, nil
	}
	ips, err := c.lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve public host: %w", err)
	}
	if len(ips) == 0 {
		return nil, errors.New("no public address found for host")
	}
	var out []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if !resolvedPublic(ip) {
			return nil, errors.New("host resolves to a non-public address")
		}
		out = append(out, ip)
	}
	return out, nil
}

// searchHosts are the hosts the search service may redirect to: Bing sends
// visitors in mainland China from www.bing.com to cn.bing.com, which serves
// the same feed.
var searchHosts = []string{"www.bing.com", "cn.bing.com"}

// get fetches target, following redirects that stay on its host or go to one of
// also.
func (c *Client) get(ctx context.Context, target string, also ...string) (data []byte, contentType, finalURL string, err error) {
	if !native {
		return nil, "", "", errors.New("local web access is available only in the native Motty app; the browser cannot perform a protected local request")
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return nil, "", "", errors.New("a public HTTPS URL without credentials or a fragment is required")
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, "", "", errors.New("only the public HTTPS port 443 is allowed")
	}
	origin := u
	for range 4 {
		ips, e := c.addresses(ctx, u)
		if e != nil {
			return nil, "", "", e
		}
		req, e := http.NewRequestWithContext(context.WithValue(ctx, pinnedKey{}, ips), http.MethodGet, u.String(), nil)
		if e != nil {
			return nil, "", "", e
		}
		req.Header.Set("User-Agent", "Motty/1.0 (public web reader)")
		req.Header.Set("Accept", "text/html, text/plain, application/rss+xml, application/xml, text/xml, application/json;q=0.9, */*;q=0.1")
		resp, e := c.http.Do(req)
		if e != nil {
			return nil, "", "", e
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			location := resp.Header.Get("Location")
			next, e := u.Parse(location)
			_ = resp.Body.Close()
			if e != nil || location == "" || next.Scheme != "https" || !sameOrAllowed(next, origin, also) || next.User != nil || next.Fragment != "" {
				return nil, "", "", errors.New("redirects must stay on the same HTTPS origin; use web_fetch on the new URL explicitly")
			}
			u = next
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = resp.Body.Close()
			return nil, "", "", fmt.Errorf("web request returned HTTP %d", resp.StatusCode)
		}
		limit := int64(maxBody)
		if resp.ContentLength > limit {
			_ = resp.Body.Close()
			return nil, "", "", errors.New("web response exceeds the 2 MiB limit")
		}
		data, e = io.ReadAll(io.LimitReader(resp.Body, limit+1))
		_ = resp.Body.Close()
		if e != nil {
			return nil, "", "", e
		}
		if len(data) > maxBody {
			return nil, "", "", errors.New("web response exceeds the 2 MiB limit")
		}
		return data, resp.Header.Get("Content-Type"), u.String(), nil
	}
	return nil, "", "", errors.New("too many web redirects")
}

func decoded(data []byte, contentType string) (io.Reader, error) {
	return charset.NewReader(bytes.NewReader(data), contentType)
}

func cut(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

type searchItem struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
}

type searchResult struct {
	Query   string       `json:"query"`
	Results []searchItem `json:"results"`
}

func (c *Client) Search(ctx context.Context, a tools.WebSearchArgs) (string, error) {
	u, err := url.Parse(c.search)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("q", a.Query)
	q.Set("format", "rss")
	u.RawQuery = q.Encode()
	data, ct, _, err := c.get(ctx, u.String(), searchHosts...)
	if err != nil {
		return "", err
	}
	reader, err := decoded(data, ct)
	if err != nil {
		return "", err
	}
	var feed struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.NewDecoder(reader).Decode(&feed); err != nil {
		return "", fmt.Errorf("read search results: %w", err)
	}
	result := searchResult{Query: a.Query, Results: []searchItem{}}
	for _, item := range feed.Items {
		link := searchURL(item.Link)
		if link == "" {
			continue
		}
		text, _ := cut(pageText(item.Description, nil), 600)
		title, _ := cut(strings.Join(strings.Fields(item.Title), " "), 300)
		result.Results = append(result.Results, searchItem{Title: title, URL: link, Text: text})
		if len(result.Results) >= a.Limit {
			break
		}
	}
	if len(result.Results) == 0 {
		return "", errors.New("the search service returned no usable results")
	}
	out, err := json.Marshal(result)
	return string(out), err
}

// sameOrAllowed reports whether a redirect target stays on the origin's host
// or goes to one of the allowed hosts on the default HTTPS port.
func sameOrAllowed(next, origin *url.URL, allowed []string) bool {
	if next.Host == origin.Host {
		return true
	}
	if port := next.Port(); port != "" && port != "443" {
		return false
	}
	for _, host := range allowed {
		if strings.EqualFold(next.Hostname(), host) {
			return true
		}
	}
	return false
}

func bingHost(u *url.URL) bool {
	for _, host := range searchHosts {
		if strings.EqualFold(u.Hostname(), host) {
			return true
		}
	}
	return false
}

func searchURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	u.Scheme = "https"
	if port := u.Port(); port != "" && port != "443" {
		return ""
	}
	if u.Fragment != "" {
		u.Fragment = ""
	}
	if bingHost(u) && u.Path == "/ck/a" {
		target := u.Query().Get("u")
		if strings.HasPrefix(target, "a1") {
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(target, "a1"))
			if err != nil {
				b, err = base64.URLEncoding.DecodeString(strings.TrimPrefix(target, "a1"))
			}
			if err == nil {
				return searchURL(string(b))
			}
		}
	}
	if bingHost(u) && u.Path == "/aclick" {
		if target := u.Query().Get("u"); strings.HasPrefix(target, "a1") {
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(target, "a1"))
			if err != nil {
				b, err = base64.URLEncoding.DecodeString(strings.TrimPrefix(target, "a1"))
			}
			if err == nil {
				return searchURL(string(b))
			}
		}
	}
	return u.String()
}

type fetchResult struct {
	URL       string `json:"url"`
	Title     string `json:"title,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (c *Client) Fetch(ctx context.Context, a tools.WebFetchArgs) (string, error) {
	data, ct, target, err := c.get(ctx, a.URL)
	if err != nil {
		return "", err
	}
	media := strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	if media == "application/rss+xml" || media == "text/xml" || media == "application/xml" ||
		media == "application/json" || strings.HasSuffix(media, "+json") || media == "text/plain" ||
		media == "text/markdown" || media == "text/csv" || media == "text/javascript" || media == "application/javascript" {
		reader, e := decoded(data, ct)
		if e != nil {
			return "", e
		}
		b, e := io.ReadAll(reader)
		if e != nil {
			return "", e
		}
		text, truncated := cut(string(b), maxText)
		out, e := json.Marshal(fetchResult{URL: target, Text: text, Truncated: truncated})
		return string(out), e
	}
	if media != "" && media != "text/html" && media != "application/xhtml+xml" {
		return "", fmt.Errorf("unsupported web content type %q", media)
	}
	reader, err := decoded(data, ct)
	if err != nil {
		return "", err
	}
	doc, err := html.Parse(reader)
	if err != nil {
		return "", err
	}
	base, _ := url.Parse(target)
	title, text := extract(doc, base)
	text, truncated := cut(text, maxText)
	out, err := json.Marshal(fetchResult{URL: target, Title: title, Text: text, Truncated: truncated})
	return string(out), err
}

func pageText(value string, base *url.URL) string {
	if !strings.Contains(value, "<") {
		return strings.Join(strings.Fields(value), " ")
	}
	doc, err := html.Parse(strings.NewReader(value))
	if err != nil {
		return strings.Join(strings.Fields(value), " ")
	}
	_, text := extract(doc, base)
	return text
}

func extract(doc *html.Node, base *url.URL) (title, text string) {
	var lines, titles, line []string
	flush := func() {
		if len(line) > 0 {
			lines = append(lines, strings.Join(line, " "))
			line = line[:0]
		}
	}
	var walk func(*html.Node, bool)
	walk = func(n *html.Node, hidden bool) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "template", "svg", "iframe", "nav", "aside", "footer":
				return
			}
			for _, attr := range n.Attr {
				if attr.Key == "hidden" || attr.Key == "aria-hidden" && attr.Val == "true" ||
					attr.Key == "style" && (strings.Contains(attr.Val, "display:none") || strings.Contains(attr.Val, "display: none")) {
					hidden = true
				}
			}
			if n.Data == "title" {
				titles = append(titles, nodeText(n))
				return
			}
			if n.Data == "a" && !hidden {
				label := strings.Join(strings.Fields(nodeText(n)), " ")
				for _, attr := range n.Attr {
					if attr.Key != "href" || base == nil || label == "" {
						continue
					}
					u, err := base.Parse(attr.Val)
					if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
						u.Fragment = ""
						if !strings.Contains(label, u.String()) {
							line = append(line, label+" ("+u.String()+")")
						} else {
							line = append(line, label)
						}
						return
					}
				}
			}
		}
		if n.Type == html.TextNode && !hidden {
			value := strings.Join(strings.Fields(n.Data), " ")
			if value != "" {
				line = append(line, value)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, hidden)
		}
		if n.Type == html.ElementNode && !hidden {
			switch n.Data {
			case "p", "div", "section", "article", "main", "li", "h1", "h2", "h3", "h4", "h5", "h6", "br", "pre", "blockquote", "tr":
				flush()
			}
		}
	}
	walk(doc, false)
	flush()
	// A title is data, not an instruction; preserve it separately for citations.
	if len(titles) > 0 {
		title = strings.Join(strings.Fields(titles[0]), " ")
	}
	text = strings.Join(lines, "\n")
	text = strings.TrimSpace(text)
	return title, text
}

func nodeText(n *html.Node) string {
	var parts []string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			parts = append(parts, n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return strings.Join(parts, "")
}

func (c *Client) Supported() bool { return native }
