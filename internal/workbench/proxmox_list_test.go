package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/proxmox"

	"github.com/vivaui/viva/gfx"
)

func proxmoxListFixture(t *testing.T) (*State, proxmoxServer, chan func()) {
	t.Helper()
	s, server := proxmoxUIFixture(t)
	s.modal = modalProxmox
	s.proxmoxServers = []proxmoxServer{server}
	s.proxmox.draft = server
	posted := make(chan func(), 128)
	s.SetPost(func(fn func()) { posted <- fn })
	t.Cleanup(func() { s.proxmox.reset() })
	return s, server, posted
}

func takeProxmoxPost(t *testing.T, posted <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-posted:
		return fn
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a Proxmox update")
		return nil
	}
}

func fixedProxmoxList(vms ...proxmox.VM) func(context.Context, proxmoxServer, string) ([]proxmox.VM, error) {
	return func(_ context.Context, _ proxmoxServer, _ string) ([]proxmox.VM, error) {
		return append([]proxmox.VM(nil), vms...), nil
	}
}

func TestProxmoxProbesAreBoundedAndUpdateRowsIndependently(t *testing.T) {
	s, server, posted := proxmoxListFixture(t)
	const count = 9
	vms := make([]proxmox.VM, 0, count+2)
	for i := range count {
		vms = append(vms, proxmox.VM{ID: 100 + i, Node: "node", Status: "running"})
	}
	vms = append(vms, proxmox.VM{ID: 200, Node: "node", Status: "stopped"}, proxmox.VM{ID: 201, Node: "node", Status: "running", Template: true})
	started := make(chan int, count+2)
	release := make(chan struct{})
	closed := make(chan struct{})
	var active, peak atomic.Int32
	open := func(got proxmoxServer, password string) (proxmoxProbe, func(), error) {
		if got != server || password != "vault-only-test-secret" {
			t.Error("probe did not receive the request's credential snapshot")
		}
		return func(ctx context.Context, vm proxmox.VM) (string, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			started <- vm.ID
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if vm.ID%2 == 0 {
				return "spice", nil
			}
			return "vnc", nil
		}, func() { close(closed) }, nil
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vms...), open)
	takeProxmoxPost(t, posted)() // The list is visible before any probe finishes.
	if len(s.proxmox.rows) != len(vms)+1 || s.proxmox.rows[1].protocol != "" {
		t.Fatalf("list did not appear in its pending state: %+v", s.proxmox.rows)
	}
	for range proxmoxProbeConcurrency {
		select {
		case id := <-started:
			if id >= 200 {
				t.Fatalf("probed stopped VM or template %d", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("probe workers did not start")
		}
	}
	select {
	case id := <-started:
		t.Fatalf("probe %d exceeded the concurrency limit", id)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for range count {
		takeProxmoxPost(t, posted)()
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("probe client was not closed")
	}
	if peak.Load() > proxmoxProbeConcurrency || peak.Load() < 2 {
		t.Fatalf("peak concurrency = %d", peak.Load())
	}
	for i := range count {
		row := s.proxmox.rows[s.proxmox.rowIndex[100+i]]
		want := "spice"
		if i%2 != 0 {
			want = "vnc"
		}
		if row.protocol != want || row.probe != proxmoxProbeReady || !row.canConnect() {
			t.Errorf("VM %d: %+v, want %s", row.vm.ID, row, want)
		}
	}
	if s.proxmox.rows[s.proxmox.rowIndex[200]].canSelect() || s.proxmox.rows[s.proxmox.rowIndex[201]].canSelect() {
		t.Fatal("stopped VM or template is selectable")
	}
}

func TestProxmoxProbeResultsAppearBeforeOtherRowsFinish(t *testing.T) {
	s, server, posted := proxmoxListFixture(t)
	slowStarted, release := make(chan struct{}), make(chan struct{})
	open := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
		return func(ctx context.Context, vm proxmox.VM) (string, error) {
			if vm.ID == 101 {
				return "spice", nil
			}
			close(slowStarted)
			select {
			case <-release:
				return "vnc", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}, func() {}, nil
	}
	vms := []proxmox.VM{{ID: 101, Node: "node", Status: "running"}, {ID: 102, Node: "node", Status: "running"}}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vms...), open)
	takeProxmoxPost(t, posted)()
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow probe did not start")
	}
	takeProxmoxPost(t, posted)()
	if fast, slow := s.proxmox.rows[1], s.proxmox.rows[2]; fast.protocol != "spice" || slow.probe != proxmoxProbePending {
		t.Fatalf("fast result waited for slow VM: fast=%+v slow=%+v", fast, slow)
	}
	close(release)
	takeProxmoxPost(t, posted)()
	if s.proxmox.rows[2].protocol != "vnc" {
		t.Fatal("slow result did not update its row")
	}
}

