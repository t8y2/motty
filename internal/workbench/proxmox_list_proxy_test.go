//go:build !js

package workbench

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"motty/internal/proxmox"
)

func TestProxmoxProbeUsesCredentialAndProxySnapshots(t *testing.T) {
	f := newProxmoxProxyFixture(t)
	s, server := f.configure(t, "")
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/json/nodes/node/qemu/101/status/current" || r.Header.Get("Authorization") != "PVEAPIToken="+server.User+"!viewer=vault-only-test-secret" {
			t.Errorf("unexpected probe request %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"data":{"spice":1}}`)
	}))
	defer api.Close()
	server.URL, server.TokenID = api.URL, "viewer"
	server.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(api.Certificate().Raw))
	s.proxmoxServers = []proxmoxServer{server}
	s.modal = modalProxmox
	s.proxmox.draft = server
	s.proxy.user = "user"
	f.requireAuth.Store(true)
	if err := s.secrets.vault.Set(proxyPasswordSecret, "password"); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 4)
	s.SetPost(func(fn func()) { posted <- fn })
	defer s.proxmox.reset()
	started, release := make(chan struct{}), make(chan struct{})
	list := func(context.Context, proxmoxServer, string) ([]proxmox.VM, error) {
		close(started)
		<-release
		return []proxmox.VM{{ID: 101, Node: "node", Status: "running"}}, nil
	}
	s.loadProxmoxWithProber(server, list, nil)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("list did not start")
	}
	// Changes after submission must not affect the probe's API password or its
	// proxy route and proxy password.
	s.proxy = outboundProxy{}
	if err := s.secrets.vault.Set(proxyPasswordSecret, "changed"); err != nil {
		t.Fatal(err)
	}
	if err := s.secrets.vault.Set(credentialSecretName(server.Credential), "changed"); err != nil {
		t.Fatal(err)
	}
	close(release)
	for len(s.proxmox.rows) < 2 || s.proxmox.rows[1].probe == proxmoxProbePending {
		takeProxmoxPost(t, posted)()
	}
	if row := s.proxmox.rows[1]; row.protocol != "spice" || row.probe != proxmoxProbeReady {
		t.Fatalf("probe did not use the captured credentials: %+v", row)
	}
	if f.proxyCount(api.Listener.Addr().String()) == 0 {
		t.Fatal("probe bypassed the captured proxy")
	}
}
