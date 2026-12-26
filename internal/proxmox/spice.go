package proxmox

import (
	"bufio"
	"context"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

func proxyAddress(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Hostname() == "" || !validPort(u.Port()) || strings.Trim(u.Path, "/") != "" || strings.ContainsAny(raw, "?#\r\n") {
		return "", errors.New("proxmox: invalid SPICE HTTP proxy")
	}
	return u.Host, nil
}

func (c *Client) spice(ctx context.Context, route string) (*Console, error) {
	var data struct {
		Host, Password, CA, Proxy string
		Port                      json.Number `json:"tls-port"`
		Subject                   string      `json:"host-subject"`
	}
	if err := c.api(ctx, route+"spiceproxy", url.Values{"proxy": {c.base.Hostname()}}, &data); err != nil {
		return nil, err
	}
	proxy := c.cfg.SpiceProxy
	if proxy == "" {
		var err error
		proxy, err = proxyAddress(data.Proxy)
		if err != nil {
			return nil, err
		}
	}
	// PVE issues an opaque colon-delimited host token. It must not be
	// bracketed as an IPv6 address or resolved by the local dialer.
	for _, r := range data.Host {
		if r <= 32 || r >= 127 || strings.ContainsRune("?#@\\", r) {
			return nil, errors.New("proxmox: invalid SPICE host")
		}
	}
	if data.Host == "" || !validPort(data.Port.String()) || data.Password == "" || data.Subject == "" {
		return nil, errors.New("proxmox: incomplete SPICE credentials")
	}
	target := data.Host + ":" + data.Port.String()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(strings.ReplaceAll(data.CA, `\n`, "\n"))) {
		return nil, errors.New("proxmox: invalid SPICE CA")
	}
	return &Console{Protocol: "spice", Address: target, Password: data.Password,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) { return c.connect(ctx, proxy, target) },
		Verify: func(_ string, der []byte) error {
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				return err
			}
			if _, err = cert.Verify(x509.VerifyOptions{Roots: roots}); err != nil {
				return fmt.Errorf("proxmox: SPICE certificate: %w", err)
			}
			if !matchesSubject(cert.Subject, data.Subject) {
				return errors.New("proxmox: SPICE certificate subject mismatch")
			}
			return nil
		}}, nil
}

// PVE prints the full DN in OpenSSL order. Go prints it in reverse order.
func matchesSubject(name pkix.Name, want string) bool {
	parts := make([]string, 0, len(name.Names))
	for _, a := range name.Names {
		parts = append(parts, pkix.RDNSequence{{a}}.String())
	}
	for range 2 {
		if strings.Join(parts, ",") == want || strings.Join(parts, ", ") == want {
			return true
		}
		slices.Reverse(parts)
	}
	return false
}

type tunnel struct {
	net.Conn
	mu     sync.Mutex
	reader *bufio.Reader
}

func (t *tunnel) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.reader.Read(p)
}

// interrupt closes an in-progress handshake on cancellation. Wait for a
// racing callback before transferring ownership of the socket.
func interrupt(ctx context.Context, conn net.Conn) func() {
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { conn.Close(); close(finished) })
	return func() {
		if !stop() {
			<-finished
		}
	}
}

func (c *Client) connect(ctx context.Context, proxy, target string) (net.Conn, error) {
	ctx, done := c.operation(ctx)
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := c.cfg.Dial(ctx, "tcp", proxy)
	if err != nil {
		return nil, err
	}
	stop := interrupt(ctx, raw)
	// Bound untrusted HTTP response headers, then lift the limit for the stream.
	limited := &io.LimitedReader{R: raw, N: 64 << 10}
	reader := bufio.NewReader(limited)
	if _, err = fmt.Fprintf(raw, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target); err == nil {
		var resp *http.Response
		resp, err = http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
		if err == nil && resp.StatusCode != 200 {
			err = fmt.Errorf("proxmox: SPICE CONNECT returned HTTP %d", resp.StatusCode)
		}
	}
	stop()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		raw.Close()
		return nil, err
	}
	limited.N = math.MaxInt64
	return &tunnel{Conn: raw, reader: reader}, nil
}
