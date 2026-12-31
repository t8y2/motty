//go:build !(js && wasm)

package workbench

// browserPlatform reports that this build runs in a browser page. A native
// build has its own files, programs and sessions, so it offers the actions
// that need them. Tests replace it to cover the Web restrictions.
var browserPlatform = func() bool { return false }

func webMCPOrigin() string             { return "" }
func (*State) updateWebApprovals(bool) {}
