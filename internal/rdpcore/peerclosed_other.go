//go:build !windows

package rdp

// platformPeerClosed is empty here: syscall.ECONNRESET and
// syscall.ECONNABORTED, which peerClosed checks, are what a reset or an abort
// comes back as.
var platformPeerClosed []error
