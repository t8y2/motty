package proxmox

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreferredProtocol(t *testing.T) {
	tests := []struct {
		name, status, config, want string
		statusCode, configCode     int
		wantConfig, wantError      bool
		wantNoDisplay              bool
	}{
		{name: "spice integer", status: `{"data":{"spice":1}}`, want: "spice"},
		{name: "spice boolean", status: `{"data":{"spice":true}}`, want: "spice"},
		{name: "spice string integer", status: `{"data":{"spice":"1"}}`, want: "spice"},
		{name: "spice string boolean", status: `{"data":{"spice":"true"}}`, want: "spice"},
		{name: "vnc integer overrides qxl", status: `{"data":{"spice":0}}`, config: `{"data":{"vga":"qxl"}}`, want: "vnc", wantConfig: true},
		{name: "vnc boolean overrides virtio-gl", status: `{"data":{"spice":false}}`, config: `{"data":{"vga":"virtio-gl"}}`, want: "vnc", wantConfig: true},
		{name: "vnc string integer", status: `{"data":{"spice":"0"}}`, config: `{"data":{"vga":"std"}}`, want: "vnc", wantConfig: true},
		{name: "vnc string boolean", status: `{"data":{"spice":"false"}}`, config: `{"data":{}}`, want: "vnc", wantConfig: true},
		{name: "legacy qxl", status: `{"data":{}}`, config: `{"data":{"vga":"qxl"}}`, want: "spice", wantConfig: true},
		{name: "legacy qxl multihead", status: `{"data":{}}`, config: `{"data":{"vga":"type=qxl2,memory=32"}}`, want: "spice", wantConfig: true},
		{name: "legacy named type after memory", status: `{"data":{}}`, config: `{"data":{"vga":"memory=32,type=qxl3"}}`, want: "spice", wantConfig: true},
		{name: "legacy virtio-gl", status: `{"data":{}}`, config: `{"data":{"vga":"virtio-gl"}}`, want: "spice", wantConfig: true},
		{name: "legacy virtio", status: `{"data":{}}`, config: `{"data":{"vga":"virtio"}}`, want: "vnc", wantConfig: true},
		{name: "legacy standard", status: `{"data":{}}`, config: `{"data":{"vga":"std"}}`, want: "vnc", wantConfig: true},
		{name: "legacy default vga", status: `{"data":{}}`, config: `{"data":{}}`, want: "vnc", wantConfig: true},
		{name: "false with no display", status: `{"data":{"spice":0}}`, config: `{"data":{"vga":"none"}}`, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "legacy named no display", status: `{"data":{}}`, config: `{"data":{"vga":"memory=32,type=none"}}`, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "false with serial", status: `{"data":{"spice":false}}`, config: `{"data":{"vga":"type=serial0"}}`, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "legacy serial", status: `{"data":{}}`, config: `{"data":{"vga":"serial1"}}`, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "status forbidden", statusCode: http.StatusForbidden, wantError: true},
		{name: "status malformed", status: `{"data":`, wantError: true},
		{name: "status missing data", status: `{}`, wantError: true},
		{name: "status invalid flag", status: `{"data":{"spice":2}}`, wantError: true},
		{name: "status null flag", status: `{"data":{"spice":null}}`, wantError: true},
		{name: "status invalid flag type", status: `{"data":{"spice":[]}}`, wantError: true},
		{name: "config forbidden", status: `{"data":{"spice":0}}`, configCode: http.StatusForbidden, wantConfig: true, wantError: true},
		{name: "legacy config forbidden", status: `{"data":{}}`, configCode: http.StatusForbidden, wantConfig: true, wantError: true},
		{name: "config malformed", status: `{"data":{"spice":false}}`, config: `{"data":`, wantConfig: true, wantError: true},
		{name: "config invalid vga", status: `{"data":{}}`, config: `{"data":{"vga":42}}`, wantConfig: true, wantError: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var statusCalls, configCalls atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), "PVEAPIToken=") {
					t.Error("missing API token")
				}
				switch r.URL.Path {
				case "/gateway/api2/json/nodes/pve-a/qemu/101/status/current":
					statusCalls.Add(1)
					if tc.statusCode != 0 {
						w.WriteHeader(tc.statusCode)
					}
					fmt.Fprint(w, tc.status)
				case "/gateway/api2/json/nodes/pve-a/qemu/101/config":
					configCalls.Add(1)
					if tc.configCode != 0 {
						w.WriteHeader(tc.configCode)
					}
					fmt.Fprint(w, tc.config)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer s.Close()
			cfg := mockConfig(s)
			cfg.Endpoint += "/gateway"
			client := newClient(t, cfg)
			got, err := client.PreferredProtocol(t.Context(), VM{ID: 101, Node: "pve-a"})
			if got != tc.want || (err != nil) != tc.wantError || errors.Is(err, ErrNoDisplay) != tc.wantNoDisplay {
				t.Fatalf("got protocol %q, error %v; want %q, error %t, no display %t", got, err, tc.want, tc.wantError, tc.wantNoDisplay)
			}
			if statusCalls.Load() != 1 || (configCalls.Load() == 1) != tc.wantConfig || configCalls.Load() > 1 {
				t.Fatalf("status calls %d, config calls %d", statusCalls.Load(), configCalls.Load())
			}
		})
	}
}

