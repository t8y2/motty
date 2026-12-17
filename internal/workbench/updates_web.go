//go:build js

package workbench

// updatesManagedByServer reports whether the running program updates with the
// deployment that serves it rather than from the desktop release feed. A page
// is served by the deployment's image, so it offers no update check and no
// download of the desktop application.
func updatesManagedByServer() bool { return true }
