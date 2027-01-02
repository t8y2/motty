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
	"syscall"
)

// DefaultPort is the UDP port a packet goes to when the target names none.
const DefaultPort = "9"

const defaultPortNumber = 9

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
// packet out of every adapter, to the broadcast address of each network it is on,
// so a machine is reached whichever adapter it sits behind.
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
	links := localLinks()
	if len(links) == 0 {
		return send(ctx, mac, net.JoinHostPort("255.255.255.255", DefaultPort))
	}
	var failures []error
	for _, link := range links {
		if err := link.send(ctx, packet(mac)); err != nil {
			failures = append(failures, err)
		}
	}
	// One network that refuses the packet, such as a VPN, does not stop it from
	// reaching the machine on another.
	if len(failures) == len(links) {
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

// link is one IPv4 network an adapter is on. Two adapters can be on separate
// networks with the same addresses, so the broadcast address alone does not say
// which one a packet leaves through.
type link struct {
	adapter   int
	address   netip.Addr
	broadcast netip.AddrPort
}

// send broadcasts a packet on the link. The socket is tied to the adapter as
// well as to its address: Linux and macOS pick the adapter from the destination
// and ignore which one the source address belongs to.
func (l link) send(ctx context.Context, packet []byte) error {
	config := net.ListenConfig{Control: func(_, _ string, socket syscall.RawConn) error {
		var pinErr error
		err := socket.Control(func(fd uintptr) { pinErr = pinToAdapter(fd, l.adapter) })
		return errors.Join(err, pinErr)
	}}
	conn, err := config.ListenPacket(ctx, "udp4", netip.AddrPortFrom(l.address, 0).String())
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.WriteTo(packet, net.UDPAddrFromAddrPort(l.broadcast))
	return err
}

// localLinks lists the IPv4 networks of the running adapters.
func localLinks() []link {
	adapters, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var found []link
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
				if l, ok := linkOf(adapter.Index, network); ok {
					found = append(found, l)
				}
			}
		}
	}
	return found
}

// linkOf is the link of an adapter with the given address and mask. Its
// broadcast address is the last one of the network. A /31 or /32, such as a
// VPN's, has none.
func linkOf(adapter int, network *net.IPNet) (link, bool) {
	ip := network.IP.To4()
	ones, bits := network.Mask.Size()
	if ip == nil || bits != 32 || ones > 30 {
		return link{}, false
	}
	var last [4]byte
	for i := range last {
		last[i] = ip[i] | ^network.Mask[i]
	}
	return link{
		adapter:   adapter,
		address:   netip.AddrFrom4([4]byte(ip)),
		broadcast: netip.AddrPortFrom(netip.AddrFrom4(last), defaultPortNumber),
	}, true
}
