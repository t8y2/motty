//go:build !js

package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"motty/internal/portforward"
	"motty/internal/proxmox"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

type proxmoxCountListener struct {
	net.Listener
	connections atomic.Int64
}

func (l *proxmoxCountListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err == nil {
		l.connections.Add(1)
	}
	return conn, err
}

type proxmoxProxyFixture struct {
	api          *httptest.Server
	apiListener  *proxmoxCountListener
	spice        *proxmoxCountListener
	spiceAddress string
	proxy        *httptest.Server
	reject       atomic.Bool
	requireAuth  atomic.Bool
	mu           sync.Mutex
	addresses    []string
}

func newProxmoxProxyFixture(t *testing.T) *proxmoxProxyFixture {
	t.Helper()
	f := &proxmoxProxyFixture{}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.spice = &proxmoxCountListener{Listener: listener}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Use a different host name for the same loopback interface so the tests
	// can independently bypass the API and SPICE destinations.
	f.spiceAddress = net.JoinHostPort("localhost", port)
	var spiceHandlers sync.WaitGroup
	spiceHandlers.Add(1)
	go func() {
		defer spiceHandlers.Done()
		for {
			conn, err := f.spice.Accept()
			if err != nil {
				return
			}
			spiceHandlers.Add(1)
			go func() {
				defer spiceHandlers.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				const request = "CONNECT pvespiceproxy:ticket:6100 HTTP/1.1\r\nHost: pvespiceproxy:ticket:6100\r\n\r\n"
				got := make([]byte, len(request))
				if _, err := io.ReadFull(conn, got); err != nil || string(got) != request {
					t.Errorf("SPICE CONNECT = %q, %v", got, err)
					return
				}
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\nspice-ready")
			}()
		}
	}()
	t.Cleanup(func() { _ = f.spice.Close(); spiceHandlers.Wait() })

	f.api = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const route = "/api2/json/nodes/node/qemu/101/"
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			_, _ = io.WriteString(w, `{"data":[{"type":"qemu","vmid":101,"node":"node","status":"running"}]}`)
		case route + "status/current":
			_, _ = io.WriteString(w, `{"data":{"spice":1}}`)
		case route + "config":
			_, _ = io.WriteString(w, `{"data":{"vga":"qxl"}}`)
		case route + "vncproxy":
			_, _ = io.WriteString(w, `{"data":{"port":5900,"ticket":"ticket"}}`)
		case route + "vncwebsocket":
			upgrader := websocket.Upgrader{Subprotocols: []string{"binary"}}
			ws, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade VNC WebSocket: %v", err)
				return
			}
			defer ws.Close()
			_ = ws.WriteMessage(websocket.BinaryMessage, []byte("vnc-ready"))
		case route + "spiceproxy":
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.api.Certificate().Raw})
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"host": "pvespiceproxy:ticket", "tls-port": 6100, "password": "temporary",
				"host-subject": "CN=node", "ca": string(ca), "proxy": "http://" + f.spiceAddress,
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	f.apiListener = &proxmoxCountListener{Listener: f.api.Listener}
	f.api.Listener = f.apiListener
	f.api.StartTLS()
	t.Cleanup(f.api.Close)

	f.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.addresses = append(f.addresses, r.Host)
		f.mu.Unlock()
		if r.Method != http.MethodConnect {
			t.Errorf("proxy method = %q", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if f.requireAuth.Load() && r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNzd29yZA==" {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		if f.reject.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, 3*time.Second)
		if err != nil {
			t.Errorf("proxy dial %s: %v", r.Host, err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		downstream, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("proxy hijack: %v", err)
			return
		}
		defer downstream.Close()
		_, _ = buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		if err := buffered.Flush(); err != nil {
			return
		}
		go func() { _, _ = io.Copy(upstream, buffered); _ = upstream.Close() }()
		_, _ = io.Copy(downstream, upstream)
	}))
	t.Cleanup(f.proxy.Close)
	return f
}

func (f *proxmoxProxyFixture) proxyCount(address string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, got := range f.addresses {
		if got == address {
			count++
		}
	}
	return count
}

