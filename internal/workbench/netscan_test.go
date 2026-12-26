package workbench

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"motty/internal/netscan"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func waitNetScanIdle(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if !state.netScan.running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for netscan to finish")
}

func TestNetScanWorkspaceNavigationAndInitialState(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitNetScan)

	if state.activeSection != sectionNetScan {
		t.Fatalf("activeSection=%d, want %d", state.activeSection, sectionNetScan)
	}
	if state.netScan.running {
		t.Fatal("opening Network Scanner must not auto-start scanning")
	}
	if strings.TrimSpace(state.netScan.target.String()) == "" {
		t.Fatal("expected default subnet to be prefilled")
	}

	canvas, texts := paintedTexts(state)
	if hit, ok := hitByID(canvas, hitNetScan); !ok || !hit.Selected {
		t.Fatalf("Network Scanner nav item not selected: ok=%v hit=%+v", ok, hit)
	}
	for _, id := range []gfx.ID{hitNetScanTarget, hitNetScanAction, hitNetScanClear} {
		if _, ok := hitByID(canvas, id); !ok {
			t.Errorf("missing hit %v", id)
		}
	}
	for _, want := range []string{
		state.messages.NetScan.Title,
		state.messages.NetScan.TabNetwork,
		state.messages.NetScan.TabPorts,
		state.messages.NetScan.EmptyNetworkTitle,
	} {
		if !contains(texts, want) {
			t.Errorf("did not paint %q", want)
		}
	}
}

func TestNetScanNetworkScanAndOneClickActions(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitNetScan)

	ipSSH := netip.MustParseAddr("192.168.50.10")
	ipRDP := netip.MustParseAddr("192.168.50.11")
	ipVNC := netip.MustParseAddr("192.168.50.12")

	state.netScan.networkOpts = &netscan.NetworkScanOptions{
		ProbePorts:       []uint16{22, 3389, 5900},
		Timeout:          100 * time.Millisecond,
		BannerTimeout:    100 * time.Millisecond,
		Concurrency:      4,
		ResolveHostnames: true,
		LookupMAC:        true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, _ := net.SplitHostPort(addr)
			port, _ := strconv.Atoi(portStr)
			switch {
			case host == ipSSH.String() && port == 22:
				c1, c2 := net.Pipe()
				go func() {
					_, _ = c2.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
					_ = c2.Close()
				}()
				return c1, nil
			case host == ipRDP.String() && port == 3389:
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			case host == ipVNC.String() && port == 5900:
				c1, c2 := net.Pipe()
				go func() {
					_, _ = c2.Write([]byte("RFB 003.008\n"))
					_ = c2.Close()
				}()
				return c1, nil
			default:
				return nil, context.DeadlineExceeded
			}
		},
		LookupAddr: func(ctx context.Context, addr string) ([]string, error) {
			switch addr {
			case ipSSH.String():
				return []string{"ssh-box.lan."}, nil
			case ipRDP.String():
				return []string{"win-host.lan."}, nil
			case ipVNC.String():
				return []string{"mac-mini.lan."}, nil
			default:
				return nil, nil
			}
		},
		ReadARP: func(ctx context.Context) map[netip.Addr]string {
			return map[netip.Addr]string{
				ipSSH: "AA:BB:CC:11:22:10",
				ipRDP: "AA:BB:CC:11:22:11",
				ipVNC: "AA:BB:CC:11:22:12",
			}
		},
		LocalInfo: func() (map[netip.Addr]string, []netip.Prefix) {
			return nil, []netip.Prefix{netip.MustParsePrefix("192.168.50.0/24")}
		},
	}

	state.netScan.target = text.Editor{}
	editor := state.EditorFor(hitNetScanTarget)
	if editor == nil {
		t.Fatal("hitNetScanTarget has no editor")
	}
	app.TextEvent{Kind: app.TextInsert, Text: "192.168.50.10-12"}.Apply(editor)

	// Pressing Enter in the target input starts the scan.
	res := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitNetScanTarget})
	if !res.Handled {
		t.Fatal("Enter in target field was not handled")
	}
	waitNetScanIdle(t, state)

	if len(state.netScan.hosts) != 3 {
		t.Fatalf("hosts=%d, want 3", len(state.netScan.hosts))
	}

	canvas, texts := paintedTexts(state)
	for _, want := range []string{
		"192.168.50.10", "ssh-box.lan", "AA:BB:CC:11:22:10", "22 (SSH)",
		"192.168.50.11", "win-host.lan", "AA:BB:CC:11:22:11", "3389 (RDP)",
		"192.168.50.12", "mac-mini.lan", "AA:BB:CC:11:22:12", "5900 (VNC)",
	} {
		if !contains(texts, want) {
			t.Errorf("network results missing %q", want)
		}
	}
	for _, check := range []struct {
		name string
		id   gfx.ID
	}{
		{"host0-ssh", hitNetScanHostSSH.At(0)},
		{"host0-ports", hitNetScanHostPorts.At(0)},
		{"host0-add", hitNetScanHostAdd.At(0)},
		{"host1-rdp", hitNetScanHostRDP.At(1)},
		{"host1-add", hitNetScanHostAdd.At(1)},
		{"host2-vnc", hitNetScanHostVNC.At(2)},
		{"host2-add", hitNetScanHostAdd.At(2)},
	} {
		if _, ok := hitByID(canvas, check.id); !ok {
			t.Errorf("missing row action hit %s (%v); host2=%+v", check.name, check.id, state.netScan.hosts[2])
		}
	}

	// Add host prefills New Host dialog with discovered endpoint, protocol, and hostname.
	state.Click(hitNetScanHostAdd.At(0))
	if state.modal != modalNewHost {
		t.Fatalf("modal=%v, want modalNewHost", state.modal)
	}
	if state.editor.protocol != protocolSSH {
		t.Fatalf("protocol=%v, want protocolSSH", state.editor.protocol)
	}
	if got := state.editor.address.String(); got != "192.168.50.10" {
		t.Fatalf("address=%q", got)
	}
	if got := state.editor.port.String(); got != "22" {
		t.Fatalf("port=%q", got)
	}
	if got := state.editor.label.String(); got != "ssh-box.lan" {
		t.Fatalf("label=%q", got)
	}
	state.Click(hitDialogCancel)

	// One-click RDP connection launches an RDP session tab.
	beforeSessions := len(state.sessions)
	state.Click(hitNetScanHostRDP.At(1))
	if len(state.sessions) != beforeSessions+1 {
		t.Fatalf("RDP sessions=%d, want %d", len(state.sessions), beforeSessions+1)
	}
	rdpSess := state.sessions[len(state.sessions)-1]
	if rdpSess.host.Protocol != protocolRDP || rdpSess.host.Address != "192.168.50.11" || rdpSess.host.Port != 3389 {
		t.Fatalf("rdp session host=%+v", rdpSess.host)
	}

	// One-click VNC connection launches a VNC session tab.
	state.Click(hitNetScan)
	state.Click(hitNetScanHostVNC.At(2))
	if len(state.sessions) != beforeSessions+2 {
		t.Fatalf("VNC sessions=%d, want %d", len(state.sessions), beforeSessions+2)
	}
	vncSess := state.sessions[len(state.sessions)-1]
	if vncSess.host.Protocol != protocolVNC || vncSess.host.Address != "192.168.50.12" || vncSess.host.Port != 5900 {
		t.Fatalf("vnc session host=%+v", vncSess.host)
	}

	// One-click SSH connection launches an SSH session tab.
	state.Click(hitNetScan)
	state.Click(hitNetScanHostSSH.At(0))
	if len(state.sessions) != beforeSessions+3 {
		t.Fatalf("SSH sessions=%d, want %d", len(state.sessions), beforeSessions+3)
	}
	sshSess := state.sessions[len(state.sessions)-1]
	if sshSess.host.Protocol != protocolSSH || sshSess.host.Address != "192.168.50.10" || sshSess.host.Port != 22 {
		t.Fatalf("ssh session host=%+v", sshSess.host)
	}

	// Clicking "Ports" on a discovered host switches to Port Scanner prefilled with its IP.
	state.Click(hitNetScan)
	state.Click(hitNetScanHostPorts.At(0))
	if state.netScan.mode != netScanModePorts {
		t.Fatalf("mode=%d, want netScanModePorts", state.netScan.mode)
	}
	if got := state.netScan.portHost.String(); got != "192.168.50.10" {
		t.Fatalf("portHost=%q, want 192.168.50.10", got)
	}
}

