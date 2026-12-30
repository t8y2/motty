//go:build !linux && !darwin && !windows

package wol

// pinToAdapter does nothing here: the socket is tied to the adapter's address
// only.
func pinToAdapter(uintptr, int) error { return nil }
