//go:build !windows

package sshconn

import (
	"errors"
	"net"
	"time"
)

func dialAgentPipe(string, time.Duration) (net.Conn, error) {
	return nil, errors.New("named pipes exist only on Windows")
}

// defaultWindowsAgentAddress is never reached on this platform; agentAddress
// only asks for it when the system is Windows.
func defaultWindowsAgentAddress() string { return "" }

func dialAgentSocket(address string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", address, timeout)
}
