package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/desktop"
)

func TestHostFormKeepsSeparateSSHAndVNCPortDrafts(t *testing.T) {
	const address = "host.example.invalid"
	for _, tc := range []struct {
		name              string
		from, to          hostProtocol
		original, changed uint16
		other             uint16
	}{
		{"SSH to VNC", protocolSSH, protocolVNC, 2222, 5911, 5922},
		{"VNC to SSH", protocolVNC, protocolSSH, 5911, 2222, 2233},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world, options := newWorld(t)
			options.StatePath = filepath.Join(filepath.Dir(options.StatePath), "config.db")
			catalogSeed(t, options.StatePath, savedState{
				StartupDisabled: true, ShareConnections: "off", DefaultSSHPort: 2200,
				Hosts: []savedHost{
					{ID: "edited", Label: "Edited", Address: address, User: "test", Port: tc.original, savedTransport: Host{Protocol: tc.from}.transport()},
					{ID: "other", Label: "Other", Address: address, User: "test", Port: tc.other, savedTransport: Host{Protocol: tc.to}.transport()},
				},
			})
			state := newTestState(t, options)
			edited := hostByLabel(t, state, "Edited")
			other := hostByLabel(t, state, "Other")

			checkPort := func(protocol hostProtocol, port uint16) {
				t.Helper()
				if got := state.editor.value(fieldPort); state.editor.protocol != protocol || got != strconv.Itoa(int(port)) {
					t.Fatalf("form has %s port %q, want %s port %d", protocolName(state.editor.protocol), got, protocolName(protocol), port)
				}
			}
			choose := func(protocol hostProtocol, port uint16) {
				t.Helper()
				var label string
				switch protocol {
				case protocolSSH:
					label = state.messages.Tools.ProtocolSSH
				case protocolVNC:
					label = state.messages.Desktop.ProtocolVNC
				case protocolRDP:
					label = state.messages.Desktop.ProtocolRDP
				}
				clickHostChoice(t, state, label)
				checkPort(protocol, port)
			}
			setPort := func(port uint16) {
				state.editor.port.SetSelection(text.Range{End: len(state.editor.value(fieldPort))})
				typeInto(state, hitDialogPort, strconv.Itoa(int(port)))
			}
			checkSaved := func(protocol hostProtocol, port uint16) {
				t.Helper()
				saved := catalogReload(t, options.StatePath)
				if host := mustHost(t, saved, edited.CatalogID); host.Protocol != (Host{Protocol: protocol}).transport().Protocol || host.Port != port {
					t.Fatalf("saved host has protocol %q port %d, want %s port %d", host.Protocol, host.Port, protocolName(protocol), port)
				}
				if host := mustHost(t, saved, other.CatalogID); host.Protocol != (Host{Protocol: tc.to}).transport().Protocol || host.Port != tc.other {
					t.Fatalf("editing changed the other host to protocol %q port %d", host.Protocol, host.Port)
				}
			}
			toDefault := Host{Protocol: tc.to}.defaultPort()
			fromDefault := Host{Protocol: tc.from}.defaultPort()
			for _, save := range []bool{false, true} {
				state.openEditHostID(edited.ID)
				checkPort(tc.from, tc.original)
				choose(protocolRDP, tc.original)
				choose(tc.to, toDefault)
				setPort(tc.changed)
				choose(protocolRDP, tc.changed)
				choose(tc.from, tc.original)
				choose(tc.to, tc.changed)
				choose(tc.from, tc.original)
				choose(tc.to, tc.changed)
				checkSaved(tc.from, tc.original)
				if !save {
					state.Click(hitDialogCancel)
					checkSaved(tc.from, tc.original)
					continue
				}

				state.Click(hitDialogSubmit)
				if state.modal != modalNone {
					t.Fatalf("saving left the form open: %q", state.dialogError)
				}
			}
			checkSaved(tc.to, tc.changed)

			state.openEditHostID(edited.ID)
			checkPort(tc.to, tc.changed)
			choose(tc.from, fromDefault)
			state.Click(hitDialogCancel)
			state.openEditHostID(other.ID)
			checkPort(tc.to, tc.other)
			choose(tc.from, fromDefault)
			state.Click(hitDialogCancel)
			state.Click(hitAddHost)
			checkPort(protocolSSH, 2200)
			choose(protocolVNC, 5900)
			choose(protocolSSH, 2200)
			state.Click(hitDialogCancel)

			desktopRequests := make(chan desktopRequest, 1)
			state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
				desktopRequests <- request
				return nil, errors.New("captured desktop request")
			}
			state.Click(hitHosts)
			if result := doubleClick(state, hitHostList.At(int(edited.ID))); !result.Handled {
				t.Fatal("double-click did not connect to the saved host")
			}
			if tc.to == protocolSSH {
				if len(world.configs) != 1 {
					t.Fatalf("got %d SSH dials, want one", len(world.configs))
				}
				if config := world.configs[0]; config.Host != address || config.Port != tc.changed {
					t.Fatalf("SSH dialed %s:%d, want %s:%d", config.Host, config.Port, address, tc.changed)
				}
				return
			}
			select {
			case request := <-desktopRequests:
				host := request.Host
				if host.Protocol != protocolVNC || host.Address != address || host.Port != tc.changed || request.ViaSSH || request.Tunnel != nil {
					t.Fatalf("got %s endpoint %s:%d via SSH %t, want direct VNC %s:%d", protocolName(host.Protocol), host.Address, host.Port, request.ViaSSH, address, tc.changed)
				}
				if len(world.configs) != 0 {
					t.Fatal("a direct VNC connection dialed SSH")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no VNC connection request")
			}
		})
	}
}

func TestHostPortSwitchPreservesOtherProtocolBehavior(t *testing.T) {
	for _, tc := range []struct {
		name        string
		initialPort string
		want        string
	}{
		{"custom port stays", "4444", "4444"},
		{"default follows protocol", "3389", "22"},
		{"empty follows protocol", "", "22"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			editor := hostEditor{protocol: protocolRDP}
			editor.port.Insert(tc.initialPort)
			editor.setProtocol(protocolSSH)
			if got := editor.value(fieldPort); got != tc.want {
				t.Fatalf("SSH port = %q, want %q", got, tc.want)
			}
		})
	}

	editor := hostEditor{protocol: protocolSSH}
	editor.port.Insert("2222")
	editor.setProtocol(protocolRDP)
	editor.port = text.Editor{}
	editor.port.Insert("4444")
	editor.setProtocol(protocolSSH)
	if got := editor.value(fieldPort); got != "4444" {
		t.Fatalf("SSH port after editing RDP = %q, want RDP's custom port", got)
	}
}

func TestHostPortSwitchRestoresEmptyDraft(t *testing.T) {
	editor := hostEditor{protocol: protocolSSH}
	editor.setProtocol(protocolRDP)
	editor.setProtocol(protocolVNC)
	editor.setProtocol(protocolSSH)
	if got := editor.value(fieldPort); got != "" {
		t.Fatalf("SSH port = %q, want the empty draft", got)
	}
}