func TestProxmoxManualSelectionSurvivesProbeAndRefresh(t *testing.T) {
	s, server, posted := proxmoxListFixture(t)
	vm := proxmox.VM{ID: 101, Node: "node", Status: "running"}
	release := make(chan struct{})
	open := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
		return func(context.Context, proxmox.VM) (string, error) {
			<-release
			return "spice", nil
		}, func() {}, nil
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), open)
	takeProxmoxPost(t, posted)()
	p := &s.proxmox
	if p.rows[1].canConnect() {
		t.Fatal("pending row connected without a protocol")
	}
	clickPageLabel(t, s, gfx.RoleCombobox, s.messages.Proxmox.Protocol)
	canvas, _ := paintedTexts(s)
	options := map[string]bool{}
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleOption && !hit.IsLabel && hit.Label != "" {
			options[hit.Label] = true
		}
	}
	if len(options) != 2 || !options["SPICE"] || !options["VNC"] {
		t.Fatalf("protocol choices = %v", options)
	}
	clickPageLabel(t, s, gfx.RoleOption, "VNC")
	if p.rows[1].protocol != "vnc" || !p.rows[1].manual || p.rows[1].canConnect() {
		t.Fatalf("manual selection was not recorded while detection is pending: %+v", p.rows[1])
	}
	close(release)
	takeProxmoxPost(t, posted)()
	if p.rows[1].protocol != "vnc" || p.rows[1].probe != proxmoxProbeReady || !p.rows[1].canConnect() {
		t.Fatalf("probe overrode manual selection: %+v", p.rows[1])
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), open)
	takeProxmoxPost(t, posted)()
	if p.rows[1].protocol != "vnc" || !p.rows[1].manual {
		t.Fatalf("refresh discarded manual selection: %+v", p.rows[1])
	}
	takeProxmoxPost(t, posted)()
	if p.rows[1].protocol != "vnc" || !p.rows[1].manual {
		t.Fatalf("refresh probe overrode manual selection: %+v", p.rows[1])
	}
}

