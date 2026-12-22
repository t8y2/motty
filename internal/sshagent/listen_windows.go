//go:build windows

package sshagent

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
)

func listen() (net.Listener, string, string, error) {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", "", err
	}
	address := `\\.\pipe\motty-agent-` + hex.EncodeToString(random[:])
	listener, err := winio.ListenPipe(address, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;OW)"})
	if err != nil {
		return nil, "", "", err
	}
	return listener, address, "", nil
}

func dial(address string) (net.Conn, error) {
	timeout := 5 * time.Second
	return winio.DialPipe(address, &timeout)
}
