package workbench

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/tailscale"
)

func waitTailscaleScan(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for state.tailscale.scanning {
		state.Wake()
		if !state.tailscale.scanning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Tailscale discovery")
		}
		time.Sleep(2 * time.Millisecond)
	}
	state.Wake()
}

func TestTailscaleImportAddsSelectedPeersAndSkipsDuplicates(t *testing.T) {
	options := testOptions(t)
	peers := []tailscale.Peer{
		{
			HostName:  "prod-box",
			DNSName:   "prod-box.tailnet.ts.net.",
			OS:        "linux",
			Addresses: []string{"100.64.0.10", "fd7a:115c:a1e0::10"},
			Online:    true,
		},
		{
			HostName:  "mac-mini",
			DNSName:   "mac-mini.tailnet.ts.net.",
			OS:        "macOS",
			Addresses: []string{"100.64.0.11"},
			Online:    true,
		},
		{
			HostName:  "already-saved",
			DNSName:   "already-saved.tailnet.ts.net.",
			OS:        "windows",
			Addresses: []string{"100.64.0.12"},
			Online:    false,
		},
	}
	options.TailscalePeers = func(context.Context) ([]tailscale.Peer, error) {
		return peers, nil
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)

	// Seed an existing SSH host matching peer[2] by its Tailscale IP, and a
	// non-SSH host matching peer[0] to confirm SSH import deduplication only
	// counts existing SSH hosts.
	existing := Host{ID: state.nextHostID, CatalogID: "host_existing_ts", Label: "Saved", Address: "100.64.0.12", Port: defaultPort}
	existing.finish()
	state.nextHostID++
	state.hosts = append(state.hosts, existing)

	existingRDP := Host{ID: state.nextHostID, CatalogID: "host_existing_ts_rdp", Label: "Prod RDP", Protocol: protocolRDP, Address: "100.64.0.10", Port: 3389}
	existingRDP.finish()
	state.nextHostID++
	state.hosts = append(state.hosts, existingRDP)

	state.Click(hitImportTailscale)
	if state.modal != modalTailscale || state.tailscale.forHost {
		t.Fatalf("modal = %v forHost=%v, want import modalTailscale", state.modal, state.tailscale.forHost)
	}
	waitTailscaleScan(t, state)

	if got := state.tailscaleSelectedCount(); got != 2 {
		t.Fatalf("initial selected count = %d, want 2 (already-added peer unchecked)", got)
	}
	if state.tailscale.selected[2] {
		t.Fatal("already-existing peer was pre-selected")
	}

	// Paint and verify peer rows and search filter.
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 720})
	if hit, ok := hitByID(&canvas, hitTailscalePeerList.At(0)); !ok || !hit.Checked {
		t.Fatalf("first peer row = found:%v checked:%v, want checked", ok, hit.Checked)
	}
	if hit, ok := hitByID(&canvas, hitTailscalePeerList.At(2)); !ok || hit.Checked {
		t.Fatalf("existing peer row = found:%v checked:%v, want unchecked", ok, hit.Checked)
	}

	// Filter to mac-mini and toggle it off, then clear filter.
	editor := state.EditorFor(hitTailscaleQuery)
	if editor == nil {
		t.Fatal("Tailscale search field is not editable")
	}
	editor.Insert("mac-mini")
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 720})
	if _, ok := hitByID(&canvas, hitTailscalePeerList.At(0)); ok {
		t.Fatal("search did not filter out prod-box")
	}
	if _, ok := hitByID(&canvas, hitTailscalePeerList.At(1)); !ok {
		t.Fatal("search hid matching mac-mini")
	}

	// Escape while query has text clears the search instead of closing the modal.
	res := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitTailscaleQuery})
	if !res.Handled || state.modal != modalTailscale || state.tailscale.query.String() != "" {
		t.Fatalf("escape with query: handled=%v modal=%v query=%q", res.Handled, state.modal, state.tailscale.query.String())
	}

	// Switch to MagicDNS and import the two selected peers.
	state.tailscale.useMagicDNS = true
	before := len(state.hosts)
	state.Click(hitTailscaleImport)
	if state.modal != modalNone {
		t.Fatalf("modal after import = %v, want modalNone", state.modal)
	}
	if len(state.hosts) != before+2 {
		t.Fatalf("host count = %d, want %d", len(state.hosts), before+2)
	}

	first, second := state.hosts[before], state.hosts[before+1]
	if first.Label != "prod-box" || first.Address != "prod-box.tailnet.ts.net" || first.Group != tailscaleHostGroup || first.System != sshconn.SystemLinux || first.Notes != "100.64.0.10" {
		t.Fatalf("first imported host = %+v", first)
	}
	if second.Label != "mac-mini" || second.Address != "mac-mini.tailnet.ts.net" || second.Group != tailscaleHostGroup || second.System != sshconn.SystemDarwin || second.Notes != "100.64.0.11" {
		t.Fatalf("second imported host = %+v", second)
	}

	// Confirm the imported hosts persisted to disk.
	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	foundProd := false
	for _, host := range saved.Hosts {
		if host.Address == "prod-box.tailnet.ts.net" && host.Group == tailscaleHostGroup {
			foundProd = true
			break
		}
	}
	if !foundProd {
		t.Fatal("imported Tailscale host was not persisted to saved state")
	}

	// Re-opening import and forcing select-all skips duplicates instead of adding them twice.
	state.Click(hitImportTailscale)
	waitTailscaleScan(t, state)
	if got := state.tailscaleSelectedCount(); got != 0 {
		t.Fatalf("selected count when all peers exist = %d, want 0", got)
	}
	state.Click(hitTailscaleSelectAll)
	if got := state.tailscaleSelectedCount(); got != len(peers) {
		t.Fatalf("selected count after select-all = %d, want %d", got, len(peers))
	}
	state.Click(hitTailscaleImport)
	if len(state.hosts) != before+2 {
		t.Fatalf("duplicate import changed host count to %d, want %d", len(state.hosts), before+2)
	}
	if !strings.Contains(state.status, "0") || !strings.Contains(state.status, "3") {
		t.Fatalf("status = %q, want 0 imported and 3 duplicates", state.status)
	}
}

