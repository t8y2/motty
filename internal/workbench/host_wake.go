package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/ui"

	"motty/internal/wol"
)

var (
	hitDialogWakeMAC    = tree.ID(hostProtocolUiHits, "dialog-wake-mac")
	hitDialogWakeTarget = tree.ID(hostProtocolUiHits, "dialog-wake-target")
)

const (
	// wakeSendTimeout bounds the name lookup of one host's wake-up address; the
	// packets themselves are not answered.
	wakeSendTimeout = 10 * time.Second
	// wakeSendsAtOnce keeps a large selection from opening a socket per host.
	wakeSendsAtOnce = 16
)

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
	go func() {
		results := sendWakePackets(hosts, wakeSendTimeout, wol.Send)
		if state.options.Post == nil {
			return
		}
		state.options.Post(func() {
			if !state.callbacksClosed.Load() {
				state.showWakeResults(hosts, results)
			}
		})
	}()
}

// sendWakePackets sends every host its packet and returns one result per host.
// Each host has the whole timeout to itself, so an address that is slow to look
// up takes nothing from the others.
func sendWakePackets(hosts []Host, timeout time.Duration, send func(context.Context, net.HardwareAddr, string) error) []error {
	results := make([]error, len(hosts))
	slots := make(chan struct{}, wakeSendsAtOnce)
	var sends sync.WaitGroup
	for i, host := range hosts {
		slots <- struct{}{}
		sends.Go(func() {
			defer func() { <-slots }()
			mac, err := wol.ParseMAC(host.WakeMAC)
			if err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				err = send(ctx, mac, host.WakeTarget)
			}
			results[i] = err
		})
	}
	sends.Wait()
	return results
}

// showWakeResults names the hosts a packet was sent to and, apart from them, the
// ones it could not be sent to.
func (state *State) showWakeResults(hosts []Host, results []error) {
	var sent, failed []string
	var failures []error
	for i, host := range hosts {
		if err := results[i]; err != nil {
			failed = append(failed, host.Label)
			failures = append(failures, fmt.Errorf("%s: %w", host.Label, err))
			continue
		}
		sent = append(sent, host.Label)
	}
	m := state.messages
	if len(sent) > 0 {
		state.showActionInfo(m.WakeHostSent, strings.Join(sent, ", "))
	}
	if len(failed) > 0 {
		state.showActionFailure(m.WakeHostFailed, errors.Join(failures...), fmt.Sprintf(m.WakeHostFailedDetailFmt, strings.Join(failed, ", ")))
	}
}
