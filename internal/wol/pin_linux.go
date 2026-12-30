package wol

import "golang.org/x/sys/unix"

// pinToAdapter makes an IPv4 socket send through the adapter. Unlike
// SO_BINDTODEVICE, it needs no privileges on any kernel.
func pinToAdapter(fd uintptr, adapter int) error {
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_UNICAST_IF, networkOrder(adapter))
}
