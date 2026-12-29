package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/proxmox"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func proxmoxUIFixture(t *testing.T) (*State, proxmoxServer) {
	t.Helper()
	_, options := newWorld(t)
	s := newTestState(t, options)
	s.credentials = []credential{{ID: "cred_pve", Name: "Cluster", User: "root@pam"}, {ID: "key", Auth: authPrivateKey, Key: "fingerprint"}}
	if err := s.secrets.vault.Set(credentialSecretName("cred_pve"), "vault-only-test-secret"); err != nil {
		t.Fatal(err)
	}
	return s, proxmoxServer{ID: "cluster", Name: "Lab", URL: "https://lab.example:443/pve", Credential: "cred_pve", User: "root@pam", SPICEProxy: "[::1]:3128"}
}

func TestProxmoxDialogAndRows(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	s.setActiveSection(sectionHosts)
	s.Click(hitImportMenu)
	clickPageMenuRow(t, s, proxmoxTitle)
	if s.modal != modalProxmox || !s.proxmox.editing {
		t.Fatalf("open modal %d", s.modal)
	}
	check := func(labels ...string) {
		t.Helper()
		canvas, texts := paintedTexts(s)
		for _, label := range labels {
			if !contains(texts, label) {
				t.Fatalf("missing %q in %v", label, texts)
			}
		}
		if issues := headless.CheckLayout(app.Snapshot{Width: 1400, Height: 900, Texts: canvas.Texts(), Hits: canvas.Hits()}); len(issues) > 0 {
			t.Fatalf("layout %v", issues)
		}
	}
	m := s.messages.Proxmox
	check(proxmoxTitle, m.Endpoint, m.Test, m.Token, m.Fingerprint)
	p := &s.proxmox
	p.reset()
	p.draft = server
	s.proxmoxServers = []proxmoxServer{server}
	vms := []proxmox.VM{{Node: "beta", ID: 201, Status: "running", Template: true}, {Node: "alpha", ID: 103, Status: "stopped"}, {Node: "alpha", ID: 101, Status: "running", Name: "web"}}
	p.populate(vms)
	check("alpha", "beta", "web", m.Detecting, m.Stopped, m.Template, m.Refresh)
	if len(p.rows) != 5 || p.rows[0].header != "alpha" || p.rows[1].vm.ID != 101 || p.rows[1].protocol != "" || p.rows[1].canConnect() || p.rows[2].canConnect() || p.rows[4].canConnect() {
		t.Fatalf("rows %+v", p.rows)
	}
	p.rows[1].protocol, p.rows[1].manual = "vnc", true
	p.populate(vms)
	if p.rows[1].protocol != "vnc" || !p.rows[1].manual {
		t.Fatal("VM override lost")
	}
	s.closeModal()
	if len(p.rows) != 0 {
		t.Fatal("rows retained")
	}
}

func TestProxmoxNewIdentity(t *testing.T) {
	s, _ := proxmoxUIFixture(t)
	s.credentials = nil
	s.openProxmox()
	s.proxmox.editors[1].Insert("lab.example:8006")
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Credentials.Add)
	if s.modal != modalCredential {
		t.Fatal("credential dialog did not open")
	}
	s.credentialForm.name.Insert("lab")
	s.credentialForm.user.Insert("root@pam")
	s.credentialForm.password.Insert("vault-only")
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Credentials.Save)
	draft := s.proxmox.form()
	if s.modal != modalProxmox || draft.URL != "lab.example:8006" {
		t.Fatal("server draft lost")
	}
	if value, ok := s.proxmoxPassword(draft); !ok || value != "vault-only" {
		t.Fatal("new identity unavailable")
	}
}

func TestProxmoxConnectButton(t *testing.T) {
	for _, mode := range proxmoxProtocols {
		t.Run(mode, func(t *testing.T) {
			s, server := proxmoxUIFixture(t)
			s.connectionReconnect = reconnectOff
			s.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return nil, context.Canceled }
			s.modal = modalProxmox
			s.proxmoxServers = []proxmoxServer{server}
			s.proxmox.draft = server
			s.proxmox.populate([]proxmox.VM{{ID: 101, Node: "node", Status: "running"}})
			s.proxmox.rows[1].protocol, s.proxmox.rows[1].probe = mode, proxmoxProbeFailed
			clickPageLabel(t, s, gfx.RoleButton, s.messages.Connect)
			if s.modal != modalNone || len(s.sessions) == 0 {
				t.Fatal("connection did not start")
			}
			target := s.sessions[len(s.sessions)-1].host.pve
			if target.server != server.ID || target.id != 101 || target.mode != mode {
				t.Fatalf("unexpected target %+v", target)
			}
		})
	}
}

