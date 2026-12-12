//go:build !windows

package sshagent

import (
	"net"
	"os"
	"path/filepath"
)

func listen() (net.Listener, string, string, error) {
	dir, err := os.MkdirTemp("", "motty-agent-")
	if err != nil {
		return nil, "", "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", "", err
	}
	address := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", address)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, "", "", err
	}
	if err := os.Chmod(address, 0o600); err != nil {
		_ = listener.Close()
		_ = os.RemoveAll(dir)
		return nil, "", "", err
	}
	return listener, address, dir, nil
}

func dial(address string) (net.Conn, error) {
	return net.Dial("unix", address)
}