func TestTailscaleHostEditorPickerFillsHostWithoutLosingDraft(t *testing.T) {
	options := testOptions(t)
	options.TailscalePeers = func(context.Context) ([]tailscale.Peer, error) {
		return []tailscale.Peer{
			{
				HostName:  "edge-srv",
				DNSName:   "edge-srv.tailnet.ts.net.",
				OS:        "linux",
				Addresses: []string{"100.64.1.5"},
				Online:    true,
			},
			{
				HostName:  "win-box",
				DNSName:   "win-box.tailnet.ts.net.",
				OS:        "windows",
				Addresses: []string{"100.64.1.6"},
				Online:    true,
			},
		}, nil
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)

	state.openHostDialog()
	typeInto(state, hitDialogUser, "ops")
	state.editor.port.Insert("") // keep default port

	// Open picker from the host editor and cancel with Escape: draft stays intact.
	state.Click(hitDialogTailscalePick)
	if state.modal != modalTailscale || !state.tailscale.forHost {
		t.Fatalf("modal = %v forHost=%v, want picker modalTailscale", state.modal, state.tailscale.forHost)
	}
	waitTailscaleScan(t, state)
	state.Key(gfx.KeyEvent{Key: gfx.KeyEscape})
	if state.modal != modalNewHost {
		t.Fatalf("Escape from host picker went to %v, want modalNewHost", state.modal)
	}
	if got := state.editor.value(fieldUser); got != "ops" {
		t.Fatalf("user draft after cancel = %q, want ops", got)
	}

	// Open picker again and choose edge-srv: fills address, empty label, and system.
	state.Click(hitDialogTailscalePick)
	waitTailscaleScan(t, state)
	state.Click(hitTailscalePeerList.At(0))
	if state.modal != modalNewHost {
		t.Fatalf("picking a peer left modal at %v, want modalNewHost", state.modal)
	}
	if got := state.editor.value(fieldAddress); got != "100.64.1.5" {
		t.Fatalf("address = %q, want 100.64.1.5", got)
	}
	if got := state.editor.value(fieldLabel); got != "edge-srv" {
		t.Fatalf("label = %q, want edge-srv", got)
	}
	if got := state.editor.value(fieldUser); got != "ops" {
		t.Fatalf("user = %q, want ops preserved", got)
	}
	if state.editor.system != sshconn.SystemLinux {
		t.Fatalf("system = %v, want linux", state.editor.system)
	}

	// Picking a second device with MagicDNS enabled replaces address but keeps existing label.
	state.Click(hitDialogTailscalePick)
	waitTailscaleScan(t, state)
	state.tailscale.useMagicDNS = true
	state.Click(hitTailscalePeerList.At(1))
	if got := state.editor.value(fieldAddress); got != "win-box.tailnet.ts.net" {
		t.Fatalf("address with MagicDNS = %q, want win-box.tailnet.ts.net", got)
	}
	if got := state.editor.value(fieldLabel); got != "edge-srv" {
		t.Fatalf("existing label was overwritten with %q, want edge-srv", got)
	}
}