func TestProxmoxTokenAndCertificate(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PVEAPIToken=root@pam!viewer=vault-only-test-secret" {
			t.Error("wrong API credentials")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/pve/api2/json/cluster/resources":
			fmt.Fprint(w, `{"data":[{"vmid":100,"name":"lab","node":"node","type":"qemu","status":"running"}]}`)
		case "/pve/api2/json/nodes/node/qemu/100/status/current":
			fmt.Fprint(w, `{"data":{"spice":1}}`)
		default:
			t.Errorf("unexpected API request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	server.ID, server.URL, server.TokenID = "", api.URL+"/pve", "viewer"
	s.modal = modalProxmox
	p := &s.proxmox
	p.edit(server)
	posted := make(chan func(), 1)
	s.SetPost(func(fn func()) { posted <- fn })
	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("missing API response")
		}
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.Test)
	wait()
	pin := fmt.Sprintf("%x", sha256.Sum256(api.Certificate().Raw))
	if !p.failed || !strings.Contains(p.message, pin) {
		t.Fatalf("expected certificate fingerprint, got %q", p.message)
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.TrustRetry)
	wait()
	if p.failed || p.form().Fingerprint != pin || len(s.proxmoxServers) != 0 {
		t.Fatal("trust should retry without persisting the draft")
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Credentials.Save)
	wait()
	wait()
	if len(s.proxmoxServers) != 1 || s.proxmoxServers[0].Fingerprint != pin || len(p.rows) != 2 || p.rows[1].protocol != "spice" || p.rows[1].vm.Name != "lab" {
		t.Fatalf("save and refresh failed %q", p.message)
	}
	s.proxmoxServers[0].Fingerprint = strings.Repeat("0", 64)
	s.browseProxmox(s.proxmoxServers[0])
	wait()
	if !p.failed || p.pendingPin != "" || !strings.Contains(p.message, s.messages.Proxmox.ChangedCert) {
		t.Fatal("certificate change was not blocked")
	}
	s.proxmoxServers[0].Fingerprint = ""
	s.browseProxmox(s.proxmoxServers[0])
	wait()
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.TrustSave)
	wait()
	wait()
	if p.failed || s.proxmoxServers[0].Fingerprint != pin || len(p.rows) != 2 {
		t.Fatal("saved server trust failed")
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.Refresh)
	wait()
	wait()
	if p.failed || len(p.rows) != 2 {
		t.Fatalf("refresh failed %q", p.message)
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.Remove)
	if !p.deleting {
		t.Fatal("missing delete confirmation")
	}
	clickPageLabel(t, s, gfx.RoleButton, s.messages.Proxmox.Remove)
	if len(s.proxmoxServers) != 0 || !p.editing {
		t.Fatal("delete failed")
	}
}

func TestProxmoxValidationAndStorage(t *testing.T) {
	var legacy proxmoxServer
	if err := json.Unmarshal([]byte(`{"id":"legacy","defaultProtocol":"vnc"}`), &legacy); err != nil || legacy.ID != "legacy" {
		t.Fatalf("legacy server could not be loaded: %+v, %v", legacy, err)
	}
	if data, err := json.Marshal(legacy); err != nil || strings.Contains(string(data), "defaultProtocol") {
		t.Fatalf("obsolete default was written: %s, %v", data, err)
	}
	s, server := proxmoxUIFixture(t)
	for _, raw := range []string{"http://lab", "https://root:secret@lab", "https://lab?token=secret", "https://lab/#secret", "https://lab:65536", "https://lab/%2e%2e/path"} {
		bad := server
		bad.URL = raw
		if s.validateProxmox(&bad) == "" {
			t.Errorf("accepted URL %q", raw)
		}
	}
	bad := server
	bad.TokenID = "user@pam!name=secret"
	if s.validateProxmox(&bad) != s.messages.Proxmox.InvalidToken {
		t.Fatal("full API token accepted")
	}
	bad = server
	bad.Fingerprint = "00:AF"
	if s.validateProxmox(&bad) != s.messages.Proxmox.InvalidFingerprint {
		t.Fatal("incomplete fingerprint accepted")
	}
	bad = server
	bad.SPICEProxy = "root:secret@proxy:3128"
	if s.validateProxmox(&bad) == "" {
		t.Error("proxy with password accepted")
	}
	bad = server
	bad.Credential = "key"
	if s.validateProxmox(&bad) == "" {
		t.Error("key identity accepted")
	}
	server.User = ""
	if msg := s.validateProxmox(&server); msg != "" || server.User != "root@pam" {
		t.Fatalf("credential login %q %s", server.User, msg)
	}
	if value, ok := s.proxmoxPassword(server); !ok || value != "vault-only-test-secret" {
		t.Fatal("vault lookup failed")
	}
	s.proxmoxServers = []proxmoxServer{server}
	snapshot := s.snapshot()
	data, err := json.Marshal(snapshot)
	if err != nil || strings.Contains(string(data), "vault-only-test-secret") || !strings.Contains(string(data), server.URL) {
		t.Fatal("bad saved configuration", err)
	}
	s.proxmoxServers[0].Name = "changed"
	s.restoreShared(snapshot)
	if len(s.proxmoxServers) != 1 || s.proxmoxServers[0] != server || s.credentialUses(server.Credential) != 1 {
		t.Fatalf("restore %+v", s.proxmoxServers)
	}
	s.deleteCredential(server.Credential)
	if s.proxmoxServers[0].Credential != "" {
		t.Fatal("dangling reference")
	}
	if _, ok := s.proxmoxPassword(server); ok {
		t.Fatal("deleted identity resolved")
	}
}