func TestPreferredProtocolRejectsInvalidVM(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer s.Close()
	client := newClient(t, mockConfig(s))
	for _, vm := range []VM{
		{ID: 0, Node: "node"}, {ID: -1, Node: "node"}, {ID: 101},
		{ID: 101, Node: "."}, {ID: 101, Node: ".."}, {ID: 101, Node: "../other"},
		{ID: 101, Node: `node\other`}, {ID: 101, Node: "node%2fother"},
		{ID: 101, Node: "node?query"}, {ID: 101, Node: "node#fragment"},
		{ID: 101, Node: "node\r\nheader"}, {ID: 101, Node: "node\x00name"},
		{ID: 101, Node: "node\x7fname"}, {ID: 101, Node: "node\u0085name"},
	} {
		if got, err := client.PreferredProtocol(t.Context(), vm); got != "" || err == nil {
			t.Errorf("accepted VM %+v: %q, %v", vm, got, err)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("sent %d requests for invalid VMs", requests.Load())
	}
}

func TestPreferredProtocolTrustAndClose(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent a capability request without trusting the API certificate")
	}))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.Verify = nil
	vm := VM{ID: 101, Node: "node"}
	if got, err := newClient(t, cfg).PreferredProtocol(t.Context(), vm); got != "" || err == nil {
		t.Fatalf("trusted an unknown certificate: %q, %v", got, err)
	}
	reject := errors.New("rejected API certificate")
	cfg.Verify = func(string, []byte) error { return reject }
	client := newClient(t, cfg)
	if got, err := client.PreferredProtocol(t.Context(), vm); got != "" || !errors.Is(err, reject) {
		t.Fatalf("ignored certificate rejection: %q, %v", got, err)
	}
	client.Close()
	if got, err := client.PreferredProtocol(t.Context(), vm); got != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("request after Close: %q, %v", got, err)
	}
}