func TestProxmoxProbeFailureAndNoDisplay(t *testing.T) {
	for _, tc := range []struct {
		name         string
		err          error
		want         proxmoxProbeState
		manualBefore bool
	}{
		{name: "failure", err: errors.New("private server detail"), want: proxmoxProbeFailed},
		{name: "no display", err: proxmox.ErrNoDisplay, want: proxmoxProbeNoDisplay, manualBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, server, posted := proxmoxListFixture(t)
			s.connectionReconnect = reconnectOff
			s.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return nil, context.Canceled }
			vm := proxmox.VM{ID: 101, Node: "node", Status: "running"}
			open := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
				return func(context.Context, proxmox.VM) (string, error) { return "", tc.err }, func() {}, nil
			}
			s.loadProxmoxWithProber(server, fixedProxmoxList(vm), open)
			takeProxmoxPost(t, posted)()
			p := &s.proxmox
			if tc.manualBefore {
				p.rows[1].protocol, p.rows[1].manual = "vnc", true
			}
			takeProxmoxPost(t, posted)()
			r := p.rows[1]
			if r.probe != tc.want || r.canConnect() || r.canSelect() == tc.manualBefore {
				t.Fatalf("unexpected row: %+v", r)
			}
			_, texts := paintedTexts(s)
			label := s.messages.Proxmox.DetectionFailed
			if tc.manualBefore {
				label = s.messages.Proxmox.NoDisplay
				if r.protocol != "vnc" || !r.manual {
					t.Fatal("no-display result discarded the user's selection")
				}
			}
			if !contains(texts, label) || contains(texts, "private server detail") {
				t.Fatalf("unexpected feedback: %v", texts)
			}
			s.startProxmox(r)
			if len(s.sessions) != 0 {
				t.Fatal("unavailable row connected")
			}
			if !tc.manualBefore {
				if r.protocol != "" {
					t.Fatalf("failure implicitly selected %q", r.protocol)
				}
				clickPageLabel(t, s, gfx.RoleCombobox, s.messages.Proxmox.Protocol)
				clickPageLabel(t, s, gfx.RoleOption, "SPICE")
				clickPageLabel(t, s, gfx.RoleButton, s.messages.Connect)
				if len(s.sessions) == 0 || s.sessions[len(s.sessions)-1].host.pve.mode != "spice" {
					t.Fatal("manual selection after probe failure did not connect using SPICE")
				}
			}
		})
	}
}

func TestProxmoxRefreshCancelsProbesAndRejectsStaleResults(t *testing.T) {
	s, server, posted := proxmoxListFixture(t)
	vm := proxmox.VM{ID: 101, Node: "node", Status: "running"}
	started := make(chan struct{})
	canceled := make(chan struct{})
	old := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
		return func(ctx context.Context, _ proxmox.VM) (string, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return "vnc", nil
		}, func() {}, nil
	}
	current := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
		return func(context.Context, proxmox.VM) (string, error) { return "spice", nil }, func() {}, nil
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), old)
	takeProxmoxPost(t, posted)()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("old probe did not start")
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), current)
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not cancel the old probe")
	}
	takeProxmoxPost(t, posted)()
	takeProxmoxPost(t, posted)()
	if row := s.proxmox.rows[1]; row.protocol != "spice" || row.probe != proxmoxProbeReady {
		t.Fatalf("refresh result = %+v", row)
	}

	// A result already posted before a refresh must also be rejected when the
	// UI eventually executes it after the newer generation.
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), current)
	takeProxmoxPost(t, posted)()
	stale := takeProxmoxPost(t, posted)
	latest := func(proxmoxServer, string) (proxmoxProbe, func(), error) {
		return func(context.Context, proxmox.VM) (string, error) { return "vnc", nil }, func() {}, nil
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(vm), latest)
	takeProxmoxPost(t, posted)()
	takeProxmoxPost(t, posted)()
	stale()
	if row := s.proxmox.rows[1]; row.protocol != "vnc" || row.probe != proxmoxProbeReady {
		t.Fatalf("stale result overwrote new generation: %+v", row)
	}
}

func TestProxmoxRefreshReplacesInFlightList(t *testing.T) {
	s, server, posted := proxmoxListFixture(t)
	started, canceled := make(chan struct{}), make(chan struct{})
	old := func(ctx context.Context, _ proxmoxServer, _ string) ([]proxmox.VM, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return []proxmox.VM{{ID: 101, Node: "old", Status: "stopped"}}, nil
	}
	s.loadProxmoxWithProber(server, old, nil)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("old list did not start")
	}
	s.loadProxmoxWithProber(server, fixedProxmoxList(proxmox.VM{ID: 102, Node: "new", Status: "stopped"}), nil)
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("old list was not canceled")
	}
	for range 2 {
		takeProxmoxPost(t, posted)()
	}
	if len(s.proxmox.rows) != 2 || s.proxmox.rows[1].vm.ID != 102 {
		t.Fatal(fmt.Sprintf("stale list replaced refresh: %+v", s.proxmox.rows))
	}
}
