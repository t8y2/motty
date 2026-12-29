package workbench

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/ui"

	"motty/internal/wol"
)

var (
	hitDialogWakeMAC    = tree.ID(hostProtocolUiHits, "dialog-wake-mac")
	hitDialogWakeTarget = tree.ID(hostProtocolUiHits, "dialog-wake-target")
)

// wakeSendTimeout bounds the name lookup of a wake-up address; the packets
// themselves are not answered.
const wakeSendTimeout = 10 * time.Second

// wakeSupported is false in the web build: a browser cannot send UDP. A host
// edited there keeps the MAC address it was saved with.
const wakeSupported = runtime.GOOS != "js"

// canWake reports whether a host of this protocol can be another machine on the
// network.
func (p hostProtocol) canWake() bool {
	switch p {
	case protocolWSL, protocolLocal, protocolSerial, protocolADB:
		return false
	}
	return true
}

func (editor *hostEditor) showsWake() bool { return wakeSupported && editor.protocol.canWake() }

// normalizeHostWake returns the MAC address in colon form and the trimmed
// target. Both are empty without a MAC address, and ok is false when either
// cannot be used.
func normalizeHostWake(mac, target string) (string, string, bool) {
	mac, target = strings.TrimSpace(mac), strings.TrimSpace(target)
	if mac == "" {
		return "", "", target == ""
	}
	address, err := wol.ParseMAC(mac)
	if err != nil {
		return "", "", false
	}
	if target != "" {
		if _, _, err := wol.SplitTarget(target); err != nil {
			return "", "", false
		}
	}
	return address.String(), target, true
}

// declareHostWakeRow lays out the Wake-on-LAN fields under Details.
func (state *State) declareHostWakeRow() {
	editor, form, m := &state.editor, &state.editor.form, state.messages
	ui.Row().Height(hostFormRowHeight).Gap(12).Children(func() {
		mac, target := ui.Slot().Basis(0).Grow(1), ui.Slot().Basis(0).Grow(1)
		state.declareHostTextField(mac, &form.wakeMACField, hitDialogWakeMAC, &editor.wakeMAC, m.FieldWakeMAC, "00:1a:2b:3c:4d:5e", false, hostFormRowHeight)
		state.declareHostTextField(target, &form.wakeTargetField, hitDialogWakeTarget, &editor.wakeTarget, m.FieldWakeTarget, m.FieldWakeTargetPlaceholder, false, hostFormRowHeight)
	})
}

// hostMenuWakeHosts is the hosts the menu's Wake Up row acts on: those with a
// MAC address among the checked hosts, or the menu's own host.
func (state *State) hostMenuWakeHosts(host Host) []Host {
	if !state.hostMenu.checked {
		return state.wakeableHosts([]uint32{host.ID})
	}
	return state.wakeableHosts(state.hostSelections)
}

// wakeableHosts is the hosts of ids that have a MAC address to wake them with,
// in the order of the host list.
func (state *State) wakeableHosts(ids []uint32) []Host {
	var hosts []Host
	for _, host := range state.hosts {
		if wakeSupported && host.WakeMAC != "" && host.Protocol.canWake() && slices.Contains(ids, host.ID) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// wakeHosts sends each host its Wake-on-LAN packet and says how it went. A sent
// packet is not a machine that woke: nothing answers it.
func (state *State) wakeHosts(hosts []Host) {
	if len(hosts) == 0 {
		return
	}
	names := make([]string, len(hosts))
	for i, host := range hosts {
		names[i] = host.Label
	}
	detail := strings.Join(names, ", ")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), wakeSendTimeout)
		defer cancel()
		var failures []error
		for _, host := range hosts {
			mac, err := wol.ParseMAC(host.WakeMAC)
			if err == nil {
				err = wol.Send(ctx, mac, host.WakeTarget)
			}
			failures = append(failures, err)
		}
		err := errors.Join(failures...)
		if state.options.Post == nil {
			return
		}
		state.options.Post(func() {
			if state.callbacksClosed.Load() {
				return
			}
			if err != nil {
				state.showActionFailure(state.messages.WakeHostFailed, err, state.messages.WakeHostFailedDetail)
				return
			}
			state.showActionInfo(state.messages.WakeHostSent, detail)
		})
	}()
}
