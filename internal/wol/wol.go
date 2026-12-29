// Package wol sends Wake-on-LAN magic packets.
package wol

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// DefaultPort is the UDP port a packet goes to when the target names none.
const DefaultPort = "9"

var errMAC = errors.New("wol: not a 6-byte MAC address")

// ParseMAC reads a 6-byte MAC address written with colons, hyphens or dots, or
// as twelve hex digits.
func ParseMAC(text string) (net.HardwareAddr, error) {
	text = strings.TrimSpace(text)
	mac, err := net.ParseMAC(text)
	if err != nil {
		mac, err = hex.DecodeString(text)
	}
	if err != nil || len(mac) != 6 {
		return nil, errMAC
	}
	return mac, nil
}

// SplitTarget reads where a packet is sent: a host name or address with an
// optional port. IPv6 addresses take brackets only when a port follows.
func SplitTarget(text string) (host, port string, err error) {
	text = strings.TrimSpace(text)
	invalid := errors.New("wol: not an address with an optional port")
	host, port = text, DefaultPort
	if _, parseErr := netip.ParseAddr(text); parseErr != nil && strings.Contains(text, ":") {
		if host, port, err = net.SplitHostPort(text); err != nil {
			return "", "", invalid
		}
	}
	if number, parseErr := strconv.ParseUint(port, 10, 16); parseErr != nil || number == 0 {
		return "", "", invalid
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n/[]") {
		return "", "", invalid
	}
	return host, port, nil
}

// packet is six 0xFF bytes followed by sixteen copies of the MAC address.
func packet(mac net.HardwareAddr) []byte {
	return append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
}

// Send wakes the machine with the given MAC address. An empty target sends one
// packet to the broadcast address of every network this computer is on, so a
// machine is reached whichever adapter it sits behind.
func Send(ctx context.Context, mac net.HardwareAddr, target string) error {
	if len(mac) != 6 {
		return errMAC
	}
	if strings.TrimSpace(target) != "" {
		host, port, err := SplitTarget(target)
		if err != nil {
			return err
		}
		return send(ctx, mac, net.JoinHostPort(host, port))
	}
	addresses := broadcastAddresses()
	if len(addresses) == 0 {
		addresses = []netip.Addr{netip.AddrFrom4([4]byte{255, 255, 255, 255})}
	}
	var failures []error
	for _, address := range addresses {
		if err := send(ctx, mac, net.JoinHostPort(address.String(), DefaultPort)); err != nil {
			failures = append(failures, err)
		}
	}
	// One network that refuses the packet, such as a VPN, does not stop it from
	// reaching the machine on another.
	if len(failures) == len(addresses) {
		return errors.Join(failures...)
	}
	return nil
}

func send(ctx context.Context, mac net.HardwareAddr, address string) error {
	conn, err := new(net.Dialer).DialContext(ctx, "udp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(packet(mac))
	return err
}

// broadcastAddresses lists the IPv4 broadcast address of each network the
// running adapters are on.
func broadcastAddresses() []netip.Addr {
	adapters, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var found []netip.Addr
	for _, adapter := range adapters {
		if adapter.Flags&net.FlagUp == 0 || adapter.Flags&net.FlagBroadcast == 0 || adapter.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := adapter.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			if network, ok := address.(*net.IPNet); ok {
				if broadcast, ok := broadcastOf(network); ok {
					found = append(found, broadcast)
				}
			}
		}
	}
	return found
}

// broadcastOf is the last address of an IPv4 network. A /31 or /32, such as a
// VPN's, has none.
func broadcastOf(network *net.IPNet) (netip.Addr, bool) {
	ip := network.IP.To4()
	ones, bits := network.Mask.Size()
	if ip == nil || bits != 32 || ones > 30 {
		return netip.Addr{}, false
	}
	var last [4]byte
	for i := range last {
		last[i] = ip[i] | ^network.Mask[i]
	}
	return netip.AddrFrom4(last), true
}