func (f *proxmoxProxyFixture) configure(t *testing.T, bypass string) (*State, proxmoxServer) {
	t.Helper()
	s, server := proxmoxUIFixture(t)
	server.URL = f.api.URL
	server.TokenID = "test"
	server.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(f.api.Certificate().Raw))
	server.SPICEProxy = "" // Use the address returned by the API unless overridden.
	s.proxmoxServers = []proxmoxServer{server}
	s.proxy = outboundProxy{kind: sshconn.ProxyHTTPConnect, address: f.proxy.Listener.Addr().String(), bypass: bypass}
	return s, server
}

func waitProxmoxList(t *testing.T, s *State, server proxmoxServer, afterStart func()) {
	t.Helper()
	posted := make(chan func(), 1)
	s.SetPost(func(fn func()) { posted <- fn })
	s.modal = modalProxmox
	s.browseProxmox(server)
	if afterStart != nil {
		afterStart()
	}
	// Vault changes may post additional UI work before the probe finishes.
	for s.proxmox.cancel != nil || (len(s.proxmox.rows) == 2 && s.proxmox.rows[1].probe == proxmoxProbePending) {
		takeProxmoxPost(t, posted)()
	}
	if !s.proxmox.failed && (len(s.proxmox.rows) != 2 || s.proxmox.rows[1].protocol != "spice") {
		t.Fatalf("expected SPICE from VM status, rows: %+v", s.proxmox.rows)
	}
}

func openProxmoxProxyConsole(t *testing.T, p *proxmoxDesktop, mode string) *proxmox.Console {
	t.Helper()
	console, err := p.client.Console(t.Context(), 101, mode)
	if err != nil {
		t.Fatalf("%s console: %v", mode, err)
	}
	return console
}

