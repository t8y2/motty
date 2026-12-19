//go:build js && wasm

package workbench

// browserPlatform reports that this build runs in a browser page: it has no
// local files, programs or trusted session beyond the relay, so actions that
// need any of them are not offered.
func browserPlatform() bool { return true }
