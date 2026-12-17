//go:build !js

package workbench

// updatesManagedByServer reports whether the running program updates with the
// deployment that serves it rather than from the desktop release feed.
func updatesManagedByServer() bool { return false }
