//go:build !js

package syncrelay

import (
	"errors"
	"syscall"
)

func errnoNetworkDetail(err error, target, hostname string) string {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		detail := "cannot connect to " + target + " (connection refused). The Web version sends sync requests from where Motty runs"
		if isLoopbackHostname(hostname) {
			return detail + ", so localhost is Motty itself; use an address it can reach"
		}
		return detail + "; check that the address is reachable from there"
	case errors.Is(err, syscall.EHOSTUNREACH):
		return "no route to " + target + "; the Web version sends sync requests from where Motty runs"
	case errors.Is(err, syscall.ENETUNREACH):
		return "the network where Motty runs cannot reach " + target
	case errors.Is(err, syscall.ECONNRESET):
		return "the connection to " + target + " was reset before the server answered"
	}
	return ""
}
