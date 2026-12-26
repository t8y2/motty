// Package proxmox discovers PVE guests and obtains short-lived console credentials.
package proxmox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Endpoint, APIPath, Username, TokenID, Secret, SpiceProxy string
	Dial                                                     func(context.Context, string, string) (net.Conn, error)
	// RequirePin checks Verify even when the system trusts the certificate.
	RequirePin bool
	// Verify receives the API authority and leaf DER on trust failure or when pinned.
	Verify func(string, []byte) error
}

type Client struct {
	cfg    Config
	base   *url.URL
	http   *http.Client
	tls    *tls.Config
	life   context.Context
	cancel context.CancelFunc
	// A single slot serializes ticket renewal, including concurrent 401s.
	auth chan *session
}

type session struct {
	ticket, csrf string
	renew        time.Time
}

func endpoint(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#\\\r\n") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("proxmox: invalid HTTPS endpoint")
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), "8006")
	} else if !validPort(u.Port()) {
		return nil, errors.New("proxmox: invalid port")
	}
	return u, nil
}

func validPort(s string) bool { n, err := strconv.ParseUint(s, 10, 16); return err == nil && n > 0 }

func apiPath(base, custom string) (string, error) {
	custom, err := url.PathUnescape(strings.TrimSpace(custom))
	if err != nil || strings.ContainsAny(base+custom, "?#\\%\r\n\x00") || strings.Contains(custom, "://") {
		return "", errors.New("proxmox: invalid API path")
	}
	for _, p := range strings.Split(base+"/"+custom, "/") {
		if p == ".." {
			return "", errors.New("proxmox: invalid API path")
		}
	}
	prefix := path.Clean("/" + base)
	if custom == "" {
		custom = "/api2/json"
	}
	suffix := path.Clean("/" + custom)
	if strings.HasSuffix(prefix, suffix) {
		return prefix, nil
	}
	if strings.HasPrefix(suffix, prefix+"/") {
		return suffix, nil
	}
	if strings.HasSuffix(prefix, "/api2") && suffix == "/api2/json" {
		return prefix + "/json", nil
	}
	return path.Join(prefix, suffix), nil
}

func New(cfg Config) (*Client, error) {
	u, err := endpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	u.Path, err = apiPath(u.Path, cfg.APIPath)
	if err != nil {
		return nil, err
	}
	u.RawPath = ""
	if cfg.Username == "" || cfg.Secret == "" || strings.ContainsAny(cfg.Username+cfg.TokenID, " \t\r\n!;=") || (cfg.TokenID != "" && strings.ContainsAny(cfg.Secret, " \t\r\n")) {
		return nil, errors.New("proxmox: invalid credentials")
	}
	if cfg.SpiceProxy != "" {
		cfg.SpiceProxy, err = proxyAddress(cfg.SpiceProxy)
		if err != nil {
			return nil, err
		}
	}
	if cfg.Dial == nil {
		cfg.Dial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}
	if cfg.RequirePin && cfg.Verify == nil {
		return nil, errors.New("proxmox: missing certificate verifier")
	}
	if cfg.Verify != nil {
		// Reproduce the standard chain and hostname check before offering an exception.
		tc.InsecureSkipVerify = true
		tc.VerifyConnection = func(cs tls.ConnectionState) error {
			pool := x509.NewCertPool()
			for _, cert := range cs.PeerCertificates[1:] {
				pool.AddCert(cert)
			}
			leaf := cs.PeerCertificates[0]
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: u.Hostname(), Intermediates: pool}); err != nil || cfg.RequirePin {
				return cfg.Verify(u.Host, leaf.Raw)
			}
			return nil
		}
	}
	tr := &http.Transport{DialContext: cfg.Dial, TLSClientConfig: tc, TLSHandshakeTimeout: 30 * time.Second, IdleConnTimeout: 90 * time.Second}
	hc := &http.Client{Transport: tr, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	life, cancel := context.WithCancel(context.Background())
	c := &Client{cfg: cfg, base: u, http: hc, tls: tc, life: life, cancel: cancel, auth: make(chan *session, 1)}
	c.auth <- nil
	return c, nil
}

// Close cancels pending requests. Established console streams belong to the caller.
func (c *Client) Close() { c.cancel(); c.http.CloseIdleConnections() }

func (c *Client) operation(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.life, cancel)
	if c.life.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (c *Client) credentials(ctx context.Context, failed *session) (*session, error) {
	if c.cfg.TokenID != "" {
		return nil, nil
	}
	var s *session
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case s = <-c.auth:
	}
	defer func() { c.auth <- s }()
	if s != nil && s != failed && time.Now().Before(s.renew) {
		return s, nil
	}
	s = nil
	var data struct{ Ticket, CSRFPreventionToken string }
	_, err := c.request(ctx, "/access/ticket", url.Values{"username": {c.cfg.Username}, "password": {c.cfg.Secret}}, nil, &data)
	if err != nil {
		return nil, err
	}
	if data.Ticket == "" || data.CSRFPreventionToken == "" || strings.ContainsAny(data.Ticket, "; \r\n") {
		return nil, errors.New("proxmox: incomplete ticket (two-factor login is unsupported)")
	}
	s = &session{data.Ticket, data.CSRFPreventionToken, time.Now().Add(90 * time.Minute)}
	return s, nil
}

func (c *Client) headers(s *session, post bool) http.Header {
	h := http.Header{}
	if c.cfg.TokenID != "" {
		h.Set("Authorization", "PVEAPIToken="+c.cfg.Username+"!"+c.cfg.TokenID+"="+c.cfg.Secret)
	} else if s != nil {
		h.Set("Cookie", "PVEAuthCookie="+s.ticket)
		if post {
			h.Set("CSRFPreventionToken", s.csrf)
		}
	}
	return h
}

func (c *Client) request(ctx context.Context, route string, form url.Values, s *session, out any) (int, error) {
	method := http.MethodGet
	var body io.Reader
	if form != nil {
		method = http.MethodPost
		body = strings.NewReader(form.Encode())
	}
	u := *c.base
	u.Path = path.Join(u.Path, route)
	if route == "/cluster/resources" {
		u.RawQuery = "type=vm"
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return 0, err
	}
	req.Header = c.headers(s, form != nil)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return resp.StatusCode, fmt.Errorf("proxmox: %s %s returned HTTP %d", method, route, resp.StatusCode)
	}
	var result struct{ Data json.RawMessage }
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&result); err != nil {
		return 0, fmt.Errorf("proxmox: %s: %w", route, err)
	}
	if len(result.Data) == 0 || string(result.Data) == "null" {
		return 0, fmt.Errorf("proxmox: missing data for %s", route)
	}
	return 200, json.Unmarshal(result.Data, out)
}

func (c *Client) api(ctx context.Context, route string, form url.Values, out any) error {
	s, err := c.credentials(ctx, nil)
	if err != nil {
		return err
	}
	status, err := c.request(ctx, route, form, s, out)
	if status == 401 && s != nil {
		s, err = c.credentials(ctx, s)
		if err != nil {
			return err
		}
		_, err = c.request(ctx, route, form, s, out)
	}
	return err
}