func TestNetScanPortScanPresetsAndConnect(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitNetScan)
	state.setNetScanMode(netScanModePorts)

	// Presets populate the port range field.
	state.Click(hitNetScanPresetRemote)
	if got := state.netScan.portRange.String(); got != netscan.PresetRemotePorts {
		t.Fatalf("remote preset=%q", got)
	}
	state.Click(hitNetScanPresetTop)
	if got := state.netScan.portRange.String(); got != netscan.PresetWellKnownPorts {
		t.Fatalf("top preset=%q", got)
	}
	state.Click(hitNetScanPresetCommon)
	if got := state.netScan.portRange.String(); got != netscan.PresetCommonPorts {
		t.Fatalf("common preset=%q", got)
	}

	state.netScan.portHost = text.Editor{}
	state.netScan.portHost.Insert("10.20.30.40")
	state.netScan.portRange = text.Editor{}
	state.netScan.portRange.Insert("80, 2222, 3306")

	state.netScan.portOpts = &netscan.PortScanOptions{
		Timeout:       100 * time.Millisecond,
		BannerTimeout: 100 * time.Millisecond,
		Concurrency:   4,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, portStr, _ := net.SplitHostPort(addr)
			switch portStr {
			case "80":
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			case "2222":
				c1, c2 := net.Pipe()
				go func() {
					_, _ = c2.Write([]byte("SSH-2.0-OpenSSH_Custom\r\n"))
					_ = c2.Close()
				}()
				return c1, nil
			default:
				return nil, context.DeadlineExceeded
			}
		},
	}

	state.Click(hitNetScanAction)
	waitNetScanIdle(t, state)

	if len(state.netScan.ports) != 2 {
		t.Fatalf("ports=%d, want 2", len(state.netScan.ports))
	}
	canvas, texts := paintedTexts(state)
	for _, want := range []string{"80", "HTTP", "2222", "SSH", "SSH-2.0-OpenSSH_Custom"} {
		if !contains(texts, want) {
			t.Errorf("port results missing %q", want)
		}
	}
	// Port 80 (HTTP) offers Add Host only; port 2222 (SSH banner) offers Connect + Add Host.
	if _, ok := hitByID(canvas, hitNetScanPortConnect.At(0)); ok {
		t.Fatal("port 80 should not offer direct terminal/desktop Connect")
	}
	if _, ok := hitByID(canvas, hitNetScanPortAdd.At(0)); !ok {
		t.Fatal("port 80 missing Add Host action")
	}
	if _, ok := hitByID(canvas, hitNetScanPortConnect.At(1)); !ok {
		t.Fatal("port 2222 missing Connect action")
	}

	// Add Host on port 80 prefills Web host URL.
	state.Click(hitNetScanPortAdd.At(0))
	if state.modal != modalNewHost || state.editor.protocol != protocolWeb || state.editor.address.String() != "http://10.20.30.40:80" {
		t.Fatalf("port 80 add host: modal=%v proto=%v addr=%q", state.modal, state.editor.protocol, state.editor.address.String())
	}
	state.Click(hitDialogCancel)

	// Add Host on port 2222 prefills SSH on port 2222.
	state.Click(hitNetScanPortAdd.At(1))
	if state.modal != modalNewHost || state.editor.protocol != protocolSSH || state.editor.address.String() != "10.20.30.40" || state.editor.port.String() != "2222" {
		t.Fatalf("port 2222 add host: modal=%v proto=%v addr=%q port=%q", state.modal, state.editor.protocol, state.editor.address.String(), state.editor.port.String())
	}
	state.Click(hitDialogCancel)

	// Add Host on IPv6 HTTP formats bracketed host:port URL.
	state.addNetScanHost(netscan.ProtocolHTTP, "::1", 8080, "")
	if state.modal != modalNewHost || state.editor.protocol != protocolWeb || state.editor.address.String() != "http://[::1]:8080" {
		t.Fatalf("ipv6 web add host: modal=%v proto=%v addr=%q", state.modal, state.editor.protocol, state.editor.address.String())
	}
	state.Click(hitDialogCancel)

	// Clear resets port scan results.
	state.Click(hitNetScanClear)
	if len(state.netScan.ports) != 0 || state.netScan.portsScanned {
		t.Fatalf("clear did not reset ports: len=%d scanned=%v", len(state.netScan.ports), state.netScan.portsScanned)
	}
}

