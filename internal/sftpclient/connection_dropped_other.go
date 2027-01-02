//go:build !windows

package sftpclient

// platformConnectionDropped is empty here: syscall.ECONNRESET,
// syscall.ECONNABORTED and syscall.EPIPE, which brokenFTP checks, are what a
// reset or aborted connection comes back as.
var platformConnectionDropped []error