func TestProxmoxRefreshCancellationAndErrors(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	s.modal = modalProxmox
	posted := make(chan func(), 1)
	s.SetPost(func(fn func()) { posted <- fn })
	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(3 * time.Second):
			t.Fatal("missing result")
		}
	}
	load := func(ctx context.Context, got proxmoxServer, secret string) ([]proxmox.VM, error) {
		if got != server || secret != "vault-only-test-secret" {
			t.Error("wrong request")
		}
		return []proxmox.VM{{ID: 100, Node: "node"}}, nil
	}
	p := &s.proxmox
	s.loadProxmox(server, load)
	p.edit(server)
	wait()
	if p.message != "" || len(p.rows) != 0 {
		t.Fatal("stale result applied")
	}
	s.loadProxmox(server, load)
	wait()
	if p.failed || p.message == "" || len(p.rows) != 0 {
		t.Fatal("test should leave form open")
	}
	p.reset()
	p.draft = server
	s.loadProxmox(server, load)
	wait()
	if len(p.rows) != 2 || p.cancel != nil {
		t.Fatal("missing VM")
	}
	s.loadProxmox(server, func(_ context.Context, _ proxmoxServer, secret string) ([]proxmox.VM, error) {
		return nil, errors.New(secret)
	})
	wait()
	if !p.failed || p.message != s.messages.Proxmox.Failed {
		t.Fatal("unsafe error feedback")
	}
}

func TestProxmoxListWheelScrollsGuests(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	s.modal = modalProxmox
	p := &s.proxmox
	p.draft = server
	vms := make([]proxmox.VM, 40)
	for i := range vms {
		vms[i] = proxmox.VM{ID: 100 + i, Node: "alpha", Status: "running", Name: fmt.Sprintf("guest-%02d", i)}
	}
	p.populate(vms)
	canvas, texts := paintedTexts(s)
	if !contains(texts, "guest-00") || contains(texts, "guest-39") {
		t.Fatalf("initial view = %v", texts)
	}
	var at gfx.Rect
	for _, painted := range canvas.Texts() {
		if strings.Contains(painted.Value, "guest-00") {
			at = painted.Bounds
		}
	}
	result := s.Scroll(gfx.ScrollEvent{X: at.X + 8, Y: at.Y + 8, DeltaY: 900, Precise: true})
	if !result.Handled {
		t.Fatal("wheel was not handled")
	}
	_, texts = paintedTexts(s)
	if contains(texts, "guest-00") || !contains(texts, "guest-30") {
		t.Fatalf("wheel did not move the list: %v", texts)
	}
}

func TestProxmoxEscapeClosesTheEditor(t *testing.T) {
	s, server := proxmoxUIFixture(t)
	s.proxmoxServers = []proxmoxServer{server}
	s.openProxmox()
	s.proxmox.edit(server)
	driver := modalEventDriver(t, s)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if s.modal != modalNone || s.proxmox.editing {
		t.Fatalf("escape left modal %d editing %v", s.modal, s.proxmox.editing)
	}
}
