package proxmox

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func mockConfig(s *httptest.Server) Config {
	return Config{Endpoint: s.URL, Username: "root@pam", TokenID: "test", Secret: "secret", Verify: func(addr string, der []byte) error {
		if addr != s.Listener.Addr().String() || !bytes.Equal(der, s.Certificate().Raw) {
			return errors.New("wrong API certificate")
		}
		return nil
	}}
}
func newClient(t *testing.T, cfg Config) *Client {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func TestEndpoint(t *testing.T) {
	for _, tc := range []struct{ base, custom, want string }{
		{"pve", "", "https://pve:8006/api2/json"}, {"https://[::1]:443/pve//api2/json/", "/api2/json/", "https://[::1]:443/pve/api2/json"}, {"pve/pve", "/pve/api2/json/", "https://pve:8006/pve/api2/json"}, {"pve/pve/api2", "", "https://pve:8006/pve/api2/json"},
	} {
		c := newClient(t, Config{Endpoint: tc.base, APIPath: tc.custom, Username: "u", Secret: "p"})
		if c.base.String() != tc.want {
			t.Errorf("got %s want %s", c.base, tc.want)
		}
	}
	for _, base := range []string{"http://pve", "https://u:p@pve", "pve:0", "pve/%2e%2e", "pve?x=1"} {
		if _, err := New(Config{Endpoint: base, Username: "u", Secret: "p"}); err == nil {
			t.Errorf("accepted %s", base)
		}
	}
}
func TestTrustAndClose(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("sent credentials without trust") }))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.Verify = nil
	if _, err := newClient(t, cfg).List(t.Context()); err == nil {
		t.Fatal("trusted unknown certificate")
	}
	reject := errors.New("rejected")
	cfg.Verify = func(string, []byte) error { return reject }
	c := newClient(t, cfg)
	if _, err := c.List(t.Context()); !errors.Is(err, reject) {
		t.Fatal(err)
	}
	c.Close()
	if _, err := c.List(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestPasswordRenewal(t *testing.T) {
	var logins atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api2/json/access/ticket" {
			if r.Method != "POST" || r.FormValue("password") != "s&+" || r.FormValue("username") != "root@pam" {
				t.Error("login form")
			}
			fmt.Fprintf(w, `{"data":{"ticket":"T%d","CSRFPreventionToken":"csrf"}}`, logins.Add(1))
			return
		}
		cookie, err := r.Cookie("PVEAuthCookie")
		if err != nil {
			t.Error(err)
			return
		}
		if cookie.Value == "T1" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			fmt.Fprint(w, `{"data":[{"type":"lxc"},{"type":"qemu","vmid":"110","node":"b","template":1},{"type":"qemu","vmid":101,"node":"a","status":"running"}]}`)
		case "/api2/json/nodes/a/qemu/101/config":
			fmt.Fprint(w, `{"data":{}}`)
		case "/api2/json/nodes/a/qemu/101/vncproxy":
			if r.Header.Get("CSRFPreventionToken") != "csrf" {
				t.Error("missing csrf")
			}
			fmt.Fprint(w, `{"data":{"port":5900,"ticket":"pass"}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.TokenID = ""
	cfg.Secret = "s&+"
	c := newClient(t, cfg)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			v, err := c.List(t.Context())
			if err != nil || len(v) != 2 || v[0].ID != 101 || !v[1].Template {
				t.Errorf("%v %v", v, err)
			}
		})
	}
	wg.Wait()
	if logins.Load() != 2 {
		t.Fatal(logins.Load())
	}
	session := <-c.auth
	session.renew = time.Now().Add(-time.Second)
	c.auth <- session
	if _, err := c.Console(t.Context(), 101, "vnc"); err != nil || logins.Load() != 3 {
		t.Fatal(err, logins.Load())
	}
	if _, err := c.Console(t.Context(), 110, "auto"); err == nil {
		t.Fatal("accepted template")
	}
}
func TestVNCStreamAndReconnect(t *testing.T) {
	var attempts atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=root@pam!test=secret" {
			t.Error("token")
		}
		const prefix = "/gateway/api2/json/"
		if r.URL.Path == prefix+"cluster/resources" {
			fmt.Fprintf(w, `{"data":[{"type":"qemu","vmid":101,"node":"n%d","status":"running"}]}`, attempts.Add(1))
			return
		}
		route := fmt.Sprintf("%snodes/n%d/qemu/101/", prefix, attempts.Load())
		switch r.URL.Path {
		case route + "config":
			fmt.Fprint(w, `{"data":{"vga":"std"}}`)
		case route + "vncproxy":
			if r.FormValue("websocket") != "1" {
				t.Error("websocket form")
			}
			fmt.Fprintf(w, `{"data":{"port":"5901","ticket":"a+b&%d"}}`, attempts.Load())
		case route + "vncwebsocket":
			if r.URL.Query().Get("vncticket") != "a+b&1" || r.URL.Query().Get("port") != "5901" {
				t.Error("ticket escaping")
			}
			up := websocket.Upgrader{Subprotocols: []string{"binary"}}
			ws, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			kind, p, err := ws.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage || string(p) != "hello" {
				t.Error(err)
				return
			}
			for _, msg := range []string{"RFB", "", " 003"} {
				if err := ws.WriteMessage(websocket.BinaryMessage, []byte(msg)); err != nil {
					t.Error(err)
				}
			}
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.Endpoint += "/gateway/"
	c := newClient(t, cfg)
	v, err := c.Console(t.Context(), 101, "auto")
	if err != nil || v.Protocol != "vnc" || v.Password != "a+b&1" {
		t.Fatal(err, v)
	}
	conn, err := v.Dial(t.Context(), "tcp", v.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 7)
	for i := range b {
		if _, err = io.ReadFull(conn, b[i:i+1]); err != nil {
			t.Fatal(err)
		}
	}
	if string(b) != "RFB 003" {
		t.Fatal(string(b))
	}
	v, err = c.Console(t.Context(), 101, "vnc")
	if err != nil || v.Password != "a+b&2" {
		t.Fatal(v, err)
	}
}

func TestCancelConnect(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	c := newClient(t, Config{Endpoint: "pve", Username: "u", Secret: "p", Dial: func(context.Context, string, string) (net.Conn, error) { return client, nil }})
	done := make(chan error, 1)
	go func() { _, err := c.connect(t.Context(), "proxy:3128", "node:61000"); done <- err }()
	server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := server.Read(make([]byte, 512)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("CONNECT blocked after Close")
	}
}

func TestSpiceChannels(t *testing.T) {
	var channels atomic.Int32
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var servers sync.WaitGroup
	defer func() { listener.Close(); servers.Wait() }()
	servers.Go(func() {
		for range 3 {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			servers.Go(func() {
				defer raw.Close()
				raw.SetDeadline(time.Now().Add(3 * time.Second))
				const request = "CONNECT pvespiceproxy:abc:61000 HTTP/1.1\r\nHost: pvespiceproxy:abc:61000\r\n\r\n"
				b := make([]byte, len(request))
				if _, err := io.ReadFull(raw, b); err != nil || string(b) != request {
					t.Errorf("bad CONNECT %q %v", b, err)
					return
				}
				channels.Add(1)
				fmt.Fprint(raw, "HTTP/1.1 200 OK\r\n\r\nready")
			})
		}
	})
	proxyURL := "http://" + listener.Addr().String()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cluster CA"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	issue := func(node string) []byte {
		leafPub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{Organization: []string{"Proxmox Virtual Environment"}, OrganizationalUnit: []string{"Cluster Node"}, CommonName: node}, NotBefore: root.NotBefore, NotAfter: root.NotAfter}
		der, err := x509.CreateCertificate(rand.Reader, leaf, root, leafPub, key)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	cert := issue("a")
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			fmt.Fprint(w, `{"data":[{"type":"qemu","vmid":101,"node":"a","status":"running"}]}`)
		case "/api2/json/nodes/a/qemu/101/config":
			fmt.Fprint(w, `{"data":{"vga":"type=qxl2,memory=32"}}`)
		case "/api2/json/nodes/a/qemu/101/spiceproxy":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"host": "pvespiceproxy:abc", "tls-port": "61000", "password": "pw", "proxy": proxyURL, "ca": strings.ReplaceAll(string(ca), "\n", `\n`), "host-subject": "O=Proxmox Virtual Environment,OU=Cluster Node,CN=a"}})
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.Dial = (&net.Dialer{}).DialContext
	c := newClient(t, cfg)
	v, err := c.Console(t.Context(), 101, "auto")
	if err != nil || v.Protocol != "spice" || v.Password != "pw" {
		t.Fatal(err, v)
	}
	if err = v.Verify(v.Address, cert); err != nil {
		t.Fatal(err)
	}
	if v.Verify(v.Address, issue("b")) == nil {
		t.Fatal("accepted a different node signed by the same CA")
	}
	bad := bytes.Clone(cert)
	bad[len(bad)-1] ^= 1
	if v.Verify(v.Address, bad) == nil {
		t.Fatal("accepted untrusted certificate")
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			conn, err := v.Dial(t.Context(), "tcp", v.Address)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			p, err := io.ReadAll(conn)
			if err != nil || string(p) != "ready" {
				t.Errorf("%q %v", p, err)
			}
		})
	}
	wg.Wait()
	if channels.Load() != 3 {
		t.Fatal(channels.Load())
	}
}