func TestPreferredProtocolConcurrentRenewal(t *testing.T) {
	const workers = 32
	var logins, statusCalls, configCalls atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api2/json/access/ticket":
			fmt.Fprintf(w, `{"data":{"ticket":"T%d","CSRFPreventionToken":"csrf"}}`, logins.Add(1))
		case "/api2/json/nodes/node/qemu/101/status/current":
			statusCalls.Add(1)
			cookie, err := r.Cookie("PVEAuthCookie")
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if cookie.Value == "T1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":{"spice":false}}`)
		case "/api2/json/nodes/node/qemu/101/config":
			configCalls.Add(1)
			cookie, err := r.Cookie("PVEAuthCookie")
			if err != nil || cookie.Value != "T2" {
				t.Errorf("config request did not use the renewed session: %v", err)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"data":{"vga":"qxl"}}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()
	cfg := mockConfig(s)
	cfg.TokenID = ""
	client := newClient(t, cfg)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			got, err := client.PreferredProtocol(t.Context(), VM{ID: 101, Node: "node"})
			if got != "vnc" || err != nil {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
	close(start)
	wg.Wait()
	if logins.Load() != 2 || statusCalls.Load() < workers+1 || configCalls.Load() != workers {
		t.Fatalf("logins %d, status calls %d, config calls %d", logins.Load(), statusCalls.Load(), configCalls.Load())
	}
}

func TestPreferredProtocolCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, blocked string
		closeClient   bool
	}{
		{name: "cancel status", blocked: "status/current"},
		{name: "cancel config", blocked: "config"},
		{name: "close during status", blocked: "status/current", closeClient: true},
		{name: "close during config", blocked: "config", closeClient: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/"+tc.blocked) {
					started <- struct{}{}
					select {
					case <-r.Context().Done():
					case <-release:
					}
					return
				}
				if strings.HasSuffix(r.URL.Path, "/status/current") {
					fmt.Fprint(w, `{"data":{"spice":false}}`)
					return
				}
				t.Errorf("unexpected request %s", r.URL.Path)
			}))
			defer s.Close()
			defer close(release)
			client := newClient(t, mockConfig(s))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				got, err := client.PreferredProtocol(ctx, VM{ID: 101, Node: "node"})
				if got != "" {
					t.Errorf("returned protocol %q after cancellation", got)
				}
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not reach the blocked handler")
			}
			if tc.closeClient {
				client.Close()
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v, want context.Canceled", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("request did not cancel")
			}
		})
	}
}

func TestConsoleManualProtocol(t *testing.T) {
	const running = `{"data":[{"type":"qemu","vmid":101,"node":"node","status":"running"}]}`
	tests := []struct {
		name, mode, resources, config, want string
		id, configCode, proxyCode           int
		wantList, wantConfig, wantError     bool
		wantNoDisplay                       bool
	}{
		{name: "vnc on qxl", id: 101, mode: "vnc", config: `{"data":{"vga":"qxl"}}`, want: "vnc", wantList: true, wantConfig: true},
		{name: "spice on virtio", id: 101, mode: "spice", config: `{"data":{"vga":"virtio"}}`, want: "spice", wantList: true, wantConfig: true},
		{name: "spice on standard", id: 101, mode: "spice", config: `{"data":{"vga":"std"}}`, want: "spice", wantList: true, wantConfig: true},
		{name: "spice on default display", id: 101, mode: "spice", config: `{"data":{}}`, want: "spice", wantList: true, wantConfig: true},
		{name: "vnc no display", id: 101, mode: "vnc", config: `{"data":{"vga":"none"}}`, wantList: true, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "spice no display after memory", id: 101, mode: "spice", config: `{"data":{"vga":"memory=32,type=none"}}`, wantList: true, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "vnc serial", id: 101, mode: "vnc", config: `{"data":{"vga":"serial0"}}`, wantList: true, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "spice serial", id: 101, mode: "spice", config: `{"data":{"vga":"type=serial1"}}`, wantList: true, wantConfig: true, wantError: true, wantNoDisplay: true},
		{name: "spice proxy failure", id: 101, mode: "spice", config: `{"data":{"vga":"qxl"}}`, proxyCode: http.StatusForbidden, wantList: true, wantConfig: true, wantError: true},
		{name: "vnc proxy failure", id: 101, mode: "vnc", config: `{"data":{"vga":"qxl"}}`, proxyCode: http.StatusForbidden, wantList: true, wantConfig: true, wantError: true},
		{name: "config failure", id: 101, mode: "vnc", configCode: http.StatusForbidden, wantList: true, wantConfig: true, wantError: true},
		{name: "template in config", id: 101, mode: "spice", config: `{"data":{"template":1}}`, wantList: true, wantConfig: true, wantError: true},
		{name: "template in resources", id: 101, mode: "vnc", resources: `{"data":[{"type":"qemu","vmid":101,"node":"node","status":"running","template":1}]}`, wantList: true, wantError: true},
		{name: "stopped VM", id: 101, mode: "spice", resources: `{"data":[{"type":"qemu","vmid":101,"node":"node","status":"stopped"}]}`, wantList: true, wantError: true},
		{name: "missing VM", id: 101, mode: "vnc", resources: `{"data":[]}`, wantList: true, wantError: true},
		{name: "invalid node", id: 101, mode: "vnc", resources: `{"data":[{"type":"qemu","vmid":101,"node":"../other","status":"running"}]}`, wantList: true, wantError: true},
		{name: "auto rejected", id: 101, mode: "auto", wantError: true},
		{name: "empty mode rejected", id: 101, mode: "", wantError: true},
		{name: "unknown mode rejected", id: 101, mode: "SPICE", wantError: true},
		{name: "invalid ID rejected", id: 0, mode: "vnc", wantError: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var listCalls, configCalls, vncCalls, spiceCalls atomic.Int32
			var ca atomic.Value
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api2/json/cluster/resources":
					listCalls.Add(1)
					if r.Method != http.MethodGet {
						t.Errorf("list method %s", r.Method)
					}
					resources := tc.resources
					if resources == "" {
						resources = running
					}
					fmt.Fprint(w, resources)
				case "/api2/json/nodes/node/qemu/101/config":
					configCalls.Add(1)
					if r.Method != http.MethodGet {
						t.Errorf("config method %s", r.Method)
					}
					if tc.configCode != 0 {
						w.WriteHeader(tc.configCode)
					}
					fmt.Fprint(w, tc.config)
				case "/api2/json/nodes/node/qemu/101/vncproxy":
					vncCalls.Add(1)
					if r.Method != http.MethodPost || r.FormValue("websocket") != "1" {
						t.Error("invalid VNC proxy request")
					}
					if tc.proxyCode != 0 {
						w.WriteHeader(tc.proxyCode)
						return
					}
					fmt.Fprint(w, `{"data":{"port":5900,"ticket":"password"}}`)
				case "/api2/json/nodes/node/qemu/101/spiceproxy":
					spiceCalls.Add(1)
					if r.Method != http.MethodPost || r.FormValue("proxy") == "" {
						t.Error("invalid SPICE proxy request")
					}
					if tc.proxyCode != 0 {
						w.WriteHeader(tc.proxyCode)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
						"host": "pvespiceproxy:node", "tls-port": 61000, "password": "password",
						"proxy": "http://127.0.0.1:3128", "ca": ca.Load().(string), "host-subject": "CN=node",
					}})
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer s.Close()
			ca.Store(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
			client := newClient(t, mockConfig(s))
			got, err := client.Console(t.Context(), tc.id, tc.mode)
			if (err != nil) != tc.wantError || errors.Is(err, ErrNoDisplay) != tc.wantNoDisplay {
				t.Fatalf("got console %+v, error %v; want error %t, no display %t", got, err, tc.wantError, tc.wantNoDisplay)
			}
			if tc.wantError && got != nil {
				t.Fatalf("returned console on error: %+v", got)
			}
			if !tc.wantError && (got == nil || got.Protocol != tc.want) {
				t.Fatalf("got console %+v, want protocol %s", got, tc.want)
			}
			wantProxy := tc.want != "" || tc.proxyCode != 0
			if (listCalls.Load() == 1) != tc.wantList || (configCalls.Load() == 1) != tc.wantConfig ||
				(vncCalls.Load() == 1) != (wantProxy && tc.mode == "vnc") || (spiceCalls.Load() == 1) != (wantProxy && tc.mode == "spice") ||
				listCalls.Load() > 1 || configCalls.Load() > 1 || vncCalls.Load() > 1 || spiceCalls.Load() > 1 {
				t.Fatalf("list %d, config %d, vnc %d, spice %d", listCalls.Load(), configCalls.Load(), vncCalls.Load(), spiceCalls.Load())
			}
		})
	}
}
