//go:build !js

package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"motty/internal/spice/spicetest"
)

// Exercise the actual desktop openers, including the HTTPS -> proxy -> TLS
// boundary and a fresh connection to the proxy per SPICE channel.
func TestProxmoxNativeDesktops(t *testing.T) {
	tlsConfig := spiceTestTLS(t)
	backend, err := spicetest.Start(spicetest.Config{TLSConfig: tlsConfig, Password: "temporary", DisplayWidth: 2, DisplayHeight: 2, Fill: 0xff00})
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	// A PVE proxy parses a colon-delimited ticket, which Go's ordinary
	// HTTP server rejects before the request reaches its handler.
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	proxyAddr := proxy.Addr().String()
	go func() {
		for {
			downstream, err := proxy.Accept()
			if err != nil {
				return
			}
			go func(downstream net.Conn) {
				defer downstream.Close()
				const request = "CONNECT pvespiceproxy:123:101:a:6100 HTTP/1.1\r\nHost: pvespiceproxy:123:101:a:6100\r\n\r\n"
				b := make([]byte, len(request))
				if _, err := io.ReadFull(downstream, b); err != nil || string(b) != request {
					t.Error("bad CONNECT request")
					return
				}
				upstream, err := net.Dial("tcp", backend.Addr())
				if err != nil {
					t.Error(err)
					return
				}
				defer upstream.Close()
				io.WriteString(downstream, "HTTP/1.1 200 OK\r\n\r\n")
				go func() { io.Copy(upstream, downstream); upstream.Close() }()
				io.Copy(downstream, upstream)
			}(downstream)
		}
	}()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsConfig.Certificates[0].Certificate[0]}))
	var vncTickets, statusRequests atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const route = "/api2/json/nodes/a/qemu/101/"
		switch r.URL.Path {
		case "/api2/json/cluster/resources":
			fmt.Fprint(w, `{"data":[{"vmid":101,"node":"a","status":"running","type":"qemu"}]}`)
		case route + "status/current":
			statusRequests.Add(1)
			fmt.Fprint(w, `{"data":{"spice":1}}`)
		case route + "config":
			fmt.Fprint(w, `{"data":{"vga":"qxl"}}`)
		case route + "spiceproxy":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"host": "pvespiceproxy:123:101:a", "tls-port": 6100, "ca": ca, "host-subject": "CN=spice.test", "password": "temporary", "proxy": "http://" + proxyAddr}})
		case route + "vncproxy":
			vncTickets.Add(1)
			fmt.Fprint(w, `{"data":{"port":5900,"ticket":"session","password":"separate"}}`)
		case route + "vncwebsocket":
			if r.URL.Query().Get("vncticket") != "session" {
				t.Error("incorrect WebSocket ticket")
			}
			u := websocket.Upgrader{Subprotocols: []string{"binary"}}
			ws, err := u.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			ws.SetReadDeadline(time.Now().Add(10 * time.Second))
			for _, payload := range [][]byte{[]byte("RFB 003.008\n"), {1, 1}, {0, 0, 0, 0}, {0, 4, 0, 2, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, 0}} {
				if err := ws.WriteMessage(websocket.BinaryMessage, payload); err != nil {
					return
				}
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	s, server := proxmoxUIFixture(t)
	server.URL = api.URL
	server.TokenID = "test"
	server.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(api.Certificate().Raw))
	server.SPICEProxy = proxyAddr
	s.proxmoxServers = []proxmoxServer{server}
	for _, mode := range []string{"spice", "vnc", "spice-offline"} {
		t.Run(mode, func(t *testing.T) {
			want := "SPICE"
			if mode == "vnc" {
				want = "VNC"
			}
			offline := mode == "spice-offline"
			if offline {
				mode = "spice"
				proxy.Close()
			}
			before := vncTickets.Load()
			host, ok := s.restoreSessionHost(savedSession{PVEServer: server.ID, PVEVM: 101, PVEMode: mode, Label: "guest"})
			if !ok {
				t.Fatal("restore")
			}
			p := s.prepareProxmox(host.pve)
			if p.err != nil {
				t.Fatal(p.err)
			}
			defer p.client.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			session, err := openDesktopSession(ctx, desktopRequest{Host: host, pve: p})
			if offline {
				if err == nil || vncTickets.Load() != before {
					t.Fatal("unreachable SPICE must fail without requesting VNC")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if info := session.Info(); info.Protocol != want || !info.Encrypted {
				t.Fatalf("session: %+v", info)
			}
		})
	}
	if statusRequests.Load() != 0 || vncTickets.Load() != 1 {
		t.Fatalf("status requests = %d, VNC tickets = %d", statusRequests.Load(), vncTickets.Load())
	}
}

func TestProxmoxRejectsAutoTab(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	s.proxmoxServers = []proxmoxServer{server}
	entry := savedSession{PVEServer: server.ID, PVEVM: 101, PVEMode: "auto"}
	entry.Protocol = "vnc"
	for _, readOnly := range []bool{false, true} {
		entry.ReadOnly = readOnly
		if _, ok := s.restoreSessionHost(entry); ok {
			t.Fatalf("restored auto tab with readOnly=%v", readOnly)
		}
	}
}
