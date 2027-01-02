package wol

import "golang.org/x/sys/unix"

// pinToAdapter makes an IPv4 socket send through the adapter.
func pinToAdapter(fd uintptr, adapter int) error {
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, adapter)
}
