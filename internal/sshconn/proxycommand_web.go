//go:build js && wasm

package sshconn

import (
	"errors"
	"os/exec"
)

// A browser cannot start a local program, so ProxyCommand is refused with a
// clear error instead of failing later in the transport.
func proxyCommandProcess(string) (*exec.Cmd, error) {
	return nil, errors.New("proxy commands are not available in a browser")
}

func startProxyCommand(*exec.Cmd) (proxyCommandTree, error) {
	return proxyCommandTree{}, errors.New("proxy commands are not available in a browser")
}
