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

func dialAgentSocket(address string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", address, timeout)
}