func TestTailscaleDiscoveryErrorsAndRefresh(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	var nextPeers []tailscale.Peer
	var nextErr error
	setNext := func(peers []tailscale.Peer, err error) {
		mu.Lock()
		nextPeers, nextErr = peers, err
		mu.Unlock()
	}

	options := testOptions(t)
	options.TailscalePeers = func(context.Context) ([]tailscale.Peer, error) {
		mu.Lock()
		calls++
		peers, err := nextPeers, nextErr
		mu.Unlock()
		return peers, err
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.setLanguage(i18n.English)
	m := state.messages.Tools

	cases := []struct {
		name    string
		err     error
		want    string
		isError bool
	}{
		{"not found", tailscale.ErrNotFound, m.TailscaleNotFound, true},
		{"not connected", tailscale.ErrNotConnected, m.TailscaleNotConnected, true},
		{"other error", errors.New("boom"), m.TailscaleDiscoveryFailed, true},
		{"no peers", nil, m.TailscaleNoPeers, false},
	}

	setNext(nil, cases[0].err)
	state.Click(hitImportTailscale)
	waitTailscaleScan(t, state)
	for index, tc := range cases {
		if index > 0 {
			setNext(nil, tc.err)
			state.Click(hitTailscaleRefresh)
			waitTailscaleScan(t, state)
		}
		if state.tailscale.errText != tc.want || state.tailscale.isError != tc.isError {
			t.Errorf("%s: errText=%q isError=%v, want %q / %v", tc.name, state.tailscale.errText, state.tailscale.isError, tc.want, tc.isError)
		}
	}

	// Recover via Refresh once Tailscale reports a peer.
	setNext([]tailscale.Peer{{HostName: "nas", Addresses: []string{"100.64.0.1"}, Online: true}}, nil)
	state.Click(hitTailscaleRefresh)
	waitTailscaleScan(t, state)
	if state.tailscale.errText != "" || len(state.tailscale.peers) != 1 {
		t.Fatalf("after recovery: errText=%q peers=%+v", state.tailscale.errText, state.tailscale.peers)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls < len(cases)+1 {
		t.Fatalf("expected refresh calls, got %d", gotCalls)
	}
}

func TestTailscaleCancelIgnoresStaleScan(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})

	options := testOptions(t)
	options.TailscalePeers = func(ctx context.Context) ([]tailscale.Peer, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return []tailscale.Peer{{HostName: "late", Addresses: []string{"100.64.9.9"}, Online: true}}, nil
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.Click(hitImportTailscale)
	<-started
	state.Click(hitTailscaleCancel)
	if state.modal != modalNone {
		t.Fatalf("modal = %v, want modalNone", state.modal)
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the Tailscale dialog did not cancel the in-flight scan")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	state.Wake()
	if len(state.tailscale.peers) != 0 || state.modal != modalNone {
		t.Fatalf("stale scan mutated closed dialog: modal=%v peers=%+v", state.modal, state.tailscale.peers)
	}
}

func TestTailscaleDialogButtonLayoutAllLanguages(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		t.Run(lang.String(), func(t *testing.T) {
			options := testOptions(t)
			options.TailscalePeers = func(context.Context) ([]tailscale.Peer, error) {
				return []tailscale.Peer{
					{HostName: "nas", DNSName: "nas.tailnet.ts.net.", OS: "linux", Addresses: []string{"100.64.0.1"}, Online: true},
				}, nil
			}
			state := newTestState(t, options)
			t.Cleanup(state.Close)
			state.setLanguage(lang)
			defer state.setInterfaceTextSize(state.interfaceTextSize)
			state.setInterfaceTextSize(interfaceTextSizeMax)
			driver := modalEventDriverSize(t, state, 1000, 1200)
			paint := func() {
				t.Helper()
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
			}

			// Host editor trailing Tailscale button.
			state.openHostDialog()
			paint()
			checkButtonLabels(t, driver, state.editor.form.viewport, paintedHit(t, driver, hitDialogTailscalePick))

			// Tailscale import dialog footer buttons.
			state.closeModal()
			state.Click(hitImportTailscale)
			waitTailscaleScan(t, state)
			paint()
			checkButtonLabels(t, driver, driver.Frame(),
				paintedHit(t, driver, hitTailscaleRefresh),
				paintedHit(t, driver, hitTailscaleCancel),
				paintedHit(t, driver, hitTailscaleImport),
			)
		})
	}
}