func TestNetScanValidationErrorsAndCloseCancels(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitNetScan)

	// Invalid IP range sets error without starting a scan.
	state.netScan.target = text.Editor{}
	state.netScan.target.Insert("10.0.0.0/8")
	state.Click(hitNetScanAction)
	if state.netScan.running || state.netScan.errorText != state.messages.NetScan.ErrTooManyHosts {
		t.Fatalf("running=%v err=%q", state.netScan.running, state.netScan.errorText)
	}

	// Invalid port range in port scanner sets error without starting a scan.
	state.setNetScanMode(netScanModePorts)
	state.netScan.portHost = text.Editor{}
	state.netScan.portHost.Insert("127.0.0.1")
	state.netScan.portRange = text.Editor{}
	state.netScan.portRange.Insert("99999")
	state.Click(hitNetScanAction)
	if state.netScan.running || state.netScan.errorText != state.messages.NetScan.ErrInvalidPorts {
		t.Fatalf("running=%v err=%q", state.netScan.running, state.netScan.errorText)
	}

	// Active scan is cancelled cleanly on Close.
	dialStarted := make(chan struct{})
	canceled := make(chan struct{})
	state.netScan.portRange = text.Editor{}
	state.netScan.portRange.Insert("22")
	state.netScan.portOpts = &netscan.PortScanOptions{
		Timeout:     5 * time.Second,
		Concurrency: 1,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			close(dialStarted)
			<-ctx.Done()
			close(canceled)
			return nil, ctx.Err()
		},
	}
	state.Click(hitNetScanAction)
	if !state.netScan.running {
		t.Fatal("expected scan to be running")
	}
	select {
	case <-dialStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for scan dial to start")
	}
	state.Close()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel active scan")
	}
}

func TestNetScanWorkspacePersistenceAndPalette(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.Click(hitNetScan)
	if got := state.workspaceName(); got != "netscan" {
		t.Fatalf("workspaceName()=%q, want netscan", got)
	}
	state.activeSection = sectionHosts
	state.restoreWorkspace("netscan")
	if state.activeSection != sectionNetScan {
		t.Fatalf("restoreWorkspace(netscan) -> %d, want %d", state.activeSection, sectionNetScan)
	}
	if hidden := hiddenNavPages([]string{"netscan"}); !hidden.has(navPageNetScan) {
		t.Fatal("hiddenNavPages did not record navPageNetScan")
	}
}
