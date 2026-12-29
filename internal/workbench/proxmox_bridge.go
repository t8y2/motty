package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"motty/internal/proxmox"
)

type proxmoxTarget struct {
	server string
	id     int
	mode   string
}

type proxmoxDesktop struct {
	target proxmoxTarget
	client *proxmox.Client
	err    error
}

type proxmoxFingerprintError struct{ fingerprint string }

func (e *proxmoxFingerprintError) Error() string { return "SHA256: " + e.fingerprint }

func proxmoxConfig(s proxmoxServer, secret string) proxmox.Config {
	pin := strings.ReplaceAll(s.Fingerprint, ":", "")
	return proxmox.Config{Endpoint: s.URL, Username: s.User, TokenID: s.TokenID, Secret: secret, SpiceProxy: s.SPICEProxy, RequirePin: pin != "", Verify: func(_ string, der []byte) error {
		sum := sha256.Sum256(der)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(pin, got) {
			return &proxmoxFingerprintError{got}
		}
		return nil
	}}
}

// proxmoxDialer captures the route and its credentials on the UI thread. Each
// connection chooses its route using the address actually being dialled: the
// API server for HTTPS and WebSocket, or the SPICE HTTP proxy for each channel.
func (state *State) proxmoxDialer() func(context.Context, string, string) (net.Conn, error) {
	if direct := state.options.DialDirect; direct != nil {
		return direct
	}
	proxy := state.currentProxy()
	if proxy == nil {
		return nil // proxmox.New supplies its normal direct dialer
	}
	timeout := state.connectionTimeout
	// Match the direct dialer proxmox.New uses when no override is supplied.
	direct := (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if proxy.Uses(address) {
			return proxy.Dial(ctx, timeout, address)
		}
		return direct(ctx, network, address)
	}
}

// proxmoxVMClient captures the proxy route and password on the UI thread.
func (state *State) proxmoxVMClient() func(proxmoxServer, string) (*proxmox.Client, error) {
	dial := state.proxmoxDialer()
	return func(server proxmoxServer, password string) (*proxmox.Client, error) {
		cfg := proxmoxConfig(server, password)
		cfg.Dial = dial
		return proxmox.New(cfg)
	}
}

func (state *State) proxmoxVMList() func(context.Context, proxmoxServer, string) ([]proxmox.VM, error) {
	open := state.proxmoxVMClient()
	return func(ctx context.Context, server proxmoxServer, password string) ([]proxmox.VM, error) {
		c, err := open(server, password)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		return c.List(ctx)
	}
}

type proxmoxProbe func(context.Context, proxmox.VM) (string, error)
type proxmoxProbeFactory func(proxmoxServer, string) (proxmoxProbe, func(), error)

func (state *State) proxmoxVMProber() proxmoxProbeFactory {
	open := state.proxmoxVMClient()
	return func(server proxmoxServer, password string) (proxmoxProbe, func(), error) {
		c, err := open(server, password)
		if err != nil {
			return nil, nil, err
		}
		return c.PreferredProtocol, c.Close, nil
	}
}

func (state *State) connectProxmoxVM(server proxmoxServer, vm proxmox.VM, protocol hostProtocol) {
	var mode string
	switch protocol {
	case protocolSPICE:
		mode = "spice"
	case protocolVNC:
		mode = "vnc"
	default:
		return
	}
	state.newHostSession(proxmoxHost(proxmoxTarget{server.ID, vm.ID, mode}, fmt.Sprintf("%s · %d %s", server.Name, vm.ID, vm.Name)))
}

func proxmoxHost(t proxmoxTarget, label string) Host {
	protocol := protocolVNC
	if t.mode == "spice" {
		protocol = protocolSPICE
	}
	// Never identify a transient console as a direct VNC endpoint on the API host.
	return Host{Label: label, Address: fmt.Sprintf("vm-%d.%s.invalid", t.id, t.server), Protocol: protocol, Clipboard: true, SpiceTLS: protocol == protocolSPICE, pve: t}
}

// Restore only display preferences. The PVE target owns the endpoint, route
// and TLS settings even when a tab contains other transport fields.
func restoreProxmoxHost(entry savedSession) Host {
	host := proxmoxHost(proxmoxTarget{entry.PVEServer, entry.PVEVM, entry.PVEMode}, entry.Label)
	// Tabs predating saved transports used the default clipboard setting.
	if entry.Protocol != "" {
		host.Clipboard = entry.Clipboard
	}
	host.Chromeless = entry.Chromeless
	if host.Protocol == protocolVNC {
		host.ReadOnly = entry.ReadOnly
		var prefs Host
		if entry.Protocol == "vnc" && prefs.applyTransport(entry.savedTransport) {
			host.ShowLocalPointer = prefs.ShowLocalPointer
			host.ColorDepth, host.PreferredEncoding = prefs.ColorDepth, prefs.PreferredEncoding
			host.DesktopScreen, host.DesktopRegion = prefs.DesktopScreen, prefs.DesktopRegion
		}
	}
	return host
}

// Resolve the current credential on the UI thread on every dial. Only the
// client, never a vault or mutable workbench state, crosses to the worker.
func (state *State) prepareProxmox(t proxmoxTarget) *proxmoxDesktop {
	p := &proxmoxDesktop{target: t, err: errors.New(state.messages.Proxmox.Missing)}
	for _, s := range state.proxmoxServers {
		if s.ID != t.server {
			continue
		}
		if pw, ok := state.proxmoxPassword(s); ok {
			cfg := proxmoxConfig(s, pw)
			cfg.Dial = state.proxmoxDialer()
			p.client, p.err = proxmox.New(cfg)
		}
		break
	}
	return p
}