func readProxmoxProxyConsole(t *testing.T, console *proxmox.Console, want string) {
	t.Helper()
	conn, err := console.Dial(t.Context(), "tcp", console.Address)
	if err != nil {
		t.Fatalf("%s dial: %v", console.Protocol, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != want {
		t.Fatalf("%s stream = %q, %v; want %q", console.Protocol, got, err, want)
	}
}

func TestProxmoxProxyRoutesEachDestination(t *testing.T) {
	for _, tc := range []struct {
		name, bypass         string
		apiProxy, spiceProxy bool
		directDial, noProxy  bool
		overrideSpice, auth  bool
	}{
		{name: "API direct SPICE proxied", bypass: "127.0.0.1", spiceProxy: true, auth: true},
		{name: "API proxied SPICE direct", bypass: "localhost", apiProxy: true, overrideSpice: true},
		{name: "both proxied", apiProxy: true, spiceProxy: true},
		{name: "both bypassed", bypass: "127.0.0.1, localhost"},
		{name: "no global proxy", noProxy: true},
		{name: "DialDirect takes priority", directDial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProxmoxProxyFixture(t)
			s, server := f.configure(t, tc.bypass)
			if tc.overrideSpice {
				server.SPICEProxy = f.spiceAddress
				s.proxmoxServers = []proxmoxServer{server}
			}
			if tc.auth {
				f.requireAuth.Store(true)
				s.proxy.user = "user"
				if err := s.secrets.vault.Set(proxyPasswordSecret, "password"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.noProxy {
				s.proxy = outboundProxy{}
			}
			var directMu sync.Mutex
			var directAddresses []string
			if tc.directDial {
				f.reject.Store(true)
				dialer := &net.Dialer{Timeout: 3 * time.Second}
				s.options.DialDirect = func(ctx context.Context, network, address string) (net.Conn, error) {
					directMu.Lock()
					directAddresses = append(directAddresses, address)
					directMu.Unlock()
					return dialer.DialContext(ctx, network, address)
				}
			}
			waitProxmoxList(t, s, server, nil)
			if s.proxmox.failed || len(s.proxmox.rows) != 2 {
				t.Fatalf("list failed: %s", s.proxmox.message)
			}
			p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
			if p.err != nil {
				t.Fatal(p.err)
			}
			defer p.client.Close()
			readProxmoxProxyConsole(t, openProxmoxProxyConsole(t, p, "vnc"), "vnc-ready")
			readProxmoxProxyConsole(t, openProxmoxProxyConsole(t, p, "spice"), "spice-ready")

			apiAddress := f.api.Listener.Addr().String()
			if got := f.proxyCount(apiAddress); (tc.apiProxy && got < 3) || (!tc.apiProxy && got != 0) {
				t.Errorf("API proxy connections = %d, want proxied %v (list, API, WebSocket)", got, tc.apiProxy)
			}
			if got := f.proxyCount(f.spiceAddress); (got > 0) != tc.spiceProxy {
				t.Errorf("SPICE proxy connections = %d, want proxied %v", got, tc.spiceProxy)
			}
			if tc.directDial {
				directMu.Lock()
				defer directMu.Unlock()
				api, spice := 0, 0
				for _, address := range directAddresses {
					if address == apiAddress {
						api++
					} else if address == f.spiceAddress {
						spice++
					}
				}
				if api < 3 || spice == 0 {
					t.Errorf("DialDirect addresses = %v", directAddresses)
				}
			}
		})
	}
}

func TestProxmoxListLoadsProxyCredentialsAfterUnlock(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "")
	f.requireAuth.Store(true)
	s.proxy.user = "user"
	if err := s.secrets.vault.Set(proxyPasswordSecret, "password"); err != nil {
		t.Fatal(err)
	}
	// Reopen without loading the key, as when the system store was locked at
	// startup. Reading the Proxmox credential will load it on the UI thread.
	path := filepath.Join(filepath.Dir(s.options.StatePath), "vault.json")
	opened, err := vault.Open(path, s.options.Keystore)
	if err != nil {
		t.Fatal(err)
	}
	if opened.KeyLoaded() {
		t.Fatal("reopened vault unexpectedly has its key loaded")
	}
	s.secrets.vault = opened
	waitProxmoxList(t, s, server, nil)
	if s.proxmox.failed || len(s.proxmox.rows) != 2 || !opened.KeyLoaded() {
		t.Fatalf("list did not use unlocked proxy credentials: %s", s.proxmox.message)
	}
	if f.proxyCount(f.api.Listener.Addr().String()) == 0 {
		t.Fatal("list did not use the authenticated proxy")
	}
}

func TestProxmoxSOCKSProxyRouting(t *testing.T) {
	for _, tc := range []struct {
		bypass               string
		apiProxy, spiceProxy bool
	}{
		{bypass: "127.0.0.1", spiceProxy: true},
		{bypass: "localhost", apiProxy: true},
	} {
		t.Run(tc.bypass, func(t *testing.T) {
			f := newProxmoxProxyFixture(t)
			s, server := f.configure(t, tc.bypass)
			var mu sync.Mutex
			var addresses []string
			var reject atomic.Bool
			forward, err := portforward.Start(portforward.Config{
				ListenAddress: "127.0.0.1:0", Mode: portforward.ModeSOCKS5,
				Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
					mu.Lock()
					addresses = append(addresses, address)
					mu.Unlock()
					if reject.Load() {
						return nil, errors.New("SOCKS dial rejected")
					}
					return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, address)
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(forward.Close)
			s.proxy.kind, s.proxy.address = sshconn.ProxySOCKS5, forward.Status().ListenAddress
			waitProxmoxList(t, s, server, nil)
			if s.proxmox.failed || len(s.proxmox.rows) != 2 {
				t.Fatalf("list failed: %s", s.proxmox.message)
			}
			p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
			if p.err != nil {
				t.Fatal(p.err)
			}
			defer p.client.Close()
			readProxmoxProxyConsole(t, openProxmoxProxyConsole(t, p, "vnc"), "vnc-ready")
			spice := openProxmoxProxyConsole(t, p, "spice")
			readProxmoxProxyConsole(t, spice, "spice-ready")

			mu.Lock()
			apiCount, spiceCount := 0, 0
			for _, address := range addresses {
				switch address {
				case f.api.Listener.Addr().String():
					apiCount++
				case f.spiceAddress:
					spiceCount++
				}
			}
			mu.Unlock()
			if (tc.apiProxy && apiCount < 3) || (!tc.apiProxy && apiCount != 0) || (spiceCount > 0) != tc.spiceProxy {
				t.Fatalf("SOCKS destinations: API=%d SPICE=%d", apiCount, spiceCount)
			}
			if tc.spiceProxy {
				before := f.spice.connections.Load()
				reject.Store(true)
				if conn, err := spice.Dial(t.Context(), "tcp", spice.Address); err == nil {
					conn.Close()
					t.Fatal("SPICE succeeded after SOCKS refusal")
				} else if !errors.Is(err, sshconn.ErrProxyRefused) {
					t.Fatalf("SPICE error = %v, want SOCKS refusal", err)
				}
				if got := f.spice.connections.Load(); got != before {
					t.Fatalf("failed SOCKS dial opened %d direct target connections", got-before)
				}
			}
		})
	}
}

func TestProxmoxProxyFailureNeverDialsTargetsDirectly(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "")
	f.reject.Store(true)
	waitProxmoxList(t, s, server, nil)
	if !s.proxmox.failed || f.apiListener.connections.Load() != 0 {
		t.Fatalf("failed list reached API: failed=%v connections=%d", s.proxmox.failed, f.apiListener.connections.Load())
	}
	p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
	if p.err != nil {
		t.Fatal(p.err)
	}
	defer p.client.Close()
	if _, err := p.client.Console(t.Context(), 101, "vnc"); !errors.Is(err, sshconn.ErrProxyRefused) {
		t.Fatalf("API error = %v, want proxy refusal", err)
	}
	if got := f.apiListener.connections.Load(); got != 0 {
		t.Fatalf("failed API dial opened %d target connections", got)
	}

	f.reject.Store(false)
	vnc := openProxmoxProxyConsole(t, p, "vnc")
	before := f.apiListener.connections.Load()
	f.reject.Store(true)
	if conn, err := vnc.Dial(t.Context(), "tcp", vnc.Address); err == nil {
		conn.Close()
		t.Fatal("WebSocket succeeded after proxy refusal")
	} else if !errors.Is(err, sshconn.ErrProxyRefused) {
		t.Fatalf("WebSocket error = %v, want proxy refusal", err)
	}
	if got := f.apiListener.connections.Load(); got != before {
		t.Fatalf("failed WebSocket dial opened %d direct API connections", got-before)
	}

	// The API may be bypassed while its separately addressed SPICE proxy is not.
	s.proxy.bypass = "127.0.0.1"
	spiceClient := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
	if spiceClient.err != nil {
		t.Fatal(spiceClient.err)
	}
	defer spiceClient.client.Close()
	spice := openProxmoxProxyConsole(t, spiceClient, "spice")
	before = f.spice.connections.Load()
	if conn, err := spice.Dial(t.Context(), "tcp", spice.Address); err == nil {
		conn.Close()
		t.Fatal("SPICE succeeded after proxy refusal")
	} else if !errors.Is(err, sshconn.ErrProxyRefused) {
		t.Fatalf("SPICE error = %v, want proxy refusal", err)
	}
	if got := f.spice.connections.Load(); got != before {
		t.Fatalf("failed SPICE dial opened %d direct target connections", got-before)
	}
	if f.proxyCount(f.spiceAddress) == 0 {
		t.Fatal("SPICE did not attempt the configured proxy")
	}
}

func TestProxmoxOfflineProxyNeverDialsTargetsDirectly(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "")
	p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
	if p.err != nil {
		t.Fatal(p.err)
	}
	defer p.client.Close()
	// Obtain tickets while the proxy is reachable, then stop accepting TCP
	// connections so the channel dials fail before any proxy handshake.
	vnc := openProxmoxProxyConsole(t, p, "vnc")
	spice := openProxmoxProxyConsole(t, p, "spice")
	before := f.apiListener.connections.Load()
	f.proxy.Close()
	waitProxmoxList(t, s, server, nil)
	if !s.proxmox.failed {
		t.Error("list succeeded with offline proxy")
	}
	for _, console := range []*proxmox.Console{vnc, spice} {
		if conn, err := console.Dial(t.Context(), "tcp", console.Address); err == nil {
			conn.Close()
			t.Errorf("%s succeeded with offline proxy", console.Protocol)
		}
	}
	if api, spice := f.apiListener.connections.Load()-before, f.spice.connections.Load(); api != 0 || spice != 0 {
		t.Fatalf("offline proxy allowed direct connections: API/WebSocket=%d SPICE=%d", api, spice)
	}
}

func TestProxmoxDialDirectFailureDoesNotFallBack(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "")
	blocked := errors.New("direct dial rejected")
	s.options.DialDirect = func(context.Context, string, string) (net.Conn, error) { return nil, blocked }
	list := s.proxmoxVMList()
	if _, err := list(t.Context(), server, "vault-only-test-secret"); !errors.Is(err, blocked) {
		t.Fatalf("list error = %v", err)
	}
	p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
	if p.err != nil {
		t.Fatal(p.err)
	}
	defer p.client.Close()
	if _, err := p.client.Console(t.Context(), 101, "vnc"); !errors.Is(err, blocked) {
		t.Fatalf("console error = %v", err)
	}
	if f.proxyCount(f.api.Listener.Addr().String()) != 0 || f.apiListener.connections.Load() != 0 {
		t.Fatal("DialDirect failure fell back to another route")
	}
}

