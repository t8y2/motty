package wol

import "golang.org/x/sys/windows"

// ipUnicastIf is IP_UNICAST_IF of ws2ipdef.h.
const ipUnicastIf = 31

// pinToAdapter makes an IPv4 socket send through the adapter.
func pinToAdapter(fd uintptr, adapter int) error {
	return windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, ipUnicastIf, networkOrder(adapter))
}
