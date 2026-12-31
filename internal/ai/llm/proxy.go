package llm

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ParseProxyURL splits an outbound proxy address into the address a provider
// may keep and the password that belongs in the vault. The returned address
// never carries a password. Empty raw means "no proxy" and is valid.
func ParseProxyURL(raw string) (address, password string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", true
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.Fragment != "" || parsed.RawQuery != "" || parsed.ForceQuery ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", "", false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", "", false
	}
	if parsed.User != nil {
		user := parsed.User.Username()
		if user == "" {
			return "", "", false
		}
		password, _ = parsed.User.Password()
		parsed.User = url.User(user)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Path = ""
	return parsed.String(), password, true
}

// proxyEndpoint is the URL the HTTP transport dials. A password kept outside
// the address is put back here, just before the request is made.
func proxyEndpoint(raw, password string) (*url.URL, error) {
	address, inURL, ok := ParseProxyURL(raw)
	if !ok {
		return nil, errors.New("invalid proxy address")
	}
	if password == "" {
		password = inURL
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if password != "" {
		if parsed.User == nil {
			return nil, errors.New("a proxy password needs a user name")
		}
		parsed.User = url.UserPassword(parsed.User.Username(), password)
	}
	return parsed, nil
}

// proxyFor returns the transport's proxy policy. No address keeps the
// environment/system behavior; an unusable address fails the request instead
// of silently connecting directly.
func proxyFor(raw, password string) func(*http.Request) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return http.ProxyFromEnvironment
	}
	parsed, err := proxyEndpoint(raw, password)
	if err != nil {
		return func(*http.Request) (*url.URL, error) {
			return nil, fmt.Errorf("llm: proxy: %w", err)
		}
	}
	return http.ProxyURL(parsed)
}

// NewHTTPClient returns the client requests to a provider use. cfg.Client wins;
// otherwise the client follows cfg.ProxyURL.
func NewHTTPClient(cfg Config) *http.Client {
	client := cfg.Client
	if client == nil {
		client = defaultClient(cfg)
	}
	if len(cfg.Headers) != 0 {
		client = SameOriginHTTPClient(client)
	}
	return client
}

// SameOriginHTTPClient copies the client and guards credential-bearing requests
// against redirects to a different origin. It shares the original transport.
func SameOriginHTTPClient(client *http.Client) *http.Client {
	guarded := *client
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		if first.Scheme != req.URL.Scheme || !strings.EqualFold(first.Hostname(), req.URL.Hostname()) ||
			httpOriginPort(first) != httpOriginPort(req.URL) {
			return errors.New("provider redirect crossed an origin")
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &guarded
}

func httpOriginPort(address *url.URL) string {
	if port := address.Port(); port != "" {
		return port
	}
	if address.Scheme == "https" {
		return "443"
	}
	return "80"
}