func TestProxmoxProxySnapshotAcrossWorkers(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "127.0.0.1")
	f.requireAuth.Store(true)
	s.proxy.user = "user"
	if err := s.secrets.vault.Set(proxyPasswordSecret, "password"); err != nil {
		t.Fatal(err)
	}
	p := s.prepareProxmox(proxmoxTarget{server: server.ID, id: 101})
	if p.err != nil {
		t.Fatal(p.err)
	}
	defer p.client.Close()

	// A desktop connection keeps its original proxy and password even when the
	// workbench settings change before the worker opens its SPICE channels.
	s.proxy = outboundProxy{}
	if err := s.secrets.vault.Set(proxyPasswordSecret, "changed"); err != nil {
		t.Fatal(err)
	}
	spice := openProxmoxProxyConsole(t, p, "spice")
	const channels = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range channels {
		wg.Go(func() {
			<-start
			conn, err := spice.Dial(t.Context(), "tcp", spice.Address)
			if err != nil {
				t.Errorf("SPICE channel: %v", err)
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			got := make([]byte, len("spice-ready"))
			if _, err := io.ReadFull(conn, got); err != nil || string(got) != "spice-ready" {
				t.Errorf("SPICE channel = %q, %v", got, err)
			}
		})
	}
	close(start)
	for i := range 1000 {
		s.proxy.bypass = fmt.Sprint(i)
	}
	wg.Wait()
	if got := f.proxyCount(f.spiceAddress); got != channels {
		t.Fatalf("SPICE channels through captured proxy = %d, want %d", got, channels)
	}

	// The list's route is also frozen before its worker is launched.
	s.proxy = outboundProxy{kind: sshconn.ProxyHTTPConnect, address: f.proxy.Listener.Addr().String(), user: "user"}
	if err := s.secrets.vault.Set(proxyPasswordSecret, "password"); err != nil {
		t.Fatal(err)
	}
	before := f.proxyCount(f.api.Listener.Addr().String())
	waitProxmoxList(t, s, server, func() {
		s.proxy = outboundProxy{}
		if err := s.secrets.vault.Set(proxyPasswordSecret, "changed"); err != nil {
			t.Fatal(err)
		}
	})
	if s.proxmox.failed || f.proxyCount(f.api.Listener.Addr().String()) <= before {
		t.Fatalf("list did not use captured proxy: %s", s.proxmox.message)
	}
}
